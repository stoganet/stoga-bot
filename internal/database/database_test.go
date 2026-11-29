package database

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestOpenAppliesSettings(t *testing.T) {
	t.Parallel()
	db, err := Open(t.Context(), filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Errorf("Close() error = %v", err)
		}
	})

	tests := []struct {
		pragma string
		want   string
	}{
		{pragma: "journal_mode", want: "wal"},
		{pragma: "foreign_keys", want: "1"},
		{pragma: "busy_timeout", want: "5000"},
		{pragma: "synchronous", want: "1"},
	}
	for _, tt := range tests {
		var got string
		if err := db.QueryRow(t.Context(), "PRAGMA "+tt.pragma).Scan(&got); err != nil {
			t.Fatalf("PRAGMA %s error = %v", tt.pragma, err)
		}
		if got != tt.want {
			t.Errorf("PRAGMA %s = %q, want %q", tt.pragma, got, tt.want)
		}
	}
}

func TestOpenFailsOnMissingDirectory(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "missing", "test.db")

	db, err := Open(t.Context(), path)

	if err == nil {
		_ = db.Close() // The test already failed; the close error adds nothing.
		t.Fatal("Open() error = nil, want an error")
	}
	if !strings.Contains(err.Error(), path) {
		t.Errorf("Open() error = %v, want it to name %s", err, path)
	}
}
