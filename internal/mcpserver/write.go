package mcpserver

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/bart-sysf/vault-gate-mcp/internal/index"
	"github.com/bart-sysf/vault-gate-mcp/internal/writer"
)

const (
	maxTitleInputBytes = 1024
	maxReasonBytes     = 1000
)

func (s *server) createNote(ctx context.Context, c *call, in CreateNoteIn) (WriteOut, *ToolError) {
	if in.Path != "" && (in.Folder != "" || in.Title != "") {
		return WriteOut{}, toolErr(CodeInvalidInput, "give either path or folder and title")
	}
	if len(in.Title) > maxTitleInputBytes {
		return WriteOut{}, toolErr(CodeInvalidInput, "title must be at most 1024 bytes")
	}
	req := writer.Request{Client: s.p.Client(), Tool: c.tool, Content: []byte(in.Content)}
	if in.Path != "" {
		if terr := checkNotePath(in.Path); terr != nil {
			return WriteOut{}, terr
		}
		// An exact path needs read permission too, so ALREADY_EXISTS never
		// reveals a note the client can't read.
		req.Path = in.Path
		req.CanWrite = func(rel string) bool { return s.p.CanWrite(rel) && s.p.CanRead(rel) }
	} else {
		if terr := checkFolder(in.Folder); terr != nil {
			return WriteOut{}, terr
		}
		req.Folder, req.Base = in.Folder, writer.CleanTitle(in.Title)
		req.CanWrite = s.p.CanWrite
	}
	return s.create(ctx, c, req)
}

func (s *server) proposeNoteUpdate(ctx context.Context, c *call, in ProposeNoteUpdateIn) (WriteOut, *ToolError) {
	switch {
	case strings.TrimSpace(in.Reason) == "":
		return WriteOut{}, toolErr(CodeInvalidInput, "reason must not be empty")
	case len(in.Reason) > maxReasonBytes:
		return WriteOut{}, toolErr(CodeInvalidInput, "reason must be at most 1000 bytes")
	case strings.TrimSpace(in.Changes) == "":
		return WriteOut{}, toolErr(CodeInvalidInput, "changes must not be empty")
	case in.TargetRevision == "":
		return WriteOut{}, toolErr(CodeInvalidInput, "target_revision must not be empty")
	}
	if terr := checkFolder(in.Folder); terr != nil {
		return WriteOut{}, terr
	}
	n, terr := s.lookup(ctx, c, in.TargetPath)
	if terr != nil {
		return WriteOut{}, terr
	}
	note, terr := s.load(c, n)
	if terr != nil {
		return WriteOut{}, terr
	}
	if note.Revision != in.TargetRevision {
		return WriteOut{}, toolErr(CodeRevisionConflict, "target_revision does not match; current revision is "+note.Revision)
	}
	content := proposalContent(note.Path, note.Revision, in.Reason, in.Changes, s.p.Client(), s.d.Now())
	return s.create(ctx, c, writer.Request{
		Client: s.p.Client(), Tool: c.tool,
		Folder: in.Folder, Base: writer.CleanTitle("Proposal " + note.Title),
		Content: []byte(content), CanWrite: s.p.CanWrite,
	})
}

// proposalContent builds the proposal note: YAML frontmatter with quoted
// values, a heading that links the target, the reason on one line and the
// changes as given.
func proposalContent(target, revision, reason, changes, client string, now time.Time) string {
	var b strings.Builder
	b.WriteString("---\nvault_gate_proposal: true\n")
	fmt.Fprintf(&b, "target: %s\n", strconv.Quote(target))
	fmt.Fprintf(&b, "target_revision: %s\n", strconv.Quote(revision))
	fmt.Fprintf(&b, "reason: %s\n", strconv.Quote(reason))
	fmt.Fprintf(&b, "client: %s\n", strconv.Quote(client))
	fmt.Fprintf(&b, "created_at: %s\n", strconv.Quote(now.UTC().Format(time.RFC3339)))
	b.WriteString("---\n")
	fmt.Fprintf(&b, "# Proposal for [[%s]]\n\n", strings.TrimSuffix(target, ".md"))
	fmt.Fprintf(&b, "Reason: %s\n\n", strings.Join(strings.Fields(reason), " "))
	b.WriteString("## Changes\n\n")
	b.WriteString(changes)
	if !strings.HasSuffix(changes, "\n") {
		b.WriteString("\n")
	}
	return b.String()
}

// create runs the writer and maps its result.
func (s *server) create(ctx context.Context, c *call, req writer.Request) (WriteOut, *ToolError) {
	res, err := s.d.Writer.Create(ctx, req)
	if err == nil {
		c.with("path", res.Path, "operation_id", res.OperationID)
		title, _ := index.TitleAndFolder(res.Path)
		return WriteOut{
			Path: res.Path, Title: title, Revision: res.Revision, SizeBytes: res.SizeBytes,
			AtomicCreate: res.Atomic, OperationID: res.OperationID,
		}, nil
	}
	var werr *writer.Error
	if errors.As(err, &werr) {
		if werr.Path != "" {
			c.with("path", werr.Path)
		}
		if werr.OperationID != "" {
			c.with("operation_id", werr.OperationID)
		}
	}
	var uerr *writer.UncertainError
	switch {
	case errors.As(err, &uerr):
		return WriteOut{}, toolErr(CodeOutcomeUncertain, fmt.Sprintf(
			"the write may or may not have been applied (operation %s, path %s); do not retry, check the path with read_note or list_notes after the next sync",
			uerr.OperationID, uerr.Path))
	case errors.Is(err, writer.ErrDenied):
		if werr != nil {
			c.denied(werr.Path)
		}
		return WriteOut{}, errWriteDenied
	case errors.Is(err, writer.ErrExcluded):
		return WriteOut{}, errNotCreatable
	case errors.Is(err, writer.ErrTooLarge):
		return WriteOut{}, errContentLarge
	case errors.Is(err, writer.ErrExists):
		return WriteOut{}, errExists
	case errors.Is(err, writer.ErrUnavailable):
		return WriteOut{}, errUnavailable
	case errors.Is(err, writer.ErrRejected):
		return WriteOut{}, errWriteRejected
	}
	return WriteOut{}, c.internal(err)
}
