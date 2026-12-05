package history

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const (
	planOld = "sha256:14b61b3326c0f6f0a8a2646b82ed55b6e6f904c059d1615e5dae6f3dfb9f8a07"
	planNew = "sha256:92e54f4f6d8e8d93afe71b3d2fcf8399d8ec468419c7911b114e9242f3e680c2"
	stale   = "sha256:5891b5b522d5df086d0ff0b110fbd9d21bb4fc7163af34d08286a2e846f6be03"
	at      = "2026-12-04T10:00:00Z"
)

func designRecords() (backup, pending, conflict Record) {
	backup = Record{Kind: KindBackup, Path: "Projects/Plan.md", Revision: planOld, RemoteETag: `"b112ebc71c2c0c5c27523548b5633bdc"`,
		OperationID: "op_0011223344556677", Client: "agent", Tool: "edit_note", CreatedAt: at}
	pending = Record{Kind: KindPending, Path: "Projects/Plan.md", Revision: planNew, BaseRevision: planOld,
		OperationID: "op_0011223344556677", Client: "agent", Tool: "edit_note", CreatedAt: at}
	conflict = Record{Kind: KindConflict, ID: "cf_0011223344556677", Path: "Projects/Plan.md", ExpectedRevision: stale,
		CurrentRevision: planOld, Client: "agent", Tool: "edit_note", Input: json.RawMessage(`{"path":"Projects/Plan.md","expected_revision":"` + stale + `","old_text":"Q2","new_text":"Q3"}`), CreatedAt: at}
	return
}

func openHist(t *testing.T) (*History, string) {
	t.Helper()
	dir := t.TempDir()
	h, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { h.Close() })
	return h, dir
}

func TestSaveRecordsLayout(t *testing.T) {
	h, dir := openHist(t)
	backup, pending, conflict := designRecords()
	if err := h.SaveBackup(backup, []byte("# Plan\n\nLaunch in Q2.\n")); err != nil {
		t.Fatal(err)
	}
	if err := h.SavePending(pending, []byte("# Plan\n\nLaunch in Q3.\n")); err != nil {
		t.Fatal(err)
	}
	if err := h.SaveConflict(conflict); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"backups/Projects/Plan.md/20261204T100000Z-op_0011223344556677.json": `{"kind":"backup","path":"Projects/Plan.md","revision":"sha256:14b61b3326c0f6f0a8a2646b82ed55b6e6f904c059d1615e5dae6f3dfb9f8a07","remote_etag":"\"b112ebc71c2c0c5c27523548b5633bdc\"","operation_id":"op_0011223344556677","client":"agent","tool":"edit_note","created_at":"2026-12-04T10:00:00Z"}` + "\n",
		"backups/Projects/Plan.md/20261204T100000Z-op_0011223344556677.md":   "# Plan\n\nLaunch in Q2.\n",
		"pending/op_0011223344556677.json":                                   `{"kind":"pending","path":"Projects/Plan.md","revision":"sha256:92e54f4f6d8e8d93afe71b3d2fcf8399d8ec468419c7911b114e9242f3e680c2","base_revision":"sha256:14b61b3326c0f6f0a8a2646b82ed55b6e6f904c059d1615e5dae6f3dfb9f8a07","operation_id":"op_0011223344556677","client":"agent","tool":"edit_note","created_at":"2026-12-04T10:00:00Z"}` + "\n",
		"pending/op_0011223344556677.md":                                     "# Plan\n\nLaunch in Q3.\n",
		"conflicts/20261204T100000Z-cf_0011223344556677.json":                `{"kind":"conflict","id":"cf_0011223344556677","path":"Projects/Plan.md","expected_revision":"sha256:5891b5b522d5df086d0ff0b110fbd9d21bb4fc7163af34d08286a2e846f6be03","current_revision":"sha256:14b61b3326c0f6f0a8a2646b82ed55b6e6f904c059d1615e5dae6f3dfb9f8a07","client":"agent","tool":"edit_note","input":{"path":"Projects/Plan.md","expected_revision":"sha256:5891b5b522d5df086d0ff0b110fbd9d21bb4fc7163af34d08286a2e846f6be03","old_text":"Q2","new_text":"Q3"},"created_at":"2026-12-04T10:00:00Z"}` + "\n",
	}
	files := 0
	err := filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		mode := os.FileMode(0o600)
		if d.IsDir() {
			mode = 0o700
			if p == dir {
				return nil
			}
		} else {
			files++
			rel, _ := filepath.Rel(dir, p)
			data, _ := os.ReadFile(p)
			if w, ok := want[filepath.ToSlash(rel)]; !ok || string(data) != w {
				t.Errorf("%s = %s\nwant %s", rel, data, w)
			}
		}
		if info.Mode().Perm() != mode {
			t.Errorf("%s: mode %o, want %o", p, info.Mode().Perm(), mode)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if files != len(want) {
		t.Errorf("%d files, want %d", files, len(want))
	}

	bad := backup
	bad.Path = "../escape.md"
	if err := h.SaveBackup(bad, nil); err == nil {
		t.Error("SaveBackup with an escaping path succeeded")
	}
	bad = pending
	bad.OperationID = "../x"
	if err := h.SavePending(bad, nil); err == nil {
		t.Error("SavePending with an escaping id succeeded")
	}
}

func TestRemovePendingMissing(t *testing.T) {
	h, dir := openHist(t)
	if err := h.RemovePending("op_missing"); err != nil {
		t.Errorf("RemovePending of a missing copy: %v", err)
	}
	_, pending, _ := designRecords()
	if err := h.SavePending(pending, []byte("x")); err != nil {
		t.Fatal(err)
	}
	if err := h.RemovePending(pending.OperationID); err != nil {
		t.Fatal(err)
	}
	if entries, _ := os.ReadDir(filepath.Join(dir, "pending")); len(entries) != 0 {
		t.Errorf("pending left: %v", entries)
	}
}

func TestPruneBackups(t *testing.T) {
	h, dir := openHist(t)
	cutoff := time.Date(2026, 9, 5, 0, 0, 0, 0, time.UTC)
	save := func(p string, t0 time.Time, i int) {
		t.Helper()
		r := Record{Kind: KindBackup, Path: p, OperationID: fmt.Sprintf("op_%016x", i), Client: "a", Tool: "edit_note",
			CreatedAt: t0.Format(time.RFC3339)}
		if err := h.SaveBackup(r, []byte("x")); err != nil {
			t.Fatal(err)
		}
	}
	// Plan: 11 backups before the cutoff and one after.
	for i := range 11 {
		save("Projects/Plan.md", cutoff.Add(-time.Duration(11-i)*time.Hour), i)
	}
	save("Projects/Plan.md", cutoff.Add(time.Hour), 11)
	_, pending, conflict := designRecords()
	if err := h.SavePending(pending, []byte("x")); err != nil {
		t.Fatal(err)
	}
	if err := h.SaveConflict(conflict); err != nil {
		t.Fatal(err)
	}

	n, err := h.PruneBackups(cutoff, 10)
	if err != nil || n != 2 {
		t.Fatalf("PruneBackups = %d, %v; want 2", n, err)
	}
	entries, _ := os.ReadDir(filepath.Join(dir, "backups", "Projects", "Plan.md"))
	if len(entries) != 20 {
		t.Errorf("Plan backups = %d files, want 20", len(entries))
	}
	for _, e := range entries {
		if strings.Contains(e.Name(), "op_0000000000000000") || strings.Contains(e.Name(), "op_0000000000000001") {
			t.Errorf("oldest backup kept: %s", e.Name())
		}
	}

	// Old: three old backups, keep 1 → 2 deleted.
	for i := range 3 {
		save("Old.md", cutoff.Add(-time.Duration(100-i)*time.Hour), 100+i)
	}
	n, err = h.PruneBackups(cutoff, 1)
	if err != nil {
		t.Fatal(err)
	}
	// Plan has 10 pairs left, 9 of them old: keep 1 deletes those 9 too.
	if n != 2+9 {
		t.Errorf("PruneBackups(keep 1) = %d, want 11", n)
	}
	if entries, _ := os.ReadDir(filepath.Join(dir, "backups", "Old.md")); len(entries) != 2 {
		t.Errorf("Old backups = %d files, want 2", len(entries))
	}
	for _, p := range []string{"pending/op_0011223344556677.md", "pending/op_0011223344556677.json", "conflicts/20261204T100000Z-cf_0011223344556677.json"} {
		if _, err := os.Stat(filepath.Join(dir, p)); err != nil {
			t.Errorf("%s: %v", p, err)
		}
	}

	// An emptied note folder (and its empty parents) is removed.
	r := Record{Kind: KindBackup, Path: "Gone/Deep/Note.md", OperationID: "op_ffffffffffffffff", Client: "a", Tool: "edit_note",
		CreatedAt: cutoff.Add(-time.Hour).Format(time.RFC3339)}
	if err := h.SaveBackup(r, []byte("x")); err != nil {
		t.Fatal(err)
	}
	if n, err := h.PruneBackups(cutoff, 0); err != nil || n != 2 { // Gone and the last old one of Old; Plan keeps its newer one
		t.Errorf("PruneBackups(keep 0) = %d, %v; want 2", n, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "backups", "Gone")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("empty folder left: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "backups")); err != nil {
		t.Errorf("backups/ removed: %v", err)
	}

	empty, _ := openHist(t)
	if n, err := empty.PruneBackups(cutoff, 1); err != nil || n != 0 {
		t.Errorf("PruneBackups without backups/ = %d, %v", n, err)
	}
}

func TestList(t *testing.T) {
	dir := t.TempDir()
	if recs, problems, err := List(filepath.Join(dir, "missing")); err != nil || len(recs) != 0 || len(problems) != 0 {
		t.Errorf("List(missing) = %v, %v, %v", recs, problems, err)
	}
	h, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	backup, pending, conflict := designRecords()
	if err := h.SaveConflict(conflict); err != nil { // no backups/ yet
		t.Fatal(err)
	}
	if recs, problems, err := List(dir); err != nil || len(recs) != 1 || len(problems) != 0 {
		t.Fatalf("List without backups/ = %v, %v, %v", recs, problems, err)
	}
	earlier := backup
	earlier.OperationID, earlier.CreatedAt = "op_aaaaaaaaaaaaaaaa", "2026-12-04T09:00:00Z"
	for _, r := range []Record{backup, earlier} {
		if err := h.SaveBackup(r, []byte("x")); err != nil {
			t.Fatal(err)
		}
	}
	if err := h.SavePending(pending, []byte("y")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "pending", "op_bad.json"), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}

	recs, problems, err := List(dir)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, r := range recs {
		got = append(got, r.Kind+" "+r.CreatedAt+" "+r.File)
	}
	want := []string{
		"backup 2026-12-04T09:00:00Z backups/Projects/Plan.md/20261204T090000Z-op_aaaaaaaaaaaaaaaa.md",
		"conflict 2026-12-04T10:00:00Z ",
		"backup 2026-12-04T10:00:00Z backups/Projects/Plan.md/20261204T100000Z-op_0011223344556677.md",
		"pending 2026-12-04T10:00:00Z pending/op_0011223344556677.md",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("List =\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	var fe *FileError
	if len(problems) != 1 || !errors.As(problems[0], &fe) || fe.File != "pending/op_bad.json" {
		t.Errorf("problems = %v", problems)
	}
}
