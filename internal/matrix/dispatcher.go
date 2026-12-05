package matrix

import (
	"context"
	"runtime/debug"
	"sync"
	"time"

	"github.com/rs/zerolog"
	"maunium.net/go/mautrix"
	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/id"
)

type dispatcher struct {
	cli    *mautrix.Client
	h      Handler
	log    zerolog.Logger
	wg     sync.WaitGroup
	keys   *roomKeys
	typing *typingNotices

	mu     sync.Mutex
	closed bool
	// joined holds the server time of the bot's join to each room it accepted this run, so the
	// room's backlog is skipped. A zero time means the join event has not arrived yet.
	joined map[id.RoomID]time.Time
}

func (d *dispatcher) listen(syncer *mautrix.DefaultSyncer) {
	syncer.OnEventType(event.StateMember, func(ctx context.Context, evt *event.Event) {
		if evt.GetStateKey() != d.cli.UserID.String() {
			return
		}
		switch membership := evt.Content.AsMember().Membership; {
		case evt.Mautrix.EventSource&event.SourceInvite != 0 && membership == event.MembershipInvite:
			d.invite(ctx, Invite{RoomID: evt.RoomID, Inviter: evt.Sender})
		case evt.Mautrix.EventSource&event.SourceJoin != 0 && membership == event.MembershipJoin:
			d.joinedAt(evt.RoomID, time.UnixMilli(evt.Timestamp))
		}
	})
	syncer.OnEventType(event.EventMessage, func(ctx context.Context, evt *event.Event) {
		content := evt.Content.AsMessage()
		if evt.Mautrix.EventSource&event.SourceLeave != 0 || evt.Sender == d.cli.UserID ||
			content.MsgType != event.MsgText || content.RelatesTo.GetReplaceID() != "" {
			return
		}
		d.start(func() { d.message(ctx, toEvent(evt, content)) })
	})
}

// Late-decrypted messages arrive outside the sync loop, so they can come after Run stopped waiting.
func (d *dispatcher) start(f func()) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.closed {
		d.wg.Go(f)
	}
}

func (d *dispatcher) invite(ctx context.Context, inv Invite) {
	l := d.log.With().Stringer("room_id", inv.RoomID).Stringer("inviter", inv.Inviter).Logger()
	if !d.h.HandleInvite(ctx, inv) {
		if _, err := d.cli.LeaveRoom(ctx, inv.RoomID); err != nil {
			l.Error().Err(err).Msg("failed to reject invite")
			return
		}
		l.Info().Msg("invite rejected")
		return
	}
	d.mu.Lock()
	d.joined[inv.RoomID] = time.Time{}
	d.mu.Unlock()
	if _, err := d.cli.JoinRoomByID(ctx, inv.RoomID); err != nil {
		l.Error().Err(err).Msg("failed to join room")
		return
	}
	l.Info().Msg("joined room")
}

func (d *dispatcher) joinedAt(roomID id.RoomID, at time.Time) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if t, ok := d.joined[roomID]; ok && t.IsZero() {
		d.joined[roomID] = at
	}
}

func (d *dispatcher) message(ctx context.Context, ev Event) {
	l := d.log.With().Stringer("room_id", ev.RoomID).Stringer("event_id", ev.EventID).Stringer("sender", ev.Sender).Logger()
	// One bad message must not stop the bot, as net/http does for one bad request.
	defer func() {
		if p := recover(); p != nil {
			l.Error().Any("panic", p).Bytes("stack", debug.Stack()).Msg("handler panicked")
		}
	}()
	d.mu.Lock()
	joinedAt, ok := d.joined[ev.RoomID]
	d.mu.Unlock()
	if ok && (joinedAt.IsZero() || ev.Sent.Before(joinedAt)) {
		l.Info().Msg("message from before joining ignored")
		return
	}
	d.h.HandleEvent(ctx, replier{cli: d.cli, keys: d.keys, typing: d.typing, ev: ev}, ev)
}

func toEvent(evt *event.Event, content *event.MessageEventContent) Event {
	content.RemoveReplyFallback()
	thread := content.RelatesTo.GetThreadParent()
	if thread == "" {
		thread = evt.ID
	}
	return Event{
		RoomID:    evt.RoomID,
		EventID:   evt.ID,
		ThreadID:  thread,
		Sender:    evt.Sender,
		Text:      content.Body,
		Sent:      time.UnixMilli(evt.Timestamp),
		Encrypted: evt.Mautrix.EventSource&event.SourceDecrypted != 0,
		Verified:  !evt.Mautrix.ForwardedKeys && evt.Mautrix.TrustState >= id.TrustStateCrossSignedTOFU,
	}
}
