package matrix

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/rs/zerolog"
	"go.mau.fi/util/dbutil"
	"maunium.net/go/mautrix"
	"maunium.net/go/mautrix/crypto/cryptohelper"
	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/id"
)

type Config struct {
	HomeserverURL      string
	UserID             id.UserID
	Password           string
	PickleKey          string
	RecoveryPassphrase string
}

type Event struct {
	RoomID  id.RoomID
	EventID id.EventID
	// ThreadID is the thread's root event. A message outside a thread starts a thread rooted at itself.
	ThreadID  id.EventID
	Sender    id.UserID
	Text      string
	Sent      time.Time
	Encrypted bool
	Verified  bool
}

type Invite struct {
	RoomID  id.RoomID
	Inviter id.UserID
}

type Replier interface {
	Reply(ctx context.Context, text string) error
	Typing(ctx context.Context) (stop func())
}

type Handler interface {
	HandleInvite(ctx context.Context, inv Invite) bool
	// HandleEvent runs off the sync loop, so it may take its time.
	HandleEvent(ctx context.Context, r Replier, ev Event)
}

type Client struct {
	cli *mautrix.Client
	d   *dispatcher
}

func Open(ctx context.Context, cfg Config, db *dbutil.Database, h Handler, log zerolog.Logger) (*Client, error) {
	cli, err := mautrix.NewClient(cfg.HomeserverURL, "", "")
	if err != nil {
		return nil, fmt.Errorf("create client: %w", err)
	}
	cli.Log = log
	cli.DefaultHTTPRetries = 3
	syncer, ok := cli.Syncer.(*mautrix.DefaultSyncer)
	if !ok {
		return nil, errors.New("client has no default syncer")
	}

	helper, err := cryptohelper.NewCryptoHelper(cli, []byte(cfg.PickleKey), db)
	if err != nil {
		return nil, fmt.Errorf("create crypto helper: %w", err)
	}
	helper.LoginAs = &mautrix.ReqLogin{
		Type:                     mautrix.AuthTypePassword,
		Identifier:               mautrix.UserIdentifier{Type: mautrix.IdentifierTypeUser, User: cfg.UserID.Localpart()},
		Password:                 cfg.Password,
		InitialDeviceDisplayName: "stoga-bot",
	}
	if err := helper.Init(ctx); err != nil {
		return nil, fmt.Errorf("init crypto: %w", err)
	}
	if cli.UserID != cfg.UserID {
		return nil, fmt.Errorf("logged in as %s, not %s", cli.UserID, cfg.UserID)
	}
	cli.Crypto = helper
	mach := helper.Machine()
	mach.SendKeysMinTrust = id.TrustStateCrossSignedTOFU
	if err := ensureCrossSigning(ctx, olmCrossSigning{mach: mach}, cfg.Password, cfg.RecoveryPassphrase, log); err != nil {
		return nil, fmt.Errorf("cross-signing: %w", err)
	}

	typing := newTypingNotices(func(ctx context.Context, roomID id.RoomID, typing bool, timeout time.Duration) error {
		_, err := cli.UserTyping(ctx, roomID, typing, timeout)
		return err
	}, log)
	keys := &roomKeys{cli: cli, mach: mach, log: log}
	d := &dispatcher{cli: cli, h: h, log: log, keys: keys, typing: typing, joined: map[id.RoomID]time.Time{}}
	syncer.OnEventType(event.StateMember, func(ctx context.Context, evt *event.Event) {
		if evt.GetStateKey() != cli.UserID.String() {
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
		if evt.Mautrix.EventSource&event.SourceLeave != 0 || evt.Sender == cli.UserID ||
			content.MsgType != event.MsgText || content.RelatesTo.GetReplaceID() != "" {
			return
		}
		d.start(func() { d.message(ctx, toEvent(evt, content)) })
	})

	return &Client{cli: cli, d: d}, nil
}

// Run syncs until ctx ends, then waits for running handlers.
func (c *Client) Run(ctx context.Context) error {
	err := c.cli.SyncWithContext(ctx)
	c.d.mu.Lock()
	c.d.closed = true
	c.d.mu.Unlock()
	c.d.wg.Wait()
	c.d.typing.wait()
	if errors.Is(err, context.Canceled) {
		return nil
	}
	return err
}
