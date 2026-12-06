package handler

import (
	"context"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/rs/zerolog"

	"github.com/stoganet/stoga-bot/internal/access"
	"github.com/stoganet/stoga-bot/internal/agent"
	"github.com/stoganet/stoga-bot/internal/matrix"
)

const (
	replyUnverified    = "Verify this device to use the bot."
	replyPlaintext     = "I only answer in encrypted rooms."
	replyRefused       = "I can't help with that."
	replyFailed        = "Something went wrong."
	replyTooLong       = "That message is too long."
	replyTooManyRounds = "That needed too many steps. Try a narrower question."

	maxMessageChars = 4000
)

type Agent interface {
	Answer(ctx context.Context, t agent.Thread, msg agent.Message, send agent.Send) error
}

type Handler struct {
	policy  access.Policy
	started time.Time
	agent   Agent
	log     zerolog.Logger
}

func New(policy access.Policy, started time.Time, a Agent, log zerolog.Logger) Handler {
	return Handler{policy: policy, started: started, agent: a, log: log}
}

func (h Handler) HandleInvite(_ context.Context, inv matrix.Invite) bool {
	return h.policy.AcceptInvite(inv.Inviter)
}

func (h Handler) HandleEvent(ctx context.Context, r matrix.Replier, ev matrix.Event) {
	l := h.log.With().Stringer("room_id", ev.RoomID).Stringer("event_id", ev.EventID).Stringer("sender", ev.Sender).Logger()
	if ev.Sent.Before(h.started) || !h.policy.Answer(ev.Sender) {
		l.Info().Msg("message ignored")
		return
	}
	if strings.TrimSpace(ev.Text) == "" {
		l.Info().Msg("empty message ignored")
		return
	}
	if notice := gate(ev); notice != "" {
		h.reply(ctx, r, l, notice)
		return
	}
	h.answer(ctx, r, l, ev)
}

func (h Handler) answer(ctx context.Context, r matrix.Replier, l zerolog.Logger, ev matrix.Event) {
	stop := r.Typing(ctx)
	defer stop()
	start := time.Now()
	err := h.agent.Answer(l.WithContext(ctx),
		agent.Thread{RoomID: ev.RoomID.String(), RootID: ev.ThreadID.String()},
		agent.Message{EventID: ev.EventID.String(), Sender: ev.Sender.String(), Text: ev.Text, Sent: ev.Sent},
		r.Reply)
	l = l.With().Dur("duration", time.Since(start)).Logger()
	switch {
	case err == nil:
		l.Info().Msg("answered")
	case ctx.Err() != nil:
		// Shutdown cancelled the turn; a notice could not be sent on this ctx anyway.
		l.Info().Err(err).Msg("answer stopped by shutdown")
	case errors.Is(err, agent.ErrBusy):
		l.Info().Msg("thread busy, message kept for the next turn")
	case errors.Is(err, agent.ErrTooManyRounds):
		l.Warn().Err(err).Msg("failed to answer")
		h.reply(ctx, r, l, replyTooManyRounds)
	case errors.Is(err, agent.ErrRefused):
		l.Warn().Err(err).Msg("failed to answer")
		h.reply(ctx, r, l, replyRefused)
	default:
		l.Error().Err(err).Msg("failed to answer")
		h.reply(ctx, r, l, replyFailed)
	}
}

func (h Handler) reply(ctx context.Context, r matrix.Replier, l zerolog.Logger, text string) {
	if err := r.Reply(ctx, text); err != nil {
		l.Error().Err(err).Msg("failed to reply")
		return
	}
	l.Info().Msg("replied")
}

// gate returns the notice for a message the agent must not see, or "" when the agent may answer it.
func gate(ev matrix.Event) string {
	switch {
	case !ev.Encrypted:
		return replyPlaintext
	case !ev.Verified:
		return replyUnverified
	case utf8.RuneCountInString(ev.Text) > maxMessageChars:
		return replyTooLong
	default:
		return ""
	}
}
