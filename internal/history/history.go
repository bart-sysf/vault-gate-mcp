// Package history stores local copies of notes outside the mirror.
package history

import (
	"fmt"
	"io/fs"
	"os"
	"path"
)

// History is the history directory.
type History struct {
	root *os.Root
}

// Open opens the history directory dir.
func Open(dir string) (*History, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, fmt.Errorf("history: %w", err)
	}
	return &History{root: root}, nil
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
