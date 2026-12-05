package app

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bart-sysf/vault-gate-mcp/internal/config"
	"github.com/bart-sysf/vault-gate-mcp/internal/storage"
)

// writeConfig is mcpConfig with beta allowed to create notes in Inbox.
func writeConfig(t *testing.T) *config.Config {
	t.Helper()
	cfg := mcpConfig(t, "")
	for i := range cfg.Clients {
		if cfg.Clients[i].Name == "beta" {
			cfg.Clients[i].Permissions.WriteMode = "create_only"
			cfg.Clients[i].Permissions.Write = []string{"Inbox"}
		}
	}
	return cfg
}

func TestAppCreateEndToEnd(t *testing.T) {
	cfg := writeConfig(t)
	if cfg.Storage.ConditionalWrites != "auto" {
		t.Fatalf("conditional_writes = %q, want the auto default", cfg.Storage.ConditionalWrites)
	}
	st := storage.NewMemory()
	st.SetConditionalSupport(storage.CapNone)
	st.Set("Inbox/a.md", []byte("alpha\n"), time.Now())
	a, logs, _ := newAppWith(t, cfg, st)
	stop := serve(t, a)
	defer func() {
		if err := stop(); err != nil {
			t.Error(err)
		}
		_ = a.Close()
	}()
	waitFor(t, func() bool { _, known := a.caps.Get(); return a.syncer.Ready() && known })
	if c, _ := a.caps.Get(); c != storage.CapNone {
		t.Errorf("capability = %q, want none", c)
	}
	if _, err := st.Head(context.Background(), storage.ProbeKeySuffix); err != nil {
		t.Errorf("probe marker: %v", err)
	}

	srv := httptest.NewServer(a.handler)
	defer srv.Close()
	beta := connect(t, srv.URL+"/mcp", tokenB)
	text := toolText(t, beta, "create_note", map[string]any{"folder": "Inbox", "title": "Garage", "content": "hello\n"})
	var out struct {
		Path         string `json:"path"`
		Revision     string `json:"revision"`
		AtomicCreate bool   `json:"atomic_create"`
	}
	if err := json.Unmarshal([]byte(text), &out); err != nil {
		t.Fatalf("create_note: %s", text)
	}
	if out.AtomicCreate || !strings.HasPrefix(out.Path, "Inbox/Garage ") {
		t.Errorf("create_note = %s", text)
	}
	got := toolText(t, beta, "read_note", map[string]any{"path": out.Path})
	if !strings.Contains(got, `"content":"hello\n"`) || !strings.Contains(got, out.Revision) {
		t.Errorf("read_note = %s", got)
	}
	if data, _, err := st.Get(context.Background(), out.Path, 100); err != nil || string(data) != "hello\n" {
		t.Errorf("stored = %q, %v", data, err)
	}
	if !strings.Contains(logs.String(), `"msg":"conditional writes detected","capability":"none"`) {
		t.Errorf("logs = %s", logs)
	}

	// The read-only client doesn't see the write tools.
	alpha := connect(t, srv.URL+"/mcp", tokenA)
	for _, n := range toolNames(t, alpha) {
		if n == "create_note" {
			t.Error("alpha got create_note")
		}
	}
}

func TestAppCreateEndToEndReadOnlyNoMarker(t *testing.T) {
	st := storage.NewMemory()
	st.Set("Inbox/a.md", []byte("alpha\n"), time.Now())
	a, logs, _ := newAppWith(t, mcpConfig(t, ""), st)
	stop := serve(t, a)
	waitFor(t, func() bool { return a.syncer.Ready() })
	if err := stop(); err != nil {
		t.Error(err)
	}
	_ = a.Close()
	if _, err := st.Head(context.Background(), storage.ProbeKeySuffix); !errors.Is(err, storage.ErrNotFound) {
		t.Errorf("probe marker written without a writing client: %v", err)
	}
	for _, c := range st.Calls() {
		if c == "Put" {
			t.Error("storage Put without a writing client")
		}
	}
	if strings.Contains(logs.String(), "conditional writes") {
		t.Errorf("logs = %s", logs)
	}
}

func TestAppUpdateEndToEnd(t *testing.T) {
	cfg := mcpConfig(t, "")
	cfg.Storage.ConditionalWrites = "none"
	for i := range cfg.Clients {
		if cfg.Clients[i].Name == "beta" {
			cfg.Clients[i].Permissions.WriteMode = "guarded"
			cfg.Clients[i].Permissions.Write = []string{"**"}
		}
	}
	st := storage.NewMemory()
	st.SetConditionalSupport(storage.CapNone)
	st.Set("Projects/Plan.md", []byte("# Plan\n\nLaunch in Q2.\n"), time.Now())
	a, _, _ := newAppWith(t, cfg, st)
	stop := serve(t, a)
	defer func() {
		if err := stop(); err != nil {
			t.Error(err)
		}
		_ = a.Close()
	}()
	waitFor(t, func() bool { return a.syncer.Ready() })

	srv := httptest.NewServer(a.handler)
	defer srv.Close()
	beta := connect(t, srv.URL+"/mcp", tokenB)
	var read struct {
		Revision string `json:"revision"`
		Content  string `json:"content"`
	}
	if err := json.Unmarshal([]byte(toolText(t, beta, "read_note", map[string]any{"path": "Projects/Plan.md"})), &read); err != nil {
		t.Fatal(err)
	}
	text := toolText(t, beta, "edit_note", map[string]any{
		"path": "Projects/Plan.md", "expected_revision": read.Revision, "old_text": "Q2", "new_text": "Q3"})
	var out struct {
		Revision         string `json:"revision"`
		PreviousRevision string `json:"previous_revision"`
		AtomicUpdate     bool   `json:"atomic_update"`
		OperationID      string `json:"operation_id"`
		Changed          bool   `json:"changed"`
	}
	if err := json.Unmarshal([]byte(text), &out); err != nil {
		t.Fatalf("edit_note: %s", text)
	}
	if out.AtomicUpdate || !out.Changed || out.PreviousRevision != read.Revision ||
		out.Revision != "sha256:92e54f4f6d8e8d93afe71b3d2fcf8399d8ec468419c7911b114e9242f3e680c2" {
		t.Errorf("edit_note = %s", text)
	}
	if err := json.Unmarshal([]byte(toolText(t, beta, "read_note", map[string]any{"path": "Projects/Plan.md"})), &read); err != nil {
		t.Fatal(err)
	}
	if read.Revision != out.Revision || read.Content != "# Plan\n\nLaunch in Q3.\n" {
		t.Errorf("read_note after edit = %+v", read)
	}
	backups, err := filepath.Glob(filepath.Join(cfg.History.Directory, "backups", "Projects", "Plan.md", "*-"+out.OperationID+".md"))
	if err != nil || len(backups) != 1 {
		t.Fatalf("backups = %v, %v", backups, err)
	}
	if data, _ := os.ReadFile(backups[0]); string(data) != "# Plan\n\nLaunch in Q2.\n" {
		t.Errorf("backup = %q", data)
	}
}
