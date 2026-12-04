package handler

import (
	"context"
	"time"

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
}

func New(policy access.Policy, started time.Time) Handler {
	return Handler{policy: policy, started: started}
}

func (h Handler) HandleInvite(_ context.Context, inv matrix.Invite) bool {
	return h.policy.AcceptInvite(inv.Inviter)
}

func (h Handler) HandleEvent(_ context.Context, ev matrix.Event) string {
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
