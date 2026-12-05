package app

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"log/slog"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/bart-sysf/vault-gate-mcp/internal/config"
	"github.com/bart-sysf/vault-gate-mcp/internal/storage"
)

// randomPrefix returns a fresh storage prefix for one integration test.
func randomPrefix() string {
	var b [6]byte
	_, _ = rand.Read(b[:])
	return "it-" + hex.EncodeToString(b[:]) + "/"
}

// TestIntegrationExternalWriter plays both an MCP client and a sync plugin
// that writes plain PUTs with mtime and ctime metadata, against the
// S3-compatible server named by VAULT_GATE_TEST_S3_*.
func TestIntegrationExternalWriter(t *testing.T) {
	endpoint := os.Getenv("VAULT_GATE_TEST_S3_ENDPOINT")
	if endpoint == "" {
		t.Skip("VAULT_GATE_TEST_S3_ENDPOINT is not set")
	}
	prefix, root := randomPrefix(), t.TempDir()
	yml := fmt.Sprintf(`
storage:
  endpoint: %q
  region: %q
  bucket: %q
  prefix: %q
  path_style: true
  conditional_writes: none
  access_key_env: VAULT_GATE_TEST_S3_ACCESS_KEY
  secret_key_env: VAULT_GATE_TEST_S3_SECRET_KEY
mirror: {directory: %q}
index: {database: %q}
history: {directory: %q}
clients:
  - name: agent
    token_env: TOKEN
    permissions: {read: ["**"], write: [Inbox, Private], deny: [Private], write_mode: guarded}
`, endpoint, os.Getenv("VAULT_GATE_TEST_S3_REGION"), os.Getenv("VAULT_GATE_TEST_S3_BUCKET"), prefix,
		filepath.Join(root, "mirror"), filepath.Join(root, "state", "index.db"), filepath.Join(root, "history"))
	token := strings.Repeat("t", 32)
	cfg, err := config.Parse([]byte(yml), func(k string) (string, bool) {
		if k == "TOKEN" {
			return token, true
		}
		return os.LookupEnv(k)
	})
	if err != nil {
		t.Fatalf("integration config: %v", err)
	}
	s3, err := storage.NewS3(cfg.Storage)
	if err != nil {
		t.Fatal(err)
	}
	if err := EnsureDirs(cfg); err != nil {
		t.Fatal(err)
	}
	logs := &syncedBuffer{}
	a, err := NewWithStorage(cfg, slog.New(slog.NewJSONHandler(logs, nil)), "test", s3)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	srv := httptest.NewServer(a.handler)
	defer srv.Close()
	agent := connect(t, srv.URL+"/mcp", token)

	ctx := context.Background()
	poll := func() {
		t.Helper()
		pollOK(t, a)
		a.writer.AfterPoll(ctx)
	}
	pluginPut := func(rel, content, mtime string) {
		t.Helper()
		if _, err := s3.Put(ctx, prefix+rel, []byte(content), storage.PutOptions{
			ContentType: "text/markdown",
			Metadata:    map[string]string{"mtime": mtime, "ctime": "1764842400.000"},
		}); err != nil {
			t.Fatalf("plugin put %s: %v", rel, err)
		}
	}
	const note = "Inbox/From plugin.md"

	// 1. A plugin-created note is readable after a poll.
	pluginPut(note, "---\ntags: [a]\n---\nfirst\n", "1764842400.123")
	poll()
	first := readNote(t, agent, note)
	if first.Content != "---\ntags: [a]\n---\nfirst\n" {
		t.Fatalf("step 1: read_note = %+v", first)
	}

	// 2. A note created through MCP is stored with exactly its content.
	if text, isErr, err := callTool(agent, "create_note", map[string]any{"path": "Inbox/From agent.md", "content": "agent\n"}); err != nil || isErr {
		t.Fatalf("step 2: create_note = %q, %v", text, err)
	}
	if got := stored(t, s3, prefix+"Inbox/From agent.md"); got != "agent\n" {
		t.Errorf("step 2: stored = %q", got)
	}

	// 3. A plugin edit shows up after a poll, with a new revision.
	pluginPut(note, "---\ntags: [a]\n---\nsecond\n", "1764842500.000")
	poll()
	second := readNote(t, agent, note)
	if second.Content != "---\ntags: [a]\n---\nsecond\n" || second.Revision == first.Revision {
		t.Fatalf("step 3: read_note = %+v (step 1 revision %s)", second, first.Revision)
	}

	// 4. edit_note updates the object and keeps the plugin's metadata.
	if text, isErr, err := callTool(agent, "edit_note", map[string]any{
		"path": note, "expected_revision": second.Revision, "old_text": "second", "new_text": "third"}); err != nil || isErr {
		t.Fatalf("step 4: edit_note = %q, %v", text, err)
	}
	data, info, err := s3.Get(ctx, prefix+note, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "---\ntags: [a]\n---\nthird\n" {
		t.Errorf("step 4: stored = %q", data)
	}
	if m := info.Metadata["mtime"]; m == "1764842500.000" || !regexp.MustCompile(`^[0-9]+\.[0-9]{3}$`).MatchString(m) {
		t.Errorf("step 4: mtime = %q, want a new write time", m)
	}
	if info.Metadata["ctime"] != "1764842400.000" || info.ContentType != "text/markdown" {
		t.Errorf("step 4: ctime = %q, content type = %q", info.Metadata["ctime"], info.ContentType)
	}

	// 5. A plugin write between read and replace is a conflict; the plugin wins.
	rev := readNote(t, agent, note).Revision
	plugin := "---\ntags: [a]\n---\nplugin wins\n"
	pluginPut(note, plugin, "1764842600.000")
	text := toolText(t, agent, "replace_note", map[string]any{"path": note, "expected_revision": rev, "content": "agent wins\n"})
	if !strings.HasPrefix(text, "REVISION_CONFLICT:") {
		t.Errorf("step 5: replace_note = %q, want REVISION_CONFLICT", text)
	}
	if got := stored(t, s3, prefix+note); got != plugin {
		t.Errorf("step 5: stored = %q, want the plugin's content", got)
	}

	// 6. A create in a denied folder is refused and writes nothing.
	text = toolText(t, agent, "create_note", map[string]any{"folder": "Private", "title": "Nope", "content": "x\n"})
	if !strings.HasPrefix(text, "PERMISSION_DENIED:") {
		t.Errorf("step 6: create_note = %q, want PERMISSION_DENIED", text)
	}
	if err := s3.List(ctx, prefix+"Private/", func(o storage.Object) error {
		t.Errorf("step 6: object %s in the denied folder", o.Key)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}
