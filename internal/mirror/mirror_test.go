package mirror

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func open(t *testing.T) (*Mirror, string) {
	t.Helper()
	dir := t.TempDir()
	m, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.Close() })
	return m, dir
}

func mode(t *testing.T, p string) os.FileMode {
	t.Helper()
	info, err := os.Lstat(p)
	if err != nil {
		t.Fatal(err)
	}
	return info.Mode().Perm()
}

func TestWriteAtomicWithPermissions(t *testing.T) {
	m, dir := open(t)
	if err := m.Write("Projects/Plan.md", []byte("one")); err != nil {
		t.Fatal(err)
	}
	if err := m.Write("Projects/Plan.md", []byte("two")); err != nil {
		t.Fatal(err)
	}
	got, err := m.Read("Projects/Plan.md")
	if err != nil || string(got) != "two" {
		t.Fatalf("Read = %q, %v", got, err)
	}
	if p := mode(t, filepath.Join(dir, "Projects")); p != 0o700 {
		t.Errorf("dir mode %o, want 700", p)
	}
	if p := mode(t, filepath.Join(dir, "Projects", "Plan.md")); p != 0o600 {
		t.Errorf("file mode %o, want 600", p)
	}
	if p := mode(t, filepath.Join(dir, tmpDir)); p != 0o700 {
		t.Errorf("tmp mode %o, want 700", p)
	}
	entries, _ := os.ReadDir(filepath.Join(dir, tmpDir))
	if len(entries) != 0 {
		t.Errorf("temporary directory not empty: %v", entries)
	}
}

func TestOpenClearsTemporaryFiles(t *testing.T) {
	dir := t.TempDir()
	tmp := filepath.Join(dir, tmpDir)
	if err := os.MkdirAll(filepath.Join(tmp, "sub"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tmp, "leftover"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	m, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	entries, _ := os.ReadDir(tmp)
	if len(entries) != 0 {
		t.Errorf("leftovers remain: %v", entries)
	}
}

func TestWritePathConflict(t *testing.T) {
	m, _ := open(t)
	if err := m.Write("a.md", []byte("x")); err != nil {
		t.Fatal(err)
	}
	if err := m.Write("a.md/b.md", []byte("y")); !errors.Is(err, ErrPathConflict) {
		t.Errorf("file in the way: err = %v, want ErrPathConflict", err)
	}
	if err := m.Write("c.md/d.md", []byte("y")); err != nil {
		t.Fatal(err)
	}
	if err := m.Write("c.md", []byte("z")); !errors.Is(err, ErrPathConflict) {
		t.Errorf("directory in the way: err = %v, want ErrPathConflict", err)
	}
}

func TestRemovePrunesEmptyParents(t *testing.T) {
	m, dir := open(t)
	for _, p := range []string{"a/b/c.md", "a/keep.md"} {
		if err := m.Write(p, []byte("x")); err != nil {
			t.Fatal(err)
		}
	}
	if err := m.Remove("a/b/c.md"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "a", "b")); !os.IsNotExist(err) {
		t.Errorf("a/b still exists: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "a", "keep.md")); err != nil {
		t.Errorf("a/keep.md: %v", err)
	}
	if err := m.Remove("a/keep.md"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "a")); !os.IsNotExist(err) {
		t.Errorf("a still exists: %v", err)
	}
	if _, err := os.Stat(dir); err != nil {
		t.Errorf("root removed: %v", err)
	}
	if err := m.Remove("missing.md"); err != nil {
		t.Errorf("Remove missing: %v", err)
	}
}

func TestWalkSkipsDotEntriesAndSymlinks(t *testing.T) {
	m, dir := open(t)
	for _, p := range []string{"a.md", "x/b.md"} {
		if err := m.Write(p, []byte("12345")); err != nil {
			t.Fatal(err)
		}
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.MkdirAll(filepath.Join(dir, ".obsidian"), 0o700))
	must(os.WriteFile(filepath.Join(dir, ".obsidian", "app.md"), []byte("x"), 0o600))
	must(os.WriteFile(filepath.Join(dir, "x", ".hidden.md"), []byte("x"), 0o600))
	must(os.WriteFile(filepath.Join(dir, tmpDir, "t.md"), []byte("x"), 0o600))
	must(os.Symlink("a.md", filepath.Join(dir, "link.md")))
	must(os.Symlink("x", filepath.Join(dir, "linkdir")))

	got := map[string]int64{}
	if err := m.Walk(func(p string, size int64) error { got[p] = size; return nil }); err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got["a.md"] != 5 || got["x/b.md"] != 5 {
		t.Errorf("Walk = %v, want a.md and x/b.md", got)
	}
}

func TestEscapeFails(t *testing.T) {
	m, dir := open(t)
	for _, p := range []string{"../x.md", "/x.md", "a/../../x.md", ".vault-gate-mcp/tmp/x"} {
		if err := m.Write(p, []byte("x")); err == nil {
			t.Errorf("Write(%q) succeeded", p)
		}
	}
	if err := os.Symlink("..", filepath.Join(dir, "up")); err != nil {
		t.Fatal(err)
	}
	if err := m.Write("up/x.md", []byte("x")); err == nil {
		t.Error("Write through an escaping symlink succeeded")
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(dir), "x.md")); !os.IsNotExist(err) {
		t.Errorf("file escaped the mirror: %v", err)
	}
}
