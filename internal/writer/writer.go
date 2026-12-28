// Package writer creates and updates notes in the remote vault. A create
// never overwrites an existing object: it is conditional on the key being
// free, using the strongest guarantee the storage offers. An update names the
// revision it is based on, backs up the previous content first, and uses
// If-Match when the storage supports conditional overwrites. Each PUT attempt
// is journaled first, so a write whose outcome is unknown is recorded as
// uncertain and resolved after later polls instead of being guessed.
package writer

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/bart-sysf/vault-gate-mcp/internal/history"
	"github.com/bart-sysf/vault-gate-mcp/internal/index"
	"github.com/bart-sysf/vault-gate-mcp/internal/storage"
	"github.com/bart-sysf/vault-gate-mcp/internal/vaultpath"
)

// maxCandidates is the number of generated names tried before giving up.
const maxCandidates = 3

const contentType = "text/markdown; charset=utf-8"

// LocalApplier records a created note in the mirror and the index.
type LocalApplier interface {
	ApplyLocal(ctx context.Context, rel string, data []byte, etag string) error
}

// Config holds the writer settings.
type Config struct {
	Prefix         string
	Exclude        []string
	MaxNoteSize    int64
	RequestTimeout time.Duration
	RetentionDays  int
	// MinimumRevisions is the number of backups per note pruning keeps.
	MinimumRevisions int
	ProbeEnabled     bool // at least one client can write
}

// Deps are the components the writer works with.
type Deps struct {
	Storage storage.Storage
	Index   *index.Index
	Local   LocalApplier
	Caps    *Capabilities
	History *history.History
	Log     *slog.Logger
	Now     func() time.Time // time.Now when nil
	Rand    io.Reader        // crypto/rand.Reader when nil
}

// Request is one create.
type Request struct {
	Client, Tool string
	Path         string // exact path; "" to generate from Folder and Base
	Folder       string
	Base         string // already CleanTitle'd
	Content      []byte
	CanWrite     func(rel string) bool
}

// Result is a successful create.
type Result struct {
	Path, Revision, OperationID string
	SizeBytes                   int64
	Atomic                      bool
}

var (
	ErrDenied      = errors.New("writer: path not writable")
	ErrExcluded    = errors.New("writer: path excluded from the mirror")
	ErrTooLarge    = errors.New("writer: content too large")
	ErrExists      = errors.New("writer: a note exists at the path")
	ErrUnavailable = errors.New("writer: storage unavailable for writing")
	ErrRejected    = errors.New("writer: storage rejected the write")
	ErrNoName      = errors.New("writer: no free name after 3 candidates")
)

// UncertainError means the write may or may not have been applied.
type UncertainError struct{ OperationID, Path string }

func (e *UncertainError) Error() string {
	return fmt.Sprintf("writer: outcome of operation %s at %q is uncertain", e.OperationID, e.Path)
}

// Error carries the path and operation of a failed Create. Every non-nil
// error from Create is an *Error (errors.Is/As reach the sentinels and
// *UncertainError through Unwrap). Path is the candidate the failure is
// about: for a generated name that failed before storage (ErrDenied,
// ErrExcluded, ErrTooLarge), the first candidate. OperationID is "" when no
// journal row was written.
type Error struct {
	Path, OperationID string
	Err               error
}

func (e *Error) Error() string { return e.Err.Error() }
func (e *Error) Unwrap() error { return e.Err }

// Writer creates notes. Creates are serialized.
type Writer struct {
	cfg Config
	d   Deps
	mu  sync.Mutex
}

// New creates a Writer and marks operations left pending by a previous
// process as uncertain.
func New(ctx context.Context, cfg Config, d Deps) (*Writer, error) {
	if d.Storage == nil || d.Index == nil || d.Local == nil || d.Caps == nil || d.History == nil || d.Log == nil {
		return nil, errors.New("writer: missing dependency")
	}
	if d.Now == nil {
		d.Now = time.Now
	}
	if d.Rand == nil {
		d.Rand = rand.Reader
	}
	n, err := d.Index.MarkPendingUncertain(ctx, d.Now())
	if err != nil {
		return nil, err
	}
	if n > 0 {
		d.Log.Warn("pending operations marked uncertain", "count", n)
	}
	return &Writer{cfg: cfg, d: d}, nil
}

// outcome is what one PUT attempt led to.
type outcome int

const (
	created  outcome = iota
	exists           // the key is taken
	conflict         // HTTP 409
	failure          // err is final
)

// Create stores req.Content at a free path. See the package comment.
func (w *Writer) Create(ctx context.Context, req Request) (Result, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	generated := req.Path == ""
	candidates := 1
	if generated {
		candidates = maxCandidates
	}
	var first string
	for i := range candidates {
		rel := req.Path
		if generated {
			suffix, err := w.randHex(4)
			if err != nil {
				return Result{}, &Error{Path: first, Err: err}
			}
			rel = req.Base + " " + suffix + ".md"
			if req.Folder != "" {
				rel = req.Folder + "/" + rel
			}
		}
		if i == 0 {
			first = rel
		}
		if err := w.check(ctx, req, rel); err != nil {
			if !generated {
				return Result{}, &Error{Path: rel, Err: err}
			}
			if errors.Is(err, ErrExists) {
				continue
			}
			return Result{}, &Error{Path: first, Err: err}
		}
		res, opID, err := w.put(ctx, req, rel, generated)
		if errors.Is(err, errNextCandidate) {
			continue
		}
		if err != nil {
			return Result{}, &Error{Path: rel, OperationID: opID, Err: err}
		}
		return res, nil
	}
	w.d.Log.Error("no free name for a generated note", "client", req.Client, "path", first)
	return Result{}, &Error{Path: first, Err: ErrNoName}
}

// errNextCandidate makes Create try the next generated name.
var errNextCandidate = errors.New("writer: next candidate")

// put runs the attempts at rel: one, plus a single retry on the same key
// after a 409 for an exact path.
func (w *Writer) put(ctx context.Context, req Request, rel string, generated bool) (Result, string, error) {
	for retried := false; ; retried = true {
		res, out, opID, err := w.attempt(ctx, req, rel)
		switch {
		case out == created:
			return res, opID, nil
		case out == failure:
			return Result{}, opID, err
		case generated:
			return Result{}, opID, errNextCandidate
		case out == exists:
			return Result{}, opID, ErrExists
		case retried: // a second 409
			return Result{}, opID, ErrRejected
		}
	}
}

// check runs the steps before storage: permission, eligibility (including a
// folder part that ends in ".md", and notes below rel), size, and an index row
// at rel.
func (w *Writer) check(ctx context.Context, req Request, rel string) error {
	if req.CanWrite == nil || !req.CanWrite(rel) {
		return ErrDenied
	}
	if vaultpath.Classify(rel, w.cfg.Exclude) != vaultpath.Eligible {
		return ErrExcluded
	}
	// A note at a folder above rel would make rel a path below a file. Every note
	// ends in ".md", so any such folder is refused, whether the note exists or not.
	if strings.Contains(rel, ".md/") {
		return ErrExcluded
	}
	// Notes below rel make it a folder, where no note can be created.
	folder := false
	if err := w.d.Index.EachNote(ctx, "", rel, true, func(index.Note) bool {
		folder = true
		return false
	}); err != nil {
		return err
	}
	if folder {
		return ErrExcluded
	}
	if int64(len(req.Content)) > w.cfg.MaxNoteSize {
		return ErrTooLarge
	}
	switch _, err := w.d.Index.NoteByPath(ctx, rel); {
	case err == nil:
		return ErrExists
	case !errors.Is(err, index.ErrNotFound):
		return err
	}
	return nil
}

// attempt makes one journaled PUT of req.Content at rel.
func (w *Writer) attempt(ctx context.Context, req Request, rel string) (Result, outcome, string, error) {
	capability, ok := w.d.Caps.Get()
	if !ok {
		return Result{}, failure, "", ErrUnavailable
	}
	key := w.cfg.Prefix + rel
	if capability == storage.CapNone {
		_, err := w.d.Storage.Head(ctx, key)
		switch {
		case err == nil:
			return Result{}, exists, "", nil
		case !errors.Is(err, storage.ErrNotFound):
			w.d.Log.Warn("existence check failed", "path", rel, "error", err.Error())
			return Result{}, failure, "", fmt.Errorf("%w: %v", ErrUnavailable, err)
		}
	}

	suffix, err := w.randHex(8)
	if err != nil {
		return Result{}, failure, "", err
	}
	opID := "op_" + suffix
	hash := index.ContentHash(req.Content)
	now := w.d.Now()
	op := index.Operation{
		ID: opID, Client: req.Client, Tool: req.Tool, Path: rel, ContentHash: hash,
		State: index.OpPending, CreatedAt: now, UpdatedAt: now,
	}
	if err := w.d.Index.InsertOperation(ctx, op); err != nil {
		return Result{}, failure, "", err
	}

	atomic := capability != storage.CapNone
	etag, err := w.d.Storage.Put(ctx, key, req.Content, storage.PutOptions{ContentType: contentType, IfNoneMatch: atomic})
	// The remote write may have happened, so the journal and local state are
	// updated even when the caller gives up.
	bctx := context.WithoutCancel(ctx)
	var se *storage.StatusError
	switch {
	case err == nil:
	case errors.Is(err, storage.ErrPreconditionFailed):
		w.setState(bctx, opID, index.OpFailed, "exists")
		return Result{}, exists, opID, nil
	case errors.Is(err, storage.ErrConditionalConflict):
		w.setState(bctx, opID, index.OpFailed, "conflict")
		return Result{}, conflict, opID, nil
	case errors.Is(err, storage.ErrNotFound):
		w.setState(bctx, opID, index.OpFailed, "not found")
		return Result{}, failure, opID, ErrRejected
	case errors.As(err, &se) && se.Code >= 400 && se.Code < 500:
		w.setState(bctx, opID, index.OpFailed, fmt.Sprintf("status %d", se.Code))
		return Result{}, failure, opID, ErrRejected
	default:
		var ok bool
		if _, etag, ok = w.readBack(key, hash); !ok {
			w.setState(bctx, opID, index.OpUncertain, shortError(err))
			w.d.Log.Warn("write outcome uncertain", "client", req.Client, "path", rel, "operation_id", opID, "error", err.Error())
			return Result{}, failure, opID, &UncertainError{OperationID: opID, Path: rel}
		}
	}

	w.setState(bctx, opID, index.OpApplied, "")
	if err := w.d.Local.ApplyLocal(bctx, rel, req.Content, etag); err != nil {
		w.d.Log.Warn("local apply failed", "path", rel, "operation_id", opID, "error", err.Error())
	}
	w.d.Log.Info("note created", "client", req.Client, "path", rel, "operation_id", opID, "atomic_create", atomic)
	return Result{
		Path: rel, Revision: hash, OperationID: opID,
		SizeBytes: int64(len(req.Content)), Atomic: atomic,
	}, created, opID, nil
}

// readBack reads key after an ambiguous PUT failure, with a fresh timeout
// independent of the caller. It returns the content and ETag when the stored
// content has the given hash.
func (w *Writer) readBack(key, hash string) ([]byte, string, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), w.cfg.RequestTimeout)
	defer cancel()
	data, info, err := w.d.Storage.Get(ctx, key, w.cfg.MaxNoteSize)
	if err != nil || index.ContentHash(data) != hash {
		return nil, "", false
	}
	return data, info.ETag, true
}

func (w *Writer) setState(ctx context.Context, id, state, errText string) {
	if err := w.d.Index.SetOperationState(ctx, id, state, errText, w.d.Now()); err != nil {
		w.d.Log.Warn("journal update failed", "operation_id", id, "state", state, "error", err.Error())
	}
}

func (w *Writer) randHex(n int) (string, error) {
	b := make([]byte, n)
	if _, err := io.ReadFull(w.d.Rand, b); err != nil {
		return "", fmt.Errorf("writer: random bytes: %w", err)
	}
	return hex.EncodeToString(b), nil
}

// shortError is the journal text of an ambiguous failure.
func shortError(err error) string {
	var se *storage.StatusError
	switch {
	case errors.As(err, &se):
		return fmt.Sprintf("status %d", se.Code)
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	case errors.Is(err, context.Canceled):
		return "canceled"
	}
	return "no response"
}

// AfterPoll resolves the capability when probing is enabled, then
// reconciles uncertain operations. The syncer calls it after every poll.
func (w *Writer) AfterPoll(ctx context.Context) {
	if w.cfg.ProbeEnabled {
		w.d.Caps.Resolve(ctx, w.d.Storage, w.cfg.Prefix+storage.ProbeKeySuffix, w.d.Log)
	}
	w.Reconcile(ctx)
	if ctx.Err() != nil {
		return
	}
	cutoff := w.d.Now().Add(-time.Duration(w.cfg.RetentionDays) * 24 * time.Hour)
	n, err := w.d.History.PruneBackups(cutoff, w.cfg.MinimumRevisions)
	if n > 0 {
		w.d.Log.Info("backups pruned", "count", n)
	}
	if err != nil {
		w.d.Log.Warn("backup pruning failed", "error", err.Error())
	}
	// Count again, so that files cleaned up by hand make room.
	if err := w.d.History.Measure(); err != nil {
		w.d.Log.Warn("history size check failed", "error", err.Error())
	}
}

// Reconcile checks every uncertain operation against storage, then deletes
// resolved operations older than the retention period.
func (w *Writer) Reconcile(ctx context.Context) {
	ops, err := w.d.Index.OperationsByState(ctx, index.OpUncertain)
	if err != nil {
		w.d.Log.Warn("operation reconcile failed", "error", err.Error())
		return
	}
	for _, op := range ops {
		if ctx.Err() != nil {
			return
		}
		state, errText := w.resolve(ctx, op)
		if state == "" {
			continue
		}
		if err := w.d.Index.SetOperationState(ctx, op.ID, state, errText, w.d.Now()); err != nil {
			w.d.Log.Warn("journal update failed", "operation_id", op.ID, "state", state, "error", err.Error())
			continue
		}
		if op.BaseHash != "" {
			w.removePending(op.ID)
		}
		w.d.Log.Info("operation resolved", "operation_id", op.ID, "path", op.Path, "state", state)
	}
	if ctx.Err() != nil {
		return
	}
	cutoff := w.d.Now().Add(-time.Duration(w.cfg.RetentionDays) * 24 * time.Hour)
	if _, err := w.d.Index.DeleteResolvedOperations(ctx, cutoff); err != nil {
		w.d.Log.Warn("operation retention failed", "error", err.Error())
	}
}

// resolve returns the new state of an uncertain operation, or "" to keep it.
// An update (op.BaseHash set) that finds its base content is handled like an
// absent object: not applied once the row is old enough.
func (w *Writer) resolve(ctx context.Context, op index.Operation) (state, errText string) {
	gctx, cancel := context.WithTimeout(ctx, w.cfg.RequestTimeout)
	defer cancel()
	data, _, err := w.d.Storage.Get(gctx, w.cfg.Prefix+op.Path, w.cfg.MaxNoteSize)
	switch {
	case err == nil && index.ContentHash(data) == op.ContentHash:
		return index.OpApplied, ""
	case err == nil && op.BaseHash != "" && index.ContentHash(data) == op.BaseHash:
		if w.d.Now().Sub(op.UpdatedAt) >= 2*w.cfg.RequestTimeout {
			return index.OpNotApplied, "unchanged"
		}
		return "", ""
	case err == nil, errors.Is(err, storage.ErrTooLarge):
		return index.OpNotApplied, "different content at path"
	case errors.Is(err, storage.ErrNotFound):
		if w.d.Now().Sub(op.UpdatedAt) >= 2*w.cfg.RequestTimeout {
			return index.OpNotApplied, "absent"
		}
		return "", ""
	default:
		w.d.Log.Debug("operation check failed", "operation_id", op.ID, "error", err.Error())
		return "", ""
	}
}
