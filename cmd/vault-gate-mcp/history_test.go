package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bart-sysf/vault-gate-mcp/internal/history"
)

func TestHistoryCommand(t *testing.T) {
	path, root, env := offlineConfig(t)
	// No history directory yet.
	code, out, errOut := runEnv(env, "history", "--config", path)
	if code != 0 || out != "" {
		t.Fatalf("missing dir: code=%d stdout=%q stderr=%s", code, out, errOut)
	}

	dir := filepath.Join(root, "history")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	h, err := history.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	const op = "op_0011223344556677"
	base := history.Record{Path: "Projects/Plan.md", OperationID: op, Client: "agent", Tool: "edit_note", CreatedAt: "2026-12-04T10:00:00Z"}
	backup := base
	backup.Kind, backup.Revision = history.KindBackup, "sha256:old"
	pending := base
	pending.Kind, pending.Revision, pending.BaseRevision = history.KindPending, "sha256:new", "sha256:old"
	pending.CreatedAt = "2026-12-04T10:00:01Z"
	conflict := history.Record{Kind: history.KindConflict, ID: "cf_8899aabbccddeeff", Path: "Inbox/a.md", ExpectedRevision: "sha256:x",
		Client: "agent", Tool: "append_note", Input: json.RawMessage(`{"content":"SECRET-BODY"}`), CreatedAt: "2026-12-04T09:00:00Z"}
	if err := h.SaveBackup(backup, []byte("NOTE-CONTENT")); err != nil {
		t.Fatal(err)
	}
	if err := h.SavePending(pending, []byte("NOTE-CONTENT")); err != nil {
		t.Fatal(err)
	}
	if err := h.SaveConflict(conflict); err != nil {
		t.Fatal(err)
	}

	code, out, errOut = runEnv(env, "history", "--config", path)
	if code != 0 || errOut != "" {
		t.Fatalf("code=%d stderr=%s", code, errOut)
	}
	lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	if len(lines) != 3 {
		t.Fatalf("lines = %q", lines)
	}
	if !strings.HasPrefix(lines[0], `{"kind":"conflict"`) || strings.Contains(lines[0], `"file"`) {
		t.Errorf("conflict line = %s", lines[0])
	}
	wantBackup := `{"kind":"backup","path":"Projects/Plan.md","revision":"sha256:old","operation_id":"op_0011223344556677","client":"agent","tool":"edit_note","created_at":"2026-12-04T10:00:00Z","file":"backups/Projects/Plan.md/20261204T100000Z-op_0011223344556677.md"}`
	if lines[1] != wantBackup {
		t.Errorf("backup line = %s\nwant %s", lines[1], wantBackup)
	}
	if !strings.HasPrefix(lines[2], `{"kind":"pending"`) || !strings.HasSuffix(lines[2], `"file":"pending/op_0011223344556677.md"}`) {
		t.Errorf("pending line = %s", lines[2])
	}
	if strings.Contains(out, "NOTE-CONTENT") {
		t.Error("output contains note content")
	}

	code, out, _ = runEnv(env, "history", "--config", path, "--path", "Projects/Plan.md")
	if code != 0 || strings.Count(out, "\n") != 2 || strings.Contains(out, "conflict") {
		t.Errorf("--path: code=%d out=%s", code, out)
	}
	code, out, _ = runEnv(env, "history", "--config", path, "--operation", op, "--path", "Projects/Plan.md")
	if code != 0 || strings.Count(out, "\n") != 2 {
		t.Errorf("--operation: code=%d out=%s", code, out)
	}
	code, out, _ = runEnv(env, "history", "--config", path, "--operation", "op_missing")
	if code != 0 || out != "" {
		t.Errorf("--operation missing: code=%d out=%s", code, out)
	}

	if err := os.WriteFile(filepath.Join(dir, "pending", "op_bad.json"), []byte("{oops"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, out, errOut = runEnv(env, "history", "--config", path)
	if code != 0 || strings.Count(out, "\n") != 3 || !strings.HasPrefix(errOut, "history: skipping pending/op_bad.json: ") {
		t.Errorf("invalid sidecar: code=%d out=%s stderr=%s", code, out, errOut)
	}

	code, out, errOut = runEnv(noEnv, "history", "--config", path)
	if code != 2 || out != "" || !strings.HasPrefix(errOut, "config: ") {
		t.Errorf("bad config: code=%d stdout=%q stderr=%s", code, out, errOut)
	}
}
