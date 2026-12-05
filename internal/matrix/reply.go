package matrix

import (
	"context"
	"fmt"
	"sync"

	"github.com/rs/zerolog"
	"go.mau.fi/util/exsync"
	"maunium.net/go/mautrix"
	"maunium.net/go/mautrix/crypto"
	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/id"
)

type replier struct {
	cli    *mautrix.Client
	keys   *roomKeys
	typing *typingNotices
	ev     Event
}

func (r replier) Reply(ctx context.Context, text string) error {
	roomID := r.ev.RoomID
	unlock, err := r.keys.lock(ctx, roomID)
	if err != nil {
		return err
	}
	defer unlock()
	if err := r.keys.refresh(ctx, roomID); err != nil {
		return err
	}
	content := &event.MessageEventContent{
		MsgType:   event.MsgNotice,
		Body:      text,
		RelatesTo: (&event.RelatesTo{}).SetThread(r.ev.ThreadID, r.ev.EventID),
	}
	if _, err := r.cli.SendMessageEvent(ctx, roomID, event.EventMessage, content); err != nil {
		return fmt.Errorf("send: %w", err)
	}
	return nil
}

func (r replier) Typing(ctx context.Context) func() {
	return r.typing.start(ctx, r.ev.RoomID)
}

// roomKeys makes sure only trusted devices hold a room's current key.
type roomKeys struct {
	cli  *mautrix.Client
	mach *crypto.OlmMachine
	log  zerolog.Logger
	// locks keep one reply's refresh from removing the key another reply in the room is encrypting with.
	// The map only grows, but the bot is in few rooms.
	mu    sync.Mutex
	locks map[id.RoomID]exsync.ChanMutex
}

// lock holds the room until unlock is called, or returns ctx's error if ctx ends first. Hold it from refresh until the message is sent.
func (k *roomKeys) lock(ctx context.Context, roomID id.RoomID) (unlock func(), err error) {
	k.mu.Lock()
	l, ok := k.locks[roomID]
	if !ok {
		if k.locks == nil {
			k.locks = map[id.RoomID]exsync.ChanMutex{}
		}
		l = exsync.NewChanMutex()
		k.locks[roomID] = l
	}
	k.mu.Unlock()
	if !l.Lock(ctx) {
		return nil, fmt.Errorf("wait for room lock: %w", ctx.Err())
	}
	return l.Unlock, nil
}

// refresh removes the room's key when the wrong devices hold it, so the next message makes a new one.
func (k *roomKeys) refresh(ctx context.Context, roomID id.RoomID) error {
	missing, err := k.missing(ctx, roomID)
	if err != nil {
		k.log.Warn().Err(err).Stringer("room_id", roomID).Msg("failed to check room key, making a new one")
		missing = true
	}
	if !missing {
		return nil
	}
	if err := k.mach.CryptoStore.RemoveOutboundGroupSession(ctx, roomID); err != nil {
		// The old key may be held by a device that must not read the reply.
		return fmt.Errorf("reset room key: %w", err)
	}
	return nil
}

// mautrix makes a new key when a device is added or removed, not when one is verified later.
func (k *roomKeys) missing(ctx context.Context, roomID id.RoomID) (bool, error) {
	session, err := k.mach.CryptoStore.GetOutboundGroupSession(ctx, roomID)
	if err != nil {
		return false, fmt.Errorf("get room key: %w", err)
	}
	if session == nil {
		return false, nil
	}
	members, err := k.cli.StateStore.GetRoomJoinedOrInvitedMembers(ctx, roomID)
	if err != nil {
		return false, fmt.Errorf("get members: %w", err)
	}
	for _, user := range members {
		devices, err := k.mach.CryptoStore.GetDevices(ctx, user)
		if err != nil {
			return false, fmt.Errorf("get devices of %s: %w", user, err)
		}
		// nil means mautrix has not loaded the list yet. A new key makes it load the list and share.
		if devices == nil {
			return true, nil
		}
		for _, dev := range devices {
			if user == k.cli.UserID && dev.DeviceID == k.cli.DeviceID {
				continue
			}
			// A failed lookup counts as untrusted, as mautrix does when it shares the key.
			trust, _ := k.mach.ResolveTrustContext(ctx, dev)
			shared, err := k.mach.CryptoStore.IsOutboundGroupSessionShared(ctx, user, dev.IdentityKey, session.ID())
			if err != nil {
				return false, fmt.Errorf("check room key of %s: %w", dev.DeviceID, err)
			}
			// A device that is no longer trusted must not keep reading with the current key.
			if trusted := trust >= k.mach.SendKeysMinTrust; trusted != shared {
				return true, nil
			}
		}
	}
	return false, nil
}
