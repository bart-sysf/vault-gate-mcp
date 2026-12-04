CREATE TABLE notes (
  id                   INTEGER PRIMARY KEY,
  path                 TEXT NOT NULL UNIQUE,
  title                TEXT NOT NULL,
  folder               TEXT NOT NULL,
  content_hash         TEXT NOT NULL,
  size_bytes           INTEGER NOT NULL,
  remote_etag          TEXT NOT NULL,
  remote_last_modified TEXT NOT NULL,
  remote_size          INTEGER NOT NULL,
  indexed_at           TEXT NOT NULL,
  sync_state           TEXT NOT NULL CHECK (sync_state IN ('synced', 'unverified'))
);
CREATE TABLE skipped_objects (
  key                  BLOB PRIMARY KEY,
  reason               TEXT NOT NULL CHECK (reason IN ('too_large', 'invalid_utf8', 'invalid_path', 'path_conflict')),
  remote_etag          TEXT NOT NULL,
  remote_last_modified TEXT NOT NULL,
  remote_size          INTEGER NOT NULL,
  seen_at              TEXT NOT NULL
);
CREATE TABLE sync_status (
  id                        INTEGER PRIMARY KEY CHECK (id = 1),
  initial_sync_completed_at TEXT,
  last_attempt_at           TEXT,
  last_success_at           TEXT,
  last_error                TEXT NOT NULL DEFAULT '',
  storage_reachable         INTEGER NOT NULL DEFAULT 0,
  deletion_guard_tripped    INTEGER NOT NULL DEFAULT 0
);
INSERT INTO sync_status (id) VALUES (1);
CREATE VIRTUAL TABLE notes_fts USING fts5(path, title, body, tokenize = 'unicode61 remove_diacritics 2');
