package access

import "maunium.net/go/mautrix/id"

type Policy struct {
	admin id.UserID
}

func New(admin id.UserID) Policy {
	return Policy{admin: admin}
}

func (p Policy) AcceptInvite(inviter id.UserID) bool {
	return inviter == p.admin
}

func (p Policy) Answer(sender id.UserID) bool {
	return sender == p.admin
}
