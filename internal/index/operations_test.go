package index

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestOperationsJournal(t *testing.T) {
	ctx := context.Background()
	x, _ := openTest(t)
	t0 := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	ops := []Operation{
		{ID: "op_b", CreatedAt: t0.Add(time.Second)},
		{ID: "op_a", CreatedAt: t0},
		{ID: "op_c", CreatedAt: t0.Add(500 * time.Millisecond)},
		{ID: "op_d", CreatedAt: t0.Add(2 * time.Second)},
	}
	ops[2].BaseHash = "sha256:base"
	for _, op := range ops {
		op.Client, op.Tool, op.Path, op.ContentHash, op.State, op.UpdatedAt = "agent", "create_note", "Inbox/a.md", "sha256:x", OpPending, op.CreatedAt
		if err := x.InsertOperation(ctx, op); err != nil {
			t.Fatal(err)
		}
	}
	got, err := x.OperationsByState(ctx, OpPending)
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, op := range got {
		ids = append(ids, op.ID)
	}
	if want := "op_a op_c op_b op_d"; strings.Join(ids, " ") != want {
		t.Errorf("pending order = %v, want %s", ids, want)
	}
	if got[0].BaseHash != "" || got[1].BaseHash != "sha256:base" {
		t.Errorf("base hashes = %q, %q; want \"\", sha256:base", got[0].BaseHash, got[1].BaseHash)
	}
	if got[0].Client != "agent" || got[0].Tool != "create_note" || got[0].Path != "Inbox/a.md" || got[0].ContentHash != "sha256:x" || !got[0].CreatedAt.Equal(t0) {
		t.Errorf("row = %+v", got[0])
	}

	t1 := t0.Add(time.Hour)
	if err := x.SetOperationState(ctx, "op_a", OpApplied, "", t1); err != nil {
		t.Fatal(err)
	}
	if err := x.SetOperationState(ctx, "op_b", OpFailed, "exists", t1); err != nil {
		t.Fatal(err)
	}
	if err := x.SetOperationState(ctx, "missing", OpFailed, "", t1); err == nil {
		t.Error("SetOperationState of a missing id succeeded")
	}
	failed, _ := x.OperationsByState(ctx, OpFailed)
	if len(failed) != 1 || failed[0].Error != "exists" || !failed[0].UpdatedAt.Equal(t1) {
		t.Errorf("failed = %+v", failed)
	}

	n, err := x.MarkPendingUncertain(ctx, t1)
	if err != nil || n != 2 {
		t.Fatalf("MarkPendingUncertain = %d, %v; want 2", n, err)
	}
	if p, _ := x.OperationsByState(ctx, OpPending); len(p) != 0 {
		t.Errorf("pending left: %+v", p)
	}
	if err := x.SetOperationState(ctx, "op_c", OpNotApplied, "absent", t1.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}

	// op_a and op_b were updated at t1, op_c later, op_d is uncertain.
	n, err = x.DeleteResolvedOperations(ctx, t1.Add(time.Minute))
	if err != nil || n != 2 {
		t.Fatalf("DeleteResolvedOperations = %d, %v; want 2", n, err)
	}
	for state, want := range map[string]int{OpApplied: 0, OpFailed: 0, OpNotApplied: 1, OpUncertain: 1} {
		if got, _ := x.OperationsByState(ctx, state); len(got) != want {
			t.Errorf("%s: %d rows, want %d", state, len(got), want)
		}
	}
	if _, err := x.DeleteResolvedOperations(ctx, t1.Add(1000*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if got, _ := x.OperationsByState(ctx, OpUncertain); len(got) != 1 {
		t.Errorf("retention deleted an uncertain operation")
	}
}

func TestMigrationAddsOperations(t *testing.T) {
	ctx := context.Background()
	x, p := openTest(t)
	// Turn the database back into a version-1 database with a note.
	undo0004(t, x.DB())
	for _, q := range []string{"DROP TABLE operations", "DELETE FROM schema_migrations WHERE version IN (2, 3)",
		`INSERT INTO notes (path, title, folder, content_hash, size_bytes, remote_etag, remote_last_modified, remote_size, indexed_at, sync_state)
  VALUES ('a.md','a','','h',1,'','',-1,'2026-12-04T10:00:00Z','synced')`,
		"INSERT INTO notes_fts (rowid, path, title, body) SELECT id, path, title, 'a' FROM notes WHERE path = 'a.md'"} {
		if _, err := x.DB().Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	x.Close()

	x, err := Open(ctx, p)
	if err != nil {
		t.Fatal(err)
	}
	defer x.Close()
	if v := schemaVersion(t, x.DB()); v != 4 {
		t.Errorf("version = %d, want 4", v)
	}
	if _, err := x.NoteByPath(ctx, "a.md"); err != nil {
		t.Errorf("note lost in migration: %v", err)
	}
	op := Operation{ID: "op_1", Client: "c", Tool: "create_note", Path: "b.md", ContentHash: "h", State: OpUncertain, CreatedAt: time.Now(), UpdatedAt: time.Now()}
	if err := x.InsertOperation(ctx, op); err != nil {
		t.Fatal(err)
	}
	if err := x.Reset(ctx); err != nil {
		t.Fatal(err)
	}
	if got, _ := x.OperationsByState(ctx, OpUncertain); len(got) != 1 {
		t.Errorf("Reset dropped operations: %+v", got)
	}
}

func TestMigrationAddsBaseHash(t *testing.T) {
	ctx := context.Background()
	x, p := openTest(t)
	// Turn the database back into a version-2 database with a create row.
	undo0004(t, x.DB())
	for _, q := range []string{"ALTER TABLE operations DROP COLUMN base_hash", "DELETE FROM schema_migrations WHERE version = 3"} {
		if _, err := x.DB().Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := x.DB().Exec(`INSERT INTO operations (id, client, tool, path, content_hash, state, error, created_at, updated_at)
  VALUES ('op_1', 'c', 'create_note', 'a.md', 'h', 'uncertain', '', '2026-12-04T10:00:00Z', '2026-12-04T10:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	x.Close()

	x, err := Open(ctx, p)
	if err != nil {
		t.Fatal(err)
	}
	defer x.Close()
	if v := schemaVersion(t, x.DB()); v != 4 {
		t.Errorf("version = %d, want 4", v)
	}
	got, err := x.OperationsByState(ctx, OpUncertain)
	if err != nil || len(got) != 1 || got[0].ID != "op_1" || got[0].BaseHash != "" {
		t.Errorf("operations = %+v, %v", got, err)
	}
}
