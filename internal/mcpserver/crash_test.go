package mcpserver

import (
	"context"
	"log/slog"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/bart-sysf/vault-gate-mcp/internal/config"
	"github.com/bart-sysf/vault-gate-mcp/internal/policy"
)

func TestCrashInTool(t *testing.T) {
	const secret = "CRASH-TEXT-7d1f"
	logs := &syncedBuffer{}
	s := &server{
		p: policy.New(config.Client{Name: "agent"}),
		d: Deps{Ready: func() bool { return true }, Log: slog.New(slog.NewJSONHandler(logs, nil))},
	}
	ms := mcp.NewServer(&mcp.Implementation{Name: Name, Version: "test"}, nil)
	addTool(ms, s, "panics", "", readOnly(), func(context.Context, *call, StatusIn) (StatusOut, *ToolError) {
		panic(secret)
	})
	addTool(ms, s, "indexes", "", readOnly(), func(_ context.Context, _ *call, in StatusIn) (StatusOut, *ToolError) {
		var none []int
		return StatusOut{AccessibleNotes: none[len(logs.String())]}, nil
	})
	addTool(ms, s, "works", "", readOnly(), func(context.Context, *call, StatusIn) (StatusOut, *ToolError) {
		return StatusOut{}, nil
	})
	ctx := context.Background()
	st, ct := mcp.NewInMemoryTransports()
	ss, err := ms.Connect(ctx, st, nil)
	if err != nil {
		t.Fatal(err)
	}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close(); _ = ss.Wait() })

	for _, name := range []string{"panics", "indexes"} {
		wantErr(t, cs, name, nil, "INTERNAL_ERROR: internal error")
	}
	if _, isErr, _ := callTool(t, cs, "works", nil); isErr {
		t.Error("the next call failed")
	}
	text := logs.String()
	for _, want := range []string{`"msg":"tool crashed","client":"agent","tool":"panics","cause":"string","stack":`,
		`"tool":"indexes","cause":"runtime error: index out of range`, `"result":"INTERNAL_ERROR"`} {
		if !strings.Contains(text, want) {
			t.Errorf("logs lack %s", want)
		}
	}
	if strings.Contains(text, secret) {
		t.Error("the log holds the text of the crash")
	}
}

func TestLongPathInLog(t *testing.T) {
	e := newEnv(t)
	cs := e.session(defaultPolicy())
	long, full := longPath(2000), longPath(1024)
	for _, tool := range []string{"read_note", "get_note_metadata", "get_note_outline", "get_outgoing_links", "get_backlinks"} {
		callTool(t, cs, tool, map[string]any{"path": long})
	}
	callTool(t, cs, "list_tasks", map[string]any{"path": long})
	logs := e.logs.String()
	if n := strings.Count(logs, `"path":"`+long[:200]+`"`); n != 6 {
		t.Errorf("%d shortened paths, want 6", n)
	}
	if strings.Contains(logs, long[:201]) {
		t.Error("the log has more than 200 bytes of a long path")
	}
	callTool(t, cs, "read_note", map[string]any{"path": full})
	if !strings.Contains(e.logs.String(), `"path":"`+full+`"`) {
		t.Error("a path of 1,024 bytes is not logged in full")
	}
}

func TestLogPathKeepsWholeCharacters(t *testing.T) {
	p := "a" + strings.Repeat("é", 600)
	if got := logPath(p); got != "a"+strings.Repeat("é", 99) {
		t.Errorf("logPath = %d bytes", len(got))
	}
}
