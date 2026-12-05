package mcpserver

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	maxQueryBytes = 256
	maxQueryTerms = 16
)

func queryErr(msg string) *ToolError { return toolErr(CodeInvalidSearchQuery, msg) }

type term struct {
	text   string
	prefix bool
}

// checkIn accepts the search scopes "" (all), "all" and "title".
func checkIn(in string) *ToolError {
	if in != "" && in != "all" && in != "title" {
		return toolErr(CodeInvalidInput, "in must be all or title")
	}
	return nil
}

// BuildQuery compiles the simple search syntax into an FTS5 query: terms
// separated by whitespace, each a bare word (optionally ending in "*" for a
// prefix) or a "quoted phrase", all required. in is "all" (or empty) or
// "title"; "title" limits the match to note titles.
func BuildQuery(q, in string) (string, *ToolError) {
	if terr := checkIn(in); terr != nil {
		return "", terr
	}
	q = strings.TrimSpace(q)
	switch {
	case q == "":
		return "", queryErr("query is empty")
	case len(q) > maxQueryBytes:
		return "", queryErr("query is longer than 256 bytes")
	}
	terms, terr := tokenize(q)
	if terr != nil {
		return "", terr
	}
	for _, t := range terms {
		if !strings.ContainsFunc(t.text, func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }) {
			return "", queryErr("each term needs a letter or digit")
		}
	}
	if len(terms) > maxQueryTerms {
		return "", queryErr("query has more than 16 terms")
	}
	parts := make([]string, len(terms))
	for i, t := range terms {
		parts[i] = `"` + t.text + `"`
		if t.prefix {
			parts[i] += "*"
		}
	}
	out := strings.Join(parts, " ")
	if in == "title" {
		out = "{title} : (" + out + ")"
	}
	return out, nil
}

// tokenize splits q into terms, left to right; the first error wins.
func tokenize(q string) ([]term, *ToolError) {
	var terms []term
	for i := 0; i < len(q); {
		r, size := utf8.DecodeRuneInString(q[i:])
		if unicode.IsSpace(r) {
			i += size
			continue
		}
		if r == '"' {
			end := strings.IndexByte(q[i+1:], '"')
			if end < 0 {
				return nil, queryErr("unbalanced quote")
			}
			text := q[i+1 : i+1+end]
			i += end + 2
			if i < len(q) {
				next, _ := utf8.DecodeRuneInString(q[i:])
				switch {
				case next == '*':
					return nil, queryErr("* is only allowed at the end of a word")
				case !unicode.IsSpace(next):
					return nil, queryErr("quotes must surround a whole term")
				}
			}
			terms = append(terms, term{text: text})
			continue
		}
		start := i
		for i < len(q) {
			r, size := utf8.DecodeRuneInString(q[i:])
			if unicode.IsSpace(r) {
				break
			}
			i += size
		}
		word := q[start:i]
		t := term{text: word}
		for j := 0; j < len(word); j++ {
			switch word[j] {
			case '"':
				return nil, queryErr("quotes must surround a whole term")
			case '*':
				if j == 0 || j != len(word)-1 {
					return nil, queryErr("* is only allowed at the end of a word")
				}
				t = term{text: word[:j], prefix: true}
			}
		}
		terms = append(terms, t)
	}
	return terms, nil
}
