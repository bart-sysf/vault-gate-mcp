package main

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"go.yaml.in/yaml/v4"
)

func noEnv(string) (string, bool) { return "", false }

func runCmd(args ...string) (code int, stdout, stderr string) {
	var out, errb bytes.Buffer
	code = run(args, noEnv, &out, &errb)
	return code, out.String(), errb.String()
}

func TestVersion(t *testing.T) {
	code, out, errOut := runCmd("--version")
	if code != 0 || out != "dev\n" || errOut != "" {
		t.Fatalf("code=%d stdout=%q stderr=%q", code, out, errOut)
	}
}

func TestUsage(t *testing.T) {
	cases := []struct {
		name string
		args []string
		code int
	}{
		{"help", []string{"-h"}, 0},
		{"unknown flag", []string{"--bogus"}, 2},
		{"positional", []string{"serve"}, 2},
		{"healthcheck help", []string{"healthcheck", "-h"}, 0},
		{"healthcheck unknown flag", []string{"healthcheck", "--bogus"}, 2},
		{"history help", []string{"history", "-h"}, 0},
		{"history unknown flag", []string{"history", "--bogus"}, 2},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			code, out, errOut := runCmd(c.args...)
			if code != c.code {
				t.Fatalf("code = %d, want %d", code, c.code)
			}
			if out != "" {
				t.Fatalf("stdout = %q, want empty", out)
			}
			if !strings.Contains(errOut, "Usage") && !strings.Contains(errOut, "-url") {
				t.Fatalf("stderr lacks usage: %q", errOut)
			}
		})
	}
}

func TestConfigErrorsExit2(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	yml := `storage: {endpoint: "https://s3.example.com", region: "us-east-1", bucket: "", prefix: "/vault", access_key_env: S3_ACCESS_KEY_ID, secret_key_env: S3_SECRET_ACCESS_KEY}
mirror: {poll_interval: 1s}
clients: [{name: agent, token_env: AGENT_MCP_TOKEN}]
`
	if err := os.WriteFile(path, []byte(yml), 0o600); err != nil {
		t.Fatal(err)
	}
	env := map[string]string{"S3_ACCESS_KEY_ID": "dummy-access", "AGENT_MCP_TOKEN": strings.Repeat("t", 32)}
	var out, errb bytes.Buffer
	code := run([]string{"--config", path}, func(k string) (string, bool) { v, ok := env[k]; return v, ok }, &out, &errb)
	want := `config: storage.bucket: is required
config: storage.prefix: must not start with "/"
config: storage.prefix: must end with "/"
config: storage.secret_key_env: environment variable S3_SECRET_ACCESS_KEY is not set
config: mirror.poll_interval: must be between 5s and 24h0m0s
`
	if code != 2 || out.Len() != 0 || errb.String() != want {
		t.Fatalf("code=%d stdout=%q stderr:\n%s", code, out.String(), errb.String())
	}
}

func TestMissingConfigExit2(t *testing.T) {
	code, out, errOut := runCmd("--config", filepath.Join(t.TempDir(), "missing.yaml"))
	if code != 2 || out != "" || !strings.HasPrefix(errOut, "config: ") {
		t.Fatalf("code=%d stdout=%q stderr=%q", code, out, errOut)
	}
}

func TestHealthcheck(t *testing.T) {
	ok := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {}))
	defer ok.Close()
	failing := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer failing.Close()

	if code, out, errOut := runCmd("healthcheck", "--url", ok.URL); code != 0 || out != "" {
		t.Fatalf("200: code=%d stdout=%q stderr=%q", code, out, errOut)
	}
	if code, out, _ := runCmd("healthcheck", "--url", failing.URL); code != 1 || out != "" {
		t.Fatalf("500: code=%d stdout=%q", code, out)
	}
	unreachable := failing.URL
	failing.Close()
	if code, _, _ := runCmd("healthcheck", "--url", unreachable); code != 1 {
		t.Fatalf("unreachable: code=%d", code)
	}
}

func TestComposeFile(t *testing.T) {
	data, err := os.ReadFile("../../compose.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var compose struct {
		Services map[string]struct {
			ReadOnly    bool     `yaml:"read_only"`
			CapDrop     []string `yaml:"cap_drop"`
			SecurityOpt []string `yaml:"security_opt"`
			Ports       []string `yaml:"ports"`
			Healthcheck struct {
				Test []string `yaml:"test"`
			} `yaml:"healthcheck"`
			MemLimit    string            `yaml:"mem_limit"`
			PidsLimit   int               `yaml:"pids_limit"`
			Environment map[string]string `yaml:"environment"`
			Logging     struct {
				Driver  string            `yaml:"driver"`
				Options map[string]string `yaml:"options"`
			} `yaml:"logging"`
		} `yaml:"services"`
	}
	if err := yaml.Load(data, &compose); err != nil {
		t.Fatal(err)
	}
	svc, ok := compose.Services["vault-gate-mcp"]
	if !ok {
		t.Fatal("service vault-gate-mcp missing")
	}
	if !svc.ReadOnly {
		t.Error("read_only is not true")
	}
	if !slices.Equal(svc.CapDrop, []string{"ALL"}) {
		t.Errorf("cap_drop = %v", svc.CapDrop)
	}
	if !slices.Contains(svc.SecurityOpt, "no-new-privileges:true") {
		t.Errorf("security_opt = %v", svc.SecurityOpt)
	}
	if !slices.Equal(svc.Ports, []string{"127.0.0.1:8080:8080"}) {
		t.Errorf("ports = %v", svc.Ports)
	}
	if !slices.Equal(svc.Healthcheck.Test, []string{"CMD", "/vault-gate-mcp", "healthcheck"}) {
		t.Errorf("healthcheck.test = %v", svc.Healthcheck.Test)
	}
	if svc.MemLimit != "512m" || svc.PidsLimit != 256 || svc.Environment["GOMEMLIMIT"] != "460MiB" {
		t.Errorf("mem_limit = %q, pids_limit = %d, environment = %v", svc.MemLimit, svc.PidsLimit, svc.Environment)
	}
	if svc.Logging.Driver != "json-file" || svc.Logging.Options["max-size"] != "10m" || svc.Logging.Options["max-file"] != "3" {
		t.Errorf("logging = %+v", svc.Logging)
	}
}
