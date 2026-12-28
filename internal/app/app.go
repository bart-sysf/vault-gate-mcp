// Package app wires the server components together and runs the HTTP server.
package app

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/bart-sysf/vault-gate-mcp/internal/config"
	"github.com/bart-sysf/vault-gate-mcp/internal/history"
	"github.com/bart-sysf/vault-gate-mcp/internal/index"
	"github.com/bart-sysf/vault-gate-mcp/internal/lock"
	"github.com/bart-sysf/vault-gate-mcp/internal/mirror"
	"github.com/bart-sysf/vault-gate-mcp/internal/policy"
	"github.com/bart-sysf/vault-gate-mcp/internal/storage"
	"github.com/bart-sysf/vault-gate-mcp/internal/syncer"
	"github.com/bart-sysf/vault-gate-mcp/internal/writer"
)

// ShutdownTimeout bounds how long in-flight requests may run after a stop
// signal.
const ShutdownTimeout = 10 * time.Second

// ErrShutdownTimeout is returned by Serve when in-flight requests did not
// finish within the shutdown timeout and the server was closed forcibly.
var ErrShutdownTimeout = errors.New("shutdown timed out")

// App is a running server instance.
type App struct {
	cfg             *config.Config
	log             *slog.Logger
	local           *local
	syncer          *syncer.Syncer
	st              storage.Storage
	writer          *writer.Writer
	caps            *writer.Capabilities
	probe           bool // at least one client can write
	handler         http.Handler
	shutdownTimeout time.Duration
	bodyTimeout     time.Duration // read deadline of an /mcp request body
	syncDone        chan struct{}
	servers         map[string]*mcp.Server // by client name
	tokens          []clientToken
	stdin           io.ReadCloser // stdio streams set by SetStdio; nil means os.Stdin/os.Stdout
	stdout          io.WriteCloser
}

// local holds the process lock and the local stores.
type local struct {
	lock *lock.Lock
	idx  *index.Index
	mir  *mirror.Mirror
	hist *history.History
}

// LockPath is the lock file that keeps a second process away from the index
// and mirror.
func LockPath(cfg *config.Config) string { return cfg.Index.Database + ".lock" }

// openLocal takes the lock, then opens the index, mirror and history. On
// error everything opened so far is closed again.
func openLocal(ctx context.Context, cfg *config.Config) (*local, error) {
	l, err := lock.Acquire(LockPath(cfg))
	if err != nil {
		return nil, err
	}
	lc := &local{lock: l}
	if lc.idx, err = index.Open(ctx, cfg.Index.Database); err != nil {
		_ = lc.close()
		return nil, err
	}
	if lc.mir, err = mirror.Open(cfg.Mirror.Directory); err != nil {
		_ = lc.close()
		return nil, err
	}
	if lc.hist, err = history.Open(cfg.History.Directory); err != nil {
		_ = lc.close()
		return nil, err
	}
	lc.hist.MaxBackupBytes = int64(cfg.History.MaxBackupSizeBytes)
	return lc, nil
}

// close closes the stores, then releases the lock.
func (lc *local) close() error {
	var errs []error
	if lc.idx != nil {
		errs = append(errs, lc.idx.Close())
	}
	if lc.mir != nil {
		errs = append(errs, lc.mir.Close())
	}
	if lc.hist != nil {
		errs = append(errs, lc.hist.Close())
	}
	errs = append(errs, lc.lock.Release())
	return errors.Join(errs...)
}

func syncerConfig(cfg *config.Config) syncer.Config {
	m := cfg.Mirror
	return syncer.Config{
		Prefix:              cfg.Storage.Prefix,
		Exclude:             m.Exclude,
		MaxNoteSize:         int64(m.MaxNoteSizeBytes),
		DownloadConcurrency: m.DownloadConcurrency,
		GuardPercentage:     m.DeletionGuardPercentage,
		GuardMinNotes:       m.DeletionGuardMinNotes,
		PollInterval:        m.PollIntervalDuration,
	}
}

// EnsureDirs creates the mirror and history directories and the parent of the
// index database with mode 0700 when they are missing. Existing directories are left unchanged; a path that
// exists but is not a directory is an error.
func EnsureDirs(cfg *config.Config) error {
	for _, dir := range []string{cfg.Mirror.Directory, cfg.History.Directory, filepath.Dir(cfg.Index.Database)} {
		if err := ensureDir(dir); err != nil {
			return err
		}
	}
	return nil
}

func ensureDir(dir string) error {
	info, err := os.Stat(dir)
	switch {
	case err == nil && !info.IsDir():
		return fmt.Errorf("app: %s exists and is not a directory", dir)
	case err == nil:
		return nil
	case !errors.Is(err, os.ErrNotExist):
		return fmt.Errorf("app: %w", err)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("app: create directory: %w", err)
	}
	return nil
}

// New takes the lock, opens the local stores, builds the S3 client,
// reconciles the index with the mirror and builds one MCP server per client.
// version is reported to MCP clients.
func New(cfg *config.Config, log *slog.Logger, version string) (*App, error) {
	return build(cfg, log, version, func() (storage.Storage, error) { return storage.NewS3(cfg.Storage) })
}

// NewWithStorage is New with an injected storage, for tests.
func NewWithStorage(cfg *config.Config, log *slog.Logger, version string, st storage.Storage) (*App, error) {
	return build(cfg, log, version, func() (storage.Storage, error) { return st, nil })
}

func build(cfg *config.Config, log *slog.Logger, version string, newStorage func() (storage.Storage, error)) (*App, error) {
	ctx := context.Background()
	lc, err := openLocal(ctx, cfg)
	if err != nil {
		return nil, err
	}
	st, err := newStorage()
	if err != nil {
		_ = lc.close()
		return nil, err
	}
	s, err := syncer.New(ctx, syncerConfig(cfg), syncer.Deps{
		Storage: st, Mirror: lc.mir, History: lc.hist, Index: lc.idx, Log: log, Now: time.Now,
	})
	if err != nil {
		_ = lc.close()
		return nil, err
	}
	if _, err := s.Reconcile(ctx); err != nil {
		_ = lc.close()
		return nil, err
	}
	probe := anyWriter(cfg)
	caps := writer.NewCapabilities(cfg.Storage.ConditionalWrites)
	w, err := writer.New(ctx, writer.Config{
		Prefix:           cfg.Storage.Prefix,
		Exclude:          cfg.Mirror.Exclude,
		MaxNoteSize:      int64(cfg.Mirror.MaxNoteSizeBytes),
		RequestTimeout:   cfg.Storage.RequestTimeoutDuration,
		RetentionDays:    cfg.History.RetentionDays,
		MinimumRevisions: cfg.History.MinimumRevisions,
		ProbeEnabled:     probe,
	}, writer.Deps{
		Storage: st, Index: lc.idx, Local: s, Caps: caps, History: lc.hist, Log: log, Now: time.Now, Rand: rand.Reader,
	})
	if err != nil {
		_ = lc.close()
		return nil, err
	}
	s.SetAfterPoll(w.AfterPoll)
	if c, known := caps.Get(); known && probe {
		log.Info("conditional writes configured", "capability", string(c))
	}
	a := &App{
		cfg:             cfg,
		log:             log,
		local:           lc,
		syncer:          s,
		st:              st,
		writer:          w,
		caps:            caps,
		probe:           probe,
		shutdownTimeout: ShutdownTimeout,
		bodyTimeout:     bodyReadTimeout,
	}
	if err := a.buildServers(version); err != nil {
		_ = lc.close()
		return nil, err
	}
	a.handler = a.buildHandler()
	return a, nil
}

// anyWriter reports whether at least one client gets the write tools by its
// write mode and write patterns.
func anyWriter(cfg *config.Config) bool {
	for _, c := range cfg.Clients {
		if policy.New(c).CanCreate() {
			return true
		}
	}
	return false
}

// SetStdio makes Serve run the stdio transport over r and w instead of
// stdin and stdout. Call it before Serve.
func (a *App) SetStdio(r io.ReadCloser, w io.WriteCloser) {
	a.stdin, a.stdout = r, w
}

// ready reports readiness: true once an initial synchronization has
// completed, now or in an earlier run.
func (a *App) ready() (bool, string) {
	if a.syncer.Ready() {
		return true, ""
	}
	return false, "initial_sync_pending"
}

// RebuildIndex empties the index and rebuilds it from the mirror without
// contacting storage. It returns the number of indexed notes.
func RebuildIndex(ctx context.Context, cfg *config.Config, log *slog.Logger) (int, error) {
	lc, err := openLocal(ctx, cfg)
	if err != nil {
		return 0, err
	}
	defer lc.close()
	if err := lc.idx.Reset(ctx); err != nil {
		return 0, err
	}
	s, err := syncer.New(ctx, syncerConfig(cfg), syncer.Deps{
		Storage: offline{}, Mirror: lc.mir, History: lc.hist, Index: lc.idx, Log: log, Now: time.Now,
	})
	if err != nil {
		return 0, err
	}
	if _, err := s.Reconcile(ctx); err != nil {
		return 0, err
	}
	notes, err := lc.idx.Notes(ctx)
	if err != nil {
		return 0, err
	}
	log.Info("index rebuilt", "notes", len(notes))
	return len(notes), nil
}

// offline is a Storage that refuses every call; the rebuild never needs one.
type offline struct{}

var errOffline = errors.New("app: storage is not used offline")

func (offline) List(context.Context, string, func(storage.Object) error) error { return errOffline }
func (offline) Get(context.Context, string, int64) ([]byte, storage.ObjectInfo, error) {
	return nil, storage.ObjectInfo{}, errOffline
}
func (offline) Head(context.Context, string) (storage.ObjectInfo, error) {
	return storage.ObjectInfo{}, errOffline
}
func (offline) Put(context.Context, string, []byte, storage.PutOptions) (string, error) {
	return "", errOffline
}

// Serve runs the sync loop and serves HTTP on ln until ctx is cancelled, then
// shuts down gracefully. With transport stdio it also serves the stdio
// client's MCP session, and the end of that session shuts down like a
// cancelled ctx. It returns only after the sync loop has stopped. If
// in-flight requests or the sync loop outlast the shutdown timeout it logs
// "shutdown timed out" and returns ErrShutdownTimeout.
func (a *App) Serve(ctx context.Context, ln net.Listener) error {
	stdioDone := make(chan struct{})
	if a.cfg.Server.Transport == "stdio" {
		stdioCtx, stopStdio := context.WithCancel(ctx)
		defer func() {
			stopStdio()
			<-stdioDone
		}()
		go func() {
			defer close(stdioDone)
			a.runStdio(stdioCtx)
		}()
	}

	// The probe goroutine is waited for after the sync context is cancelled
	// (deferred calls run in reverse order).
	var probes sync.WaitGroup
	defer probes.Wait()
	syncCtx, stopSync := context.WithCancel(ctx)
	defer stopSync()
	if _, known := a.caps.Get(); a.probe && !known {
		probes.Go(func() {
			a.caps.Resolve(syncCtx, a.st, a.cfg.Storage.Prefix+storage.ProbeKeySuffix, a.log)
		})
	}
	a.syncDone = make(chan struct{})
	go func() {
		defer close(a.syncDone)
		a.syncer.Run(syncCtx)
	}()

	srv := newHTTPServer(a.handler, a.log)
	errc := make(chan error, 1)
	go func() { errc <- srv.Serve(ln) }()

	select {
	case err := <-errc:
		stopSync()
		<-a.syncDone
		return fmt.Errorf("app: serve: %w", err)
	case <-ctx.Done():
	case <-stdioDone:
	}
	stopSync()

	sctx, cancel := context.WithTimeout(context.Background(), a.shutdownTimeout)
	defer cancel()
	if err := srv.Shutdown(sctx); err != nil {
		a.log.Error("shutdown timed out", "error", err)
		_ = srv.Close()
		<-errc
		<-a.syncDone
		return ErrShutdownTimeout
	}
	<-errc
	select {
	case <-a.syncDone:
	case <-sctx.Done():
		a.log.Error("shutdown timed out", "error", "sync loop still running")
		<-a.syncDone
		return ErrShutdownTimeout
	}
	return nil
}

const (
	idleTimeout    = 120 * time.Second
	maxHeaderBytes = 1 << 16
)

// newHTTPServer builds the HTTP server. There is no ReadTimeout or
// WriteTimeout: net/http cancels the request context when ReadTimeout passes,
// and write tools can wait on several storage requests. readBodyWithin bounds
// the body read of /mcp instead.
func newHTTPServer(h http.Handler, log *slog.Logger) *http.Server {
	return &http.Server{
		Handler:           h,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       idleTimeout,
		MaxHeaderBytes:    maxHeaderBytes,
		ErrorLog:          slog.NewLogLogger(log.Handler(), slog.LevelError),
	}
}

// Close closes the index, mirror and history, then releases the lock.
func (a *App) Close() error {
	if a.syncDone != nil {
		<-a.syncDone
	}
	return a.local.close()
}
