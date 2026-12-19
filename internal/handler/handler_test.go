package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/rs/zerolog"
	"maunium.net/go/mautrix/id"

	"github.com/stoganet/stoga-bot/internal/access"
	"github.com/stoganet/stoga-bot/internal/agent"
	"github.com/stoganet/stoga-bot/internal/matrix"
)

const (
	admin    id.UserID = "@admin:example.org"
	stranger id.UserID = "@stranger:example.org"
	member   id.UserID = "@member:example.org"
	answer             = "the answer"
)

var started = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

func TestHandleInvite(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		inviter id.UserID
		want    bool
	}{
		{name: "admin", inviter: admin, want: true},
		{name: "member", inviter: member, want: false},
		{name: "stranger", inviter: stranger, want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			h := New(access.New(admin), started, &fakeAgent{}, zerolog.Nop())

			got := h.HandleInvite(t.Context(), matrix.Invite{RoomID: "!room:example.org", Inviter: tt.inviter})

			if got != tt.want {
				t.Errorf("HandleInvite() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestHandleEvent(t *testing.T) {
	t.Parallel()
	after := started.Add(time.Second)
	answered := []string{"typing", "reply: " + answer, "stop typing"}
	tests := []struct {
		name      string
		sender    id.UserID
		sent      time.Time
		encrypted bool
		verified  bool
		want      []string
	}{
		{name: "admin after start", sender: admin, sent: after, encrypted: true, verified: true, want: answered},
		{name: "admin at start", sender: admin, sent: started, encrypted: true, verified: true, want: answered},
		{name: "admin before start", sender: admin, sent: started.Add(-time.Second), encrypted: true, verified: true},
		{name: "admin from unverified device", sender: admin, sent: after, encrypted: true, want: []string{"reply: Verify this device to use the bot."}},
		{name: "admin in unencrypted room", sender: admin, sent: after, want: []string{"reply: I only answer in encrypted rooms."}},
		{name: "member", sender: member, sent: after, encrypted: true, verified: true, want: answered},
		{name: "member before start", sender: member, sent: started.Add(-time.Second), encrypted: true, verified: true},
		{name: "member from unverified device", sender: member, sent: after, encrypted: true, want: []string{"reply: Verify this device to use the bot."}},
		{name: "member in unencrypted room", sender: member, sent: after, want: []string{"reply: I only answer in encrypted rooms."}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			a := &fakeAgent{}
			h := New(access.New(admin), started, a, zerolog.Nop())

			r := &recordingReplier{}
			h.HandleEvent(t.Context(), r, matrix.Event{
				RoomID:    "!room:example.org",
				EventID:   "$event",
				ThreadID:  "$event",
				Sender:    tt.sender,
				Sent:      tt.sent,
				Encrypted: tt.encrypted,
				Text:      "hi",
				Verified:  tt.verified,
			})

			if !slices.Equal(r.events, tt.want) {
				t.Errorf("replier events = %q, want %q", r.events, tt.want)
			}
			if wantCalls := len(tt.want) == len(answered); len(a.calls) > 0 != wantCalls {
				t.Errorf("agent calls = %d, want called %v", len(a.calls), wantCalls)
			}
		})
	}
}

func TestHandleEventPassesMessageToAgent(t *testing.T) {
	t.Parallel()
	a := &fakeAgent{}
	h := New(access.New(admin), started, a, zerolog.Nop())
	sent := started.Add(time.Second)

	h.HandleEvent(t.Context(), &recordingReplier{}, matrix.Event{
		RoomID:    "!room:example.org",
		EventID:   "$reply",
		ThreadID:  "$root",
		Sender:    admin,
		Text:      "hello",
		Sent:      sent,
		Encrypted: true,
		Verified:  true,
	})

	want := []agentCall{{
		thread: agent.Thread{RoomID: "!room:example.org", RootID: "$root"},
		msg:    agent.Message{EventID: "$reply", Sender: string(admin), Text: "hello", Sent: sent},
	}}
	if !slices.Equal(a.calls, want) {
		t.Errorf("agent calls = %+v, want %+v", a.calls, want)
	}
}

func TestHandleEventAgentError(t *testing.T) {
	t.Parallel()
	failed := "reply: Something went wrong."
	tests := []struct {
		name string
		err  error
		want []string
	}{
		{name: "refused", err: fmt.Errorf("complete: %w", agent.ErrRefused), want: []string{"typing", "reply: I can't help with that.", "stop typing"}},
		{name: "busy", err: agent.ErrBusy, want: []string{"typing", "stop typing"}},
		{name: "too many rounds", err: fmt.Errorf("complete: %w", agent.ErrTooManyRounds), want: []string{"typing", "reply: That needed too many steps. Try a narrower question.", "stop typing"}},
		{name: "truncated", err: fmt.Errorf("complete: %w", agent.ErrTruncated), want: []string{"typing", failed, "stop typing"}},
		{name: "no answer", err: fmt.Errorf("complete: %w", agent.ErrNoAnswer), want: []string{"typing", failed, "stop typing"}},
		{name: "other", err: errors.New("load history: disk full"), want: []string{"typing", failed, "stop typing"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			h := New(access.New(admin), started, &fakeAgent{err: tt.err}, zerolog.Nop())

			r := &recordingReplier{}
			h.HandleEvent(t.Context(), r, matrix.Event{
				RoomID:    "!room:example.org",
				EventID:   "$event",
				ThreadID:  "$event",
				Sender:    admin,
				Sent:      started,
				Encrypted: true,
				Text:      "hi",
				Verified:  true,
			})

			if !slices.Equal(r.events, tt.want) {
				t.Errorf("replier events = %q, want %q", r.events, tt.want)
			}
		})
	}
}

type agentCall struct {
	thread agent.Thread
	msg    agent.Message
}

// fakeAgent answers through send, or returns err without sending.
type fakeAgent struct {
	err   error
	calls []agentCall
}

func (a *fakeAgent) Answer(ctx context.Context, t agent.Thread, msg agent.Message, send agent.Send) error {
	a.calls = append(a.calls, agentCall{thread: t, msg: msg})
	if a.err != nil {
		return a.err
	}
	return send(ctx, answer)
}

type recordingReplier struct {
	events []string
}

func (r *recordingReplier) Reply(_ context.Context, text string) error {
	r.events = append(r.events, "reply: "+text)
	return nil
}

func (r *recordingReplier) Typing(context.Context) func() {
	r.events = append(r.events, "typing")
	return func() { r.events = append(r.events, "stop typing") }
}

func TestHandleEventSendsNoNoticeOnShutdown(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	h := New(access.New(admin), started, &fakeAgent{err: fmt.Errorf("complete: %w", context.Canceled)}, zerolog.Nop())

	r := &recordingReplier{}
	h.HandleEvent(ctx, r, matrix.Event{
		RoomID:    "!room:example.org",
		EventID:   "$event",
		ThreadID:  "$event",
		Sender:    admin,
		Sent:      started,
		Encrypted: true,
		Text:      "hi",
		Verified:  true,
	})

	if want := []string{"typing", "stop typing"}; !slices.Equal(r.events, want) {
		t.Errorf("replier events = %q, want %q", r.events, want)
	}
}

func TestHandleEventPassesLoggerToAgent(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	a := agentFunc(func(ctx context.Context, _ agent.Thread, _ agent.Message, _ agent.Send) error {
		zerolog.Ctx(ctx).Info().Msg("from agent")
		return nil
	})
	h := New(access.New(admin), started, a, zerolog.New(&buf))

	h.HandleEvent(t.Context(), &recordingReplier{}, matrix.Event{
		RoomID:    "!room:example.org",
		EventID:   "$event",
		ThreadID:  "$event",
		Sender:    admin,
		Sent:      started,
		Encrypted: true,
		Text:      "hi",
		Verified:  true,
	})

	var got struct {
		EventID string `json:"event_id"`
		Sender  string `json:"sender"`
		Message string `json:"message"`
	}
	line, _, _ := strings.Cut(buf.String(), "\n")
	if err := json.Unmarshal([]byte(line), &got); err != nil {
		t.Fatalf("log %q: %v", buf.String(), err)
	}
	if got.Message != "from agent" || got.EventID != "$event" || got.Sender != string(admin) {
		t.Errorf("agent log line = %+v, want the event's fields", got)
	}
}

type agentFunc func(ctx context.Context, t agent.Thread, msg agent.Message, send agent.Send) error

func (f agentFunc) Answer(ctx context.Context, t agent.Thread, msg agent.Message, send agent.Send) error {
	return f(ctx, t, msg, send)
}

func TestHandleEventText(t *testing.T) {
	t.Parallel()
	answered := []string{"typing", "reply: " + answer, "stop typing"}
	tests := []struct {
		name string
		text string
		want []string
	}{
		{name: "empty", text: ""},
		{name: "only whitespace", text: " \n\t "},
		{name: "at the limit", text: strings.Repeat("ä", maxMessageChars), want: answered},
		{name: "over the limit", text: strings.Repeat("ä", maxMessageChars+1), want: []string{"reply: That message is too long."}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			a := &fakeAgent{}
			h := New(access.New(admin), started, a, zerolog.Nop())

			r := &recordingReplier{}
			h.HandleEvent(t.Context(), r, matrix.Event{
				RoomID:    "!room:example.org",
				EventID:   "$event",
				ThreadID:  "$event",
				Sender:    admin,
				Text:      tt.text,
				Sent:      started,
				Encrypted: true,
				Verified:  true,
			})

			if !slices.Equal(r.events, tt.want) {
				t.Errorf("replier events = %q, want %q", r.events, tt.want)
			}
			if wantCalls := tt.want != nil && tt.want[0] == "typing"; len(a.calls) > 0 != wantCalls {
				t.Errorf("agent calls = %d, want called %v", len(a.calls), wantCalls)
			}
		})
	}
}
