package app

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bart-sysf/vault-gate-mcp/internal/config"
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

func newApp(t *testing.T) (*App, *bytes.Buffer) {
	t.Helper()
	cfg := testConfig(t)
	if err := EnsureDirs(cfg); err != nil {
		t.Fatal(err)
	}
	var logs bytes.Buffer
	a, err := New(cfg, slog.New(slog.NewJSONHandler(&logs, nil)))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return a, &logs
}

func TestServeAndGracefulShutdown(t *testing.T) {
	a, _ := newApp(t)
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
