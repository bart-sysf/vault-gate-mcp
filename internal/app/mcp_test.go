package app

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/bart-sysf/vault-gate-mcp/internal/config"
	"github.com/bart-sysf/vault-gate-mcp/internal/storage"
)

var (
	tokenA = strings.Repeat("a", 40)
	tokenB = strings.Repeat("b", 40)
)

const instructionsText = "Use these tools to read the vault.\n"

// mcpConfig builds a validated configuration with two clients: alpha may
// call read_note and list_notes on Inbox/**, beta may call every tool on
// everything except Private.
func mcpConfig(t *testing.T, server string) *config.Config {
	t.Helper()
	root := t.TempDir()
	instr := filepath.Join(root, "instructions.md")
	if err := os.WriteFile(instr, []byte(instructionsText), 0o600); err != nil {
		t.Fatal(err)
	}
	yml := `
server: {instructions_file: ` + instr + `, allowed_origins: ["https://app.example.com"]` + server + `}
storage:
  endpoint: "https://s3.example.com"
  region: "us-east-1"
  bucket: "vault"
  access_key_env: AK
  secret_key_env: SK
mirror: {directory: ` + filepath.Join(root, "mirror") + `}
index: {database: ` + filepath.Join(root, "state", "index.db") + `}
history: {directory: ` + filepath.Join(root, "history") + `}
clients:
  - name: alpha
    token_env: TOKEN_A
    permissions: {read: ["Inbox/**"], tools: [read_note, list_notes, create_note]}
  - name: beta
    token_env: TOKEN_B
    permissions: {read: ["**"], deny: [Private]}
`
	cfg, err := config.Parse([]byte(yml), func(k string) (string, bool) {
		v, ok := map[string]string{"AK": "access", "SK": "secret", "TOKEN_A": tokenA, "TOKEN_B": tokenB}[k]
		return v, ok
	})
	if err != nil {
		t.Fatalf("config: %v", err)
	}
	return cfg
}

// syncedApp builds an app over a memory storage with a few notes and runs
// one poll, so the tools are ready.
func syncedApp(t *testing.T, cfg *config.Config) (*App, *syncedBuffer) {
	t.Helper()
	st := storage.NewMemory()
	for p, body := range map[string]string{
		"Inbox/a.md":        "alpha\n",
		"Projects/Plan.md":  "# Plan\n\nShip it. #project\n",
		"Private/secret.md": "secret #hidden\n",
	} {
		st.Set(p, []byte(body), time.Now())
	}
	a, logs, _ := newAppWith(t, cfg, st)
	t.Cleanup(func() { _ = a.Close() })
	if _, err := a.syncer.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}
	return a, logs
}

type bearer struct {
	token string
	base  http.RoundTripper
}

func (b bearer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+b.token)
	return b.base.RoundTrip(r)
}

func connect(t *testing.T, url, token string) *mcp.ClientSession {
	t.Helper()
	hc := &http.Client{Transport: bearer{token: token, base: http.DefaultTransport}}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test"}, nil).Connect(context.Background(),
		&mcp.StreamableClientTransport{Endpoint: url, HTTPClient: hc, DisableStandaloneSSE: true}, nil)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return cs
}

func toolNames(t *testing.T, cs *mcp.ClientSession) []string {
	t.Helper()
	res, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, tool := range res.Tools {
		names = append(names, tool.Name)
	}
	sort.Strings(names)
	return names
}

func toolText(t *testing.T, cs *mcp.ClientSession, name string, args map[string]any) string {
	t.Helper()
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatal(err)
	}
	return res.Content[0].(*mcp.TextContent).Text
}

// jsonEqual reports whether two JSON texts hold the same value.
func jsonEqual(a, b string) bool {
	var x, y any
	return json.Unmarshal([]byte(a), &x) == nil && json.Unmarshal([]byte(b), &y) == nil && reflect.DeepEqual(x, y)
}

const initializeBody = `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"curl","version":"1"}}}`

func post(t *testing.T, h http.Handler, header map[string]string, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	for k, v := range header {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestMCPAuthentication(t *testing.T) {
	a, logs := syncedApp(t, mcpConfig(t, ""))
	for name, header := range map[string]map[string]string{
		"no token":    nil,
		"basic":       {"Authorization": "Basic YWxwaGE6YmV0YQ=="},
		"wrong token": {"Authorization": "Bearer wrong-token-value-1234567890"},
	} {
		rec := post(t, a.handler, header, initializeBody)
		if rec.Code != http.StatusUnauthorized || !strings.HasPrefix(rec.Header().Get("WWW-Authenticate"), "Bearer") {
			t.Errorf("%s: %d, WWW-Authenticate %q", name, rec.Code, rec.Header().Get("WWW-Authenticate"))
		}
	}
	text := logs.String()
	if strings.Count(text, `"msg":"authentication failed"`) != 1 || !strings.Contains(text, `"level":"WARN"`) ||
		!strings.Contains(text, `"remote_addr"`) {
		t.Errorf("logs = %s", text)
	}
	if strings.Contains(text, "wrong-token-value") || strings.Contains(text, "YWxwaGE6YmV0YQ") {
		t.Error("logs contain credentials")
	}
	if rec := post(t, a.handler, map[string]string{"Authorization": "Bearer " + tokenA}, initializeBody); rec.Code != http.StatusOK {
		t.Errorf("valid token: %d %s", rec.Code, rec.Body.String())
	}
	// The README's curl example: tools/list without initialize.
	rec := post(t, a.handler, map[string]string{"Authorization": "Bearer " + tokenA}, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"name":"read_note"`) || strings.Contains(rec.Body.String(), `"name":"search_notes"`) {
		t.Errorf("tools/list: %d %s", rec.Code, rec.Body.String())
	}
}

func TestMCPClientIdentity(t *testing.T) {
	a, _ := syncedApp(t, mcpConfig(t, ""))
	srv := httptest.NewServer(a.handler)
	defer srv.Close()

	alpha := connect(t, srv.URL+"/mcp", tokenA)
	if got := toolNames(t, alpha); !reflect.DeepEqual(got, []string{"list_notes", "read_note"}) {
		t.Errorf("alpha tools = %q", got)
	}
	if got := toolText(t, alpha, "read_note", map[string]any{"path": "Projects/Plan.md"}); got != "PERMISSION_DENIED: access to this path is not allowed" {
		t.Errorf("alpha Projects: %s", got)
	}
	if got := toolText(t, alpha, "read_note", map[string]any{"path": "Inbox/a.md"}); !strings.Contains(got, `"content":"alpha\n"`) {
		t.Errorf("alpha Inbox: %s", got)
	}

	beta := connect(t, srv.URL+"/mcp", tokenB)
	if got := toolNames(t, beta); len(got) != 12 {
		t.Errorf("beta tools = %q", got)
	}
	if got := toolText(t, beta, "get_note_outline", map[string]any{"path": "Projects/Plan.md"}); !jsonEqual(got, `{"headings":[{"level":1,"text":"Plan","line":1}],"truncated":false,"stale":false}`) {
		t.Errorf("beta outline: %s", got)
	}
	if got := toolText(t, beta, "list_tags", nil); !jsonEqual(got, `{"tags":[{"tag":"project","note_count":1}],"truncated":false,"stale":false}`) {
		t.Errorf("beta tags: %s", got)
	}
	if got := toolText(t, beta, "read_note", map[string]any{"path": "Projects/Plan.md"}); !strings.Contains(got, `"title":"Plan"`) {
		t.Errorf("beta Projects: %s", got)
	}
	if got := toolText(t, beta, "read_note", map[string]any{"path": "Private/secret.md"}); got != "PERMISSION_DENIED: access to this path is not allowed" {
		t.Errorf("beta Private: %s", got)
	}
}

func TestMCPServerInfoAndAnnotations(t *testing.T) {
	a, _ := syncedApp(t, mcpConfig(t, ""))
	srv := httptest.NewServer(a.handler)
	defer srv.Close()
	cs := connect(t, srv.URL+"/mcp", tokenB)

	init := cs.InitializeResult()
	if init.Instructions != instructionsText || init.ServerInfo.Name != "vault-gate-mcp" || init.ServerInfo.Version != "test" {
		t.Errorf("initialize = %+v %+v", init, init.ServerInfo)
	}
	if init.Capabilities.Logging != nil {
		t.Error("logging capability advertised")
	}

	res, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range res.Tools {
		raw, _ := json.Marshal(tool.Annotations)
		var got map[string]any
		_ = json.Unmarshal(raw, &got)
		want := map[string]any{"readOnlyHint": true, "idempotentHint": true, "destructiveHint": false, "openWorldHint": false}
		if !reflect.DeepEqual(got, want) || tool.Description == "" {
			t.Errorf("%s: annotations %s, description %q", tool.Name, raw, tool.Description)
		}
	}
}

func TestMCPOriginAndMethods(t *testing.T) {
	a, _ := syncedApp(t, mcpConfig(t, ""))
	auth := map[string]string{"Authorization": "Bearer " + tokenA}

	rec := post(t, a.handler, map[string]string{"Origin": "https://evil.example"}, initializeBody)
	if rec.Code != http.StatusForbidden || strings.TrimSpace(rec.Body.String()) != "forbidden origin" {
		t.Errorf("evil origin without token: %d %q", rec.Code, rec.Body.String())
	}
	rec = post(t, a.handler, map[string]string{"Origin": "https://evil.example", "Authorization": "Bearer " + tokenA}, initializeBody)
	if rec.Code != http.StatusForbidden {
		t.Errorf("evil origin: %d", rec.Code)
	}
	rec = post(t, a.handler, map[string]string{"Origin": "https://app.example.com", "Authorization": "Bearer " + tokenA}, initializeBody)
	if rec.Code != http.StatusOK {
		t.Errorf("allowed origin: %d %s", rec.Code, rec.Body.String())
	}
	if rec = post(t, a.handler, auth, initializeBody); rec.Code != http.StatusOK {
		t.Errorf("no origin: %d", rec.Code)
	}

	req := httptest.NewRequest(http.MethodGet, "/mcp", nil)
	req.Header.Set("Authorization", "Bearer "+tokenA)
	req.Header.Set("Accept", "text/event-stream")
	rr := httptest.NewRecorder()
	a.handler.ServeHTTP(rr, req)
	if rr.Code != http.StatusMethodNotAllowed {
		t.Errorf("GET /mcp: %d", rr.Code)
	}

	rr = httptest.NewRecorder()
	a.handler.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if rr.Code != http.StatusOK {
		t.Errorf("healthz: %d", rr.Code)
	}

	body := strings.Repeat("x", 1<<20+1)
	if rec := post(t, a.handler, auth, body); rec.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("1 MiB + 1 body: %d", rec.Code)
	}
}

func TestMCPDNSRebinding(t *testing.T) {
	a, _ := syncedApp(t, mcpConfig(t, ""))
	req := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(initializeBody))
	req.Host = "evil.example"
	req.Header.Set("Authorization", "Bearer "+tokenA)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	local := &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 8080}
	req = req.WithContext(context.WithValue(req.Context(), http.LocalAddrContextKey, local))
	rec := httptest.NewRecorder()
	a.handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Errorf("loopback with foreign Host: %d %s", rec.Code, rec.Body.String())
	}
}

func TestDuplicateTokensRejected(t *testing.T) {
	_, err := config.Parse([]byte(`
storage: {endpoint: "https://s3.example.com", region: r, bucket: vault, access_key_env: AK, secret_key_env: AK}
clients:
  - {name: one, token_env: T}
  - {name: two, token_env: T}
`), func(string) (string, bool) { return tokenA, true })
	if err == nil || !strings.Contains(err.Error(), "clients[1].token_env: duplicate token (same as clients[0])") ||
		strings.Contains(err.Error(), tokenA) {
		t.Errorf("err = %v", err)
	}
}

func TestStdioModeRoutes(t *testing.T) {
	a, _ := syncedApp(t, mcpConfig(t, ", transport: stdio, stdio_client: alpha"))
	for path, want := range map[string]int{"/mcp": http.StatusNotFound, "/healthz": http.StatusOK} {
		rec := httptest.NewRecorder()
		a.handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != want {
			t.Errorf("%s: %d, want %d", path, rec.Code, want)
		}
	}
}

// teeWriter records everything the server writes to stdout.
type teeWriter struct {
	w   io.WriteCloser
	mu  sync.Mutex
	buf bytes.Buffer
}

func (t *teeWriter) Write(p []byte) (int, error) {
	t.mu.Lock()
	t.buf.Write(p)
	t.mu.Unlock()
	return t.w.Write(p)
}

func (t *teeWriter) Close() error { return t.w.Close() }

func TestStdioSession(t *testing.T) {
	a, _ := syncedApp(t, mcpConfig(t, ", transport: stdio, stdio_client: alpha"))
	serverIn, clientOut := io.Pipe()
	clientIn, serverOut := io.Pipe()
	out := &teeWriter{w: serverOut}
	a.SetStdio(serverIn, out)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- a.Serve(context.Background(), ln) }()

	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test"}, nil).Connect(context.Background(),
		&mcp.IOTransport{Reader: clientIn, Writer: clientOut}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := toolNames(t, cs); !reflect.DeepEqual(got, []string{"list_notes", "read_note"}) {
		t.Errorf("stdio tools = %q", got)
	}
	if got := toolText(t, cs, "read_note", map[string]any{"path": "Inbox/a.md"}); !strings.Contains(got, `"content":"alpha\n"`) {
		t.Errorf("stdio read_note: %s", got)
	}

	resp, err := client.Get("http://" + ln.Addr().String() + "/healthz")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Errorf("healthz in stdio mode: %d", resp.StatusCode)
	}

	if err := clientOut.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Serve = %v, want nil", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Serve did not return after stdin closed")
	}
	_ = cs.Close()

	out.mu.Lock()
	written := out.buf.String()
	out.mu.Unlock()
	sc := bufio.NewScanner(strings.NewReader(written))
	sc.Buffer(make([]byte, 1<<20), 1<<22)
	lines := 0
	for sc.Scan() {
		var msg struct {
			JSONRPC string `json:"jsonrpc"`
		}
		if err := json.Unmarshal(sc.Bytes(), &msg); err != nil || msg.JSONRPC != "2.0" {
			t.Errorf("stdout line is not JSON-RPC: %q", sc.Text())
		}
		lines++
	}
	if lines == 0 {
		t.Error("server wrote nothing")
	}
}
