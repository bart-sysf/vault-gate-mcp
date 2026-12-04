// Package index stores the note index, skipped objects and synchronization
// state in SQLite, with an FTS5 full-text table for search.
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

// Index is the open SQLite index.
type Index struct {
	db *sql.DB
}

// Open creates the parent directory of path if needed, opens the database in
// WAL mode with a 5000 ms busy timeout and foreign keys on, verifies that FTS5
// is available and applies pending schema migrations.
func Open(ctx context.Context, path string) (*Index, error) {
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
	if err := migrate(ctx, db); err != nil {
		db.Close()
		return nil, err
	}
	return &Index{db: db}, nil
}

// DB returns the underlying database handle.
func (x *Index) DB() *sql.DB { return x.db }

// Close closes the database.
func (x *Index) Close() error { return x.db.Close() }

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
