// Package index opens the SQLite search index.
package index

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"os"
	"path/filepath"

	_ "modernc.org/sqlite" // registers the "sqlite" driver; FTS5 is compiled in
)

// DSN returns the SQLite data source name for the database at path.
func DSN(path string) string {
	u := &url.URL{
		Scheme:   "file",
		Path:     path,
		RawQuery: "_busy_timeout=5000&_journal_mode=WAL&_foreign_keys=on",
	}
	return u.String()
}

// Open creates the parent directory of path if needed, opens the database in
// WAL mode with a 5000 ms busy timeout and foreign keys on, and verifies that
// FTS5 is available.
func Open(ctx context.Context, path string) (*sql.DB, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("index: create directory: %w", err)
	}
	db, err := sql.Open("sqlite", DSN(path))
	if err != nil {
		return nil, fmt.Errorf("index: open: %w", err)
	}
	if err := check(ctx, db); err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}

func check(ctx context.Context, db *sql.DB) error {
	conn, err := db.Conn(ctx)
	if err != nil {
		return fmt.Errorf("index: open: %w", err)
	}
	defer conn.Close()

	var mode string
	if err := conn.QueryRowContext(ctx, "PRAGMA journal_mode").Scan(&mode); err != nil {
		return fmt.Errorf("index: pragma journal_mode: %w", err)
	}
	if mode != "wal" {
		return fmt.Errorf("index: WAL not enabled: got %q", mode)
	}
	for _, p := range []struct{ name, want string }{
		{"busy_timeout", "5000"},
		{"foreign_keys", "1"},
	} {
		var got string
		if err := conn.QueryRowContext(ctx, "PRAGMA "+p.name).Scan(&got); err != nil {
			return fmt.Errorf("index: pragma %s: %w", p.name, err)
		}
		if got != p.want {
			return fmt.Errorf("index: pragma %s: got %q", p.name, got)
		}
	}
	if _, err := conn.ExecContext(ctx, "CREATE VIRTUAL TABLE temp.fts5_check USING fts5(body)"); err != nil {
		return fmt.Errorf("index: FTS5 unavailable: %w", err)
	}
	if _, err := conn.ExecContext(ctx, "DROP TABLE temp.fts5_check"); err != nil {
		return fmt.Errorf("index: FTS5 unavailable: %w", err)
	}
	return nil
}
