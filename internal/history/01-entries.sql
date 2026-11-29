-- v1: Store thread history
CREATE TABLE history_entries (
	room_id    TEXT    NOT NULL,
	root_id    TEXT    NOT NULL,
	seq        INTEGER NOT NULL,
	entry      TEXT    NOT NULL,
	created_at INTEGER NOT NULL,
	PRIMARY KEY (room_id, root_id, seq)
) STRICT;
