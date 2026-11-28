package bot

import (
	"testing"
	"time"

	"maunium.net/go/mautrix/id"

	"github.com/stoganet/stoga-bot/internal/access"
	"github.com/stoganet/stoga-bot/internal/matrix"
)

const (
	admin    id.UserID = "@admin:example.org"
	stranger id.UserID = "@stranger:example.org"
)

var started = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

func TestHandleInvite(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		inviter id.UserID
		want    bool
	}{
		{name: "admin", inviter: admin, want: true},
		{name: "stranger", inviter: stranger, want: false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			b := New(access.New(admin), started)

			got := b.HandleInvite(t.Context(), matrix.Invite{RoomID: "!room:example.org", Inviter: tt.inviter})

			if got != tt.want {
				t.Errorf("HandleInvite() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestHandleMessage(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		sender id.UserID
		sent   time.Time
		want   string
	}{
		{name: "admin after start", sender: admin, sent: started.Add(time.Second), want: "Hi, I'm here."},
		{name: "admin at start", sender: admin, sent: started, want: "Hi, I'm here."},
		{name: "admin before start", sender: admin, sent: started.Add(-time.Second), want: ""},
		{name: "stranger", sender: stranger, sent: started.Add(time.Second), want: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			b := New(access.New(admin), started)

			got := b.HandleMessage(t.Context(), matrix.Message{RoomID: "!room:example.org", Sender: tt.sender, Sent: tt.sent})

			if got != tt.want {
				t.Errorf("HandleMessage() = %q, want %q", got, tt.want)
			}
		})
	}
}
