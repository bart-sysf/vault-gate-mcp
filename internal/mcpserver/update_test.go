package mcpserver

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/bart-sysf/vault-gate-mcp/internal/config"
	"github.com/bart-sysf/vault-gate-mcp/internal/index"
	"github.com/bart-sysf/vault-gate-mcp/internal/policy"
	"github.com/bart-sysf/vault-gate-mcp/internal/storage"
	"github.com/bart-sysf/vault-gate-mcp/internal/writer"
)

// seedStorage stores every indexed test note in st, as after a sync.
func seedStorage(st *storage.Memory) {
	for p, body := range testNotes {
		st.Set("vault/"+p, []byte(body), testNow)
	}
}

// putNote indexes and stores a note.
func (e *env) putNote(st *storage.Memory, p, body string) {
	e.t.Helper()
	e.put(p, body)
	st.Set("vault/"+p, []byte(body), testNow)
}

func rev(body string) string { return index.ContentHash([]byte(body)) }

func TestUpdateToolRegistration(t *testing.T) {
	e := newEnv(t)
	e.withWriter("full", nil)
	for _, mode := range []string{"guarded", "conditional"} {
		res, err := e.session(writePolicy(mode, "Inbox")).ListTools(context.Background(), nil)
		if err != nil {
			t.Fatal(err)
		}
		found := 0
		for _, tool := range res.Tools {
			destructive, ok := map[string]bool{"append_note": false, "edit_note": true, "replace_note": true}[tool.Name]
			if !ok {
				continue
			}
			found++
			a := tool.Annotations
			if a == nil || a.ReadOnlyHint || a.IdempotentHint || a.DestructiveHint == nil || *a.DestructiveHint != destructive ||
				a.OpenWorldHint == nil || *a.OpenWorldHint || tool.Description == "" {
				t.Errorf("%s %s: annotations %+v", mode, tool.Name, a)
			}
		}
		if found != 3 {
			t.Errorf("%s: %d update tools, want 3", mode, found)
		}
	}
	for _, p := range []*policy.Policy{writePolicy("create_only", "Inbox"), writePolicy("guarded"), writePolicy("read_only", "Inbox")} {
		names := toolNames(t, e, p)
		if names["append_note"] || names["edit_note"] || names["replace_note"] {
			t.Errorf("update tools registered: %v", names)
		}
	}
	names := toolNames(t, e, policy.New(config.Client{Name: "agent", Permissions: config.Permissions{
		Read: []string{"**"}, Write: []string{"Inbox"}, WriteMode: "guarded", Tools: []string{"read_note", "append_note", "replace_note"},
	}}))
	if !names["append_note"] || !names["replace_note"] || names["edit_note"] || len(names) != 3 {
		t.Errorf("granted tools = %v", names)
	}
	e.w = nil
	if names := toolNames(t, e, writePolicy("guarded", "Inbox")); names["edit_note"] {
		t.Error("update tools registered without a writer")
	}
}

func TestUpdateTools(t *testing.T) {
	for _, setting := range []string{"none", "full"} {
		e := newEnv(t)
		st := e.withWriter(setting, nil)
		seedStorage(st)
		cs := e.session(writePolicy("guarded", "Projects"))
		atomic := setting == "full"

		read, _ := decode[ReadNoteOut](t, cs, "read_note", map[string]any{"path": "Projects/Plan.md"})
		out, raw := decode[UpdateOut](t, cs, "append_note", map[string]any{
			"path": "Projects/Plan.md", "expected_revision": read.Note.Revision, "content": "- item one\n"})
		want := UpdateOut{Path: "Projects/Plan.md", Title: "Plan", Revision: rev("# Plan\n- item one\n"), PreviousRevision: rev("# Plan\n"),
			SizeBytes: 18, AtomicUpdate: atomic, OperationID: out.OperationID, Changed: true}
		if out != want || !strings.HasPrefix(out.OperationID, "op_") {
			t.Errorf("%s append = %s", setting, raw)
		}
		for _, k := range []string{`"atomic_update"`, `"previous_revision"`, `"changed"`, `"operation_id"`, `"title"`, `"size_bytes"`} {
			if !strings.Contains(string(raw), k) {
				t.Errorf("output lacks %s: %s", k, raw)
			}
		}
		read, _ = decode[ReadNoteOut](t, cs, "read_note", map[string]any{"path": "Projects/Plan.md"})
		if read.Note.Revision != out.Revision {
			t.Errorf("read_note after append = %s, want %s", read.Note.Revision, out.Revision)
		}

		out, _ = decode[UpdateOut](t, cs, "edit_note", map[string]any{
			"path": "Projects/Plan.md", "expected_revision": out.Revision, "old_text": "one", "new_text": "two"})
		if out.Revision != rev("# Plan\n- item two\n") || !out.Changed || out.AtomicUpdate != atomic {
			t.Errorf("edit = %+v", out)
		}
		read, _ = decode[ReadNoteOut](t, cs, "read_note", map[string]any{"path": "Projects/Plan.md"})
		if read.Note.Content != "# Plan\n- item two\n" {
			t.Errorf("content after edit = %q", read.Note.Content)
		}

		out, _ = decode[UpdateOut](t, cs, "replace_note", map[string]any{
			"path": "Projects/Plan.md", "expected_revision": out.Revision, "content": ""})
		if out.Revision != rev("") || out.SizeBytes != 0 || !out.Changed {
			t.Errorf("replace = %+v", out)
		}
		out, _ = decode[UpdateOut](t, cs, "replace_note", map[string]any{
			"path": "Projects/Plan.md", "expected_revision": out.Revision, "content": ""})
		if out.Changed || out.OperationID != "" || out.Revision != rev("") || out.PreviousRevision != rev("") || out.AtomicUpdate {
			t.Errorf("unchanged replace = %+v", out)
		}
		if data, _, err := st.Get(context.Background(), "vault/Projects/Plan.md", 100); err != nil || len(data) != 0 {
			t.Errorf("stored = %q, %v", data, err)
		}
	}
}

func TestUpdateToolErrors(t *testing.T) {
	e := newEnv(t)
	st := e.withWriter("none", nil)
	seedStorage(st)
	e.putNote(st, "Projects/Twice.md", "Q2 and Q2\n")
	e.putNote(st, "Projects/Big.md", strings.Repeat("x", 2049))
	e.put("Projects/Ghost.md", "only indexed\n")
	cs := e.session(writePolicy("guarded", "Projects"))
	plan := rev("# Plan\n")
	var msgs []string
	check := func(tool string, args map[string]any, want string) {
		t.Helper()
		text, isErr, _ := callTool(t, cs, tool, args)
		if !isErr || text != want {
			t.Errorf("%s %v: got %q, want %q", tool, args, text, want)
		}
		msgs = append(msgs, text)
	}
	match := func(tool string, args map[string]any, re string) {
		t.Helper()
		text, isErr, _ := callTool(t, cs, tool, args)
		if !isErr || !regexp.MustCompile("^"+re+"$").MatchString(text) {
			t.Errorf("%s: got %q, want /%s/", tool, text, re)
		}
		msgs = append(msgs, text)
	}
	edit := func(path, expected, old, new string) map[string]any {
		return map[string]any{"path": path, "expected_revision": expected, "old_text": old, "new_text": new}
	}

	// 1. Input fields, even with an invalid path.
	check("edit_note", edit("../x.md", "", "a", "b"), "INVALID_INPUT: expected_revision must not be empty")
	check("append_note", map[string]any{"path": "../x.md", "expected_revision": plan, "content": ""}, "INVALID_INPUT: content must not be empty")
	check("edit_note", edit("../x.md", plan, "", "b"), "INVALID_INPUT: old_text must not be empty")
	check("edit_note", edit("../x.md", plan, writeMarker, writeMarker), "INVALID_INPUT: new_text must differ from old_text")
	check("replace_note", map[string]any{"path": "../x.md", "expected_revision": "", "content": writeMarker}, "INVALID_INPUT: expected_revision must not be empty")
	// 2. Lookup: path, read permission, index row. replace_note accepts empty content.
	check("replace_note", map[string]any{"path": "../x.md", "expected_revision": plan, "content": ""}, "INVALID_PATH: invalid note path")
	check("edit_note", edit("Private/secret.md", plan, "a", "b"), "PERMISSION_DENIED: access to this path is not allowed")
	check("edit_note", edit("Projects/Missing.md", plan, "a", "b"), "NOT_FOUND: note not found")
	// 3. Write permission.
	check("edit_note", edit("Inbox/a.md", rev("alpha note\n"), "alpha", "b"), "PERMISSION_DENIED: writing to this path is not allowed")
	// 5. Remote note.
	check("edit_note", edit("Projects/Ghost.md", plan, "a", "b"), "NOT_FOUND: note not found")
	check("edit_note", edit("Projects/Big.md", plan, "a", "b"), "CONTENT_TOO_LARGE: content exceeds the maximum note size")
	st.FailGet("vault/Projects/Plan.md", errors.New("connection refused"))
	check("edit_note", edit("Projects/Plan.md", plan, "Plan", "b"), "STORAGE_UNAVAILABLE: storage is not available for writing; nothing was written")
	st.FailGet("vault/Projects/Plan.md", nil)
	// 6. Revision.
	match("edit_note", edit("Projects/Plan.md", "sha256:stale", "Plan", writeMarker),
		`REVISION_CONFLICT: expected_revision does not match; current revision is `+regexp.QuoteMeta(plan)+`; read the note again before retrying \(conflict cf_[0-9a-f]{16}\)`)
	// 7. Content rules.
	check("edit_note", edit("Projects/Plan.md", plan, writeMarker, "b"), "NO_MATCH: old_text was not found in the note")
	check("edit_note", edit("Projects/Twice.md", rev("Q2 and Q2\n"), "Q2", writeMarker),
		"AMBIGUOUS_MATCH: old_text matches 2 times; include more surrounding text so it matches exactly once")
	// 8. New content size.
	check("replace_note", map[string]any{"path": "Projects/Plan.md", "expected_revision": plan, "content": writeMarker + strings.Repeat("x", 2048)},
		"CONTENT_TOO_LARGE: content exceeds the maximum note size")
	// 10. The write.
	if err := os.WriteFile(filepath.Join(e.hdir, "backups"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	check("append_note", map[string]any{"path": "Projects/Plan.md", "expected_revision": plan, "content": writeMarker},
		"INTERNAL_ERROR: the backup could not be saved; nothing was written")
	if err := os.Remove(filepath.Join(e.hdir, "backups")); err != nil {
		t.Fatal(err)
	}
	st.OnNextPut(func() { st.Set("vault/Projects/Plan.md", []byte("# Other\n"), testNow) })
	match("append_note", map[string]any{"path": "Projects/Plan.md", "expected_revision": plan, "content": writeMarker},
		`REVISION_CONFLICT: the change was written but replaced right after by another writer; current revision is `+regexp.QuoteMeta(rev("# Other\n"))+` \(conflict cf_[0-9a-f]{16}, operation op_[0-9a-f]{16}\)`)
	st.FailNextPut(&storage.StatusError{Code: 403, Err: errors.New("forbidden")}, false)
	check("append_note", map[string]any{"path": "Projects/Plan.md", "expected_revision": rev("# Other\n"), "content": writeMarker},
		"WRITE_FAILED: the storage rejected the write; nothing was written")

	for _, m := range msgs {
		if strings.Contains(m, writeMarker) || strings.Contains(m, "Projects/") || strings.Contains(m, "Private/") || strings.Contains(m, "Inbox/") {
			t.Errorf("message leaks content or path: %q", m)
		}
	}

	st.FailNextPut(errors.New("connection reset"), false)
	match("append_note", map[string]any{"path": "Projects/Plan.md", "expected_revision": rev("# Other\n"), "content": writeMarker},
		`OUTCOME_UNCERTAIN: the write may or may not have been applied \(operation op_[0-9a-f]{16}, path Projects/Plan\.md\); do not retry, check the path with read_note or list_notes after the next sync`)

	// 4. Capability: conditional needs full; unknown capability is unavailable.
	e2 := newEnv(t)
	seedStorage(e2.withWriter("none", nil))
	wantErr(t, e2.session(writePolicy("conditional", "Projects")), "edit_note", edit("Projects/Plan.md", plan, "Plan", "b"),
		"UNSUPPORTED_WRITE_MODE: the conditional write mode needs storage with conditional overwrites; nothing was written")
	e3 := newEnv(t)
	seedStorage(e3.withWriter("auto", nil))
	wantErr(t, e3.session(writePolicy("guarded", "Projects")), "edit_note", edit("Projects/Plan.md", plan, "Plan", "b"),
		"STORAGE_UNAVAILABLE: storage is not available for writing; nothing was written")
	// The readiness gate applies.
	e3.ready = false
	wantErr(t, e3.session(writePolicy("guarded", "Projects")), "append_note", map[string]any{"path": "Projects/Plan.md", "expected_revision": plan, "content": "x"},
		"INITIAL_SYNC_PENDING: the vault has not been synchronized yet")
}

func TestConflictMessage(t *testing.T) {
	for _, tc := range []struct {
		e    writer.ConflictError
		op   string
		want string
	}{
		{writer.ConflictError{Current: "sha256:c", ConflictID: "cf_1"}, "",
			"expected_revision does not match; current revision is sha256:c; read the note again before retrying (conflict cf_1)"},
		{writer.ConflictError{Current: "sha256:c", ConflictID: "cf_1"}, "op_1",
			"expected_revision does not match; current revision is sha256:c; read the note again before retrying (conflict cf_1)"},
		{writer.ConflictError{ConflictID: "cf_1"}, "op_1",
			"the note changed since expected_revision; read the note again before retrying (conflict cf_1)"},
		{writer.ConflictError{}, "op_1",
			"the note changed since expected_revision; read the note again before retrying"},
		{writer.ConflictError{Current: "sha256:c"}, "",
			"expected_revision does not match; current revision is sha256:c; read the note again before retrying"},
		{writer.ConflictError{Current: "sha256:c", ConflictID: "cf_1", Replaced: true}, "op_1",
			"the change was written but replaced right after by another writer; current revision is sha256:c (conflict cf_1, operation op_1)"},
		{writer.ConflictError{ConflictID: "cf_1", Replaced: true}, "op_1",
			"the change was written but replaced right after by another writer (conflict cf_1, operation op_1)"},
		{writer.ConflictError{Current: "sha256:c", Replaced: true}, "op_1",
			"the change was written but replaced right after by another writer; current revision is sha256:c (operation op_1)"},
	} {
		if got := conflictMessage(&tc.e, tc.op); got != tc.want {
			t.Errorf("conflictMessage(%+v, %q) = %q\nwant %q", tc.e, tc.op, got, tc.want)
		}
	}
}
