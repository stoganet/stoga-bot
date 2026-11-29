package database

import (
	"context"
	"database/sql"
	"fmt"

	"go.mau.fi/util/dbutil"
	_ "modernc.org/sqlite" // registers the pure-Go "sqlite" driver
)

// The settings mautrix's own cgo SQLite driver applies to every connection.
const sqliteParams = "?_pragma=foreign_keys(1)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=busy_timeout(5000)&_txlock=immediate"

func Open(ctx context.Context, path string) (*dbutil.Database, error) {
	sqlDB, err := sql.Open("sqlite", path+sqliteParams)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	// sql.Open only prepares the connection. Ping opens the file now, so a bad DATA_DIR fails here.
	if err := sqlDB.PingContext(ctx); err != nil {
		_ = sqlDB.Close() // The setup error matters more than a close error.
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	db, err := dbutil.NewWithDB(sqlDB, "sqlite")
	if err != nil {
		_ = sqlDB.Close() // The setup error matters more than a close error.
		return nil, fmt.Errorf("wrap database: %w", err)
	}
	return db, nil
}
