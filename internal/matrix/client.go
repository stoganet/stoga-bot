package matrix

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/rs/zerolog"
	"go.mau.fi/util/dbutil"
	"maunium.net/go/mautrix"
	"maunium.net/go/mautrix/crypto"
	"maunium.net/go/mautrix/crypto/cryptohelper"
	"maunium.net/go/mautrix/crypto/ssss"
	"maunium.net/go/mautrix/event"
	"maunium.net/go/mautrix/id"
	_ "modernc.org/sqlite" // registers the pure-Go "sqlite" driver
)

// The settings mautrix's own cgo SQLite driver applies to every connection.
const sqliteParams = "?_pragma=foreign_keys(1)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=busy_timeout(5000)&_txlock=immediate"

type Config struct {
	HomeserverURL      string
	UserID             id.UserID
	Password           string
	PickleKey          string
	RecoveryPassphrase string
	DBPath             string
}

type Message struct {
	RoomID    id.RoomID
	EventID   id.EventID
	Sender    id.UserID
	Sent      time.Time
	Encrypted bool
	Verified  bool
}

type Invite struct {
	RoomID  id.RoomID
	Inviter id.UserID
}

// Handler methods can run concurrently: late-decrypted messages arrive outside the sync loop.
type Handler interface {
	HandleInvite(ctx context.Context, inv Invite) bool
	HandleMessage(ctx context.Context, msg Message) string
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
	cli.DefaultHTTPRetries = 3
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
	if cli.UserID != cfg.UserID {
		_ = helper.Close() // The setup error matters more than a close error.
		return nil, fmt.Errorf("logged in as %s, not %s", cli.UserID, cfg.UserID)
	}
	cli.Crypto = helper
	mach := helper.Machine()
	mach.SendKeysMinTrust = id.TrustStateCrossSignedTOFU
	if err := ensureCrossSigning(ctx, mach, cfg.Password, cfg.RecoveryPassphrase, log); err != nil {
		_ = helper.Close() // The setup error matters more than a close error.
		return nil, fmt.Errorf("cross-signing: %w", err)
	}

	d := &dispatcher{cli: cli, store: mach.CryptoStore, h: h, log: log, joined: map[id.RoomID]time.Time{}}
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
		d.message(ctx, Message{
			RoomID:    evt.RoomID,
			EventID:   evt.ID,
			Sender:    evt.Sender,
			Sent:      time.UnixMilli(evt.Timestamp),
			Encrypted: evt.Mautrix.EventSource&event.SourceDecrypted != 0,
			Verified:  !evt.Mautrix.ForwardedKeys && evt.Mautrix.TrustState >= id.TrustStateCrossSignedTOFU,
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

func ensureCrossSigning(ctx context.Context, mach *crypto.OlmMachine, password, passphrase string, log zerolog.Logger) error {
	hasKeys, signed, err := mach.GetOwnVerificationStatus(ctx)
	if err != nil {
		return fmt.Errorf("check device: %w", err)
	}
	if hasKeys && signed {
		return nil
	}
	keyID, keyData, err := mach.SSSS.GetDefaultKeyData(ctx)
	switch {
	case errors.Is(err, ssss.ErrNoDefaultKeyID) && hasKeys:
		// New keys would replace the account's identity and void everyone's trust in it.
		return errors.New("account has cross-signing keys but no secret storage; reset cross-signing by hand")
	case errors.Is(err, ssss.ErrNoDefaultKeyID):
		if _, _, err := mach.GenerateAndUploadCrossSigningKeysWithPassword(ctx, password, passphrase); err != nil {
			return fmt.Errorf("create keys: %w", err)
		}
		log.Info().Msg("created cross-signing keys")
	case err != nil:
		return fmt.Errorf("read secret storage: %w", err)
	default:
		key, err := keyData.VerifyPassphrase(keyID, passphrase)
		if err != nil {
			return fmt.Errorf("unlock secret storage: %w", err)
		}
		if err := mach.FetchCrossSigningKeysFromSSSS(ctx, key); err != nil {
			return fmt.Errorf("fetch keys: %w", err)
		}
	}
	if err := mach.SignOwnDevice(ctx, mach.OwnIdentity()); err != nil {
		return fmt.Errorf("sign device: %w", err)
	}
	if err := mach.SignOwnMasterKey(ctx); err != nil {
		return fmt.Errorf("sign master key: %w", err)
	}
	log.Info().Msg("device cross-signed")
	return nil
}

type dispatcher struct {
	cli   *mautrix.Client
	store crypto.Store
	h     Handler
	log   zerolog.Logger

	mu sync.Mutex
	// joined holds the server time of the bot's join to each room it accepted this run, so the
	// room's backlog is skipped. A zero time means the join event has not arrived yet.
	joined map[id.RoomID]time.Time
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

func (d *dispatcher) message(ctx context.Context, msg Message) {
	l := d.log.With().Stringer("room_id", msg.RoomID).Stringer("event_id", msg.EventID).Stringer("sender", msg.Sender).Logger()
	d.mu.Lock()
	joinedAt, ok := d.joined[msg.RoomID]
	d.mu.Unlock()
	if ok && (joinedAt.IsZero() || msg.Sent.Before(joinedAt)) {
		l.Info().Msg("message from before joining ignored")
		return
	}
	reply := d.h.HandleMessage(ctx, msg)
	if reply == "" {
		l.Info().Msg("message ignored")
		return
	}
	// mautrix shares a room session only when it is created, so a device verified later
	// would never get it. A new session per reply goes to the devices verified now.
	if err := d.store.RemoveOutboundGroupSession(ctx, msg.RoomID); err != nil {
		l.Error().Err(err).Msg("failed to reset room session")
		return
	}
	if _, err := d.cli.SendNotice(ctx, msg.RoomID, reply); err != nil {
		l.Error().Err(err).Msg("failed to send reply")
		return
	}
	l.Info().Msg("replied")
}
