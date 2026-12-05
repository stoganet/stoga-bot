package handler

import (
	"context"
	"time"

	"github.com/rs/zerolog"

	"github.com/stoganet/stoga-bot/internal/access"
	"github.com/stoganet/stoga-bot/internal/matrix"
)

const (
	reply           = "Hi, I'm here."
	replyUnverified = "Verify this device to use the bot."
	replyPlaintext  = "I only answer in encrypted rooms."
)

type Handler struct {
	policy  access.Policy
	started time.Time
	log     zerolog.Logger
}

func New(policy access.Policy, started time.Time, log zerolog.Logger) Handler {
	return Handler{policy: policy, started: started, log: log}
}

func (h Handler) HandleInvite(_ context.Context, inv matrix.Invite) bool {
	return h.policy.AcceptInvite(inv.Inviter)
}

func (h Handler) HandleEvent(ctx context.Context, r matrix.Replier, ev matrix.Event) {
	l := h.log.With().Stringer("room_id", ev.RoomID).Stringer("event_id", ev.EventID).Stringer("sender", ev.Sender).Logger()
	text := h.reply(ev)
	if text == "" {
		l.Info().Msg("message ignored")
		return
	}
	if err := r.Reply(ctx, text); err != nil {
		l.Error().Err(err).Msg("failed to reply")
		return
	}
	l.Info().Msg("replied")
}

func (h Handler) reply(ev matrix.Event) string {
	switch {
	case ev.Sent.Before(h.started) || !h.policy.Answer(ev.Sender):
		return ""
	case !ev.Encrypted:
		return replyPlaintext
	case !ev.Verified:
		return replyUnverified
	default:
		return reply
	}
}
