package mcpserver

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"

	"github.com/bart-sysf/vault-gate-mcp/internal/index"
	"github.com/bart-sysf/vault-gate-mcp/internal/markdown"
)

const (
	maxMetadataItems = 1000 // headings, links, backlinks and tags per call
	maxTagFilters    = 10
	defaultTaskLimit = 100
	maxTaskLimit     = 500
)

// normalizeTags validates and normalizes the search tag filter.
func normalizeTags(in []string) ([]string, *ToolError) {
	if len(in) > maxTagFilters {
		return nil, errTooManyTags
	}
	out := make([]string, 0, len(in))
	for _, t := range in {
		tag, ok := markdown.NormalizeTag(t)
		if !ok {
			return nil, errInvalidTag
		}
		out = append(out, tag)
	}
	return out, nil
}

// readable returns the paths with name key nameKey that the client can read,
// cached per call. Notes the client can't read never take part in link
// resolution.
func (s *server) readable(ctx context.Context, c *call, cache map[string][]string, nameKey string) ([]string, *ToolError) {
	if paths, ok := cache[nameKey]; ok {
		return paths, nil
	}
	all, err := s.d.Index.PathsByName(ctx, nameKey)
	if err != nil {
		return nil, c.internal(err)
	}
	paths := slices.DeleteFunc(all, func(p string) bool { return !s.p.CanRead(p) })
	cache[nameKey] = paths
	return paths, nil
}

// noteFound maps a missing row to NOT_FOUND; the note may vanish between the
// lookup and the read.
func noteFound(c *call, err error) *ToolError {
	if errors.Is(err, index.ErrNotFound) {
		return errNotFound
	}
	return c.internal(err)
}

func (s *server) getNoteMetadata(ctx context.Context, c *call, in NotePathIn) (NoteMetadataOut, *ToolError) {
	c.with("path", logPath(in.Path))
	n, terr := s.lookup(ctx, c, in.Path)
	if terr != nil {
		return NoteMetadataOut{}, terr
	}
	m, err := s.d.Index.NoteMeta(ctx, n.Path)
	if err != nil {
		return NoteMetadataOut{}, noteFound(c, err)
	}
	out := NoteMetadataOut{
		Path: n.Path, Title: n.Title, Revision: n.ContentHash, Frontmatter: map[string]any{},
		FrontmatterError: m.FrontmatterError, Aliases: m.Aliases, Tags: m.Tags,
	}
	if m.FrontmatterJSON != "" {
		dec := json.NewDecoder(bytes.NewReader([]byte(m.FrontmatterJSON)))
		dec.UseNumber()
		if err := dec.Decode(&out.Frontmatter); err != nil {
			return NoteMetadataOut{}, c.internal(err)
		}
	}
	if out.Stale, terr = s.staleNow(ctx, c); terr != nil {
		return NoteMetadataOut{}, terr
	}
	return out, nil
}

func (s *server) getNoteOutline(ctx context.Context, c *call, in NotePathIn) (NoteOutlineOut, *ToolError) {
	c.with("path", logPath(in.Path))
	n, terr := s.lookup(ctx, c, in.Path)
	if terr != nil {
		return NoteOutlineOut{}, terr
	}
	hs, err := s.d.Index.Headings(ctx, n.Path)
	if err != nil {
		return NoteOutlineOut{}, c.internal(err)
	}
	out := NoteOutlineOut{Headings: []OutlineHeading{}}
	if len(hs) > maxMetadataItems {
		hs, out.Truncated = hs[:maxMetadataItems], true
	}
	for _, h := range hs {
		out.Headings = append(out.Headings, OutlineHeading{Level: h.Level, Text: h.Text, Line: h.Line})
	}
	if out.Stale, terr = s.staleNow(ctx, c); terr != nil {
		return NoteOutlineOut{}, terr
	}
	return out, nil
}

func (s *server) getOutgoingLinks(ctx context.Context, c *call, in NotePathIn) (OutgoingLinksOut, *ToolError) {
	c.with("path", logPath(in.Path))
	n, terr := s.lookup(ctx, c, in.Path)
	if terr != nil {
		return OutgoingLinksOut{}, terr
	}
	links, err := s.d.Index.Links(ctx, n.Path)
	if err != nil {
		return OutgoingLinksOut{}, c.internal(err)
	}
	out := OutgoingLinksOut{Links: []OutgoingLink{}}
	if len(links) > maxMetadataItems {
		links, out.Truncated = links[:maxMetadataItems], true
	}
	cache := map[string][]string{}
	for _, l := range links {
		candidates, terr := s.readable(ctx, c, cache, l.NameKey)
		if terr != nil {
			return OutgoingLinksOut{}, terr
		}
		ol := OutgoingLink{Raw: l.Raw, Kind: l.Kind, Embed: l.Embed, Target: l.Target, Subpath: l.Subpath,
			Display: l.Display, Line: l.Line}
		switch matches := markdown.Resolve(l, n.Path, candidates); len(matches) {
		case 0:
			ol.Status = "unresolved"
		case 1:
			ol.Status, ol.Path = "resolved", matches[0]
		default:
			ol.Status, ol.Candidates = "ambiguous", matches
		}
		out.Links = append(out.Links, ol)
	}
	if out.Stale, terr = s.staleNow(ctx, c); terr != nil {
		return OutgoingLinksOut{}, terr
	}
	return out, nil
}

func (s *server) getBacklinks(ctx context.Context, c *call, in NotePathIn) (BacklinksOut, *ToolError) {
	c.with("path", logPath(in.Path))
	n, terr := s.lookup(ctx, c, in.Path)
	if terr != nil {
		return BacklinksOut{}, terr
	}
	out := BacklinksOut{Backlinks: []Backlink{}}
	cache := map[string][]string{}
	err := s.d.Index.EachLinkByName(ctx, index.NameKey(n.Path), func(l index.SourceLink) bool {
		if !s.p.CanRead(l.Source) {
			return true
		}
		var candidates []string
		if candidates, terr = s.readable(ctx, c, cache, l.NameKey); terr != nil {
			return false
		}
		matches := markdown.Resolve(l.Link, l.Source, candidates)
		if !slices.Contains(matches, n.Path) {
			return true
		}
		if len(out.Backlinks) == maxMetadataItems {
			out.Truncated = true
			return false
		}
		out.Backlinks = append(out.Backlinks, Backlink{SourcePath: l.Source, SourceTitle: l.SourceTitle, Line: l.Line,
			Raw: l.Raw, Kind: l.Kind, Embed: l.Embed, Ambiguous: len(matches) > 1})
		return true
	})
	if terr != nil {
		return BacklinksOut{}, terr
	}
	if err != nil {
		return BacklinksOut{}, c.internal(err)
	}
	if out.Stale, terr = s.staleNow(ctx, c); terr != nil {
		return BacklinksOut{}, terr
	}
	return out, nil
}

func (s *server) listTags(ctx context.Context, c *call, in ListTagsIn) (ListTagsOut, *ToolError) {
	prefix := ""
	if in.Prefix != "" {
		var ok bool
		if prefix, ok = markdown.NormalizeTag(in.Prefix); !ok {
			return ListTagsOut{}, errInvalidTag
		}
	}
	out := ListTagsOut{Tags: []TagCount{}}
	err := s.d.Index.EachTag(ctx, prefix, func(tag, p string) bool {
		if !s.p.CanRead(p) {
			return true
		}
		if k := len(out.Tags); k > 0 && out.Tags[k-1].Tag == tag {
			out.Tags[k-1].NoteCount++
			return true
		}
		if len(out.Tags) == maxMetadataItems {
			out.Truncated = true
			return false
		}
		out.Tags = append(out.Tags, TagCount{Tag: tag, NoteCount: 1})
		return true
	})
	if err != nil {
		return ListTagsOut{}, c.internal(err)
	}
	var terr *ToolError
	if out.Stale, terr = s.staleNow(ctx, c); terr != nil {
		return ListTagsOut{}, terr
	}
	return out, nil
}

// encodeTaskCursor encodes the position of a task as base64url of
// "<line>:<path>".
func encodeTaskCursor(p string, line int) string {
	return base64.RawURLEncoding.EncodeToString([]byte(strconv.Itoa(line) + ":" + p))
}

func decodeTaskCursor(cur string) (string, int, *ToolError) {
	b, err := base64.RawURLEncoding.DecodeString(cur)
	if err != nil {
		return "", 0, errInvalidCursor
	}
	num, p, ok := strings.Cut(string(b), ":")
	line, err := strconv.Atoi(num)
	if !ok || err != nil || line < 1 || strings.TrimLeft(num, "0123456789") != "" || checkNotePath(p) != nil {
		return "", 0, errInvalidCursor
	}
	return p, line, nil
}

func (s *server) listTasks(ctx context.Context, c *call, in ListTasksIn) (ListTasksOut, *ToolError) {
	if in.Path != "" {
		c.with("path", logPath(in.Path))
	}
	f := index.TaskFilter{Status: in.Status, Path: in.Path, Folder: in.Folder}
	switch in.Status {
	case "":
		f.Status = "open"
	case "open", "done", "all":
	default:
		return ListTasksOut{}, errTaskStatus
	}
	if in.Path != "" && in.Folder != "" {
		return ListTasksOut{}, errPathAndFolder
	}
	if in.Path != "" {
		if _, terr := s.lookup(ctx, c, in.Path); terr != nil {
			return ListTasksOut{}, terr
		}
	} else if terr := checkFolder(in.Folder); terr != nil {
		return ListTasksOut{}, terr
	}
	limit, terr := limitOf(in.Limit, defaultTaskLimit, maxTaskLimit)
	if terr != nil {
		return ListTasksOut{}, terr
	}
	if in.Cursor != "" {
		if f.AfterPath, f.AfterLine, terr = decodeTaskCursor(in.Cursor); terr != nil {
			return ListTasksOut{}, terr
		}
	}
	out := ListTasksOut{Tasks: []TaskItem{}}
	more := false
	err := s.d.Index.EachTask(ctx, f, func(r index.TaskRow) bool {
		if !s.p.CanRead(r.Path) {
			return true
		}
		if len(out.Tasks) == limit {
			more = true
			return false
		}
		out.Tasks = append(out.Tasks, TaskItem{Path: r.Path, Line: r.Line, Status: r.Status, Done: r.Done, Text: r.Text, Heading: r.Heading})
		return true
	})
	if err != nil {
		return ListTasksOut{}, c.internal(err)
	}
	if more {
		last := out.Tasks[len(out.Tasks)-1]
		out.NextCursor = encodeTaskCursor(last.Path, last.Line)
	}
	if out.Stale, terr = s.staleNow(ctx, c); terr != nil {
		return ListTasksOut{}, terr
	}
	return out, nil
}
