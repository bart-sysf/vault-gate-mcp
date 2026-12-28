package vaultpath

import (
	"errors"
	"strings"
	"testing"
)

func TestValidatePattern(t *testing.T) {
	invalid := []string{"", "/x", `a\b`, "a\tb", "a\x7fb", "Templates/", "a//b", "x/**y", "a**", "a/./b", "../x", "[a", "."}
	for _, p := range invalid {
		if err := ValidatePattern(p); err == nil {
			t.Errorf("ValidatePattern(%q) = nil, want error", p)
		}
	}
	valid := []string{"Templates", "Templates/**", "**/*.excalidraw.md", "[ab]*.md", "Daily/2024-*", "*", "**", "Café"}
	for _, p := range valid {
		if err := ValidatePattern(p); err != nil {
			t.Errorf("ValidatePattern(%q) = %v, want nil", p, err)
		}
	}
}

func TestMatch(t *testing.T) {
	cases := []struct {
		pattern, path string
		want          bool
	}{
		{"Templates", "Templates/Daily.md", true},
		{"Templates", "Templates.md", false},
		{"Templates", "templates/Daily.md", false},
		{"Templates/**", "Templates/a/b.md", true},
		{"Templates/**", "Templates.md", false},
		{"*.md", "a.md", true},
		{"*.md", "x/a.md", false},
		{"**/*.excalidraw.md", "a.excalidraw.md", true},
		{"**/*.excalidraw.md", "x/y/a.excalidraw.md", true},
		{"Daily/2024-*", "Daily/2024-01-01.md", true},
		{"Daily/2024-*", "Daily/2024-archive/x.md", true},
		{"Projects/**/Private", "Projects/Private/x.md", true},
		{"Projects/**/Private", "Projects/a/b/Private/x.md", true},
		{"Projects/**/Private", "Projects/PrivateNotes.md", false},
		{"[ab].md", "b.md", true},
		{"*", "x/y.md", true},
		{"Café", "Café/x.md", true},
		{"**", "a/b.md", true},
		{"a/?.md", "a/b/c.md", false},
	}
	for _, c := range cases {
		if got := Match(c.pattern, c.path); got != c.want {
			t.Errorf("Match(%q, %q) = %v, want %v", c.pattern, c.path, got, c.want)
		}
	}
}

func TestCheckPath(t *testing.T) {
	bad := []string{"a//b.md", "/a.md", `a\b.md`, "a\xffb.md", "a\nb.md", strings.Repeat("x", 253) + ".md"}
	for _, p := range bad {
		if err := CheckPath(p); err == nil {
			t.Errorf("CheckPath(%q) = nil, want error", p)
		}
	}
	good := []string{"a.md", "Café/Ünïcode.md", strings.Repeat("x", 252) + ".md"}
	for _, p := range good {
		if err := CheckPath(p); err != nil {
			t.Errorf("CheckPath(%q) = %v, want nil", p, err)
		}
	}
	if err := CheckPath("a//b.md"); !errors.Is(err, ErrInvalidPath) {
		t.Errorf("CheckPath error = %v, want ErrInvalidPath", err)
	}
}

func TestClassify(t *testing.T) {
	const prefix = "vault/"
	exclude := []string{"Templates"}
	cases := []struct {
		key  string
		want Class
	}{
		{"vault/", Excluded},
		{"vault/Projects/", Excluded},
		{"vault/.obsidian/app.json", Excluded},
		{"vault/Notes/.hidden.md", Excluded},
		{"vault/a/../b.md", Excluded},
		{"vault/image.png", Excluded},
		{"vault/Note.MD", Excluded},
		{"vault/_sync-metadata-on-remote.json", Excluded},
		{"vault/a//b.md", InvalidPath},
		{"vault//a.md", InvalidPath},
		{`vault/a\b.md`, InvalidPath},
		{"vault/a\xffb.md", InvalidPath},
		{"vault/Templates/Daily.md", Excluded},
		{"vault/Big.md", Eligible}, // size is the syncer's job
		{"vault/_Archive/old.md", Eligible},
		{"vault/Café/Ünïcode.md", Eligible},
	}
	for _, c := range cases {
		rel := strings.TrimPrefix(c.key, prefix)
		if got := Classify(rel, exclude); got != c.want {
			t.Errorf("Classify(%q) = %v, want %v", rel, got, c.want)
		}
	}
	if got := Classify("Notes/x.md", nil); got != Eligible {
		t.Errorf("empty prefix: Classify = %v, want Eligible", got)
	}
}

func TestFold(t *testing.T) {
	if "Priv\u00e9" == "Prive\u0301" {
		t.Fatal("NFC and NFD inputs are equal")
	}
	for in, want := range map[string]string{
		"Prive\u0301": "priv\u00e9",
		"Priv\u00e9":  "priv\u00e9",
		"Inbox/A.md":  "inbox/a.md",
	} {
		if got := Fold(in); got != want {
			t.Errorf("Fold(%q) = %q, want %q", in, got, want)
		}
	}
}

// longPath returns a note path of n bytes with segments of legal length.
func longPath(n int) string {
	seg := strings.Repeat("x", 200) + "/"
	p := strings.Repeat(seg, (n-4)/len(seg))
	return p + strings.Repeat("y", n-len(p)-3) + ".md"
}

func TestCheckPathLength(t *testing.T) {
	if p := longPath(MaxPathBytes); len(p) != 1024 || CheckPath(p) != nil {
		t.Errorf("path of %d bytes: %v", len(p), CheckPath(p))
	}
	p := longPath(MaxPathBytes + 1)
	if err := CheckPath(p); !errors.Is(err, ErrInvalidPath) {
		t.Errorf("path of %d bytes = %v, want ErrInvalidPath", len(p), err)
	}
	if c := Classify(p, nil); c != InvalidPath {
		t.Errorf("Classify = %v, want invalid_path", c)
	}
}
