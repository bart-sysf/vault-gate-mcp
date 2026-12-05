package mcpserver

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"log/slog"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/bart-sysf/vault-gate-mcp/internal/config"
	"github.com/bart-sysf/vault-gate-mcp/internal/history"
	"github.com/bart-sysf/vault-gate-mcp/internal/index"
	"github.com/bart-sysf/vault-gate-mcp/internal/mirror"
	"github.com/bart-sysf/vault-gate-mcp/internal/policy"
	"github.com/bart-sysf/vault-gate-mcp/internal/writer"
)

type syncedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

var testNow = time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)

type env struct {
	t     *testing.T
	idx   *index.Index
	mir   *mirror.Mirror
	logs  *syncedBuffer
	ready bool
	now   time.Time
	w     *writer.Writer // nil: no write tools
	hist  *history.History
	hdir  string
}

var testNotes = map[string]string{
	"Inbox/a.md":        "alpha note\n",
	"Inbox/sub/b.md":    "beta note\n",
	"Private/secret.md": "the vaultmarker lives here\n",
	"Projects/Plan.md":  "# Plan\n",
	"Café/x.md":         "Café au lait\n",
}

func newEnv(t *testing.T) *env {
	t.Helper()
	dir := t.TempDir()
	idx, err := index.Open(context.Background(), filepath.Join(dir, "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = idx.Close() })
	mir, err := mirror.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = mir.Close() })
	e := &env{t: t, idx: idx, mir: mir, logs: &syncedBuffer{}, ready: true, now: testNow}
	for p, body := range testNotes {
		e.put(p, body)
	}
	e.poll(index.OutcomeSuccess, testNow.Add(-time.Minute))
	return e
}

func (e *env) put(p, body string) {
	e.t.Helper()
	n := index.Note{Path: p, ContentHash: index.ContentHash([]byte(body)), SizeBytes: int64(len(body)),
		RemoteLastModified: "2026-12-01T10:00:00Z", RemoteSize: int64(len(body)), SyncState: index.StateSynced}
	if err := e.idx.UpsertNote(context.Background(), n, body); err != nil {
		e.t.Fatal(err)
	}
	if err := e.mir.Write(p, []byte(body)); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) poll(outcome string, at time.Time) {
	e.t.Helper()
	if err := e.idx.RecordPoll(context.Background(), index.PollRecord{At: at, Outcome: outcome, Error: "secret detail"}); err != nil {
		e.t.Fatal(err)
	}
}

func defaultPolicy() *policy.Policy {
	return policy.New(config.Client{Name: "agent", Permissions: config.Permissions{
		Read: []string{"**"}, Deny: []string{"Private"},
	}})
}

func (e *env) session(p *policy.Policy) *mcp.ClientSession {
	e.t.Helper()
	srv := New(p, "", "test", Deps{
		Index: e.idx, Mirror: e.mir, Ready: func() bool { return e.ready },
		Now: func() time.Time { return e.now }, PollInterval: 30 * time.Second,
		Log: slog.New(slog.NewJSONHandler(e.logs, nil)), Writer: e.w,
	})
	ctx := context.Background()
	st, ct := mcp.NewInMemoryTransports()
	ss, err := srv.Connect(ctx, st, nil)
	if err != nil {
		e.t.Fatal(err)
	}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		e.t.Fatal(err)
	}
	e.t.Cleanup(func() { _ = cs.Close(); _ = ss.Wait() })
	return cs
}

// callTool returns the result text and, on success, the output JSON.
func callTool(t *testing.T, cs *mcp.ClientSession, name string, args map[string]any) (text string, isErr bool, out []byte) {
	t.Helper()
	if args == nil {
		args = map[string]any{}
	}
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	if len(res.Content) != 1 {
		t.Fatalf("%s: %d content items", name, len(res.Content))
	}
	text = res.Content[0].(*mcp.TextContent).Text
	if res.IsError {
		return text, true, nil
	}
	// The text content must hold the same value as the structured content.
	structured, err := json.Marshal(res.StructuredContent)
	if err != nil {
		t.Fatal(err)
	}
	var a, b any
	if json.Unmarshal(structured, &a) != nil || json.Unmarshal([]byte(text), &b) != nil || !reflect.DeepEqual(a, b) {
		t.Fatalf("%s: structured content %s differs from text %s", name, structured, text)
	}
	return text, false, []byte(text)
}

// sameJSON reports whether got and want hold the same JSON value.
func sameJSON(got []byte, want string) bool {
	var a, b any
	return json.Unmarshal(got, &a) == nil && json.Unmarshal([]byte(want), &b) == nil && reflect.DeepEqual(a, b)
}

func wantErr(t *testing.T, cs *mcp.ClientSession, name string, args map[string]any, want string) {
	t.Helper()
	text, isErr, _ := callTool(t, cs, name, args)
	if !isErr || text != want {
		t.Errorf("%s %v: got %q (isError %v), want %q", name, args, text, isErr, want)
	}
}

func decode[T any](t *testing.T, cs *mcp.ClientSession, name string, args map[string]any) (T, []byte) {
	t.Helper()
	text, isErr, out := callTool(t, cs, name, args)
	var v T
	if isErr {
		t.Fatalf("%s %v: error %s", name, args, text)
	}
	if err := json.Unmarshal(out, &v); err != nil {
		t.Fatal(err)
	}
	return v, out
}

func TestPathErrorOrder(t *testing.T) {
	e := newEnv(t)
	cs := e.session(defaultPolicy())
	for p, want := range map[string]string{
		"../x.md":            "INVALID_PATH: invalid note path",
		".obsidian/x.md":     "INVALID_PATH: invalid note path",
		"a.png":              "INVALID_PATH: invalid note path",
		"/Inbox/a.md":        "INVALID_PATH: invalid note path",
		"Inbox//a.md":        "INVALID_PATH: invalid note path",
		"Private/missing.md": "PERMISSION_DENIED: access to this path is not allowed",
		"Private/secret.md":  "PERMISSION_DENIED: access to this path is not allowed",
		"Inbox/missing.md":   "NOT_FOUND: note not found",
	} {
		wantErr(t, cs, "read_note", map[string]any{"path": p}, want)
	}
}

func TestReadinessGate(t *testing.T) {
	e := newEnv(t)
	e.ready = false
	cs := e.session(defaultPolicy())
	const pending = "INITIAL_SYNC_PENDING: the vault has not been synchronized yet"
	for name, args := range map[string]map[string]any{
		"list_notes":   nil,
		"list_folders": nil,
		"read_note":    {"path": "Inbox/a.md"},
		"read_notes":   {"paths": []string{"Inbox/a.md"}},
		"search_notes": {"query": "alpha"},
	} {
		wantErr(t, cs, name, args, pending)
	}
	if _, isErr, _ := callTool(t, cs, "get_vault_status", nil); isErr {
		t.Error("get_vault_status failed before readiness")
	}
}

func TestListNotes(t *testing.T) {
	e := newEnv(t)
	cs := e.session(defaultPolicy())

	var got []string
	cursor := ""
	for range 10 {
		args := map[string]any{"limit": 1}
		if cursor != "" {
			args["cursor"] = cursor
		}
		out, _ := decode[ListNotesOut](t, cs, "list_notes", args)
		if len(out.Notes) != 1 {
			t.Fatalf("page has %d notes", len(out.Notes))
		}
		got = append(got, out.Notes[0].Path)
		if out.NextCursor == "" {
			break
		}
		if out.NextCursor != base64.RawURLEncoding.EncodeToString([]byte(out.Notes[0].Path)) {
			t.Errorf("cursor %q", out.NextCursor)
		}
		cursor = out.NextCursor
	}
	want := []string{"Café/x.md", "Inbox/a.md", "Inbox/sub/b.md", "Projects/Plan.md"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("paged = %q, want %q", got, want)
	}

	out, _ := decode[ListNotesOut](t, cs, "list_notes", nil)
	if len(out.Notes) != 4 || out.NextCursor != "" {
		t.Errorf("default list = %+v", out)
	}
	n := out.Notes[3]
	if n.Path != "Projects/Plan.md" || n.Title != "Plan" || n.SizeBytes != 7 ||
		n.Revision != index.ContentHash([]byte("# Plan\n")) || n.LastModified != "2026-12-01T10:00:00Z" {
		t.Errorf("summary = %+v", n)
	}

	e.put("Root.md", "root\n")
	out, _ = decode[ListNotesOut](t, cs, "list_notes", map[string]any{"recursive": false})
	if len(out.Notes) != 1 || out.Notes[0].Path != "Root.md" {
		t.Errorf("root only = %+v", out.Notes)
	}
	out, _ = decode[ListNotesOut](t, cs, "list_notes", map[string]any{"folder": "Inbox", "recursive": false})
	if len(out.Notes) != 1 || out.Notes[0].Path != "Inbox/a.md" {
		t.Errorf("Inbox direct = %+v", out.Notes)
	}
	out, raw := decode[ListNotesOut](t, cs, "list_notes", map[string]any{"folder": "Private"})
	if !strings.Contains(string(raw), `"notes":[]`) {
		t.Errorf("Private: %s", raw)
	}
	_, raw = decode[ListNotesOut](t, cs, "list_notes", map[string]any{"folder": "Nope"})
	if !strings.Contains(string(raw), `"notes":[]`) {
		t.Errorf("empty folder: %s", raw)
	}

	wantErr(t, cs, "list_notes", map[string]any{"cursor": "!!"}, "INVALID_INPUT: invalid cursor")
	wantErr(t, cs, "list_notes", map[string]any{"cursor": base64.RawURLEncoding.EncodeToString([]byte("../x.md"))}, "INVALID_INPUT: invalid cursor")
	wantErr(t, cs, "list_notes", map[string]any{"folder": "Private/"}, "INVALID_PATH: invalid folder path")
	wantErr(t, cs, "list_notes", map[string]any{"limit": 1001}, "INVALID_INPUT: limit must be between 1 and 1000")
	wantErr(t, cs, "list_notes", map[string]any{"limit": -1}, "INVALID_INPUT: limit must be between 1 and 1000")
}

func TestListFolders(t *testing.T) {
	e := newEnv(t)
	e.put("Private/Inner/x.md", "x\n")
	e.put("Projects/Deep/y.md", "y\n")
	cs := e.session(defaultPolicy())

	out, _ := decode[ListFoldersOut](t, cs, "list_folders", nil)
	want := []Folder{{"Café", 1}, {"Inbox", 2}, {"Projects", 2}}
	if !reflect.DeepEqual(out.Folders, want) || out.Truncated {
		t.Errorf("root = %+v", out)
	}
	out, _ = decode[ListFoldersOut](t, cs, "list_folders", map[string]any{"recursive": true})
	want = []Folder{{"Café", 1}, {"Inbox", 2}, {"Inbox/sub", 1}, {"Projects", 2}, {"Projects/Deep", 1}}
	if !reflect.DeepEqual(out.Folders, want) {
		t.Errorf("recursive = %+v", out.Folders)
	}
	out, _ = decode[ListFoldersOut](t, cs, "list_folders", map[string]any{"parent": "Inbox"})
	if !reflect.DeepEqual(out.Folders, []Folder{{"Inbox/sub", 1}}) {
		t.Errorf("Inbox = %+v", out.Folders)
	}
	_, raw := decode[ListFoldersOut](t, cs, "list_folders", map[string]any{"parent": "Nope"})
	if !sameJSON(raw, `{"folders":[],"truncated":false}`) {
		t.Errorf("Nope = %s", raw)
	}
	_, raw = decode[ListFoldersOut](t, cs, "list_folders", map[string]any{"parent": "Private"})
	if !sameJSON(raw, `{"folders":[],"truncated":false}`) {
		t.Errorf("Private = %s", raw)
	}
	wantErr(t, cs, "list_folders", map[string]any{"parent": "Inbox/"}, "INVALID_PATH: invalid folder path")
}

func TestListFoldersTruncated(t *testing.T) {
	e := newEnv(t)
	for i := range 1001 {
		e.put(fmt.Sprintf("F%04d/n.md", i), "n\n")
	}
	cs := e.session(defaultPolicy())
	out, _ := decode[ListFoldersOut](t, cs, "list_folders", nil)
	if len(out.Folders) != 1000 || !out.Truncated || out.Folders[0].Path != "Café" {
		t.Errorf("got %d folders, truncated %v", len(out.Folders), out.Truncated)
	}
}

func TestReadNote(t *testing.T) {
	e := newEnv(t)
	cs := e.session(defaultPolicy())
	_, raw := decode[ReadNoteOut](t, cs, "read_note", map[string]any{"path": "Projects/Plan.md"})
	want := `{"path":"Projects/Plan.md","title":"Plan","content":"# Plan\n","revision":"` +
		index.ContentHash([]byte("# Plan\n")) + `","size_bytes":7,"last_modified":"2026-12-01T10:00:00Z","stale":false}`
	if !sameJSON(raw, want) {
		t.Errorf("got  %s\nwant %s", raw, want)
	}
}

func TestReadNoteMirrorGone(t *testing.T) {
	e := newEnv(t)
	cs := e.session(defaultPolicy())
	if err := e.mir.Remove("Inbox/a.md"); err != nil {
		t.Fatal(err)
	}
	wantErr(t, cs, "read_note", map[string]any{"path": "Inbox/a.md"}, "NOT_FOUND: note not found")
	if logs := e.logs.String(); !strings.Contains(logs, `"msg":"note read failed"`) || !strings.Contains(logs, `"level":"ERROR"`) {
		t.Errorf("logs lack note read failed: %s", logs)
	}
}

func TestReadNotes(t *testing.T) {
	e := newEnv(t)
	cs := e.session(defaultPolicy())
	_, raw := decode[ReadNotesOut](t, cs, "read_notes", map[string]any{"paths": []string{"Projects/Plan.md", "Private/secret.md"}})
	want := `{"notes":[{"path":"Projects/Plan.md","note":{"path":"Projects/Plan.md","title":"Plan","content":"# Plan\n","revision":"` +
		index.ContentHash([]byte("# Plan\n")) + `","size_bytes":7,"last_modified":"2026-12-01T10:00:00Z"}},` +
		`{"path":"Private/secret.md","error":{"code":"PERMISSION_DENIED","message":"access to this path is not allowed"}}],"stale":false}`
	if !sameJSON(raw, want) {
		t.Errorf("got  %s\nwant %s", raw, want)
	}

	out, _ := decode[ReadNotesOut](t, cs, "read_notes", map[string]any{"paths": []string{"Inbox/missing.md", "a.png", "Inbox/a.md"}})
	codes := []string{out.Notes[0].Error.Code, out.Notes[1].Error.Code}
	if !reflect.DeepEqual(codes, []string{"NOT_FOUND", "INVALID_PATH"}) || out.Notes[2].Note == nil || out.Notes[2].Note.Content != "alpha note\n" {
		t.Errorf("items = %+v", out.Notes)
	}

	wantErr(t, cs, "read_notes", map[string]any{"paths": []string{"Inbox/a.md", "Inbox/a.md"}}, "INVALID_INPUT: paths must be distinct")
	wantErr(t, cs, "read_notes", map[string]any{"paths": []string{}}, "INVALID_INPUT: paths must hold 1 to 20 entries")
	many := make([]string, 21)
	for i := range many {
		many[i] = fmt.Sprintf("n%d.md", i)
	}
	wantErr(t, cs, "read_notes", map[string]any{"paths": many}, "INVALID_INPUT: paths must hold 1 to 20 entries")
}

func TestReadNotesSizeCap(t *testing.T) {
	e := newEnv(t)
	e.put("Big/three.md", strings.Repeat("a", 3<<20))
	e.put("Big/two.md", strings.Repeat("b", 2<<20))
	cs := e.session(defaultPolicy())
	out, _ := decode[ReadNotesOut](t, cs, "read_notes", map[string]any{
		"paths": []string{"Big/three.md", "Big/two.md", "Projects/Plan.md", "Private/secret.md", "Inbox/missing.md"},
	})
	if out.Notes[0].Note == nil || out.Notes[0].Note.SizeBytes != 3<<20 {
		t.Errorf("first note not included")
	}
	var codes []string
	for _, it := range out.Notes[1:] {
		if it.Error == nil {
			t.Fatalf("item %s has no error", it.Path)
		}
		codes = append(codes, it.Error.Code+": "+it.Error.Message)
	}
	want := []string{
		"CONTENT_TOO_LARGE: response size limit reached",
		"CONTENT_TOO_LARGE: response size limit reached",
		"PERMISSION_DENIED: access to this path is not allowed",
		"NOT_FOUND: note not found",
	}
	if !reflect.DeepEqual(codes, want) {
		t.Errorf("codes = %q", codes)
	}
}

func TestSearchNotes(t *testing.T) {
	e := newEnv(t)
	cs := e.session(defaultPolicy())

	out, raw := decode[SearchOut](t, cs, "search_notes", map[string]any{"query": "vaultmarker"})
	if len(out.Results) != 0 || !strings.Contains(string(raw), `"results":[]`) {
		t.Errorf("vaultmarker: %s", raw)
	}
	out, raw = decode[SearchOut](t, cs, "search_notes", map[string]any{"query": "cafe"})
	if len(out.Results) != 1 || out.Results[0].Path != "Café/x.md" || !strings.Contains(out.Results[0].Snippet, "[Café]") ||
		out.Results[0].Revision != index.ContentHash([]byte("Café au lait\n")) {
		t.Errorf("cafe: %s", raw)
	}
	if strings.Contains(string(raw), "score") || strings.Contains(string(raw), "content") {
		t.Errorf("search output has extra fields: %s", raw)
	}
	out, _ = decode[SearchOut](t, cs, "search_notes", map[string]any{"query": "note", "folder": "Inbox/sub"})
	if len(out.Results) != 1 || out.Results[0].Path != "Inbox/sub/b.md" {
		t.Errorf("folder: %+v", out.Results)
	}
	e.put("Inbox/planning.md", "plan the plan\n")
	out, _ = decode[SearchOut](t, cs, "search_notes", map[string]any{"query": "plan", "in": "title"})
	if len(out.Results) != 1 || out.Results[0].Path != "Projects/Plan.md" {
		t.Errorf("in title: %+v", out.Results)
	}

	// The denied note ranks first for "lives"; it must not take the only slot.
	e.put("Private/lives.md", "lives lives lives lives\n")
	e.put("Inbox/lives.md", "it lives somewhere in a long sentence about many other things\n")
	var first string
	if err := e.idx.SearchEach(context.Background(), `"lives"`, "", nil, func(h index.Hit) bool { first = h.Path; return false }); err != nil || first != "Private/lives.md" {
		t.Fatalf("unfiltered best match = %q, %v; the test needs the denied note first", first, err)
	}
	out, _ = decode[SearchOut](t, cs, "search_notes", map[string]any{"query": "lives", "limit": 1})
	if len(out.Results) != 1 || out.Results[0].Path != "Inbox/lives.md" {
		t.Errorf("limit 1: %+v", out.Results)
	}

	wantErr(t, cs, "search_notes", map[string]any{"query": "x", "limit": 51}, "INVALID_INPUT: limit must be between 1 and 50")
	wantErr(t, cs, "search_notes", map[string]any{"query": "x", "in": "body"}, "INVALID_INPUT: in must be all or title")
	wantErr(t, cs, "search_notes", map[string]any{"query": `"open`}, "INVALID_SEARCH_QUERY: unbalanced quote")
	wantErr(t, cs, "search_notes", map[string]any{"query": "x", "folder": "Inbox/"}, "INVALID_PATH: invalid folder path")
}

func TestStatusAndStaleness(t *testing.T) {
	e := newEnv(t)
	cs := e.session(defaultPolicy())
	_, raw := decode[StatusOut](t, cs, "get_vault_status", nil)
	want := `{"initial_sync_complete":true,"last_success_at":"2026-12-04T11:59:00Z","storage_reachable":true,"stale":false,"accessible_notes":4}`
	if !sameJSON(raw, want) {
		t.Errorf("got  %s\nwant %s", raw, want)
	}
	var keys map[string]any
	_ = json.Unmarshal(raw, &keys)
	names := make([]string, 0, len(keys))
	for k := range keys {
		names = append(names, k)
	}
	sort.Strings(names)
	if !reflect.DeepEqual(names, []string{"accessible_notes", "initial_sync_complete", "last_success_at", "stale", "storage_reachable"}) {
		t.Errorf("keys = %q", names)
	}

	// Exactly three poll intervals old is fresh; one second more is stale.
	e.now = testNow.Add(-time.Minute + 90*time.Second)
	if out, _ := decode[ReadNoteOut](t, cs, "read_note", map[string]any{"path": "Inbox/a.md"}); out.Stale {
		t.Error("stale at exactly 3 intervals")
	}
	e.now = e.now.Add(time.Second)
	if out, _ := decode[ReadNoteOut](t, cs, "read_note", map[string]any{"path": "Inbox/a.md"}); !out.Stale {
		t.Error("not stale after 3 intervals")
	}
	e.now = testNow
	e.poll(index.OutcomeListingFailed, testNow)
	if out, _ := decode[StatusOut](t, cs, "get_vault_status", nil); !out.Stale || out.StorageReachable {
		t.Errorf("unreachable: %+v", out)
	}
}

func TestStatusNeverSynced(t *testing.T) {
	dir := t.TempDir()
	idx, err := index.Open(context.Background(), filepath.Join(dir, "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer idx.Close()
	e := &env{t: t, idx: idx, logs: &syncedBuffer{}, now: testNow}
	e.mir, _ = mirror.Open(t.TempDir())
	defer e.mir.Close()
	cs := e.session(defaultPolicy())
	_, raw := decode[StatusOut](t, cs, "get_vault_status", nil)
	if !sameJSON(raw, `{"initial_sync_complete":false,"storage_reachable":false,"stale":true,"accessible_notes":0}`) {
		t.Errorf("got %s", raw)
	}
}

func TestToolsAndAnnotations(t *testing.T) {
	e := newEnv(t)
	res, err := e.session(defaultPolicy()).ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, tool := range res.Tools {
		names = append(names, tool.Name)
		a := tool.Annotations
		if a == nil || !a.ReadOnlyHint || !a.IdempotentHint || a.DestructiveHint == nil || *a.DestructiveHint ||
			a.OpenWorldHint == nil || *a.OpenWorldHint || tool.Description == "" {
			t.Errorf("%s: annotations %+v, description %q", tool.Name, a, tool.Description)
		}
	}
	sort.Strings(names)
	want := []string{"get_backlinks", "get_note_metadata", "get_note_outline", "get_outgoing_links", "get_vault_status",
		"list_folders", "list_notes", "list_tags", "list_tasks", "read_note", "read_notes", "search_notes"}
	if !reflect.DeepEqual(names, want) {
		t.Errorf("tools = %q", names)
	}

	only := policy.New(config.Client{Name: "x", Permissions: config.Permissions{Read: []string{"**"}, Tools: []string{"read_note", "get_backlinks"}}})
	cs := e.session(only)
	res, err = cs.ListTools(context.Background(), nil)
	if err != nil || len(res.Tools) != 2 || res.Tools[0].Name == res.Tools[1].Name {
		t.Errorf("granted read_note and get_backlinks: %+v, %v", res, err)
	}
	for _, tool := range res.Tools {
		if tool.Name != "read_note" && tool.Name != "get_backlinks" {
			t.Errorf("ungranted tool %s listed", tool.Name)
		}
	}
	if _, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "list_notes", Arguments: map[string]any{}}); err == nil {
		t.Error("calling an ungranted tool succeeded")
	}

	// create_note is granted but not registered under the default write_mode.
	none := policy.New(config.Client{Name: "y", Permissions: config.Permissions{Tools: []string{"create_note"}}})
	res, err = e.session(none).ListTools(context.Background(), nil)
	if err != nil || len(res.Tools) != 0 {
		t.Errorf("no granted tools: %+v, %v", res, err)
	}

	noTasks := policy.New(config.Client{Name: "z", Permissions: config.Permissions{Read: []string{"**"},
		Tools: []string{"list_tags", "get_note_outline"}}})
	res, err = e.session(noTasks).ListTools(context.Background(), nil)
	if err != nil || len(res.Tools) != 2 {
		t.Errorf("without list_tasks: %+v, %v", res, err)
	}
	for _, tool := range res.Tools {
		if tool.Name == "list_tasks" {
			t.Error("list_tasks listed without a grant")
		}
	}
}

func TestLogs(t *testing.T) {
	e := newEnv(t)
	cs := e.session(defaultPolicy())
	callTool(t, cs, "search_notes", map[string]any{"query": "vaultmarker"})
	callTool(t, cs, "read_note", map[string]any{"path": "Private/secret.md"})
	callTool(t, cs, "read_note", map[string]any{"path": "Inbox/a.md"})
	callTool(t, cs, "read_notes", map[string]any{"paths": []string{"Private/secret.md", "Private/other.md", "Inbox/sub/b.md"}})

	var lines []map[string]any
	for _, l := range strings.Split(strings.TrimSpace(e.logs.String()), "\n") {
		var m map[string]any
		if err := json.Unmarshal([]byte(l), &m); err != nil {
			t.Fatalf("log line %q: %v", l, err)
		}
		lines = append(lines, m)
	}
	var calls, denied []map[string]any
	for _, m := range lines {
		switch m["msg"] {
		case "tool call":
			calls = append(calls, m)
		case "permission denied":
			denied = append(denied, m)
		}
	}
	if len(calls) != 4 {
		t.Fatalf("tool call lines = %d", len(calls))
	}
	search := calls[0]
	if search["tool"] != "search_notes" || search["query_bytes"] != float64(len("vaultmarker")) || search["client"] != "agent" ||
		search["result"] != "ok" || search["duration_ms"] == nil {
		t.Errorf("search log = %v", search)
	}
	if calls[1]["result"] != "PERMISSION_DENIED" || calls[1]["path"] != "Private/secret.md" {
		t.Errorf("denied read log = %v", calls[1])
	}
	if len(denied) != 3 {
		t.Errorf("permission denied lines = %d, want 3", len(denied))
	}
	for _, d := range denied {
		if d["level"] != "INFO" || d["client"] != "agent" || d["path"] == nil || d["tool"] == nil {
			t.Errorf("denied line = %v", d)
		}
	}
	logs := e.logs.String()
	for _, bad := range []string{"vaultmarker", "alpha note", "beta note"} {
		if strings.Contains(logs, bad) {
			t.Errorf("logs contain %q", bad)
		}
	}
}
