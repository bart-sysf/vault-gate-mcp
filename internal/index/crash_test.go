package index

import (
	"context"
	"database/sql"
	"testing"
	"time"
)

func TestInTxRollsBackAfterCrash(t *testing.T) {
	x, _ := openTest(t)
	func() {
		defer func() {
			if recover() == nil {
				t.Error("no crash")
			}
		}()
		_ = x.inTx(context.Background(), func(tx *sql.Tx) error {
			if _, err := tx.Exec(`INSERT INTO notes
  (path, title, folder, content_hash, size_bytes, remote_etag, remote_last_modified, remote_size, indexed_at, sync_state)
VALUES ('crash.md', 'crash', '', '', 0, '', '', 0, '', 'synced')`); err != nil {
				t.Fatal(err)
			}
			panic("crash")
		})
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := x.UpsertNote(ctx, Note{Path: "a.md", SyncState: StateSynced}, "x"); err != nil {
		t.Fatal(err)
	}
	if _, err := x.NoteByPath(ctx, "crash.md"); err != ErrNotFound {
		t.Errorf("row of the crashed transaction: %v", err)
	}
}
