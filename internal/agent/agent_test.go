package agent

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rs/zerolog"

	"github.com/stoganet/stoga-bot/internal/database"
	"github.com/stoganet/stoga-bot/internal/history"
)

var (
	thread      = history.Thread{RoomID: "!room:example.org", RootID: "$root1"}
	otherThread = history.Thread{RoomID: "!room:example.org", RootID: "$root2"}
)

type turn struct {
	Role string `json:"role"`
	Text string `json:"text"`
}

func encode(t turn) history.Entry {
	b, err := json.Marshal(t)
	if err != nil {
		panic(err) // A test helper marshalling a plain struct cannot fail.
	}
	return b
}

type fakeModel struct {
	generate func(ctx context.Context, msgs []history.Entry) (Completion, error)
	userErr  error
	encoded  [][]Message
}

func (m *fakeModel) Encode(msgs []Message) (history.Entry, error) {
	m.encoded = append(m.encoded, msgs)
	if m.userErr != nil {
		return nil, m.userErr
	}
	return encode(turn{Role: "user", Text: msgs[0].Text}), nil
}

func (m *fakeModel) Complete(ctx context.Context, entries []history.Entry) (Completion, error) {
	return m.generate(ctx, entries)
}

func echo(_ context.Context, msgs []history.Entry) (Completion, error) {
	var last turn
	if err := json.Unmarshal(msgs[len(msgs)-1], &last); err != nil {
		return Completion{}, err
	}
	text := "re: " + last.Text
	return Completion{Entry: encode(turn{Role: "assistant", Text: text}), Text: text}, nil
}

func openHistory(t *testing.T) *history.Store {
	t.Helper()
	db, err := database.Open(t.Context(), filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("database.Open() error = %v", err)
	}
	t.Cleanup(func() { _ = db.Close() }) // A close error after the test has nothing to fail.
	h, err := history.Open(t.Context(), db, zerolog.Nop())
	if err != nil {
		t.Fatalf("history.Open() error = %v", err)
	}
	return h
}

func stored(t *testing.T, h *history.Store, c history.Thread) []string {
	t.Helper()
	msgs, err := h.Load(t.Context(), c)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	out := make([]string, 0, len(msgs))
	for _, m := range msgs {
		var tr turn
		if err := json.Unmarshal(m, &tr); err != nil {
			t.Fatalf("unmarshal %s: %v", m, err)
		}
		out = append(out, tr.Role+":"+tr.Text)
	}
	return out
}

func TestAnswerKeepsConversation(t *testing.T) {
	t.Parallel()
	h := openHistory(t)
	var seen [][]history.Entry
	a := New(&fakeModel{generate: func(ctx context.Context, msgs []history.Entry) (Completion, error) {
		seen = append(seen, slices.Clone(msgs))
		return echo(ctx, msgs)
	}}, h, time.Minute)

	for _, text := range []string{"hi", "again"} {
		got, err := a.Answer(t.Context(), thread, Message{Sender: "aaro", Text: text})
		if err != nil {
			t.Fatalf("Answer(%q) error = %v", text, err)
		}
		if want := "re: " + text; got != want {
			t.Errorf("Answer(%q) = %q, want %q", text, got, want)
		}
	}

	if len(seen) != 2 {
		t.Fatalf("model was called %d times, want 2", len(seen))
	}
	if len(seen[0]) != 1 || len(seen[1]) != 3 {
		t.Errorf("model saw %d then %d messages, want 1 then 3", len(seen[0]), len(seen[1]))
	}
	want := []string{"user:hi", "assistant:re: hi", "user:again", "assistant:re: again"}
	if got := stored(t, h, thread); !slices.Equal(got, want) {
		t.Errorf("history = %v, want %v", got, want)
	}
}

func TestAnswerPassesMessageToModel(t *testing.T) {
	t.Parallel()
	m := &fakeModel{generate: echo}
	a := New(m, openHistory(t), time.Minute)
	msg := Message{Sender: "aaro", Text: "hi", Sent: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)}

	if _, err := a.Answer(t.Context(), thread, msg); err != nil {
		t.Fatalf("Answer() error = %v", err)
	}

	if len(m.encoded) != 1 || !slices.Equal(m.encoded[0], []Message{msg}) {
		t.Errorf("model encoded %v, want [%v]", m.encoded, msg)
	}
}

func TestAnswerStoresNothingOnFailure(t *testing.T) {
	t.Parallel()
	errModel := errors.New("model down")
	tests := []struct {
		name  string
		model *fakeModel
	}{
		{
			name: "generate fails",
			model: &fakeModel{generate: func(context.Context, []history.Entry) (Completion, error) {
				return Completion{}, errModel
			}},
		},
		{
			name: "completion has no text",
			model: &fakeModel{generate: func(context.Context, []history.Entry) (Completion, error) {
				return Completion{Entry: encode(turn{Role: "assistant"})}, nil
			}},
		},
		{
			name: "completion has no entry",
			model: &fakeModel{generate: func(context.Context, []history.Entry) (Completion, error) {
				return Completion{Text: "hi"}, nil
			}},
		},
		{name: "user message fails", model: &fakeModel{generate: echo, userErr: errModel}},
		{
			name: "timeout",
			model: &fakeModel{generate: func(ctx context.Context, _ []history.Entry) (Completion, error) {
				<-ctx.Done()
				return Completion{}, ctx.Err()
			}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			h := openHistory(t)
			a := New(tt.model, h, 50*time.Millisecond)

			_, err := a.Answer(t.Context(), thread, Message{Sender: "aaro", Text: "hi"})

			if err == nil {
				t.Fatal("Answer() error = nil, want an error")
			}
			if got := stored(t, h, thread); len(got) != 0 {
				t.Errorf("history = %v, want nothing stored", got)
			}
		})
	}
}

func TestAnswerStoresCompletionArrivingAtDeadline(t *testing.T) {
	t.Parallel()
	h := openHistory(t)
	a := New(&fakeModel{generate: func(ctx context.Context, msgs []history.Entry) (Completion, error) {
		<-ctx.Done()
		return echo(ctx, msgs)
	}}, h, 50*time.Millisecond)

	got, err := a.Answer(t.Context(), thread, Message{Sender: "aaro", Text: "hi"})

	if err != nil {
		t.Fatalf("Answer() error = %v", err)
	}
	if got != "re: hi" {
		t.Errorf("Answer() = %q, want %q", got, "re: hi")
	}
	want := []string{"user:hi", "assistant:re: hi"}
	if got := stored(t, h, thread); !slices.Equal(got, want) {
		t.Errorf("history = %v, want %v", got, want)
	}
}

func TestAnswerSerializesOneThread(t *testing.T) {
	t.Parallel()
	h := openHistory(t)
	release := make(chan struct{})
	firstStarted := make(chan struct{})
	var running, maxRunning, calls atomic.Int32
	a := New(&fakeModel{generate: func(ctx context.Context, msgs []history.Entry) (Completion, error) {
		n := running.Add(1)
		defer running.Add(-1)
		if n > maxRunning.Load() {
			maxRunning.Store(n)
		}
		if calls.Add(1) == 1 {
			close(firstStarted)
			<-release
		}
		return echo(ctx, msgs)
	}}, h, time.Minute)

	errs := make(chan error, 2)
	go func() { _, err := a.Answer(t.Context(), thread, Message{Sender: "aaro", Text: "first"}); errs <- err }()
	<-firstStarted
	go func() { _, err := a.Answer(t.Context(), thread, Message{Sender: "aaro", Text: "second"}); errs <- err }()
	// Without the lock, the second turn would reach the model while the first one is held.
	time.Sleep(50 * time.Millisecond)
	close(release)
	for range 2 {
		if err := <-errs; err != nil {
			t.Fatalf("Answer() error = %v", err)
		}
	}

	if got := maxRunning.Load(); got != 1 {
		t.Errorf("model ran %d turns of one thread at once, want 1", got)
	}
	want := []string{"user:first", "assistant:re: first", "user:second", "assistant:re: second"}
	if got := stored(t, h, thread); !slices.Equal(got, want) {
		t.Errorf("history = %v, want %v", got, want)
	}
}

func TestAnswerDoesNotBlockOtherThreads(t *testing.T) {
	t.Parallel()
	h := openHistory(t)
	release := make(chan struct{})
	started := make(chan struct{})
	a := New(&fakeModel{generate: func(ctx context.Context, msgs []history.Entry) (Completion, error) {
		var last turn
		_ = json.Unmarshal(msgs[len(msgs)-1], &last) // The fake only branches on it; echo checks the error.
		if last.Text == "slow" {
			close(started)
			<-release
		}
		return echo(ctx, msgs)
	}}, h, time.Minute)
	slow := make(chan error, 1)
	go func() { _, err := a.Answer(t.Context(), thread, Message{Sender: "aaro", Text: "slow"}); slow <- err }()
	<-started

	fast := make(chan error, 1)
	go func() {
		_, err := a.Answer(t.Context(), otherThread, Message{Sender: "aaro", Text: "fast"})
		fast <- err
	}()

	select {
	case err := <-fast:
		if err != nil {
			t.Errorf("Answer() in another thread error = %v", err)
		}
		close(release)
	case <-time.After(5 * time.Second):
		t.Error("Answer() in another thread waited for the slow thread")
		close(release)
		if err := <-fast; err != nil {
			t.Errorf("Answer() in another thread error = %v", err)
		}
	}
	// Both turns must finish before the test's database is closed.
	if err := <-slow; err != nil {
		t.Errorf("Answer() slow error = %v", err)
	}
}
