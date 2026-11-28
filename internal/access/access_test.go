package access

import (
	"testing"

	"maunium.net/go/mautrix/id"
)

const (
	admin    id.UserID = "@admin:example.org"
	stranger id.UserID = "@stranger:example.org"
)

func TestPolicy(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name       string
		sender     id.UserID
		wantInvite bool
		wantAnswer bool
	}{
		{name: "admin", sender: admin, wantInvite: true, wantAnswer: true},
		{name: "stranger", sender: stranger},
		{name: "admin localpart on another server", sender: "@admin:evil.example"},
		{name: "empty sender", sender: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			p := New(admin)

			if got := p.AcceptInvite(tt.sender); got != tt.wantInvite {
				t.Errorf("AcceptInvite(%q) = %v, want %v", tt.sender, got, tt.wantInvite)
			}
			if got := p.Answer(tt.sender); got != tt.wantAnswer {
				t.Errorf("Answer(%q) = %v, want %v", tt.sender, got, tt.wantAnswer)
			}
		})
	}
}
