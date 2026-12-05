package matrix

import (
	"context"
	"sync"
	"time"

	"github.com/rs/zerolog"
	"maunium.net/go/mautrix/id"
)

const (
	typingTimeout      = 30 * time.Second
	typingRefresh      = 20 * time.Second
	typingClearTimeout = 5 * time.Second
)

// sendTyping matches mautrix.Client.UserTyping without its response.
type sendTyping func(ctx context.Context, roomID id.RoomID, typing bool, timeout time.Duration) error

// typingNotices keeps one typing notice per room, shared by every handler answering in that room.
type typingNotices struct {
	send sendTyping
	log  zerolog.Logger
	wg   sync.WaitGroup

	mu    sync.Mutex
	rooms map[id.RoomID]*roomTyping
}

type roomTyping struct {
	users  int
	cancel context.CancelFunc
	done   chan struct{}
}

func newTypingNotices(send sendTyping, log zerolog.Logger) *typingNotices {
	return &typingNotices{send: send, log: log, rooms: map[id.RoomID]*roomTyping{}}
}

func (n *typingNotices) start(ctx context.Context, roomID id.RoomID) (stop func()) {
	n.mu.Lock()
	defer n.mu.Unlock()
	t := n.rooms[roomID]
	if t == nil || t.users == 0 {
		t = n.run(ctx, roomID, t)
		n.rooms[roomID] = t
	}
	t.users++
	return sync.OnceFunc(func() {
		n.mu.Lock()
		defer n.mu.Unlock()
		if t.users--; t.users == 0 {
			t.cancel()
		}
	})
}

func (n *typingNotices) run(ctx context.Context, roomID id.RoomID, prev *roomTyping) *roomTyping {
	// The loop is shared by the room, so only the last stop ends it, not the first caller's ctx.
	ctx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	t := &roomTyping{cancel: cancel, done: make(chan struct{})}
	n.wg.Go(func() {
		defer close(t.done)
		if prev != nil {
			<-prev.done
		}
		n.keep(ctx, roomID)
	})
	return t
}

func (n *typingNotices) keep(ctx context.Context, roomID id.RoomID) {
	defer n.clear(ctx, roomID)
	tick := time.NewTicker(typingRefresh)
	defer tick.Stop()
	for {
		if err := n.send(ctx, roomID, true, typingTimeout); err != nil && ctx.Err() == nil {
			n.log.Warn().Err(err).Stringer("room_id", roomID).Msg("failed to send typing notice")
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// clear runs after ctx ends, so it needs its own deadline.
func (n *typingNotices) clear(ctx context.Context, roomID id.RoomID) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), typingClearTimeout)
	defer cancel()
	if err := n.send(ctx, roomID, false, 0); err != nil {
		n.log.Warn().Err(err).Stringer("room_id", roomID).Msg("failed to clear typing notice")
	}
}

// wait returns once every notice is cleared. Call it after every handler has returned.
func (n *typingNotices) wait() {
	n.wg.Wait()
}
