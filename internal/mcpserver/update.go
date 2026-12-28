package mcpserver

import (
	"context"
	"errors"
	"fmt"

	"github.com/bart-sysf/vault-gate-mcp/internal/index"
	"github.com/bart-sysf/vault-gate-mcp/internal/writer"
)

var errRevisionEmpty = toolErr(CodeInvalidInput, "expected_revision must not be empty")

func (s *server) appendNote(ctx context.Context, c *call, in AppendNoteIn) (UpdateOut, *ToolError) {
	switch {
	case in.ExpectedRevision == "":
		return UpdateOut{}, errRevisionEmpty
	case in.Content == "":
		return UpdateOut{}, toolErr(CodeInvalidInput, "content must not be empty")
	}
	text := []byte(in.Content)
	return s.updateNote(ctx, c, in.Path, in.ExpectedRevision, in, func(cur []byte) ([]byte, error) {
		return writer.AppendContent(cur, text), nil
	})
}

func (s *server) editNote(ctx context.Context, c *call, in EditNoteIn) (UpdateOut, *ToolError) {
	switch {
	case in.ExpectedRevision == "":
		return UpdateOut{}, errRevisionEmpty
	case in.OldText == "":
		return UpdateOut{}, toolErr(CodeInvalidInput, "old_text must not be empty")
	case in.NewText == in.OldText:
		return UpdateOut{}, toolErr(CodeInvalidInput, "new_text must differ from old_text")
	}
	return s.updateNote(ctx, c, in.Path, in.ExpectedRevision, in, func(cur []byte) ([]byte, error) {
		return writer.EditContent(cur, in.OldText, in.NewText)
	})
}

func (s *server) replaceNote(ctx context.Context, c *call, in ReplaceNoteIn) (UpdateOut, *ToolError) {
	if in.ExpectedRevision == "" {
		return UpdateOut{}, errRevisionEmpty
	}
	content := []byte(in.Content)
	return s.updateNote(ctx, c, in.Path, in.ExpectedRevision, in, func([]byte) ([]byte, error) {
		return content, nil
	})
}

// updateNote checks read and write permission on an indexed note, then runs
// the writer.
func (s *server) updateNote(ctx context.Context, c *call, path, expected string, input any, change func([]byte) ([]byte, error)) (UpdateOut, *ToolError) {
	if _, terr := s.lookup(ctx, c, path); terr != nil {
		return UpdateOut{}, terr
	}
	if !s.p.CanWrite(path) {
		c.denied(path)
		return UpdateOut{}, errWriteDenied
	}
	return s.update(ctx, c, writer.UpdateRequest{
		Client: s.p.Client(), Tool: c.tool, Path: path, ExpectedRevision: expected,
		Mode: s.p.WriteMode(), Change: change, Input: input,
	})
}

// update runs the writer and maps its result.
func (s *server) update(ctx context.Context, c *call, req writer.UpdateRequest) (UpdateOut, *ToolError) {
	res, err := s.d.Writer.Update(ctx, req)
	if err == nil {
		c.with("path", res.Path)
		if res.OperationID != "" {
			c.with("operation_id", res.OperationID)
		}
		title, _ := index.TitleAndFolder(res.Path)
		return UpdateOut{
			Path: res.Path, Title: title, Revision: res.Revision, PreviousRevision: res.PreviousRevision,
			SizeBytes: res.SizeBytes, AtomicUpdate: res.Atomic, OperationID: res.OperationID, Changed: res.Changed,
		}, nil
	}
	var werr *writer.Error
	opID := ""
	if errors.As(err, &werr) {
		if werr.Path != "" {
			c.with("path", werr.Path)
		}
		if werr.OperationID != "" {
			opID = werr.OperationID
			c.with("operation_id", opID)
		}
	}
	var (
		cerr *writer.ConflictError
		aerr *writer.AmbiguousError
		uerr *writer.UncertainError
	)
	switch {
	case errors.As(err, &cerr):
		return UpdateOut{}, toolErr(CodeRevisionConflict, conflictMessage(cerr, opID))
	case errors.As(err, &aerr):
		return UpdateOut{}, toolErr(CodeAmbiguousMatch, fmt.Sprintf(
			"old_text matches %d times; include more surrounding text so it matches exactly once", aerr.Count))
	case errors.Is(err, writer.ErrNoMatch):
		return UpdateOut{}, errNoMatch
	case errors.Is(err, writer.ErrNotFound):
		return UpdateOut{}, errNotFound
	case errors.Is(err, writer.ErrUnsupportedMode):
		return UpdateOut{}, errUnsupportedMode
	case errors.Is(err, writer.ErrBackupFull):
		return UpdateOut{}, errBackupFull
	case errors.Is(err, writer.ErrBackup):
		return UpdateOut{}, errBackupFailed
	case errors.As(err, &uerr):
		return UpdateOut{}, toolErr(CodeOutcomeUncertain, fmt.Sprintf(
			"the write may or may not have been applied (operation %s, path %s); do not retry, check the path with read_note or list_notes after the next sync",
			uerr.OperationID, uerr.Path))
	case errors.Is(err, writer.ErrTooLarge):
		return UpdateOut{}, errContentLarge
	case errors.Is(err, writer.ErrUnavailable):
		return UpdateOut{}, errUnavailable
	case errors.Is(err, writer.ErrRejected):
		return UpdateOut{}, errWriteRejected
	}
	return UpdateOut{}, c.internal(err)
}

// conflictMessage is the REVISION_CONFLICT text of e. opID is the operation
// of a write that reached the storage, "" otherwise.
func conflictMessage(e *writer.ConflictError, opID string) string {
	if e.Replaced {
		msg := "the change was written but replaced right after by another writer"
		if e.Current != "" {
			msg += "; current revision is " + e.Current
		}
		if e.ConflictID != "" {
			return fmt.Sprintf("%s (conflict %s, operation %s)", msg, e.ConflictID, opID)
		}
		return fmt.Sprintf("%s (operation %s)", msg, opID)
	}
	msg := "the note changed since expected_revision; read the note again before retrying"
	if e.Current != "" {
		msg = "expected_revision does not match; current revision is " + e.Current + "; read the note again before retrying"
	}
	if e.ConflictID != "" {
		msg += " (conflict " + e.ConflictID + ")"
	}
	return msg
}
