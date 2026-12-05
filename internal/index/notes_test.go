package index

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	_ "modernc.org/sqlite"
)

func openTest(t *testing.T) (*Index, string) {
	t.Helper()
	p := filepath.Join(t.TempDir(), "index.db")
	x, err := Open(context.Background(), p)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = x.Close() })
	return x, p
}

func schemaVersion(t *testing.T, db *sql.DB) int {
	t.Helper()
	var v int
	if err := db.QueryRow("SELECT MAX(version) FROM schema_migrations").Scan(&v); err != nil {
		t.Fatal(err)
	}
	return v
}

// undo0004 turns a version-4 database back into a version-3 one.
func undo0004(t *testing.T, db *sql.DB) {
	t.Helper()
	for _, q := range []string{
		"DROP TABLE note_aliases", "DROP TABLE note_tags", "DROP TABLE note_headings", "DROP TABLE note_links", "DROP TABLE note_tasks",
		"DROP INDEX notes_name_key",
		"ALTER TABLE notes DROP COLUMN name_key", "ALTER TABLE notes DROP COLUMN metadata_version",
		"ALTER TABLE notes DROP COLUMN frontmatter_json", "ALTER TABLE notes DROP COLUMN frontmatter_error",
		"DELETE FROM schema_migrations WHERE version = 4",
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
}

func TestMigrateEmptyFileAndReopen(t *testing.T) {
	ctx := context.Background()
	p := filepath.Join(t.TempDir(), "index.db")
	// An M1 database: a valid SQLite file with no tables.
	db, err := sql.Open("sqlite", DSN(p))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("PRAGMA user_version = 0"); err != nil {
		t.Fatal(err)
	}
	db.Close()

	x, err := Open(ctx, p)
	if err != nil {
		t.Fatalf("Open M1 database: %v", err)
	}
	if v := schemaVersion(t, x.DB()); v != 4 || SchemaVersion() != 4 {
		t.Errorf("version = %d (binary %d), want 4", v, SchemaVersion())
	}
	for _, table := range []string{"notes", "notes_fts", "skipped_objects", "sync_status", "operations",
		"note_aliases", "note_tags", "note_headings", "note_links", "note_tasks"} {
		var n int
		if err := x.DB().QueryRow("SELECT count(*) FROM sqlite_master WHERE name = ?", table).Scan(&n); err != nil || n != 1 {
			t.Errorf("table %s: count %d, err %v", table, n, err)
		}
	}
	x.Close()

	x, err = Open(ctx, p)
	if err != nil {
		t.Fatalf("re-open at version 4: %v", err)
	}
	var rows int
	_ = x.DB().QueryRow("SELECT count(*) FROM schema_migrations").Scan(&rows)
	if rows != 4 {
		t.Errorf("schema_migrations rows = %d, want 4", rows)
	}
	x.Close()
}

func TestFutureSchemaVersionFails(t *testing.T) {
	x, p := openTest(t)
	if _, err := x.DB().Exec("INSERT INTO schema_migrations (version, applied_at) VALUES (5, 'x')"); err != nil {
		t.Fatal(err)
	}
	x.Close()
	_, err := Open(context.Background(), p)
	want := "index: schema version 5 is newer than this binary supports (4)"
	if err == nil || err.Error() != want {
		t.Fatalf("err = %v, want %q", err, want)
	}
}

func TestUpsertReplacesFTSRow(t *testing.T) {
	ctx := context.Background()
	x, _ := openTest(t)
	body := "# Plan\n"
	sum := sha256.Sum256([]byte(body))
	now := time.Date(2026, 12, 4, 10, 0, 0, 123, time.UTC)
	n := Note{
		Path: "Projects/Plan.md", ContentHash: ContentHash([]byte(body)), SizeBytes: int64(len(body)),
		RemoteETag: `"e1"`, RemoteLastModified: "2026-12-04T10:00:00Z", RemoteSize: 7, IndexedAt: now, SyncState: StateSynced,
	}
	if err := x.UpsertNote(ctx, n, body); err != nil {
		t.Fatal(err)
	}
	notes, err := x.Notes(ctx)
	if err != nil {
		t.Fatal(err)
	}
	got := notes["Projects/Plan.md"]
	if got.Title != "Plan" || got.Folder != "Projects" || got.ContentHash != "sha256:"+hex.EncodeToString(sum[:]) ||
		got.SizeBytes != 7 || got.SyncState != StateSynced || !got.IndexedAt.Equal(now) {
		t.Errorf("row = %+v", got)
	}

	n.ContentHash = ContentHash([]byte("replaced text"))
	if err := x.UpsertNote(ctx, n, "replaced text"); err != nil {
		t.Fatal(err)
	}
	var fts int
	_ = x.DB().QueryRow("SELECT count(*) FROM notes_fts").Scan(&fts)
	if fts != 1 {
		t.Errorf("notes_fts rows = %d, want 1", fts)
	}
	if hits, _ := x.Search(ctx, "plan", 10); len(hits) != 1 { // path and title still match
		t.Errorf("hits for plan = %v", hits)
	}
	if hits, _ := x.Search(ctx, "replaced", 10); len(hits) != 1 {
		t.Errorf("hits for replaced = %v", hits)
	}
	var stale int
	_ = x.DB().QueryRow("SELECT count(*) FROM notes_fts WHERE notes_fts MATCH 'body:Plan'").Scan(&stale)
	if stale != 0 {
		t.Errorf("old body still indexed")
	}

	if err := x.UpdateRemoteMeta(ctx, n.Path, `"e2"`, "2026-12-04T11:00:00Z", 13); err != nil {
		t.Fatal(err)
	}
	notes, _ = x.Notes(ctx)
	if g := notes[n.Path]; g.RemoteETag != `"e2"` || g.RemoteSize != 13 {
		t.Errorf("after UpdateRemoteMeta: %+v", g)
	}

	if err := x.DeleteNote(ctx, n.Path); err != nil {
		t.Fatal(err)
	}
	_ = x.DB().QueryRow("SELECT count(*) FROM notes_fts").Scan(&fts)
	notes, _ = x.Notes(ctx)
	if fts != 0 || len(notes) != 0 {
		t.Errorf("after delete: fts %d, notes %d", fts, len(notes))
	}
}

func TestUpdateRemoteMetaPromotesUnverified(t *testing.T) {
	ctx := context.Background()
	x, _ := openTest(t)
	n := Note{Path: "a.md", ContentHash: ContentHash([]byte("a")), SizeBytes: 1, RemoteSize: -1, SyncState: StateUnverified}
	if err := x.UpsertNote(ctx, n, "a"); err != nil {
		t.Fatal(err)
	}
	if err := x.UpdateRemoteMeta(ctx, "a.md", `"e"`, "2026-12-04T10:00:00Z", 1); err != nil {
		t.Fatal(err)
	}
	notes, _ := x.Notes(ctx)
	if notes["a.md"].SyncState != StateSynced {
		t.Errorf("state = %q, want synced", notes["a.md"].SyncState)
	}
}

func TestSearch(t *testing.T) {
	ctx := context.Background()
	x, _ := openTest(t)
	for p, body := range map[string]string{"Drinks/Coffee.md": "Café au lait", "Other.md": "nothing here"} {
		if err := x.UpsertNote(ctx, Note{Path: p, ContentHash: ContentHash([]byte(body)), SyncState: StateSynced}, body); err != nil {
			t.Fatal(err)
		}
	}
	hits, err := x.Search(ctx, "cafe", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 1 || hits[0].Path != "Drinks/Coffee.md" || hits[0].Title != "Coffee" || !strings.Contains(hits[0].Snippet, "[Café]") {
		t.Fatalf("hits = %+v", hits)
	}
	if hits[0].Rank >= 0 {
		t.Errorf("rank = %v, want negative bm25", hits[0].Rank)
	}
	if _, err := x.Search(ctx, `"unterminated`, 10); !errors.Is(err, ErrInvalidQuery) {
		t.Errorf("bad syntax err = %v, want ErrInvalidQuery", err)
	}
	for _, limit := range []int{0, 101} {
		if _, err := x.Search(ctx, "cafe", limit); err == nil {
			t.Errorf("limit %d accepted", limit)
		}
	}
}

func TestSkippedAndReset(t *testing.T) {
	ctx := context.Background()
	x, _ := openTest(t)
	at := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	key := "vault/a\xffb.md"
	if err := x.PutSkipped(ctx, Skipped{Key: key, Reason: ReasonInvalidPath, RemoteETag: `"e"`, RemoteLastModified: "2026-12-04T10:00:00Z", RemoteSize: 3, SeenAt: at}); err != nil {
		t.Fatal(err)
	}
	if err := x.PutSkipped(ctx, Skipped{Key: key, Reason: ReasonTooLarge, RemoteSize: 9, SeenAt: at}); err != nil {
		t.Fatal(err)
	}
	sk, err := x.Skipped(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if s := sk[key]; len(sk) != 1 || s.Reason != ReasonTooLarge || s.RemoteSize != 9 || !s.SeenAt.Equal(at) {
		t.Errorf("skipped = %+v", sk)
	}
	if err := x.PutSkipped(ctx, Skipped{Key: "k", Reason: "bogus", SeenAt: at}); err == nil {
		t.Error("unknown reason accepted")
	}

	if err := x.UpsertNote(ctx, Note{Path: "a.md", ContentHash: "h", SyncState: StateSynced}, "a"); err != nil {
		t.Fatal(err)
	}
	if err := x.RecordPoll(ctx, PollRecord{At: at, Outcome: OutcomeSuccess}); err != nil {
		t.Fatal(err)
	}
	if err := x.Reset(ctx); err != nil {
		t.Fatal(err)
	}
	notes, _ := x.Notes(ctx)
	sk, _ = x.Skipped(ctx)
	var fts int
	_ = x.DB().QueryRow("SELECT count(*) FROM notes_fts").Scan(&fts)
	st, _ := x.Status(ctx)
	if len(notes) != 0 || len(sk) != 0 || fts != 0 || st.InitialSyncCompletedAt == nil {
		t.Errorf("after Reset: notes %d, skipped %d, fts %d, status %+v", len(notes), len(sk), fts, st)
	}
	if err := x.DeleteSkipped(ctx, key); err != nil {
		t.Fatal(err)
	}
}

func TestRecordPollOutcomes(t *testing.T) {
	ctx := context.Background()
	x, _ := openTest(t)
	t1 := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	t2, t3, t4 := t1.Add(time.Minute), t1.Add(2*time.Minute), t1.Add(3*time.Minute)

	st, err := x.Status(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if st.InitialSyncCompletedAt != nil || st.LastAttemptAt != nil || st.StorageReachable {
		t.Errorf("initial status = %+v", st)
	}

	steps := []struct {
		rec   PollRecord
		check func(Status) bool
	}{
		{PollRecord{At: t1, Outcome: OutcomeListingFailed, Error: "boom"}, func(s Status) bool {
			return s.LastAttemptAt.Equal(t1) && s.LastSuccessAt == nil && s.InitialSyncCompletedAt == nil && s.LastError == "boom" && !s.StorageReachable
		}},
		{PollRecord{At: t2, Outcome: OutcomeSuccess}, func(s Status) bool {
			return s.LastSuccessAt.Equal(t2) && s.InitialSyncCompletedAt.Equal(t2) && s.LastError == "" && s.StorageReachable && !s.DeletionGuardTripped
		}},
		{PollRecord{At: t3, Outcome: OutcomeGuardTripped, Error: "deletion_guard"}, func(s Status) bool {
			return s.LastAttemptAt.Equal(t3) && s.LastSuccessAt.Equal(t2) && s.LastError == "deletion_guard" && s.StorageReachable && s.DeletionGuardTripped
		}},
		{PollRecord{At: t4, Outcome: OutcomePartial, Error: "download_failed: 1 notes"}, func(s Status) bool {
			return s.LastAttemptAt.Equal(t4) && s.LastSuccessAt.Equal(t2) && s.LastError == "download_failed: 1 notes" && !s.DeletionGuardTripped
		}},
		{PollRecord{At: t4.Add(time.Minute), Outcome: OutcomeSuccess}, func(s Status) bool {
			return s.InitialSyncCompletedAt.Equal(t2) && s.LastSuccessAt.Equal(t4.Add(time.Minute))
		}},
	}
	for i, step := range steps {
		if err := x.RecordPoll(ctx, step.rec); err != nil {
			t.Fatal(err)
		}
		st, err := x.Status(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if !step.check(st) {
			t.Errorf("step %d (%s): status = %+v", i, step.rec.Outcome, st)
		}
	}
	if err := x.RecordPoll(ctx, PollRecord{At: t1, Outcome: "nope"}); err == nil {
		t.Error("unknown outcome accepted")
	}
}
