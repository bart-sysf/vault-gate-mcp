package mcpserver

import (
	"encoding/base64"
	"strings"
	"testing"

	"github.com/bart-sysf/vault-gate-mcp/internal/config"
	"github.com/bart-sysf/vault-gate-mcp/internal/policy"
)

// longPath returns a note path of n bytes with segments of legal length.
func longPath(n int) string {
	seg := strings.Repeat("x", 200) + "/"
	p := strings.Repeat(seg, (n-4)/len(seg))
	return p + strings.Repeat("y", n-len(p)-3) + ".md"
}

func TestPathLength(t *testing.T) {
	e := newEnv(t)
	e.withWriter("full", nil)
	cs := e.session(policy.New(config.Client{Name: "agent", Permissions: config.Permissions{
		Read: []string{"**"}, Write: []string{"**"}, WriteMode: "guarded",
	}}))
	long := longPath(1025)
	cursor := base64.RawURLEncoding.EncodeToString([]byte(long))
	const (
		note      = "INVALID_PATH: invalid note path"
		folder    = "INVALID_PATH: invalid folder path"
		badCursor = "INVALID_INPUT: invalid cursor"
	)
	for _, tc := range []struct {
		tool string
		args map[string]any
		want string
	}{
		{"list_notes", map[string]any{"folder": long}, folder},
		{"list_notes", map[string]any{"cursor": cursor}, badCursor},
		{"list_folders", map[string]any{"parent": long}, folder},
		{"read_note", map[string]any{"path": long}, note},
		{"search_notes", map[string]any{"query": "a", "folder": long}, folder},
		{"get_note_metadata", map[string]any{"path": long}, note},
		{"get_note_outline", map[string]any{"path": long}, note},
		{"get_outgoing_links", map[string]any{"path": long}, note},
		{"get_backlinks", map[string]any{"path": long}, note},
		{"list_tasks", map[string]any{"path": long}, note},
		{"list_tasks", map[string]any{"folder": long}, folder},
		{"list_tasks", map[string]any{"cursor": encodeTaskCursor(long, 1)}, badCursor},
		{"create_note", map[string]any{"path": long, "content": "c"}, note},
		{"create_note", map[string]any{"folder": long, "content": "c"}, folder},
		{"propose_note_update", map[string]any{"target_path": long, "target_revision": "r", "changes": "c", "reason": "r", "folder": ""}, note},
		{"propose_note_update", map[string]any{"target_path": "Inbox/a.md", "target_revision": "r", "changes": "c", "reason": "r", "folder": long}, folder},
		{"append_note", map[string]any{"path": long, "expected_revision": "r", "content": "c"}, note},
		{"edit_note", map[string]any{"path": long, "expected_revision": "r", "old_text": "a", "new_text": "b"}, note},
		{"replace_note", map[string]any{"path": long, "expected_revision": "r", "content": "c"}, note},
	} {
		wantErr(t, cs, tc.tool, tc.args, tc.want)
	}
	got, isErr, _ := callTool(t, cs, "read_notes", map[string]any{"paths": []string{long}})
	if isErr || !strings.Contains(got, `"message":"invalid note path"`) {
		t.Errorf("read_notes = %s", got)
	}
}

func TestCreateBelowNoteNameTool(t *testing.T) {
	e := newEnv(t)
	st := e.withWriter("full", nil)
	e.putNote(st, "Inbox/dir.md/n.md", "note\n")
	cs := e.session(writePolicy("guarded", "Inbox"))
	const refused = "INVALID_PATH: notes cannot be created at this path"
	for _, folder := range []string{"Inbox/a.md", "Inbox/b.md", "Inbox/b.md/sub"} {
		wantErr(t, cs, "create_note", map[string]any{"folder": folder, "content": "c"}, refused)
		wantErr(t, cs, "propose_note_update", map[string]any{"target_path": "Inbox/a.md",
			"target_revision": rev(testNotes["Inbox/a.md"]), "changes": "c", "reason": "r", "folder": folder}, refused)
	}
	wantErr(t, cs, "create_note", map[string]any{"path": "Inbox/b.md/c.md", "content": "c"}, refused)
	wantErr(t, cs, "create_note", map[string]any{"folder": "Other/a.md", "content": "c"},
		"PERMISSION_DENIED: writing to this path is not allowed")
	decode[WriteOut](t, cs, "create_note", map[string]any{"folder": "Inbox/v1.mdx", "content": "c"})

	// Notes that are there already can still be read and updated.
	decode[ReadNoteOut](t, cs, "read_note", map[string]any{"path": "Inbox/dir.md/n.md"})
	decode[UpdateOut](t, cs, "append_note", map[string]any{"path": "Inbox/dir.md/n.md",
		"expected_revision": rev("note\n"), "content": "more\n"})
}

func TestHistorySpaceAnswers(t *testing.T) {
	e := newEnv(t)
	st := e.withWriter("full", nil)
	e.putNote(st, "Inbox/a.md", "alpha\n")
	e.history().MaxConflicts, e.history().MaxBackupBytes = 0, 0
	cs := e.session(writePolicy("guarded", "Inbox"))
	appendTo := func(revision string) map[string]any {
		return map[string]any{"path": "Inbox/a.md", "expected_revision": revision, "content": "x"}
	}
	wantErr(t, cs, "append_note", appendTo(rev("alpha\n")),
		"WRITE_FAILED: the space for backups is full; nothing was written")
	got, isErr, _ := callTool(t, cs, "append_note", appendTo(rev("old\n")))
	if !isErr || !strings.HasPrefix(got, "REVISION_CONFLICT:") || !strings.Contains(got, rev("alpha\n")) ||
		strings.Contains(got, "(conflict") {
		t.Errorf("conflict = %q", got)
	}
}
