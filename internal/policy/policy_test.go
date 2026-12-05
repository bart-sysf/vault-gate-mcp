package policy

import (
	"testing"

	"github.com/bart-sysf/vault-gate-mcp/internal/config"
)

func TestCanRead(t *testing.T) {
	p := New(config.Client{Name: "agent", Permissions: config.Permissions{
		Read: []string{"**"}, Deny: []string{"Private", "Templates/**"},
	}})
	for path, want := range map[string]bool{
		"Inbox/a.md":       true,
		"Private/x.md":     false,
		"Private/sub/y.md": false,
		"Templates/t.md":   false,
		"PrivateNotes.md":  true,
		"InboxBackup/b.md": true,
	} {
		if got := p.CanRead(path); got != want {
			t.Errorf("CanRead(%q) = %v, want %v", path, got, want)
		}
	}

	inbox := New(config.Client{Permissions: config.Permissions{Read: []string{"Inbox/**"}}})
	if inbox.CanRead("InboxBackup/b.md") {
		t.Error(`read Inbox/**: InboxBackup/b.md allowed`)
	}
	if !inbox.CanRead("Inbox/a.md") {
		t.Error(`read Inbox/**: Inbox/a.md denied`)
	}

	none := New(config.Client{})
	if none.CanRead("Inbox/a.md") {
		t.Error("empty read list allowed a path")
	}
}

var readTools = []string{"list_notes", "list_folders", "read_note", "read_notes", "search_notes", "get_vault_status"}

func TestGrants(t *testing.T) {
	all := New(config.Client{Name: "agent"})
	if all.Client() != "agent" {
		t.Errorf("Client() = %q", all.Client())
	}
	for _, tool := range readTools {
		if !all.Grants(tool) {
			t.Errorf("empty tools list: %s not granted", tool)
		}
	}

	some := New(config.Client{Permissions: config.Permissions{Tools: []string{"read_note", "create_note"}}})
	for _, tool := range readTools {
		if got := some.Grants(tool); got != (tool == "read_note") {
			t.Errorf("Grants(%s) = %v", tool, got)
		}
	}
}

func TestCanWrite(t *testing.T) {
	p := New(config.Client{Permissions: config.Permissions{
		Write: []string{"Inbox"}, Deny: []string{"Inbox/Private"}, WriteMode: "create_only",
	}})
	for path, want := range map[string]bool{
		"Inbox/a.md":         true,
		"Inbox/Private/x.md": false,
		"Notes/a.md":         false,
	} {
		if got := p.CanWrite(path); got != want {
			t.Errorf("CanWrite(%q) = %v, want %v", path, got, want)
		}
	}
	for _, tc := range []struct {
		mode  string
		write []string
		want  bool
	}{
		{"read_only", []string{"Inbox"}, false},
		{"create_only", nil, false},
		{"create_only", []string{"Inbox"}, true},
		{"guarded", []string{"Inbox"}, true},
		{"conditional", []string{"Inbox"}, true},
	} {
		p := New(config.Client{Permissions: config.Permissions{Write: tc.write, WriteMode: tc.mode}})
		if got := p.CanCreate(); got != tc.want {
			t.Errorf("CanCreate(%s, %v) = %v, want %v", tc.mode, tc.write, got, tc.want)
		}
	}
}

func TestCanUpdate(t *testing.T) {
	for _, tc := range []struct {
		mode  string
		write []string
		want  bool
	}{
		{"guarded", []string{"Inbox"}, true},
		{"conditional", []string{"**"}, true},
		{"create_only", []string{"Inbox"}, false},
		{"read_only", []string{"Inbox"}, false},
		{"guarded", nil, false},
		{"conditional", nil, false},
	} {
		p := New(config.Client{Permissions: config.Permissions{Write: tc.write, WriteMode: tc.mode}})
		if got := p.CanUpdate(); got != tc.want {
			t.Errorf("CanUpdate(%s, %v) = %v, want %v", tc.mode, tc.write, got, tc.want)
		}
		if p.WriteMode() != tc.mode {
			t.Errorf("WriteMode = %q, want %q", p.WriteMode(), tc.mode)
		}
	}
}

func TestDenyFolding(t *testing.T) {
	p := New(config.Client{Name: "agent", Permissions: config.Permissions{
		Read: []string{"**"}, Deny: []string{"Private", "Priv\u00e9"},
	}})
	for path, want := range map[string]bool{
		"private/x.md":     false,
		"PRIVATE/sub/y.md": false,
		"Private/x.md":     false,
		"Prive\u0301/x.md": false, // NFD
		"priv\u00e9/x.md":  false,
		"PrivateNotes.md":  true,
		"Inbox/a.md":       true,
	} {
		if got := p.CanRead(path); got != want {
			t.Errorf("CanRead(%q) = %v, want %v", path, got, want)
		}
	}

	exact := New(config.Client{Permissions: config.Permissions{Read: []string{"Inbox"}}})
	if exact.CanRead("inbox/a.md") {
		t.Error("read Inbox: inbox/a.md allowed; read patterns must stay exact")
	}

	w := New(config.Client{Permissions: config.Permissions{
		Write: []string{"Inbox"}, Deny: []string{"Inbox/Secret"}, WriteMode: "guarded",
	}})
	if w.CanWrite("Inbox/secret/x.md") {
		t.Error("CanWrite(Inbox/secret/x.md) = true, want false")
	}
	if !w.CanWrite("Inbox/a.md") {
		t.Error("CanWrite(Inbox/a.md) = false, want true")
	}

	// Folding only adds denials: a pattern whose folded form matches nothing
	// still denies what it matched exactly.
	r := New(config.Client{Permissions: config.Permissions{Read: []string{"**"}, Deny: []string{"[Z-a]"}}})
	if r.CanRead("_/x.md") {
		t.Error("deny [Z-a]: _/x.md allowed")
	}
}
