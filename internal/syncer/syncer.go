// Package syncer mirrors the eligible notes of the remote vault to local disk
// and keeps the index in step with them. It never changes remote objects;
// ApplyLocal records a write that the writer made.
package syncer

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/bart-sysf/vault-gate-mcp/internal/history"
	"github.com/bart-sysf/vault-gate-mcp/internal/index"
	"github.com/bart-sysf/vault-gate-mcp/internal/mirror"
	"github.com/bart-sysf/vault-gate-mcp/internal/storage"
	"github.com/bart-sysf/vault-gate-mcp/internal/vaultpath"
)

// StampLayout names the recovery-copy folder of a poll (UTC).
const StampLayout = history.StampLayout

// Config holds the synchronization settings.
type Config struct {
	Prefix              string
	Exclude             []string
	MaxNoteSize         int64
	DownloadConcurrency int
	GuardPercentage     int
	GuardMinNotes       int
	PollInterval        time.Duration
}

// Deps are the components the syncer works on.
type Deps struct {
	Storage storage.Storage
	Mirror  *mirror.Mirror
	History *history.History
	Index   *index.Index
	Log     *slog.Logger
	Now     func() time.Time // time.Now in production
}

// Syncer runs polls. Only one poll runs at a time.
type Syncer struct {
	cfg   Config
	d     Deps
	ready atomic.Bool
	mu    sync.Mutex // serializes Poll, Reconcile and ApplyLocal

	afterPoll func(context.Context)
}

// ReconcileResult counts what Reconcile did.
type ReconcileResult struct {
	Indexed     int
	Removed     int
	DeletedRows int
	Unchanged   int
	Reindexed   int // unchanged files whose metadata was re-extracted
}

// PollResult counts what a poll did.
type PollResult struct {
	Outcome         string
	Downloaded      int
	MetadataUpdated int
	Unchanged       int
	Deleted         int
	Removed         int
	Skipped         int
	Failed          int
	GuardTripped    bool
}

// New creates a Syncer and initializes Ready from the persisted sync status.
func New(ctx context.Context, cfg Config, d Deps) (*Syncer, error) {
	if d.Storage == nil || d.Mirror == nil || d.History == nil || d.Index == nil || d.Log == nil {
		return nil, errors.New("syncer: missing dependency")
	}
	if cfg.DownloadConcurrency < 1 || cfg.MaxNoteSize < 1 || cfg.PollInterval <= 0 {
		return nil, errors.New("syncer: download concurrency, maximum note size and poll interval must be positive")
	}
	if d.Now == nil {
		d.Now = time.Now
	}
	st, err := d.Index.Status(ctx)
	if err != nil {
		return nil, err
	}
	s := &Syncer{cfg: cfg, d: d}
	s.ready.Store(st.InitialSyncCompletedAt != nil)
	return s, nil
}

// Ready reports whether an initial synchronization has ever completed.
func (s *Syncer) Ready() bool { return s.ready.Load() }

// SetAfterPoll sets a hook that Run calls after every poll. Call it before
// Run.
func (s *Syncer) SetAfterPoll(fn func(context.Context)) { s.afterPoll = fn }

// ApplyLocal writes data to the mirror and indexes it as synced with the
// given remote ETag, after the writer stored it at rel. It waits for a
// running poll. The remote last-modified time stays unknown, so the next poll
// fetches the object once and, finding the same content, only updates the
// remote metadata.
func (s *Syncer) ApplyLocal(ctx context.Context, rel string, data []byte, etag string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.d.Mirror.Write(rel, data); err != nil {
		return fmt.Errorf("syncer: apply %q: %w", rel, err)
	}
	n := index.Note{
		Path:               rel,
		ContentHash:        index.ContentHash(data),
		SizeBytes:          int64(len(data)),
		RemoteETag:         etag,
		RemoteLastModified: "",
		RemoteSize:         int64(len(data)),
		IndexedAt:          s.d.Now(),
		SyncState:          index.StateSynced,
	}
	if err := s.d.Index.UpsertNote(ctx, n, string(data)); err != nil {
		return fmt.Errorf("syncer: apply %q: %w", rel, err)
	}
	return nil
}

// Run polls immediately, then waits PollInterval after each poll ends. After
// every poll it calls the SetAfterPoll hook. It returns when ctx is done,
// after the running poll has stopped.
func (s *Syncer) Run(ctx context.Context) {
	for {
		if _, err := s.Poll(ctx); err != nil && ctx.Err() == nil {
			s.d.Log.Warn("sync failed", "error", err.Error())
		}
		if s.afterPoll != nil && ctx.Err() == nil {
			s.afterPoll(ctx)
		}
		t := time.NewTimer(s.cfg.PollInterval)
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-t.C:
		}
	}
}

// Reconcile brings the index in line with the mirror without contacting
// storage. Ineligible files are removed, new or changed files are indexed as
// unverified, and rows without a file are deleted. Unchanged files whose
// metadata is older than index.MetadataVersion get it re-extracted.
func (s *Syncer) Reconcile(ctx context.Context) (ReconcileResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var res ReconcileResult
	rows, err := s.d.Index.Notes(ctx)
	if err != nil {
		return res, err
	}
	type file struct {
		path string
		size int64
	}
	var files []file
	if err := s.d.Mirror.Walk(func(p string, size int64) error {
		files = append(files, file{p, size})
		return nil
	}); err != nil {
		return res, err
	}
	seen := make(map[string]bool, len(files))
	for _, f := range files {
		if err := ctx.Err(); err != nil {
			return res, err
		}
		eligible := vaultpath.Classify(f.path, s.cfg.Exclude) == vaultpath.Eligible && f.size <= s.cfg.MaxNoteSize
		var data []byte
		if eligible {
			if data, err = s.d.Mirror.Read(f.path); err != nil {
				return res, err
			}
			eligible = int64(len(data)) <= s.cfg.MaxNoteSize && utf8.Valid(data)
		}
		if !eligible {
			if err := s.removeLocal(ctx, f.path, rows); err != nil {
				return res, err
			}
			seen[f.path] = true
			res.Removed++
			continue
		}
		seen[f.path] = true
		hash := index.ContentHash(data)
		if row, ok := rows[f.path]; ok && row.ContentHash == hash {
			if row.MetadataVersion < index.MetadataVersion {
				if err := s.d.Index.ReindexMetadata(ctx, f.path, string(data)); err != nil {
					return res, err
				}
				res.Reindexed++
			} else {
				res.Unchanged++
			}
			continue
		}
		n := index.Note{
			Path:        f.path,
			ContentHash: hash,
			SizeBytes:   int64(len(data)),
			RemoteSize:  -1,
			IndexedAt:   s.d.Now(),
			SyncState:   index.StateUnverified,
		}
		if err := s.d.Index.UpsertNote(ctx, n, string(data)); err != nil {
			return res, err
		}
		res.Indexed++
	}
	for p := range rows {
		if seen[p] {
			continue
		}
		if err := s.d.Index.DeleteNote(ctx, p); err != nil {
			return res, err
		}
		res.DeletedRows++
	}
	s.d.Log.Info("index reconciled", "indexed", res.Indexed, "removed", res.Removed,
		"deleted_rows", res.DeletedRows, "unchanged", res.Unchanged, "reindexed", res.Reindexed)
	return res, nil
}

// removeLocal removes a mirror file and its row, if any, without a recovery
// copy.
func (s *Syncer) removeLocal(ctx context.Context, p string, rows map[string]index.Note) error {
	if err := s.d.Mirror.Remove(p); err != nil {
		return err
	}
	if _, ok := rows[p]; ok {
		return s.d.Index.DeleteNote(ctx, p)
	}
	return nil
}

// skip is one object skipped in this poll.
type skip struct {
	obj    storage.Object
	reason string
}

// remoteMeta is the listing metadata as stored in rows.
type remoteMeta struct {
	etag         string
	lastModified string
	size         int64
}

func metaOf(o storage.Object) remoteMeta {
	return remoteMeta{
		etag:         o.ETag,
		lastModified: o.LastModified.UTC().Truncate(time.Second).Format(time.RFC3339),
		size:         o.Size,
	}
}

type job struct {
	rel string
	obj storage.Object
	row *index.Note
}

type resultKind int

const (
	written resultKind = iota
	metaOnly
	skipped
	failed
)

type result struct {
	job
	kind   resultKind
	reason string
	data   []byte
	err    error
}

// Poll runs one synchronization. Outcomes are recorded in the index; the
// returned error is for cancellation and local failures only.
func (s *Syncer) Poll(ctx context.Context) (res PollResult, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	defer func() {
		if err != nil && ctx.Err() != nil {
			err = ctx.Err() // a stop request, not a local failure
		}
	}()
	began := time.Now()
	start := s.d.Now()

	// (1) List everything.
	var objs []storage.Object
	listErr := s.d.Storage.List(ctx, s.cfg.Prefix, func(o storage.Object) error {
		if !strings.HasPrefix(o.Key, s.cfg.Prefix) {
			return fmt.Errorf("syncer: listing returned key %q outside the prefix", o.Key)
		}
		objs = append(objs, o)
		return nil
	})
	if listErr != nil {
		if err := ctx.Err(); err != nil {
			return res, err
		}
		res.Outcome = index.OutcomeListingFailed
		if err := s.d.Index.RecordPoll(ctx, index.PollRecord{At: s.d.Now(), Outcome: res.Outcome, Error: listErr.Error()}); err != nil {
			return res, err
		}
		s.d.Log.Warn("sync failed", "error", listErr.Error())
		return res, nil
	}

	// (2) Classify and resolve path conflicts.
	listed := make(map[string]storage.Object, len(objs))
	eligible := map[string]storage.Object{}
	skips := map[string]skip{}
	for _, o := range objs {
		listed[o.Key] = o
		rel := o.Key[len(s.cfg.Prefix):]
		switch vaultpath.Classify(rel, s.cfg.Exclude) {
		case vaultpath.Excluded:
			s.d.Log.Debug("object excluded", "key", strconv.Quote(o.Key))
		case vaultpath.InvalidPath:
			skips[o.Key] = skip{o, index.ReasonInvalidPath}
		default:
			if o.Size > s.cfg.MaxNoteSize {
				skips[o.Key] = skip{o, index.ReasonTooLarge}
				continue
			}
			eligible[rel] = o
		}
	}
	var conflicts []string
	for rel := range eligible {
		for dir := parent(rel); dir != ""; dir = parent(dir) {
			if _, ok := eligible[dir]; ok {
				conflicts = append(conflicts, rel)
				break
			}
		}
	}
	for _, rel := range conflicts {
		o := eligible[rel]
		delete(eligible, rel)
		skips[o.Key] = skip{o, index.ReasonPathConflict}
	}

	// (3) Removals: ineligible rows, then deletions behind the guard.
	rows, err := s.d.Index.Notes(ctx)
	if err != nil {
		return res, err
	}
	// Removals finish their row once the file is gone, even while stopping.
	rctx := context.WithoutCancel(ctx)
	n := len(rows)
	var deletions []string
	for p := range rows {
		if _, ok := eligible[p]; ok {
			continue
		}
		if _, ok := listed[s.cfg.Prefix+p]; ok {
			if err := s.removeLocal(rctx, p, rows); err != nil {
				return res, err
			}
			delete(rows, p)
			res.Removed++
			continue
		}
		deletions = append(deletions, p)
	}
	d := len(deletions)
	res.GuardTripped = (len(objs) == 0 && n > 0) ||
		(d > s.cfg.GuardMinNotes && d*100 > s.cfg.GuardPercentage*n)
	if res.GuardTripped {
		s.d.Log.Error("deletion guard tripped", "deleted", d, "mirrored", n)
	} else {
		stamp := start.UTC().Format(StampLayout)
		for _, p := range deletions {
			if err := s.deleteNote(rctx, stamp, p); err != nil {
				return res, err
			}
			delete(rows, p)
			res.Deleted++
		}
	}

	// (4) Fetch new and changed notes.
	prevSkips, err := s.d.Index.Skipped(ctx)
	if err != nil {
		return res, err
	}
	var jobs []job
	for rel, o := range eligible {
		m := metaOf(o)
		if row, ok := rows[rel]; ok {
			if row.RemoteETag == m.etag && row.RemoteLastModified == m.lastModified && row.RemoteSize == m.size {
				res.Unchanged++
				continue
			}
			jobs = append(jobs, job{rel: rel, obj: o, row: &row})
			continue
		}
		if prev, ok := prevSkips[o.Key]; ok && prev.Reason == index.ReasonInvalidUTF8 && sameMeta(prev, m) {
			skips[o.Key] = skip{o, index.ReasonInvalidUTF8}
			continue
		}
		jobs = append(jobs, job{rel: rel, obj: o})
	}
	if err := s.fetch(ctx, jobs, &res, skips, rows); err != nil {
		return res, err
	}
	if err := ctx.Err(); err != nil {
		return res, err
	}

	// (5) Skipped objects.
	if err := s.recordSkips(ctx, prevSkips, skips); err != nil {
		return res, err
	}
	res.Skipped = len(skips)

	// (6) Outcome.
	rec := index.PollRecord{At: s.d.Now()}
	switch {
	case res.GuardTripped:
		rec.Outcome, rec.Error = index.OutcomeGuardTripped, "deletion_guard"
	case res.Failed > 0:
		rec.Outcome, rec.Error = index.OutcomePartial, fmt.Sprintf("download_failed: %d notes", res.Failed)
	default:
		rec.Outcome = index.OutcomeSuccess
	}
	res.Outcome = rec.Outcome
	if err := s.d.Index.RecordPoll(ctx, rec); err != nil {
		return res, err
	}
	if rec.Outcome != index.OutcomeSuccess {
		s.d.Log.Warn("sync failed", "error", rec.Error)
		return res, nil
	}
	s.ready.Store(true)
	s.d.Log.Info("sync completed",
		"downloaded", res.Downloaded,
		"metadata_updated", res.MetadataUpdated,
		"unchanged", res.Unchanged,
		"deleted", res.Deleted,
		"removed", res.Removed,
		"skipped", res.Skipped,
		"duration_ms", time.Since(began).Milliseconds())
	return res, nil
}

// deleteNote keeps a recovery copy of a remotely deleted note, then removes
// its file and row.
func (s *Syncer) deleteNote(ctx context.Context, stamp, p string) error {
	data, err := s.d.Mirror.Read(p)
	switch {
	case err == nil:
		if err := s.d.History.SaveRemoved(stamp, p, data); err != nil {
			return err
		}
	case !errors.Is(err, fs.ErrNotExist):
		return err
	}
	if err := s.d.Mirror.Remove(p); err != nil {
		return err
	}
	return s.d.Index.DeleteNote(ctx, p)
}

// fetch downloads jobs with a bounded worker pool. Workers write mirror files;
// this goroutine performs every index write.
func (s *Syncer) fetch(ctx context.Context, jobs []job, res *PollResult, skips map[string]skip, rows map[string]index.Note) error {
	if len(jobs) == 0 {
		return nil
	}
	// Stop fetching after a local error: further files would be written
	// without their rows.
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	jobc := make(chan job)
	results := make(chan result)
	var wg sync.WaitGroup
	for range min(s.cfg.DownloadConcurrency, len(jobs)) {
		wg.Go(func() {
			for j := range jobc {
				results <- s.download(ctx, j)
			}
		})
	}
	go func() {
		defer close(jobc)
		for _, j := range jobs {
			select {
			case jobc <- j:
			case <-ctx.Done():
				return
			}
		}
	}()
	go func() {
		wg.Wait()
		close(results)
	}()

	var firstErr error
	for r := range results {
		if firstErr != nil {
			continue // drain so the workers can finish
		}
		if firstErr = s.apply(ctx, r, res, skips, rows); firstErr != nil {
			cancel()
		}
	}
	return firstErr
}

func (s *Syncer) download(ctx context.Context, j job) result {
	r := result{job: j}
	data, _, err := s.d.Storage.Get(ctx, j.obj.Key, s.cfg.MaxNoteSize)
	switch {
	case errors.Is(err, storage.ErrTooLarge):
		r.kind, r.reason = skipped, index.ReasonTooLarge
		return r
	case err != nil:
		r.kind, r.err = failed, err
		return r
	case !utf8.Valid(data):
		r.kind, r.reason = skipped, index.ReasonInvalidUTF8
		return r
	}
	hash := index.ContentHash(data)
	if j.row != nil && j.row.ContentHash == hash {
		r.kind = metaOnly
		return r
	}
	if err := s.d.Mirror.Write(j.rel, data); err != nil {
		if errors.Is(err, mirror.ErrPathConflict) {
			r.kind, r.reason = skipped, index.ReasonPathConflict
			return r
		}
		r.kind, r.err = failed, err
		return r
	}
	r.kind, r.data = written, data
	return r
}

func (s *Syncer) apply(ctx context.Context, r result, res *PollResult, skips map[string]skip, rows map[string]index.Note) error {
	// A file already written is indexed even while the poll is stopping, so
	// the mirror and the index stay in step.
	ictx := context.WithoutCancel(ctx)
	m := metaOf(r.obj)
	switch r.kind {
	case written:
		n := index.Note{
			Path:               r.rel,
			ContentHash:        index.ContentHash(r.data),
			SizeBytes:          int64(len(r.data)),
			RemoteETag:         m.etag,
			RemoteLastModified: m.lastModified,
			RemoteSize:         m.size,
			IndexedAt:          s.d.Now(),
			SyncState:          index.StateSynced,
		}
		if err := s.d.Index.UpsertNote(ictx, n, string(r.data)); err != nil {
			return err
		}
		res.Downloaded++
	case metaOnly:
		if err := s.d.Index.UpdateRemoteMeta(ictx, r.rel, m.etag, m.lastModified, m.size); err != nil {
			return err
		}
		res.MetadataUpdated++
	case skipped:
		skips[r.obj.Key] = skip{r.obj, r.reason}
		if _, ok := rows[r.rel]; !ok {
			return nil
		}
		// A mirrored note that is no longer usable leaves the mirror and the
		// index. On a path conflict the file is not where the row says, so
		// only the row goes.
		var err error
		if r.reason == index.ReasonPathConflict {
			err = s.d.Index.DeleteNote(ictx, r.rel)
		} else {
			err = s.removeLocal(ictx, r.rel, rows)
		}
		if err != nil {
			return err
		}
		delete(rows, r.rel)
		res.Removed++
	case failed:
		if ctx.Err() != nil {
			return nil // cancellation, not a download failure
		}
		s.d.Log.Warn("note download failed", "key", strconv.Quote(r.obj.Key), "error", r.err.Error())
		res.Failed++
	}
	return nil
}

// recordSkips stores this poll's skips, warning only about new or changed
// ones, and deletes skip rows for keys that are gone, eligible or excluded.
func (s *Syncer) recordSkips(ctx context.Context, prev map[string]index.Skipped, skips map[string]skip) error {
	for key, sk := range skips {
		m := metaOf(sk.obj)
		if old, ok := prev[key]; ok && old.Reason == sk.reason && sameMeta(old, m) {
			continue
		}
		err := s.d.Index.PutSkipped(ctx, index.Skipped{
			Key:                key,
			Reason:             sk.reason,
			RemoteETag:         m.etag,
			RemoteLastModified: m.lastModified,
			RemoteSize:         m.size,
			SeenAt:             s.d.Now(),
		})
		if err != nil {
			return err
		}
		s.d.Log.Warn("note skipped", "key", strconv.Quote(key), "reason", sk.reason)
	}
	for key := range prev {
		if _, ok := skips[key]; ok {
			continue
		}
		if err := s.d.Index.DeleteSkipped(ctx, key); err != nil {
			return err
		}
	}
	return nil
}

func sameMeta(s index.Skipped, m remoteMeta) bool {
	return s.RemoteETag == m.etag && s.RemoteLastModified == m.lastModified && s.RemoteSize == m.size
}

// parent returns the parent folder of a slash path, or "" at the root.
func parent(p string) string {
	i := strings.LastIndexByte(p, '/')
	if i < 0 {
		return ""
	}
	return p[:i]
}
