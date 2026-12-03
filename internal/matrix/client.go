package matrix

import (
	"context"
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
)

type Config struct {
	HomeserverURL      string
	UserID             id.UserID
	Password           string
	PickleKey          string
	RecoveryPassphrase string
}

type Event struct {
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
	HandleEvent(ctx context.Context, ev Event) string
}

type Client struct {
	cli *mautrix.Client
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
	if err := ensureCrossSigning(ctx, mach, cfg.Password, cfg.RecoveryPassphrase, log); err != nil {
		return nil, fmt.Errorf("cross-signing: %w", err)
	}

	d := &dispatcher{cli: cli, mach: mach, h: h, log: log, joined: map[id.RoomID]time.Time{}}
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
		d.message(ctx, Event{
			RoomID:    evt.RoomID,
			EventID:   evt.ID,
			Sender:    evt.Sender,
			Sent:      time.UnixMilli(evt.Timestamp),
			Encrypted: evt.Mautrix.EventSource&event.SourceDecrypted != 0,
			Verified:  !evt.Mautrix.ForwardedKeys && evt.Mautrix.TrustState >= id.TrustStateCrossSignedTOFU,
		})
	})

	return &Client{cli: cli}, nil
}

func (c *Client) Run(ctx context.Context) error {
	err := c.cli.SyncWithContext(ctx)
	if errors.Is(err, context.Canceled) {
		return nil
	}
	return err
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
	cli  *mautrix.Client
	mach *crypto.OlmMachine
	h    Handler
	log  zerolog.Logger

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

func (d *dispatcher) message(ctx context.Context, ev Event) {
	l := d.log.With().Stringer("room_id", ev.RoomID).Stringer("event_id", ev.EventID).Stringer("sender", ev.Sender).Logger()
	d.mu.Lock()
	joinedAt, ok := d.joined[ev.RoomID]
	d.mu.Unlock()
	if ok && (joinedAt.IsZero() || ev.Sent.Before(joinedAt)) {
		l.Info().Msg("message from before joining ignored")
		return
	}
	reply := d.h.HandleEvent(ctx, ev)
	if reply == "" {
		l.Info().Msg("message ignored")
		return
	}
	missing, err := d.keyMissing(ctx, ev.RoomID)
	if err != nil {
		l.Warn().Err(err).Msg("failed to check room key, making a new one")
	}
	if err != nil || missing {
		if err := d.mach.CryptoStore.RemoveOutboundGroupSession(ctx, ev.RoomID); err != nil {
			// The old key may be held by a device that must not read the reply.
			l.Error().Err(err).Msg("failed to reset room session")
			return
		}
	}
	if _, err := d.cli.SendNotice(ctx, ev.RoomID, reply); err != nil {
		l.Error().Err(err).Msg("failed to send reply")
		return
	}
	l.Info().Msg("replied")
}

// mautrix makes a new key when a device is added or removed, not when one is verified later.
func (d *dispatcher) keyMissing(ctx context.Context, roomID id.RoomID) (bool, error) {
	session, err := d.mach.CryptoStore.GetOutboundGroupSession(ctx, roomID)
	if err != nil {
		return false, fmt.Errorf("get room key: %w", err)
	}
	if session == nil {
		return false, nil
	}
	members, err := d.cli.StateStore.GetRoomJoinedOrInvitedMembers(ctx, roomID)
	if err != nil {
		return false, fmt.Errorf("get members: %w", err)
	}
	for _, user := range members {
		devices, err := d.mach.CryptoStore.GetDevices(ctx, user)
		if err != nil {
			return false, fmt.Errorf("get devices of %s: %w", user, err)
		}
		// nil means mautrix has not loaded the list yet. A new key makes it load the list and share.
		if devices == nil {
			return true, nil
		}
		for _, dev := range devices {
			if user == d.cli.UserID && dev.DeviceID == d.cli.DeviceID {
				continue
			}
			// A failed lookup counts as untrusted, as mautrix does when it shares the key.
			trust, _ := d.mach.ResolveTrustContext(ctx, dev)
			shared, err := d.mach.CryptoStore.IsOutboundGroupSessionShared(ctx, user, dev.IdentityKey, session.ID())
			if err != nil {
				return false, fmt.Errorf("check room key of %s: %w", dev.DeviceID, err)
			}
			// A device that is no longer trusted must not keep reading with the current key.
			if trusted := trust >= d.mach.SendKeysMinTrust; trusted != shared {
				return true, nil
			}
		}
	}
	return false, nil
}
