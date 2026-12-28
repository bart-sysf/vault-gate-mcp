package markdown

import (
	"errors"
	"math"
	"strconv"
	"strings"
	"unicode"

	"go.yaml.in/yaml/v4"
)

// Frontmatter error messages. They never contain note text.
const (
	errInvalidYAML = "frontmatter is not valid YAML"
	errNotMapping  = "frontmatter is not a mapping"
	errTooComplex  = "frontmatter is too complex"
)

const (
	maxYAMLNodes      = 10000
	maxYAMLAliasDepth = 32
	// maxFrontmatterBytes bounds the frontmatter, both as written and after
	// every YAML alias is replaced by its value.
	maxFrontmatterBytes = 256 << 10
)

var (
	errDuplicateKey = errors.New(errInvalidYAML)
	errComplex      = errors.New(errTooComplex)
)

// isDelimiter reports whether line is a frontmatter delimiter: "---" with
// optional trailing spaces, tabs and "\r".
func isDelimiter(line string) bool { return strings.TrimRight(line, " \t\r") == "---" }

// parseFrontmatter fills the frontmatter, aliases and frontmatter tags of m
// from the YAML block between the delimiters.
func parseFrontmatter(m *Meta, block string, tags map[string]bool) {
	m.HasFrontmatter = true
	m.Frontmatter = map[string]any{}
	if len(block) > maxFrontmatterBytes {
		m.FrontmatterError = errTooComplex
		return
	}
	if commentOnly(block) {
		return
	}
	var doc yaml.Node
	if err := yaml.Load([]byte(block), &doc); err != nil {
		m.FrontmatterError = errInvalidYAML
		return
	}
	root := &doc
	if root.Kind == yaml.DocumentNode {
		if len(root.Content) == 0 {
			return
		}
		root = root.Content[0]
	}
	if root.Kind != yaml.MappingNode {
		m.FrontmatterError = errNotMapping
		return
	}
	v, err := toJSON(root, 0, &budget{})
	if err != nil {
		m.FrontmatterError = err.Error()
		return
	}
	m.Frontmatter = v.(map[string]any)

	seen := map[string]bool{}
	for _, key := range []string{"aliases", "alias"} {
		for _, a := range listValues(mapValue(root, key), func(s string) []string { return strings.Split(s, ",") }) {
			if a = strings.TrimSpace(a); a != "" && !seen[a] && len(m.Aliases) < MaxItems {
				seen[a] = true
				m.Aliases = append(m.Aliases, a)
			}
		}
	}
	splitTags := func(s string) []string {
		return strings.FieldsFunc(s, func(r rune) bool { return r == ',' || unicode.IsSpace(r) })
	}
	for _, key := range []string{"tags", "tag"} {
		for _, t := range listValues(mapValue(root, key), splitTags) {
			if tag, ok := NormalizeTag(strings.TrimSpace(t)); ok {
				addTag(tags, tag)
			}
		}
	}
}

func commentOnly(block string) bool {
	for _, l := range strings.Split(block, "\n") {
		if l = strings.TrimSpace(l); l != "" && !strings.HasPrefix(l, "#") {
			return false
		}
	}
	return true
}

func deref(n *yaml.Node) *yaml.Node {
	for i := 0; n != nil && n.Kind == yaml.AliasNode && i <= maxYAMLAliasDepth; i++ {
		n = n.Alias
	}
	return n
}

// mapValue returns the value node of key in mapping n, or nil.
func mapValue(n *yaml.Node, key string) *yaml.Node {
	for i := 0; i+1 < len(n.Content); i += 2 {
		if k := n.Content[i]; k.Kind == yaml.ScalarNode && k.Value == key {
			return deref(n.Content[i+1])
		}
	}
	return nil
}

// listValues returns the scalar items of a sequence, or a non-null scalar
// split by split. Nulls and mappings contribute nothing.
func listValues(n *yaml.Node, split func(string) []string) []string {
	if n == nil {
		return nil
	}
	switch n.Kind {
	case yaml.SequenceNode:
		var out []string
		for _, item := range n.Content {
			if item = deref(item); item != nil && item.Kind == yaml.ScalarNode && item.Tag != "!!null" {
				out = append(out, item.Value)
			}
		}
		return out
	case yaml.ScalarNode:
		if n.Tag != "!!null" {
			return split(n.Value)
		}
	}
	return nil
}

// budget counts what toJSON has visited, aliases expanded.
type budget struct{ nodes, bytes int }

// add counts n and reports whether the frontmatter is still within bounds.
func (b *budget) add(n *yaml.Node) bool {
	b.nodes++
	if n.Kind == yaml.ScalarNode {
		b.bytes += len(n.Value)
	}
	return b.nodes <= maxYAMLNodes && b.bytes <= maxFrontmatterBytes
}

// toJSON converts a YAML node to JSON-compatible values. It rejects
// duplicate mapping keys, a frontmatter outside the bounds of budget and alias
// nesting deeper than maxYAMLAliasDepth.
func toJSON(n *yaml.Node, depth int, seen *budget) (any, error) {
	if !seen.add(n) || depth > maxYAMLAliasDepth {
		return nil, errComplex
	}
	switch n.Kind {
	case yaml.MappingNode:
		out := make(map[string]any, len(n.Content)/2)
		for i := 0; i+1 < len(n.Content); i += 2 {
			k := n.Content[i]
			if !seen.add(k) {
				return nil, errComplex
			}
			if k.Kind != yaml.ScalarNode {
				continue
			}
			if _, dup := out[k.Value]; dup {
				return nil, errDuplicateKey
			}
			v, err := toJSON(n.Content[i+1], depth, seen)
			if err != nil {
				return nil, err
			}
			out[k.Value] = v
		}
		return out, nil
	case yaml.SequenceNode:
		out := make([]any, 0, len(n.Content))
		for _, item := range n.Content {
			v, err := toJSON(item, depth, seen)
			if err != nil {
				return nil, err
			}
			out = append(out, v)
		}
		return out, nil
	case yaml.AliasNode:
		if n.Alias == nil {
			return nil, nil
		}
		return toJSON(n.Alias, depth+1, seen)
	case yaml.ScalarNode:
		return scalar(n), nil
	}
	return nil, nil
}

func scalar(n *yaml.Node) any {
	switch n.Tag {
	case "!!null":
		return nil
	case "!!bool":
		if b, err := strconv.ParseBool(n.Value); err == nil {
			return b
		}
	case "!!int":
		if i, err := strconv.ParseInt(n.Value, 0, 64); err == nil {
			return i
		}
	case "!!float":
		if f, err := strconv.ParseFloat(n.Value, 64); err == nil && !math.IsInf(f, 0) && !math.IsNaN(f) {
			return f
		}
	}
	return n.Value
}
