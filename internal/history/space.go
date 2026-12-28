package history

import (
	"errors"
	"fmt"
	"io/fs"
	"strings"
)

// The default maximums of the space conflict copies and backups take.
const (
	defaultMaxConflicts     = 1000
	defaultMaxConflictBytes = 64 << 20
	defaultMaxBackupBytes   = 1 << 30
)

// ErrFull means that one more copy would pass a maximum. Nothing was written.
var ErrFull = errors.New("history: no space left for this copy")

// used is the space taken on disk, as last counted and written since.
type used struct {
	conflicts                  int
	conflictBytes, backupBytes int64
}

// Measure counts the conflict copies and the bytes of conflicts/ and backups/
// on disk.
func (h *History) Measure() error {
	h.mu.Lock()
	defer h.mu.Unlock()
	conflicts, conflictBytes, err := h.size("conflicts")
	if err != nil {
		return err
	}
	_, backupBytes, err := h.size("backups")
	if err != nil {
		return err
	}
	h.used = used{conflicts: conflicts, conflictBytes: conflictBytes, backupBytes: backupBytes}
	return nil
}

// size returns the number of sidecars and the bytes of all files below dir. A
// missing folder is empty, and a file that disappears meanwhile is not counted.
func (h *History) size(dir string) (sidecars int, bytes int64, err error) {
	err = fs.WalkDir(h.root.FS(), dir, func(p string, d fs.DirEntry, err error) error {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil || d.IsDir() {
			return err
		}
		info, err := d.Info()
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if strings.HasSuffix(p, ".json") {
			sidecars++
		}
		bytes += info.Size()
		return nil
	})
	if err != nil {
		return 0, 0, fmt.Errorf("history: size of %s: %w", dir, err)
	}
	return sidecars, bytes, nil
}
