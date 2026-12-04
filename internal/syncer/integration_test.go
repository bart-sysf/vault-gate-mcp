package syncer

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/bart-sysf/vault-gate-mcp/internal/config"
	"github.com/bart-sysf/vault-gate-mcp/internal/index"
	"github.com/bart-sysf/vault-gate-mcp/internal/storage"
)

// countingStorage counts Get calls on a real backend.
type countingStorage struct {
	storage.Storage
	gets atomic.Int64
}

func (c *countingStorage) Get(ctx context.Context, key string, maxBytes int64) ([]byte, storage.ObjectInfo, error) {
	c.gets.Add(1)
	return c.Storage.Get(ctx, key, maxBytes)
}

// integrationS3 builds the real adapter for the S3-compatible server named by
// VAULT_GATE_TEST_S3_*, or skips the test when the endpoint is unset.
func integrationS3(t *testing.T) *storage.S3 {
	t.Helper()
	endpoint := os.Getenv("VAULT_GATE_TEST_S3_ENDPOINT")
	if endpoint == "" {
		t.Skip("VAULT_GATE_TEST_S3_ENDPOINT is not set")
	}
	yml := fmt.Sprintf(`
storage:
  endpoint: %q
  region: %q
  bucket: %q
  path_style: true
  access_key_env: VAULT_GATE_TEST_S3_ACCESS_KEY
  secret_key_env: VAULT_GATE_TEST_S3_SECRET_KEY
clients:
  - name: agent
    token_env: TOKEN
`, endpoint, os.Getenv("VAULT_GATE_TEST_S3_REGION"), os.Getenv("VAULT_GATE_TEST_S3_BUCKET"))
	cfg, err := config.Parse([]byte(yml), func(k string) (string, bool) {
		if k == "TOKEN" {
			return strings.Repeat("t", 32), true
		}
		return os.LookupEnv(k)
	})
	if err != nil {
		t.Fatalf("integration config: %v", err)
	}
	s, err := storage.NewS3(cfg.Storage, storage.WithPageSize(2))
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func randomPrefix() string {
	var b [6]byte
	_, _ = rand.Read(b[:])
	return "it-" + hex.EncodeToString(b[:]) + "/"
}

func TestIntegrationSyncEndToEnd(t *testing.T) {
	s3 := integrationS3(t)
	remote := &countingStorage{Storage: s3}
	ctx := context.Background()
	p1, p2 := randomPrefix(), randomPrefix()
	put := func(prefix, rel, content string) {
		t.Helper()
		if _, err := s3.Put(ctx, prefix+rel, body(content), storage.PutOptions{ContentType: "text/markdown"}); err != nil {
			t.Fatalf("Put %q: %v", prefix+rel, err)
		}
	}
	put(p1, "a.md", "alpha")
	put(p1, "Projects/Plan.md", "plan")
	put(p1, "Café/Ünïcode.md", "unicode")
	put(p1, ".obsidian/app.json", "{}")

	e := newEnv(t, func(c *Config) { c.Prefix = p1 })
	e.remote = remote
	e.reopen(nil)

	// Initial sync, including a Unicode key.
	res := e.poll()
	if res.Outcome != index.OutcomeSuccess || res.Downloaded != 3 {
		t.Fatalf("initial poll = %+v", res)
	}
	if got, ok := e.file("Café/Ünïcode.md"); !ok || got != string(body("unicode")) {
		t.Errorf("unicode note = %q, %v", got, ok)
	}
	if _, ok := e.file(".obsidian/app.json"); ok {
		t.Error("hidden object mirrored")
	}
	if !e.s.Ready() {
		t.Error("not ready after the initial sync")
	}

	// An incremental change.
	put(p1, "a.md", "alpha two")
	res = e.poll()
	if res.Downloaded != 1 || res.Unchanged != 2 {
		t.Errorf("incremental poll = %+v", res)
	}
	if got, _ := e.file("a.md"); got != string(body("alpha two")) {
		t.Errorf("a.md = %q", got)
	}

	// Persistence across a restart: ready at once, no re-download.
	e.reopen(nil)
	if !e.s.Ready() {
		t.Error("not ready after restart")
	}
	gets := remote.gets.Load()
	res = e.poll()
	if remote.gets.Load() != gets || res.Unchanged != 3 {
		t.Errorf("poll after restart = %+v, gets %d -> %d", res, gets, remote.gets.Load())
	}

	// A remote deletion. The server has no delete operation, so the test
	// switches to a second prefix that holds the same vault without
	// Projects/Plan.md: the real listing then lacks that note.
	put(p2, "a.md", "alpha two")
	put(p2, "Café/Ünïcode.md", "unicode")
	e.reopen(func(c *Config) { c.Prefix = p2 })
	res = e.poll()
	if res.Outcome != index.OutcomeSuccess || res.Deleted != 1 || res.Downloaded != 0 {
		t.Errorf("deletion poll = %+v", res)
	}
	if _, ok := e.file("Projects/Plan.md"); ok {
		t.Error("deleted note still mirrored")
	}
	matches, _ := filepath.Glob(filepath.Join(e.histDir, "removed", "*", "Projects", "Plan.md"))
	if len(matches) != 1 {
		t.Errorf("recovery copies = %v, want one", matches)
	}
}
