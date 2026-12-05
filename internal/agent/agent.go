package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"go.mau.fi/util/exsync"
)

const (
	// Storing a message must not hang the caller.
	addTimeout = 10 * time.Second
	// The model already answered and was paid for, so storing the turn gets its own deadline.
	storeTimeout = 10 * time.Second
	// The send outlives ctx, so without it a hanging send would keep the thread busy for good.
	sendTimeout = 30 * time.Second
)

var (
	ErrBusy      = errors.New("thread is already answering")
	ErrRefused   = errors.New("model refused to answer")
	ErrTruncated = errors.New("model reply was cut off")
	ErrNoAnswer  = errors.New("model gave no answer")
)

type Thread struct {
	RoomID string
	RootID string
}

// Entry is one stored history item in the model provider's own format, kept byte for byte.
type Entry = json.RawMessage

// Message is what a person wrote. Sender comes from the chat event, never from the model.
type Message struct {
	EventID string
	Sender  string
	Text    string
	Sent    time.Time
}

// Completion.Entry is the model's whole turn as the provider returned it; it goes back unchanged on the next turn.
type Completion struct {
	Entry Entry
	Text  string
}

type Model interface {
	Encode(msgs []Message) (Entry, error)
	Complete(ctx context.Context, entries []Entry) (Completion, error)
}

// Send must reply into the thread, not to one event.
type Send func(ctx context.Context, text string) error

type Store interface {
	AddMessage(ctx context.Context, t Thread, m Message) error
	Load(ctx context.Context, t Thread) ([]Entry, []Message, error)
	AddEntries(ctx context.Context, t Thread, sent []Message, prompt, reply Entry) error
	DeleteMessages(ctx context.Context, t Thread, msgs []Message) error
}

type Agent struct {
	model   Model
	store   Store
	timeout time.Duration
	busy    *exsync.Set[Thread]
}

func New(model Model, store Store, timeout time.Duration) *Agent {
	return &Agent{model: model, store: store, timeout: timeout, busy: exsync.NewSet[Thread]()}
}

// Answer stores msg, then answers the thread's unsent messages in one turn. If the thread is
// already answering it returns ErrBusy, and msg waits to be sent with the thread's next turn.
func (a *Agent) Answer(ctx context.Context, t Thread, msg Message, send Send) error {
	addCtx, cancel := context.WithTimeout(ctx, addTimeout)
	defer cancel()
	if err := a.store.AddMessage(addCtx, t, msg); err != nil {
		return fmt.Errorf("store message: %w", err)
	}
	if !a.busy.Add(t) {
		return ErrBusy
	}
	defer a.busy.Remove(t)
	return a.turn(ctx, t, send)
}

func (a *Agent) turn(ctx context.Context, t Thread, send Send) error {
	turnCtx, cancel := context.WithTimeout(ctx, a.timeout)
	defer cancel()

	entries, unsent, err := a.store.Load(turnCtx, t)
	if err != nil {
		return fmt.Errorf("load history: %w", err)
	}
	if len(unsent) == 0 {
		return nil
	}
	prompt, err := a.model.Encode(unsent)
	if err != nil {
		return fmt.Errorf("encode messages: %w", err)
	}
	completion, err := a.model.Complete(turnCtx, append(entries, prompt))
	storeCtx, cancelStore := context.WithTimeout(context.WithoutCancel(ctx), storeTimeout)
	defer cancelStore()
	if err == nil && (completion.Text == "" || len(completion.Entry) == 0) {
		err = ErrNoAnswer
	}
	// Sending these again would fail the same way with every later message and block the thread for good.
	if errors.Is(err, ErrRefused) || errors.Is(err, ErrTruncated) || errors.Is(err, ErrNoAnswer) {
		if derr := a.store.DeleteMessages(storeCtx, t, unsent); derr != nil {
			return errors.Join(fmt.Errorf("complete: %w", err), fmt.Errorf("delete messages: %w", derr))
		}
	}
	if err != nil {
		return fmt.Errorf("complete: %w", err)
	}
	if err := a.store.AddEntries(storeCtx, t, unsent, prompt, completion.Entry); err != nil {
		return fmt.Errorf("store history: %w", err)
	}
	// The turn is stored as answered, so the reply must still reach the chat when shutdown starts.
	sendCtx, cancelSend := context.WithTimeout(context.WithoutCancel(ctx), sendTimeout)
	defer cancelSend()
	if err := send(sendCtx, completion.Text); err != nil {
		return fmt.Errorf("send reply: %w", err)
	}
	return nil
}
