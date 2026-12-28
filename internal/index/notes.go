package index

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"path"
	"strings"
	"time"
)

// Note sync states.
const (
	StateSynced     = "synced"
	StateUnverified = "unverified"
)

// Skip reasons.
const (
	ReasonTooLarge     = "too_large"
	ReasonInvalidUTF8  = "invalid_utf8"
	ReasonInvalidPath  = "invalid_path"
	ReasonPathConflict = "path_conflict"
)

// Poll outcomes.
const (
	OutcomeListingFailed = "listing_failed"
	OutcomeGuardTripped  = "guard_tripped"
	OutcomePartial       = "partial"
	OutcomeSuccess       = "success"
)

// MetadataVersion is the version of the extracted note metadata. Bump it when
// markdown.Parse output changes, so that the startup Reconcile re-extracts
// the metadata of every note.
const MetadataVersion = 2

// ErrInvalidQuery wraps full-text query syntax errors.
var ErrInvalidQuery = errors.New("index: invalid search query")

// Note is one row of the notes table.
type Note struct {
	ID                 int64
	Path               string // vault-relative, byte-exact
	Title              string // base name without ".md"; derived from Path when empty
	Folder             string // parent path, "" at the root; derived from Path when Title is empty
	ContentHash        string // "sha256:" + 64 lowercase hex
	SizeBytes          int64
	RemoteETag         string // "" when unknown
	RemoteLastModified string // RFC 3339 UTC seconds, "" when unknown
	RemoteSize         int64  // -1 when unknown
	IndexedAt          time.Time
	SyncState          string
	MetadataVersion    int // version of the extracted metadata, 0 before extraction
}

// Skipped is one row of the skipped_objects table.
type Skipped struct {
	Key                string // full object key bytes
	Reason             string
	RemoteETag         string
	RemoteLastModified string
	RemoteSize         int64
	SeenAt             time.Time
}

// Status is the sync_status row.
type Status struct {
	InitialSyncCompletedAt *time.Time
	LastAttemptAt          *time.Time
	LastSuccessAt          *time.Time
	LastError              string
	StorageReachable       bool
	DeletionGuardTripped   bool
}

// PollRecord is the result of one poll, written by RecordPoll.
type PollRecord struct {
	At      time.Time
	Outcome string
	Error   string
}

// Hit is one search result.
type Hit struct {
	Path     string
	Title    string
	Revision string // the note's content_hash; set by SearchEach only
	Snippet  string
	Rank     float64
}

// ContentHash returns "sha256:" followed by the lowercase hex SHA-256 of data.
func ContentHash(data []byte) string {
	sum := sha256.Sum256(data)
	return "sha256:" + hex.EncodeToString(sum[:])
}

// TitleAndFolder returns the base name of p without ".md" and its parent
// folder ("" at the root).
func TitleAndFolder(p string) (title, folder string) {
	folder = path.Dir(p)
	if folder == "." {
		folder = ""
	}
	return strings.TrimSuffix(path.Base(p), ".md"), folder
}

func formatTime(t time.Time) string { return t.UTC().Format(time.RFC3339Nano) }

func parseTime(s sql.NullString) (*time.Time, error) {
	if !s.Valid || s.String == "" {
		return nil, nil
	}
	t, err := time.Parse(time.RFC3339Nano, s.String)
	if err != nil {
		return nil, err
	}
	return &t, nil
}

func (x *Index) inTx(ctx context.Context, fn func(*sql.Tx) error) error {
	tx, err := x.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	// Also releases the transaction when fn crashes. A no-op after a commit.
	defer func() { _ = tx.Rollback() }()
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

// UpsertNote inserts or replaces the note row for n.Path, its full-text entry
// and its metadata, extracted from body, in one transaction.
func (x *Index) UpsertNote(ctx context.Context, n Note, body string) error {
	if n.Title == "" {
		n.Title, n.Folder = TitleAndFolder(n.Path)
	}
	if n.IndexedAt.IsZero() {
		n.IndexedAt = time.Now()
	}
	m, err := extract(body)
	if err != nil {
		return fmt.Errorf("index: upsert note %q: %w", n.Path, err)
	}
	err = x.inTx(ctx, func(tx *sql.Tx) error {
		var id int64
		err := tx.QueryRowContext(ctx, `INSERT INTO notes
  (path, title, folder, content_hash, size_bytes, remote_etag, remote_last_modified, remote_size, indexed_at, sync_state)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(path) DO UPDATE SET
  title = excluded.title, folder = excluded.folder, content_hash = excluded.content_hash,
  size_bytes = excluded.size_bytes, remote_etag = excluded.remote_etag,
  remote_last_modified = excluded.remote_last_modified, remote_size = excluded.remote_size,
  indexed_at = excluded.indexed_at, sync_state = excluded.sync_state
RETURNING id`,
			n.Path, n.Title, n.Folder, n.ContentHash, n.SizeBytes, n.RemoteETag, n.RemoteLastModified,
			n.RemoteSize, formatTime(n.IndexedAt), n.SyncState).Scan(&id)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM notes_fts WHERE rowid = ?", id); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO notes_fts (rowid, path, title, body) VALUES (?, ?, ?, ?)",
			id, n.Path, n.Title, body); err != nil {
			return err
		}
		return writeMeta(ctx, tx, id, n.Path, m)
	})
	if err != nil {
		return fmt.Errorf("index: upsert note %q: %w", n.Path, err)
	}
	return nil
}

// DeleteNote removes the note row for p, its full-text entry and its
// metadata.
func (x *Index) DeleteNote(ctx context.Context, p string) error {
	err := x.inTx(ctx, func(tx *sql.Tx) error {
		var id int64
		err := tx.QueryRowContext(ctx, "DELETE FROM notes WHERE path = ? RETURNING id", p).Scan(&id)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, "DELETE FROM notes_fts WHERE rowid = ?", id)
		return err
	})
	if err != nil {
		return fmt.Errorf("index: delete note %q: %w", p, err)
	}
	return nil
}

// UpdateRemoteMeta stores new remote metadata for p and marks it synced.
func (x *Index) UpdateRemoteMeta(ctx context.Context, p, etag, lastModified string, size int64) error {
	_, err := x.db.ExecContext(ctx, `UPDATE notes SET remote_etag = ?, remote_last_modified = ?, remote_size = ?,
  sync_state = 'synced' WHERE path = ?`, etag, lastModified, size, p)
	if err != nil {
		return fmt.Errorf("index: update note %q: %w", p, err)
	}
	return nil
}

// Notes returns every note row keyed by path.
func (x *Index) Notes(ctx context.Context) (map[string]Note, error) {
	rows, err := x.db.QueryContext(ctx, "SELECT "+noteColumns+" FROM notes")
	if err != nil {
		return nil, fmt.Errorf("index: notes: %w", err)
	}
	defer rows.Close()
	out := map[string]Note{}
	for rows.Next() {
		n, err := scanNote(rows)
		if err != nil {
			return nil, fmt.Errorf("index: notes: %w", err)
		}
		out[n.Path] = n
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("index: notes: %w", err)
	}
	return out, nil
}

// Skipped returns every skipped object keyed by its key.
func (x *Index) Skipped(ctx context.Context) (map[string]Skipped, error) {
	rows, err := x.db.QueryContext(ctx, `SELECT key, reason, remote_etag, remote_last_modified, remote_size, seen_at
FROM skipped_objects`)
	if err != nil {
		return nil, fmt.Errorf("index: skipped: %w", err)
	}
	defer rows.Close()
	out := map[string]Skipped{}
	for rows.Next() {
		var s Skipped
		var key []byte
		var seenAt string
		if err := rows.Scan(&key, &s.Reason, &s.RemoteETag, &s.RemoteLastModified, &s.RemoteSize, &seenAt); err != nil {
			return nil, fmt.Errorf("index: skipped: %w", err)
		}
		if s.SeenAt, err = time.Parse(time.RFC3339Nano, seenAt); err != nil {
			return nil, fmt.Errorf("index: skipped: %w", err)
		}
		s.Key = string(key)
		out[s.Key] = s
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("index: skipped: %w", err)
	}
	return out, nil
}

// PutSkipped inserts or replaces a skipped object.
func (x *Index) PutSkipped(ctx context.Context, s Skipped) error {
	_, err := x.db.ExecContext(ctx, `INSERT INTO skipped_objects
  (key, reason, remote_etag, remote_last_modified, remote_size, seen_at) VALUES (?, ?, ?, ?, ?, ?)
ON CONFLICT(key) DO UPDATE SET reason = excluded.reason, remote_etag = excluded.remote_etag,
  remote_last_modified = excluded.remote_last_modified, remote_size = excluded.remote_size,
  seen_at = excluded.seen_at`,
		[]byte(s.Key), s.Reason, s.RemoteETag, s.RemoteLastModified, s.RemoteSize, formatTime(s.SeenAt))
	if err != nil {
		return fmt.Errorf("index: put skipped object: %w", err)
	}
	return nil
}

// DeleteSkipped removes a skipped object.
func (x *Index) DeleteSkipped(ctx context.Context, key string) error {
	if _, err := x.db.ExecContext(ctx, "DELETE FROM skipped_objects WHERE key = ?", []byte(key)); err != nil {
		return fmt.Errorf("index: delete skipped object: %w", err)
	}
	return nil
}

// Reset deletes every note with its metadata, every full-text entry and
// every skipped object. The sync status is kept.
func (x *Index) Reset(ctx context.Context) error {
	err := x.inTx(ctx, func(tx *sql.Tx) error {
		for _, q := range []string{"DELETE FROM notes", "DELETE FROM notes_fts", "DELETE FROM skipped_objects"} {
			if _, err := tx.ExecContext(ctx, q); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("index: reset: %w", err)
	}
	return nil
}

// Status returns the sync_status row.
func (x *Index) Status(ctx context.Context) (Status, error) {
	var st Status
	var initial, attempt, success sql.NullString
	err := x.db.QueryRowContext(ctx, `SELECT initial_sync_completed_at, last_attempt_at, last_success_at,
  last_error, storage_reachable, deletion_guard_tripped FROM sync_status WHERE id = 1`).
		Scan(&initial, &attempt, &success, &st.LastError, &st.StorageReachable, &st.DeletionGuardTripped)
	if err != nil {
		return Status{}, fmt.Errorf("index: status: %w", err)
	}
	for _, f := range []struct {
		src sql.NullString
		dst **time.Time
	}{{initial, &st.InitialSyncCompletedAt}, {attempt, &st.LastAttemptAt}, {success, &st.LastSuccessAt}} {
		if *f.dst, err = parseTime(f.src); err != nil {
			return Status{}, fmt.Errorf("index: status: %w", err)
		}
	}
	return st, nil
}

// RecordPoll writes the outcome of a poll to sync_status in one statement.
func (x *Index) RecordPoll(ctx context.Context, r PollRecord) error {
	at := formatTime(r.At)
	var q string
	var args []any
	switch r.Outcome {
	case OutcomeListingFailed:
		q = "UPDATE sync_status SET last_attempt_at = ?, last_error = ?, storage_reachable = 0 WHERE id = 1"
		args = []any{at, r.Error}
	case OutcomeGuardTripped:
		q = `UPDATE sync_status SET last_attempt_at = ?, last_error = ?, storage_reachable = 1,
  deletion_guard_tripped = 1 WHERE id = 1`
		args = []any{at, r.Error}
	case OutcomePartial:
		q = `UPDATE sync_status SET last_attempt_at = ?, last_error = ?, storage_reachable = 1,
  deletion_guard_tripped = 0 WHERE id = 1`
		args = []any{at, r.Error}
	case OutcomeSuccess:
		q = `UPDATE sync_status SET last_attempt_at = ?, last_success_at = ?,
  initial_sync_completed_at = COALESCE(initial_sync_completed_at, ?), last_error = '',
  storage_reachable = 1, deletion_guard_tripped = 0 WHERE id = 1`
		args = []any{at, at, at}
	default:
		return fmt.Errorf("index: unknown poll outcome %q", r.Outcome)
	}
	if _, err := x.db.ExecContext(ctx, q, args...); err != nil {
		return fmt.Errorf("index: record poll: %w", err)
	}
	return nil
}

// Search runs an FTS5 MATCH query over path, title and body, best match
// first. limit must be between 1 and 100. A query syntax error returns an
// error wrapping ErrInvalidQuery.
func (x *Index) Search(ctx context.Context, query string, limit int) ([]Hit, error) {
	if limit < 1 || limit > 100 {
		return nil, fmt.Errorf("index: search limit %d must be between 1 and 100", limit)
	}
	rows, err := x.db.QueryContext(ctx, `SELECT path, title, snippet(notes_fts, 2, '[', ']', '…', 16), rank
FROM notes_fts WHERE notes_fts MATCH ? ORDER BY rank LIMIT ?`, query, limit)
	if err != nil {
		return nil, searchErr(err)
	}
	defer rows.Close()
	var hits []Hit
	for rows.Next() {
		var h Hit
		if err := rows.Scan(&h.Path, &h.Title, &h.Snippet, &h.Rank); err != nil {
			return nil, searchErr(err)
		}
		hits = append(hits, h)
	}
	if err := rows.Err(); err != nil {
		return nil, searchErr(err)
	}
	return hits, nil
}

func searchErr(err error) error {
	msg := err.Error()
	if strings.Contains(msg, "fts5:") || strings.Contains(msg, "unterminated string") ||
		strings.Contains(msg, "syntax error") || strings.Contains(msg, "no such column") {
		return fmt.Errorf("%w: %s", ErrInvalidQuery, msg)
	}
	return fmt.Errorf("index: search: %w", err)
}
