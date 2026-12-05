package app

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bart-sysf/vault-gate-mcp/internal/config"
	"github.com/bart-sysf/vault-gate-mcp/internal/index"
	"github.com/bart-sysf/vault-gate-mcp/internal/lock"
	"github.com/bart-sysf/vault-gate-mcp/internal/storage"
)

// client avoids keep-alive connections: http.Server.Shutdown treats an
// unused new connection as active for up to 5 s, which would slow the tests.
var client = &http.Client{Transport: &http.Transport{DisableKeepAlives: true}}

func testConfig(t *testing.T) *config.Config {
	t.Helper()
	root := t.TempDir()
	cfg := config.Defaults()
	cfg.Mirror.Directory = filepath.Join(root, "mirror")
	cfg.History.Directory = filepath.Join(root, "history")
	cfg.Index.Database = filepath.Join(root, "state", "index.db")
	cfg.Mirror.PollIntervalDuration = 30 * time.Second // set by validation in production
	return cfg
}

func TestEnsureDirs(t *testing.T) {
	cfg := testConfig(t)
	if err := EnsureDirs(cfg); err != nil {
		t.Fatalf("EnsureDirs: %v", err)
	}
	for _, dir := range []string{cfg.Mirror.Directory, cfg.History.Directory, filepath.Dir(cfg.Index.Database)} {
		info, err := os.Stat(dir)
		if err != nil {
			t.Fatal(err)
		}
		if !info.IsDir() || info.Mode().Perm() != 0o700 {
			t.Errorf("%s: mode %v, want directory 0700", dir, info.Mode())
		}
	}
}

func TestEnsureDirsKeepsExistingPermissions(t *testing.T) {
	cfg := testConfig(t)
	if err := os.Mkdir(cfg.Mirror.Directory, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(cfg.Mirror.Directory, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := EnsureDirs(cfg); err != nil {
		t.Fatal(err)
	}
	info, _ := os.Stat(cfg.Mirror.Directory)
	if info.Mode().Perm() != 0o755 {
		t.Errorf("existing mode changed to %o", info.Mode().Perm())
	}
}

func TestEnsureDirsNotADirectory(t *testing.T) {
	cfg := testConfig(t)
	if err := os.WriteFile(cfg.History.Directory, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	err := EnsureDirs(cfg)
	if err == nil || !strings.Contains(err.Error(), "not a directory") {
		t.Fatalf("err = %v, want not-a-directory error", err)
	}
}

// syncedBuffer is a log sink safe for the sync goroutine.
type syncedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func newApp(t *testing.T) (*App, *syncedBuffer) {
	t.Helper()
	a, logs, _ := newAppWith(t, testConfig(t), storage.NewMemory())
	return a, logs
}

func newAppWith(t *testing.T, cfg *config.Config, st *storage.Memory) (*App, *syncedBuffer, *storage.Memory) {
	t.Helper()
	if err := EnsureDirs(cfg); err != nil {
		t.Fatal(err)
	}
	logs := &syncedBuffer{}
	a, err := NewWithStorage(cfg, slog.New(slog.NewJSONHandler(logs, nil)), "test", st)
	if err != nil {
		t.Fatalf("NewWithStorage: %v", err)
	}
	return a, logs, st
}

func readyz(t *testing.T, h http.Handler) (int, string) {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	return rec.Code, strings.TrimSpace(rec.Body.String())
}

func serve(t *testing.T, a *App) (cancel func() error) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- a.Serve(ctx, ln) }()
	return func() error {
		stop()
		select {
		case err := <-done:
			return err
		case <-time.After(ShutdownTimeout + time.Second):
			t.Fatal("Serve did not return")
			return nil
		}
	}
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("condition not met within 5s")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestReadyzFollowsSync(t *testing.T) {
	cfg := testConfig(t)
	st := storage.NewMemory()
	st.Set("a.md", []byte("# A\n"), time.Now())
	a, _, _ := newAppWith(t, cfg, st)
	if code, body := readyz(t, a.handler); code != http.StatusServiceUnavailable || body != `{"ready":false,"reason":"initial_sync_pending"}` {
		t.Fatalf("before a poll: %d %s", code, body)
	}
	stop := serve(t, a)
	waitFor(t, func() bool { code, _ := readyz(t, a.handler); return code == http.StatusOK })
	if code, body := readyz(t, a.handler); code != http.StatusOK || body != `{"ready":true}` {
		t.Errorf("after a poll: %d %s", code, body)
	}
	if err := stop(); err != nil {
		t.Fatal(err)
	}
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(cfg.Mirror.Directory, "a.md")); err != nil {
		t.Errorf("note not mirrored: %v", err)
	}

	// After a restart with persisted state the server is ready at once, even
	// with storage unreachable.
	down := storage.NewMemory()
	down.FailList(errors.New("unreachable"))
	b, _, _ := newAppWith(t, cfg, down)
	defer b.Close()
	if code, body := readyz(t, b.handler); code != http.StatusOK || body != `{"ready":true}` {
		t.Errorf("after restart: %d %s", code, body)
	}
}

func TestSecondInstanceFailsOnLock(t *testing.T) {
	cfg := testConfig(t)
	a, _, _ := newAppWith(t, cfg, storage.NewMemory())
	_, err := NewWithStorage(cfg, slog.New(slog.DiscardHandler), "test", storage.NewMemory())
	if !errors.Is(err, lock.ErrLocked) {
		t.Fatalf("second NewWithStorage err = %v, want lock.ErrLocked", err)
	}
	if _, err := RebuildIndex(context.Background(), cfg, slog.New(slog.DiscardHandler)); !errors.Is(err, lock.ErrLocked) {
		t.Fatalf("RebuildIndex err = %v, want lock.ErrLocked", err)
	}
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
	b, _, _ := newAppWith(t, cfg, storage.NewMemory())
	if err := b.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestStopDuringDownload(t *testing.T) {
	cfg := testConfig(t)
	st := storage.NewMemory()
	st.Set("a.md", []byte("# A\n"), time.Now())
	release := st.BlockGet("a.md")
	defer release()
	a, _, _ := newAppWith(t, cfg, st)
	stop := serve(t, a)
	waitFor(t, func() bool { return st.Gets() > 0 })
	start := time.Now()
	if err := stop(); err != nil {
		t.Fatalf("Serve: %v", err)
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Errorf("shutdown took %v", d)
	}
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestRebuildIndex(t *testing.T) {
	cfg := testConfig(t)
	if err := EnsureDirs(cfg); err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{"a.md", "x/b.md"} {
		p := filepath.Join(cfg.Mirror.Directory, filepath.FromSlash(rel))
		_ = os.MkdirAll(filepath.Dir(p), 0o700)
		if err := os.WriteFile(p, []byte("note"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	var logs bytes.Buffer
	n, err := RebuildIndex(context.Background(), cfg, slog.New(slog.NewJSONHandler(&logs, nil)))
	if err != nil || n != 2 {
		t.Fatalf("RebuildIndex = %d, %v", n, err)
	}
	if !strings.Contains(logs.String(), `"msg":"index rebuilt","notes":2`) {
		t.Errorf("logs = %s", logs.String())
	}
}

func TestUpgradeReindexesMetadata(t *testing.T) {
	ctx := context.Background()
	cfg := testConfig(t)
	if err := EnsureDirs(cfg); err != nil {
		t.Fatal(err)
	}
	data := []byte("# Note\n#upgraded\n")
	if err := os.WriteFile(filepath.Join(cfg.Mirror.Directory, "a.md"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	// An index as an M5 binary left it after migration 0004: the row exists,
	// its metadata does not.
	idx, err := index.Open(ctx, cfg.Index.Database)
	if err != nil {
		t.Fatal(err)
	}
	n := index.Note{Path: "a.md", ContentHash: index.ContentHash(data), SizeBytes: int64(len(data)), RemoteETag: `"e"`,
		RemoteLastModified: "2026-12-04T10:00:00Z", RemoteSize: int64(len(data)), SyncState: index.StateSynced}
	if err := idx.UpsertNote(ctx, n, string(data)); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{"UPDATE notes SET metadata_version = 0", "DELETE FROM note_tags"} {
		if _, err := idx.DB().Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	idx.Close()

	a, logs, st := newAppWith(t, cfg, storage.NewMemory())
	defer a.Close()
	if st.Gets() != 0 {
		t.Errorf("startup fetched %d objects", st.Gets())
	}
	m, err := a.local.idx.NoteMeta(ctx, "a.md")
	if err != nil || !reflect.DeepEqual(m.Tags, []string{"upgraded"}) {
		t.Errorf("tags = %q, %v", m.Tags, err)
	}
	row, err := a.local.idx.NoteByPath(ctx, "a.md")
	if err != nil || row.MetadataVersion != index.MetadataVersion || row.RemoteETag != `"e"` || row.SyncState != index.StateSynced {
		t.Errorf("row = %+v, %v", row, err)
	}
	if !strings.Contains(logs.String(), `"reindexed":1`) {
		t.Errorf("logs = %s", logs.String())
	}
}

func TestServeAndGracefulShutdown(t *testing.T) {
	down := storage.NewMemory()
	down.FailList(errors.New("unreachable")) // keeps /readyz at 503
	a, _, _ := newAppWith(t, testConfig(t), down)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- a.Serve(ctx, ln) }()

	base := "http://" + ln.Addr().String()
	resp, err := client.Get(base + "/healthz")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("healthz = %d", resp.StatusCode)
	}
	resp, err = client.Get(base + "/readyz")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusServiceUnavailable || !strings.Contains(string(body), "initial_sync_pending") {
		t.Fatalf("readyz = %d %s", resp.StatusCode, body)
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Serve: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Serve did not return after cancel")
	}
	if _, err := client.Get(base + "/healthz"); err == nil {
		t.Fatal("server still accepts connections after shutdown")
	}
	if err := a.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
}

func TestShutdownWaitsForInFlightRequest(t *testing.T) {
	a, _ := newApp(t)
	defer a.Close()
	started, release := make(chan struct{}), make(chan struct{})
	a.handler = http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		close(started)
		<-release
		w.WriteHeader(http.StatusOK)
	})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- a.Serve(ctx, ln) }()

	reqDone := make(chan int, 1)
	go func() {
		resp, err := client.Get("http://" + ln.Addr().String() + "/slow")
		if err != nil {
			reqDone <- 0
			return
		}
		resp.Body.Close()
		reqDone <- resp.StatusCode
	}()
	<-started
	cancel()
	select {
	case err := <-done:
		t.Fatalf("Serve returned before the request finished: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	close(release)
	if code := <-reqDone; code != http.StatusOK {
		t.Fatalf("in-flight request status = %d, want 200", code)
	}
	if err := <-done; err != nil {
		t.Fatalf("Serve: %v", err)
	}
}

func TestShutdownTimeout(t *testing.T) {
	a, logs := newApp(t)
	defer a.Close()
	a.shutdownTimeout = 50 * time.Millisecond
	started, release := make(chan struct{}), make(chan struct{})
	defer close(release)
	a.handler = http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		close(started)
		<-release
	})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- a.Serve(ctx, ln) }()
	go func() {
		if resp, err := client.Get("http://" + ln.Addr().String() + "/hang"); err == nil {
			resp.Body.Close()
		}
	}()
	<-started
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, ErrShutdownTimeout) {
			t.Fatalf("Serve = %v, want ErrShutdownTimeout", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Serve did not return after the shutdown timeout")
	}
	if !strings.Contains(logs.String(), `"level":"ERROR","msg":"shutdown timed out"`) {
		t.Fatalf("logs = %s", logs.String())
	}
}
