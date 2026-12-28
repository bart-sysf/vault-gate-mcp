package index

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/bart-sysf/vault-gate-mcp/internal/markdown"
)

const garage = "---\naliases: [Garage setup]\ntags:\n  - Infra\n  - \"#homelab/storage\"\ncreated: 2026-12-01\ndraft: false\nrating: 4\n---\n" +
	"# Garage\n\nRuns on #homelab and #1984 is no tag. See [[Docker Compose]] and [[Projects/Plan#Goals|the plan]].\n\n" +
	"## Tasks\n\n- [ ] Rotate keys #todo\n- [x] Install\n\t- [/] Configure [backup](../Resources/Backup%20Plan.md)\n\n" +
	"```js\n// #notatag [[NotALink]]\n```\nInline `#code [[Nope]]` and %%hidden [[Secret]]%% text. ![[diagram.png]]\n"

func upsert(t *testing.T, x *Index, p, body string) {
	t.Helper()
	n := Note{Path: p, ContentHash: ContentHash([]byte(body)), SizeBytes: int64(len(body)), RemoteETag: `"e"`,
		RemoteLastModified: "2026-12-04T10:00:00Z", RemoteSize: int64(len(body)), SyncState: StateSynced}
	if err := x.UpsertNote(context.Background(), n, body); err != nil {
		t.Fatal(err)
	}
}

func metaRows(t *testing.T, x *Index) int {
	t.Helper()
	total := 0
	for _, table := range []string{"note_aliases", "note_tags", "note_headings", "note_links", "note_tasks"} {
		var n int
		if err := x.DB().QueryRow("SELECT count(*) FROM " + table).Scan(&n); err != nil {
			t.Fatal(err)
		}
		total += n
	}
	return total
}

func tasks(t *testing.T, x *Index, f TaskFilter) []TaskRow {
	t.Helper()
	out := []TaskRow{}
	if err := x.EachTask(context.Background(), f, func(r TaskRow) bool { out = append(out, r); return true }); err != nil {
		t.Fatal(err)
	}
	return out
}

func tagPairs(t *testing.T, x *Index, prefix string) [][2]string {
	t.Helper()
	var out [][2]string
	if err := x.EachTag(context.Background(), prefix, func(tag, p string) bool { out = append(out, [2]string{tag, p}); return true }); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestMigrationAddsMetadata(t *testing.T) {
	ctx := context.Background()
	x, p := openTest(t)
	undo0004(t, x.DB())
	if _, err := x.DB().Exec(`INSERT INTO notes (path, title, folder, content_hash, size_bytes, remote_etag, remote_last_modified, remote_size, indexed_at, sync_state)
  VALUES ('Projects/My Plan.md','My Plan','Projects','h',1,'','',-1,'2026-12-04T10:00:00Z','synced')`); err != nil {
		t.Fatal(err)
	}
	x.Close()

	x, err := Open(ctx, p)
	if err != nil {
		t.Fatal(err)
	}
	defer x.Close()
	if v := schemaVersion(t, x.DB()); v != 4 {
		t.Errorf("version = %d, want 4", v)
	}
	var key string
	var version int
	if err := x.DB().QueryRow("SELECT name_key, metadata_version FROM notes WHERE path = 'Projects/My Plan.md'").Scan(&key, &version); err != nil {
		t.Fatal(err)
	}
	if key != "my plan.md" || version != 0 {
		t.Errorf("name_key %q, metadata_version %d", key, version)
	}
	n, err := x.NoteByPath(ctx, "Projects/My Plan.md")
	if err != nil || n.MetadataVersion != 0 {
		t.Errorf("note = %+v, %v", n, err)
	}
	if got, _ := x.PathsByName(ctx, "my plan.md"); !reflect.DeepEqual(got, []string{"Projects/My Plan.md"}) {
		t.Errorf("PathsByName = %q", got)
	}
}

func TestUpsertNoteMetadata(t *testing.T) {
	ctx := context.Background()
	x, _ := openTest(t)
	upsert(t, x, "Resources/Garage.md", garage)
	upsert(t, x, "Other.md", "plain")

	n, err := x.NoteByPath(ctx, "Resources/Garage.md")
	if err != nil || n.MetadataVersion != MetadataVersion {
		t.Fatalf("note = %+v, %v", n, err)
	}
	m, err := x.NoteMeta(ctx, "Resources/Garage.md")
	if err != nil {
		t.Fatal(err)
	}
	want := NoteMeta{
		FrontmatterJSON: `{"aliases":["Garage setup"],"created":"2026-12-01","draft":false,"rating":4,"tags":["Infra","#homelab/storage"]}`,
		Aliases:         []string{"Garage setup"},
		Tags:            []string{"homelab", "homelab/storage", "infra", "todo"},
	}
	if !reflect.DeepEqual(m, want) {
		t.Errorf("meta = %#v", m)
	}
	if m, err := x.NoteMeta(ctx, "Other.md"); err != nil || m.FrontmatterJSON != "" || len(m.Aliases) != 0 || m.Aliases == nil {
		t.Errorf("plain meta = %#v, %v", m, err)
	}
	if _, err := x.NoteMeta(ctx, "nope.md"); !errors.Is(err, ErrNotFound) {
		t.Errorf("missing: %v", err)
	}
	parsed := markdown.Parse(garage)
	if h, err := x.Headings(ctx, "Resources/Garage.md"); err != nil || !reflect.DeepEqual(h, parsed.Headings) {
		t.Errorf("headings = %#v, %v", h, err)
	}
	if l, err := x.Links(ctx, "Resources/Garage.md"); err != nil || !reflect.DeepEqual(l, parsed.Links) {
		t.Errorf("links = %#v, %v", l, err)
	}
	wantTasks := []TaskRow{}
	for _, k := range parsed.Tasks {
		wantTasks = append(wantTasks, TaskRow{Path: "Resources/Garage.md", Task: k})
	}
	if got := tasks(t, x, TaskFilter{Status: "all"}); !reflect.DeepEqual(got, wantTasks) {
		t.Errorf("tasks = %#v", got)
	}
	if got := tagPairs(t, x, ""); len(got) != 4 || got[0] != [2]string{"homelab", "Resources/Garage.md"} {
		t.Errorf("tags = %q", got)
	}
	var links []SourceLink
	_ = x.EachLinkByName(ctx, "plan.md", func(l SourceLink) bool { links = append(links, l); return true })
	if len(links) != 1 || links[0].Source != "Resources/Garage.md" || links[0].SourceTitle != "Garage" || links[0].Target != "Projects/Plan" {
		t.Errorf("links by name = %#v", links)
	}

	upsert(t, x, "Resources/Garage.md", "---\ntags: [new]\n---\n# New\n- [ ] one [[X]]\n")
	m, _ = x.NoteMeta(ctx, "Resources/Garage.md")
	if m.FrontmatterJSON != `{"tags":["new"]}` || len(m.Aliases) != 0 || !reflect.DeepEqual(m.Tags, []string{"new"}) {
		t.Errorf("replaced meta = %#v", m)
	}
	if h, _ := x.Headings(ctx, "Resources/Garage.md"); !reflect.DeepEqual(h, []markdown.Heading{{Level: 1, Text: "New", Line: 4}}) {
		t.Errorf("replaced headings = %#v", h)
	}
	if got := metaRows(t, x); got != 4 { // one each of tag, heading, link, task
		t.Errorf("metadata rows after replace = %d, want 4", got)
	}

	if err := x.DeleteNote(ctx, "Resources/Garage.md"); err != nil {
		t.Fatal(err)
	}
	if got := metaRows(t, x); got != 0 {
		t.Errorf("metadata rows after delete = %d", got)
	}
	upsert(t, x, "Resources/Garage.md", garage)
	if err := x.Reset(ctx); err != nil {
		t.Fatal(err)
	}
	if got := metaRows(t, x); got != 0 {
		t.Errorf("metadata rows after reset = %d", got)
	}
}

func TestUpsertNoteInvalidFrontmatter(t *testing.T) {
	x, _ := openTest(t)
	upsert(t, x, "bad.md", "---\ntags: [x\n---\n#y\n")
	m, err := x.NoteMeta(context.Background(), "bad.md")
	if err != nil || m.FrontmatterJSON != "" || m.FrontmatterError != "frontmatter is not valid YAML" || !reflect.DeepEqual(m.Tags, []string{"y"}) {
		t.Errorf("meta = %#v, %v", m, err)
	}
}

func TestReindexMetadata(t *testing.T) {
	ctx := context.Background()
	x, _ := openTest(t)
	upsert(t, x, "Resources/Garage.md", "old")
	if _, err := x.DB().Exec("UPDATE notes SET metadata_version = 0, sync_state = 'unverified', name_key = ''"); err != nil {
		t.Fatal(err)
	}
	before, _ := x.NoteByPath(ctx, "Resources/Garage.md")
	if err := x.ReindexMetadata(ctx, "Resources/Garage.md", garage); err != nil {
		t.Fatal(err)
	}
	after, _ := x.NoteByPath(ctx, "Resources/Garage.md")
	if after.MetadataVersion != MetadataVersion {
		t.Errorf("metadata_version = %d", after.MetadataVersion)
	}
	before.MetadataVersion = MetadataVersion
	if !reflect.DeepEqual(before, after) {
		t.Errorf("row changed:\n%+v\n%+v", before, after)
	}
	if m, _ := x.NoteMeta(ctx, "Resources/Garage.md"); len(m.Tags) != 4 {
		t.Errorf("tags = %q", m.Tags)
	}
	if got, _ := x.PathsByName(ctx, "garage.md"); len(got) != 1 {
		t.Errorf("name_key not rewritten: %q", got)
	}
	if err := x.ReindexMetadata(ctx, "nope.md", "x"); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown path: %v", err)
	}
}

func TestSearchEachTags(t *testing.T) {
	x, _ := openTest(t)
	upsert(t, x, "d.md", "plan #other")
	upsert(t, x, "c.md", "plan #projectx")
	upsert(t, x, "b.md", "nothing #project/a")
	upsert(t, x, "a.md", "plan #project #urgent")
	search := func(fts string, tags ...string) []Hit {
		t.Helper()
		var hits []Hit
		if err := x.SearchEach(context.Background(), fts, "", tags, func(h Hit) bool { hits = append(hits, h); return true }); err != nil {
			t.Fatal(err)
		}
		return hits
	}
	hits := search("", "project")
	if len(hits) != 2 || hits[0].Path != "a.md" || hits[1].Path != "b.md" || hits[0].Snippet != "" || hits[0].Revision == "" || hits[0].Title != "a" {
		t.Errorf("tag only: %+v", hits)
	}
	if hits := search(`"plan"`, "project"); len(hits) != 1 || hits[0].Path != "a.md" || hits[0].Snippet == "" {
		t.Errorf("tag and query: %+v", hits)
	}
	if hits := search("", "project", "urgent"); len(hits) != 1 || hits[0].Path != "a.md" {
		t.Errorf("all-of: %+v", hits)
	}
	if hits := search("", "project/a"); len(hits) != 1 || hits[0].Path != "b.md" {
		t.Errorf("nested: %+v", hits)
	}
	if hits := search(`"plan"`); len(hits) != 3 {
		t.Errorf("no tags: %+v", hits)
	}
	if got := tagPairs(t, x, "project"); !reflect.DeepEqual(got, [][2]string{{"project", "a.md"}, {"project/a", "b.md"}}) {
		t.Errorf("EachTag project = %q", got)
	}
}

func TestEachTask(t *testing.T) {
	x, _ := openTest(t)
	upsert(t, x, "A/one.md", "- [ ] a1\n- [x] a2\n- [ ] a3\n")
	upsert(t, x, "A/sub/two.md", "- [x] b1\n")
	upsert(t, x, "AB/three.md", "- [ ] c1\n")
	upsert(t, x, "root.md", "# R\n- [/] d1\n")
	texts := func(rows []TaskRow) []string {
		out := []string{}
		for _, r := range rows {
			out = append(out, r.Text)
		}
		return out
	}
	cases := []struct {
		name string
		f    TaskFilter
		want []string
	}{
		{"open", TaskFilter{Status: "open"}, []string{"a1", "a3", "c1", "d1"}},
		{"done", TaskFilter{Status: "done"}, []string{"a2", "b1"}},
		{"all", TaskFilter{Status: "all"}, []string{"a1", "a2", "a3", "b1", "c1", "d1"}},
		{"folder", TaskFilter{Status: "all", Folder: "A"}, []string{"a1", "a2", "a3", "b1"}},
		{"path", TaskFilter{Status: "all", Path: "A/one.md"}, []string{"a1", "a2", "a3"}},
		{"after", TaskFilter{Status: "all", AfterPath: "A/one.md", AfterLine: 2}, []string{"a3", "b1", "c1", "d1"}},
		{"after open", TaskFilter{Status: "open", AfterPath: "A/one.md", AfterLine: 1}, []string{"a3", "c1", "d1"}},
	}
	for _, c := range cases {
		if got := texts(tasks(t, x, c.f)); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
	if got := tasks(t, x, TaskFilter{Status: "all", Path: "root.md"}); len(got) != 1 ||
		got[0] != (TaskRow{Path: "root.md", Task: markdown.Task{Line: 2, Status: "/", Text: "d1", Heading: "R"}}) {
		t.Errorf("row = %#v", got)
	}
	if err := x.EachTask(context.Background(), TaskFilter{Status: "bogus"}, func(TaskRow) bool { return true }); err == nil {
		t.Error("unknown status accepted")
	}
}
