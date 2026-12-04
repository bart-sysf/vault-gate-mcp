package index

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestDSN(t *testing.T) {
	want := "file:///data/index.db?_busy_timeout=5000&_journal_mode=WAL&_foreign_keys=on"
	if got := DSN("/data/index.db"); got != want {
		t.Fatalf("DSN = %q, want %q", got, want)
	}
}

func TestOpenCreatesParentAndSetsPragmas(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "nested", "dir", "index.db")
	x, err := Open(ctx, path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer x.Close()
	db := x.DB()

	info, err := os.Stat(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o700 {
		t.Errorf("parent mode = %o, want 700", perm)
	}
	if _, err := os.Stat(path); err != nil {
		t.Errorf("database file not created: %v", err)
	}

	// Every pooled connection must carry the DSN settings.
	for _, p := range []struct{ name, want string }{
		{"journal_mode", "wal"},
		{"busy_timeout", "5000"},
		{"foreign_keys", "1"},
	} {
		var got string
		if err := db.QueryRowContext(ctx, "PRAGMA "+p.name).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got != p.want {
			t.Errorf("PRAGMA %s = %q, want %q", p.name, got, p.want)
		}
	}
}

func TestFTS5Available(t *testing.T) {
	ctx := context.Background()
	x, err := Open(ctx, filepath.Join(t.TempDir(), "index.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer x.Close()
	db := x.DB()
	if _, err := db.ExecContext(ctx, "CREATE VIRTUAL TABLE fts_probe USING fts5(body)"); err != nil {
		t.Fatalf("FTS5: %v", err)
	}
	if _, err := db.ExecContext(ctx, "INSERT INTO fts_probe(body) VALUES ('hello vault')"); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM fts_probe WHERE fts_probe MATCH 'vault'").Scan(&n); err != nil || n != 1 {
		t.Fatalf("MATCH count = %d, err = %v", n, err)
	}
	// The startup check leaves no table behind.
	var tmp int
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM temp.sqlite_master WHERE name = 'fts5_check'").Scan(&tmp); err != nil || tmp != 0 {
		t.Fatalf("fts5_check left behind: %d, %v", tmp, err)
	}
}

func TestOpenFailsWhenParentIsFile(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(context.Background(), filepath.Join(file, "index.db")); err == nil {
		t.Fatal("Open succeeded under a regular file")
	}
}
