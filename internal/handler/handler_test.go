package handler

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/rs/zerolog"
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
			h := New(access.New(admin), started, zerolog.Nop())

			got := h.HandleInvite(t.Context(), matrix.Invite{RoomID: "!room:example.org", Inviter: tt.inviter})

			if got != tt.want {
				t.Errorf("HandleInvite() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestHandleEvent(t *testing.T) {
	t.Parallel()
	after := started.Add(time.Second)
	tests := []struct {
		name      string
		sender    id.UserID
		sent      time.Time
		encrypted bool
		verified  bool
		want      string
	}{
		{name: "admin after start", sender: admin, sent: after, encrypted: true, verified: true, want: "Hi, I'm here."},
		{name: "admin at start", sender: admin, sent: started, encrypted: true, verified: true, want: "Hi, I'm here."},
		{name: "admin before start", sender: admin, sent: started.Add(-time.Second), encrypted: true, verified: true, want: ""},
		{name: "admin from unverified device", sender: admin, sent: after, encrypted: true, want: "Verify this device to use the bot."},
		{name: "admin in unencrypted room", sender: admin, sent: after, want: "I only answer in encrypted rooms."},
		{name: "stranger", sender: stranger, sent: after, encrypted: true, verified: true, want: ""},
		{name: "stranger from unverified device", sender: stranger, sent: after, encrypted: true, want: ""},
		{name: "stranger in unencrypted room", sender: stranger, sent: after, want: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			h := New(access.New(admin), started, zerolog.Nop())

			r := &recordingReplier{}
			h.HandleEvent(t.Context(), r, matrix.Event{
				RoomID:    "!room:example.org",
				Sender:    tt.sender,
				Sent:      tt.sent,
				Encrypted: tt.encrypted,
				Verified:  tt.verified,
			})

			var want []string
			if tt.want != "" {
				want = []string{tt.want}
			}
			if !slices.Equal(r.replies, want) {
				t.Errorf("replies = %q, want %q", r.replies, want)
			}
		})
	}
}

type recordingReplier struct {
	replies []string
}

func (r *recordingReplier) Reply(_ context.Context, text string) error {
	r.replies = append(r.replies, text)
	return nil
}

func (r *recordingReplier) Typing(context.Context) func() { return func() {} }
