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
