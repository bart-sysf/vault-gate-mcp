package index

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// ErrNotFound means no note row exists for a path.
var ErrNotFound = errors.New("index: note not found")

const noteColumns = `id, path, title, folder, content_hash, size_bytes, remote_etag,
  remote_last_modified, remote_size, indexed_at, sync_state`

type scanner interface{ Scan(dest ...any) error }

func scanNote(s scanner) (Note, error) {
	var n Note
	var indexedAt string
	if err := s.Scan(&n.ID, &n.Path, &n.Title, &n.Folder, &n.ContentHash, &n.SizeBytes, &n.RemoteETag,
		&n.RemoteLastModified, &n.RemoteSize, &indexedAt, &n.SyncState); err != nil {
		return Note{}, err
	}
	t, err := time.Parse(time.RFC3339Nano, indexedAt)
	if err != nil {
		return Note{}, err
	}
	n.IndexedAt = t
	return n, nil
}

// folderFilter returns a condition on column col that selects paths below
// folder, compared as a substring so that "%" and "_" in folder names are
// plain characters.
func folderFilter(col string) string {
	return "substr(" + col + ", 1, length(?) + 1) = ? || '/'"
}

// NoteByPath returns the note row for p, or ErrNotFound.
func (x *Index) NoteByPath(ctx context.Context, p string) (Note, error) {
	n, err := scanNote(x.db.QueryRowContext(ctx, "SELECT "+noteColumns+" FROM notes WHERE path = ?", p))
	if errors.Is(err, sql.ErrNoRows) {
		return Note{}, ErrNotFound
	}
	if err != nil {
		return Note{}, fmt.Errorf("index: note: %w", err)
	}
	return n, nil
}

// EachNote calls fn for every note with a path greater than after, in byte
// order of path, until fn returns false. With folder "" it visits every note
// (recursive) or the notes at the root (not recursive); otherwise the notes
// below folder (recursive) or directly in it (not recursive).
func (x *Index) EachNote(ctx context.Context, after, folder string, recursive bool, fn func(Note) (more bool)) error {
	q := "SELECT " + noteColumns + " FROM notes WHERE path > ?"
	args := []any{after}
	switch {
	case !recursive:
		q += " AND folder = ?"
		args = append(args, folder)
	case folder != "":
		q += " AND " + folderFilter("path")
		args = append(args, folder, folder)
	}
	q += " ORDER BY path"
	rows, err := x.db.QueryContext(ctx, q, args...)
	if err != nil {
		return fmt.Errorf("index: each note: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		n, err := scanNote(rows)
		if err != nil {
			return fmt.Errorf("index: each note: %w", err)
		}
		if !fn(n) {
			return nil
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("index: each note: %w", err)
	}
	return nil
}

// SearchEach runs the FTS5 query fts, optionally limited to the notes below
// folder, and calls fn with each hit, best match first, until fn returns
// false. A query syntax error returns an error wrapping ErrInvalidQuery.
func (x *Index) SearchEach(ctx context.Context, fts, folder string, fn func(Hit) (more bool)) error {
	q := `SELECT n.path, n.title, n.content_hash, snippet(notes_fts, 2, '[', ']', '…', 16), rank
FROM notes_fts JOIN notes n ON n.id = notes_fts.rowid WHERE notes_fts MATCH ?`
	args := []any{fts}
	if folder != "" {
		q += " AND " + folderFilter("n.path")
		args = append(args, folder, folder)
	}
	q += " ORDER BY rank"
	rows, err := x.db.QueryContext(ctx, q, args...)
	if err != nil {
		return searchErr(err)
	}
	defer rows.Close()
	for rows.Next() {
		var h Hit
		if err := rows.Scan(&h.Path, &h.Title, &h.Revision, &h.Snippet, &h.Rank); err != nil {
			return searchErr(err)
		}
		if !fn(h) {
			return nil
		}
	}
	if err := rows.Err(); err != nil {
		return searchErr(err)
	}
	return nil
}
