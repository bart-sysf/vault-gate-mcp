package app

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/bart-sysf/vault-gate-mcp/internal/storage"
)

// TestMCPOneMessagePerRequest covers a POST body that is a JSON list.
func TestMCPOneMessagePerRequest(t *testing.T) {
	cfg := writeConfig(t)
	st := storage.NewMemory()
	st.Set("Inbox/a.md", []byte("alpha\n"), time.Now())
	a, _, _ := newAppWith(t, cfg, st)
	defer a.Close()
	if _, err := a.syncer.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}
	objects := func() (n int) {
		if err := st.List(context.Background(), "Inbox/", func(storage.Object) error { n++; return nil }); err != nil {
			t.Fatal(err)
		}
		return n
	}
	call := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"create_note","arguments":{"folder":"Inbox","title":"T","content":"x\n"}}}`
	list := "[" + call + "," + strings.Replace(call, `"id":1`, `"id":2`, 1) + "]"
	for name, tc := range map[string]struct{ version, body string }{
		"no version":  {"", list},
		"old version": {"2025-03-26", list},
		"new version": {"2025-06-18", list},
		"white space": {"", " \t\r\n" + list},
	} {
		header := map[string]string{"Authorization": "Bearer " + tokenB}
		if tc.version != "" {
			header["Mcp-Protocol-Version"] = tc.version
		}
		rec := post(t, a.handler, header, tc.body)
		if rec.Code != http.StatusBadRequest || rec.Body.String() != "batch requests are not supported; send one message per request\n" {
			t.Errorf("%s: %d %q", name, rec.Code, rec.Body)
		}
	}
	if n := objects(); n != 1 {
		t.Errorf("%d notes in storage, want 1", n)
	}
	rec := post(t, a.handler, map[string]string{"Authorization": "Bearer " + tokenB}, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
	if rec.Code != http.StatusOK {
		t.Errorf("one message: %d %s", rec.Code, rec.Body)
	}
}

func TestRatePerClient(t *testing.T) {
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	logs := &syncedBuffer{}
	h := ratePerClient(2, func() time.Time { return now }, func(r *http.Request) string { return r.Header.Get("X-Client") },
		slog.New(slog.NewJSONHandler(logs, nil)), http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	do := func(client string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/mcp", nil)
		req.Header.Set("X-Client", client)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}
	expect := func(client string, code int, retry string) {
		t.Helper()
		rec := do(client)
		if rec.Code != code || rec.Header().Get("Retry-After") != retry {
			t.Errorf("%s: %d Retry-After %q, want %d %q", client, rec.Code, rec.Header().Get("Retry-After"), code, retry)
		}
		if code == http.StatusTooManyRequests &&
			(rec.Body.String() != "too many requests\n" || rec.Header().Get("Connection") != "close") {
			t.Errorf("%s: body %q, Connection %q", client, rec.Body, rec.Header().Get("Connection"))
		}
	}
	expect("a", http.StatusOK, "")
	expect("a", http.StatusOK, "")
	expect("a", http.StatusTooManyRequests, "60")
	now = now.Add(30 * time.Second)
	expect("a", http.StatusTooManyRequests, "30")
	now = now.Add(29*time.Second + 999*time.Millisecond)
	expect("a", http.StatusTooManyRequests, "1")
	expect("b", http.StatusOK, "")
	if got := strings.Count(logs.String(), `"msg":"request limit reached","client":"a","limit":"per_minute"`); got != 1 {
		t.Errorf("%d log lines, want 1: %s", got, logs)
	}
	now = now.Add(time.Millisecond)
	expect("a", http.StatusOK, "")
	for range 3 {
		expect("", http.StatusOK, "")
	}
}

// TestMCPRequestsPerMinute covers the limit through the whole handler.
func TestMCPRequestsPerMinute(t *testing.T) {
	a, _ := syncedApp(t, mcpConfig(t, ""))
	send := func(token, body string) int {
		return post(t, a.handler, map[string]string{"Authorization": "Bearer " + token}, body).Code
	}
	const list = `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`
	if c := send(tokenA, "["+list+"]"); c != http.StatusBadRequest {
		t.Fatalf("list = %d, want 400", c)
	}
	for i := 1; i < maxRequestsPerMinute; i++ {
		if c := send(tokenA, list); c != http.StatusOK {
			t.Fatalf("request %d = %d, want 200", i+1, c)
		}
	}
	if c := send(tokenA, list); c != http.StatusTooManyRequests {
		t.Errorf("request above the limit = %d, want 429", c)
	}
	if c := send(tokenB, list); c != http.StatusOK {
		t.Errorf("other client = %d, want 200", c)
	}
}
