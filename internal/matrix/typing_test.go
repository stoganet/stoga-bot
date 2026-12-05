package matrix

import (
	"context"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/rs/zerolog"
	"maunium.net/go/mautrix/id"
)

// The returned channel gets each notice sent, in order. Call it inside a synctest bubble.
func newTestTyping(t *testing.T) (*typingNotices, chan bool) {
	t.Helper()
	notices := make(chan bool, 10)
	send := func(_ context.Context, _ id.RoomID, typing bool, _ time.Duration) error {
		notices <- typing
		return nil
	}
	return newTypingNotices(send, zerolog.New(zerolog.NewTestWriter(t))), notices
}

// received returns the notices sent so far.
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
		n, notices := newTestTyping(t)

		stopA := n.start(t.Context(), room)
		stopB := n.start(t.Context(), room)
		started := received(notices)
		stopA()
		stopA()
		afterA := received(notices)
		stopB()
		n.wait()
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

func TestTypingOutlivesFirstCallersContext(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		n, notices := newTestTyping(t)
		ctxA, cancelA := context.WithCancel(t.Context())

		stopA := n.start(ctxA, room)
		stopB := n.start(t.Context(), room)
		started := received(notices)
		cancelA()
		synctest.Sleep(typingRefresh)
		afterCancel := received(notices)
		stopA()
		stopB()
		n.wait()

		if want := []bool{true}; !slices.Equal(started, want) {
			t.Errorf("notices at start = %v, want %v", started, want)
		}
		if want := []bool{true}; !slices.Equal(afterCancel, want) {
			t.Errorf("notices after first caller's ctx ended = %v, want %v (still refreshing)", afterCancel, want)
		}
	})
}

func TestTypingRefreshes(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		n, notices := newTestTyping(t)

		stop := n.start(t.Context(), room)
		synctest.Sleep(typingRefresh)
		got := received(notices)
		stop()
		n.wait()

		if want := []bool{true, true}; !slices.Equal(got, want) {
			t.Errorf("notices after %v = %v, want %v", typingRefresh, got, want)
		}
	})
}

func TestTypingRestartAfterStop(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		n, notices := newTestTyping(t)

		stop := n.start(t.Context(), room)
		synctest.Wait()
		stop()
		stop = n.start(t.Context(), room)
		synctest.Wait()
		stop()
		n.wait()

		if got, want := received(notices), []bool{true, false, true, false}; !slices.Equal(got, want) {
			t.Errorf("typing notices = %v, want %v", got, want)
		}
	})
}
