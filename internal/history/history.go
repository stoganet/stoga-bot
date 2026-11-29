package history

import (
	"context"
	"embed"
	"encoding/json"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"time"

	"github.com/rs/zerolog"
	"go.mau.fi/util/dbutil"
)

//go:embed *.sql
var upgrades embed.FS

var upgradeTable = dbutil.BuildUpgradeTable().WithFS(upgrades).Finish()

type Thread struct {
	RoomID string
	RootID string
}

// Entry is one stored history item in the model provider's own format, kept byte for byte.
type Entry = json.RawMessage

type Store struct {
	db *dbutil.Database
}

func Open(ctx context.Context, db *dbutil.Database, log zerolog.Logger) (*Store, error) {
	child := db.Child("history_version", upgradeTable, dbutil.ZeroLogger(log.With().Str("db_section", "history").Logger()))
	if err := child.Upgrade(ctx); err != nil {
		return nil, fmt.Errorf("upgrade history schema: %w", err)
	}
	return &Store{db: child}, nil
}

func (s *Store) Load(ctx context.Context, t Thread) ([]Entry, error) {
	rows, err := s.db.Query(ctx,
		"SELECT entry FROM history_entries WHERE room_id = $1 AND root_id = $2 ORDER BY seq",
		t.RoomID, t.RootID)
	if err != nil {
		return nil, fmt.Errorf("query history: %w", err)
	}
	defer rows.Close()
	var entries []Entry
	for rows.Next() {
		var e string
		if err := rows.Scan(&e); err != nil {
			return nil, fmt.Errorf("scan history: %w", err)
		}
		entries = append(entries, Entry(e))
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read history: %w", err)
	}
	return entries, nil
}

func (s *Store) Append(ctx context.Context, t Thread, entries ...Entry) error {
	if len(entries) == 0 {
		return nil
	}
	for _, e := range entries {
		if !jsontext.Value(e).IsValid() {
			return errors.New("append history: entry is not valid JSON")
		}
	}
	return s.db.DoTxn(ctx, nil, func(ctx context.Context) error {
		var next int
		err := s.db.QueryRow(ctx,
			"SELECT COALESCE(MAX(seq) + 1, 0) FROM history_entries WHERE room_id = $1 AND root_id = $2",
			t.RoomID, t.RootID).Scan(&next)
		if err != nil {
			return fmt.Errorf("find next position: %w", err)
		}
		now := time.Now().UnixMilli()
		for i, e := range entries {
			_, err := s.db.Exec(ctx,
				"INSERT INTO history_entries (room_id, root_id, seq, entry, created_at) VALUES ($1, $2, $3, $4, $5)",
				t.RoomID, t.RootID, next+i, string(e), now)
			if err != nil {
				return fmt.Errorf("insert entry: %w", err)
			}
		}
		return nil
	})
}
