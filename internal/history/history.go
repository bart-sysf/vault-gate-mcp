// Package history stores local copies of notes outside the mirror.
package history

import (
	"fmt"
	"io/fs"
	"os"
	"path"
	"sync"
)

// History is the history directory.
type History struct {
	// The maximums of conflict copies and backups. Change them only before
	// first use.
	MaxConflicts     int
	MaxConflictBytes int64
	MaxBackupBytes   int64

	root *os.Root
	mu   sync.Mutex // guards used and the folders it counts
	used used
}

// Open opens the history directory dir.
func Open(dir string) (*History, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, fmt.Errorf("history: %w", err)
	}
	h := &History{
		root:         root,
		MaxConflicts: defaultMaxConflicts, MaxConflictBytes: defaultMaxConflictBytes, MaxBackupBytes: defaultMaxBackupBytes,
	}
	if err := h.Measure(); err != nil {
		_ = root.Close()
		return nil, err
	}
	return h, nil
}

// Close releases the history directory.
func (h *History) Close() error { return h.root.Close() }

// SaveRemoved writes data to removed/<stamp>/<p> with directories 0700 and
// the file 0600. It keeps the copy of a note that was deleted remotely.
func (h *History) SaveRemoved(stamp, p string, data []byte) error {
	name := path.Join("removed", stamp, p)
	if !fs.ValidPath(p) || !fs.ValidPath(stamp) || path.Dir(name) == "." {
		return fmt.Errorf("history: invalid path %q", name)
	}
	return h.write(name, data)
}

// write stores data at name with directories 0700 and the file 0600, synced
// to disk.
func (h *History) write(name string, data []byte) error {
	if err := h.root.MkdirAll(path.Dir(name), 0o700); err != nil {
		return fmt.Errorf("history: save %q: %w", name, err)
	}
	f, err := h.root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return fmt.Errorf("history: save %q: %w", name, err)
	}
	_, werr := f.Write(data)
	if werr == nil {
		werr = f.Sync()
	}
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	if werr != nil {
		return fmt.Errorf("history: save %q: %w", name, werr)
	}
	return nil
}
