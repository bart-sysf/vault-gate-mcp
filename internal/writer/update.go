package writer

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"strconv"
	"time"

	"github.com/bart-sysf/vault-gate-mcp/internal/history"
	"github.com/bart-sysf/vault-gate-mcp/internal/index"
	"github.com/bart-sysf/vault-gate-mcp/internal/storage"
)

// Update write modes.
const (
	ModeGuarded     = "guarded"
	ModeConditional = "conditional"
)

// UpdateRequest is one change of an existing note.
type UpdateRequest struct {
	Client, Tool     string
	Path             string // existing note, already permission-checked
	ExpectedRevision string
	Mode             string                               // ModeGuarded or ModeConditional
	Change           func(current []byte) ([]byte, error) // builds the new content
	Input            any                                  // tool input, stored in conflict copies
}

// UpdateResult is a successful update.
type UpdateResult struct {
	Path, Revision, PreviousRevision, OperationID string
	SizeBytes                                     int64
	Atomic, Changed                               bool
}

var (
	ErrNotFound        = errors.New("writer: note not found")
	ErrUnsupportedMode = errors.New("writer: conditional mode needs conditional overwrites")
	ErrBackup          = errors.New("writer: backup failed")
	ErrBackupFull      = errors.New("writer: no space left for backups")
	// ErrNoMatch is an edit whose old_text does not occur in the note.
	ErrNoMatch = errors.New("writer: old_text not found")
)

// ConflictError is a rejected or overwritten update. Current is "" when
// unknown, ConflictID "" when the conflict copy could not be saved.
type ConflictError struct {
	Current, ConflictID string
	Replaced            bool // written, then replaced by another writer
}

func (e *ConflictError) Error() string {
	if e.Replaced {
		return "writer: update replaced after write"
	}
	return "writer: revision conflict"
}

// AmbiguousError is an edit whose old_text matches more than once.
type AmbiguousError struct{ Count int }

func (e *AmbiguousError) Error() string {
	return fmt.Sprintf("writer: old_text matches %d times", e.Count)
}

// AppendContent returns current followed by text. A newline is inserted
// first when current is non-empty and does not end with one.
func AppendContent(current, text []byte) []byte {
	out := make([]byte, 0, len(current)+1+len(text))
	out = append(out, current...)
	if len(current) > 0 && current[len(current)-1] != '\n' {
		out = append(out, '\n')
	}
	return append(out, text...)
}

// EditContent replaces the single occurrence of oldText in current with
// newText. Matching is byte-exact and counts overlapping occurrences. It
// returns ErrNoMatch or an *AmbiguousError when oldText does not occur
// exactly once.
func EditContent(current []byte, oldText, newText string) ([]byte, error) {
	old := []byte(oldText)
	first, count := -1, 0
	for start := 0; start <= len(current); {
		i := bytes.Index(current[start:], old)
		if i < 0 {
			break
		}
		if first < 0 {
			first = start + i
		}
		count++
		start += i + 1
	}
	switch {
	case count == 0:
		return nil, ErrNoMatch
	case count > 1:
		return nil, &AmbiguousError{Count: count}
	}
	out := make([]byte, 0, len(current)-len(old)+len(newText))
	out = append(out, current[:first]...)
	out = append(out, newText...)
	return append(out, current[first+len(old):]...), nil
}

// Update changes the existing note at req.Path. It fetches the note, checks
// req.ExpectedRevision, backs up the fetched content, journals the operation,
// keeps a pending copy, and PUTs the new content once: with If-Match when the
// storage supports conditional overwrites, otherwise as a guarded
// GET-compare-PUT. Every non-nil error is an *Error.
func (w *Writer) Update(ctx context.Context, req UpdateRequest) (UpdateResult, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	res, opID, err := w.update(ctx, req)
	if err != nil {
		return UpdateResult{}, &Error{Path: req.Path, OperationID: opID, Err: err}
	}
	return res, nil
}

func (w *Writer) update(ctx context.Context, req UpdateRequest) (UpdateResult, string, error) {
	capability, ok := w.d.Caps.Get()
	if !ok {
		return UpdateResult{}, "", ErrUnavailable
	}
	if req.Mode == ModeConditional && capability != storage.CapFull {
		return UpdateResult{}, "", ErrUnsupportedMode
	}
	key := w.cfg.Prefix + req.Path
	data, info, err := w.d.Storage.Get(ctx, key, w.cfg.MaxNoteSize)
	switch {
	case errors.Is(err, storage.ErrNotFound):
		return UpdateResult{}, "", ErrNotFound
	case errors.Is(err, storage.ErrTooLarge):
		return UpdateResult{}, "", ErrTooLarge
	case err != nil:
		w.d.Log.Warn("note fetch failed", "path", req.Path, "error", err.Error())
		return UpdateResult{}, "", fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	now := w.d.Now()
	base := index.ContentHash(data)
	if base != req.ExpectedRevision {
		return UpdateResult{}, "", w.conflict(ctx, req, now, "", data, info.ETag, true, false)
	}
	next, err := req.Change(data)
	if err != nil {
		return UpdateResult{}, "", err
	}
	if int64(len(next)) > w.cfg.MaxNoteSize {
		return UpdateResult{}, "", ErrTooLarge
	}
	if bytes.Equal(next, data) {
		return UpdateResult{
			Path: req.Path, Revision: base, PreviousRevision: base, SizeBytes: int64(len(data)),
		}, "", nil
	}

	suffix, err := w.randHex(8)
	if err != nil {
		return UpdateResult{}, "", err
	}
	opID := "op_" + suffix
	hash := index.ContentHash(next)
	created := now.UTC().Format(time.RFC3339)
	backup := history.Record{
		Kind: history.KindBackup, Path: req.Path, Revision: base, RemoteETag: info.ETag,
		OperationID: opID, Client: req.Client, Tool: req.Tool, CreatedAt: created,
	}
	if err := w.d.History.SaveBackup(backup, data); err != nil {
		w.d.Log.Error("backup failed", "path", req.Path, "operation_id", opID, "error", err.Error())
		if errors.Is(err, history.ErrFull) {
			return UpdateResult{}, "", ErrBackupFull
		}
		return UpdateResult{}, "", fmt.Errorf("%w: %v", ErrBackup, err)
	}
	op := index.Operation{
		ID: opID, Client: req.Client, Tool: req.Tool, Path: req.Path, ContentHash: hash, BaseHash: base,
		State: index.OpPending, CreatedAt: now, UpdatedAt: now,
	}
	if err := w.d.Index.InsertOperation(ctx, op); err != nil {
		return UpdateResult{}, "", err
	}
	pending := history.Record{
		Kind: history.KindPending, Path: req.Path, Revision: hash, BaseRevision: base,
		OperationID: opID, Client: req.Client, Tool: req.Tool, CreatedAt: created,
	}
	if err := w.d.History.SavePending(pending, next); err != nil {
		w.d.Log.Error("pending copy failed", "path", req.Path, "operation_id", opID, "error", err.Error())
		w.setState(context.WithoutCancel(ctx), opID, index.OpFailed, "pending copy failed")
		w.removePending(opID) // the content file may have been written
		return UpdateResult{}, opID, fmt.Errorf("%w: %v", ErrBackup, err)
	}

	opts := storage.PutOptions{
		ContentType: info.ContentType,
		Metadata:    updateMetadata(info.Metadata, now),
	}
	if opts.ContentType == "" {
		opts.ContentType = contentType
	}
	atomic := capability == storage.CapFull && info.ETag != ""
	if atomic {
		opts.IfMatch = info.ETag
	}
	etag, err := w.d.Storage.Put(ctx, key, next, opts)
	// The remote write may have happened, so the journal, history and local
	// state are updated even when the caller gives up.
	bctx := context.WithoutCancel(ctx)
	res := UpdateResult{
		Path: req.Path, Revision: hash, PreviousRevision: base, OperationID: opID,
		SizeBytes: int64(len(next)), Atomic: atomic, Changed: true,
	}
	var se *storage.StatusError
	switch {
	case err == nil:
		return w.verify(bctx, req, res, now, key, next, etag)
	case errors.Is(err, storage.ErrPreconditionFailed), errors.Is(err, storage.ErrConditionalConflict):
		text := "precondition"
		if errors.Is(err, storage.ErrConditionalConflict) {
			text = "conflict"
		}
		w.setState(bctx, opID, index.OpFailed, text)
		w.removePending(opID)
		cur, curInfo, known := w.fetch(key)
		return UpdateResult{}, opID, w.conflict(bctx, req, now, opID, cur, curInfo.ETag, known, false)
	case errors.Is(err, storage.ErrNotFound):
		w.setState(bctx, opID, index.OpFailed, "not found")
		w.removePending(opID)
		return UpdateResult{}, opID, ErrRejected
	case errors.As(err, &se) && se.Code >= 400 && se.Code < 500:
		w.setState(bctx, opID, index.OpFailed, fmt.Sprintf("status %d", se.Code))
		w.removePending(opID)
		return UpdateResult{}, opID, ErrRejected
	}
	if _, etag, ok := w.readBack(key, hash); ok {
		return w.applied(bctx, req, res, next, etag), opID, nil
	}
	w.setState(bctx, opID, index.OpUncertain, shortError(err))
	w.d.Log.Warn("write outcome uncertain", "client", req.Client, "path", req.Path, "operation_id", opID, "error", err.Error())
	return UpdateResult{}, opID, &UncertainError{OperationID: opID, Path: req.Path}
}

// verify reads the note back after a successful PUT.
func (w *Writer) verify(ctx context.Context, req UpdateRequest, res UpdateResult, now time.Time, key string, next []byte, putETag string) (UpdateResult, string, error) {
	gctx, cancel := context.WithTimeout(context.Background(), w.cfg.RequestTimeout)
	data, info, err := w.d.Storage.Get(gctx, key, w.cfg.MaxNoteSize)
	cancel()
	opID := res.OperationID
	switch {
	case err == nil && index.ContentHash(data) == res.Revision:
		return w.applied(ctx, req, res, next, info.ETag), opID, nil
	case err == nil, errors.Is(err, storage.ErrTooLarge):
		w.setState(ctx, opID, index.OpApplied, "replaced after write")
		w.removePending(opID)
		w.d.Log.Warn("update replaced after write", "client", req.Client, "path", req.Path, "operation_id", opID)
		return UpdateResult{}, opID, w.conflict(ctx, req, now, opID, data, info.ETag, err == nil, true)
	}
	w.d.Log.Warn("update verification failed", "path", req.Path, "operation_id", opID, "error", err.Error())
	return w.applied(ctx, req, res, next, putETag), opID, nil
}

// applied records a written update in the journal, history and local state.
func (w *Writer) applied(ctx context.Context, req UpdateRequest, res UpdateResult, next []byte, etag string) UpdateResult {
	w.setState(ctx, res.OperationID, index.OpApplied, "")
	w.removePending(res.OperationID)
	if err := w.d.Local.ApplyLocal(ctx, req.Path, next, etag); err != nil {
		w.d.Log.Warn("local apply failed", "path", req.Path, "operation_id", res.OperationID, "error", err.Error())
	}
	w.d.Log.Info("note updated", "client", req.Client, "path", req.Path, "operation_id", res.OperationID, "atomic_update", res.Atomic)
	return res
}

// fetch reads key with a fresh timeout. ok is false when the content is
// unknown.
func (w *Writer) fetch(key string) ([]byte, storage.ObjectInfo, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), w.cfg.RequestTimeout)
	defer cancel()
	data, info, err := w.d.Storage.Get(ctx, key, w.cfg.MaxNoteSize)
	if err != nil {
		return nil, storage.ObjectInfo{}, false
	}
	return data, info, true
}

// conflict saves a conflict copy of req and, when the current content is
// known, applies it locally so the next read returns the current revision.
func (w *Writer) conflict(ctx context.Context, req UpdateRequest, now time.Time, opID string, current []byte, etag string, known, replaced bool) error {
	ce := &ConflictError{Replaced: replaced}
	if known {
		ce.Current = index.ContentHash(current)
	}
	if suffix, err := w.randHex(8); err != nil {
		w.d.Log.Warn("conflict copy failed", "path", req.Path, "error", err.Error())
	} else {
		r := history.Record{
			Kind: history.KindConflict, ID: "cf_" + suffix, Path: req.Path,
			ExpectedRevision: req.ExpectedRevision, CurrentRevision: ce.Current, OperationID: opID,
			Client: req.Client, Tool: req.Tool, CreatedAt: now.UTC().Format(time.RFC3339),
		}
		if req.Input != nil {
			r.Input, err = json.Marshal(req.Input)
		}
		if err == nil {
			err = w.d.History.SaveConflict(r)
		}
		if err != nil {
			w.d.Log.Warn("conflict copy failed", "path", req.Path, "error", err.Error())
		} else {
			ce.ConflictID = r.ID
		}
	}
	if known {
		if err := w.d.Local.ApplyLocal(ctx, req.Path, current, etag); err != nil {
			w.d.Log.Warn("local apply failed", "path", req.Path, "operation_id", opID, "error", err.Error())
		}
	}
	return ce
}

func (w *Writer) removePending(opID string) {
	if err := w.d.History.RemovePending(opID); err != nil {
		w.d.Log.Warn("pending copy removal failed", "operation_id", opID, "error", err.Error())
	}
}

// updateMetadata is the metadata of an update: md unchanged, except an
// existing mtime, which becomes now in decimal seconds.
func updateMetadata(md map[string]string, now time.Time) map[string]string {
	if len(md) == 0 {
		return nil
	}
	out := maps.Clone(md)
	if _, ok := out["mtime"]; ok {
		out["mtime"] = strconv.FormatFloat(float64(now.UnixMilli())/1000, 'f', 3, 64)
	}
	return out
}
