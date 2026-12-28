package markdown

import (
	"fmt"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func TestLineLength(t *testing.T) {
	line := func(start string, n int) string { return start + strings.Repeat("x", n-len(start)) }
	m := Parse(line("# h [[a]] ", MaxLineBytes) + "\n")
	if len(m.Headings) != 1 || len(m.Links) != 1 {
		t.Errorf("line of %d bytes: %d headings, %d links", MaxLineBytes, len(m.Headings), len(m.Links))
	}
	for _, start := range []string{"# h [[a]] #t ", "- [ ] task ", "``` ", "%% "} {
		m = Parse(line(start, MaxLineBytes+1) + "\n# after [[b]] #u\n- [ ] t\n")
		if len(m.Headings) != 1 || len(m.Links) != 1 || len(m.Tasks) != 1 || !slices.Equal(m.Tags, []string{"u"}) {
			t.Errorf("%q: %d headings, %d links, %d tasks, tags %q", start, len(m.Headings), len(m.Links), len(m.Tasks), m.Tags)
		}
	}
}

func TestTagAndAliasMaximum(t *testing.T) {
	numbered := func(format, sep string, n int) string {
		items := make([]string, n)
		for i := range items {
			items[i] = fmt.Sprintf(format, i)
		}
		return strings.Join(items, sep)
	}
	for name, content := range map[string]string{
		"body":        numbered("#t%d", "\n", MaxItems+1),
		"frontmatter": "---\ntags: " + numbered("t%d", " ", MaxItems+1) + "\n---\n",
		"both":        "---\ntags: " + numbered("t%d", " ", MaxItems) + "\n---\n#other\n",
	} {
		if m := Parse(content); len(m.Tags) != MaxItems || slices.Contains(m.Tags, "other") {
			t.Errorf("%s: %d tags", name, len(m.Tags))
		}
	}
	if m := Parse("---\naliases: \"" + numbered("a%d", ",", MaxItems+1) + "\"\n---\n"); len(m.Aliases) != MaxItems {
		t.Errorf("%d aliases", len(m.Aliases))
	}
	for _, key := range []string{"tags", "aliases"} {
		kept := Parse("---\n" + key + ": [" + numbered("a%d", ",", 9997) + "]\n---\n")
		if kept.FrontmatterError != "" || len(kept.Tags)+len(kept.Aliases) != 9997 {
			t.Errorf("%s: list of 9997: %q", key, kept.FrontmatterError)
		}
		if m := Parse("---\n" + key + ": [" + numbered("a%d", ",", 9998) + "]\n---\n"); m.FrontmatterError != errTooComplex {
			t.Errorf("%s: list of 9998: %q", key, m.FrontmatterError)
		}
	}
}

func TestFrontmatterSize(t *testing.T) {
	block := func(n int) string { return "---\nx: " + strings.Repeat("y", n-3) + "\n---\n" }
	if m := Parse(block(maxFrontmatterBytes)); m.FrontmatterError != "" {
		t.Errorf("%d bytes: %q", maxFrontmatterBytes, m.FrontmatterError)
	}
	m := Parse(block(maxFrontmatterBytes+1) + "#t [[a]]\n")
	if m.FrontmatterError != errTooComplex || len(m.Frontmatter) != 0 || len(m.Tags) != 1 || len(m.Links) != 1 {
		t.Errorf("one byte above: %q, %d tags, %d links", m.FrontmatterError, len(m.Tags), len(m.Links))
	}

	refs := func(n int) string {
		return "---\nx: &x " + strings.Repeat("y", 1024) + "\ny: [" + strings.TrimSuffix(strings.Repeat("*x,", n), ",") +
			"]\ntags: [f]\naliases: [g]\n---\n#t [[a]]\n"
	}
	// tags and aliases add a few bytes to the expanded size.
	if m := Parse(refs(254)); m.FrontmatterError != "" || len(m.Tags) != 2 {
		t.Errorf("254 references: %q", m.FrontmatterError)
	}
	m = Parse(refs(255))
	if m.FrontmatterError != errTooComplex || len(m.Aliases) != 0 || !slices.Equal(m.Tags, []string{"t"}) || len(m.Links) != 1 {
		t.Errorf("255 references: %q, aliases %q, tags %q", m.FrontmatterError, m.Aliases, m.Tags)
	}
}

func TestLinksOnOneLine(t *testing.T) {
	m := Parse("[[a]] [b](c.md) #x ![[d]] ![e](f.md) #y [g](h.md) [unfinished](i.md #z\n")
	var got []string
	for _, l := range m.Links {
		got = append(got, l.Raw)
	}
	want := []string{"[[a]]", "[b](c.md)", "![[d]]", "![e](f.md)", "[g](h.md)"}
	if !slices.Equal(got, want) || !slices.Equal(m.Tags, []string{"x", "y", "z"}) {
		t.Errorf("links %q, tags %q", got, m.Tags)
	}
}

func TestParseAllocationsStayProportional(t *testing.T) {
	const unit = "[[a]] [b](c) #d "
	line := strings.Repeat(unit, 3840) + "\n"
	for name, tc := range map[string]struct {
		input string
		links int
	}{
		"lines of 60 KiB": {strings.Repeat(line, 18)[:1<<20], MaxItems},
		"one line":        {strings.Repeat(unit, 65536), 0},
	} {
		var before, after runtime.MemStats
		runtime.GC()
		runtime.ReadMemStats(&before)
		m := Parse(tc.input)
		runtime.ReadMemStats(&after)
		if got := after.TotalAlloc - before.TotalAlloc; got >= maxParseAlloc {
			t.Errorf("%s: allocated %d MiB", name, got>>20)
		}
		if len(m.Links) != tc.links {
			t.Errorf("%s: %d links, want %d", name, len(m.Links), tc.links)
		}
	}
}
