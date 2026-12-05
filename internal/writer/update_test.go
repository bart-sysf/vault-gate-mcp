package writer

import (
	"context"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bart-sysf/vault-gate-mcp/internal/history"
	"github.com/bart-sysf/vault-gate-mcp/internal/index"
	"github.com/bart-sysf/vault-gate-mcp/internal/storage"
)

func TestAppendContent(t *testing.T) {
	for _, tc := range []struct{ current, text, want, hash string }{
		{"hello", "world\n", "hello\nworld\n", "sha256:4a1e67f2fe1d1cc7b31d0ca2ec441da4778203a036a77da10344c85e24ff0f92"},
		{"# Plan\n\nLaunch in Q2.\n", "- [ ] Book venue\n", "# Plan\n\nLaunch in Q2.\n- [ ] Book venue\n", "sha256:1f4b6bd86d2fc9bc72b0f670490136ce42e40db182482bfc4f1ff1f47c388f81"},
		{"", "x", "x", ""},
	} {
		got := AppendContent([]byte(tc.current), []byte(tc.text))
		if string(got) != tc.want {
			t.Errorf("AppendContent(%q, %q) = %q, want %q", tc.current, tc.text, got, tc.want)
		}
		if tc.hash != "" && index.ContentHash(got) != tc.hash {
			t.Errorf("hash of %q = %s, want %s", got, index.ContentHash(got), tc.hash)
		}
	}
}

func TestEditContent(t *testing.T) {
	got, err := EditContent([]byte("# Plan\n\nLaunch in Q2.\n"), "Q2", "Q3")
	if err != nil || string(got) != "# Plan\n\nLaunch in Q3.\n" {
		t.Errorf("EditContent = %q, %v", got, err)
	}
	if index.ContentHash(got) != "sha256:92e54f4f6d8e8d93afe71b3d2fcf8399d8ec468419c7911b114e9242f3e680c2" {
		t.Errorf("hash = %s", index.ContentHash(got))
	}
	for _, tc := range []struct {
		current, old string
		count        int
	}{{"aaa", "aa", 2}, {"banana", "a", 3}} {
		_, err := EditContent([]byte(tc.current), tc.old, "x")
		var ae *AmbiguousError
		if !errors.As(err, &ae) || ae.Count != tc.count {
			t.Errorf("EditContent(%q, %q) err = %v, want AmbiguousError{%d}", tc.current, tc.old, err, tc.count)
		}
	}
	if _, err := EditContent([]byte("abc"), "x", "y"); !errors.Is(err, ErrNoMatch) {
		t.Errorf("no match err = %v", err)
	}
	if got, err := EditContent([]byte("Abc abc"), "abc", "x"); err != nil || string(got) != "Abc x" {
		t.Errorf("byte-exact edit = %q, %v", got, err)
	}
}

const (
	planPath = "Projects/Plan.md"
	planOld  = "# Plan\n\nLaunch in Q2.\n"
	planNew  = "# Plan\n\nLaunch in Q3.\n"
	planRev  = "sha256:14b61b3326c0f6f0a8a2646b82ed55b6e6f904c059d1615e5dae6f3dfb9f8a07"
	newRev   = "sha256:92e54f4f6d8e8d93afe71b3d2fcf8399d8ec468419c7911b114e9242f3e680c2"
	staleRev = "sha256:5891b5b522d5df086d0ff0b110fbd9d21bb4fc7163af34d08286a2e846f6be03"
	opID     = "op_0011223344556677"
)

var updateRand = []byte{0x00, 0x11, 0x22, 0x33, 0x44, 0x55, 0x66, 0x77, 0x88, 0x99, 0xaa, 0xbb, 0xcc, 0xdd, 0xee, 0xff}

// editIn is the edit_note tool input.
type editIn struct {
	Path             string `json:"path"`
	ExpectedRevision string `json:"expected_revision"`
	OldText          string `json:"old_text"`
	NewText          string `json:"new_text"`
}

// planEnv is the Design worked example: Plan.md with metadata, indexed.
func planEnv(t *testing.T, setting string) *env {
	t.Helper()
	e := newEnv(t, setting, updateRand)
	e.st.Set(prefix+planPath, []byte(planOld), t0)
	e.st.SetMeta(prefix+planPath, "text/markdown", map[string]string{"mtime": "1764842400.123", "ctime": "1764842400.123"})
	e.index(planPath, planOld)
	return e
}

func editReq(expected string) UpdateRequest {
	return UpdateRequest{
		Client: "agent", Tool: "edit_note", Path: planPath, ExpectedRevision: expected, Mode: ModeGuarded,
		Change: func(cur []byte) ([]byte, error) { return EditContent(cur, "Q2", "Q3") },
		Input:  editIn{Path: planPath, ExpectedRevision: expected, OldText: "Q2", NewText: "Q3"},
	}
}

func replaceReq(expected, content string) UpdateRequest {
	return UpdateRequest{
		Client: "agent", Tool: "replace_note", Path: planPath, ExpectedRevision: expected, Mode: ModeGuarded,
		Change: func([]byte) ([]byte, error) { return []byte(content), nil },
	}
}

func (e *env) update(req UpdateRequest) (UpdateResult, error) {
	return e.w.Update(context.Background(), req)
}

func (e *env) stored(key string) (string, storage.ObjectInfo) {
	e.t.Helper()
	data, info, err := e.st.Get(context.Background(), key, 1<<20)
	if err != nil {
		e.t.Fatal(err)
	}
	return string(data), info
}

func (e *env) indexedHash(rel string) string {
	e.t.Helper()
	n, err := e.x.NoteByPath(context.Background(), rel)
	if err != nil {
		e.t.Fatal(err)
	}
	return n.ContentHash
}

// files lists the files under dir of the history directory, relative to it.
func (e *env) files(dir string) []string {
	e.t.Helper()
	var out []string
	root := filepath.Join(e.hdir, dir)
	_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			rel, _ := filepath.Rel(e.hdir, p)
			out = append(out, filepath.ToSlash(rel))
		}
		return nil
	})
	return out
}

func (e *env) allOps() []index.Operation {
	var ops []index.Operation
	for _, s := range []string{index.OpPending, index.OpApplied, index.OpFailed, index.OpUncertain, index.OpNotApplied} {
		ops = append(ops, e.ops(s)...)
	}
	return ops
}

// recorder keeps the options of the last Put.
type recorder struct {
	*storage.Memory
	mu   sync.Mutex
	last *storage.PutOptions
}

func (r *recorder) Put(ctx context.Context, key string, data []byte, opts storage.PutOptions) (string, error) {
	r.mu.Lock()
	o := opts
	r.last = &o
	r.mu.Unlock()
	return r.Memory.Put(ctx, key, data, opts)
}

func (r *recorder) opts(t *testing.T) storage.PutOptions {
	t.Helper()
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.last == nil {
		t.Fatal("no Put")
	}
	return *r.last
}

func TestUpdateGuarded(t *testing.T) {
	e := planEnv(t, "none")
	res, err := e.update(editReq(planRev))
	if err != nil {
		t.Fatal(err)
	}
	if got := e.st.Calls(); !slices.Equal(got, []string{"Get", "Put", "Get"}) {
		t.Errorf("calls = %v", got)
	}
	data, info := e.stored(prefix + planPath)
	if data != planNew || info.ContentType != "text/markdown" ||
		!maps.Equal(info.Metadata, map[string]string{"mtime": "1796378400.000", "ctime": "1764842400.123"}) {
		t.Errorf("stored %q, %q, %v", data, info.ContentType, info.Metadata)
	}
	want := UpdateResult{Path: planPath, Revision: newRev, PreviousRevision: planRev, OperationID: opID, SizeBytes: 22, Changed: true}
	if res != want {
		t.Errorf("result = %+v\nwant %+v", res, want)
	}
	backup := "backups/Projects/Plan.md/20261204T100000Z-" + opID
	if got := e.files("backups"); !slices.Equal(got, []string{backup + ".json", backup + ".md"}) {
		t.Errorf("backups = %v", got)
	}
	if b, _ := os.ReadFile(filepath.Join(e.hdir, backup+".md")); string(b) != planOld {
		t.Errorf("backup = %q", b)
	}
	if got := e.files("pending"); len(got) != 0 {
		t.Errorf("pending = %v", got)
	}
	ops := e.allOps()
	if len(ops) != 1 || ops[0].ID != opID || ops[0].State != index.OpApplied || ops[0].BaseHash != planRev ||
		ops[0].ContentHash != newRev || ops[0].Tool != "edit_note" || ops[0].Path != planPath {
		t.Errorf("journal = %+v", ops)
	}
	if e.indexedHash(planPath) != newRev {
		t.Error("index does not hold the new revision")
	}
	if !strings.Contains(e.logs.String(), `"msg":"note updated","client":"agent","path":"Projects/Plan.md","operation_id":"op_0011223344556677","atomic_update":false`) {
		t.Errorf("logs = %s", e.logs)
	}
}

func TestUpdateConditionalFull(t *testing.T) {
	for _, mode := range []string{ModeGuarded, ModeConditional} {
		e := planEnv(t, "full")
		rec := &recorder{Memory: e.st}
		e.open(rec, updateRand)
		_, info := e.stored(prefix + planPath)
		req := editReq(planRev)
		req.Mode = mode
		res, err := e.update(req)
		if err != nil {
			t.Fatal(err)
		}
		if opts := rec.opts(t); opts.IfMatch != info.ETag || opts.IfNoneMatch {
			t.Errorf("%s: PutOptions = %+v, want IfMatch %s", mode, opts, info.ETag)
		}
		if !res.Atomic {
			t.Errorf("%s: Atomic = false", mode)
		}
	}
	for setting, want := range map[string]error{"none": ErrUnsupportedMode, "create": ErrUnsupportedMode, "auto": ErrUnavailable} {
		e := planEnv(t, setting)
		req := editReq(planRev)
		req.Mode = ModeConditional
		_, err := e.update(req)
		wantErr(t, err, want, planPath)
		if got := e.st.Calls(); len(got) != 0 {
			t.Errorf("%s: calls = %v", setting, got)
		}
	}
	// guarded with an unknown capability is unavailable too.
	e := planEnv(t, "auto")
	_, err := e.update(editReq(planRev))
	wantErr(t, err, ErrUnavailable, planPath)
}

func TestUpdateConflict(t *testing.T) {
	e := planEnv(t, "none")
	e.index(planPath, "stale local copy")
	_, err := e.update(editReq(staleRev))
	werr := wantErr(t, err, nil, planPath)
	var ce *ConflictError
	if !errors.As(err, &ce) || *ce != (ConflictError{Current: planRev, ConflictID: "cf_0011223344556677"}) {
		t.Fatalf("err = %#v", err)
	}
	if werr.OperationID != "" {
		t.Errorf("OperationID = %q", werr.OperationID)
	}
	if got := e.st.Calls(); !slices.Equal(got, []string{"Get"}) {
		t.Errorf("calls = %v", got)
	}
	if got := e.files("backups"); len(got) != 0 {
		t.Errorf("backups = %v", got)
	}
	if ops := e.allOps(); len(ops) != 0 {
		t.Errorf("journal = %+v", ops)
	}
	sidecar, err := os.ReadFile(filepath.Join(e.hdir, "conflicts", "20261204T100000Z-cf_0011223344556677.json"))
	if err != nil {
		t.Fatal(err)
	}
	want := `{"kind":"conflict","id":"cf_0011223344556677","path":"Projects/Plan.md","expected_revision":"sha256:5891b5b522d5df086d0ff0b110fbd9d21bb4fc7163af34d08286a2e846f6be03","current_revision":"sha256:14b61b3326c0f6f0a8a2646b82ed55b6e6f904c059d1615e5dae6f3dfb9f8a07","client":"agent","tool":"edit_note","input":{"path":"Projects/Plan.md","expected_revision":"sha256:5891b5b522d5df086d0ff0b110fbd9d21bb4fc7163af34d08286a2e846f6be03","old_text":"Q2","new_text":"Q3"},"created_at":"2026-12-04T10:00:00Z"}` + "\n"
	if string(sidecar) != want {
		t.Errorf("sidecar = %s\nwant %s", sidecar, want)
	}
	if e.indexedHash(planPath) != planRev {
		t.Error("index not refreshed to the current revision")
	}
}

// interloper changes the object right before every Put, like another writer
// between our Get and Put.
type interloper struct {
	*storage.Memory
	data string
}

func (s *interloper) Put(ctx context.Context, key string, data []byte, opts storage.PutOptions) (string, error) {
	s.Memory.Set(key, []byte(s.data), t0)
	return s.Memory.Put(ctx, key, data, opts)
}

func TestUpdateIfMatchRejected(t *testing.T) {
	e := planEnv(t, "full")
	other := "# Plan\n\nLaunch in Q4.\n"
	e.open(&interloper{Memory: e.st, data: other}, updateRand)
	_, err := e.update(editReq(planRev))
	werr := wantErr(t, err, nil, planPath)
	var ce *ConflictError
	if !errors.As(err, &ce) || *ce != (ConflictError{Current: index.ContentHash([]byte(other)), ConflictID: "cf_8899aabbccddeeff"}) {
		t.Fatalf("err = %#v", err)
	}
	if werr.OperationID != opID {
		t.Errorf("OperationID = %q", werr.OperationID)
	}
	if ops := e.ops(index.OpFailed); len(ops) != 1 || ops[0].Error != "precondition" {
		t.Errorf("failed = %+v", ops)
	}
	if got := e.files("pending"); len(got) != 0 {
		t.Errorf("pending = %v", got)
	}
	if got := e.files("backups"); len(got) != 2 {
		t.Errorf("backups = %v", got)
	}
	recs, _, err := history.List(e.hdir)
	if err != nil {
		t.Fatal(err)
	}
	var conflict history.Record
	for _, r := range recs {
		if r.Kind == history.KindConflict {
			conflict = r
		}
	}
	if conflict.OperationID != opID || conflict.CurrentRevision != ce.Current || conflict.ExpectedRevision != planRev {
		t.Errorf("conflict sidecar = %+v", conflict)
	}
	if e.indexedHash(planPath) != ce.Current {
		t.Error("index not refreshed")
	}
	if data, _ := e.stored(prefix + planPath); data != other {
		t.Errorf("stored = %q", data)
	}
}

func TestUpdateReplacedAfterWrite(t *testing.T) {
	e := planEnv(t, "none")
	other := "# Plan\n\nSomeone else.\n"
	e.st.OnNextPut(func() { e.st.Set(prefix+planPath, []byte(other), t0) })
	_, err := e.update(editReq(planRev))
	werr := wantErr(t, err, nil, planPath)
	var ce *ConflictError
	if !errors.As(err, &ce) || *ce != (ConflictError{Current: index.ContentHash([]byte(other)), ConflictID: "cf_8899aabbccddeeff", Replaced: true}) {
		t.Fatalf("err = %#v", err)
	}
	if werr.OperationID != opID {
		t.Errorf("OperationID = %q", werr.OperationID)
	}
	if ops := e.ops(index.OpApplied); len(ops) != 1 || ops[0].Error != "replaced after write" {
		t.Errorf("applied = %+v", ops)
	}
	b, err := os.ReadFile(filepath.Join(e.hdir, "conflicts", "20261204T100000Z-cf_8899aabbccddeeff.json"))
	if err != nil || !strings.Contains(string(b), `"operation_id":"op_0011223344556677"`) {
		t.Errorf("sidecar = %s, %v", b, err)
	}
	if got := e.files("pending"); len(got) != 0 {
		t.Errorf("pending = %v", got)
	}
	if e.indexedHash(planPath) != ce.Current {
		t.Error("mirror does not hold the other content")
	}
	if !strings.Contains(e.logs.String(), `"msg":"update replaced after write"`) {
		t.Errorf("logs = %s", e.logs)
	}
}

func TestUpdateAmbiguousPut(t *testing.T) {
	t.Run("applied", func(t *testing.T) {
		e := planEnv(t, "none")
		e.st.FailNextPut(errors.New("connection reset"), true)
		res, err := e.update(editReq(planRev))
		if err != nil || res.Revision != newRev {
			t.Fatalf("Update = %+v, %v", res, err)
		}
		if got := e.st.Calls(); !slices.Equal(got, []string{"Get", "Put", "Get"}) {
			t.Errorf("calls = %v", got)
		}
		if ops := e.ops(index.OpApplied); len(ops) != 1 {
			t.Errorf("applied = %+v", ops)
		}
		if got := e.files("pending"); len(got) != 0 {
			t.Errorf("pending = %v", got)
		}
		if e.indexedHash(planPath) != newRev {
			t.Error("index not updated")
		}
	})
	t.Run("uncertain", func(t *testing.T) {
		e := planEnv(t, "none")
		e.st.FailNextPut(errors.New("connection reset"), false)
		_, err := e.update(editReq(planRev))
		var ue *UncertainError
		if !errors.As(err, &ue) || ue.OperationID != opID || ue.Path != planPath {
			t.Fatalf("err = %v", err)
		}
		wantErr(t, err, nil, planPath)
		if ops := e.ops(index.OpUncertain); len(ops) != 1 || ops[0].Error != "no response" {
			t.Errorf("uncertain = %+v", ops)
		}
		if b, err := os.ReadFile(filepath.Join(e.hdir, "pending", opID+".md")); err != nil || string(b) != planNew {
			t.Errorf("pending copy = %q, %v", b, err)
		}
		if _, err := os.Stat(filepath.Join(e.hdir, "pending", opID+".json")); err != nil {
			t.Error(err)
		}
	})
	t.Run("rejected", func(t *testing.T) {
		e := planEnv(t, "none")
		e.st.FailNextPut(&storage.StatusError{Code: 403, Err: errors.New("forbidden")}, false)
		_, err := e.update(editReq(planRev))
		wantErr(t, err, ErrRejected, planPath)
		if ops := e.ops(index.OpFailed); len(ops) != 1 || ops[0].Error != "status 403" {
			t.Errorf("failed = %+v", ops)
		}
		if got := e.files("pending"); len(got) != 0 {
			t.Errorf("pending = %v", got)
		}
	})
}

func TestUpdateNoChange(t *testing.T) {
	e := planEnv(t, "none")
	res, err := e.update(replaceReq(planRev, planOld))
	if err != nil {
		t.Fatal(err)
	}
	want := UpdateResult{Path: planPath, Revision: planRev, PreviousRevision: planRev, SizeBytes: int64(len(planOld))}
	if res != want {
		t.Errorf("result = %+v", res)
	}
	if got := e.st.Calls(); !slices.Equal(got, []string{"Get"}) {
		t.Errorf("calls = %v", got)
	}
	if got := e.files(""); len(got) != 0 {
		t.Errorf("history = %v", got)
	}
	if ops := e.allOps(); len(ops) != 0 {
		t.Errorf("journal = %+v", ops)
	}
}

func TestUpdateErrors(t *testing.T) {
	e := planEnv(t, "none")
	req := editReq(planRev)
	req.Path = "Missing.md"
	_, err := e.update(req)
	wantErr(t, err, ErrNotFound, "Missing.md")

	_, err = e.update(replaceReq(planRev, strings.Repeat("x", 1025)))
	wantErr(t, err, ErrTooLarge, planPath)

	e.st.Set(prefix+"Big.md", []byte(strings.Repeat("x", 1025)), t0)
	req = editReq(planRev)
	req.Path = "Big.md"
	_, err = e.update(req)
	wantErr(t, err, ErrTooLarge, "Big.md")

	e.st.FailGet(prefix+planPath, errors.New("connection refused"))
	_, err = e.update(editReq(planRev))
	wantErr(t, err, ErrUnavailable, planPath)
	e.st.FailGet(prefix+planPath, nil)

	for _, tc := range []struct {
		old    string
		target error
	}{{"Q9", ErrNoMatch}, {"n", nil}} {
		req := editReq(planRev)
		req.Change = func(cur []byte) ([]byte, error) { return EditContent(cur, tc.old, "x") }
		_, err := e.update(req)
		wantErr(t, err, tc.target, planPath)
		if tc.target == nil {
			var ae *AmbiguousError
			if !errors.As(err, &ae) || ae.Count != 3 {
				t.Errorf("err = %v, want AmbiguousError{3}", err)
			}
		}
	}

	// A history directory where backups/ can't be created.
	if err := os.WriteFile(filepath.Join(e.hdir, "backups"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	before := len(e.st.Calls())
	_, err = e.update(editReq(planRev))
	if werr := wantErr(t, err, ErrBackup, planPath); werr.OperationID != "" {
		t.Errorf("OperationID = %q", werr.OperationID)
	}
	if got := e.st.Calls()[before:]; !slices.Equal(got, []string{"Get"}) {
		t.Errorf("calls = %v", got)
	}
	if ops := e.allOps(); len(ops) != 0 {
		t.Errorf("journal = %+v", ops)
	}
	if data, _ := e.stored(prefix + planPath); data != planOld {
		t.Errorf("stored = %q", data)
	}
}

func TestUpdateMetadata(t *testing.T) {
	for _, tc := range []struct {
		name        string
		contentType string
		md          map[string]string
		wantType    string
		wantMD      map[string]string
	}{
		{"no mtime", "text/plain", map[string]string{"ctime": "1"}, "text/plain", map[string]string{"ctime": "1"}},
		{"millisecond mtime", "text/markdown", map[string]string{"mtime": "1764842400123", "x": "y"}, "text/markdown", map[string]string{"mtime": "1796378400.000", "x": "y"}},
		{"empty", "", nil, "text/markdown; charset=utf-8", nil},
	} {
		e := planEnv(t, "none")
		e.st.SetMeta(prefix+planPath, tc.contentType, tc.md)
		rec := &recorder{Memory: e.st}
		e.open(rec, updateRand)
		if _, err := e.update(editReq(planRev)); err != nil {
			t.Fatal(err)
		}
		opts := rec.opts(t)
		if opts.ContentType != tc.wantType || len(opts.Metadata) != len(tc.wantMD) || (len(tc.wantMD) > 0 && !maps.Equal(opts.Metadata, tc.wantMD)) {
			t.Errorf("%s: PutOptions = %+v", tc.name, opts)
		}
	}
	if got := updateMetadata(map[string]string{"mtime": "0"}, time.Date(2026, 12, 4, 10, 0, 0, 123_456_789, time.UTC)); got["mtime"] != "1796378400.123" {
		t.Errorf("mtime = %s", got["mtime"])
	}
}

func TestReconcileUpdates(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t, "none", nil)
	timeout := e.cfg.RequestTimeout
	old := t0.Add(-2*timeout - time.Second)
	add := func(id, path, content, base string, updated time.Time) {
		t.Helper()
		op := index.Operation{
			ID: id, Client: "agent", Tool: "edit_note", Path: path, ContentHash: index.ContentHash([]byte(content)),
			State: index.OpUncertain, CreatedAt: updated, UpdatedAt: updated,
		}
		if base != "" {
			op.BaseHash = index.ContentHash([]byte(base))
			r := history.Record{Kind: history.KindPending, Path: path, OperationID: id, Client: "agent", Tool: "edit_note", CreatedAt: t0.Format(time.RFC3339)}
			if err := e.hist.SavePending(r, []byte(content)); err != nil {
				t.Fatal(err)
			}
		} else {
			op.Tool = "create_note"
		}
		if err := e.x.InsertOperation(ctx, op); err != nil {
			t.Fatal(err)
		}
	}
	add("op_new", "a.md", "new", "base", t0)
	e.st.Set(prefix+"a.md", []byte("new"), t0)
	add("op_recent", "b.md", "new", "base", t0.Add(-time.Second))
	e.st.Set(prefix+"b.md", []byte("base"), t0)
	add("op_unchanged", "c.md", "new", "base", old)
	e.st.Set(prefix+"c.md", []byte("base"), t0)
	add("op_other", "d.md", "new", "base", t0)
	e.st.Set(prefix+"d.md", []byte("other"), t0)
	add("op_gone", "e.md", "new", "base", old)
	add("op_create", "f.md", "ours", "", t0)
	e.st.Set(prefix+"f.md", []byte("ours"), t0)
	add("op_create_absent", "g.md", "ours", "", old)

	e.w.Reconcile(ctx)

	state := map[string]string{}
	for _, op := range e.allOps() {
		state[op.ID] = op.State + "/" + op.Error
	}
	want := map[string]string{
		"op_new":           "applied/",
		"op_recent":        "uncertain/",
		"op_unchanged":     "not_applied/unchanged",
		"op_other":         "not_applied/different content at path",
		"op_gone":          "not_applied/absent",
		"op_create":        "applied/",
		"op_create_absent": "not_applied/absent",
	}
	if !maps.Equal(state, want) {
		t.Errorf("states = %v\nwant %v", state, want)
	}
	if got := e.files("pending"); !slices.Equal(got, []string{"pending/op_recent.json", "pending/op_recent.md"}) {
		t.Errorf("pending = %v", got)
	}
	if n := strings.Count(e.logs.String(), `"msg":"operation resolved"`); n != 6 {
		t.Errorf("resolved logs = %d, want 6", n)
	}
}

func TestAfterPollPrunes(t *testing.T) {
	e := newEnv(t, "none", nil)
	old := t0.Add(-91 * 24 * time.Hour)
	for i := range 12 {
		r := history.Record{Kind: history.KindBackup, Path: planPath, OperationID: "op_" + strings.Repeat(string(rune('a'+i)), 16),
			Client: "agent", Tool: "edit_note", CreatedAt: old.Add(time.Duration(i) * time.Minute).Format(time.RFC3339)}
		if err := e.hist.SaveBackup(r, []byte("x")); err != nil {
			t.Fatal(err)
		}
	}
	e.w.AfterPoll(context.Background())
	if got := e.files("backups"); len(got) != 20 {
		t.Errorf("backups = %d files, want 20", len(got))
	}
	for _, f := range e.files("backups") {
		if strings.Contains(f, "op_aaaa") || strings.Contains(f, "op_bbbb") {
			t.Errorf("oldest backup kept: %s", f)
		}
	}
	if !strings.Contains(e.logs.String(), `"msg":"backups pruned","count":2`) {
		t.Errorf("logs = %s", e.logs)
	}
	e.w.AfterPoll(context.Background())
	if strings.Count(e.logs.String(), `"msg":"backups pruned"`) != 1 {
		t.Error("pruned logged without deletions")
	}
}

// etagless hides the ETag of every Get, like a backend that sends none.
type etagless struct{ *recorder }

func (s etagless) Get(ctx context.Context, key string, maxBytes int64) ([]byte, storage.ObjectInfo, error) {
	data, info, err := s.recorder.Get(ctx, key, maxBytes)
	info.ETag = ""
	return data, info, err
}

func TestUpdateFullWithoutETag(t *testing.T) {
	e := planEnv(t, "full")
	rec := &recorder{Memory: e.st}
	e.open(etagless{rec}, updateRand)
	res, err := e.update(editReq(planRev))
	if err != nil {
		t.Fatal(err)
	}
	if res.Atomic || rec.opts(t).IfMatch != "" {
		t.Errorf("Atomic = %v, IfMatch = %q; want false, empty", res.Atomic, rec.opts(t).IfMatch)
	}
}

func TestUpdatePendingCopyFails(t *testing.T) {
	e := planEnv(t, "none")
	// pending/<op>.json is a directory, so the sidecar write fails after the
	// content file was written.
	if err := os.MkdirAll(filepath.Join(e.hdir, "pending", opID+".json", "x"), 0o700); err != nil {
		t.Fatal(err)
	}
	_, err := e.update(editReq(planRev))
	if werr := wantErr(t, err, ErrBackup, planPath); werr.OperationID != opID {
		t.Errorf("OperationID = %q", werr.OperationID)
	}
	if ops := e.ops(index.OpFailed); len(ops) != 1 || ops[0].Error != "pending copy failed" {
		t.Errorf("failed = %+v", ops)
	}
	if _, err := os.Stat(filepath.Join(e.hdir, "pending", opID+".md")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("orphan pending content: %v", err)
	}
	if got := e.st.Calls(); slices.Contains(got, "Put") {
		t.Errorf("calls = %v", got)
	}
}
