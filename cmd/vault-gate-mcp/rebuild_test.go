package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bart-sysf/vault-gate-mcp/internal/lock"
)

// offlineConfig writes a valid configuration whose storage endpoint refuses
// connections, with all state under a temporary directory.
func offlineConfig(t *testing.T) (path, root string, env func(string) (string, bool)) {
	t.Helper()
	root = t.TempDir()
	yml := fmt.Sprintf(`
server: {listen: "127.0.0.1:1"}
storage:
  endpoint: "http://127.0.0.1:1"
  region: test-region
  bucket: test-bucket
  path_style: true
  access_key_env: S3_ACCESS_KEY_ID
  secret_key_env: S3_SECRET_ACCESS_KEY
mirror: {directory: %[1]s/mirror}
index: {database: %[1]s/state/index.db}
history: {directory: %[1]s/history}
clients:
  - name: agent
    token_env: AGENT_MCP_TOKEN
`, root)
	path = filepath.Join(root, "config.yaml")
	if err := os.WriteFile(path, []byte(yml), 0o600); err != nil {
		t.Fatal(err)
	}
	vals := map[string]string{
		"S3_ACCESS_KEY_ID":     "dummy-access",
		"S3_SECRET_ACCESS_KEY": "dummy-secret-value",
		"AGENT_MCP_TOKEN":      strings.Repeat("t", 32),
	}
	return path, root, func(k string) (string, bool) { v, ok := vals[k]; return v, ok }
}

func runEnv(env func(string) (string, bool), args ...string) (int, string, string) {
	var out, errb bytes.Buffer
	code := run(args, env, &out, &errb)
	return code, out.String(), errb.String()
}

func TestRebuildIndexOffline(t *testing.T) {
	path, root, env := offlineConfig(t)
	note := filepath.Join(root, "mirror", "Projects", "Plan.md")
	if err := os.MkdirAll(filepath.Dir(note), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(note, []byte("# Plan\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, out, errOut := runEnv(env, "rebuild-index", "--config", path)
	if code != 0 || out != "" || !strings.Contains(errOut, `"msg":"index rebuilt","notes":1`) {
		t.Fatalf("code=%d stdout=%q stderr=%s", code, out, errOut)
	}
	if strings.Contains(errOut, "dummy-secret-value") {
		t.Error("stderr reveals a secret")
	}
}

func TestRebuildIndexLockHeld(t *testing.T) {
	path, root, env := offlineConfig(t)
	if err := os.MkdirAll(filepath.Join(root, "state"), 0o700); err != nil {
		t.Fatal(err)
	}
	l, err := lock.Acquire(filepath.Join(root, "state", "index.db.lock"))
	if err != nil {
		t.Fatal(err)
	}
	defer l.Release()
	code, out, errOut := runEnv(env, "rebuild-index", "--config", path)
	if code != 1 || out != "" || !strings.Contains(errOut, "index is in use by another process") {
		t.Fatalf("code=%d stdout=%q stderr=%s", code, out, errOut)
	}
}

func TestRebuildIndexBadConfig(t *testing.T) {
	path, _, _ := offlineConfig(t)
	code, out, errOut := runEnv(noEnv, "rebuild-index", "--config", path)
	if code != 2 || out != "" || !strings.HasPrefix(errOut, "config: ") {
		t.Fatalf("code=%d stdout=%q stderr=%s", code, out, errOut)
	}
}

func TestRebuildIndexUsage(t *testing.T) {
	for _, c := range []struct {
		args []string
		code int
	}{
		{[]string{"rebuild-index", "-h"}, 0},
		{[]string{"rebuild-index", "--bogus"}, 2},
		{[]string{"rebuild-index", "extra"}, 2},
	} {
		code, out, errOut := runCmd(c.args...)
		if code != c.code || out != "" || !strings.Contains(errOut, "vault-gate-mcp rebuild-index [--config <path>]") {
			t.Errorf("%v: code=%d stdout=%q stderr=%q", c.args, code, out, errOut)
		}
	}
	if _, _, errOut := runCmd("-h"); !strings.Contains(errOut, "rebuild-index [--config <path>]") {
		t.Errorf("main usage lacks rebuild-index: %q", errOut)
	}
}

func TestServerLockHeld(t *testing.T) {
	path, root, env := offlineConfig(t)
	if err := os.MkdirAll(filepath.Join(root, "state"), 0o700); err != nil {
		t.Fatal(err)
	}
	l, err := lock.Acquire(filepath.Join(root, "state", "index.db.lock"))
	if err != nil {
		t.Fatal(err)
	}
	defer l.Release()
	code, out, errOut := runEnv(env, "--config", path)
	if code != 1 || out != "" || !strings.Contains(errOut, `"msg":"startup failed"`) || !strings.Contains(errOut, "held by another process") {
		t.Fatalf("code=%d stdout=%q stderr=%s", code, out, errOut)
	}
}
