package mcpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/bart-sysf/vault-gate-mcp/internal/config"
	"github.com/bart-sysf/vault-gate-mcp/internal/history"
	"github.com/bart-sysf/vault-gate-mcp/internal/index"
	"github.com/bart-sysf/vault-gate-mcp/internal/policy"
	"github.com/bart-sysf/vault-gate-mcp/internal/storage"
	"github.com/bart-sysf/vault-gate-mcp/internal/writer"
)

// writeMarker is written content; no log line or error may contain it.
const writeMarker = "WRITE-MARKER-c0de"

// localApplier mirrors and indexes a created note, as the syncer does.
type localApplier struct{ e *env }

func (l localApplier) ApplyLocal(ctx context.Context, rel string, data []byte, etag string) error {
	if err := l.e.mir.Write(rel, data); err != nil {
		return err
	}
	n := index.Note{Path: rel, ContentHash: index.ContentHash(data), SizeBytes: int64(len(data)),
		RemoteETag: etag, RemoteSize: int64(len(data)), IndexedAt: testNow, SyncState: index.StateSynced}
	return l.e.idx.UpsertNote(ctx, n, string(data))
}

// history returns the history directory of e, opened on first use.
func (e *env) history() *history.History {
	e.t.Helper()
	if e.hist == nil {
		e.hdir = e.t.TempDir()
		h, err := history.Open(e.hdir)
		if err != nil {
			e.t.Fatal(err)
		}
		e.t.Cleanup(func() { _ = h.Close() })
		e.hist = h
	}
	return e.hist
}

// withWriter gives e a writer over a fresh Memory with the given capability
// setting and random bytes (nil: crypto/rand).
func (e *env) withWriter(setting string, rnd []byte) *storage.Memory {
	e.t.Helper()
	st := storage.NewMemory()
	d := writer.Deps{
		Storage: st, Index: e.idx, Local: localApplier{e}, Caps: writer.NewCapabilities(setting), History: e.history(),
		Log: slog.New(slog.NewJSONHandler(e.logs, nil)), Now: func() time.Time { return e.now },
	}
	if rnd != nil {
		d.Rand = bytes.NewReader(rnd)
	}
	w, err := writer.New(context.Background(), writer.Config{
		Prefix: "vault/", Exclude: []string{"Templates"}, MaxNoteSize: 2048,
		RequestTimeout: time.Second, RetentionDays: 90,
	}, d)
	if err != nil {
		e.t.Fatal(err)
	}
	e.w = w
	return st
}

func writePolicy(mode string, write ...string) *policy.Policy {
	return policy.New(config.Client{Name: "agent", Permissions: config.Permissions{
		Read: []string{"**"}, Deny: []string{"Private"}, Write: write, WriteMode: mode,
	}})
}

var exampleRand = []byte{0x4f, 0x9a, 0x01, 0xc2, 0x00, 0x11, 0x22, 0x33, 0x44, 0x55, 0x66, 0x77}

func toolNames(t *testing.T, e *env, p *policy.Policy) map[string]bool {
	t.Helper()
	res, err := e.session(p).ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]bool{}
	for _, tool := range res.Tools {
		names[tool.Name] = true
		if tool.Name == "create_note" || tool.Name == "propose_note_update" {
			a := tool.Annotations
			if a == nil || a.ReadOnlyHint || a.IdempotentHint || a.DestructiveHint == nil || *a.DestructiveHint ||
				a.OpenWorldHint == nil || *a.OpenWorldHint || tool.Description == "" {
				t.Errorf("%s: annotations %+v", tool.Name, a)
			}
		}
	}
	return names
}

func TestWriteToolRegistration(t *testing.T) {
	e := newEnv(t)
	e.withWriter("full", nil)
	readTools := []string{"get_backlinks", "get_note_metadata", "get_note_outline", "get_outgoing_links", "get_vault_status",
		"list_folders", "list_notes", "list_tags", "list_tasks", "read_note", "read_notes", "search_notes"}

	for _, p := range []*policy.Policy{
		writePolicy("read_only", "Inbox"),
		writePolicy("create_only"),
		policy.New(config.Client{Name: "agent", Permissions: config.Permissions{
			Read: []string{"**"}, Write: []string{"Inbox"}, WriteMode: "create_only", Tools: []string{"read_note", "propose_note_update"},
		}}),
	} {
		names := toolNames(t, e, p)
		if names["create_note"] {
			t.Errorf("create_note registered for %+v", p)
		}
	}
	for _, mode := range []string{"read_only", "create_only"} {
		names := toolNames(t, e, writePolicy(mode))
		var got []string
		for n := range names {
			got = append(got, n)
		}
		sort.Strings(got)
		if strings.Join(got, ",") != strings.Join(readTools, ",") {
			t.Errorf("%s without write: tools = %v", mode, got)
		}
	}
	for mode, n := range map[string]int{"create_only": 14, "guarded": 17, "conditional": 17} {
		names := toolNames(t, e, writePolicy(mode, "Inbox"))
		if !names["create_note"] || !names["propose_note_update"] || len(names) != n {
			t.Errorf("%s: tools = %v", mode, names)
		}
	}
	e.w = nil
	if names := toolNames(t, e, writePolicy("create_only", "Inbox")); names["create_note"] {
		t.Error("write tools registered without a writer")
	}
}

func TestCreateNoteTool(t *testing.T) {
	e := newEnv(t)
	st := e.withWriter("full", append(slices.Clone(exampleRand), make([]byte, 64)...))
	cs := e.session(writePolicy("create_only", "Inbox", "Projects"))

	out, raw := decode[WriteOut](t, cs, "create_note", map[string]any{"folder": "Inbox", "title": "Garage: configuration", "content": "hello\n"})
	want := `{"path":"Inbox/Garage configuration 4f9a01c2.md","title":"Garage configuration 4f9a01c2",
		"revision":"sha256:5891b5b522d5df086d0ff0b110fbd9d21bb4fc7163af34d08286a2e846f6be03",
		"size_bytes":6,"atomic_create":true,"operation_id":"op_0011223344556677"}`
	if !sameJSON(raw, want) {
		t.Errorf("output = %s", raw)
	}
	read, _ := decode[ReadNoteOut](t, cs, "read_note", map[string]any{"path": out.Path})
	if read.Note.Revision != out.Revision || read.Note.Content != "hello\n" {
		t.Errorf("read_note = %+v", read.Note)
	}

	out, _ = decode[WriteOut](t, cs, "create_note", map[string]any{"path": "Projects/Garage.md", "content": writeMarker})
	if out.Path != "Projects/Garage.md" || out.Title != "Garage" || !strings.HasPrefix(out.OperationID, "op_") {
		t.Errorf("exact output = %+v", out)
	}
	if data, _, err := st.Get(context.Background(), "vault/Projects/Garage.md", 100); err != nil || string(data) != writeMarker {
		t.Errorf("stored = %q, %v", data, err)
	}
	read, _ = decode[ReadNoteOut](t, cs, "read_note", map[string]any{"path": "Projects/Garage.md"})
	if read.Note.Revision != out.Revision {
		t.Errorf("read_note revision = %s, want %s", read.Note.Revision, out.Revision)
	}
}

func TestCreateNoteErrors(t *testing.T) {
	e := newEnv(t)
	st := e.withWriter("full", nil)
	e.put("Inbox/dir.md/n.md", "note\n")
	// Write Inbox and Templates (excluded from the mirror), read everything.
	cs := e.session(policy.New(config.Client{Name: "agent", Permissions: config.Permissions{
		Read: []string{"**"}, Write: []string{"Inbox", "Templates"}, WriteMode: "create_only",
	}}))
	cs2 := e.session(policy.New(config.Client{Name: "agent", Permissions: config.Permissions{
		Read: []string{"Inbox"}, Write: []string{"Inbox", "Projects"}, WriteMode: "create_only",
	}}))
	c := func(args map[string]any) map[string]any {
		if _, ok := args["content"]; !ok {
			args["content"] = writeMarker
		}
		return args
	}
	big := strings.Repeat("x", 2049)
	for _, tc := range []struct {
		args map[string]any
		want string
	}{
		// Input fields first, even with an invalid path.
		{c(map[string]any{"path": "../x.md", "title": "t"}), "INVALID_INPUT: give either path or folder and title"},
		{c(map[string]any{"path": "Inbox/a.md", "folder": "Inbox"}), "INVALID_INPUT: give either path or folder and title"},
		{c(map[string]any{"folder": "../x", "title": strings.Repeat("t", 1025)}), "INVALID_INPUT: title must be at most 1024 bytes"},
		// Then path syntax, before permission.
		{c(map[string]any{"path": "Notes/a.txt"}), "INVALID_PATH: invalid note path"},
		{c(map[string]any{"folder": "/Notes"}), "INVALID_PATH: invalid folder path"},
		// (a) permission, before exclusion and size.
		{c(map[string]any{"path": "Notes/x.md", "content": big}), "PERMISSION_DENIED: writing to this path is not allowed"},
		{c(map[string]any{"folder": "Notes", "content": big}), "PERMISSION_DENIED: writing to this path is not allowed"},
		{c(map[string]any{"path": "Notes/Templates.md"}), "PERMISSION_DENIED: writing to this path is not allowed"},
		// (b) exclusion, before size.
		{c(map[string]any{"folder": "Templates", "content": big}), "INVALID_PATH: notes cannot be created at this path"},
		{c(map[string]any{"folder": "Inbox/a.md"}), "INVALID_PATH: notes cannot be created at this path"},
		{c(map[string]any{"path": "Inbox/dir.md", "content": big}), "INVALID_PATH: notes cannot be created at this path"},
		// (c) size, before existence.
		{c(map[string]any{"path": "Inbox/a.md", "content": big}), "CONTENT_TOO_LARGE: content exceeds the maximum note size"},
		// (d) existence.
		{c(map[string]any{"path": "Inbox/a.md"}), "ALREADY_EXISTS: a note already exists at this path"},
	} {
		wantErr(t, cs, "create_note", tc.args, tc.want)
	}
	// Exact path with write but no read permission: denied even when the note exists.
	wantErr(t, cs2, "create_note", c(map[string]any{"path": "Projects/Plan.md"}), "PERMISSION_DENIED: writing to this path is not allowed")
	wantErr(t, cs2, "create_note", c(map[string]any{"path": "Projects/New.md"}), "PERMISSION_DENIED: writing to this path is not allowed")

	// Storage-level failures.
	st.Set("vault/Inbox/human.md", []byte("human"), testNow)
	wantErr(t, cs, "create_note", c(map[string]any{"path": "Inbox/human.md"}), "ALREADY_EXISTS: a note already exists at this path")
	st.FailNextPut(&storage.StatusError{Code: 403, Err: errors.New("denied")}, false)
	wantErr(t, cs, "create_note", c(map[string]any{"path": "Inbox/w.md"}), "WRITE_FAILED: the storage rejected the write; nothing was written")
	st.FailNextPut(errors.New("connection reset"), false)
	text, isErr, _ := callTool(t, cs, "create_note", c(map[string]any{"path": "Inbox/u.md"}))
	if !isErr || !strings.HasPrefix(text, "OUTCOME_UNCERTAIN: the write may or may not have been applied (operation op_") ||
		!strings.Contains(text, ", path Inbox/u.md); do not retry, check the path with read_note or list_notes after the next sync") {
		t.Errorf("uncertain = %q", text)
	}

	e.withWriter("auto", nil)
	cs = e.session(writePolicy("create_only", "Inbox"))
	wantErr(t, cs, "create_note", c(map[string]any{"path": "Inbox/s.md"}), "STORAGE_UNAVAILABLE: storage is not available for writing; nothing was written")

	e.ready = false
	wantErr(t, cs, "create_note", c(map[string]any{"path": "Inbox/s.md"}), "INITIAL_SYNC_PENDING: the vault has not been synchronized yet")
}

func TestProposeNoteUpdate(t *testing.T) {
	e := newEnv(t)
	e.now = time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)
	e.put("Projects/Plan.md", "hello\n")
	e.withWriter("full", append(slices.Clone(exampleRand), make([]byte, 64)...))
	cs := e.session(writePolicy("create_only", "Inbox"))
	rev := "sha256:5891b5b522d5df086d0ff0b110fbd9d21bb4fc7163af34d08286a2e846f6be03"

	args := func(mut func(map[string]any)) map[string]any {
		a := map[string]any{"target_path": "Projects/Plan.md", "target_revision": rev,
			"reason": "Dates moved\nto Q3", "changes": "- Move launch to Q3", "folder": "Inbox"}
		if mut != nil {
			mut(a)
		}
		return a
	}
	out, _ := decode[WriteOut](t, cs, "propose_note_update", args(nil))
	if out.Path != "Inbox/Proposal Plan 4f9a01c2.md" || out.Title != "Proposal Plan 4f9a01c2" {
		t.Errorf("output = %+v", out)
	}
	want := `---
vault_gate_proposal: true
target: "Projects/Plan.md"
target_revision: "sha256:5891b5b522d5df086d0ff0b110fbd9d21bb4fc7163af34d08286a2e846f6be03"
reason: "Dates moved\nto Q3"
client: "agent"
created_at: "2026-12-04T10:00:00Z"
---
# Proposal for [[Projects/Plan]]

Reason: Dates moved to Q3

## Changes

- Move launch to Q3
`
	read, _ := decode[ReadNoteOut](t, cs, "read_note", map[string]any{"path": out.Path})
	if read.Note.Content != want {
		t.Errorf("proposal content:\n%s\nwant:\n%s", read.Note.Content, want)
	}
	if read.Note.Revision != out.Revision {
		t.Errorf("revision mismatch")
	}
	plan, _ := decode[ReadNoteOut](t, cs, "read_note", map[string]any{"path": "Projects/Plan.md"})
	if plan.Note.Content != "hello\n" {
		t.Errorf("target changed: %q", plan.Note.Content)
	}

	for _, tc := range []struct {
		mut  func(map[string]any)
		want string
	}{
		{func(a map[string]any) { a["reason"] = " \n" }, "INVALID_INPUT: reason must not be empty"},
		{func(a map[string]any) { a["reason"] = strings.Repeat("r", 1001) }, "INVALID_INPUT: reason must be at most 1000 bytes"},
		{func(a map[string]any) { a["changes"] = "" }, "INVALID_INPUT: changes must not be empty"},
		{func(a map[string]any) { a["target_revision"] = "" }, "INVALID_INPUT: target_revision must not be empty"},
		{func(a map[string]any) { a["folder"] = "../x"; a["target_path"] = "Private/secret.md" }, "INVALID_PATH: invalid folder path"},
		{func(a map[string]any) { a["target_path"] = "Private/secret.md" }, "PERMISSION_DENIED: access to this path is not allowed"},
		{func(a map[string]any) { a["target_path"] = "Projects/Missing.md" }, "NOT_FOUND: note not found"},
		{func(a map[string]any) { a["target_revision"] = "sha256:bad" }, "REVISION_CONFLICT: target_revision does not match; current revision is " + rev},
		{func(a map[string]any) { a["folder"] = "Projects" }, "PERMISSION_DENIED: writing to this path is not allowed"},
	} {
		wantErr(t, cs, "propose_note_update", args(tc.mut), tc.want)
	}
}

func TestLogsWriteTools(t *testing.T) {
	e := newEnv(t)
	st := e.withWriter("full", nil)
	cs := e.session(writePolicy("create_only", "Inbox"))
	callTool(t, cs, "create_note", map[string]any{"path": "Inbox/new.md", "content": writeMarker, "title": ""})
	callTool(t, cs, "create_note", map[string]any{"folder": "Notes", "title": "secret title", "content": writeMarker})
	st.FailNextPut(errors.New("connection reset"), false)
	callTool(t, cs, "create_note", map[string]any{"path": "Inbox/u.md", "content": writeMarker})

	// Update tools log path and operation_id, never the texts.
	st.Set("vault/Inbox/a.md", []byte("alpha note\n"), testNow)
	up := e.session(writePolicy("guarded", "Inbox"))
	rev := index.ContentHash([]byte("alpha note\n"))
	callTool(t, up, "edit_note", map[string]any{"path": "Inbox/a.md", "expected_revision": rev, "old_text": "alpha", "new_text": writeMarker})
	callTool(t, up, "append_note", map[string]any{"path": "Inbox/a.md", "expected_revision": rev, "content": writeMarker})
	callTool(t, up, "edit_note", map[string]any{"path": "Inbox/a.md", "expected_revision": "sha256:x", "old_text": writeMarker, "new_text": "y"})

	var calls, created, denied []map[string]any
	for _, l := range strings.Split(strings.TrimSpace(e.logs.String()), "\n") {
		var m map[string]any
		if err := json.Unmarshal([]byte(l), &m); err != nil {
			t.Fatalf("log line %q: %v", l, err)
		}
		switch m["msg"] {
		case "tool call":
			calls = append(calls, m)
		case "note created":
			created = append(created, m)
		case "permission denied":
			denied = append(denied, m)
		}
		for _, k := range []string{"content", "title", "reason", "old_text", "new_text"} {
			if _, ok := m[k]; ok {
				t.Errorf("log line has %q: %v", k, m)
			}
		}
	}
	if len(calls) != 6 {
		t.Fatalf("tool call lines = %d", len(calls))
	}
	for i, result := range map[int]string{3: "ok", 4: "REVISION_CONFLICT", 5: "REVISION_CONFLICT"} {
		c := calls[i]
		if c["tool"] == nil || c["result"] != result || c["path"] != "Inbox/a.md" {
			t.Errorf("update log %d = %v", i, c)
		}
	}
	if op, _ := calls[3]["operation_id"].(string); !strings.HasPrefix(op, "op_") {
		t.Errorf("update log has no operation_id: %v", calls[3])
	}
	if calls[0]["path"] != "Inbox/new.md" || !strings.HasPrefix(calls[0]["operation_id"].(string), "op_") || calls[0]["result"] != "ok" {
		t.Errorf("create log = %v", calls[0])
	}
	if calls[1]["result"] != "PERMISSION_DENIED" || calls[1]["operation_id"] != nil || len(denied) != 1 {
		t.Errorf("denied log = %v, %v", calls[1], denied)
	}
	if calls[2]["result"] != "OUTCOME_UNCERTAIN" || calls[2]["path"] != "Inbox/u.md" || calls[2]["operation_id"] == nil {
		t.Errorf("uncertain log = %v", calls[2])
	}
	if len(created) != 1 || created[0]["client"] != "agent" || created[0]["atomic_create"] != true || created[0]["operation_id"] != calls[0]["operation_id"] {
		t.Errorf("note created = %v", created)
	}
	if strings.Contains(e.logs.String(), writeMarker) {
		t.Error("logs contain note content")
	}
}
