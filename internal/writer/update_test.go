package writer

import (
	"errors"
	"testing"

	"github.com/bart-sysf/vault-gate-mcp/internal/index"
)

func TestAppendContent(t *testing.T) {
	for _, tc := range []struct{ current, text, want, hash string }{
		{"hello", "world\n", "hello\nworld\n", "sha256:4a1e67f2fe1d1cc7b31d0ca2ec441da4778203a036a77da10344c85e24ff0f92"},
		{"# Plan\n\nLaunch in Q2.\n", "- [ ] Book venue\n", "# Plan\n\nLaunch in Q2.\n- [ ] Book venue\n", "sha256:1f4b6bd86d2fc9bc72b0f670490136ce42e40db182482bfc4f1ff1f47c388f81"},
		{"", "x", "x", ""},
	} {
		got := AppendContent([]byte(tc.current), []byte(tc.text))
		if string(got) != tc.want {
			t.Errorf("AppendContent(%q, %q) = %q, want %q", tc.current, tc.text, got, tc.want)
		}
		if tc.hash != "" && index.ContentHash(got) != tc.hash {
			t.Errorf("hash of %q = %s, want %s", got, index.ContentHash(got), tc.hash)
		}
	}
}

func TestEditContent(t *testing.T) {
	got, err := EditContent([]byte("# Plan\n\nLaunch in Q2.\n"), "Q2", "Q3")
	if err != nil || string(got) != "# Plan\n\nLaunch in Q3.\n" {
		t.Errorf("EditContent = %q, %v", got, err)
	}
	if index.ContentHash(got) != "sha256:92e54f4f6d8e8d93afe71b3d2fcf8399d8ec468419c7911b114e9242f3e680c2" {
		t.Errorf("hash = %s", index.ContentHash(got))
	}
	for _, tc := range []struct {
		current, old string
		count        int
	}{{"aaa", "aa", 2}, {"banana", "a", 3}} {
		_, err := EditContent([]byte(tc.current), tc.old, "x")
		var ae *AmbiguousError
		if !errors.As(err, &ae) || ae.Count != tc.count {
			t.Errorf("EditContent(%q, %q) err = %v, want AmbiguousError{%d}", tc.current, tc.old, err, tc.count)
		}
	}
	if _, err := EditContent([]byte("abc"), "x", "y"); !errors.Is(err, ErrNoMatch) {
		t.Errorf("no match err = %v", err)
	}
	if got, err := EditContent([]byte("Abc abc"), "abc", "x"); err != nil || string(got) != "Abc x" {
		t.Errorf("byte-exact edit = %q, %v", got, err)
	}
}
