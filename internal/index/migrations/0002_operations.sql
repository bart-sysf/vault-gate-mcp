-- Operation journal of the writer: one row per PUT attempt.
CREATE TABLE IF NOT EXISTS operations (
  id           TEXT PRIMARY KEY,
  client       TEXT NOT NULL,
  tool         TEXT NOT NULL,
  path         TEXT NOT NULL,
  content_hash TEXT NOT NULL,
  state        TEXT NOT NULL CHECK (state IN ('pending', 'applied', 'failed', 'uncertain', 'not_applied')),
  error        TEXT NOT NULL DEFAULT '',
  created_at   TEXT NOT NULL,
  updated_at   TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS operations_state ON operations (state);
