// Package markdown extracts Obsidian metadata from a note: frontmatter,
// aliases, tags, headings, links and tasks. It is a line-based heuristic, not
// a full CommonMark parser, and it never fails: what it can't parse becomes
// no metadata.
package markdown

import (
	"bytes"
	"net/url"
	"path"
	"regexp"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
)

// MaxItems is the most headings, links, tasks, tags and aliases each that Parse
// keeps.
const MaxItems = 10000

// MaxLineBytes is the longest line below the frontmatter that Parse reads. A
// longer line gives no metadata.
const MaxLineBytes = 64 << 10

// Meta is the metadata of one note.
type Meta struct {
	Frontmatter      map[string]any // nil only when HasFrontmatter is false; empty on any error
	HasFrontmatter   bool
	FrontmatterError string // "" or one of the frontmatter error messages
	Aliases          []string
	Tags             []string // lowercased, sorted, distinct
	Headings         []Heading
	Links            []Link
	Tasks            []Task
}

// Heading is an ATX heading. Line is 1-based and counts from the first line
// of the file.
type Heading struct {
	Level int
	Text  string
	Line  int
}

// Link is a wikilink, embed or Markdown link.
type Link struct {
	Raw, Kind, Target, Subpath, Display string // Kind: "wikilink" or "markdown"
	Embed                               bool
	Line                                int
	NameKey                             string // see NameKey
}

// Task is a Markdown task checkbox.
type Task struct {
	Line    int
	Status  string
	Done    bool
	Text    string
	Heading string // text of the nearest preceding heading, "" if none
}

// Parse extracts the metadata of content. It never fails.
func Parse(content string) Meta {
	var m Meta
	lines := strings.Split(strings.TrimPrefix(content, "\ufeff"), "\n")
	for i, l := range lines {
		lines[i] = strings.TrimSuffix(l, "\r")
	}
	tags := map[string]bool{}
	start := 0
	if len(lines) > 0 && isDelimiter(lines[0]) {
		for j := 1; j < len(lines); j++ {
			if isDelimiter(lines[j]) {
				parseFrontmatter(&m, strings.Join(lines[1:j], "\n"), tags)
				start = j + 1
				break
			}
		}
	}
	var mk masker
	heading := ""
	for i := start; i < len(lines); i++ {
		line, lineNo := lines[i], i+1
		if len(line) > MaxLineBytes {
			continue
		}
		masked := mk.mask(line)
		if strings.TrimSpace(masked) == "" {
			continue
		}
		if level, text, ok := atxHeading(line, masked); ok {
			heading = text
			if len(m.Headings) < MaxItems {
				m.Headings = append(m.Headings, Heading{Level: level, Text: text, Line: lineNo})
			}
		}
		if t, ok := task(line, masked); ok && len(m.Tasks) < MaxItems {
			t.Line, t.Heading = lineNo, heading
			m.Tasks = append(m.Tasks, t)
		}
		var links []positioned
		// The links are blanked in place, so that a line is copied only once.
		rest := []byte(masked)
		links = wikilinks(line, rest, links)
		links = markdownLinks(line, rest, links)
		sort.SliceStable(links, func(a, b int) bool { return links[a].start < links[b].start })
		for _, l := range links {
			if len(m.Links) == MaxItems {
				break
			}
			l.Line = lineNo
			l.NameKey = NameKey(l.Target)
			m.Links = append(m.Links, l.Link)
		}
		bodyTags(line, string(rest), tags)
	}
	if len(tags) > 0 {
		m.Tags = make([]string, 0, len(tags))
		for t := range tags {
			m.Tags = append(m.Tags, t)
		}
		sort.Strings(m.Tags)
	}
	return m
}

// masker blanks code fences, inline code spans and %% comments line by line.
type masker struct {
	inComment bool
	fenceChar byte // 0 outside a fence
	fenceLen  int
}

// fence returns the fence character and run length of a fence line: at most
// 3 leading spaces, then 3 or more backticks or tildes.
func fence(line string) (byte, int, string) {
	rest := strings.TrimLeft(line, " ")
	if len(line)-len(rest) > 3 || rest == "" || (rest[0] != '`' && rest[0] != '~') {
		return 0, 0, ""
	}
	n := 0
	for n < len(rest) && rest[n] == rest[0] {
		n++
	}
	if n < 3 {
		return 0, 0, ""
	}
	return rest[0], n, rest[n:]
}

// mask returns line with the masked bytes replaced by spaces. Byte offsets
// stay unchanged.
func (mk *masker) mask(line string) string {
	b := []byte(line)
	blank := func(from, to int) {
		for k := from; k < to; k++ {
			b[k] = ' '
		}
	}
	i := 0
	if mk.inComment {
		end := strings.Index(line, "%%")
		if end < 0 {
			return strings.Repeat(" ", len(line))
		}
		blank(0, end+2)
		mk.inComment = false
		i = end + 2
	} else if mk.fenceChar != 0 {
		if c, n, rest := fence(line); c == mk.fenceChar && n >= mk.fenceLen && strings.TrimSpace(rest) == "" {
			mk.fenceChar = 0
		}
		return strings.Repeat(" ", len(line))
	} else if c, n, _ := fence(line); c != 0 {
		mk.fenceChar, mk.fenceLen = c, n
		return strings.Repeat(" ", len(line))
	}
	for i < len(line) {
		switch {
		case line[i] == '`':
			n := run(line, i, '`')
			if end := closingRun(line, i+n, n); end >= 0 {
				blank(i, end)
				i = end
			} else {
				i += n
			}
		case strings.HasPrefix(line[i:], "%%"):
			end := strings.Index(line[i+2:], "%%")
			if end < 0 {
				blank(i, len(line))
				mk.inComment = true
				return string(b)
			}
			blank(i, i+2+end+2)
			i += 2 + end + 2
		default:
			i++
		}
	}
	return string(b)
}

func run(s string, i int, c byte) int {
	n := 0
	for i+n < len(s) && s[i+n] == c {
		n++
	}
	return n
}

// closingRun returns the end offset of the next run of exactly n backticks at
// or after from, or -1.
func closingRun(s string, from, n int) int {
	for i := from; i < len(s); {
		if s[i] != '`' {
			i++
			continue
		}
		k := run(s, i, '`')
		if k == n {
			return i + k
		}
		i += k
	}
	return -1
}

// atxHeading detects an ATX heading on the masked line and takes its text
// from the original line.
func atxHeading(line, masked string) (int, string, bool) {
	rest := strings.TrimLeft(masked, " ")
	indent := len(masked) - len(rest)
	if indent > 3 {
		return 0, "", false
	}
	level := run(rest, 0, '#')
	if level < 1 || level > 6 || (level < len(rest) && rest[level] != ' ' && rest[level] != '\t') {
		return 0, "", false
	}
	text := strings.TrimSpace(line[indent+level:])
	if t := strings.TrimRight(text, "#"); t != text && (t == "" || strings.HasSuffix(t, " ") || strings.HasSuffix(t, "\t")) {
		text = strings.TrimSpace(t)
	}
	return level, text, text != ""
}

var taskRE = regexp.MustCompile(`^\s*(?:[-*+]|[0-9]+[.)])\s+\[([^\]])\](?:\s|$)`)

// task detects a task checkbox on the masked line and takes its status and
// text from the original line.
func task(line, masked string) (Task, bool) {
	loc := taskRE.FindStringSubmatchIndex(masked)
	if loc == nil {
		return Task{}, false
	}
	status := line[loc[2]:loc[3]]
	return Task{
		Status: status,
		Done:   status == "x" || status == "X",
		Text:   strings.TrimSpace(line[loc[3]+1:]),
	}, true
}

type positioned struct {
	Link
	start int
}

// blank replaces b by spaces.
func blank(b []byte) {
	for i := range b {
		b[i] = ' '
	}
}

var wikilinkRE = regexp.MustCompile(`!?\[\[([^\[\]]*)\]\]`)

// wikilinks finds [[...]] and ![[...]] on the masked line and blanks them.
func wikilinks(line string, masked []byte, out []positioned) []positioned {
	for _, loc := range wikilinkRE.FindAllSubmatchIndex(masked, -1) {
		blank(masked[loc[0]:loc[1]])
		inner := line[loc[2]:loc[3]]
		targetPart, display, _ := strings.Cut(inner, "|")
		targetPart = strings.TrimSuffix(targetPart, "\\")
		target, subpath, _ := strings.Cut(targetPart, "#")
		target = strings.TrimPrefix(strings.TrimSpace(target), "/")
		if target == "" {
			continue
		}
		raw := line[loc[0]:loc[1]]
		out = append(out, positioned{Link{
			Raw: raw, Kind: "wikilink", Embed: raw[0] == '!', Target: target,
			Subpath: strings.TrimSpace(subpath), Display: strings.TrimSpace(display),
		}, loc[0]})
	}
	return out
}

var (
	mdLinkRE = regexp.MustCompile(`!?\[([^\[\]]*)\]\(`)
	schemeRE = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9+.-]*:`)
)

// markdownLinks finds [text](dest) and ![text](dest) on the masked line and
// blanks them.
func markdownLinks(line string, masked []byte, out []positioned) []positioned {
	for pos := 0; pos < len(masked); {
		loc := mdLinkRE.FindSubmatchIndex(masked[pos:])
		if loc == nil {
			break
		}
		for k := range loc {
			loc[k] += pos
		}
		close := bytes.IndexByte(masked[loc[1]:], ')')
		if close < 0 {
			break // no later link on this line can have one either
		}
		end := loc[1] + close + 1
		raw, text, dest := line[loc[0]:end], line[loc[2]:loc[3]], strings.TrimSpace(line[loc[1]:end-1])
		blank(masked[loc[0]:end])
		pos = end
		if strings.HasPrefix(dest, "<") && strings.Contains(dest, ">") {
			dest = dest[1:strings.IndexByte(dest, '>')]
		} else if i := strings.IndexFunc(dest, unicode.IsSpace); i >= 0 {
			dest = dest[:i]
		}
		if dest == "" || strings.HasPrefix(dest, "#") || strings.HasPrefix(dest, "//") || schemeRE.MatchString(dest) {
			continue
		}
		target, subpath, _ := strings.Cut(dest, "#")
		if t, err := url.PathUnescape(target); err == nil {
			target = t
		}
		if target == "" {
			continue
		}
		out = append(out, positioned{Link{
			Raw: raw, Kind: "markdown", Embed: raw[0] == '!', Target: target, Subpath: subpath, Display: text,
		}, loc[0]})
	}
	return out
}

// addTag adds tag while the note has fewer than MaxItems tags.
func addTag(tags map[string]bool, tag string) {
	if len(tags) < MaxItems {
		tags[tag] = true
	}
}

func tagRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsNumber(r) || unicode.IsMark(r) || unicode.Is(unicode.So, r) ||
		r == '_' || r == '-' || r == '/'
}

// bodyTags adds the tags of the masked line: "#" at the start of the line or
// after whitespace, followed by the longest run of tag runes.
func bodyTags(line, masked string, tags map[string]bool) {
	for i := 0; i < len(masked); i++ {
		if masked[i] != '#' {
			continue
		}
		if i > 0 {
			if r, _ := utf8.DecodeLastRuneInString(line[:i]); !unicode.IsSpace(r) {
				continue
			}
		}
		j := i + 1
		for j < len(masked) {
			r, size := utf8.DecodeRuneInString(masked[j:])
			if !tagRune(r) {
				break
			}
			j += size
		}
		if tag, ok := NormalizeTag(strings.TrimRight(masked[i+1:j], "/")); ok {
			addTag(tags, tag)
		}
		i = j - 1
	}
}

// NormalizeTag strips one leading "#" from s and returns it lowercased, or
// false when it isn't a valid tag: letters, numbers, marks, symbols, "_",
// "-" and "/", with at least one letter, mark or symbol, and no leading,
// trailing or doubled "/".
func NormalizeTag(s string) (string, bool) {
	s = strings.TrimPrefix(s, "#")
	if s == "" || strings.HasPrefix(s, "/") || strings.HasSuffix(s, "/") || strings.Contains(s, "//") {
		return "", false
	}
	named := false
	for _, r := range s {
		if !tagRune(r) {
			return "", false
		}
		if unicode.IsLetter(r) || unicode.IsMark(r) || unicode.Is(unicode.So, r) {
			named = true
		}
	}
	if !named {
		return "", false
	}
	return strings.ToLower(s), true
}

// NameKey returns the last "/"-segment of target, lowercased, with ".md"
// appended unless it already ends in ".md".
func NameKey(target string) string {
	return withMD(strings.ToLower(target[strings.LastIndexByte(target, '/')+1:]))
}

// withMD appends ".md" to p unless it ends in ".md", ignoring case.
func withMD(p string) string {
	if strings.HasSuffix(strings.ToLower(p), ".md") {
		return p
	}
	return p + ".md"
}

// Resolve returns the candidates that link l in note source points to,
// sorted by byte order. candidates are the paths of the notes the caller can
// read; only those whose base name matches the link's name key count. Zero
// matches means unresolved, two or more ambiguous.
func Resolve(l Link, source string, candidates []string) []string {
	key := NameKey(l.Target)
	var named []string
	for _, c := range candidates {
		if strings.ToLower(path.Base(c)) == key {
			named = append(named, c)
		}
	}
	if len(named) == 0 {
		return nil
	}
	target := l.Target
	if l.Kind == "markdown" {
		var r string
		if strings.HasPrefix(target, "/") {
			r = path.Clean(strings.TrimLeft(target, "/"))
		} else {
			r = path.Clean(path.Join(path.Dir(source), target))
		}
		r = strings.ToLower(withMD(r))
		if r != ".." && !strings.HasPrefix(r, "../") {
			for _, c := range named {
				if strings.ToLower(c) == r {
					return []string{c}
				}
			}
		}
		for {
			t := strings.TrimPrefix(strings.TrimPrefix(target, "/"), "./")
			if t == target {
				break
			}
			target = t
		}
		for _, seg := range strings.Split(target, "/") {
			if seg == ".." {
				return nil
			}
		}
	}
	return wikiMatches(target, named)
}

// wikiMatches applies the wikilink rule: a bare name matches every
// candidate; a path matches exactly, or else as a path suffix.
func wikiMatches(target string, named []string) []string {
	t := strings.ToLower(withMD(target))
	var out []string
	if !strings.Contains(t, "/") {
		out = append(out, named...)
	} else {
		for _, c := range named {
			if strings.ToLower(c) == t {
				out = append(out, c)
			}
		}
		if len(out) == 0 {
			for _, c := range named {
				if strings.HasSuffix(strings.ToLower(c), "/"+t) {
					out = append(out, c)
				}
			}
		}
	}
	sort.Strings(out)
	return out
}
