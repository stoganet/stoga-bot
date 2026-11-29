package bot

import (
	"context"
	"time"

	"github.com/stoganet/stoga-bot/internal/access"
	"github.com/stoganet/stoga-bot/internal/matrix"
)

const reply = "Hi, I'm here."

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
	if msg.Sent.Before(b.started) || !b.policy.Answer(msg.Sender) {
		return ""
	}
	return reply
}
