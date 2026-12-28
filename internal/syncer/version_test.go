package syncer

import (
	"context"
	"testing"

	"github.com/bart-sysf/vault-gate-mcp/internal/index"
)

// TestOldMetadataVersionReindexed covers a note whose metadata was read by the
// version before.
func TestOldMetadataVersionReindexed(t *testing.T) {
	e := newEnv(t, nil)
	e.set("a.md", "#tag\n")
	e.poll()
	if _, err := e.x.DB().Exec("UPDATE notes SET metadata_version = 1"); err != nil {
		t.Fatal(err)
	}
	e.reopen(nil)
	if _, err := e.s.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := e.notes()["a.md"].MetadataVersion; got != 2 || index.MetadataVersion != 2 {
		t.Errorf("metadata_version = %d, want 2", got)
	}
}
