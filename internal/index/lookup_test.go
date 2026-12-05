package index

import (
	"context"
	"errors"
	"reflect"
	"testing"
)

func fillLookup(t *testing.T, x *Index, bodies map[string]string) {
	t.Helper()
	for p, body := range bodies {
		n := Note{Path: p, ContentHash: ContentHash([]byte(body)), SizeBytes: int64(len(body)),
			RemoteLastModified: "2026-12-01T10:00:00Z", RemoteSize: int64(len(body)), SyncState: StateSynced}
		if err := x.UpsertNote(context.Background(), n, body); err != nil {
			t.Fatal(err)
		}
	}
}

func TestNoteByPath(t *testing.T) {
	x, _ := openTest(t)
	fillLookup(t, x, map[string]string{"Projects/Plan.md": "# Plan\n"})
	n, err := x.NoteByPath(context.Background(), "Projects/Plan.md")
	if err != nil {
		t.Fatal(err)
	}
	if n.Title != "Plan" || n.Folder != "Projects" || n.SizeBytes != 7 || n.ContentHash != ContentHash([]byte("# Plan\n")) ||
		n.RemoteLastModified != "2026-12-01T10:00:00Z" {
		t.Errorf("note = %+v", n)
	}
	if _, err := x.NoteByPath(context.Background(), "projects/plan.md"); !errors.Is(err, ErrNotFound) {
		t.Errorf("missing: err = %v, want ErrNotFound", err)
	}
}

func eachPaths(t *testing.T, x *Index, after, folder string, recursive bool, max int) []string {
	t.Helper()
	got := []string{}
	err := x.EachNote(context.Background(), after, folder, recursive, func(n Note) bool {
		got = append(got, n.Path)
		return max == 0 || len(got) < max
	})
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func TestEachNote(t *testing.T) {
	x, _ := openTest(t)
	fillLookup(t, x, map[string]string{
		"b.md": "", "a.md": "", "Inbox/a.md": "", "Inbox/sub/b.md": "", "InboxBackup/c.md": "",
		"Z.md": "", "a%b/x.md": "", "aXb/y.md": "", "a_b/z.md": "", "a_bc/w.md": "",
	})
	cases := []struct {
		name, after, folder string
		recursive           bool
		max                 int
		want                []string
	}{
		{"all", "", "", true, 0, []string{"Inbox/a.md", "Inbox/sub/b.md", "InboxBackup/c.md", "Z.md", "a%b/x.md", "a.md", "aXb/y.md", "a_b/z.md", "a_bc/w.md", "b.md"}},
		{"root only", "", "", false, 0, []string{"Z.md", "a.md", "b.md"}},
		{"folder recursive", "", "Inbox", true, 0, []string{"Inbox/a.md", "Inbox/sub/b.md"}},
		{"folder direct", "", "Inbox", false, 0, []string{"Inbox/a.md"}},
		{"percent folder", "", "a%b", true, 0, []string{"a%b/x.md"}},
		{"underscore folder", "", "a_b", true, 0, []string{"a_b/z.md"}},
		{"after", "InboxBackup/c.md", "", true, 2, []string{"Z.md", "a%b/x.md"}},
		{"after in folder", "Inbox/a.md", "Inbox", true, 0, []string{"Inbox/sub/b.md"}},
		{"stop", "", "", true, 1, []string{"Inbox/a.md"}},
		{"missing folder", "", "Nope", true, 0, []string{}},
	}
	for _, c := range cases {
		if got := eachPaths(t, x, c.after, c.folder, c.recursive, c.max); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}

func searchPaths(t *testing.T, x *Index, q, folder string) []Hit {
	t.Helper()
	var hits []Hit
	err := x.SearchEach(context.Background(), q, folder, nil, func(h Hit) bool {
		hits = append(hits, h)
		return true
	})
	if err != nil {
		t.Fatal(err)
	}
	return hits
}

func TestSearchEach(t *testing.T) {
	x, _ := openTest(t)
	fillLookup(t, x, map[string]string{
		"Inbox/a.md":       "docker compose notes",
		"InboxBackup/b.md": "docker backup",
		"a_b/c.md":         "docker underscore",
		"aXb/d.md":         "docker x",
	})
	hits := searchPaths(t, x, `"docker"`, "")
	if len(hits) != 4 {
		t.Fatalf("hits = %+v", hits)
	}
	for _, h := range hits {
		if h.Revision == "" || h.Title == "" || h.Snippet == "" {
			t.Errorf("hit %+v lacks fields", h)
		}
	}
	if hits := searchPaths(t, x, `"docker"`, "Inbox"); len(hits) != 1 || hits[0].Path != "Inbox/a.md" ||
		hits[0].Revision != ContentHash([]byte("docker compose notes")) || hits[0].Snippet != "[docker] compose notes" {
		t.Errorf("folder Inbox: %+v", hits)
	}
	if hits := searchPaths(t, x, `"docker"`, "a_b"); len(hits) != 1 || hits[0].Path != "a_b/c.md" {
		t.Errorf("folder a_b: %+v", hits)
	}
	n := 0
	if err := x.SearchEach(context.Background(), `"docker"`, "", nil, func(Hit) bool { n++; return false }); err != nil || n != 1 {
		t.Errorf("stop: n = %d, err = %v", n, err)
	}
	err := x.SearchEach(context.Background(), `"unterminated`, "", nil, func(Hit) bool { return true })
	if !errors.Is(err, ErrInvalidQuery) {
		t.Errorf("syntax error: err = %v, want ErrInvalidQuery", err)
	}
}
