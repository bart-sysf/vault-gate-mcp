package mcpserver

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/bart-sysf/vault-gate-mcp/internal/config"
	"github.com/bart-sysf/vault-gate-mcp/internal/index"
	"github.com/bart-sysf/vault-gate-mcp/internal/policy"
)

const garageNote = "---\naliases: [Garage setup]\ntags:\n  - Infra\n  - \"#homelab/storage\"\ncreated: 2026-12-01\ndraft: false\nrating: 4\n---\n" +
	"# Garage\n\nRuns on #homelab and #1984 is no tag. See [[Docker Compose]] and [[Projects/Plan#Goals|the plan]].\n\n" +
	"## Tasks\n\n- [ ] Rotate keys #todo\n- [x] Install\n\t- [/] Configure [backup](../Resources/Backup%20Plan.md)\n\n" +
	"```js\n// #notatag [[NotALink]]\n```\nInline `#code [[Nope]]` and %%hidden [[Secret]]%% text. ![[diagram.png]]\n"

// newMetaEnv is newEnv plus the vault of the spec's resolution example.
func newMetaEnv(t *testing.T) *env {
	e := newEnv(t)
	e.put("Resources/Garage.md", garageNote)
	e.put("Resources/Docker Compose.md", "# Docker Compose\n")
	e.put("Archive/Docker Compose.md", "old compose\n")
	e.put("Archive/Projects/Plan.md", "old plan\n")
	e.put("Resources/Backup Plan.md", "backups\n")
	return e
}

func readPolicy(deny ...string) *policy.Policy {
	return policy.New(config.Client{Name: "agent", Permissions: config.Permissions{Read: []string{"**"}, Deny: deny}})
}

func TestMetadataToolsNeedInitialSync(t *testing.T) {
	e := newMetaEnv(t)
	e.ready = false
	cs := e.session(readPolicy())
	for name, args := range map[string]map[string]any{
		"get_note_metadata": {"path": "Resources/Garage.md"}, "get_note_outline": {"path": "Resources/Garage.md"},
		"get_outgoing_links": {"path": "Resources/Garage.md"}, "get_backlinks": {"path": "Resources/Garage.md"},
		"list_tags": nil, "list_tasks": nil,
	} {
		wantErr(t, cs, name, args, "INITIAL_SYNC_PENDING: the vault has not been synchronized yet")
	}
}

func TestGetNoteMetadata(t *testing.T) {
	e := newMetaEnv(t)
	e.put("Inbox/bad.md", "---\ntags: [x\n---\n#y\n")
	cs := e.session(defaultPolicy())
	_, raw := decode[NoteMetadataOut](t, cs, "get_note_metadata", map[string]any{"path": "Resources/Garage.md"})
	want := fmt.Sprintf(`{"path":"Resources/Garage.md","title":"Garage","revision":%q,
"frontmatter":{"aliases":["Garage setup"],"created":"2026-12-01","draft":false,"rating":4,"tags":["Infra","#homelab/storage"]},
"aliases":["Garage setup"],"tags":["homelab","homelab/storage","infra","todo"],"stale":false}`, index.ContentHash([]byte(garageNote)))
	if !sameJSON(raw, want) {
		t.Errorf("got  %s\nwant %s", raw, want)
	}
	_, raw = decode[NoteMetadataOut](t, cs, "get_note_metadata", map[string]any{"path": "Inbox/a.md"})
	if !sameJSON(raw, fmt.Sprintf(`{"path":"Inbox/a.md","title":"a","revision":%q,"frontmatter":{},"aliases":[],"tags":[],"stale":false}`,
		index.ContentHash([]byte("alpha note\n")))) {
		t.Errorf("no frontmatter: %s", raw)
	}
	out, raw := decode[NoteMetadataOut](t, cs, "get_note_metadata", map[string]any{"path": "Inbox/bad.md"})
	if out.FrontmatterError != "frontmatter is not valid YAML" || len(out.Frontmatter) != 0 || !strings.Contains(string(raw), `"frontmatter":{}`) ||
		!reflect.DeepEqual(out.Tags, []string{"y"}) {
		t.Errorf("invalid YAML: %s", raw)
	}
	wantErr(t, cs, "get_note_metadata", map[string]any{"path": "Private/secret.md"}, "PERMISSION_DENIED: access to this path is not allowed")
	wantErr(t, cs, "get_note_metadata", map[string]any{"path": "Inbox/none.md"}, "NOT_FOUND: note not found")
	wantErr(t, cs, "get_note_metadata", map[string]any{"path": "Inbox/a.txt"}, "INVALID_PATH: invalid note path")
}

func TestGetNoteOutline(t *testing.T) {
	e := newMetaEnv(t)
	e.put("Inbox/long.md", strings.Repeat("# h\n", 1001))
	cs := e.session(defaultPolicy())
	_, raw := decode[NoteOutlineOut](t, cs, "get_note_outline", map[string]any{"path": "Resources/Garage.md"})
	if !sameJSON(raw, `{"headings":[{"level":1,"text":"Garage","line":10},{"level":2,"text":"Tasks","line":14}],"truncated":false,"stale":false}`) {
		t.Errorf("got %s", raw)
	}
	out, _ := decode[NoteOutlineOut](t, cs, "get_note_outline", map[string]any{"path": "Inbox/long.md"})
	if len(out.Headings) != 1000 || !out.Truncated || out.Headings[999].Line != 1000 {
		t.Errorf("long: %d headings, truncated %v", len(out.Headings), out.Truncated)
	}
	if _, raw := decode[NoteOutlineOut](t, cs, "get_note_outline", map[string]any{"path": "Inbox/a.md"}); !strings.Contains(string(raw), `"headings":[]`) {
		t.Errorf("no headings: %s", raw)
	}
}

func TestGetOutgoingLinks(t *testing.T) {
	e := newMetaEnv(t)
	_, raw := decode[OutgoingLinksOut](t, e.session(readPolicy()), "get_outgoing_links", map[string]any{"path": "Resources/Garage.md"})
	want := `{"links":[
{"raw":"[[Docker Compose]]","kind":"wikilink","embed":false,"target":"Docker Compose","subpath":"","display":"","line":12,
 "status":"ambiguous","candidates":["Archive/Docker Compose.md","Resources/Docker Compose.md"]},
{"raw":"[[Projects/Plan#Goals|the plan]]","kind":"wikilink","embed":false,"target":"Projects/Plan","subpath":"Goals","display":"the plan","line":12,
 "status":"resolved","path":"Projects/Plan.md"},
{"raw":"[backup](../Resources/Backup%20Plan.md)","kind":"markdown","embed":false,"target":"../Resources/Backup Plan.md","subpath":"","display":"backup","line":18,
 "status":"resolved","path":"Resources/Backup Plan.md"},
{"raw":"![[diagram.png]]","kind":"wikilink","embed":true,"target":"diagram.png","subpath":"","display":"","line":23,"status":"unresolved"}
],"truncated":false,"stale":false}`
	if !sameJSON(raw, want) {
		t.Errorf("got  %s\nwant %s", raw, want)
	}

	out, raw := decode[OutgoingLinksOut](t, e.session(readPolicy("Archive/**")), "get_outgoing_links", map[string]any{"path": "Resources/Garage.md"})
	if l := out.Links[0]; l.Status != "resolved" || l.Path != "Resources/Docker Compose.md" || l.Candidates != nil {
		t.Errorf("denied archive: %+v", l)
	}
	if strings.Contains(string(raw), "Archive/") {
		t.Errorf("output mentions a denied note: %s", raw)
	}

	e.put("Inbox/many.md", strings.Repeat("[[x]]\n", 1001))
	out, _ = decode[OutgoingLinksOut](t, e.session(readPolicy()), "get_outgoing_links", map[string]any{"path": "Inbox/many.md"})
	if len(out.Links) != 1000 || !out.Truncated {
		t.Errorf("many: %d links, truncated %v", len(out.Links), out.Truncated)
	}
}

func TestGetBacklinks(t *testing.T) {
	e := newMetaEnv(t)
	e.put("Inbox/self.md", "see [[self]]\n")
	backlinks := func(p *policy.Policy, path string) (BacklinksOut, []byte) {
		t.Helper()
		return decode[BacklinksOut](t, e.session(p), "get_backlinks", map[string]any{"path": path})
	}
	_, raw := backlinks(readPolicy(), "Resources/Docker Compose.md")
	want := `{"backlinks":[{"source_path":"Resources/Garage.md","source_title":"Garage","line":12,"raw":"[[Docker Compose]]",
"kind":"wikilink","embed":false,"ambiguous":true}],"truncated":false,"stale":false}`
	if !sameJSON(raw, want) {
		t.Errorf("got  %s\nwant %s", raw, want)
	}
	if out, _ := backlinks(readPolicy("Archive/**"), "Resources/Docker Compose.md"); len(out.Backlinks) != 1 || out.Backlinks[0].Ambiguous {
		t.Errorf("archive denied: %+v", out)
	}
	if out, _ := backlinks(readPolicy(), "Archive/Docker Compose.md"); len(out.Backlinks) != 1 || !out.Backlinks[0].Ambiguous {
		t.Errorf("archive target: %+v", out)
	}
	if out, _ := backlinks(readPolicy("Resources/Garage.md"), "Resources/Docker Compose.md"); len(out.Backlinks) != 0 {
		t.Errorf("unreadable source listed: %+v", out)
	}
	if out, _ := backlinks(readPolicy(), "Projects/Plan.md"); len(out.Backlinks) != 1 || out.Backlinks[0].Ambiguous {
		t.Errorf("plan: %+v", out)
	}
	if out, _ := backlinks(readPolicy(), "Archive/Projects/Plan.md"); len(out.Backlinks) != 0 {
		t.Errorf("exact path must not backlink the suffix match: %+v", out)
	}
	if out, _ := backlinks(readPolicy(), "Resources/Backup Plan.md"); len(out.Backlinks) != 1 || out.Backlinks[0].Kind != "markdown" || out.Backlinks[0].Line != 18 {
		t.Errorf("markdown backlink: %+v", out)
	}
	if out, _ := backlinks(readPolicy(), "Inbox/self.md"); len(out.Backlinks) != 1 || out.Backlinks[0].SourcePath != "Inbox/self.md" {
		t.Errorf("self link: %+v", out)
	}
	wantErr(t, e.session(readPolicy("Projects/Plan.md")), "get_backlinks", map[string]any{"path": "Projects/Plan.md"},
		"PERMISSION_DENIED: access to this path is not allowed")

	for i := 0; i < 1001; i++ {
		e.put(fmt.Sprintf("Links/n%04d.md", i), "[[target]]\n")
	}
	e.put("Inbox/target.md", "x\n")
	if out, _ := backlinks(readPolicy(), "Inbox/target.md"); len(out.Backlinks) != 1000 || !out.Truncated || out.Backlinks[0].SourcePath != "Links/n0000.md" {
		t.Errorf("many: %d, truncated %v", len(out.Backlinks), out.Truncated)
	}
}

func TestListTags(t *testing.T) {
	e := newMetaEnv(t)
	e.put("Inbox/t.md", "#HomeLab and #solo\n")
	e.put("Private/tagged.md", "#secrettag #homelab\n")
	cs := e.session(defaultPolicy())
	_, raw := decode[ListTagsOut](t, cs, "list_tags", nil)
	if !sameJSON(raw, `{"tags":[{"tag":"homelab","note_count":2},{"tag":"homelab/storage","note_count":1},{"tag":"infra","note_count":1},
{"tag":"solo","note_count":1},{"tag":"todo","note_count":1}],"truncated":false,"stale":false}`) {
		t.Errorf("got %s", raw)
	}
	_, raw = decode[ListTagsOut](t, cs, "list_tags", map[string]any{"prefix": "#HomeLab"})
	if !sameJSON(raw, `{"tags":[{"tag":"homelab","note_count":2},{"tag":"homelab/storage","note_count":1}],"truncated":false,"stale":false}`) {
		t.Errorf("prefix: %s", raw)
	}
	wantErr(t, cs, "list_tags", map[string]any{"prefix": "1984"}, "INVALID_INPUT: invalid tag")

	var b strings.Builder
	for i := 0; i < 1001; i++ {
		fmt.Fprintf(&b, "#t%04d ", i)
	}
	e.put("Inbox/many.md", b.String())
	out, _ := decode[ListTagsOut](t, cs, "list_tags", map[string]any{"prefix": "t0000"})
	if len(out.Tags) != 1 || out.Truncated {
		t.Errorf("one prefix: %+v", out)
	}
	out, _ = decode[ListTagsOut](t, cs, "list_tags", nil)
	if len(out.Tags) != 1000 || !out.Truncated {
		t.Errorf("many: %d tags, truncated %v", len(out.Tags), out.Truncated)
	}
}

func TestListTasks(t *testing.T) {
	e := newMetaEnv(t)
	e.put("Private/todo.md", "- [ ] hidden\n")
	cs := e.session(defaultPolicy())
	tasks := func(args map[string]any) ListTasksOut {
		t.Helper()
		out, _ := decode[ListTasksOut](t, cs, "list_tasks", args)
		return out
	}
	lines := func(out ListTasksOut) []int {
		ls := []int{}
		for _, k := range out.Tasks {
			ls = append(ls, k.Line)
		}
		return ls
	}
	_, raw := decode[ListTasksOut](t, cs, "list_tasks", nil)
	want := `{"tasks":[
{"path":"Resources/Garage.md","line":16,"status":" ","done":false,"text":"Rotate keys #todo","heading":"Tasks"},
{"path":"Resources/Garage.md","line":18,"status":"/","done":false,"text":"Configure [backup](../Resources/Backup%20Plan.md)","heading":"Tasks"}
],"stale":false}`
	if !sameJSON(raw, want) {
		t.Errorf("got  %s\nwant %s", raw, want)
	}
	if got := lines(tasks(map[string]any{"status": "all"})); !reflect.DeepEqual(got, []int{16, 17, 18}) {
		t.Errorf("all = %v", got)
	}
	if got := lines(tasks(map[string]any{"status": "done"})); !reflect.DeepEqual(got, []int{17}) {
		t.Errorf("done = %v", got)
	}
	var paged []int
	cursor := ""
	for i := 0; i < 4; i++ {
		args := map[string]any{"status": "all", "limit": 1}
		if cursor != "" {
			args["cursor"] = cursor
		}
		out := tasks(args)
		paged = append(paged, lines(out)...)
		if cursor = out.NextCursor; cursor == "" {
			break
		}
	}
	if !reflect.DeepEqual(paged, []int{16, 17, 18}) || cursor != "" {
		t.Errorf("paged = %v, cursor %q", paged, cursor)
	}
	if got := lines(tasks(map[string]any{"path": "Resources/Garage.md", "status": "all"})); len(got) != 3 {
		t.Errorf("path = %v", got)
	}
	if got := lines(tasks(map[string]any{"folder": "Inbox"})); len(got) != 0 {
		t.Errorf("folder = %v", got)
	}
	if got := lines(tasks(map[string]any{"folder": "Resources"})); len(got) != 2 {
		t.Errorf("folder Resources = %v", got)
	}

	wantErr(t, cs, "list_tasks", map[string]any{"status": "closed"}, "INVALID_INPUT: status must be open, done or all")
	wantErr(t, cs, "list_tasks", map[string]any{"status": "closed", "path": "a.md", "folder": "x"}, "INVALID_INPUT: status must be open, done or all")
	wantErr(t, cs, "list_tasks", map[string]any{"path": "Resources/Garage.md", "folder": "Resources"}, "INVALID_INPUT: give path or folder, not both")
	wantErr(t, cs, "list_tasks", map[string]any{"path": "Private/todo.md"}, "PERMISSION_DENIED: access to this path is not allowed")
	wantErr(t, cs, "list_tasks", map[string]any{"path": "Inbox/none.md"}, "NOT_FOUND: note not found")
	wantErr(t, cs, "list_tasks", map[string]any{"folder": "Inbox/"}, "INVALID_PATH: invalid folder path")
	wantErr(t, cs, "list_tasks", map[string]any{"limit": 501, "cursor": "!"}, "INVALID_INPUT: limit must be between 1 and 500")
	for _, bad := range []string{"!", base64.RawURLEncoding.EncodeToString([]byte("0:a.md")),
		base64.RawURLEncoding.EncodeToString([]byte("+1:a.md")), base64.RawURLEncoding.EncodeToString([]byte("3:a.txt")),
		base64.RawURLEncoding.EncodeToString([]byte("a.md"))} {
		wantErr(t, cs, "list_tasks", map[string]any{"cursor": bad}, "INVALID_INPUT: invalid cursor")
	}
}

func TestSearchNotesTags(t *testing.T) {
	e := newMetaEnv(t)
	e.put("Private/tagged.md", "#homelab rotate\n")
	cs := e.session(defaultPolicy())
	_, raw := decode[SearchOut](t, cs, "search_notes", map[string]any{"tags": []string{"homelab"}})
	if !sameJSON(raw, fmt.Sprintf(`{"results":[{"path":"Resources/Garage.md","title":"Garage","snippet":"","revision":%q}],"stale":false}`,
		index.ContentHash([]byte(garageNote)))) {
		t.Errorf("tags only: %s", raw)
	}
	if out, _ := decode[SearchOut](t, cs, "search_notes", map[string]any{"query": "rotate", "tags": []string{"homelab"}}); len(out.Results) != 1 || out.Results[0].Snippet == "" {
		t.Errorf("query and tags: %+v", out)
	}
	if out, _ := decode[SearchOut](t, cs, "search_notes", map[string]any{"query": "alpha", "tags": []string{"homelab"}}); len(out.Results) != 0 {
		t.Errorf("query and tags, no match: %+v", out)
	}
	if out, _ := decode[SearchOut](t, cs, "search_notes", map[string]any{"query": " ", "tags": []string{"#Infra", "homelab"}}); len(out.Results) != 1 {
		t.Errorf("normalized: %+v", out)
	}
	if out, _ := decode[SearchOut](t, cs, "search_notes", map[string]any{"tags": []string{"homelab/storage"}, "in": "title"}); len(out.Results) != 1 {
		t.Errorf("in has no effect: %+v", out)
	}
	eleven := make([]string, 11)
	for i := range eleven {
		eleven[i] = "t"
	}
	wantErr(t, cs, "search_notes", map[string]any{"query": "x", "tags": eleven}, "INVALID_INPUT: tags must hold at most 10 entries")
	wantErr(t, cs, "search_notes", map[string]any{"query": `"open`, "tags": []string{"a b"}}, "INVALID_INPUT: invalid tag")
	wantErr(t, cs, "search_notes", map[string]any{"query": ""}, "INVALID_SEARCH_QUERY: query is empty")
	wantErr(t, cs, "search_notes", map[string]any{}, "INVALID_SEARCH_QUERY: query is empty")
	wantErr(t, cs, "search_notes", map[string]any{"tags": []string{"a"}, "in": "body"}, "INVALID_INPUT: in must be all or title")
	wantErr(t, cs, "search_notes", map[string]any{"tags": []string{"a"}, "folder": "/x"}, "INVALID_PATH: invalid folder path")
	wantErr(t, cs, "search_notes", map[string]any{"tags": []string{"a"}, "limit": 51}, "INVALID_INPUT: limit must be between 1 and 50")
}

func TestMetadataErrorsNoLeak(t *testing.T) {
	e := newMetaEnv(t)
	e.put("Private/secretplan.md", "---\nkey: frontsecret\n---\n#secrettag\n")
	cs := e.session(defaultPolicy())
	secrets := []string{"Private", "secretplan", "Missing", "frontsecret", "secrettag", "badtag", "weird", "Resources"}
	calls := []struct {
		name string
		args map[string]any
	}{
		{"get_note_metadata", map[string]any{"path": "Private/secretplan.md"}},
		{"get_note_outline", map[string]any{"path": "Missing/note.md"}},
		{"get_outgoing_links", map[string]any{"path": "Private/secretplan.md"}},
		{"get_backlinks", map[string]any{"path": "Missing/x.txt"}},
		{"list_tags", map[string]any{"prefix": "badtag!"}},
		{"list_tasks", map[string]any{"status": "weird"}},
		{"list_tasks", map[string]any{"path": "Private/secretplan.md"}},
		{"list_tasks", map[string]any{"path": "Resources/Garage.md", "folder": "Resources"}},
		{"list_tasks", map[string]any{"cursor": base64.RawURLEncoding.EncodeToString([]byte("x:Private/secretplan.md"))}},
		{"search_notes", map[string]any{"tags": []string{"badtag!"}}},
	}
	for _, c := range calls {
		text, isErr, _ := callTool(t, cs, c.name, c.args)
		if !isErr {
			t.Errorf("%s %v: no error", c.name, c.args)
		}
		for _, s := range secrets {
			if strings.Contains(text, s) {
				t.Errorf("%s error %q contains %q", c.name, text, s)
			}
		}
	}
	// A denied note's tags and frontmatter never show up in successful outputs.
	for _, name := range []string{"list_tags", "list_tasks"} {
		if _, _, out := callTool(t, cs, name, nil); strings.Contains(string(out), "secret") {
			t.Errorf("%s output leaks: %s", name, out)
		}
	}
}

func TestMetadataToolLogs(t *testing.T) {
	e := newMetaEnv(t)
	cs := e.session(defaultPolicy())
	callTool(t, cs, "get_note_outline", map[string]any{"path": "Resources/Garage.md"})
	found := false
	for _, l := range strings.Split(strings.TrimSpace(e.logs.String()), "\n") {
		var m map[string]any
		if err := json.Unmarshal([]byte(l), &m); err != nil {
			t.Fatal(err)
		}
		if m["msg"] == "tool call" && m["tool"] == "get_note_outline" {
			found = m["path"] == "Resources/Garage.md" && m["result"] == "ok"
		}
	}
	if !found {
		t.Errorf("no tool call record with path: %s", e.logs.String())
	}
}
