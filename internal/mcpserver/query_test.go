package mcpserver

import (
	"strings"
	"testing"
)

func TestBuildQuery(t *testing.T) {
	cases := []struct {
		q, in, want string
	}{
		{`docker compose`, "all", `"docker" "compose"`},
		{`"docker compose" backup`, "all", `"docker compose" "backup"`},
		{`compo*`, "all", `"compo"*`},
		{`café`, "all", `"café"`},
		{`plan`, "title", `{title} : ("plan")`},
		{`NOT secret`, "all", `"NOT" "secret"`},
		{`title:x`, "all", `"title:x"`},
		{``, "all", `INVALID_SEARCH_QUERY: query is empty`},
		{`   `, "all", `INVALID_SEARCH_QUERY: query is empty`},
		{`"unbalanced`, "all", `INVALID_SEARCH_QUERY: unbalanced quote`},
		{`foo"bar`, "all", `INVALID_SEARCH_QUERY: quotes must surround a whole term`},
		{`foo"bar"`, "all", `INVALID_SEARCH_QUERY: quotes must surround a whole term`},
		{`"a"b`, "all", `INVALID_SEARCH_QUERY: quotes must surround a whole term`},
		{`"abc"*`, "all", `INVALID_SEARCH_QUERY: * is only allowed at the end of a word`},
		{strings.Repeat("a", 257), "all", `INVALID_SEARCH_QUERY: query is longer than 256 bytes`},
		{`a b c d e f g h i j k l m n o p q`, "all", `INVALID_SEARCH_QUERY: query has more than 16 terms`},
		{`"unbalanced`, "body", `INVALID_INPUT: in must be all or title`},
		{`a*b`, "all", `INVALID_SEARCH_QUERY: * is only allowed at the end of a word`},
		{`*`, "all", `INVALID_SEARCH_QUERY: * is only allowed at the end of a word`},
		{`- !`, "all", `INVALID_SEARCH_QUERY: each term needs a letter or digit`},
		{`x`, "body", `INVALID_INPUT: in must be all or title`},
		// Beyond the table: defaults and edge cases.
		{`plan`, "", `"plan"`},
		{"  plan\t", "all", `"plan"`},
		{strings.Repeat("a", 256), "all", `"` + strings.Repeat("a", 256) + `"`},
		{`a b c d e f g h i j k l m n o p`, "all", `"a" "b" "c" "d" "e" "f" "g" "h" "i" "j" "k" "l" "m" "n" "o" "p"`},
		{`""`, "all", `INVALID_SEARCH_QUERY: each term needs a letter or digit`},
		{`a**`, "all", `INVALID_SEARCH_QUERY: * is only allowed at the end of a word`},
		{`"a b" "c*"`, "title", `{title} : ("a b" "c*")`},
		{`foo" bar"`, "all", `INVALID_SEARCH_QUERY: quotes must surround a whole term`},
		{`- "unbalanced`, "all", `INVALID_SEARCH_QUERY: unbalanced quote`},
	}
	for _, c := range cases {
		got, terr := BuildQuery(c.q, c.in)
		if terr != nil {
			got = terr.Error()
		}
		if got != c.want {
			t.Errorf("BuildQuery(%q, %q) = %q, want %q", c.q, c.in, got, c.want)
		}
	}
}
