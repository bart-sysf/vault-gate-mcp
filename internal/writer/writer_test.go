package writer

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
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

const (
	prefix = "vault/"
	// marker is note content; no log line may contain it.
	marker = "BODY-MARKER-91ab"
)

var t0 = time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC)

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

// fakeLocal indexes created notes, as the syncer's ApplyLocal does.
type fakeLocal struct {
	x    *index.Index
	fail error
}

func (f *fakeLocal) ApplyLocal(ctx context.Context, rel string, data []byte, etag string) error {
	if f.fail != nil {
		return f.fail
	}
	n := index.Note{
		Path: rel, ContentHash: index.ContentHash(data), SizeBytes: int64(len(data)),
		RemoteETag: etag, RemoteSize: int64(len(data)), IndexedAt: t0, SyncState: index.StateSynced,
	}
	return f.x.UpsertNote(ctx, n, string(data))
}

// scripted returns queued errors from Put before delegating to Memory.
type scripted struct {
	*storage.Memory
	mu   sync.Mutex
	errs []error
}

func (s *scripted) Put(ctx context.Context, key string, data []byte, opts storage.PutOptions) (string, error) {
	s.mu.Lock()
	if len(s.errs) > 0 {
		err := s.errs[0]
		s.errs = s.errs[1:]
		s.mu.Unlock()
		_, _ = s.Memory.Head(ctx, key) // record a call without storing
		return "", err
	}
	s.mu.Unlock()
	return s.Memory.Put(ctx, key, data, opts)
}

type env struct {
	t     *testing.T
	st    *storage.Memory
	x     *index.Index
	local *fakeLocal
	caps  *Capabilities
	hist  *history.History
	hdir  string
	logs  *syncedBuffer
	now   time.Time
	cfg   Config
	w     *Writer
}

func newEnv(t *testing.T, setting string, rnd []byte) *env {
	t.Helper()
	x, err := index.Open(context.Background(), filepath.Join(t.TempDir(), "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = x.Close() })
	hdir := t.TempDir()
	hist, err := history.Open(hdir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = hist.Close() })
	e := &env{
		hist: hist, hdir: hdir,
		t: t, st: storage.NewMemory(), x: x, local: &fakeLocal{x: x},
		caps: NewCapabilities(setting), logs: &syncedBuffer{}, now: t0,
		cfg: Config{
			Prefix: prefix, Exclude: []string{"Templates"}, MaxNoteSize: 1024,
			RequestTimeout: 5 * time.Second, RetentionDays: 90, MinimumRevisions: 10,
		},
	}
	t.Cleanup(func() {
		if strings.Contains(e.logs.String(), marker) {
			t.Errorf("a log line contains note content:\n%s", e.logs)
		}
	})
	e.open(e.st, rnd)
	return e
}

func (e *env) open(st storage.Storage, rnd []byte) {
	e.t.Helper()
	d := Deps{
		Storage: st, Index: e.x, Local: e.local, Caps: e.caps, History: e.hist,
		Log: slog.New(slog.NewJSONHandler(e.logs, &slog.HandlerOptions{Level: slog.LevelDebug})),
		Now: func() time.Time { return e.now },
	}
	if rnd != nil {
		d.Rand = bytes.NewReader(rnd)
	}
	w, err := New(context.Background(), e.cfg, d)
	if err != nil {
		e.t.Fatal(err)
	}
	e.w = w
}

func allow(string) bool { return true }

func (e *env) create(req Request) (Result, error) {
	if req.CanWrite == nil {
		req.CanWrite = allow
	}
	req.Client, req.Tool = "agent", "create_note"
	return e.w.Create(context.Background(), req)
}

func (e *env) ops(state string) []index.Operation {
	e.t.Helper()
	ops, err := e.x.OperationsByState(context.Background(), state)
	if err != nil {
		e.t.Fatal(err)
	}
	return ops
}

func (e *env) index(rel, content string) {
	e.t.Helper()
	if err := e.local.ApplyLocal(context.Background(), rel, []byte(content), `"x"`); err != nil {
		e.t.Fatal(err)
	}
}

func wantErr(t *testing.T, err, target error, path string) *Error {
	t.Helper()
	var werr *Error
	if !errors.As(err, &werr) {
		t.Fatalf("err = %v (%T), want *writer.Error", err, err)
	}
	if target != nil && !errors.Is(err, target) {
		t.Errorf("err = %v, want %v", err, target)
	}
	if werr.Path != path {
		t.Errorf("Error.Path = %q, want %q", werr.Path, path)
	}
	return werr
}

var exampleRand = []byte{0x4f, 0x9a, 0x01, 0xc2, 0x00, 0x11, 0x22, 0x33, 0x44, 0x55, 0x66, 0x77}

func TestCleanTitle(t *testing.T) {
	for in, want := range map[string]string{
		"Garage configuration":     "Garage configuration",
		"  Q3: plan / review?  ":   "Q3 plan review",
		"...hidden":                "hidden",
		"#tag [[x]]":               "tag x",
		"":                         "Untitled",
		"a\tb\x00c\u0085d":         "a b c d",
		`<>|*"^\`:                  "Untitled",
		". . .":                    "Untitled",
		"Café   au lait":           "Café au lait",
		"trailing dot.":            "trailing dot.",
		"  leading . dots and  ..": "leading . dots and ..",
	} {
		if got := CleanTitle(in); got != want {
			t.Errorf("CleanTitle(%q) = %q, want %q", in, got, want)
		}
	}
	long := strings.Repeat("é", 150) // 300 bytes
	got := CleanTitle(long)
	if len(got) != 200 || !strings.HasPrefix(long, got) {
		t.Errorf("long title cut to %d bytes: %q", len(got), got)
	}
	odd := "a" + strings.Repeat("é", 150) // a rune boundary at 199, not 200
	if got := CleanTitle(odd); len(got) != 199 || !strings.HasPrefix(odd, got) {
		t.Errorf("odd title cut to %d bytes", len(got))
	}
}

func TestCreateGeneratedName(t *testing.T) {
	e := newEnv(t, "full", exampleRand)
	res, err := e.create(Request{Folder: "Inbox", Base: "Garage configuration", Content: []byte("hello\n")})
	if err != nil {
		t.Fatal(err)
	}
	want := Result{
		Path:        "Inbox/Garage configuration 4f9a01c2.md",
		Revision:    "sha256:5891b5b522d5df086d0ff0b110fbd9d21bb4fc7163af34d08286a2e846f6be03",
		OperationID: "op_0011223344556677",
		SizeBytes:   6,
		Atomic:      true,
	}
	if res != want {
		t.Errorf("Result = %+v, want %+v", res, want)
	}
	data, info, err := e.st.Get(context.Background(), prefix+want.Path, 100)
	if err != nil || string(data) != "hello\n" || info.ContentType != "text/markdown; charset=utf-8" || len(info.Metadata) != 0 {
		t.Errorf("stored = %q, %+v, %v", data, info, err)
	}
	if ops := e.ops(index.OpApplied); len(ops) != 1 || ops[0].ID != want.OperationID || ops[0].Path != want.Path ||
		ops[0].Client != "agent" || ops[0].Tool != "create_note" || ops[0].ContentHash != want.Revision {
		t.Errorf("journal = %+v", ops)
	}
	if n, err := e.x.NoteByPath(context.Background(), want.Path); err != nil || n.RemoteETag != info.ETag {
		t.Errorf("index row = %+v, %v", n, err)
	}
	if !strings.Contains(e.logs.String(), `"msg":"note created"`) || !strings.Contains(e.logs.String(), `"atomic_create":true`) {
		t.Errorf("logs = %s", e.logs)
	}
}

func TestCreateExactPath(t *testing.T) {
	ctx := context.Background()
	const p = "Projects/Garage.md"

	t.Run("success and index row", func(t *testing.T) {
		e := newEnv(t, "full", nil)
		res, err := e.create(Request{Path: p, Content: []byte(marker)})
		if err != nil || res.Path != p || !res.Atomic {
			t.Fatalf("Create = %+v, %v", res, err)
		}
		calls := len(e.st.Calls())
		_, err = e.create(Request{Path: p, Content: []byte("other")})
		wantErr(t, err, ErrExists, p)
		if len(e.st.Calls()) != calls {
			t.Errorf("storage called for an indexed path: %v", e.st.Calls()[calls:])
		}
	})

	t.Run("none head hit", func(t *testing.T) {
		e := newEnv(t, "none", nil)
		e.st.Set(prefix+p, []byte("human"), t0)
		_, err := e.create(Request{Path: p, Content: []byte(marker)})
		werr := wantErr(t, err, ErrExists, p)
		if werr.OperationID != "" {
			t.Errorf("OperationID = %q, want none", werr.OperationID)
		}
		if got := e.st.Calls(); !slices.Equal(got, []string{"Head"}) {
			t.Errorf("calls = %v", got)
		}
	})

	t.Run("full existing object", func(t *testing.T) {
		e := newEnv(t, "full", nil)
		e.st.Set(prefix+p, []byte("human"), t0)
		_, err := e.create(Request{Path: p, Content: []byte(marker)})
		werr := wantErr(t, err, ErrExists, p)
		if ops := e.ops(index.OpFailed); len(ops) != 1 || ops[0].Error != "exists" || ops[0].ID != werr.OperationID {
			t.Errorf("journal = %+v", ops)
		}
		if data, _, _ := e.st.Get(ctx, prefix+p, 100); string(data) != "human" {
			t.Errorf("object overwritten: %q", data)
		}
	})

	t.Run("409 once then success", func(t *testing.T) {
		e := newEnv(t, "full", nil)
		st := &scripted{Memory: e.st, errs: []error{storage.ErrConditionalConflict}}
		e.open(st, nil)
		if _, err := e.create(Request{Path: p, Content: []byte(marker)}); err != nil {
			t.Fatal(err)
		}
		if ops := e.ops(index.OpFailed); len(ops) != 1 || ops[0].Error != "conflict" {
			t.Errorf("journal = %+v", ops)
		}
	})

	t.Run("409 twice", func(t *testing.T) {
		e := newEnv(t, "full", nil)
		st := &scripted{Memory: e.st, errs: []error{storage.ErrConditionalConflict, storage.ErrConditionalConflict}}
		e.open(st, nil)
		_, err := e.create(Request{Path: p, Content: []byte(marker)})
		wantErr(t, err, ErrRejected, p)
		if ops := e.ops(index.OpFailed); len(ops) != 2 {
			t.Errorf("journal = %+v", ops)
		}
	})
}

func TestCreateConcurrentExactPath(t *testing.T) {
	e := newEnv(t, "none", nil)
	const p = "Projects/Garage.md"
	contents := []string{marker + " one", marker + " two"}
	errs := make([]error, 2)
	var wg sync.WaitGroup
	for i := range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, errs[i] = e.create(Request{Path: p, Content: []byte(contents[i])})
		}()
	}
	wg.Wait()
	winner := -1
	for i, err := range errs {
		switch {
		case err == nil:
			if winner >= 0 {
				t.Fatal("both creates succeeded")
			}
			winner = i
		case !errors.Is(err, ErrExists):
			t.Errorf("create %d: %v, want ErrExists", i, err)
		}
	}
	if winner < 0 {
		t.Fatal("no create succeeded")
	}
	if data, _, _ := e.st.Get(context.Background(), prefix+p, 100); string(data) != contents[winner] {
		t.Errorf("stored %q, want the winner's content", data)
	}
}

func TestCreateAncestorNote(t *testing.T) {
	e := newEnv(t, "full", exampleRand)
	e.index("Inbox/a.md", "note")
	_, err := e.create(Request{Folder: "Inbox/a.md", Base: "x", Content: []byte(marker)})
	wantErr(t, err, ErrExcluded, "Inbox/a.md/x 4f9a01c2.md")
	if len(e.st.Calls()) != 0 {
		t.Errorf("calls = %v", e.st.Calls())
	}
}

func TestCreateFolderPath(t *testing.T) {
	e := newEnv(t, "full", nil)
	e.index("Projects/Garage.md/x.md", "note")
	_, err := e.create(Request{Path: "Projects/Garage.md", Content: []byte(marker)})
	wantErr(t, err, ErrExcluded, "Projects/Garage.md")
	if len(e.st.Calls()) != 0 {
		t.Errorf("calls = %v", e.st.Calls())
	}
	// Notes below a folder that only shares the name prefix don't count.
	e = newEnv(t, "full", nil)
	e.index("Projects/Garage.mdx/y.md", "note")
	if _, err := e.create(Request{Path: "Projects/Garage.md", Content: []byte(marker)}); err != nil {
		t.Errorf("sibling prefix: %v", err)
	}
}

func TestCreateEmptyInput(t *testing.T) {
	e := newEnv(t, "full", exampleRand)
	res, err := e.create(Request{Base: CleanTitle(""), Content: nil})
	if err != nil {
		t.Fatal(err)
	}
	if res.Path != "Untitled 4f9a01c2.md" || res.SizeBytes != 0 || res.Revision != index.ContentHash(nil) {
		t.Errorf("Result = %+v", res)
	}
}

func TestCreateCapabilityModes(t *testing.T) {
	e := newEnv(t, "none", nil)
	res, err := e.create(Request{Path: "a.md", Content: []byte(marker)})
	if err != nil || res.Atomic {
		t.Fatalf("none: %+v, %v", res, err)
	}
	if got := e.st.Calls(); !slices.Equal(got, []string{"Head", "Put"}) {
		t.Errorf("none calls = %v", got)
	}

	e = newEnv(t, "full", nil)
	res, err = e.create(Request{Path: "a.md", Content: []byte(marker)})
	if err != nil || !res.Atomic {
		t.Fatalf("full: %+v, %v", res, err)
	}
	if got := e.st.Calls(); !slices.Equal(got, []string{"Put"}) {
		t.Errorf("full calls = %v", got)
	}

	e = newEnv(t, "none", nil)
	e.st.SetConditionalSupport(storage.CapNone)
	e.st.Set(prefix+"a.md", []byte("human"), t0)
	_, err = e.create(Request{Path: "a.md", Content: []byte(marker)})
	wantErr(t, err, ErrExists, "a.md")
	if data, _, _ := e.st.Get(context.Background(), prefix+"a.md", 100); string(data) != "human" {
		t.Errorf("object overwritten: %q", data)
	}
}

func TestCreateSuffixCollision(t *testing.T) {
	rnd := []byte{
		0xaa, 0xaa, 0xaa, 0xaa, // candidate 1: indexed
		0xbb, 0xbb, 0xbb, 0xbb, // candidate 2: in storage only (412)
		1, 1, 1, 1, 1, 1, 1, 1,
		0xcc, 0xcc, 0xcc, 0xcc, // candidate 3: free
		2, 2, 2, 2, 2, 2, 2, 2,
	}
	e := newEnv(t, "full", rnd)
	e.index("Inbox/T aaaaaaaa.md", "x")
	e.st.Set(prefix+"Inbox/T bbbbbbbb.md", []byte("x"), t0)
	res, err := e.create(Request{Folder: "Inbox", Base: "T", Content: []byte(marker)})
	if err != nil {
		t.Fatal(err)
	}
	if res.Path != "Inbox/T cccccccc.md" || res.OperationID != "op_0202020202020202" {
		t.Errorf("Result = %+v", res)
	}

	e = newEnv(t, "full", []byte{1, 1, 1, 1, 2, 2, 2, 2, 3, 3, 3, 3})
	for _, s := range []string{"01010101", "02020202", "03030303"} {
		e.index("T "+s+".md", "x")
	}
	_, err = e.create(Request{Base: "T", Content: []byte(marker)})
	wantErr(t, err, ErrNoName, "T 01010101.md")
	if !strings.Contains(e.logs.String(), `"level":"ERROR"`) {
		t.Errorf("no error log: %s", e.logs)
	}
}

func TestCreateErrors(t *testing.T) {
	e := newEnv(t, "full", nil)
	_, err := e.create(Request{Path: "a.md", Content: []byte(marker), CanWrite: func(string) bool { return false }})
	wantErr(t, err, ErrDenied, "a.md")

	_, err = e.create(Request{Path: "Templates/a.md", Content: []byte(marker)})
	wantErr(t, err, ErrExcluded, "Templates/a.md")
	_, err = e.create(Request{Path: ".hidden/a.md", Content: []byte(marker)})
	wantErr(t, err, ErrExcluded, ".hidden/a.md")

	_, err = e.create(Request{Path: "big.md", Content: bytes.Repeat([]byte("x"), 1025)})
	wantErr(t, err, ErrTooLarge, "big.md")

	e.st.FailNextPut(&storage.StatusError{Code: 403, Err: errors.New("AccessDenied")}, false)
	_, err = e.create(Request{Path: "a.md", Content: []byte(marker)})
	werr := wantErr(t, err, ErrRejected, "a.md")
	if ops := e.ops(index.OpFailed); len(ops) != 1 || ops[0].Error != "status 403" || ops[0].ID != werr.OperationID {
		t.Errorf("journal = %+v", ops)
	}
	if len(e.st.Calls()) != 1 {
		t.Errorf("calls = %v", e.st.Calls())
	}

	e = newEnv(t, "auto", nil)
	_, err = e.create(Request{Path: "a.md", Content: []byte(marker)})
	wantErr(t, err, ErrUnavailable, "a.md")
	if len(e.st.Calls()) != 0 {
		t.Errorf("calls = %v", e.st.Calls())
	}
}

func TestCreateAmbiguous(t *testing.T) {
	e := newEnv(t, "full", nil)
	e.st.FailNextPut(errors.New("connection reset"), true)
	res, err := e.create(Request{Path: "a.md", Content: []byte(marker)})
	if err != nil {
		t.Fatalf("applied ambiguous write: %v", err)
	}
	if ops := e.ops(index.OpApplied); len(ops) != 1 || ops[0].ID != res.OperationID {
		t.Errorf("journal = %+v", ops)
	}
	if _, err := e.x.NoteByPath(context.Background(), "a.md"); err != nil {
		t.Errorf("not indexed: %v", err)
	}

	e.st.FailNextPut(errors.New("connection reset"), false)
	_, err = e.create(Request{Path: "b.md", Content: []byte(marker)})
	werr := wantErr(t, err, nil, "b.md")
	var ue *UncertainError
	if !errors.As(err, &ue) || ue.Path != "b.md" || ue.OperationID != werr.OperationID || !strings.HasPrefix(ue.OperationID, "op_") {
		t.Errorf("err = %#v", err)
	}
	if ops := e.ops(index.OpUncertain); len(ops) != 1 || ops[0].ID != ue.OperationID {
		t.Errorf("journal = %+v", ops)
	}

	// A 5xx is ambiguous, not a rejection.
	e.st.FailNextPut(&storage.StatusError{Code: 503, Err: errors.New("SlowDown")}, false)
	_, err = e.create(Request{Path: "c.md", Content: []byte(marker)})
	if !errors.As(err, &ue) || ue.Path != "c.md" {
		t.Errorf("503: err = %v, want *UncertainError", err)
	}
}

func TestReconcile(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t, "full", nil)
	timeout := e.cfg.RequestTimeout
	add := func(id, path, content, state string, updated time.Time) {
		op := index.Operation{
			ID: id, Client: "agent", Tool: "create_note", Path: path, ContentHash: index.ContentHash([]byte(content)),
			State: state, CreatedAt: updated, UpdatedAt: updated,
		}
		if err := e.x.InsertOperation(ctx, op); err != nil {
			t.Fatal(err)
		}
	}
	add("op_ours", "a.md", "ours", index.OpUncertain, t0)
	e.st.Set(prefix+"a.md", []byte("ours"), t0)
	add("op_other", "b.md", "ours", index.OpUncertain, t0)
	e.st.Set(prefix+"b.md", []byte("theirs"), t0)
	add("op_recent", "c.md", "ours", index.OpUncertain, t0.Add(-time.Second))
	add("op_absent", "d.md", "ours", index.OpUncertain, t0.Add(-2*timeout-time.Second))
	add("op_old", "e.md", "ours", index.OpApplied, t0.Add(-91*24*time.Hour))
	add("op_kept", "f.md", "ours", index.OpFailed, t0.Add(-89*24*time.Hour))

	e.w.Reconcile(ctx)

	state := map[string]string{}
	for _, s := range []string{index.OpApplied, index.OpFailed, index.OpUncertain, index.OpNotApplied} {
		for _, op := range e.ops(s) {
			state[op.ID] = op.State + "/" + op.Error
		}
	}
	want := map[string]string{
		"op_ours":   "applied/",
		"op_other":  "not_applied/different content at path",
		"op_recent": "uncertain/",
		"op_absent": "not_applied/absent",
		"op_kept":   "failed/",
	}
	if len(state) != len(want) {
		t.Errorf("states = %v, want %v", state, want)
	}
	for id, w := range want {
		if state[id] != w {
			t.Errorf("%s = %q, want %q", id, state[id], w)
		}
	}
	if n := strings.Count(e.logs.String(), `"msg":"operation resolved"`); n != 3 {
		t.Errorf("resolved logs = %d, want 3:\n%s", n, e.logs)
	}
}

func TestNewMarksPendingUncertain(t *testing.T) {
	e := newEnv(t, "full", nil)
	op := index.Operation{ID: "op_1", Client: "agent", Tool: "create_note", Path: "a.md", ContentHash: "h", State: index.OpPending, CreatedAt: t0, UpdatedAt: t0}
	if err := e.x.InsertOperation(context.Background(), op); err != nil {
		t.Fatal(err)
	}
	e.open(e.st, nil)
	if ops := e.ops(index.OpUncertain); len(ops) != 1 {
		t.Errorf("uncertain = %+v", ops)
	}
	if !strings.Contains(e.logs.String(), `"msg":"pending operations marked uncertain","count":1`) {
		t.Errorf("logs = %s", e.logs)
	}
}

func TestCapabilitiesResolve(t *testing.T) {
	ctx := context.Background()
	logs := &syncedBuffer{}
	log := slog.New(slog.NewJSONHandler(logs, nil))
	key := prefix + storage.ProbeKeySuffix
	for _, s := range []string{"none", "create", "full"} {
		st := storage.NewMemory()
		c := NewCapabilities(s)
		c.Resolve(ctx, st, key, log)
		if got, ok := c.Get(); !ok || string(got) != s {
			t.Errorf("%s: Get = %q, %v", s, got, ok)
		}
		if len(st.Calls()) != 0 {
			t.Errorf("%s: storage calls %v", s, st.Calls())
		}
	}

	st := storage.NewMemory()
	c := NewCapabilities("auto")
	if _, ok := c.Get(); ok {
		t.Fatal("auto known before a probe")
	}
	st.FailNextPut(errors.New("connection refused"), false)
	c.Resolve(ctx, st, key, log)
	if _, ok := c.Get(); ok {
		t.Error("known after a failed probe")
	}
	if !strings.Contains(logs.String(), "conditional-write probe failed") {
		t.Errorf("logs = %s", logs)
	}
	c.Resolve(ctx, st, key, log)
	if got, ok := c.Get(); !ok || got != storage.CapFull {
		t.Errorf("Get = %q, %v; want full", got, ok)
	}
	if !strings.Contains(logs.String(), `"msg":"conditional writes detected","capability":"full"`) {
		t.Errorf("logs = %s", logs)
	}
	calls := len(st.Calls())
	c.Resolve(ctx, st, key, log)
	if len(st.Calls()) != calls {
		t.Error("Resolve probed again after success")
	}
}

func TestAfterPollProbesAndReconciles(t *testing.T) {
	e := newEnv(t, "auto", nil)
	e.cfg.ProbeEnabled = true
	e.open(e.st, nil)
	e.w.AfterPoll(context.Background())
	if got, ok := e.caps.Get(); !ok || got != storage.CapFull {
		t.Errorf("capability = %q, %v", got, ok)
	}
	if _, err := e.st.Head(context.Background(), prefix+storage.ProbeKeySuffix); err != nil {
		t.Errorf("marker: %v", err)
	}
}

// TestCreateBelowNoteName covers folder parts that end in ".md": the answer is
// the same whether such a note exists or not.
func TestCreateBelowNoteName(t *testing.T) {
	e := newEnv(t, "full", exampleRand)
	e.index("Inbox/a.md", "note")
	for _, folder := range []string{"Inbox/a.md", "Inbox/b.md", "Inbox/b.md/sub"} {
		_, err := e.create(Request{Folder: folder, Base: "x", Content: []byte(marker)})
		wantErr(t, err, ErrExcluded, folder+"/x 4f9a01c2.md")
		e.open(e.st, exampleRand)
	}
	_, err := e.create(Request{Path: "Inbox/b.md/c.md", Content: []byte(marker)})
	wantErr(t, err, ErrExcluded, "Inbox/b.md/c.md")
	if len(e.st.Calls()) != 0 {
		t.Errorf("calls = %v", e.st.Calls())
	}
	_, err = e.create(Request{Path: "Other/a.md/c.md", CanWrite: func(string) bool { return false }})
	wantErr(t, err, ErrDenied, "Other/a.md/c.md")
	if _, err := e.create(Request{Folder: "Inbox/v1.mdx", Base: "x", Content: []byte(marker)}); err != nil {
		t.Errorf("Inbox/v1.mdx: %v", err)
	}
}
