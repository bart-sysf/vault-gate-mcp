package markdown

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
)

// Garage is the worked example of the spec, as Resources/Garage.md.
const Garage = "---\n" +
	"aliases: [Garage setup]\n" +
	"tags:\n" +
	"  - Infra\n" +
	"  - \"#homelab/storage\"\n" +
	"created: 2026-12-01\n" +
	"draft: false\n" +
	"rating: 4\n" +
	"---\n" +
	"# Garage\n" +
	"\n" +
	"Runs on #homelab and #1984 is no tag. See [[Docker Compose]] and [[Projects/Plan#Goals|the plan]].\n" +
	"\n" +
	"## Tasks\n" +
	"\n" +
	"- [ ] Rotate keys #todo\n" +
	"- [x] Install\n" +
	"\t- [/] Configure [backup](../Resources/Backup%20Plan.md)\n" +
	"\n" +
	"```js\n" +
	"// #notatag [[NotALink]]\n" +
	"```\n" +
	"Inline `#code [[Nope]]` and %%hidden [[Secret]]%% text. ![[diagram.png]]\n"

func TestParseExample(t *testing.T) {
	got := Parse(Garage)
	want := Meta{
		Frontmatter: map[string]any{
			"aliases": []any{"Garage setup"},
			"created": "2026-12-01",
			"draft":   false,
			"rating":  int64(4),
			"tags":    []any{"Infra", "#homelab/storage"},
		},
		HasFrontmatter: true,
		Aliases:        []string{"Garage setup"},
		Tags:           []string{"homelab", "homelab/storage", "infra", "todo"},
		Headings:       []Heading{{1, "Garage", 10}, {2, "Tasks", 14}},
		Links: []Link{
			{Raw: "[[Docker Compose]]", Kind: "wikilink", Target: "Docker Compose", Line: 12, NameKey: "docker compose.md"},
			{Raw: "[[Projects/Plan#Goals|the plan]]", Kind: "wikilink", Target: "Projects/Plan", Subpath: "Goals", Display: "the plan", Line: 12, NameKey: "plan.md"},
			{Raw: "[backup](../Resources/Backup%20Plan.md)", Kind: "markdown", Target: "../Resources/Backup Plan.md", Display: "backup", Line: 18, NameKey: "backup plan.md"},
			{Raw: "![[diagram.png]]", Kind: "wikilink", Embed: true, Target: "diagram.png", Line: 23, NameKey: "diagram.png.md"},
		},
		Tasks: []Task{
			{16, " ", false, "Rotate keys #todo", "Tasks"},
			{17, "x", true, "Install", "Tasks"},
			{18, "/", false, "Configure [backup](../Resources/Backup%20Plan.md)", "Tasks"},
		},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got  %#v\nwant %#v", got, want)
	}
}

func aliasChain(n int) string {
	var b strings.Builder
	b.WriteString("---\na0: &a0 [1]\n")
	for i := 1; i <= n; i++ {
		fmt.Fprintf(&b, "a%d: &a%d [*a%d]\n", i, i, i-1)
	}
	b.WriteString("---\n")
	return b.String()
}

func TestParseFrontmatter(t *testing.T) {
	invalid, notMap, complex := "frontmatter is not valid YAML", "frontmatter is not a mapping", "frontmatter is too complex"
	tests := []struct {
		name    string
		content string
		fm      map[string]any
		has     bool
		err     string
		tags    []string
		aliases []string
	}{
		{"empty", "---\n---\nbody", map[string]any{}, true, "", nil, nil},
		{"scalar tags", "---\ntags: a, b c\n---\n", map[string]any{"tags": "a, b c"}, true, "", []string{"a", "b", "c"}, nil},
		{"invalid", "---\ntags: [x\n---\n#y", map[string]any{}, true, invalid, []string{"y"}, nil},
		{"sequence root", "---\n- a\n---\n", map[string]any{}, true, notMap, nil, nil},
		{"duplicate key", "---\ntags: [a]\ntags: [b]\n---\n", map[string]any{}, true, invalid, nil, nil},
		{"nested duplicate key", "---\nx:\n  y: 1\n  y: 2\n---\n", map[string]any{}, true, invalid, nil, nil},
		{"comment only", "---\n# only a comment\n---\n", map[string]any{}, true, "", nil, nil},
		{"unclosed", "---\ntitle: x\n", nil, false, "", nil, nil},
		{"not on line 1", "\n---\ntags: [x]\n---\n", nil, false, "", nil, nil},
		{"bom and crlf", "\ufeff---\r\ntag: solo\r\n---\r\n", map[string]any{"tag": "solo"}, true, "", []string{"solo"}, nil},
		{"alias and aliases", "---\nalias: A, B\naliases: [C]\n---\n", map[string]any{"alias": "A, B", "aliases": []any{"C"}}, true, "", nil, []string{"C", "A", "B"}},
		{"alias depth", aliasChain(40), map[string]any{}, true, complex, nil, nil},
		{"trailing spaces", "--- \t\ntags: [a]\n---  \n", map[string]any{"tags": []any{"a"}}, true, "", []string{"a"}, nil},
		{"alias values", "---\naliases: [2024, ~, \" x \", x, \"\"]\n---\n", map[string]any{"aliases": []any{int64(2024), nil, " x ", "x", ""}}, true, "", nil, []string{"2024", "x"}},
		{"tag values", "---\ntags: [\"#A\", ~, 1984, \"a b\", {x: 1}]\ntag: \"#B, c\"\n---\n", map[string]any{"tags": []any{"#A", nil, int64(1984), "a b", map[string]any{"x": int64(1)}}, "tag": "#B, c"}, true, "", []string{"a", "b", "c"}, nil},
		{"unicode space", "---\ntags: \"a\u00a0b\"\n---\n", map[string]any{"tags": "a\u00a0b"}, true, "", []string{"a", "b"}, nil},
		{"floats", "---\na: 1.5\nb: .inf\nc: .nan\n---\n", map[string]any{"a": 1.5, "b": ".inf", "c": ".nan"}, true, "", nil, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := Parse(tt.content)
			if m.HasFrontmatter != tt.has || m.FrontmatterError != tt.err || !reflect.DeepEqual(m.Frontmatter, tt.fm) {
				t.Errorf("frontmatter = %#v, %v, %q; want %#v, %v, %q", m.Frontmatter, m.HasFrontmatter, m.FrontmatterError, tt.fm, tt.has, tt.err)
			}
			if !reflect.DeepEqual(m.Tags, tt.tags) {
				t.Errorf("tags = %q, want %q", m.Tags, tt.tags)
			}
			if !reflect.DeepEqual(m.Aliases, tt.aliases) {
				t.Errorf("aliases = %q, want %q", m.Aliases, tt.aliases)
			}
		})
	}
	if m := Parse("---\ntitle: x\n"); len(m.Headings) != 0 || m.Frontmatter != nil {
		t.Errorf("unclosed: %#v", m)
	}
	if m := Parse("---\nitems: [" + strings.Repeat("1, ", 10001) + "1]\n---\n"); m.FrontmatterError != complex {
		t.Errorf("10002 nodes: %q", m.FrontmatterError)
	}
	var keys strings.Builder
	keys.WriteString("---\n")
	for i := 0; i < 5001; i++ {
		fmt.Fprintf(&keys, "k%d: 1\n", i)
	}
	keys.WriteString("---\n")
	if m := Parse(keys.String()); m.FrontmatterError != complex {
		t.Errorf("5001 keys and values: %q", m.FrontmatterError)
	}
}

func TestNormalizeTag(t *testing.T) {
	for in, want := range map[string]string{"#Infra": "infra", "a/b": "a/b", "y1984": "y1984", "📌": "📌", "x_y-z": "x_y-z", "Ünïcode": "ünïcode"} {
		if got, ok := NormalizeTag(in); !ok || got != want {
			t.Errorf("NormalizeTag(%q) = %q, %v; want %q", in, got, ok, want)
		}
	}
	for _, in := range []string{"1984", "", "#", "/a", "a/", "a//b", "a b", "a.b", "##a", "#1/2"} {
		if got, ok := NormalizeTag(in); ok {
			t.Errorf("NormalizeTag(%q) = %q, valid", in, got)
		}
	}
}

func TestNameKey(t *testing.T) {
	for in, want := range map[string]string{"Docker Compose": "docker compose.md", "Projects/Plan.MD": "plan.md", "a/b.png": "b.png.md", "Ä": "ä.md"} {
		if got := NameKey(in); got != want {
			t.Errorf("NameKey(%q) = %q, want %q", in, got, want)
		}
	}
}

func linkIn(t *testing.T, line string) Link {
	t.Helper()
	ls := Parse(line).Links
	if len(ls) != 1 {
		t.Fatalf("Parse(%q) links = %#v", line, ls)
	}
	return ls[0]
}

func TestResolve(t *testing.T) {
	const (
		dcRes   = "Resources/Docker Compose.md"
		dcArch  = "Archive/Docker Compose.md"
		plan    = "Projects/Plan.md"
		planOld = "Archive/Projects/Plan.md"
		backup  = "Resources/Backup Plan.md"
	)
	tests := []struct {
		link       string
		candidates []string
		want       []string
	}{
		{"[[Docker Compose]]", []string{dcRes, dcArch}, []string{dcArch, dcRes}},
		{"[[Docker Compose]]", []string{dcRes}, []string{dcRes}},
		{"[[Projects/Plan#Goals|the plan]]", []string{planOld, plan}, []string{plan}},
		{"[[Projects/Plan]]", []string{planOld}, []string{planOld}},
		{"[[projects/plan.MD]]", []string{plan, planOld}, []string{plan}},
		{"[backup](../Resources/Backup%20Plan.md)", []string{backup}, []string{backup}},
		{"[p](Plan)", []string{plan, planOld}, []string{planOld, plan}},
		{"[x](../../x.md)", []string{"x.md"}, nil},
		{"![[diagram.png]]", nil, nil},
		{"[p](/Projects/Plan.md)", []string{plan, planOld}, []string{plan}},
		{"[p](./Docker%20Compose.md)", []string{dcRes, dcArch}, []string{dcRes}},
		{"[[Docker Compose]]", []string{backup}, nil},
	}
	for _, tt := range tests {
		got := Resolve(linkIn(t, tt.link), "Resources/Garage.md", tt.candidates)
		if len(got) != 0 || len(tt.want) != 0 {
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("Resolve(%s, %q) = %q, want %q", tt.link, tt.candidates, got, tt.want)
			}
		}
	}
}

func TestParseMasking(t *testing.T) {
	tests := []struct {
		name, content string
		tags          []string
	}{
		{"tilde fence", "~~~\n#a\n~~~\n#b", []string{"b"}},
		{"unclosed fence", "#a\n```\n#b\n#c", []string{"a"}},
		{"shorter close", "````\n```\n#a\n````\n#b", []string{"b"}},
		{"double backticks", "``a `#x` b`` #y", []string{"y"}},
		{"unmatched backtick", "` #a", []string{"a"}},
		{"multi-line comment", "%%\n#a\n%% #b", []string{"b"}},
		{"unclosed comment", "#a %% #b\n#c", []string{"a"}},
		{"percent in span", "`%%` #a\n#b", []string{"a", "b"}},
		{"fence in comment", "%%\n```\n%%\n#a", []string{"a"}},
		{"backtick in comment", "%% ` %% #a `", []string{"a"}},
		{"after fence", "```\n```\n#a", []string{"a"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := Parse(tt.content).Tags; !reflect.DeepEqual(got, tt.tags) {
				t.Errorf("tags = %q, want %q", got, tt.tags)
			}
		})
	}
	m := Parse("```\n# h\n[[a]]\n- [ ] t\n```\n`[[b]]` %%[[c]]%%")
	if len(m.Headings)+len(m.Links)+len(m.Tasks) != 0 {
		t.Errorf("masked: %#v", m)
	}
}

func TestParseHeadings(t *testing.T) {
	m := Parse("#tag\n   ### Deep ##\n    # x\n####### no\n%% # hidden %%\n# C#\n#\n# ##\n##\tTab\n# Title #tag")
	want := []Heading{{3, "Deep", 2}, {1, "C#", 6}, {2, "Tab", 9}, {1, "Title #tag", 10}}
	if !reflect.DeepEqual(m.Headings, want) {
		t.Errorf("headings = %#v", m.Headings)
	}
	if !reflect.DeepEqual(m.Tags, []string{"tag"}) {
		t.Errorf("tags = %q", m.Tags)
	}
}

func TestParseLinks(t *testing.T) {
	m := Parse(`[[A\|b]] [[#Local]] [a](https://x.y/#t) [a](mailto:x) [a](//host/x) [a](#h)` + "\n" +
		`[a](<My Note.md> "title") [a](Note.md "t") [a](%zz.md) [](E.md) [a](no-close` + "\n" +
		`[m](M.md) [[W]] ![i](I.md#s) [[/P # h | d ]]`)
	want := []Link{
		{Raw: `[[A\|b]]`, Kind: "wikilink", Target: "A", Display: "b", Line: 1, NameKey: "a.md"},
		{Raw: "[a](<My Note.md> \"title\")", Kind: "markdown", Target: "My Note.md", Display: "a", Line: 2, NameKey: "my note.md"},
		{Raw: `[a](Note.md "t")`, Kind: "markdown", Target: "Note.md", Display: "a", Line: 2, NameKey: "note.md"},
		{Raw: "[a](%zz.md)", Kind: "markdown", Target: "%zz.md", Display: "a", Line: 2, NameKey: "%zz.md"},
		{Raw: "[](E.md)", Kind: "markdown", Target: "E.md", Line: 2, NameKey: "e.md"},
		{Raw: "[m](M.md)", Kind: "markdown", Target: "M.md", Display: "m", Line: 3, NameKey: "m.md"},
		{Raw: "[[W]]", Kind: "wikilink", Target: "W", Line: 3, NameKey: "w.md"},
		{Raw: "![i](I.md#s)", Kind: "markdown", Embed: true, Target: "I.md", Subpath: "s", Display: "i", Line: 3, NameKey: "i.md"},
		{Raw: "[[/P # h | d ]]", Kind: "wikilink", Target: "P", Subpath: "h", Display: "d", Line: 3, NameKey: "p.md"},
	}
	if !reflect.DeepEqual(m.Links, want) {
		t.Errorf("links:\n got  %#v\n want %#v", m.Links, want)
	}
}

func TestParseTasks(t *testing.T) {
	m := Parse("# H\n* [ ] a\n1. [x] b\n2) [X] c\n- [ ]\n-[ ] no\n+ [?]x\n```\n- [ ] fenced\n```\n  + [-] d ")
	want := []Task{
		{2, " ", false, "a", "H"},
		{3, "x", true, "b", "H"},
		{4, "X", true, "c", "H"},
		{5, " ", false, "", "H"},
		{11, "-", false, "d", "H"},
	}
	if !reflect.DeepEqual(m.Tasks, want) {
		t.Errorf("tasks = %#v", m.Tasks)
	}
	if got := Parse("- [ ] first").Tasks; len(got) != 1 || got[0].Heading != "" {
		t.Errorf("no heading: %#v", got)
	}
}

func TestParseLimits(t *testing.T) {
	m := Parse(strings.Repeat("# h\n", MaxItems+1))
	if len(m.Headings) != MaxItems || m.Headings[MaxItems-1].Line != MaxItems {
		t.Errorf("headings = %d", len(m.Headings))
	}
	m = Parse(strings.Repeat("[[a]] - x\n", MaxItems+1))
	if len(m.Links) != MaxItems {
		t.Errorf("links = %d", len(m.Links))
	}
}

func TestParseCRLF(t *testing.T) {
	lf := "---\ntags: [a]\n---\n# One\ntext [[L]]\n## Two #b\n- [ ] t\n"
	a, b := Parse(lf), Parse(strings.ReplaceAll(lf, "\n", "\r\n"))
	if !reflect.DeepEqual(a, b) {
		t.Errorf("LF  %#v\nCRLF %#v", a, b)
	}
	if len(a.Headings) != 2 || a.Headings[1].Line != 6 || a.Headings[1].Text != "Two #b" {
		t.Errorf("headings = %#v", a.Headings)
	}
}
