package writer

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// maxTitleBytes caps the cleaned title, leaving room for the suffix and
// ".md" within a 255-byte path segment.
const maxTitleBytes = 200

// forbidden are the characters CleanTitle replaces with a space: path
// separators, characters that file systems reject, and characters with a
// meaning in Obsidian links and tags.
const forbidden = `\/:*?"<>|#^[]`

// CleanTitle turns a title into a file-name base. Forbidden and control
// characters become spaces, whitespace runs collapse to one space, leading
// dots and spaces and trailing spaces are trimmed, and the result is cut to
// at most 200 bytes on a rune boundary. An empty result becomes "Untitled".
func CleanTitle(s string) string {
	var b strings.Builder
	for _, r := range s {
		if strings.ContainsRune(forbidden, r) || unicode.IsControl(r) {
			r = ' '
		}
		b.WriteRune(r)
	}
	t := strings.Join(strings.Fields(b.String()), " ")
	t = strings.TrimLeft(t, ". ")
	if len(t) > maxTitleBytes {
		i := maxTitleBytes
		for i > 0 && !utf8.RuneStart(t[i]) {
			i--
		}
		t = t[:i]
	}
	t = strings.TrimRight(t, " ")
	if t == "" {
		return "Untitled"
	}
	return t
}
