// Package mcpserver builds the MCP server of one client: the read tools,
// filtered by the client's policy before any paging or limit, and the
// create-only write tools for clients that may write.
package mcpserver

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"runtime"
	"runtime/debug"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/bart-sysf/vault-gate-mcp/internal/index"
	"github.com/bart-sysf/vault-gate-mcp/internal/mirror"
	"github.com/bart-sysf/vault-gate-mcp/internal/policy"
	"github.com/bart-sysf/vault-gate-mcp/internal/writer"
)

// Name is the MCP implementation name.
const Name = "vault-gate-mcp"

// Deps are the components the tools read from.
type Deps struct {
	Index        *index.Index
	Mirror       *mirror.Mirror
	Ready        func() bool
	Now          func() time.Time
	PollInterval time.Duration
	Log          *slog.Logger
	Writer       *writer.Writer // nil disables the write tools
}

type server struct {
	p *policy.Policy
	d Deps
}

func boolPtr(b bool) *bool { return &b }

func readOnly() *mcp.ToolAnnotations {
	return &mcp.ToolAnnotations{
		ReadOnlyHint:    true,
		IdempotentHint:  true,
		DestructiveHint: boolPtr(false),
		OpenWorldHint:   boolPtr(false),
	}
}

func writeAnnotations() *mcp.ToolAnnotations {
	return &mcp.ToolAnnotations{
		ReadOnlyHint:    false,
		IdempotentHint:  false,
		DestructiveHint: boolPtr(false),
		OpenWorldHint:   boolPtr(false),
	}
}

// updateAnnotations are the hints of the update tools.
func updateAnnotations(destructive bool) *mcp.ToolAnnotations {
	return &mcp.ToolAnnotations{
		ReadOnlyHint:    false,
		IdempotentHint:  false,
		DestructiveHint: boolPtr(destructive),
		OpenWorldHint:   boolPtr(false),
	}
}

// New returns the MCP server of the client with policy p. It registers the
// read tools that p grants, the write tools when p may create notes, and the
// update tools when p may update notes; both need a writer. instructions may
// be empty.
func New(p *policy.Policy, instructions, version string, d Deps) *mcp.Server {
	if d.Now == nil {
		d.Now = time.Now
	}
	s := &server{p: p, d: d}
	ms := mcp.NewServer(&mcp.Implementation{Name: Name, Version: version}, &mcp.ServerOptions{
		Instructions: instructions,
		Capabilities: &mcp.ServerCapabilities{},
	})
	addTool(ms, s, "list_notes", "List the notes you can read, in path order, optionally below a folder. Pages with next_cursor.", readOnly(), s.listNotes)
	addTool(ms, s, "list_folders", "List the folders that hold notes you can read, with note counts.", readOnly(), s.listFolders)
	addTool(ms, s, "read_note", "Read one note's Markdown content and revision.", readOnly(), s.readNote)
	addTool(ms, s, "read_notes", "Read up to 20 notes at once; each path gets a note or an error.", readOnly(), s.readNotes)
	addTool(ms, s, "search_notes", "Full-text search over the notes you can read, best match first, with snippets.", readOnly(), s.searchNotes)
	addTool(ms, s, "get_note_metadata", "Read a note's frontmatter (as JSON), aliases and tags without its content.", readOnly(), s.getNoteMetadata)
	addTool(ms, s, "get_note_outline", "List a note's headings with level and line number, in document order.", readOnly(), s.getNoteOutline)
	addTool(ms, s, "get_outgoing_links", "List a note's wikilinks, embeds and Markdown links, each resolved to a note you can read, unresolved, or ambiguous.", readOnly(), s.getOutgoingLinks)
	addTool(ms, s, "get_backlinks", "List the links in notes you can read that point to this note.", readOnly(), s.getBacklinks)
	addTool(ms, s, "list_tags", "List the tags of the notes you can read with note counts, optionally below a tag prefix.", readOnly(), s.listTags)
	addTool(ms, s, "list_tasks", "List Markdown task checkboxes in the notes you can read, open ones by default. Pages with next_cursor.", readOnly(), s.listTasks)
	addTool(ms, s, "get_vault_status", "Report whether the vault is synchronized and how many notes you can read.", readOnly(), s.vaultStatus)
	if p.CanCreate() && d.Writer != nil {
		addTool(ms, s, "create_note", "Create a new note. Never overwrites: with path it fails if the note exists; otherwise the server picks a unique name from folder and title.", writeAnnotations(), s.createNote)
		addTool(ms, s, "propose_note_update", "Propose a change to an existing note as a new proposal note; the target itself is not changed.", writeAnnotations(), s.proposeNoteUpdate)
	}
	if p.CanUpdate() && d.Writer != nil {
		addTool(ms, s, "append_note", "Append text to the end of an existing note. Pass the revision you last read; fails with REVISION_CONFLICT if the note changed since.", updateAnnotations(false), s.appendNote)
		addTool(ms, s, "edit_note", "Replace one exact occurrence of old_text with new_text in an existing note. Pass the revision you last read; old_text must match exactly once.", updateAnnotations(true), s.editNote)
		addTool(ms, s, "replace_note", "Replace the whole content of an existing note. Pass the revision you last read; fails with REVISION_CONFLICT if the note changed since.", updateAnnotations(true), s.replaceNote)
	}
	return ms
}

// call collects what a tool call logs.
type call struct {
	s     *server
	tool  string
	attrs []any
}

func (c *call) with(attrs ...any) { c.attrs = append(c.attrs, attrs...) }

// denied logs a permission denial for path.
func (c *call) denied(path string) {
	c.s.d.Log.Info("permission denied", "client", c.s.p.Client(), "tool", c.tool, "path", path)
}

type handler[In, Out any] func(ctx context.Context, c *call, in In) (Out, *ToolError)

// addTool registers a granted tool with the readiness gate and call logging.
func addTool[In, Out any](ms *mcp.Server, s *server, name, desc string, ann *mcp.ToolAnnotations, h handler[In, Out]) {
	if !s.p.Grants(name) {
		return
	}
	mcp.AddTool(ms, &mcp.Tool{Name: name, Description: desc, Annotations: ann},
		func(ctx context.Context, _ *mcp.CallToolRequest, in In) (*mcp.CallToolResult, Out, error) {
			start := time.Now()
			c := &call{s: s, tool: name}
			var out Out
			var terr *ToolError
			if name != "get_vault_status" && !s.d.Ready() {
				terr = errSyncPending
			} else {
				out, terr = run(ctx, c, h, in)
			}
			result := "ok"
			if terr != nil {
				result = terr.Code
			}
			attrs := append([]any{"client", s.p.Client(), "tool", name,
				"duration_ms", time.Since(start).Milliseconds(), "result", result}, c.attrs...)
			s.d.Log.Info("tool call", attrs...)
			if terr != nil {
				var zero Out
				return nil, zero, terr
			}
			return nil, out, nil
		})
}

// run calls h. A crash inside it is logged and answered with an internal
// error, so that the server keeps running.
func run[In, Out any](ctx context.Context, c *call, h handler[In, Out], in In) (out Out, terr *ToolError) {
	defer func() {
		v := recover()
		if v == nil {
			return
		}
		// The value of another crash than a runtime error could hold note
		// text, so only its type is logged.
		cause := fmt.Sprintf("%T", v)
		if err, ok := v.(runtime.Error); ok {
			cause = err.Error()
		}
		c.s.d.Log.Error("tool crashed", "client", c.s.p.Client(), "tool", c.tool, "cause", cause, "stack", string(debug.Stack()))
		var zero Out
		out, terr = zero, errInternal
	}()
	return h(ctx, c, in)
}

// internal logs an unexpected error and returns the generic tool error.
func (c *call) internal(err error) *ToolError {
	c.s.d.Log.Error("tool failed", "client", c.s.p.Client(), "tool", c.tool, "error", err)
	return errInternal
}

// stale implements the staleness rule: storage unreachable, never
// synchronized, or the last success older than three poll intervals.
func (s *server) stale(st index.Status) bool {
	return !st.StorageReachable || st.LastSuccessAt == nil ||
		s.d.Now().Sub(*st.LastSuccessAt) > 3*s.d.PollInterval
}

func (s *server) staleNow(ctx context.Context, c *call) (bool, *ToolError) {
	st, err := s.d.Index.Status(ctx)
	if err != nil {
		return false, c.internal(err)
	}
	return s.stale(st), nil
}

func (s *server) vaultStatus(ctx context.Context, c *call, _ StatusIn) (StatusOut, *ToolError) {
	st, err := s.d.Index.Status(ctx)
	if err != nil {
		return StatusOut{}, c.internal(err)
	}
	out := StatusOut{
		InitialSyncComplete: st.InitialSyncCompletedAt != nil,
		StorageReachable:    st.StorageReachable,
		Stale:               s.stale(st),
	}
	if st.LastSuccessAt != nil {
		out.LastSuccessAt = st.LastSuccessAt.UTC().Format(time.RFC3339)
	}
	err = s.d.Index.EachNote(ctx, "", "", true, func(n index.Note) bool {
		if s.p.CanRead(n.Path) {
			out.AccessibleNotes++
		}
		return true
	})
	if err != nil {
		return StatusOut{}, c.internal(err)
	}
	return out, nil
}

// lookup applies the path checks in order (syntax, policy, lookup) and
// returns the note row.
func (s *server) lookup(ctx context.Context, c *call, path string) (index.Note, *ToolError) {
	if terr := checkNotePath(path); terr != nil {
		return index.Note{}, terr
	}
	if !s.p.CanRead(path) {
		c.denied(path)
		return index.Note{}, errPermissionDenied
	}
	n, err := s.d.Index.NoteByPath(ctx, path)
	if errors.Is(err, index.ErrNotFound) {
		return index.Note{}, errNotFound
	}
	if err != nil {
		return index.Note{}, c.internal(err)
	}
	return n, nil
}

// load reads the mirror file of row n. A failed read means the note is gone.
func (s *server) load(c *call, n index.Note) (Note, *ToolError) {
	data, err := s.d.Mirror.Read(n.Path)
	if err != nil {
		s.d.Log.Error("note read failed", "client", s.p.Client(), "tool", c.tool, "path", n.Path, "error", err)
		return Note{}, errNotFound
	}
	return Note{
		Path:         n.Path,
		Title:        n.Title,
		Content:      string(data),
		Revision:     index.ContentHash(data),
		SizeBytes:    int64(len(data)),
		LastModified: n.RemoteLastModified,
	}, nil
}
