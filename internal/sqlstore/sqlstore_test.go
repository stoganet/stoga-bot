package sqlstore

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/rs/zerolog"

	"github.com/stoganet/stoga-bot/internal/agent"
	"github.com/stoganet/stoga-bot/internal/database"
)

var (
	thread      = agent.Thread{RoomID: "!room:example.org", RootID: "$root1"}
	otherThread = agent.Thread{RoomID: "!room:example.org", RootID: "$root2"}
	otherRoom   = agent.Thread{RoomID: "!other:example.org", RootID: "$root1"}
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

func entry(s string) agent.Entry { return agent.Entry(`{"text":"` + s + `"}`) }

func texts(t *testing.T, entries []agent.Entry) []string {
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

func TestAddEntriesAndLoad(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name    string
		appends map[agent.Thread][][]agent.Entry
		load    agent.Thread
		want    []string
	}{
		{name: "empty thread", load: thread, want: []string{}},
		{
			name:    "keeps order across calls",
			appends: map[agent.Thread][][]agent.Entry{thread: {{entry("a"), entry("b")}, {entry("c"), entry("d")}}},
			load:    thread,
			want:    []string{"a", "b", "c", "d"},
		},
		{
			name: "separates threads and rooms",
			appends: map[agent.Thread][][]agent.Entry{
				thread:      {{entry("a"), entry("b")}},
				otherThread: {{entry("c"), entry("d")}},
				otherRoom:   {{entry("e"), entry("f")}},
			},
			load: thread,
			want: []string{"a", "b"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := open(t)
			for c, batches := range tt.appends {
				for _, batch := range batches {
					if err := s.AddEntries(t.Context(), c, nil, []agent.Entry{batch[0], batch[1]}); err != nil {
						t.Fatalf("AddEntries() error = %v", err)
					}
				}
			}

			got, _, err := s.Load(t.Context(), tt.load)

			if err != nil {
				t.Fatalf("Load() error = %v", err)
			}
			if g := texts(t, got); !slices.Equal(g, tt.want) {
				t.Errorf("Load() = %v, want %v", g, tt.want)
			}
		})
	}
}

func TestAddEntriesKeepsBytes(t *testing.T) {
	t.Parallel()
	s := open(t)
	want := agent.Entry(`{"type":"thinking","signature":"abcé","thinking":""}`)
	if err := s.AddEntries(t.Context(), thread, nil, []agent.Entry{want, entry("reply")}); err != nil {
		t.Fatalf("AddEntries() error = %v", err)
	}

	got, _, err := s.Load(t.Context(), thread)

	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if len(got) != 2 || string(got[0]) != string(want) {
		t.Errorf("Load() = %s, want %s unchanged", got, want)
	}
}

func TestAddEntriesRejectsInvalidJSON(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		bad  agent.Entry
	}{
		{name: "unterminated", bad: agent.Entry(`{"broken`)},
		{name: "invalid UTF-8", bad: agent.Entry("{\"text\":\"\xff\"}")},
		{name: "duplicate key", bad: agent.Entry(`{"a":1,"a":2}`)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := open(t)

			err := s.AddEntries(t.Context(), thread, nil, []agent.Entry{entry("a"), tt.bad})

			if err == nil {
				t.Fatal("AddEntries() error = nil, want an error")
			}
			got, _, err := s.Load(t.Context(), thread)
			if err != nil {
				t.Fatalf("Load() error = %v", err)
			}
			if len(got) != 0 {
				t.Errorf("Load() = %s, want nothing stored", got)
			}
		})
	}
}

func TestAddEntriesConcurrent(t *testing.T) {
	t.Parallel()
	s := open(t)
	const writers = 10
	var wg sync.WaitGroup
	errs := make([]error, writers)
	for i := range writers {
		wg.Go(func() { errs[i] = s.AddEntries(t.Context(), thread, nil, []agent.Entry{entry("x"), entry("y")}) })
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("AddEntries() %d error = %v", i, err)
		}
	}

	got, _, err := s.Load(t.Context(), thread)

	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	g := texts(t, got)
	if len(g) != 2*writers {
		t.Fatalf("Load() returned %d entries, want %d", len(g), 2*writers)
	}
	for i := 0; i < len(g); i += 2 {
		if g[i] != "x" || g[i+1] != "y" {
			t.Errorf("entries %d-%d = %v, want each call kept together", i, i+1, g[i:i+2])
		}
	}
}

var sentAt = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

func message(id, text string, offset time.Duration) agent.Message {
	return agent.Message{EventID: id, Sender: "@alice:example.org", Text: text, Sent: sentAt.Add(offset)}
}

func addMessages(t *testing.T, s *Store, th agent.Thread, msgs ...agent.Message) {
	t.Helper()
	for _, m := range msgs {
		if err := s.AddMessage(t.Context(), th, m); err != nil {
			t.Fatalf("AddMessage(%s) error = %v", m.EventID, err)
		}
	}
}

func unsent(t *testing.T, s *Store, th agent.Thread) []agent.Message {
	t.Helper()
	_, msgs, err := s.Load(t.Context(), th)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	return msgs
}

func TestLoadReturnsUnsentMessages(t *testing.T) {
	t.Parallel()
	s := open(t)
	b := message("$a", "second", time.Second)
	a := message("$z", "first", 0)
	addMessages(t, s, thread, b, a, a)
	addMessages(t, s, otherThread, message("$c", "elsewhere", 0))

	got := unsent(t, s, thread)

	want := []agent.Message{a, b}
	if !slices.EqualFunc(got, want, func(g, w agent.Message) bool {
		return g.EventID == w.EventID && g.Sender == w.Sender && g.Text == w.Text && g.Sent.Equal(w.Sent)
	}) {
		t.Errorf("unsent = %+v, want %+v (oldest first, duplicate ignored, other threads left out)", got, want)
	}
}

func TestAddEntriesMarksMessagesSent(t *testing.T) {
	t.Parallel()
	s := open(t)
	a, b := message("$a", "first", 0), message("$b", "second", time.Second)
	addMessages(t, s, thread, a, b)

	if err := s.AddEntries(t.Context(), thread, []agent.Message{a}, []agent.Entry{entry("prompt"), entry("reply")}); err != nil {
		t.Fatalf("AddEntries() error = %v", err)
	}

	if got := unsent(t, s, thread); len(got) != 1 || got[0].EventID != "$b" {
		t.Errorf("unsent = %+v, want only $b", got)
	}
	var entryID int64
	if err := s.db.QueryRow(t.Context(),
		"SELECT entry_id FROM history_messages WHERE event_id = '$a'").Scan(&entryID); err != nil {
		t.Fatal(err)
	}
	var stored string
	if err := s.db.QueryRow(t.Context(),
		"SELECT entry FROM history_entries WHERE id = $1", entryID).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if stored != string(entry("prompt")) {
		t.Errorf("$a points to entry %s, want the prompt", stored)
	}
}

func TestAddEntriesRejectsMessagesNotUnsent(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		sent agent.Message
	}{
		{name: "unknown event", sent: message("$missing", "x", 0)},
		{name: "other thread's message", sent: message("$other", "x", 0)},
		{name: "already sent", sent: message("$done", "x", 0)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			s := open(t)
			addMessages(t, s, otherThread, message("$other", "x", 0))
			addMessages(t, s, thread, message("$done", "x", 0))
			if err := s.AddEntries(t.Context(), thread, []agent.Message{message("$done", "x", 0)}, []agent.Entry{entry("a"), entry("b")}); err != nil {
				t.Fatalf("AddEntries() setup error = %v", err)
			}

			err := s.AddEntries(t.Context(), thread, []agent.Message{tt.sent}, []agent.Entry{entry("c"), entry("d")})

			if err == nil {
				t.Fatal("AddEntries() error = nil, want an error")
			}
			got, _, err := s.Load(t.Context(), thread)
			if err != nil {
				t.Fatalf("Load() error = %v", err)
			}
			if g := texts(t, got); !slices.Equal(g, []string{"a", "b"}) {
				t.Errorf("entries = %v, want the failed call rolled back", g)
			}
		})
	}
}

func TestDeleteMessages(t *testing.T) {
	t.Parallel()
	s := open(t)
	a, b, sent := message("$a", "a", 0), message("$b", "b", time.Second), message("$sent", "s", 0)
	other := message("$other", "o", 0)
	addMessages(t, s, thread, a, b, sent)
	addMessages(t, s, otherThread, other)
	if err := s.AddEntries(t.Context(), thread, []agent.Message{sent}, []agent.Entry{entry("p"), entry("r")}); err != nil {
		t.Fatalf("AddEntries() error = %v", err)
	}

	if err := s.DeleteMessages(t.Context(), thread, []agent.Message{a, sent, other}); err != nil {
		t.Fatalf("DeleteMessages() error = %v", err)
	}

	if got := unsent(t, s, thread); len(got) != 1 || got[0].EventID != "$b" {
		t.Errorf("unsent = %+v, want only $b", got)
	}
	if got := unsent(t, s, otherThread); len(got) != 1 {
		t.Errorf("other thread unsent = %+v, want it untouched", got)
	}
	var n int
	if err := s.db.QueryRow(t.Context(), "SELECT COUNT(*) FROM history_messages WHERE event_id = '$sent'").Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Errorf("sent message rows = %d, want it kept", n)
	}
}

func TestAddMessageRequiresEventID(t *testing.T) {
	t.Parallel()
	s := open(t)

	err := s.AddMessage(t.Context(), thread, message("", "x", 0))

	if err == nil {
		t.Fatal("AddMessage() error = nil, want an error for an empty event ID")
	}
	if got := unsent(t, s, thread); len(got) != 0 {
		t.Errorf("unsent = %+v, want nothing stored", got)
	}
}

func TestAddEntriesKeepsTurnOrder(t *testing.T) {
	t.Parallel()
	s := open(t)
	sent := message("$a", "a", 0)
	if err := s.AddMessage(t.Context(), thread, sent); err != nil {
		t.Fatalf("AddMessage() error = %v", err)
	}
	turn := []agent.Entry{entry("prompt"), entry("call"), entry("result"), entry("answer")}

	if err := s.AddEntries(t.Context(), thread, []agent.Message{sent}, turn); err != nil {
		t.Fatalf("AddEntries() error = %v", err)
	}

	entries, unsent, err := s.Load(t.Context(), thread)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if len(entries) != len(turn) {
		t.Fatalf("entries = %d, want %d", len(entries), len(turn))
	}
	for i := range turn {
		if string(entries[i]) != string(turn[i]) {
			t.Errorf("entry %d = %s, want %s", i, entries[i], turn[i])
		}
	}
	if len(unsent) != 0 {
		t.Errorf("unsent = %v, want none", unsent)
	}
}

func TestAddEntriesRejectsEmptyTurn(t *testing.T) {
	t.Parallel()
	s := open(t)

	if err := s.AddEntries(t.Context(), thread, nil, nil); err == nil {
		t.Fatal("AddEntries() error = nil, want an error")
	}
}
