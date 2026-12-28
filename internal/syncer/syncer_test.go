package syncer

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bart-sysf/vault-gate-mcp/internal/history"
	"github.com/bart-sysf/vault-gate-mcp/internal/index"
	"github.com/bart-sysf/vault-gate-mcp/internal/mirror"
	"github.com/bart-sysf/vault-gate-mcp/internal/storage"
)

const (
	prefix = "vault/"
	// marker appears in every note body; no log line may contain it.
	marker = "BODY-MARKER-7f3c"
)

var t0 = time.Date(2026, 12, 4, 10, 15, 0, 0, time.UTC)

func body(s string) []byte { return []byte(s + "\n" + marker + "\n") }

// syncedBuffer is a log sink safe for the worker goroutines.
type syncedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

type env struct {
	t                         *testing.T
	mirrorDir, histDir, dbDir string
	st                        *storage.Memory
	remote                    storage.Storage // used instead of st when set
	cfg                       Config
	m                         *mirror.Mirror
	h                         *history.History
	x                         *index.Index
	s                         *Syncer
	logs                      *syncedBuffer
	now                       time.Time
}

func newEnv(t *testing.T, mutate func(*Config)) *env {
	t.Helper()
	root := t.TempDir()
	e := &env{
		t:         t,
		mirrorDir: filepath.Join(root, "mirror"),
		histDir:   filepath.Join(root, "history"),
		dbDir:     filepath.Join(root, "state"),
		st:        storage.NewMemory(),
		now:       t0,
		cfg: Config{
			Prefix:              prefix,
			Exclude:             []string{"Templates"},
			MaxNoteSize:         2097152,
			DownloadConcurrency: 4,
			GuardPercentage:     20,
			GuardMinNotes:       10,
			PollInterval:        time.Hour,
		},
	}
	if mutate != nil {
		mutate(&e.cfg)
	}
	for _, d := range []string{e.mirrorDir, e.histDir} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	e.open()
	t.Cleanup(func() {
		e.close()
		if strings.Contains(e.logs.String(), marker) {
			t.Errorf("a log line contains note content:\n%s", e.logs)
		}
	})
	return e
}

func (e *env) open() {
	e.t.Helper()
	var err error
	if e.m, err = mirror.Open(e.mirrorDir); err != nil {
		e.t.Fatal(err)
	}
	if e.h, err = history.Open(e.histDir); err != nil {
		e.t.Fatal(err)
	}
	if e.x, err = index.Open(context.Background(), filepath.Join(e.dbDir, "index.db")); err != nil {
		e.t.Fatal(err)
	}
	if e.logs == nil {
		e.logs = &syncedBuffer{}
	}
	log := slog.New(slog.NewJSONHandler(e.logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	var st storage.Storage = e.st
	if e.remote != nil {
		st = e.remote
	}
	e.s, err = New(context.Background(), e.cfg, Deps{
		Storage: st, Mirror: e.m, History: e.h, Index: e.x, Log: log,
		Now: func() time.Time { return e.now },
	})
	if err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) close() {
	if e.x != nil {
		_ = e.x.Close()
		_ = e.m.Close()
		_ = e.h.Close()
		e.x = nil
	}
}

// reopen builds a new Syncer over the same directories and storage.
func (e *env) reopen(mutate func(*Config)) {
	e.t.Helper()
	e.close()
	if mutate != nil {
		mutate(&e.cfg)
	}
	e.open()
}

func (e *env) set(rel, content string) {
	e.st.Set(prefix+rel, body(content), e.now)
}

func (e *env) poll() PollResult {
	e.t.Helper()
	res, err := e.s.Poll(context.Background())
	if err != nil {
		e.t.Fatalf("Poll: %v", err)
	}
	return res
}

func (e *env) notes() map[string]index.Note {
	e.t.Helper()
	n, err := e.x.Notes(context.Background())
	if err != nil {
		e.t.Fatal(err)
	}
	return n
}

func (e *env) status() index.Status {
	e.t.Helper()
	st, err := e.x.Status(context.Background())
	if err != nil {
		e.t.Fatal(err)
	}
	return st
}

func (e *env) file(rel string) (string, bool) {
	data, err := os.ReadFile(filepath.Join(e.mirrorDir, filepath.FromSlash(rel)))
	if err != nil {
		return "", false
	}
	return string(data), true
}

func (e *env) search(q string) []string {
	e.t.Helper()
	hits, err := e.x.Search(context.Background(), q, 100)
	if err != nil {
		e.t.Fatal(err)
	}
	var paths []string
	for _, h := range hits {
		paths = append(paths, h.Path)
	}
	slices.Sort(paths)
	return paths
}

type logRecord map[string]any

// records returns the log records with message msg.
func (e *env) records(msg string) []logRecord {
	e.t.Helper()
	var out []logRecord
	sc := bufio.NewScanner(strings.NewReader(e.logs.String()))
	for sc.Scan() {
		var r logRecord
		if err := json.Unmarshal(sc.Bytes(), &r); err != nil {
			e.t.Fatalf("bad log line %q: %v", sc.Text(), err)
		}
		if r["msg"] == msg {
			out = append(out, r)
		}
	}
	return out
}

// messages returns the log messages at warn level or above, in order.
func (e *env) messages() []string {
	var out []string
	sc := bufio.NewScanner(strings.NewReader(e.logs.String()))
	for sc.Scan() {
		var r logRecord
		_ = json.Unmarshal(sc.Bytes(), &r)
		if r["level"] == "WARN" || r["level"] == "ERROR" {
			out = append(out, r["msg"].(string))
		}
	}
	return out
}

func (e *env) resetLogs() {
	e.logs.mu.Lock()
	e.logs.buf.Reset()
	e.logs.mu.Unlock()
}

func mtime(t *testing.T, p string) time.Time {
	t.Helper()
	info, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	return info.ModTime()
}

func TestInitialSync(t *testing.T) {
	e := newEnv(t, nil)
	e.st.Set(prefix+"Projects/Plan.md", []byte("# Plan\n"), t0)
	e.set("a.md", "alpha")
	e.set("Café/Ünïcode.md", "unicode note")
	for _, k := range []string{"vault/", "vault/Projects/", "vault/.obsidian/app.json", "vault/image.png", "vault/Templates/Daily.md", "vault/Notes/.hidden.md"} {
		e.st.Set(k, []byte("x"), t0)
	}
	if e.s.Ready() {
		t.Fatal("Ready before the first poll")
	}

	res := e.poll()
	if res.Outcome != index.OutcomeSuccess || res.Downloaded != 3 {
		t.Fatalf("result = %+v", res)
	}
	if g := e.st.Gets(); g != 3 {
		t.Errorf("Gets = %d, want 3 (excluded keys are never fetched)", g)
	}
	if !e.s.Ready() {
		t.Error("not Ready after a successful poll")
	}
	for _, rel := range []string{"Projects/Plan.md", "a.md", "Café/Ünïcode.md"} {
		if _, ok := e.file(rel); !ok {
			t.Errorf("file %s missing", rel)
		}
	}
	for _, rel := range []string{".obsidian/app.json", "image.png", "Templates/Daily.md"} {
		if _, ok := e.file(rel); ok {
			t.Errorf("excluded %s mirrored", rel)
		}
	}
	row := e.notes()["Projects/Plan.md"]
	want := index.Note{
		Path: "Projects/Plan.md", Title: "Plan", Folder: "Projects",
		ContentHash: index.ContentHash([]byte("# Plan\n")), SizeBytes: 7,
		RemoteETag: row.RemoteETag, RemoteLastModified: "2026-12-04T10:15:00Z", RemoteSize: 7,
		SyncState: index.StateSynced, MetadataVersion: index.MetadataVersion,
	}
	row.ID, row.IndexedAt = 0, time.Time{}
	if row != want || !strings.HasPrefix(row.RemoteETag, `"`) {
		t.Errorf("row = %+v\nwant %+v", row, want)
	}
	if got := e.search("unicode"); !slices.Equal(got, []string{"Café/Ünïcode.md"}) {
		t.Errorf("search = %v", got)
	}
	if len(e.notes()) != 3 {
		t.Errorf("rows = %d, want 3", len(e.notes()))
	}

	// An unchanged second poll costs no GET.
	res = e.poll()
	if e.st.Gets() != 3 || res.Unchanged != 3 || res.Downloaded != 0 {
		t.Errorf("second poll: Gets %d, result %+v", e.st.Gets(), res)
	}
}

func TestEditAndMetadataOnlyChange(t *testing.T) {
	e := newEnv(t, nil)
	e.set("a.md", "first version")
	e.set("b.md", "stable")
	e.poll()

	e.now = t0.Add(time.Minute)
	e.set("a.md", "second version")
	res := e.poll()
	if res.Downloaded != 1 || res.Unchanged != 1 {
		t.Fatalf("result = %+v", res)
	}
	if got, _ := e.file("a.md"); got != string(body("second version")) {
		t.Errorf("file = %q", got)
	}
	if got := e.search("second"); !slices.Equal(got, []string{"a.md"}) {
		t.Errorf("search second = %v", got)
	}
	if got := e.search("first"); len(got) != 0 {
		t.Errorf("search first = %v", got)
	}

	// Re-uploaded with identical content and a new LastModified.
	bPath := filepath.Join(e.mirrorDir, "b.md")
	old := t0.Add(-time.Hour)
	if err := os.Chtimes(bPath, old, old); err != nil {
		t.Fatal(err)
	}
	e.now = t0.Add(2 * time.Minute)
	e.set("b.md", "stable")
	gets := e.st.Gets()
	res = e.poll()
	if res.MetadataUpdated != 1 || res.Downloaded != 0 || e.st.Gets() != gets+1 {
		t.Fatalf("result = %+v", res)
	}
	if !mtime(t, bPath).Equal(old) {
		t.Error("file rewritten for a metadata-only change")
	}
	if lm := e.notes()["b.md"].RemoteLastModified; lm != "2026-12-04T10:17:00Z" {
		t.Errorf("remote_last_modified = %q", lm)
	}
}

func TestRemoteDeletionKeepsRecoveryCopy(t *testing.T) {
	e := newEnv(t, nil)
	e.set("Projects/Old/Plan.md", "to be deleted")
	e.set("keep.md", "kept")
	e.poll()

	e.now = t0.Add(time.Hour)
	e.st.Delete(prefix + "Projects/Old/Plan.md")
	res := e.poll()
	if res.Deleted != 1 || res.Outcome != index.OutcomeSuccess {
		t.Fatalf("result = %+v", res)
	}
	copyPath := filepath.Join(e.histDir, "removed", "20261204T111500Z", "Projects", "Old", "Plan.md")
	if data, err := os.ReadFile(copyPath); err != nil || string(data) != string(body("to be deleted")) {
		t.Errorf("recovery copy = %q, %v", data, err)
	}
	if _, err := os.Stat(filepath.Join(e.mirrorDir, "Projects")); !os.IsNotExist(err) {
		t.Errorf("empty parent directories remain: %v", err)
	}
	if _, ok := e.notes()["Projects/Old/Plan.md"]; ok {
		t.Error("row remains")
	}
	if got := e.search("deleted"); len(got) != 0 {
		t.Errorf("FTS row remains: %v", got)
	}
}

func TestDeletionGuard(t *testing.T) {
	cases := []struct {
		name    string
		n, d    int
		tripped bool
	}{
		{"N=3 D=1", 3, 1, false},
		{"N=100 D=11", 100, 11, false},
		{"N=50 D=11", 50, 11, true},
		{"N=5 empty listing", 5, 5, true},
		{"N=0 empty listing", 0, 0, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t, nil)
			for i := range c.n {
				e.set(fmt.Sprintf("n%03d.md", i), "note")
			}
			e.poll()
			if len(e.notes()) != c.n {
				t.Fatalf("mirrored %d, want %d", len(e.notes()), c.n)
			}
			for i := range c.d {
				e.st.Delete(prefix + fmt.Sprintf("n%03d.md", i))
			}
			e.resetLogs()
			res := e.poll()
			if res.GuardTripped != c.tripped {
				t.Fatalf("tripped = %v, want %v (result %+v)", res.GuardTripped, c.tripped, res)
			}
			wantRows := c.n - c.d
			if c.tripped {
				wantRows = c.n
			}
			if got := len(e.notes()); got != wantRows {
				t.Errorf("rows = %d, want %d", got, wantRows)
			}
			if c.tripped {
				recs := e.records("deletion guard tripped")
				if len(recs) != 1 || recs[0]["level"] != "ERROR" || recs[0]["deleted"] != float64(c.d) || recs[0]["mirrored"] != float64(c.n) {
					t.Errorf("guard log = %v", recs)
				}
			}
		})
	}
}

func TestOutcomeGuardTripped(t *testing.T) {
	e := newEnv(t, nil)
	for i := range 50 {
		e.set(fmt.Sprintf("n%03d.md", i), "note")
	}
	e.poll()
	first := e.status()
	for i := range 11 {
		e.st.Delete(prefix + fmt.Sprintf("n%03d.md", i))
	}
	e.set("fresh.md", "downloaded anyway")
	e.st.FailGet(prefix+"n020.md", errors.New("ignored")) // unchanged, never fetched
	e.now = t0.Add(time.Minute)
	e.resetLogs()

	res := e.poll()
	if res.Outcome != index.OutcomeGuardTripped || res.Downloaded != 1 || res.Deleted != 0 {
		t.Fatalf("result = %+v", res)
	}
	if _, ok := e.file("fresh.md"); !ok {
		t.Error("tripped poll did not apply its downloads")
	}
	if _, ok := e.file("n000.md"); !ok {
		t.Error("tripped poll deleted a note")
	}
	st := e.status()
	if !st.LastAttemptAt.Equal(e.now) || !st.LastSuccessAt.Equal(*first.LastSuccessAt) || st.LastError != "deletion_guard" ||
		!st.StorageReachable || !st.DeletionGuardTripped || !st.InitialSyncCompletedAt.Equal(t0) {
		t.Errorf("status = %+v", st)
	}
	if got := e.messages(); !slices.Equal(got, []string{"deletion guard tripped", "sync failed"}) {
		t.Errorf("messages = %v", got)
	}
	if r := e.records("sync failed"); len(r) != 1 || r[0]["error"] != "deletion_guard" || r[0]["level"] != "WARN" {
		t.Errorf("sync failed = %v", r)
	}
	if _, err := os.Stat(filepath.Join(e.histDir, "removed")); !os.IsNotExist(err) {
		t.Errorf("recovery copies written by a tripped poll: %v", err)
	}
}

func TestOutcomeListingFailed(t *testing.T) {
	e := newEnv(t, nil)
	e.st.SetPageSize(2)
	for i := range 5 {
		e.set(fmt.Sprintf("n%d.md", i), "note")
	}
	e.poll()
	first := e.status()

	e.st.Delete(prefix + "n4.md")
	e.set("n0.md", "changed")
	e.st.FailList(errors.New("backend unavailable"))
	e.now = t0.Add(time.Minute)
	e.resetLogs()
	res := e.poll()

	if res.Outcome != index.OutcomeListingFailed {
		t.Fatalf("result = %+v", res)
	}
	if len(e.notes()) != 5 {
		t.Errorf("rows = %d, want 5 (nothing changes)", len(e.notes()))
	}
	if got, _ := e.file("n0.md"); got != string(body("note")) {
		t.Errorf("n0.md changed: %q", got)
	}
	if _, ok := e.file("n4.md"); !ok {
		t.Error("n4.md deleted after an incomplete listing")
	}
	st := e.status()
	if !st.LastAttemptAt.Equal(e.now) || !st.LastSuccessAt.Equal(*first.LastSuccessAt) ||
		!strings.Contains(st.LastError, "backend unavailable") || st.StorageReachable || !st.InitialSyncCompletedAt.Equal(t0) {
		t.Errorf("status = %+v", st)
	}
	if got := e.messages(); !slices.Equal(got, []string{"sync failed"}) {
		t.Errorf("messages = %v", got)
	}
	if r := e.records("sync failed"); len(r) != 1 || !strings.Contains(r[0]["error"].(string), "backend unavailable") {
		t.Errorf("sync failed = %v", r)
	}
	if !e.s.Ready() {
		t.Error("Ready lost after a failed listing")
	}

	// The next complete listing applies the changes.
	res = e.poll()
	if res.Outcome != index.OutcomeSuccess || res.Deleted != 1 || res.Downloaded != 1 {
		t.Errorf("recovery poll = %+v", res)
	}
}

func TestOutcomePartial(t *testing.T) {
	e := newEnv(t, nil)
	e.set("a.md", "ok")
	e.set("b.md", "broken")
	e.st.FailGet(prefix+"b.md", errors.New("connection reset"))

	res := e.poll()
	if res.Outcome != index.OutcomePartial || res.Failed != 1 || res.Downloaded != 1 {
		t.Fatalf("result = %+v", res)
	}
	st := e.status()
	if st.LastSuccessAt != nil || st.InitialSyncCompletedAt != nil || st.LastError != "download_failed: 1 notes" ||
		!st.StorageReachable || st.DeletionGuardTripped || !st.LastAttemptAt.Equal(t0) {
		t.Errorf("status = %+v", st)
	}
	if e.s.Ready() {
		t.Error("Ready after a partial poll")
	}
	if got := e.messages(); !slices.Equal(got, []string{"note download failed", "sync failed"}) {
		t.Errorf("messages = %v", got)
	}
	if r := e.records("note download failed"); len(r) != 1 || r[0]["key"] != `"vault/b.md"` || !strings.Contains(r[0]["error"].(string), "connection reset") {
		t.Errorf("note download failed = %v", r)
	}
	if r := e.records("sync failed"); len(r) != 1 || r[0]["error"] != "download_failed: 1 notes" {
		t.Errorf("sync failed = %v", r)
	}

	// A failed re-download keeps the old file and row.
	e.st.FailGet(prefix+"b.md", nil)
	e.poll()
	e.set("b.md", "broken v2")
	e.st.FailGet(prefix+"b.md", errors.New("connection reset"))
	before := e.notes()["b.md"]
	e.poll()
	if got, _ := e.file("b.md"); got != string(body("broken")) {
		t.Errorf("file = %q, want the old version", got)
	}
	if after := e.notes()["b.md"]; after.ContentHash != before.ContentHash || after.RemoteLastModified != before.RemoteLastModified {
		t.Error("row changed after a failed download")
	}
}

func TestOutcomeSuccessLogFields(t *testing.T) {
	e := newEnv(t, nil)
	e.set("a.md", "a")
	e.poll()
	recs := e.records("sync completed")
	if len(recs) != 1 {
		t.Fatalf("sync completed records = %v", recs)
	}
	var keys []string
	for k := range recs[0] {
		if k != "time" && k != "level" && k != "msg" {
			keys = append(keys, k)
		}
	}
	slices.Sort(keys)
	want := []string{"deleted", "downloaded", "duration_ms", "metadata_updated", "removed", "skipped", "unchanged"}
	if !slices.Equal(keys, want) || recs[0]["level"] != "INFO" || recs[0]["downloaded"] != float64(1) {
		t.Errorf("fields = %v (%v), want %v", keys, recs[0], want)
	}
	st := e.status()
	if !st.LastSuccessAt.Equal(t0) || !st.InitialSyncCompletedAt.Equal(t0) || st.LastError != "" || !st.StorageReachable || st.DeletionGuardTripped {
		t.Errorf("status = %+v", st)
	}
	if got := e.messages(); len(got) != 0 {
		t.Errorf("warnings = %v", got)
	}
}

func TestSkippedTooLargeAndInvalidUTF8(t *testing.T) {
	e := newEnv(t, func(c *Config) { c.MaxNoteSize = 100 })
	e.st.Set(prefix+"big.md", bytes.Repeat([]byte("x"), 101), t0)
	e.st.Set(prefix+"bad.md", []byte("bad \xff bytes"), t0)
	e.set("ok.md", "fine")

	res := e.poll()
	if res.Outcome != index.OutcomeSuccess || res.Skipped != 2 || res.Downloaded != 1 {
		t.Fatalf("result = %+v", res)
	}
	e.poll()
	e.poll()

	if g := e.st.Gets(); g != 2 {
		t.Errorf("Gets = %d, want 2 (ok.md and bad.md once each)", g)
	}
	sk, _ := e.x.Skipped(context.Background())
	if sk[prefix+"big.md"].Reason != index.ReasonTooLarge || sk[prefix+"bad.md"].Reason != index.ReasonInvalidUTF8 {
		t.Errorf("skipped = %+v", sk)
	}
	recs := e.records("note skipped")
	if len(recs) != 2 {
		t.Fatalf("note skipped records = %v, want one per key", recs)
	}
	for _, r := range recs {
		if r["level"] != "WARN" || (r["key"] != `"vault/big.md"` && r["key"] != `"vault/bad.md"`) {
			t.Errorf("record = %v", r)
		}
	}
	for _, rel := range []string{"big.md", "bad.md"} {
		if _, ok := e.file(rel); ok {
			t.Errorf("%s mirrored", rel)
		}
	}

	// A fixed note is fetched and its skip row removed.
	e.now = t0.Add(time.Minute)
	e.set("bad.md", "repaired")
	res = e.poll()
	if res.Downloaded != 1 {
		t.Errorf("result = %+v", res)
	}
	sk, _ = e.x.Skipped(context.Background())
	if _, ok := sk[prefix+"bad.md"]; ok || len(sk) != 1 {
		t.Errorf("skipped = %+v", sk)
	}

	// A mirrored note that grows too large leaves the mirror.
	e.st.Set(prefix+"ok.md", bytes.Repeat([]byte("y"), 200), e.now)
	res = e.poll()
	if _, ok := e.file("ok.md"); ok || res.Removed != 1 {
		t.Errorf("too large note kept: %+v", res)
	}
	if _, err := os.Stat(filepath.Join(e.histDir, "removed")); !os.IsNotExist(err) {
		t.Error("ineligible note got a recovery copy")
	}

	// A skipped key that disappears loses its skip row.
	e.st.Delete(prefix + "big.md")
	e.poll()
	sk, _ = e.x.Skipped(context.Background())
	if _, ok := sk[prefix+"big.md"]; ok {
		t.Error("skip row kept for a deleted key")
	}
}

func TestInvalidPathSkipped(t *testing.T) {
	e := newEnv(t, nil)
	e.st.Set(prefix+"a//b.md", []byte("x"), t0)
	e.st.Set(prefix+"a\xffb.md", []byte("x"), t0)
	res := e.poll()
	if res.Skipped != 2 || e.st.Gets() != 0 {
		t.Fatalf("result = %+v, Gets %d", res, e.st.Gets())
	}
	sk, _ := e.x.Skipped(context.Background())
	if sk[prefix+"a\xffb.md"].Reason != index.ReasonInvalidPath {
		t.Errorf("skipped = %+v", sk)
	}
}

func TestPathConflict(t *testing.T) {
	e := newEnv(t, nil)
	e.set("a.md", "file")
	e.set("a.md/b.md", "nested")
	res := e.poll()
	if res.Outcome != index.OutcomeSuccess || res.Downloaded != 1 || res.Skipped != 1 {
		t.Fatalf("result = %+v", res)
	}
	if got, _ := e.file("a.md"); got != string(body("file")) {
		t.Errorf("a.md = %q", got)
	}
	sk, _ := e.x.Skipped(context.Background())
	if sk[prefix+"a.md/b.md"].Reason != index.ReasonPathConflict {
		t.Errorf("skipped = %+v", sk)
	}

	// Removing a.md lets a.md/b.md through.
	e.st.Delete(prefix + "a.md")
	res = e.poll()
	if res.Deleted != 1 || res.Downloaded != 1 {
		t.Errorf("result = %+v", res)
	}
	if _, ok := e.file("a.md/b.md"); !ok {
		t.Error("a.md/b.md not mirrored after the conflict cleared")
	}
}

func TestNewExcludeRuleRemovesNote(t *testing.T) {
	e := newEnv(t, nil)
	e.set("Private/secret.md", "private")
	e.set("public.md", "public")
	e.poll()
	if _, ok := e.file("Private/secret.md"); !ok {
		t.Fatal("not mirrored")
	}

	e.reopen(func(c *Config) { c.Exclude = append(c.Exclude, "Private") })
	res := e.poll()
	if res.Removed != 1 || res.Deleted != 0 || res.Outcome != index.OutcomeSuccess {
		t.Fatalf("result = %+v", res)
	}
	if _, ok := e.file("Private/secret.md"); ok {
		t.Error("excluded note still mirrored")
	}
	if _, ok := e.notes()["Private/secret.md"]; ok {
		t.Error("excluded note still indexed")
	}
	if _, err := os.Stat(filepath.Join(e.histDir, "removed")); !os.IsNotExist(err) {
		t.Error("excluded note got a recovery copy")
	}
}

func writeMirror(t *testing.T, dir, rel string, data []byte) {
	t.Helper()
	p := filepath.Join(dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestReconcileIndexesExistingMirror(t *testing.T) {
	e := newEnv(t, nil)
	writeMirror(t, e.mirrorDir, "a.md", body("alpha"))
	writeMirror(t, e.mirrorDir, "x/b.md", body("beta"))
	writeMirror(t, e.mirrorDir, "image.png", []byte("png"))
	writeMirror(t, e.mirrorDir, "bad.md", []byte("\xff"))
	writeMirror(t, e.mirrorDir, "Templates/t.md", body("template"))
	writeMirror(t, e.mirrorDir, ".obsidian/app.json", []byte("{}"))

	res, err := e.s.Reconcile(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if res != (ReconcileResult{Indexed: 2, Removed: 3}) {
		t.Errorf("result = %+v", res)
	}
	for _, rel := range []string{"image.png", "bad.md", "Templates/t.md"} {
		if _, ok := e.file(rel); ok {
			t.Errorf("%s not removed", rel)
		}
	}
	if _, ok := e.file(".obsidian/app.json"); !ok {
		t.Error("dot entry touched")
	}
	rows := e.notes()
	if r := rows["a.md"]; r.SyncState != index.StateUnverified || r.RemoteETag != "" || r.RemoteLastModified != "" || r.RemoteSize != -1 {
		t.Errorf("row = %+v", r)
	}
	if got := e.search("beta"); !slices.Equal(got, []string{"x/b.md"}) {
		t.Errorf("search = %v", got)
	}
	if e.st.Gets() != 0 || len(e.st.Calls()) != 0 {
		t.Errorf("Reconcile contacted storage: %v", e.st.Calls())
	}
	if r := e.records("index reconciled"); len(r) != 1 || r[0]["indexed"] != float64(2) || r[0]["removed"] != float64(3) {
		t.Errorf("index reconciled = %v", r)
	}

	// The next poll fetches each once and keeps the identical files.
	old := t0.Add(-time.Hour)
	for _, rel := range []string{"a.md", "x/b.md"} {
		if err := os.Chtimes(filepath.Join(e.mirrorDir, filepath.FromSlash(rel)), old, old); err != nil {
			t.Fatal(err)
		}
	}
	e.set("a.md", "alpha")
	e.set("x/b.md", "beta")
	pr := e.poll()
	if pr.MetadataUpdated != 2 || pr.Downloaded != 0 {
		t.Errorf("poll = %+v", pr)
	}
	for _, rel := range []string{"a.md", "x/b.md"} {
		if !mtime(t, filepath.Join(e.mirrorDir, filepath.FromSlash(rel))).Equal(old) {
			t.Errorf("%s rewritten", rel)
		}
		if s := e.notes()[rel].SyncState; s != index.StateSynced {
			t.Errorf("%s state = %s", rel, s)
		}
	}
	// Unchanged afterwards: no more GETs.
	gets := e.st.Gets()
	e.poll()
	if e.st.Gets() != gets {
		t.Error("third poll fetched again")
	}

	// A second Reconcile over a consistent state changes nothing.
	res, err = e.s.Reconcile(context.Background())
	if err != nil || res != (ReconcileResult{Unchanged: 2}) {
		t.Errorf("second Reconcile = %+v, %v", res, err)
	}
}

func TestReconcileReindexesMetadata(t *testing.T) {
	e := newEnv(t, nil)
	e.set("a.md", "alpha #one")
	e.set("x/b.md", "beta [[a]]")
	e.poll()
	before := e.notes()
	if _, err := e.x.DB().Exec("UPDATE notes SET metadata_version = 0"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.x.DB().Exec("DELETE FROM note_tags"); err != nil {
		t.Fatal(err)
	}
	calls, gets := len(e.st.Calls()), e.st.Gets()

	res, err := e.s.Reconcile(context.Background())
	if err != nil || res != (ReconcileResult{Reindexed: 2}) {
		t.Fatalf("Reconcile = %+v, %v", res, err)
	}
	if len(e.st.Calls()) != calls || e.st.Gets() != gets {
		t.Errorf("Reconcile contacted storage: %v", e.st.Calls()[calls:])
	}
	for p, after := range e.notes() {
		if after != before[p] {
			t.Errorf("%s row changed:\n%+v\n%+v", p, before[p], after)
		}
	}
	if m, err := e.x.NoteMeta(context.Background(), "a.md"); err != nil || !slices.Equal(m.Tags, []string{"one"}) {
		t.Errorf("tags = %q, %v", m.Tags, err)
	}
	if r := e.records("index reconciled"); len(r) != 1 || r[0]["reindexed"] != float64(2) || r[0]["unchanged"] != float64(0) {
		t.Errorf("index reconciled = %v", r)
	}

	res, err = e.s.Reconcile(context.Background())
	if err != nil || res != (ReconcileResult{Unchanged: 2}) {
		t.Errorf("second Reconcile = %+v, %v", res, err)
	}
}

func TestReconcileDeletesRowWithoutFile(t *testing.T) {
	e := newEnv(t, nil)
	e.set("a.md", "alpha")
	e.set("b.md", "beta")
	e.poll()
	if err := os.Remove(filepath.Join(e.mirrorDir, "b.md")); err != nil {
		t.Fatal(err)
	}
	res, err := e.s.Reconcile(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if res != (ReconcileResult{DeletedRows: 1, Unchanged: 1}) {
		t.Errorf("result = %+v", res)
	}
	if _, ok := e.notes()["b.md"]; ok {
		t.Error("row kept")
	}
	// The next poll restores it.
	if pr := e.poll(); pr.Downloaded != 1 {
		t.Errorf("poll = %+v", pr)
	}
}

func TestReadyPersistsAcrossRestart(t *testing.T) {
	e := newEnv(t, nil)
	e.set("a.md", "alpha")
	e.poll()
	e.reopen(nil)
	if !e.s.Ready() {
		t.Fatal("new Syncer not Ready before its first poll")
	}
	// Storage unreachable after the restart: still ready.
	e.st.FailList(errors.New("down"))
	e.poll()
	if !e.s.Ready() {
		t.Error("Ready lost while storage is unreachable")
	}
}

func TestCancelDuringDownloads(t *testing.T) {
	e := newEnv(t, func(c *Config) { c.DownloadConcurrency = 2 })
	for i := range 4 {
		e.set(fmt.Sprintf("n%d.md", i), "note")
	}
	release := e.st.BlockGet(prefix + "n0.md")
	defer release()

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := e.s.Poll(ctx)
		done <- err
	}()
	deadline := time.Now().Add(5 * time.Second)
	for e.st.Gets() < 1 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Errorf("Poll err = %v, want context.Canceled", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Poll did not return promptly after cancellation")
	}
	if st := e.status(); st.LastAttemptAt != nil {
		t.Errorf("cancelled poll recorded an outcome: %+v", st)
	}

	// Leftover temporary files are gone after the mirror is reopened.
	writeMirror(t, e.mirrorDir, ".vault-gate-mcp/tmp/leftover", []byte("x"))
	e.reopen(nil)
	entries, err := os.ReadDir(filepath.Join(e.mirrorDir, ".vault-gate-mcp", "tmp"))
	if err != nil || len(entries) != 0 {
		t.Errorf("temporary files remain: %v, %v", entries, err)
	}
}

func TestRunPollsAndStops(t *testing.T) {
	e := newEnv(t, func(c *Config) { c.PollInterval = 10 * time.Millisecond })
	e.set("a.md", "alpha")
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		e.s.Run(ctx)
		close(done)
	}()
	deadline := time.Now().Add(5 * time.Second)
	for len(e.st.Calls()) < 3 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Run did not stop")
	}
	if !e.s.Ready() {
		t.Error("Run did not complete a poll")
	}
	lists := 0
	for _, c := range e.st.Calls() {
		if c == "List" {
			lists++
		}
	}
	if lists < 2 {
		t.Errorf("List calls = %d, want repeated polls", lists)
	}
}

func TestListingOutsidePrefixFails(t *testing.T) {
	e := newEnv(t, func(c *Config) { c.Prefix = "vault/" })
	e.set("a.md", "alpha")
	res, err := e.s.Poll(context.Background())
	if err != nil || res.Outcome != index.OutcomeSuccess {
		t.Fatalf("baseline: %+v, %v", res, err)
	}
	bad := &outsidePrefix{Storage: e.st}
	e.close()
	e.open()
	e.s.d.Storage = bad
	res = e.poll()
	if res.Outcome != index.OutcomeListingFailed || len(e.notes()) != 1 {
		t.Errorf("result = %+v, rows %d", res, len(e.notes()))
	}
}

// outsidePrefix adds a key outside the requested prefix to every listing.
type outsidePrefix struct{ storage.Storage }

func (o *outsidePrefix) List(ctx context.Context, p string, fn func(storage.Object) error) error {
	if err := fn(storage.Object{Key: "other/x.md", Size: 1, LastModified: t0}); err != nil {
		return err
	}
	return o.Storage.List(ctx, p, fn)
}

func TestLongPathSkipped(t *testing.T) {
	e := newEnv(t, nil)
	long := strings.Repeat(strings.Repeat("x", 200)+"/", 6) + "a.md"
	e.st.Set(prefix+long, []byte("x"), t0)
	res := e.poll()
	if res.Skipped != 1 || e.st.Gets() != 0 {
		t.Fatalf("result = %+v, Gets %d", res, e.st.Gets())
	}
	if sk, _ := e.x.Skipped(context.Background()); sk[prefix+long].Reason != index.ReasonInvalidPath {
		t.Errorf("skipped = %+v", sk)
	}
}
