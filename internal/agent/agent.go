package agent

import (
	"context"
	"errors"
	"fmt"
	"time"

	"go.mau.fi/util/exsync"

	"github.com/stoganet/stoga-bot/internal/history"
)

// The model already answered and was paid for, so storing the turn gets its own deadline.
const storeTimeout = 10 * time.Second

// Message is what a person wrote. Sender comes from the chat event, never from the model.
type Message struct {
	Sender string
	Text   string
	Sent   time.Time
}

// Completion.Entry is the model's whole turn as the provider returned it; it goes back unchanged on the next turn.
type Completion struct {
	Entry history.Entry
	Text  string
}

type Model interface {
	Encode(msgs []Message) (history.Entry, error)
	Complete(ctx context.Context, entries []history.Entry) (Completion, error)
}

type History interface {
	Load(ctx context.Context, t history.Thread) ([]history.Entry, error)
	Append(ctx context.Context, t history.Thread, entries ...history.Entry) error
}

type Agent struct {
	model   Model
	history History
	timeout time.Duration
	locks   exsync.KeyedMutex[history.Thread]
}

func New(model Model, h History, timeout time.Duration) *Agent {
	return &Agent{model: model, history: h, timeout: timeout}
}

func (a *Agent) Answer(ctx context.Context, t history.Thread, msg Message) (string, error) {
	defer a.locks.WithLock(t)()
	ctx, cancel := context.WithTimeout(ctx, a.timeout)
	defer cancel()

	entries, err := a.history.Load(ctx, t)
	if err != nil {
		return "", fmt.Errorf("load history: %w", err)
	}
	entry, err := a.model.Encode([]Message{msg})
	if err != nil {
		return "", fmt.Errorf("encode message: %w", err)
	}
	completion, err := a.model.Complete(ctx, append(entries, entry))
	if err != nil {
		return "", fmt.Errorf("complete: %w", err)
	}
	if completion.Text == "" || len(completion.Entry) == 0 {
		return "", errors.New("complete: completion has no text or no entry")
	}
	storeCtx, cancelStore := context.WithTimeout(context.WithoutCancel(ctx), storeTimeout)
	defer cancelStore()
	if err := a.history.Append(storeCtx, t, entry, completion.Entry); err != nil {
		return "", fmt.Errorf("store history: %w", err)
	}
	return completion.Text, nil
}
