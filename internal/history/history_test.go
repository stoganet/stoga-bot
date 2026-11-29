package history

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"sync"
	"testing"

	"github.com/rs/zerolog"

	"github.com/stoganet/stoga-bot/internal/database"
)

var (
	thread      = Thread{RoomID: "!room:example.org", RootID: "$root1"}
	otherThread = Thread{RoomID: "!room:example.org", RootID: "$root2"}
	otherRoom   = Thread{RoomID: "!other:example.org", RootID: "$root1"}
)

func open(t *testing.T) *Store {
	t.Helper()
	db, err := database.Open(t.Context(), filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("database.Open() error = %v", err)
	}
	t.Cleanup(func() { _ = db.Close() }) // A close error after the test has nothing to fail.
	s, err := Open(t.Context(), db, zerolog.Nop())
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	return s
}

func entry(s string) Entry { return Entry(`{"text":"` + s + `"}`) }

func texts(t *testing.T, entries []Entry) []string {
	t.Helper()
	out := make([]string, 0, len(entries))
	for _, m := range entries {
		var v struct{ Text string }
		if err := json.Unmarshal(m, &v); err != nil {
			t.Fatalf("unmarshal %s: %v", m, err)
		}
		out = append(out, v.Text)
	}
	return out
}

func TestAppendAndLoad(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		appends map[Thread][][]Entry
		load    Thread
		want    []string
	}{
		{name: "empty thread", load: thread, want: []string{}},
		{
			name:    "keeps order across appends",
			appends: map[Thread][][]Entry{thread: {{entry("a"), entry("b")}, {entry("c")}}},
			load:    thread,
			want:    []string{"a", "b", "c"},
		},
		{
			name: "separates threads and rooms",
			appends: map[Thread][][]Entry{
				thread:      {{entry("a")}},
				otherThread: {{entry("b")}},
				otherRoom:   {{entry("c")}},
			},
			load: thread,
			want: []string{"a"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := open(t)
			for c, batches := range tt.appends {
				for _, batch := range batches {
					if err := s.Append(t.Context(), c, batch...); err != nil {
						t.Fatalf("Append() error = %v", err)
					}
				}
			}

			got, err := s.Load(t.Context(), tt.load)

			if err != nil {
				t.Fatalf("Load() error = %v", err)
			}
			if g := texts(t, got); !slices.Equal(g, tt.want) {
				t.Errorf("Load() = %v, want %v", g, tt.want)
			}
		})
	}
}

func TestAppendKeepsEntryBytes(t *testing.T) {
	t.Parallel()
	s := open(t)
	want := Entry(`{"type":"thinking","signature":"abcé","thinking":""}`)
	if err := s.Append(t.Context(), thread, want); err != nil {
		t.Fatalf("Append() error = %v", err)
	}

	got, err := s.Load(t.Context(), thread)

	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if len(got) != 1 || string(got[0]) != string(want) {
		t.Errorf("Load() = %s, want %s unchanged", got, want)
	}
}

func TestAppendRejectsInvalidJSON(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		bad  Entry
	}{
		{name: "unterminated", bad: Entry(`{"broken`)},
		{name: "invalid UTF-8", bad: Entry("{\"text\":\"\xff\"}")},
		{name: "duplicate key", bad: Entry(`{"a":1,"a":2}`)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := open(t)

			err := s.Append(t.Context(), thread, entry("a"), tt.bad)

			if err == nil {
				t.Fatal("Append() error = nil, want an error")
			}
			got, err := s.Load(t.Context(), thread)
			if err != nil {
				t.Fatalf("Load() error = %v", err)
			}
			if len(got) != 0 {
				t.Errorf("Load() = %s, want nothing stored", got)
			}
		})
	}
}

func TestAppendConcurrent(t *testing.T) {
	t.Parallel()
	s := open(t)
	const writers = 10
	var wg sync.WaitGroup
	errs := make([]error, writers)
	for i := range writers {
		wg.Go(func() { errs[i] = s.Append(t.Context(), thread, entry("x"), entry("y")) })
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("Append() %d error = %v", i, err)
		}
	}

	got, err := s.Load(t.Context(), thread)

	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	g := texts(t, got)
	if len(g) != 2*writers {
		t.Fatalf("Load() returned %d messages, want %d", len(g), 2*writers)
	}
	for i := 0; i < len(g); i += 2 {
		if g[i] != "x" || g[i+1] != "y" {
			t.Errorf("messages %d-%d = %v, want each append kept together", i, i+1, g[i:i+2])
		}
	}
}
