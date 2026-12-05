package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/bart-sysf/vault-gate-mcp/internal/config"
	"github.com/bart-sysf/vault-gate-mcp/internal/index"
	"github.com/bart-sysf/vault-gate-mcp/internal/mcpserver"
	"github.com/bart-sysf/vault-gate-mcp/internal/storage"
)

const errUnavailableText = "STORAGE_UNAVAILABLE: storage is not available for writing; nothing was written"

// guardedBeta sets the conditional-writes mode and lets beta update notes in
// Inbox in guarded mode.
func guardedBeta(cfg *config.Config, conditional string) {
	cfg.Storage.ConditionalWrites = conditional
	for i := range cfg.Clients {
		if cfg.Clients[i].Name == "beta" {
			cfg.Clients[i].Permissions.WriteMode = "guarded"
			cfg.Clients[i].Permissions.Write = []string{"Inbox"}
		}
	}
}

// pollOK runs one poll and fails the test unless it succeeded.
func pollOK(t *testing.T, a *App) {
	t.Helper()
	res, err := a.syncer.Poll(context.Background())
	if err != nil || res.Outcome != index.OutcomeSuccess {
		t.Fatalf("poll = %+v, %v; want success", res, err)
	}
}

// callTool calls a tool and returns its text and whether it is a tool error.
// It is safe to use from goroutines.
func callTool(cs *mcp.ClientSession, name string, args map[string]any) (string, bool, error) {
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		return "", false, err
	}
	if len(res.Content) == 0 {
		return "", res.IsError, errors.New("no content")
	}
	text, ok := res.Content[0].(*mcp.TextContent)
	if !ok {
		return "", res.IsError, fmt.Errorf("content %T", res.Content[0])
	}
	return text.Text, res.IsError, nil
}

// decode unmarshals a tool's JSON text into v, failing the test on error.
func decode(t *testing.T, text string, v any) {
	t.Helper()
	if err := json.Unmarshal([]byte(text), v); err != nil {
		t.Fatalf("decode %q: %v", text, err)
	}
}

func status(t *testing.T, cs *mcp.ClientSession) mcpserver.StatusOut {
	t.Helper()
	var out mcpserver.StatusOut
	decode(t, toolText(t, cs, "get_vault_status", nil), &out)
	return out
}

func readNote(t *testing.T, cs *mcp.ClientSession, path string) mcpserver.ReadNoteOut {
	t.Helper()
	var out mcpserver.ReadNoteOut
	decode(t, toolText(t, cs, "read_note", map[string]any{"path": path}), &out)
	return out
}

func stored(t *testing.T, st storage.Storage, key string) string {
	t.Helper()
	data, _, err := st.Get(context.Background(), key, 1<<20)
	if err != nil {
		t.Fatalf("get %s: %v", key, err)
	}
	return string(data)
}

func TestOutageKeepsReadsAndRecovers(t *testing.T) {
	cfg := mcpConfig(t, "")
	guardedBeta(cfg, "none")
	st := storage.NewMemory()
	st.SetConditionalSupport(storage.CapNone)
	st.Set("Inbox/a.md", []byte("alpha\n"), time.Now())
	st.Set("Projects/Plan.md", []byte("# Plan\n"), time.Now())
	a, _, _ := newAppWith(t, cfg, st)
	defer a.Close()
	srv := httptest.NewServer(a.handler)
	defer srv.Close()
	beta := connect(t, srv.URL+"/mcp", tokenB)

	pollOK(t, a)
	rev := readNote(t, beta, "Inbox/a.md").Revision
	callsBefore := len(st.Calls())
	st.SetOffline(errors.New("connection refused"))
	if _, err := a.syncer.Poll(context.Background()); err != nil {
		t.Fatalf("poll while offline: %v", err)
	}

	if s := status(t, beta); s.StorageReachable || !s.Stale {
		t.Errorf("status while offline = %+v, want unreachable and stale", s)
	}
	if code, body := readyz(t, a.handler); code != http.StatusOK {
		t.Errorf("readyz while offline = %d %s", code, body)
	}
	if got := readNote(t, beta, "Inbox/a.md"); got.Content != "alpha\n" {
		t.Errorf("read_note while offline = %+v", got)
	}
	if text := toolText(t, beta, "search_notes", map[string]any{"query": "alpha"}); !strings.Contains(text, "Inbox/a.md") {
		t.Errorf("search_notes while offline = %s", text)
	}
	var list mcpserver.ListNotesOut
	decode(t, toolText(t, beta, "list_notes", nil), &list)
	var paths []string
	for _, n := range list.Notes {
		paths = append(paths, n.Path)
	}
	if slices.Sort(paths); !slices.Equal(paths, []string{"Inbox/a.md", "Projects/Plan.md"}) {
		t.Errorf("list_notes while offline = %v", paths)
	}
	for _, mirrored := range []string{"Inbox/a.md", "Projects/Plan.md"} {
		if _, err := os.Stat(filepath.Join(cfg.Mirror.Directory, mirrored)); err != nil {
			t.Errorf("mirror copy of %s: %v", mirrored, err)
		}
	}

	create := map[string]any{"folder": "Inbox", "title": "Down", "content": "x\n"}
	if text := toolText(t, beta, "create_note", create); text != errUnavailableText {
		t.Errorf("create_note while offline = %q", text)
	}
	if text := toolText(t, beta, "append_note", map[string]any{
		"path": "Inbox/a.md", "expected_revision": rev, "content": "more\n"}); text != errUnavailableText {
		t.Errorf("append_note while offline = %q", text)
	}

	st.SetOffline(nil)
	if slices.Contains(st.Calls()[callsBefore:], "Put") {
		t.Errorf("Put while offline: calls %v", st.Calls()[callsBefore:])
	}
	if got := stored(t, st, "Inbox/a.md"); got != "alpha\n" {
		t.Errorf("Inbox/a.md in storage = %q", got)
	}

	pollOK(t, a)
	if s := status(t, beta); !s.StorageReachable || s.Stale {
		t.Errorf("status after recovery = %+v, want reachable and fresh", s)
	}
	text, isErr, err := callTool(beta, "create_note", create)
	if err != nil || isErr {
		t.Errorf("create_note after recovery = %q, %v", text, err)
	}
}

func TestInterruptedUpdateRecoversAfterRestart(t *testing.T) {
	cfg := mcpConfig(t, "")
	guardedBeta(cfg, "none")
	st := storage.NewMemory()
	st.SetConditionalSupport(storage.CapNone)
	st.Set("Inbox/a.md", []byte("alpha\n"), time.Now())
	a, _, _ := newAppWith(t, cfg, st)
	defer a.Close()
	srv := httptest.NewServer(a.handler)
	defer srv.Close()
	beta := connect(t, srv.URL+"/mcp", tokenB)

	pollOK(t, a)
	rev := readNote(t, beta, "Inbox/a.md").Revision
	st.OfflineAfterNextPut(errors.New("connection reset"))
	text := toolText(t, beta, "replace_note", map[string]any{
		"path": "Inbox/a.md", "expected_revision": rev, "content": "beta\n"})
	if !strings.HasPrefix(text, "OUTCOME_UNCERTAIN:") {
		t.Fatalf("replace_note = %q, want OUTCOME_UNCERTAIN", text)
	}
	op := regexp.MustCompile("op_[0-9a-f]{16}").FindString(text)
	if op == "" {
		t.Fatalf("no operation id in %q", text)
	}
	pending := filepath.Join(cfg.History.Directory, "pending", op)
	for _, f := range []string{pending + ".md", pending + ".json"} {
		if _, err := os.Stat(f); err != nil {
			t.Fatalf("pending file: %v", err)
		}
	}

	srv.Close()
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
	st.SetOffline(nil)

	a2, logs2, _ := newAppWith(t, cfg, st)
	defer a2.Close()
	pollOK(t, a2)
	a2.writer.AfterPoll(context.Background())
	for _, want := range []string{`"msg":"operation resolved"`, `"operation_id":"` + op + `"`, `"state":"applied"`} {
		if !strings.Contains(logs2.String(), want) {
			t.Errorf("logs lack %s: %s", want, logs2)
		}
	}
	for _, f := range []string{pending + ".md", pending + ".json"} {
		if _, err := os.Stat(f); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("pending file %s still there: %v", f, err)
		}
	}
	srv2 := httptest.NewServer(a2.handler)
	defer srv2.Close()
	if got := readNote(t, connect(t, srv2.URL+"/mcp", tokenB), "Inbox/a.md"); got.Content != "beta\n" {
		t.Errorf("read_note after restart = %+v", got)
	}
}

func TestConcurrentClients(t *testing.T) {
	cfg := mcpConfig(t, "")
	guardedBeta(cfg, "full")
	st := storage.NewMemory()
	st.Set("Inbox/a.md", []byte("alpha\n"), time.Now())
	st.Set("Inbox/log.md", []byte("log\n"), time.Now())
	a, _, _ := newAppWith(t, cfg, st)
	defer a.Close()
	srv := httptest.NewServer(a.handler)
	defer srv.Close()
	pollOK(t, a)

	const workers, rounds, writes = 3, 20, 5
	session := func(token string) []*mcp.ClientSession {
		var s []*mcp.ClientSession
		for range workers {
			s = append(s, connect(t, srv.URL+"/mcp", token))
		}
		return s
	}
	readers, creators, appenders := session(tokenA), session(tokenB), session(tokenB)

	var (
		mu        sync.Mutex
		created   = map[string]string{} // path → content
		appended  []string
		successes atomic.Int64
		conflicts atomic.Int64
	)
	ok := func(name string, text string, isErr bool, err error) bool {
		if err != nil || isErr {
			t.Errorf("%s = %q, %v", name, text, err)
			return false
		}
		return true
	}

	var wg sync.WaitGroup
	for g := range workers {
		wg.Go(func() {
			for range rounds {
				text, isErr, err := callTool(readers[g], "read_note", map[string]any{"path": "Inbox/a.md"})
				ok("read_note", text, isErr, err)
				text, isErr, err = callTool(readers[g], "list_notes", nil)
				ok("list_notes", text, isErr, err)
			}
		})
		wg.Go(func() {
			for i := range writes {
				content := fmt.Sprintf("c%d-%d\n", g, i)
				text, isErr, err := callTool(creators[g], "create_note", map[string]any{
					"folder": "Inbox", "title": fmt.Sprintf("c%d-%d", g, i), "content": content})
				if !ok("create_note", text, isErr, err) {
					continue
				}
				var out mcpserver.WriteOut
				if err := json.Unmarshal([]byte(text), &out); err != nil {
					t.Errorf("create_note output %q: %v", text, err)
					continue
				}
				mu.Lock()
				created[out.Path] = content
				mu.Unlock()
			}
		})
		wg.Go(func() {
			for i := range writes {
				text, isErr, err := callTool(appenders[g], "read_note", map[string]any{"path": "Inbox/log.md"})
				if !ok("read_note", text, isErr, err) {
					continue
				}
				var read mcpserver.ReadNoteOut
				if err := json.Unmarshal([]byte(text), &read); err != nil {
					t.Errorf("read_note output %q: %v", text, err)
					continue
				}
				content := fmt.Sprintf("a%d-%d\n", g, i)
				text, isErr, err = callTool(appenders[g], "append_note", map[string]any{
					"path": "Inbox/log.md", "expected_revision": read.Revision, "content": content})
				switch {
				case err == nil && isErr && strings.HasPrefix(text, "REVISION_CONFLICT:"):
					conflicts.Add(1)
				case ok("append_note", text, isErr, err):
					successes.Add(1)
					mu.Lock()
					appended = append(appended, strings.TrimSuffix(content, "\n"))
					mu.Unlock()
				}
			}
		})
	}
	done := make(chan struct{})
	var poller sync.WaitGroup
	poller.Go(func() {
		for {
			select {
			case <-done:
				return
			default:
			}
			if _, err := a.syncer.Poll(context.Background()); err != nil {
				t.Errorf("poll: %v", err)
			}
		}
	})
	wg.Wait()
	close(done)
	poller.Wait()

	if len(created) != workers*writes {
		t.Errorf("%d notes created, want %d", len(created), workers*writes)
	}
	for path, content := range created {
		if got := stored(t, st, path); got != content {
			t.Errorf("%s in storage = %q, want %q", path, got, content)
		}
	}
	if n := successes.Load() + conflicts.Load(); n != workers*writes {
		t.Errorf("successes %d + conflicts %d = %d, want %d", successes.Load(), conflicts.Load(), n, workers*writes)
	}
	t.Logf("appends: %d succeeded, %d conflicted", successes.Load(), conflicts.Load())
	if successes.Load() < 1 {
		t.Error("no append succeeded")
	}
	lines := strings.Split(strings.TrimSuffix(stored(t, st, "Inbox/log.md"), "\n"), "\n")
	if len(lines) == 0 || lines[0] != "log" {
		t.Fatalf("Inbox/log.md lines = %q", lines)
	}
	got := slices.Sorted(slices.Values(lines[1:]))
	want := slices.Sorted(slices.Values(appended))
	if !slices.Equal(got, want) {
		t.Errorf("appended lines = %q, want %q", got, want)
	}
}
