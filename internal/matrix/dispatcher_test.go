package matrix

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rs/zerolog"
	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/id"
)

const room id.RoomID = "!room:example.org"

var joined = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

type recordingHandler struct {
	got []Event
}

func (h *recordingHandler) HandleInvite(context.Context, Invite) bool { return true }

func (h *recordingHandler) HandleEvent(_ context.Context, _ Replier, ev Event) {
	h.got = append(h.got, ev)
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

			d.message(t.Context(), Event{RoomID: room, Sent: tt.sent})

			if passed := len(h.got) == 1; passed != tt.wantPassed {
				t.Errorf("message passed to handler = %v, want %v", passed, tt.wantPassed)
			}
		})
	}
}

func TestToEvent(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name       string
		content    event.MessageEventContent
		wantThread id.EventID
		wantText   string
	}{
		{name: "outside a thread", content: event.MessageEventContent{MsgType: event.MsgText, Body: "hello"}, wantThread: "$msg", wantText: "hello"},
		{name: "in a thread", content: event.MessageEventContent{
			MsgType:   event.MsgText,
			Body:      "hello",
			RelatesTo: (&event.RelatesTo{}).SetThread("$root", "$prev"),
		}, wantThread: "$root", wantText: "hello"},
		{name: "reply outside a thread", content: event.MessageEventContent{
			MsgType:       event.MsgText,
			Body:          "> <@alice:example.org> earlier\n\nhello",
			Format:        event.FormatHTML,
			FormattedBody: "<mx-reply>earlier</mx-reply>hello",
			RelatesTo:     (&event.RelatesTo{}).SetReplyTo("$earlier"),
		}, wantThread: "$msg", wantText: "hello"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			evt := &event.Event{RoomID: room, ID: "$msg", Sender: alice}

			got := toEvent(evt, &tt.content)

			if got.ThreadID != tt.wantThread || got.Text != tt.wantText {
				t.Errorf("toEvent() thread, text = %q, %q; want %q, %q", got.ThreadID, got.Text, tt.wantThread, tt.wantText)
			}
		})
	}
}

func TestDispatcherStartsNothingAfterClose(t *testing.T) {
	t.Parallel()
	d := &dispatcher{closed: true}
	var ran atomic.Bool

	d.start(func() { ran.Store(true) })
	d.wg.Wait()

	if ran.Load() {
		t.Error("handler started after Run stopped waiting")
	}
}

type panicHandler struct{ replyHandler }

func (panicHandler) HandleEvent(context.Context, Replier, Event) { panic("bug") }

func TestDispatcherSurvivesHandlerPanic(t *testing.T) {
	t.Parallel()
	d := &dispatcher{h: panicHandler{}, log: zerolog.Nop()}

	d.start(func() { d.message(t.Context(), Event{RoomID: room}) })
	d.wg.Wait()
}
