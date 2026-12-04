package history

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSaveRemovedLayout(t *testing.T) {
	dir := t.TempDir()
	h, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	if err := h.SaveRemoved("20261204T101500Z", "Projects/Plan.md", []byte("# Plan\n")); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, "removed", "20261204T101500Z", "Projects", "Plan.md")
	data, err := os.ReadFile(p)
	if err != nil || string(data) != "# Plan\n" {
		t.Fatalf("copy = %q, %v", data, err)
	}
	for _, c := range []struct {
		p    string
		mode os.FileMode
	}{
		{p, 0o600},
		{filepath.Dir(p), 0o700},
		{filepath.Join(dir, "removed"), 0o700},
	} {
		info, err := os.Stat(c.p)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != c.mode {
			t.Errorf("%s: mode %o, want %o", c.p, info.Mode().Perm(), c.mode)
		}
	}
	if err := h.SaveRemoved("20261204T101500Z", "../escape.md", []byte("x")); err == nil {
		t.Error("SaveRemoved with an escaping path succeeded")
	}
}
