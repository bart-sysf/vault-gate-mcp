-- Obsidian metadata extracted by markdown.Parse. Rows with metadata_version
-- below index.MetadataVersion are re-extracted by the startup Reconcile.
ALTER TABLE notes ADD COLUMN name_key TEXT NOT NULL DEFAULT '';
ALTER TABLE notes ADD COLUMN metadata_version INTEGER NOT NULL DEFAULT 0;
ALTER TABLE notes ADD COLUMN frontmatter_json TEXT NOT NULL DEFAULT ''; -- '' = no frontmatter
ALTER TABLE notes ADD COLUMN frontmatter_error TEXT NOT NULL DEFAULT '';
UPDATE notes SET name_key = lower(substr(path, length(rtrim(path, replace(path, '/', ''))) + 1));
CREATE INDEX notes_name_key ON notes (name_key);
CREATE TABLE note_aliases (
  note_id INTEGER NOT NULL REFERENCES notes(id) ON DELETE CASCADE,
  ord     INTEGER NOT NULL,
  alias   TEXT NOT NULL,
  PRIMARY KEY (note_id, ord)
);
CREATE TABLE note_tags (
  note_id INTEGER NOT NULL REFERENCES notes(id) ON DELETE CASCADE,
  tag     TEXT NOT NULL,
  PRIMARY KEY (note_id, tag)
);
CREATE INDEX note_tags_tag ON note_tags (tag);
CREATE TABLE note_headings (
  note_id INTEGER NOT NULL REFERENCES notes(id) ON DELETE CASCADE,
  ord     INTEGER NOT NULL,
  level   INTEGER NOT NULL,
  text    TEXT NOT NULL,
  line    INTEGER NOT NULL,
  PRIMARY KEY (note_id, ord)
);
CREATE TABLE note_links (
  note_id  INTEGER NOT NULL REFERENCES notes(id) ON DELETE CASCADE,
  ord      INTEGER NOT NULL,
  line     INTEGER NOT NULL,
  kind     TEXT NOT NULL CHECK (kind IN ('wikilink', 'markdown')),
  embed    INTEGER NOT NULL,
  raw      TEXT NOT NULL,
  target   TEXT NOT NULL,
  subpath  TEXT NOT NULL,
  display  TEXT NOT NULL,
  name_key TEXT NOT NULL,
  PRIMARY KEY (note_id, ord)
);
CREATE INDEX note_links_name_key ON note_links (name_key);
CREATE TABLE note_tasks (
  note_id INTEGER NOT NULL REFERENCES notes(id) ON DELETE CASCADE,
  ord     INTEGER NOT NULL,
  line    INTEGER NOT NULL,
  status  TEXT NOT NULL,
  done    INTEGER NOT NULL,
  text    TEXT NOT NULL,
  heading TEXT NOT NULL,
  PRIMARY KEY (note_id, ord)
);
