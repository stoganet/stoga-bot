package bot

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

type Bot struct {
	policy  access.Policy
	started time.Time
}

func New(policy access.Policy, started time.Time) Bot {
	return Bot{policy: policy, started: started}
}

func (b Bot) HandleInvite(_ context.Context, inv matrix.Invite) bool {
	return b.policy.AcceptInvite(inv.Inviter)
}

func (b Bot) HandleMessage(_ context.Context, msg matrix.Message) string {
	switch {
	case msg.Sent.Before(b.started) || !b.policy.Answer(msg.Sender):
		return ""
	case !msg.Encrypted:
		return replyPlaintext
	case !msg.Verified:
		return replyUnverified
	default:
		return reply
	}
}
