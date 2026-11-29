package matrix

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/rs/zerolog"
	"go.mau.fi/util/dbutil"
	"maunium.net/go/mautrix"
	"maunium.net/go/mautrix/crypto/cryptohelper"
	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/id"
	_ "modernc.org/sqlite" // registers the pure-Go "sqlite" driver
)

// The settings mautrix's own cgo SQLite driver applies to every connection.
const sqliteParams = "?_pragma=foreign_keys(1)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=busy_timeout(5000)&_txlock=immediate"

type Config struct {
	HomeserverURL string
	UserID        id.UserID
	Password      string
	PickleKey     string
	DBPath        string
}

type Message struct {
	RoomID  id.RoomID
	EventID id.EventID
	Sender  id.UserID
	Sent    time.Time
}

type Invite struct {
	RoomID  id.RoomID
	Inviter id.UserID
}

type Handler interface {
	HandleInvite(ctx context.Context, inv Invite)
	HandleMessage(ctx context.Context, msg Message)
}

type Client struct {
	cli    *mautrix.Client
	crypto *cryptohelper.CryptoHelper
}

func Open(ctx context.Context, cfg Config, h Handler, log zerolog.Logger) (*Client, error) {
	cli, err := mautrix.NewClient(cfg.HomeserverURL, "", "")
	if err != nil {
		return nil, fmt.Errorf("create client: %w", err)
	}
	cli.Log = log
	syncer, ok := cli.Syncer.(*mautrix.DefaultSyncer)
	if !ok {
		return nil, errors.New("client has no default syncer")
	}

	sqlDB, err := sql.Open("sqlite", cfg.DBPath+sqliteParams)
	if err != nil {
		return nil, fmt.Errorf("open database: %w", err)
	}
	db, err := dbutil.NewWithDB(sqlDB, "sqlite")
	if err != nil {
		_ = sqlDB.Close() // The setup error matters more than a close error.
		return nil, fmt.Errorf("wrap database: %w", err)
	}

	helper, err := cryptohelper.NewCryptoHelper(cli, []byte(cfg.PickleKey), db)
	if err != nil {
		_ = sqlDB.Close() // The setup error matters more than a close error.
		return nil, fmt.Errorf("create crypto helper: %w", err)
	}
	helper.LoginAs = &mautrix.ReqLogin{
		Type:                     mautrix.AuthTypePassword,
		Identifier:               mautrix.UserIdentifier{Type: mautrix.IdentifierTypeUser, User: cfg.UserID.Localpart()},
		Password:                 cfg.Password,
		InitialDeviceDisplayName: "stoga-bot",
	}
	if err := helper.Init(ctx); err != nil {
		_ = helper.Close() // The setup error matters more than a close error.
		return nil, fmt.Errorf("init crypto: %w", err)
	}
	cli.Crypto = helper

	syncer.OnEventType(event.StateMember, func(ctx context.Context, evt *event.Event) {
		if evt.Mautrix.EventSource&event.SourceInvite == 0 || evt.GetStateKey() != cli.UserID.String() ||
			evt.Content.AsMember().Membership != event.MembershipInvite {
			return
		}
		h.HandleInvite(ctx, Invite{RoomID: evt.RoomID, Inviter: evt.Sender})
	})
	syncer.OnEventType(event.EventMessage, func(ctx context.Context, evt *event.Event) {
		if evt.Mautrix.EventSource&event.SourceLeave != 0 {
			return
		}
		h.HandleMessage(ctx, Message{
			RoomID:  evt.RoomID,
			EventID: evt.ID,
			Sender:  evt.Sender,
			Sent:    time.UnixMilli(evt.Timestamp),
		})
	})

	return &Client{cli: cli, crypto: helper}, nil
}

func (c *Client) Run(ctx context.Context) error {
	err := c.cli.SyncWithContext(ctx)
	if errors.Is(err, context.Canceled) {
		return nil
	}
	return err
}

func (c *Client) Close() error {
	return c.crypto.Close()
}
