package agent

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/stoganet/stoga-bot/internal/history"
)

const (
	// The model already answered and was paid for, so storing the turn gets its own deadline.
	storeTimeout = 10 * time.Second
	// Without it, a hanging send would keep the thread busy until ctx ends.
	sendTimeout = 30 * time.Second
)

var (
	ErrRefused   = errors.New("model refused to answer")
	ErrTruncated = errors.New("model reply was cut off")
)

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

// Send must reply into the thread, not to one event: a batch is answered through the first caller's Send.
type Send func(ctx context.Context, text string) error

type History interface {
	Load(ctx context.Context, t history.Thread) ([]history.Entry, error)
	Append(ctx context.Context, t history.Thread, entries ...history.Entry) error
}

type Agent struct {
	model   Model
	history History
	timeout time.Duration

	mu sync.Mutex
	// A thread is busy while it has an entry; the entry holds messages that arrived meanwhile.
	busy map[history.Thread][]Message
}

func New(model Model, h History, timeout time.Duration) *Agent {
	return &Agent{model: model, history: h, timeout: timeout, busy: map[history.Thread][]Message{}}
}

// Answer replies through send. If the thread is already answering, msg is answered together with
// the other messages that arrive meanwhile, in one turn after the current one. ctx must live as long
// as the bot, not one message: a batch runs on the ctx of the call that started it.
func (a *Agent) Answer(ctx context.Context, t history.Thread, msg Message, send Send) error {
	if !a.claim(t, msg) {
		return nil
	}
	defer a.releaseOnPanic(t)

	msgs := []Message{msg}
	for {
		err := a.turn(ctx, t, msgs, send)
		var more bool
		if msgs, more = a.takeWaiting(t, err); !more {
			return err
		}
	}
}

// claim marks the thread busy. If it already is, msg waits for the running call's next turn.
func (a *Agent) claim(t history.Thread, msg Message) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if waiting, busy := a.busy[t]; busy {
		a.busy[t] = append(waiting, msg)
		return false
	}
	a.busy[t] = nil
	return true
}

// takeWaiting frees the thread under the same lock as the check, so no message is added in between and lost.
func (a *Agent) takeWaiting(t history.Thread, err error) ([]Message, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	waiting := a.busy[t]
	if err != nil || len(waiting) == 0 {
		delete(a.busy, t)
		return nil, false
	}
	a.busy[t] = nil
	return waiting, true
}

// releaseOnPanic frees the thread when a turn panics, or its later messages would wait forever.
func (a *Agent) releaseOnPanic(t history.Thread) {
	if r := recover(); r != nil {
		a.mu.Lock()
		delete(a.busy, t)
		a.mu.Unlock()
		panic(r)
	}
}

func (a *Agent) turn(ctx context.Context, t history.Thread, msgs []Message, send Send) error {
	turnCtx, cancel := context.WithTimeout(ctx, a.timeout)
	defer cancel()

	entries, err := a.history.Load(turnCtx, t)
	if err != nil {
		return fmt.Errorf("load history: %w", err)
	}
	entry, err := a.model.Encode(msgs)
	if err != nil {
		return fmt.Errorf("encode messages: %w", err)
	}
	completion, err := a.model.Complete(turnCtx, append(entries, entry))
	if err != nil {
		return fmt.Errorf("complete: %w", err)
	}
	if completion.Text == "" || len(completion.Entry) == 0 {
		return errors.New("complete: completion has no text or no entry")
	}
	storeCtx, cancelStore := context.WithTimeout(context.WithoutCancel(ctx), storeTimeout)
	defer cancelStore()
	if err := a.history.Append(storeCtx, t, entry, completion.Entry); err != nil {
		return fmt.Errorf("store history: %w", err)
	}
	sendCtx, cancelSend := context.WithTimeout(ctx, sendTimeout)
	defer cancelSend()
	if err := send(sendCtx, completion.Text); err != nil {
		return fmt.Errorf("send reply: %w", err)
	}
	return nil
}
