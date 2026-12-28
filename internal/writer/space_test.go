package writer

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// backupSize is the space the backup of the worked example takes.
func backupSize(t *testing.T) (n int64) {
	t.Helper()
	e := planEnv(t, "none")
	if _, err := e.update(editReq(planRev)); err != nil {
		t.Fatal(err)
	}
	for _, f := range e.files("backups") {
		st, err := os.Stat(filepath.Join(e.hdir, f))
		if err != nil {
			t.Fatal(err)
		}
		n += st.Size()
	}
	return n
}

func TestUpdateBackupSpace(t *testing.T) {
	size := backupSize(t)

	e := planEnv(t, "none")
	e.hist.MaxBackupBytes = size
	if _, err := e.update(editReq(planRev)); err != nil {
		t.Errorf("backup that just fits: %v", err)
	}

	e = planEnv(t, "none")
	e.hist.MaxBackupBytes = size - 1
	before := len(e.st.Calls())
	_, err := e.update(editReq(planRev))
	wantErr(t, err, ErrBackupFull, planPath)
	if got := e.st.Calls()[before:]; slices.Contains(got, "Put") {
		t.Errorf("calls = %v", got)
	}
	if b, p := e.files("backups"), e.files("pending"); len(b) != 0 || len(p) != 0 {
		t.Errorf("history = %v %v", b, p)
	}
	if ops := e.allOps(); len(ops) != 0 {
		t.Errorf("journal = %+v", ops)
	}
	if _, err := e.create(Request{Path: "New.md", Content: []byte("x")}); err != nil {
		t.Errorf("create: %v", err)
	}
}

func TestAfterPollCountsSpace(t *testing.T) {
	size := backupSize(t)
	e := planEnv(t, "none")
	e.hist.MaxBackupBytes = size
	manual := filepath.Join(e.hdir, "backups", "old.md")
	if err := os.MkdirAll(filepath.Dir(manual), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(manual, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	e.w.AfterPoll(context.Background())
	if _, err := e.update(editReq(planRev)); !errors.Is(err, ErrBackupFull) {
		t.Fatalf("update = %v, want ErrBackupFull", err)
	}
	if err := os.Remove(manual); err != nil {
		t.Fatal(err)
	}
	e.w.AfterPoll(context.Background())
	if _, err := e.update(editReq(planRev)); err != nil {
		t.Errorf("update after making room: %v", err)
	}
}

func TestUpdateConflictSpace(t *testing.T) {
	e := planEnv(t, "none")
	e.hist.MaxConflicts = 1
	_, err := e.update(editReq(staleRev))
	var first *ConflictError
	if !errors.As(err, &first) || first.ConflictID == "" {
		t.Fatalf("err = %v", err)
	}
	e.open(e.st, updateRand)
	_, err = e.update(editReq(staleRev))
	var second *ConflictError
	if !errors.As(err, &second) || second.ConflictID != "" || second.Current != planRev {
		t.Errorf("err = %+v", second)
	}
	if n := len(e.files("conflicts")); n != 1 {
		t.Errorf("%d conflict copies, want 1", n)
	}
}
