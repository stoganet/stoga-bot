package sqlstore

import (
	"context"
	"embed"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"time"

	"github.com/rs/zerolog"
	"go.mau.fi/util/dbutil"

	"github.com/stoganet/stoga-bot/internal/agent"
)

//go:embed *.sql
var upgrades embed.FS

var upgradeTable = dbutil.BuildUpgradeTable().WithFS(upgrades).Finish()

type Store struct {
	db *dbutil.Database
}

var _ agent.Store = (*Store)(nil)

func Open(ctx context.Context, db *dbutil.Database, log zerolog.Logger) (*Store, error) {
	child := db.Child("history_version", upgradeTable, dbutil.ZeroLogger(log.With().Str("db_section", "history").Logger()))
	if err := child.Upgrade(ctx); err != nil {
		return nil, fmt.Errorf("upgrade history schema: %w", err)
	}
	return &Store{db: child}, nil
}

func (s *Store) AddMessage(ctx context.Context, t agent.Thread, m agent.Message) error {
	// Matrix can deliver an event twice, so the second copy is ignored.
	_, err := s.db.Exec(ctx,
		`INSERT INTO history_messages (event_id, room_id, root_id, sender, text, sent_at)
		VALUES ($1, $2, $3, $4, $5, $6) ON CONFLICT (event_id) DO NOTHING`,
		m.EventID, t.RoomID, t.RootID, m.Sender, m.Text, m.Sent.UnixMilli())
	if err != nil {
		return fmt.Errorf("insert message: %w", err)
	}
	return nil
}

// Load returns the thread's entries and the messages no entry has included yet, both oldest first.
func (s *Store) Load(ctx context.Context, t agent.Thread) ([]agent.Entry, []agent.Message, error) {
	rows, err := s.db.Query(ctx,
		"SELECT entry FROM history_entries WHERE room_id = $1 AND root_id = $2 ORDER BY id",
		t.RoomID, t.RootID)
	entries, err := dbutil.NewRowIterWithError(rows, func(row dbutil.Scannable) (agent.Entry, error) {
		var e string
		err := row.Scan(&e)
		return agent.Entry(e), err
	}, err).AsList()
	if err != nil {
		return nil, nil, fmt.Errorf("read entries: %w", err)
	}
	rows, err = s.db.Query(ctx,
		`SELECT event_id, sender, text, sent_at FROM history_messages
		WHERE room_id = $1 AND root_id = $2 AND entry_id IS NULL ORDER BY sent_at, rowid`,
		t.RoomID, t.RootID)
	unsent, err := dbutil.NewRowIterWithError(rows, func(row dbutil.Scannable) (agent.Message, error) {
		var m agent.Message
		var sent int64
		err := row.Scan(&m.EventID, &m.Sender, &m.Text, &sent)
		m.Sent = time.UnixMilli(sent)
		return m, err
	}, err).AsList()
	if err != nil {
		return nil, nil, fmt.Errorf("read unsent messages: %w", err)
	}
	return entries, unsent, nil
}

// AddEntries stores entries in order and links sent to the first one, the prompt, in one transaction.
func (s *Store) AddEntries(ctx context.Context, t agent.Thread, sent []agent.Message, entries []agent.Entry) error {
	if len(entries) == 0 {
		return errors.New("add entries: no entries")
	}
	for _, e := range entries {
		if !jsontext.Value(e).IsValid() {
			return errors.New("add entries: entry is not valid JSON")
		}
	}
	return s.db.DoTxn(ctx, nil, func(ctx context.Context) error {
		const insert = `INSERT INTO history_entries (room_id, root_id, entry, created_at)
			VALUES ($1, $2, $3, $4) RETURNING id`
		now := time.Now().UnixMilli()
		var promptID int64
		for i, e := range entries {
			var id int64
			if err := s.db.QueryRow(ctx, insert, t.RoomID, t.RootID, string(e), now).Scan(&id); err != nil {
				return fmt.Errorf("insert entry %d: %w", i, err)
			}
			if i == 0 {
				promptID = id
			}
		}
		for _, m := range sent {
			res, err := s.db.Exec(ctx,
				`UPDATE history_messages SET entry_id = $1
				WHERE event_id = $2 AND room_id = $3 AND root_id = $4 AND entry_id IS NULL`,
				promptID, m.EventID, t.RoomID, t.RootID)
			if err != nil {
				return fmt.Errorf("mark message sent: %w", err)
			}
			n, err := res.RowsAffected()
			if err != nil {
				return fmt.Errorf("count marked messages: %w", err)
			}
			if n != 1 {
				return fmt.Errorf("mark message %s sent: not an unsent message of this thread", m.EventID)
			}
		}
		return nil
	})
}

func (s *Store) DeleteMessages(ctx context.Context, t agent.Thread, msgs []agent.Message) error {
	return s.db.DoTxn(ctx, nil, func(ctx context.Context) error {
		for _, m := range msgs {
			_, err := s.db.Exec(ctx,
				"DELETE FROM history_messages WHERE event_id = $1 AND room_id = $2 AND root_id = $3 AND entry_id IS NULL",
				m.EventID, t.RoomID, t.RootID)
			if err != nil {
				return fmt.Errorf("delete message: %w", err)
			}
		}
		return nil
	})
}
