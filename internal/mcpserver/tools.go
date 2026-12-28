package mcpserver

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/bart-sysf/vault-gate-mcp/internal/index"
	"github.com/bart-sysf/vault-gate-mcp/internal/vaultpath"
)

const (
	defaultListLimit   = 100
	maxListLimit       = 1000
	maxFolders         = 1000
	maxReadNotes       = 20
	maxReadNotesBytes  = 4194304
	defaultSearchLimit = 10
	maxSearchLimit     = 50
)

// validPath applies the syntax rules shared by note and folder paths: a
// usable vault path, no leading "/" and no segment starting with ".".
func validPath(p string) bool {
	if strings.HasPrefix(p, "/") || vaultpath.CheckPath(p) != nil {
		return false
	}
	for _, seg := range strings.Split(p, "/") {
		if strings.HasPrefix(seg, ".") {
			return false
		}
	}
	return true
}

// logPath returns p as it may be logged before it was checked: a path that is
// too long is cut to 200 bytes, without half a character.
func logPath(p string) string {
	if len(p) <= vaultpath.MaxPathBytes {
		return p
	}
	return strings.ToValidUTF8(p[:200], "")
}

func checkNotePath(p string) *ToolError {
	if !validPath(p) || !strings.HasSuffix(p, ".md") {
		return errInvalidNotePath
	}
	return nil
}

// checkFolder accepts "" (the vault root) or a valid folder path.
func checkFolder(f string) *ToolError {
	if f != "" && !validPath(f) {
		return errInvalidFolderPath
	}
	return nil
}

// limitOf returns the default for 0 and rejects values outside 1..hi.
func limitOf(v, def, hi int) (int, *ToolError) {
	switch {
	case v == 0:
		return def, nil
	case v < 1 || v > hi:
		return 0, toolErr(CodeInvalidInput, fmt.Sprintf("limit must be between 1 and %d", hi))
	}
	return v, nil
}

func encodeCursor(p string) string { return base64.RawURLEncoding.EncodeToString([]byte(p)) }

func decodeCursor(c string) (string, *ToolError) {
	b, err := base64.RawURLEncoding.DecodeString(c)
	if err != nil || checkNotePath(string(b)) != nil {
		return "", errInvalidCursor
	}
	return string(b), nil
}

func summary(n index.Note) NoteSummary {
	return NoteSummary{Path: n.Path, Title: n.Title, Revision: n.ContentHash, SizeBytes: n.SizeBytes, LastModified: n.RemoteLastModified}
}

func (s *server) listNotes(ctx context.Context, c *call, in ListNotesIn) (ListNotesOut, *ToolError) {
	if terr := checkFolder(in.Folder); terr != nil {
		return ListNotesOut{}, terr
	}
	limit, terr := limitOf(in.Limit, defaultListLimit, maxListLimit)
	if terr != nil {
		return ListNotesOut{}, terr
	}
	after := ""
	if in.Cursor != "" {
		if after, terr = decodeCursor(in.Cursor); terr != nil {
			return ListNotesOut{}, terr
		}
	}
	recursive := in.Recursive == nil || *in.Recursive
	out := ListNotesOut{Notes: []NoteSummary{}}
	more := false
	err := s.d.Index.EachNote(ctx, after, in.Folder, recursive, func(n index.Note) bool {
		if !s.p.CanRead(n.Path) {
			return true
		}
		if len(out.Notes) == limit {
			more = true
			return false
		}
		out.Notes = append(out.Notes, summary(n))
		return true
	})
	if err != nil {
		return ListNotesOut{}, c.internal(err)
	}
	if more {
		out.NextCursor = encodeCursor(out.Notes[len(out.Notes)-1].Path)
	}
	if out.Stale, terr = s.staleNow(ctx, c); terr != nil {
		return ListNotesOut{}, terr
	}
	return out, nil
}

func (s *server) listFolders(ctx context.Context, c *call, in ListFoldersIn) (ListFoldersOut, *ToolError) {
	if terr := checkFolder(in.Parent); terr != nil {
		return ListFoldersOut{}, terr
	}
	counts := map[string]int{}
	err := s.d.Index.EachNote(ctx, "", "", true, func(n index.Note) bool {
		if !s.p.CanRead(n.Path) {
			return true
		}
		for dir := n.Folder; dir != ""; dir = parentOf(dir) {
			counts[dir]++
		}
		return true
	})
	if err != nil {
		return ListFoldersOut{}, c.internal(err)
	}
	prefix := ""
	if in.Parent != "" {
		prefix = in.Parent + "/"
	}
	paths := make([]string, 0, len(counts))
	for dir := range counts {
		rest, ok := strings.CutPrefix(dir, prefix)
		if !ok || rest == "" || (!in.Recursive && strings.Contains(rest, "/")) {
			continue
		}
		paths = append(paths, dir)
	}
	sort.Strings(paths)
	out := ListFoldersOut{Folders: []Folder{}}
	if len(paths) > maxFolders {
		paths, out.Truncated = paths[:maxFolders], true
	}
	for _, p := range paths {
		out.Folders = append(out.Folders, Folder{Path: p, NoteCount: counts[p]})
	}
	return out, nil
}

func parentOf(dir string) string {
	i := strings.LastIndexByte(dir, '/')
	if i < 0 {
		return ""
	}
	return dir[:i]
}

func (s *server) readNote(ctx context.Context, c *call, in ReadNoteIn) (ReadNoteOut, *ToolError) {
	c.with("path", logPath(in.Path))
	n, terr := s.lookup(ctx, c, in.Path)
	if terr != nil {
		return ReadNoteOut{}, terr
	}
	note, terr := s.load(c, n)
	if terr != nil {
		return ReadNoteOut{}, terr
	}
	stale, terr := s.staleNow(ctx, c)
	if terr != nil {
		return ReadNoteOut{}, terr
	}
	return ReadNoteOut{Note: note, Stale: stale}, nil
}

func (s *server) readNotes(ctx context.Context, c *call, in ReadNotesIn) (ReadNotesOut, *ToolError) {
	if len(in.Paths) < 1 || len(in.Paths) > maxReadNotes {
		return ReadNotesOut{}, toolErr(CodeInvalidInput, "paths must hold 1 to 20 entries")
	}
	seen := make(map[string]bool, len(in.Paths))
	for _, p := range in.Paths {
		if seen[p] {
			return ReadNotesOut{}, toolErr(CodeInvalidInput, "paths must be distinct")
		}
		seen[p] = true
	}
	out := ReadNotesOut{Notes: make([]ReadNotesItem, 0, len(in.Paths))}
	total, capped := 0, false
	for _, p := range in.Paths {
		item := ReadNotesItem{Path: p}
		n, terr := s.lookup(ctx, c, p)
		var note Note
		if terr == nil {
			note, terr = s.load(c, n)
		}
		if terr == nil && (capped || total+len(note.Content) > maxReadNotesBytes) {
			capped, terr = true, errTooLarge
		}
		if terr != nil {
			if terr == errInternal {
				return ReadNotesOut{}, terr
			}
			item.Error = &ItemError{Code: terr.Code, Message: terr.Message}
		} else {
			total += len(note.Content)
			item.Note = &note
		}
		out.Notes = append(out.Notes, item)
	}
	var terr *ToolError
	if out.Stale, terr = s.staleNow(ctx, c); terr != nil {
		return ReadNotesOut{}, terr
	}
	return out, nil
}

func (s *server) searchNotes(ctx context.Context, c *call, in SearchIn) (SearchOut, *ToolError) {
	c.with("query_bytes", len(in.Query))
	tags, terr := normalizeTags(in.Tags)
	if terr != nil {
		return SearchOut{}, terr
	}
	var fts string
	if strings.TrimSpace(in.Query) == "" && len(tags) > 0 {
		terr = checkIn(in.In)
	} else {
		fts, terr = BuildQuery(in.Query, in.In)
	}
	if terr != nil {
		return SearchOut{}, terr
	}
	if terr := checkFolder(in.Folder); terr != nil {
		return SearchOut{}, terr
	}
	limit, terr := limitOf(in.Limit, defaultSearchLimit, maxSearchLimit)
	if terr != nil {
		return SearchOut{}, terr
	}
	out := SearchOut{Results: []SearchResult{}}
	err := s.d.Index.SearchEach(ctx, fts, in.Folder, tags, func(h index.Hit) bool {
		if !s.p.CanRead(h.Path) {
			return true
		}
		out.Results = append(out.Results, SearchResult{Path: h.Path, Title: h.Title, Snippet: h.Snippet, Revision: h.Revision})
		return len(out.Results) < limit
	})
	if errors.Is(err, index.ErrInvalidQuery) {
		return SearchOut{}, errQueryUnparsable
	}
	if err != nil {
		return SearchOut{}, c.internal(err)
	}
	if out.Stale, terr = s.staleNow(ctx, c); terr != nil {
		return SearchOut{}, terr
	}
	return out, nil
}
