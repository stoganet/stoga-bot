package matrix

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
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

func (h *recordingHandler) HandleEvent(_ context.Context, ev Event) string {
	h.got = append(h.got, ev)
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

func (replyHandler) HandleEvent(context.Context, Event) string { return "hi" }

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
