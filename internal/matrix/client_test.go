package matrix

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/rs/zerolog"
	"maunium.net/go/mautrix"
	"maunium.net/go/mautrix/crypto"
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

const (
	bot      id.UserID   = "@bot:example.org"
	botPhone id.DeviceID = "BOTDEVICE"
	alice    id.UserID   = "@alice:example.org"
	stranger id.UserID   = "@stranger:example.org"
)

type replyHandler struct{}

func (replyHandler) HandleInvite(context.Context, Invite) bool { return true }

func (replyHandler) HandleEvent(ctx context.Context, r Replier, _ Event) {
	// The tests check what reached the homeserver, not the error.
	_ = r.Reply(ctx, "hi")
}

type failingReset struct{ *crypto.MemoryStore }

func (failingReset) RemoveOutboundGroupSession(context.Context, id.RoomID) error {
	return errors.New("database is locked")
}

type failingDevices struct{ *crypto.MemoryStore }

func (failingDevices) GetDevices(context.Context, id.UserID) (map[id.DeviceID]*id.Device, error) {
	return nil, errors.New("database is locked")
}

type failingTrust struct{ *crypto.MemoryStore }

func (failingTrust) GetCrossSigningKeys(context.Context, id.UserID) (map[id.CrossSigningUsage]id.CrossSigningKey, error) {
	return nil, errors.New("database is locked")
}

type testDevice struct {
	user     id.UserID
	id       id.DeviceID
	verified bool
	hasKey   bool
}

// The returned flag is set once a reply reaches the homeserver.
func newKeyRoom(t *testing.T, store crypto.Store, devices []testDevice) (*dispatcher, *atomic.Bool) {
	t.Helper()
	ctx := t.Context()
	var sent atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		sent.Store(true)
		_, _ = w.Write([]byte(`{"event_id":"$reply"}`))
	}))
	t.Cleanup(srv.Close)
	cli, err := mautrix.NewClient(srv.URL, bot, "token")
	if err != nil {
		t.Fatal(err)
	}
	cli.DeviceID = botPhone
	states := mautrix.NewMemoryStateStore()
	cli.StateStore = states
	for _, user := range []id.UserID{bot, alice} {
		if err := states.SetMembership(ctx, room, user, event.MembershipJoin); err != nil {
			t.Fatal(err)
		}
	}
	log := zerolog.Nop()
	mach := crypto.NewOlmMachine(cli, &log, store, states.(crypto.StateStore))
	mach.SendKeysMinTrust = id.TrustStateCrossSignedTOFU

	session, err := crypto.NewOutboundGroupSession(room, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	session.Shared = true
	if err := store.AddOutboundGroupSession(ctx, session); err != nil {
		t.Fatal(err)
	}
	byUser := map[id.UserID]map[id.DeviceID]*id.Device{bot: {}, alice: {}}
	for _, dev := range devices {
		d := &id.Device{UserID: dev.user, DeviceID: dev.id, IdentityKey: id.IdentityKey("key-" + dev.id)}
		if dev.verified {
			d.Trust = id.TrustStateVerified
		}
		if byUser[dev.user] == nil {
			byUser[dev.user] = map[id.DeviceID]*id.Device{}
		}
		byUser[dev.user][dev.id] = d
		if dev.hasKey {
			if err := store.MarkOutboundGroupSessionShared(ctx, dev.user, d.IdentityKey, session.ID()); err != nil {
				t.Fatal(err)
			}
		}
	}
	for user, devices := range byUser {
		if err := store.PutDevices(ctx, user, devices); err != nil {
			t.Fatal(err)
		}
	}
	return &dispatcher{cli: cli, mach: mach, h: replyHandler{}, log: zerolog.Nop()}, &sent
}

func TestDispatcherReplacesMissingKey(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		noKey    bool
		unloaded bool
		devices  []testDevice
		wantNew  bool
	}{
		{name: "no room key yet", noKey: true, devices: []testDevice{{user: alice, id: "PHONE", verified: true}}, wantNew: false},
		{name: "verified device has key", devices: []testDevice{{user: alice, id: "PHONE", verified: true, hasKey: true}}, wantNew: false},
		{name: "verified device lacks key", devices: []testDevice{
			{user: alice, id: "PHONE", verified: true, hasKey: true},
			{user: alice, id: "LAPTOP", verified: true},
		}, wantNew: true},
		{name: "unverified device lacks key", devices: []testDevice{{user: alice, id: "PHONE"}}, wantNew: false},
		{name: "unverified device has key", devices: []testDevice{{user: alice, id: "PHONE", hasKey: true}}, wantNew: true},
		{name: "bot's own device lacks key", devices: []testDevice{{user: bot, id: botPhone, verified: true}}, wantNew: false},
		{name: "non-member's device lacks key", devices: []testDevice{{user: stranger, id: "PHONE", verified: true}}, wantNew: false},
		{name: "member's devices not loaded yet", unloaded: true, wantNew: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			store := crypto.NewMemoryStore(nil)
			d, _ := newKeyRoom(t, store, tt.devices)
			if tt.noKey {
				if err := store.RemoveOutboundGroupSession(ctx, room); err != nil {
					t.Fatal(err)
				}
			}
			if tt.unloaded {
				delete(store.Devices, alice)
			}

			d.message(ctx, Event{RoomID: room, Sent: joined})

			after, err := store.GetOutboundGroupSession(ctx, room)
			if err != nil {
				t.Fatal(err)
			}
			if gotNew := !tt.noKey && after == nil; gotNew != tt.wantNew {
				t.Errorf("key replaced = %v, want %v", gotNew, tt.wantNew)
			}
		})
	}
}

func TestDispatcherSkipsReplyWhenResetFails(t *testing.T) {
	t.Parallel()
	d, sent := newKeyRoom(t, failingReset{crypto.NewMemoryStore(nil)}, []testDevice{{user: alice, id: "PHONE", hasKey: true}})

	d.message(t.Context(), Event{RoomID: room, Sent: joined})

	if sent.Load() {
		t.Error("reply sent with a key an unverified device holds")
	}
}

func TestDispatcherReplacesKeyWhenCheckFails(t *testing.T) {
	t.Parallel()
	store := failingDevices{crypto.NewMemoryStore(nil)}
	d, sent := newKeyRoom(t, store, nil)

	d.message(t.Context(), Event{RoomID: room, Sent: joined})

	if after, err := store.GetOutboundGroupSession(t.Context(), room); err != nil || after != nil {
		t.Errorf("room key = %v, %v; want replaced", after, err)
	}
	if !sent.Load() {
		t.Error("reply not sent")
	}
}

func TestDispatcherTreatsFailedTrustLookupAsUntrusted(t *testing.T) {
	t.Parallel()
	store := failingTrust{crypto.NewMemoryStore(nil)}
	d, _ := newKeyRoom(t, store, []testDevice{{user: alice, id: "PHONE"}})

	d.message(t.Context(), Event{RoomID: room, Sent: joined})

	if after, err := store.GetOutboundGroupSession(t.Context(), room); err != nil || after == nil {
		t.Errorf("room key = %v, %v; want kept", after, err)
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

func TestReplyGoesIntoThread(t *testing.T) {
	t.Parallel()
	var body []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/send/m.room.message/") {
			var err error
			if body, err = io.ReadAll(r.Body); err != nil {
				t.Error(err)
			}
		}
		_, _ = w.Write([]byte(`{"event_id":"$reply"}`))
	}))
	t.Cleanup(srv.Close)
	cli, err := mautrix.NewClient(srv.URL, bot, "token")
	if err != nil {
		t.Fatal(err)
	}
	cli.StateStore = mautrix.NewMemoryStateStore()
	log := zerolog.Nop()
	store := crypto.NewMemoryStore(nil)
	mach := crypto.NewOlmMachine(cli, &log, store, cli.StateStore.(crypto.StateStore))
	r := replier{d: &dispatcher{cli: cli, mach: mach, log: log}, ev: Event{RoomID: room, EventID: "$msg", ThreadID: "$root"}}

	if err := r.Reply(t.Context(), "hi"); err != nil {
		t.Fatal(err)
	}

	var got event.MessageEventContent
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatalf("decode sent event %q: %v", body, err)
	}
	if got.MsgType != event.MsgNotice || got.Body != "hi" {
		t.Errorf("sent %s %q, want notice %q", got.MsgType, got.Body, "hi")
	}
	if root, to := got.RelatesTo.GetThreadParent(), got.RelatesTo.GetReplyTo(); root != "$root" || to != "$msg" {
		t.Errorf("sent into thread %q replying to %q, want thread $root replying to $msg", root, to)
	}
}

// The returned channel gets each typing notice the homeserver receives, in order.
// Call it inside a synctest bubble.
func newTypingRoom(t *testing.T) (*dispatcher, chan bool) {
	t.Helper()
	notices := make(chan bool, 10)
	srv := httptest.NewTestServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req mautrix.ReqTyping
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
		}
		notices <- req.Typing
		_, _ = w.Write([]byte(`{}`))
	}))
	// Client sets srv.URL.
	httpClient := srv.Client()
	cli, err := mautrix.NewClient(srv.URL, bot, "token")
	if err != nil {
		t.Fatal(err)
	}
	cli.Client = httpClient
	return &dispatcher{cli: cli, log: zerolog.New(zerolog.NewTestWriter(t)), typing: map[id.RoomID]*typing{}}, notices
}

// received returns the notices that reached the homeserver so far.
func received(notices chan bool) []bool {
	synctest.Wait()
	var got []bool
	for {
		select {
		case n := <-notices:
			got = append(got, n)
		default:
			return got
		}
	}
}

func TestTypingSharedInRoom(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		d, notices := newTypingRoom(t)
		r := replier{d: d, ev: Event{RoomID: room}}

		stopA := r.Typing(t.Context())
		stopB := r.Typing(t.Context())
		started := received(notices)
		stopA()
		stopA()
		afterA := received(notices)
		stopB()
		d.wg.Wait()
		afterB := received(notices)

		if want := []bool{true}; !slices.Equal(started, want) {
			t.Errorf("notices at start = %v, want %v", started, want)
		}
		if len(afterA) != 0 {
			t.Errorf("notices while another handler still answers = %v, want none", afterA)
		}
		if want := []bool{false}; !slices.Equal(afterB, want) {
			t.Errorf("notices after last stop = %v, want %v", afterB, want)
		}
	})
}

func TestTypingRefreshes(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		d, notices := newTypingRoom(t)
		r := replier{d: d, ev: Event{RoomID: room}}

		stop := r.Typing(t.Context())
		time.Sleep(typingRefresh)
		got := received(notices)
		stop()
		d.wg.Wait()

		if want := []bool{true, true}; !slices.Equal(got, want) {
			t.Errorf("notices after %v = %v, want %v", typingRefresh, got, want)
		}
	})
}

func TestTypingRestartAfterStop(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		d, notices := newTypingRoom(t)
		r := replier{d: d, ev: Event{RoomID: room}}

		stop := r.Typing(t.Context())
		synctest.Wait()
		stop()
		stop = r.Typing(t.Context())
		synctest.Wait()
		stop()
		d.wg.Wait()

		if got, want := received(notices), []bool{true, false, true, false}; !slices.Equal(got, want) {
			t.Errorf("typing notices = %v, want %v", got, want)
		}
	})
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
