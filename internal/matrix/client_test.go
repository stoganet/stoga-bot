package matrix

import (
	"context"
	"testing"
	"time"

	"github.com/rs/zerolog"
	"maunium.net/go/mautrix/id"
)

const room id.RoomID = "!room:example.org"

var joined = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

type recordingHandler struct {
	got []Message
}

func (h *recordingHandler) HandleInvite(context.Context, Invite) bool { return true }

func (h *recordingHandler) HandleMessage(_ context.Context, msg Message) string {
	h.got = append(h.got, msg)
	return ""
}

func TestDispatcherSkipsHistory(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name       string
		accepted   bool
		joinEvents []time.Time
		sent       time.Time
		wantPassed bool
	}{
		{name: "join event not seen yet", accepted: true, sent: joined.Add(time.Second), wantPassed: false},
		{name: "sent before join", accepted: true, joinEvents: []time.Time{joined}, sent: joined.Add(-time.Second), wantPassed: false},
		{name: "sent after join", accepted: true, joinEvents: []time.Time{joined}, sent: joined.Add(time.Second), wantPassed: true},
		{name: "later join event keeps first cutoff", accepted: true, joinEvents: []time.Time{joined, joined.Add(10 * time.Second)}, sent: joined.Add(5 * time.Second), wantPassed: true},
		{name: "room not joined this run", sent: joined.Add(-time.Hour), wantPassed: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			h := &recordingHandler{}
			d := &dispatcher{h: h, log: zerolog.Nop(), joined: map[id.RoomID]time.Time{}}
			if tt.accepted {
				d.joined[room] = time.Time{}
			}
			for _, at := range tt.joinEvents {
				d.joinedAt(room, at)
			}

			d.message(t.Context(), Message{RoomID: room, Sent: tt.sent})

			if passed := len(h.got) == 1; passed != tt.wantPassed {
				t.Errorf("message passed to handler = %v, want %v", passed, tt.wantPassed)
			}
		})
	}
}
