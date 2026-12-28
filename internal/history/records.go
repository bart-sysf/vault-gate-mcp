package history

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"slices"
	"strings"
	"time"
)

// StampLayout is the UTC time stamp in history file and folder names.
const StampLayout = "20060102T150405Z"

// Record kinds.
const (
	KindBackup   = "backup"
	KindPending  = "pending"
	KindConflict = "conflict"
)

// Record is one sidecar. Unused fields are omitted.
type Record struct {
	Kind             string          `json:"kind"`                        // "backup", "pending" or "conflict"
	ID               string          `json:"id,omitempty"`                // conflict id (conflicts only)
	Path             string          `json:"path"`                        // vault path of the note
	Revision         string          `json:"revision,omitempty"`          // backup: the saved content; pending: the new content
	BaseRevision     string          `json:"base_revision,omitempty"`     // pending only
	ExpectedRevision string          `json:"expected_revision,omitempty"` // conflict only
	CurrentRevision  string          `json:"current_revision,omitempty"`  // conflict only, when known
	RemoteETag       string          `json:"remote_etag,omitempty"`       // backup only
	OperationID      string          `json:"operation_id,omitempty"`
	Client           string          `json:"client"`
	Tool             string          `json:"tool"`
	Input            json.RawMessage `json:"input,omitempty"` // conflict only: the tool input
	CreatedAt        string          `json:"created_at"`      // RFC 3339 UTC, seconds
	File             string          `json:"file,omitempty"`  // set by List only
}

// stamp is r.CreatedAt in StampLayout.
func (r Record) stamp() (string, error) {
	t, err := time.Parse(time.RFC3339, r.CreatedAt)
	if err != nil {
		return "", fmt.Errorf("history: created_at: %w", err)
	}
	return t.UTC().Format(StampLayout), nil
}

// validID reports whether id can be one path element.
func validID(id string) bool {
	return id != "" && fs.ValidPath(id) && !strings.Contains(id, "/")
}

// sidecar is the JSON of r with a trailing newline.
func sidecar(r Record) ([]byte, error) {
	r.File = ""
	b, err := json.Marshal(r)
	if err != nil {
		return nil, fmt.Errorf("history: encode record: %w", err)
	}
	return append(b, '\n'), nil
}

// savePair writes data to base+".md", then r to base+".json", so a sidecar
// always has its content file.
func (h *History) savePair(base string, r Record, data []byte) error {
	js, err := sidecar(r)
	if err != nil {
		return err
	}
	if err := h.write(base+".md", data); err != nil {
		return err
	}
	return h.write(base+".json", js)
}

// SaveBackup writes data, the content before an update, to
// backups/<r.Path>/<stamp>-<r.OperationID>.md with its sidecar beside it. It
// returns ErrFull when both don't fit.
func (h *History) SaveBackup(r Record, data []byte) error {
	st, err := r.stamp()
	if err != nil {
		return err
	}
	if !fs.ValidPath(r.Path) || r.Path == "." || !validID(r.OperationID) {
		return fmt.Errorf("history: invalid backup path %q or operation %q", r.Path, r.OperationID)
	}
	js, err := sidecar(r)
	if err != nil {
		return err
	}
	size := int64(len(data) + len(js))
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.used.backupBytes+size > h.MaxBackupBytes {
		return ErrFull
	}
	if err := h.savePair(path.Join("backups", r.Path, st+"-"+r.OperationID), r, data); err != nil {
		return err
	}
	h.used.backupBytes += size
	return nil
}

// SavePending writes data, the content of an update in flight, to
// pending/<r.OperationID>.md with its sidecar beside it.
func (h *History) SavePending(r Record, data []byte) error {
	if !validID(r.OperationID) {
		return fmt.Errorf("history: invalid operation %q", r.OperationID)
	}
	return h.savePair(path.Join("pending", r.OperationID), r, data)
}

// RemovePending deletes the pending copy of operation opID. Missing files
// are not an error.
func (h *History) RemovePending(opID string) error {
	if !validID(opID) {
		return fmt.Errorf("history: invalid operation %q", opID)
	}
	for _, ext := range []string{".md", ".json"} {
		name := path.Join("pending", opID+ext)
		if err := h.root.Remove(name); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("history: remove %q: %w", name, err)
		}
	}
	return nil
}

// SaveConflict writes r to conflicts/<stamp>-<r.ID>.json. It returns ErrFull
// when one more copy doesn't fit.
func (h *History) SaveConflict(r Record) error {
	st, err := r.stamp()
	if err != nil {
		return err
	}
	if !validID(r.ID) {
		return fmt.Errorf("history: invalid conflict id %q", r.ID)
	}
	js, err := sidecar(r)
	if err != nil {
		return err
	}
	size := int64(len(js))
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.used.conflicts >= h.MaxConflicts || h.used.conflictBytes+size > h.MaxConflictBytes {
		return ErrFull
	}
	if err := h.write(path.Join("conflicts", st+"-"+r.ID+".json"), js); err != nil {
		return err
	}
	h.used.conflicts++
	h.used.conflictBytes += size
	return nil
}

// PruneBackups deletes the backup pairs whose stamp is before cutoff, except
// the newest keep pairs of each note, then removes the folders it emptied.
// It returns the number of pairs deleted.
func (h *History) PruneBackups(cutoff time.Time, keep int) (int, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	groups := map[string][]string{} // folder → sidecar names
	err := fs.WalkDir(h.root.FS(), "backups", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Type().IsRegular() && strings.HasSuffix(p, ".json") {
			groups[path.Dir(p)] = append(groups[path.Dir(p)], path.Base(p))
		}
		return nil
	})
	if errors.Is(err, fs.ErrNotExist) {
		if _, serr := h.root.Stat("backups"); errors.Is(serr, fs.ErrNotExist) {
			return 0, nil
		}
	}
	if err != nil {
		return 0, fmt.Errorf("history: prune backups: %w", err)
	}

	deleted := 0
	var touched []string
	for _, dir := range slices.Sorted(maps.Keys(groups)) {
		names := groups[dir]
		slices.Sort(names) // the stamp prefix sorts by time
		if len(names) <= keep {
			continue
		}
		for _, name := range names[:len(names)-keep] {
			stamp, _, ok := strings.Cut(name, "-")
			t, err := time.Parse(StampLayout, stamp)
			if !ok || err != nil || !t.Before(cutoff) {
				continue
			}
			base := path.Join(dir, strings.TrimSuffix(name, ".json"))
			for _, ext := range []string{".md", ".json"} {
				if err := h.root.Remove(base + ext); err != nil && !errors.Is(err, fs.ErrNotExist) {
					return deleted, fmt.Errorf("history: prune %q: %w", base+ext, err)
				}
			}
			deleted++
			if len(touched) == 0 || touched[len(touched)-1] != dir {
				touched = append(touched, dir)
			}
		}
	}
	for _, dir := range touched {
		if err := h.removeEmpty(dir); err != nil {
			return deleted, err
		}
	}
	return deleted, nil
}

// removeEmpty removes dir and its parents below backups/ while they are
// empty.
func (h *History) removeEmpty(dir string) error {
	for ; dir != "backups" && dir != "."; dir = path.Dir(dir) {
		entries, err := fs.ReadDir(h.root.FS(), dir)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return fmt.Errorf("history: prune %q: %w", dir, err)
		}
		if len(entries) > 0 {
			return nil
		}
		if err := h.root.Remove(dir); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("history: prune %q: %w", dir, err)
		}
	}
	return nil
}

// FileError is a sidecar List could not read or decode.
type FileError struct {
	File string // relative to the history directory
	Err  error
}

func (e *FileError) Error() string { return e.File + ": " + e.Err.Error() }
func (e *FileError) Unwrap() error { return e.Err }

// List reads every backup, pending and conflict sidecar under dir, sorted by
// created_at, then file. File is the content file relative to dir for
// backups and pending copies. Sidecars that can't be read or decoded are
// returned as *FileError problems and skipped. A missing dir or subdirectory
// has no entries. List never writes.
func List(dir string) ([]Record, []error, error) {
	root, err := os.OpenRoot(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, fmt.Errorf("history: %w", err)
	}
	defer root.Close()
	fsys := root.FS()

	var recs []Record
	var problems []error
	for _, sub := range []struct{ dir, kind string }{
		{"backups", KindBackup}, {"pending", KindPending}, {"conflicts", KindConflict},
	} {
		if _, err := fs.Stat(fsys, sub.dir); errors.Is(err, fs.ErrNotExist) {
			continue
		}
		err := fs.WalkDir(fsys, sub.dir, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() || !strings.HasSuffix(p, ".json") {
				return nil
			}
			data, err := fs.ReadFile(fsys, p)
			if err != nil {
				problems = append(problems, &FileError{File: p, Err: err})
				return nil
			}
			var r Record
			if err := json.Unmarshal(data, &r); err != nil {
				problems = append(problems, &FileError{File: p, Err: err})
				return nil
			}
			if r.Kind != sub.kind {
				problems = append(problems, &FileError{File: p, Err: fmt.Errorf("kind %q, want %q", r.Kind, sub.kind)})
				return nil
			}
			r.File = ""
			if sub.kind != KindConflict {
				r.File = strings.TrimSuffix(p, ".json") + ".md"
			}
			recs = append(recs, r)
			return nil
		})
		if err != nil {
			return nil, problems, fmt.Errorf("history: list %s: %w", sub.dir, err)
		}
	}
	slices.SortStableFunc(recs, func(a, b Record) int {
		return cmp.Or(cmp.Compare(a.CreatedAt, b.CreatedAt), cmp.Compare(a.File, b.File))
	})
	return recs, problems, nil
}
