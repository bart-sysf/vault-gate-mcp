package app

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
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
