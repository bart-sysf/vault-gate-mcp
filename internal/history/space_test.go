package history

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// filesBelow lists the files under dir/sub.
func filesBelow(t *testing.T, dir, sub string) []string {
	t.Helper()
	var out []string
	_ = filepath.WalkDir(filepath.Join(dir, sub), func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			out = append(out, p)
		}
		return nil
	})
	return out
}

func TestDefaultMaximums(t *testing.T) {
	h, _ := openHist(t)
	if h.MaxConflicts != 1000 || h.MaxConflictBytes != 64<<20 || h.MaxBackupBytes != 1<<30 {
		t.Errorf("maximums = %d, %d, %d", h.MaxConflicts, h.MaxConflictBytes, h.MaxBackupBytes)
	}
}

func TestConflictNumber(t *testing.T) {
	h, dir := openHist(t)
	h.MaxConflicts = 2
	_, _, r := designRecords()
	for _, id := range []string{"cf_a", "cf_b"} {
		r.ID = id
		if err := h.SaveConflict(r); err != nil {
			t.Fatal(err)
		}
	}
	r.ID = "cf_c"
	if err := h.SaveConflict(r); !errors.Is(err, ErrFull) {
		t.Errorf("third copy = %v, want ErrFull", err)
	}
	if n := len(filesBelow(t, dir, "conflicts")); n != 2 {
		t.Errorf("%d files, want 2", n)
	}
}

func TestConflictBytes(t *testing.T) {
	h, dir := openHist(t)
	_, _, r := designRecords()
	js, err := sidecar(r)
	if err != nil {
		t.Fatal(err)
	}
	h.MaxConflictBytes = int64(2 * len(js))
	for _, id := range []string{"cf_0011223344556601", "cf_0011223344556602"} {
		r.ID = id
		if err := h.SaveConflict(r); err != nil {
			t.Fatal(err)
		}
	}
	r.ID = "cf_0011223344556603"
	if err := h.SaveConflict(r); !errors.Is(err, ErrFull) {
		t.Errorf("third copy = %v, want ErrFull", err)
	}
	if n := len(filesBelow(t, dir, "conflicts")); n != 2 {
		t.Errorf("%d files, want 2", n)
	}
}

func TestBackupBytes(t *testing.T) {
	r, _, _ := designRecords()
	js, err := sidecar(r)
	if err != nil {
		t.Fatal(err)
	}
	data := []byte(strings.Repeat("x", 100))
	size := int64(len(data) + len(js))

	h, dir := openHist(t)
	h.MaxBackupBytes = size - 1
	if err := h.SaveBackup(r, data); !errors.Is(err, ErrFull) {
		t.Errorf("one byte too large = %v, want ErrFull", err)
	}
	if n := len(filesBelow(t, dir, "backups")); n != 0 {
		t.Errorf("%d files, want none", n)
	}
	h.MaxBackupBytes = size
	if err := h.SaveBackup(r, data); err != nil {
		t.Errorf("exact fit = %v", err)
	}
	r.OperationID = "op_8899aabbccddeeff"
	if err := h.SaveBackup(r, data); !errors.Is(err, ErrFull) {
		t.Errorf("second backup = %v, want ErrFull", err)
	}

	// Pruning makes room again after the next count.
	if _, err := h.PruneBackups(time.Now().Add(100*365*24*time.Hour), 0); err != nil {
		t.Fatal(err)
	}
	if err := h.Measure(); err != nil {
		t.Fatal(err)
	}
	if err := h.SaveBackup(r, data); err != nil {
		t.Errorf("after pruning = %v", err)
	}
}

func TestAboveMaximumAtStart(t *testing.T) {
	first, dir := openHist(t)
	backup, _, conflict := designRecords()
	if err := first.SaveBackup(backup, []byte("x")); err != nil {
		t.Fatal(err)
	}
	if err := first.SaveConflict(conflict); err != nil {
		t.Fatal(err)
	}

	h, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	h.MaxBackupBytes, h.MaxConflicts = 1, 1
	backup.OperationID, conflict.ID = "op_b", "cf_b"
	if err := h.SaveBackup(backup, []byte("x")); !errors.Is(err, ErrFull) {
		t.Errorf("backup = %v, want ErrFull", err)
	}
	if err := h.SaveConflict(conflict); !errors.Is(err, ErrFull) {
		t.Errorf("conflict = %v, want ErrFull", err)
	}
	if b, c := len(filesBelow(t, dir, "backups")), len(filesBelow(t, dir, "conflicts")); b != 2 || c != 1 {
		t.Errorf("%d backup and %d conflict files, want 2 and 1", b, c)
	}

	// Files removed by hand make room.
	if err := os.RemoveAll(filepath.Join(dir, "conflicts")); err != nil {
		t.Fatal(err)
	}
	if err := h.Measure(); err != nil {
		t.Fatal(err)
	}
	if err := h.SaveConflict(conflict); err != nil {
		t.Errorf("after removal = %v", err)
	}
}
