package agent

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stoganet/stoga-bot/internal/history"
)

var (
	thread      = history.Thread{RoomID: "!room:example.org", RootID: "$root1"}
	otherThread = history.Thread{RoomID: "!room:example.org", RootID: "$root2"}
	sentAt      = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	errModel    = errors.New("model down")
)

type completeFunc func(ctx context.Context, entries []history.Entry) (Completion, error)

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

func lastText(entries []history.Entry) string {
	var last turn
	_ = json.Unmarshal(entries[len(entries)-1], &last) // Tests only build valid entries.
	return last.Text
}

func echo(_ context.Context, entries []history.Entry) (Completion, error) {
	text := "re: " + lastText(entries)
	return Completion{Entry: encode(turn{Role: "assistant", Text: text}), Text: text}, nil
}

func fail(context.Context, []history.Entry) (Completion, error) { return Completion{}, errModel }

// holdFirst blocks the model's first call until release is closed, then returns firstErr or echoes.
func holdFirst(release <-chan struct{}, firstErr error) completeFunc {
	var once sync.Once
	return func(ctx context.Context, entries []history.Entry) (Completion, error) {
		first := false
		once.Do(func() { first = true })
		if !first {
			return echo(ctx, entries)
		}
		<-release
		if firstErr != nil {
			return Completion{}, firstErr
		}
		return echo(ctx, entries)
	}
}

type fakeModel struct {
	complete  completeFunc
	encodeErr error

	mu      sync.Mutex
	encoded [][]Message
	calls   []string
	sizes   []int
}

// Encode joins collected texts with "|" so tests can see which messages went into one turn.
func (m *fakeModel) Encode(msgs []Message) (history.Entry, error) {
	m.mu.Lock()
	m.encoded = append(m.encoded, msgs)
	m.mu.Unlock()
	if m.encodeErr != nil {
		return nil, m.encodeErr
	}
	texts := make([]string, len(msgs))
	for i, msg := range msgs {
		texts[i] = msg.Text
	}
	return encode(turn{Role: "user", Text: strings.Join(texts, "|")}), nil
}

func (m *fakeModel) Complete(ctx context.Context, entries []history.Entry) (Completion, error) {
	m.mu.Lock()
	m.calls = append(m.calls, lastText(entries))
	m.sizes = append(m.sizes, len(entries))
	m.mu.Unlock()
	return m.complete(ctx, entries)
}

type fakeHistory struct {
	loadErr   error
	appendErr error

	mu      sync.Mutex
	threads map[history.Thread][]history.Entry
}

func (h *fakeHistory) Load(_ context.Context, t history.Thread) ([]history.Entry, error) {
	if h.loadErr != nil {
		return nil, h.loadErr
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.threads[t]), nil
}

func (h *fakeHistory) Append(ctx context.Context, t history.Thread, entries ...history.Entry) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if h.appendErr != nil {
		return h.appendErr
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.threads[t] = append(h.threads[t], entries...)
	return nil
}

type env struct {
	agent   *Agent
	model   *fakeModel
	history *fakeHistory

	mu       sync.Mutex
	sent     []string
	sendErr  error
	sendHang bool
}

func setup(complete completeFunc) *env {
	e := &env{
		model:   &fakeModel{complete: complete},
		history: &fakeHistory{threads: map[history.Thread][]history.Entry{}},
	}
	e.agent = New(e.model, e.history, time.Minute)
	return e
}

func (e *env) answer(t *testing.T, th history.Thread, text string) error {
	return e.agent.Answer(t.Context(), th, Message{Sender: "alice", Text: text, Sent: sentAt}, e.send)
}

func (e *env) send(ctx context.Context, text string) error {
	if e.sendHang {
		<-ctx.Done()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	e.sent = append(e.sent, text)
	return e.sendErr
}

func (e *env) check(t *testing.T, wantSent, wantStored, wantCalls []string) {
	t.Helper()
	e.mu.Lock()
	gotSent := slices.Clone(e.sent)
	e.mu.Unlock()
	if !slices.Equal(gotSent, wantSent) {
		t.Errorf("sent = %v, want %v", gotSent, wantSent)
	}
	gotStored := []string{}
	e.history.mu.Lock()
	for _, entry := range e.history.threads[thread] {
		var tr turn
		_ = json.Unmarshal(entry, &tr) // The fake model only encodes valid entries.
		gotStored = append(gotStored, tr.Role+":"+tr.Text)
	}
	e.history.mu.Unlock()
	if !slices.Equal(gotStored, wantStored) {
		t.Errorf("history = %v, want %v", gotStored, wantStored)
	}
	e.model.mu.Lock()
	gotCalls := slices.Clone(e.model.calls)
	e.model.mu.Unlock()
	if wantCalls != nil && !slices.Equal(gotCalls, wantCalls) {
		t.Errorf("model calls = %v, want %v", gotCalls, wantCalls)
	}
}

func TestAnswerOneTurn(t *testing.T) {
	t.Parallel()
	errSend := errors.New("room gone")
	stored := []string{"user:hi", "assistant:re: hi"}
	hi, none := []string{"hi"}, []string{}
	tests := []struct {
		name       string
		complete   completeFunc
		encodeErr  error
		loadErr    error
		appendErr  error
		sendErr    error
		sendHang   bool
		wantErr    bool
		wantSent   []string
		wantStored []string
		wantCalls  []string
	}{
		{name: "answers", complete: echo, wantSent: []string{"re: hi"}, wantStored: stored, wantCalls: hi},
		{
			name: "stores a completion arriving at the deadline",
			complete: func(ctx context.Context, entries []history.Entry) (Completion, error) {
				<-ctx.Done()
				return echo(ctx, entries)
			},
			wantSent:   []string{"re: hi"},
			wantStored: stored,
			wantCalls:  hi,
		},
		{name: "send fails", complete: echo, sendErr: errSend, wantErr: true, wantSent: []string{"re: hi"}, wantStored: stored, wantCalls: hi},
		{name: "send hangs", complete: echo, sendHang: true, wantErr: true, wantStored: stored, wantCalls: hi},
		{name: "complete fails", complete: fail, wantErr: true, wantCalls: hi},
		{name: "encode fails", complete: echo, encodeErr: errModel, wantErr: true, wantCalls: none},
		{name: "load fails", complete: echo, loadErr: errModel, wantErr: true, wantCalls: none},
		{name: "store fails", complete: echo, appendErr: errModel, wantErr: true, wantCalls: hi},
		{
			name: "completion has no text",
			complete: func(context.Context, []history.Entry) (Completion, error) {
				return Completion{Entry: encode(turn{Role: "assistant"})}, nil
			},
			wantErr:   true,
			wantCalls: hi,
		},
		{
			name: "completion has no entry",
			complete: func(context.Context, []history.Entry) (Completion, error) {
				return Completion{Text: "hi"}, nil
			},
			wantErr:   true,
			wantCalls: hi,
		},
		{
			name: "times out",
			complete: func(ctx context.Context, _ []history.Entry) (Completion, error) {
				<-ctx.Done()
				return Completion{}, ctx.Err()
			},
			wantErr:   true,
			wantCalls: hi,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				e := setup(tt.complete)
				e.model.encodeErr = tt.encodeErr
				e.history.loadErr = tt.loadErr
				e.history.appendErr = tt.appendErr
				e.sendErr = tt.sendErr
				e.sendHang = tt.sendHang

				err := e.answer(t, thread, "hi")

				if (err != nil) != tt.wantErr {
					t.Errorf("Answer() error = %v, want error %v", err, tt.wantErr)
				}
				e.check(t, tt.wantSent, tt.wantStored, tt.wantCalls)
				want := []Message{{Sender: "alice", Text: "hi", Sent: sentAt}}
				if tt.loadErr == nil && (len(e.model.encoded) != 1 || !slices.Equal(e.model.encoded[0], want)) {
					t.Errorf("model encoded %v, want [%v]", e.model.encoded, want)
				}
			})
		})
	}
}

func TestAnswerKeepsConversation(t *testing.T) {
	t.Parallel()
	e := setup(echo)

	for _, text := range []string{"hi", "again"} {
		if err := e.answer(t, thread, text); err != nil {
			t.Fatalf("Answer(%q) error = %v", text, err)
		}
	}

	e.check(t,
		[]string{"re: hi", "re: again"},
		[]string{"user:hi", "assistant:re: hi", "user:again", "assistant:re: again"},
		[]string{"hi", "again"})
	if want := []int{1, 3}; !slices.Equal(e.model.sizes, want) {
		t.Errorf("model got %v entries per call, want %v (earlier turns included)", e.model.sizes, want)
	}
}

func TestAnswerCollectsMessagesWhileBusy(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		e := setup(holdFirst(release, nil))
		first := make(chan error, 1)
		go func() { first <- e.answer(t, thread, "a") }()
		synctest.Wait()

		for _, text := range []string{"b", "c", "d"} {
			if err := e.answer(t, thread, text); err != nil {
				t.Fatalf("Answer(%q) while busy error = %v", text, err)
			}
		}
		close(release)
		if err := <-first; err != nil {
			t.Fatalf("Answer() error = %v", err)
		}
		if err := e.answer(t, thread, "e"); err != nil {
			t.Fatalf("Answer() after the batch error = %v", err)
		}

		e.check(t,
			[]string{"re: a", "re: b|c|d", "re: e"},
			[]string{"user:a", "assistant:re: a", "user:b|c|d", "assistant:re: b|c|d", "user:e", "assistant:re: e"},
			[]string{"a", "b|c|d", "e"})
	})
}

func TestAnswerDropsCollectedMessagesOnFailure(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		e := setup(holdFirst(release, errModel))
		first := make(chan error, 1)
		go func() { first <- e.answer(t, thread, "a") }()
		synctest.Wait()

		if err := e.answer(t, thread, "b"); err != nil {
			t.Fatalf("Answer() while busy error = %v", err)
		}
		close(release)
		if err := <-first; !errors.Is(err, errModel) {
			t.Fatalf("Answer() error = %v, want %v", err, errModel)
		}
		if err := e.answer(t, thread, "c"); err != nil {
			t.Fatalf("Answer() after the failure error = %v", err)
		}

		e.check(t, []string{"re: c"}, []string{"user:c", "assistant:re: c"}, []string{"a", "c"})
	})
}

func TestAnswerFreesThreadAfterPanic(t *testing.T) {
	t.Parallel()
	var once sync.Once
	e := setup(func(ctx context.Context, entries []history.Entry) (Completion, error) {
		once.Do(func() { panic("provider bug") })
		return echo(ctx, entries)
	})

	func() {
		defer func() {
			if r := recover(); r != "provider bug" {
				t.Errorf("recover() = %v, want the panic passed on", r)
			}
		}()
		_ = e.answer(t, thread, "a")
	}()
	if err := e.answer(t, thread, "b"); err != nil {
		t.Fatalf("Answer() after a panic error = %v", err)
	}

	e.check(t, []string{"re: b"}, []string{"user:b", "assistant:re: b"}, []string{"a", "b"})
}

func TestAnswerDoesNotBlockOtherThreads(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		e := setup(holdFirst(release, nil))
		slow := make(chan error, 1)
		go func() { slow <- e.answer(t, thread, "slow") }()
		synctest.Wait()

		if err := e.answer(t, otherThread, "fast"); err != nil {
			t.Errorf("Answer() in another thread error = %v", err)
		}
		e.check(t, []string{"re: fast"}, []string{}, nil)

		close(release)
		if err := <-slow; err != nil {
			t.Errorf("Answer() slow error = %v", err)
		}
	})
}
