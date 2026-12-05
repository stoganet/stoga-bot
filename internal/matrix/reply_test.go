package matrix

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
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
	return &dispatcher{cli: cli, h: replyHandler{}, log: zerolog.Nop(), keys: &roomKeys{cli: cli, mach: mach, log: zerolog.Nop()}}, &sent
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
	r := replier{cli: cli, keys: &roomKeys{cli: cli, mach: mach, log: log}, ev: Event{RoomID: room, EventID: "$msg", ThreadID: "$root"}}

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

func TestRoomLockStopsWaitingWhenCtxEnds(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		var k roomKeys
		unlock, err := k.lock(t.Context(), "!busy:example.org")
		if err != nil {
			t.Fatalf("lock() error = %v", err)
		}

		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		if _, err := k.lock(ctx, "!busy:example.org"); !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("lock() on a held room error = %v, want %v", err, context.DeadlineExceeded)
		}
		unlockOther, err := k.lock(t.Context(), "!other:example.org")
		if err != nil {
			t.Fatalf("lock() on another room error = %v", err)
		}
		unlockOther()

		unlock()
		unlock, err = k.lock(t.Context(), "!busy:example.org")
		if err != nil {
			t.Fatalf("lock() after unlock error = %v", err)
		}
		unlock()
	})
}

func TestReplyStopsWaitingForRoomLock(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		keys := &roomKeys{}
		unlock, err := keys.lock(t.Context(), "!room:example.org")
		if err != nil {
			t.Fatalf("lock() error = %v", err)
		}
		defer unlock()
		// No client: a Reply that went on to refresh or send would panic.
		r := replier{keys: keys, ev: Event{RoomID: "!room:example.org"}}

		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		if err := r.Reply(ctx, "hi"); !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("Reply() error = %v, want %v", err, context.DeadlineExceeded)
		}
	})
}
