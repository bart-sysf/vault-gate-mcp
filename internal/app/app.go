// Package app wires the server components together and runs the HTTP server.
package app

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/bart-sysf/vault-gate-mcp/internal/config"
	"github.com/bart-sysf/vault-gate-mcp/internal/health"
	"github.com/bart-sysf/vault-gate-mcp/internal/index"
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
	db              *sql.DB
	handler         http.Handler
	shutdownTimeout time.Duration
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

// New opens the index and builds the HTTP handler.
func New(cfg *config.Config, log *slog.Logger) (*App, error) {
	db, err := index.Open(context.Background(), cfg.Index.Database)
	if err != nil {
		return nil, err
	}
	return &App{
		cfg:             cfg,
		log:             log,
		db:              db,
		handler:         health.Handler(ready),
		shutdownTimeout: ShutdownTimeout,
	}, nil
}

// ready reports readiness. Nothing becomes ready until synchronization
// arrives in a later milestone.
func ready() (bool, string) { return false, "initial_sync_pending" }

// Serve serves HTTP on ln until ctx is cancelled, then shuts down gracefully.
// If in-flight requests outlast the shutdown timeout it logs
// "shutdown timed out", closes the server forcibly and returns
// ErrShutdownTimeout.
func (a *App) Serve(ctx context.Context, ln net.Listener) error {
	srv := &http.Server{
		Handler:           a.handler,
		ReadHeaderTimeout: 10 * time.Second,
		ErrorLog:          slog.NewLogLogger(a.log.Handler(), slog.LevelError),
	}
	errc := make(chan error, 1)
	go func() { errc <- srv.Serve(ln) }()

	select {
	case err := <-errc:
		return fmt.Errorf("app: serve: %w", err)
	case <-ctx.Done():
	}

	sctx, cancel := context.WithTimeout(context.Background(), a.shutdownTimeout)
	defer cancel()
	if err := srv.Shutdown(sctx); err != nil {
		a.log.Error("shutdown timed out", "error", err)
		_ = srv.Close()
		<-errc
		return ErrShutdownTimeout
	}
	<-errc
	return nil
}

// Close releases the database.
func (a *App) Close() error {
	return a.db.Close()
}
