-- v1: Store chat messages and model history
-- AUTOINCREMENT never reuses an id, so ids give the order of a thread's entries.
CREATE TABLE history_entries (
	id         INTEGER PRIMARY KEY AUTOINCREMENT,
	room_id    TEXT    NOT NULL,
	root_id    TEXT    NOT NULL,
	entry      TEXT    NOT NULL,
	created_at INTEGER NOT NULL
) STRICT;

CREATE INDEX history_entries_thread ON history_entries (room_id, root_id, id);

CREATE TABLE history_messages (
	event_id TEXT    PRIMARY KEY CHECK (event_id <> ''),
	room_id  TEXT    NOT NULL,
	root_id  TEXT    NOT NULL,
	sender   TEXT    NOT NULL,
	text     TEXT    NOT NULL,
	sent_at  INTEGER NOT NULL,
	entry_id INTEGER REFERENCES history_entries (id)
) STRICT;

CREATE INDEX history_messages_unsent ON history_messages (room_id, root_id, sent_at) WHERE entry_id IS NULL;
