package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

var (
	testToken  = strings.Repeat("t", 32)
	testAccess = "dummy-access-key-value"
	testSecret = "dummy-secret-key-value"
)

const minimalYAML = `
storage:
  endpoint: "https://s3.example.com"
  region: "us-east-1"
  bucket: "obsidian-vault"
  access_key_env: S3_ACCESS_KEY_ID
  secret_key_env: S3_SECRET_ACCESS_KEY
clients:
  - name: agent
    token_env: AGENT_MCP_TOKEN
`

func envMap(m map[string]string) func(string) (string, bool) {
	return func(k string) (string, bool) {
		v, ok := m[k]
		return v, ok
	}
}

func fullEnv() map[string]string {
	return map[string]string{
		"S3_ACCESS_KEY_ID":     testAccess,
		"S3_SECRET_ACCESS_KEY": testSecret,
		"AGENT_MCP_TOKEN":      testToken,
		"OTHER_MCP_TOKEN":      strings.Repeat("o", 32),
	}
}

func problemLines(t *testing.T, err error) []string {
	t.Helper()
	var ve *ValidationError
	if !errors.As(err, &ve) {
		t.Fatalf("error = %v (%T), want *ValidationError", err, err)
	}
	return ve.Lines()
}

func TestMinimalConfigDefaults(t *testing.T) {
	cfg, err := Parse([]byte(minimalYAML), envMap(fullEnv()))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	checks := []struct {
		name string
		got  any
		want any
	}{
		{"server.listen", cfg.Server.Listen, "0.0.0.0:8080"},
		{"server.transport", cfg.Server.Transport, "streamable-http"},
		{"storage.type", cfg.Storage.Type, "s3"},
		{"storage.request_timeout", cfg.Storage.RequestTimeoutDuration, 30 * time.Second},
		{"storage.max_retries", cfg.Storage.MaxRetries, 3},
		{"storage.path_style", cfg.Storage.PathStyle, false},
		{"storage.conditional_writes", cfg.Storage.ConditionalWrites, "auto"},
		{"mirror.directory", cfg.Mirror.Directory, "/data/mirror"},
		{"mirror.poll_interval", cfg.Mirror.PollIntervalDuration, 30 * time.Second},
		{"mirror.download_concurrency", cfg.Mirror.DownloadConcurrency, 4},
		{"mirror.max_note_size_bytes", cfg.Mirror.MaxNoteSizeBytes, 2097152},
		{"mirror.deletion_guard_percentage", cfg.Mirror.DeletionGuardPercentage, 20},
		{"mirror.deletion_guard_min_notes", cfg.Mirror.DeletionGuardMinNotes, 10},
		{"index.database", cfg.Index.Database, "/data/index.db"},
		{"history.directory", cfg.History.Directory, "/data/history"},
		{"history.retention_days", cfg.History.RetentionDays, 90},
		{"history.minimum_revisions", cfg.History.MinimumRevisions, 10},
		{"history.max_backup_size_bytes", cfg.History.MaxBackupSizeBytes, 1073741824},
		{"clients[0].permissions.write_mode", cfg.Clients[0].Permissions.WriteMode, "read_only"},
		{"logging.level", cfg.Logging.Level, "info"},
		{"logging.format", cfg.Logging.Format, "json"},
		{"access key", cfg.Storage.AccessKey.Value(), testAccess},
		{"secret key", cfg.Storage.SecretKey.Value(), testSecret},
		{"token", cfg.Clients[0].Token.Value(), testToken},
	}
	for _, c := range checks {
		if c.got != c.want {
			t.Errorf("%s = %v, want %v", c.name, c.got, c.want)
		}
	}
}

func TestExplicitValuesKept(t *testing.T) {
	yml := minimalYAML + `
    permissions: {write_mode: ""}
  - name: second
    token_env: OTHER_MCP_TOKEN
    permissions: {write_mode: guarded}
`
	yml = strings.Replace(yml, "  bucket:", "  max_retries: 0\n  path_style: true\n  bucket:", 1)
	cfg, err := Parse([]byte(yml), envMap(fullEnv()))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if cfg.Storage.MaxRetries != 0 {
		t.Errorf("max_retries = %d, want 0", cfg.Storage.MaxRetries)
	}
	if !cfg.Storage.PathStyle {
		t.Error("path_style = false, want true")
	}
	if got := cfg.Clients[0].Permissions.WriteMode; got != "read_only" {
		t.Errorf(`write_mode "" became %q, want read_only`, got)
	}
	if got := cfg.Clients[1].Permissions.WriteMode; got != "guarded" {
		t.Errorf("write_mode = %q, want guarded", got)
	}
}

func TestUnknownKeyRejected(t *testing.T) {
	yml := "server: {listen: \":8080\", lissten: \":9090\"}\n" + minimalYAML
	_, err := Parse([]byte(yml), envMap(fullEnv()))
	lines := problemLines(t, err)
	if len(lines) != 1 || !strings.HasPrefix(lines[0], "config: ") || !strings.Contains(lines[0], "lissten") {
		t.Fatalf("lines = %q, want one config: line naming lissten", lines)
	}
}

func TestYAMLErrorsOneLineEach(t *testing.T) {
	yml := minimalYAML + "server: {lissten: x, transprot: y}\nmirror: {download_concurrency: many}\n"
	_, err := Parse([]byte(yml), envMap(fullEnv()))
	lines := problemLines(t, err)
	if len(lines) != 3 {
		t.Fatalf("lines = %q, want 3", lines)
	}
	for _, l := range lines {
		if !strings.HasPrefix(l, "config: ") || strings.Contains(l, "\n") {
			t.Errorf("bad line %q", l)
		}
	}
}

func TestFailingExampleExactOutput(t *testing.T) {
	yml := `
storage: {endpoint: "https://s3.example.com", region: "us-east-1", bucket: "", prefix: "/vault", access_key_env: S3_ACCESS_KEY_ID, secret_key_env: S3_SECRET_ACCESS_KEY}
mirror: {poll_interval: 1s}
clients: [{name: agent, token_env: AGENT_MCP_TOKEN}]
`
	env := fullEnv()
	delete(env, "S3_SECRET_ACCESS_KEY")
	_, err := Parse([]byte(yml), envMap(env))
	want := `config: storage.bucket: is required
config: storage.prefix: must not start with "/"
config: storage.prefix: must end with "/"
config: storage.secret_key_env: environment variable S3_SECRET_ACCESS_KEY is not set
config: mirror.poll_interval: must be between 5s and 24h0m0s`
	if got := strings.Join(problemLines(t, err), "\n"); got != want {
		t.Fatalf("got:\n%s\nwant:\n%s", got, want)
	}
}

// withStorage inserts extra storage lines into minimalYAML.
func withStorage(extra string) string {
	return strings.Replace(minimalYAML, "  bucket:", extra+"\n  bucket:", 1)
}

func TestValidationRules(t *testing.T) {
	dir := t.TempDir()
	readable := filepath.Join(dir, "instructions.md")
	if err := os.WriteFile(readable, []byte("hi"), 0o600); err != nil {
		t.Fatal(err)
	}
	large := filepath.Join(dir, "large.md")
	atLimit := filepath.Join(dir, "limit.md")
	tokenFile := filepath.Join(dir, "token")
	for p, data := range map[string]string{
		large:     strings.Repeat("x", 65537),
		atLimit:   strings.Repeat("x", 65536),
		tokenFile: testToken + "\n",
	} {
		if err := os.WriteFile(p, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	cases := []struct {
		name string
		yml  string
		want []string
	}{
		{"listen no port", "server: {listen: \"localhost\"}\n" + minimalYAML,
			[]string{"server.listen: must be host:port with a port between 1 and 65535"}},
		{"listen port 0", "server: {listen: \":0\"}\n" + minimalYAML,
			[]string{"server.listen: must be host:port with a port between 1 and 65535"}},
		{"listen port 65536", "server: {listen: \":65536\"}\n" + minimalYAML,
			[]string{"server.listen: must be host:port with a port between 1 and 65535"}},
		{"listen empty", "server: {listen: \"\"}\n" + minimalYAML,
			[]string{"server.listen: is required"}},
		{"transport", "server: {transport: sse}\n" + minimalYAML,
			[]string{"server.transport: must be one of streamable-http, stdio"}},
		{"instructions relative", "server: {instructions_file: notes.md}\n" + minimalYAML,
			[]string{"server.instructions_file: must be an absolute, clean path"}},
		{"instructions missing", "server: {instructions_file: " + filepath.Join(dir, "nope.md") + "}\n" + minimalYAML,
			[]string{"server.instructions_file: cannot read file " + filepath.Join(dir, "nope.md")}},
		{"instructions directory", "server: {instructions_file: " + dir + "}\n" + minimalYAML,
			[]string{"server.instructions_file: cannot read file " + dir}},
		{"instructions ok", "server: {instructions_file: " + readable + "}\n" + minimalYAML, nil},
		{"storage type", withStorage("  type: gcs"),
			[]string{"storage.type: must be one of s3"}},
		{"endpoint scheme", strings.Replace(minimalYAML, "https://s3.example.com", "ftp://s3.example.com", 1),
			[]string{"storage.endpoint: must be an http or https URL with a host"}},
		{"endpoint userinfo", strings.Replace(minimalYAML, "https://s3.example.com", "https://u:p@s3.example.com", 1),
			[]string{"storage.endpoint: must be an http or https URL with a host"}},
		{"endpoint query", strings.Replace(minimalYAML, "https://s3.example.com", "https://s3.example.com/?a=b", 1),
			[]string{"storage.endpoint: must be an http or https URL with a host"}},
		{"endpoint no host", strings.Replace(minimalYAML, "https://s3.example.com", "https://", 1),
			[]string{"storage.endpoint: must be an http or https URL with a host"}},
		{"region empty", strings.Replace(minimalYAML, `"us-east-1"`, `""`, 1),
			[]string{"storage.region: is required"}},
		{"bucket uppercase", strings.Replace(minimalYAML, "obsidian-vault", "Vault", 1),
			[]string{"storage.bucket: invalid format"}},
		{"bucket too short", strings.Replace(minimalYAML, "obsidian-vault", "ab", 1),
			[]string{"storage.bucket: invalid format"}},
		{"bucket too long", strings.Replace(minimalYAML, "obsidian-vault", strings.Repeat("a", 64), 1),
			[]string{"storage.bucket: invalid format"}},
		{"prefix ok", withStorage(`  prefix: "vaults/main/"`), nil},
		{"prefix dot segment", withStorage(`  prefix: "a/../b/"`),
			[]string{`storage.prefix: must not contain empty, "." or ".." segments`}},
		{"prefix empty segment", withStorage(`  prefix: "a//"`),
			[]string{`storage.prefix: must not contain empty, "." or ".." segments`}},
		{"prefix backslash", withStorage(`  prefix: "a\\b/"`),
			[]string{`storage.prefix: must not contain "\" or control characters`}},
		{"prefix control", withStorage(`  prefix: "a\tb/"`),
			[]string{`storage.prefix: must not contain "\" or control characters`}},
		{"timeout invalid", withStorage("  request_timeout: soon"),
			[]string{`storage.request_timeout: invalid duration "soon"`}},
		{"timeout range", withStorage("  request_timeout: 10m"),
			[]string{"storage.request_timeout: must be between 1s and 5m0s"}},
		{"timeout empty", withStorage(`  request_timeout: ""`),
			[]string{"storage.request_timeout: is required"}},
		{"max retries", withStorage("  max_retries: 11"),
			[]string{"storage.max_retries: must be between 0 and 10"}},
		{"conditional writes", withStorage("  conditional_writes: maybe"),
			[]string{"storage.conditional_writes: must be one of auto, none, create, full"}},
		{"conditional mode, none", withStorage("  conditional_writes: none") + "    permissions: {write: [Inbox], write_mode: conditional}\n",
			[]string{"clients[0].permissions.write_mode: conditional requires storage.conditional_writes auto or full"}},
		{"conditional mode, create", withStorage("  conditional_writes: create") + "    permissions: {write: [Inbox], write_mode: conditional}\n",
			[]string{"clients[0].permissions.write_mode: conditional requires storage.conditional_writes auto or full"}},
		{"conditional mode, auto", withStorage("  conditional_writes: auto") + "    permissions: {write: [Inbox], write_mode: conditional}\n", nil},
		{"conditional mode, full", withStorage("  conditional_writes: full") + "    permissions: {write: [Inbox], write_mode: conditional}\n", nil},
		{"guarded mode, none", withStorage("  conditional_writes: none") + "    permissions: {write: [Inbox], write_mode: guarded}\n", nil},
		{"mirror relative", "mirror: {directory: data/mirror}\n" + minimalYAML,
			[]string{"mirror.directory: must be an absolute, clean path"}},
		{"mirror unclean", "mirror: {directory: /data/../mirror}\n" + minimalYAML,
			[]string{"mirror.directory: must be an absolute, clean path"}},
		{"mirror empty", "mirror: {directory: \"\"}\n" + minimalYAML,
			[]string{"mirror.directory: is required"}},
		{"mirror ints", "mirror: {download_concurrency: 0, max_note_size_bytes: 67108865, deletion_guard_percentage: 101}\n" + minimalYAML,
			[]string{
				"mirror.download_concurrency: must be between 1 and 32",
				"mirror.max_note_size_bytes: must be between 1 and 67108864",
				"mirror.deletion_guard_percentage: must be between 1 and 100",
			}},
		{"mirror exclude", "mirror: {exclude: [\"ok/**\", \"\", \"/abs\", \"a\\\\b\"]}\n" + minimalYAML,
			[]string{
				`mirror.exclude[1]: invalid pattern ""`,
				`mirror.exclude[2]: invalid pattern "/abs"`,
				`mirror.exclude[3]: invalid pattern "a\\b"`,
			}},
		{"mirror exclude glob rules", "mirror: {exclude: [\"Templates/\", \"a//b\", \"x/**y\", \"a**\", \"a/./b\", \"../x\", \"[a\", \"a\\tb\"]}\n" + minimalYAML,
			[]string{
				`mirror.exclude[0]: invalid pattern "Templates/"`,
				`mirror.exclude[1]: invalid pattern "a//b"`,
				`mirror.exclude[2]: invalid pattern "x/**y"`,
				`mirror.exclude[3]: invalid pattern "a**"`,
				`mirror.exclude[4]: invalid pattern "a/./b"`,
				`mirror.exclude[5]: invalid pattern "../x"`,
				`mirror.exclude[6]: invalid pattern "[a"`,
				`mirror.exclude[7]: invalid pattern "a\tb"`,
			}},
		{"mirror exclude valid globs", "mirror: {exclude: [Templates, \"Templates/**\", \"**/*.excalidraw.md\", \"[ab]*.md\", \"Daily/2024-*\", \"*\", \"**\"]}\n" + minimalYAML, nil},
		{"guard min notes range", "mirror: {deletion_guard_min_notes: 1000001}\n" + minimalYAML,
			[]string{"mirror.deletion_guard_min_notes: must be between 0 and 1000000"}},
		{"guard min notes negative", "mirror: {deletion_guard_min_notes: -1}\n" + minimalYAML,
			[]string{"mirror.deletion_guard_min_notes: must be between 0 and 1000000"}},
		{"guard min notes zero", "mirror: {deletion_guard_min_notes: 0}\n" + minimalYAML, nil},
		{"guard order", "mirror: {deletion_guard_percentage: 0, deletion_guard_min_notes: -1, exclude: [\"\"]}\n" + minimalYAML,
			[]string{
				"mirror.deletion_guard_percentage: must be between 1 and 100",
				"mirror.deletion_guard_min_notes: must be between 0 and 1000000",
				`mirror.exclude[0]: invalid pattern ""`,
			}},
		{"permission glob rules", minimalYAML + "    permissions: {read: [\"Notes/\"], write: [\"a**\"], deny: [\"[a\"]}\n",
			[]string{
				`clients[0].permissions.read[0]: invalid pattern "Notes/"`,
				`clients[0].permissions.write[0]: invalid pattern "a**"`,
				`clients[0].permissions.deny[0]: invalid pattern "[a"`,
			}},
		{"index suffix", "index: {database: /data/index.sqlite}\n" + minimalYAML,
			[]string{"index.database: must end in .db"}},
		{"index inside mirror", "index: {database: /data/mirror/index.db}\n" + minimalYAML,
			[]string{"index.database: must not be inside mirror.directory"}},
		{"index nested deeper", "index: {database: /data/mirror/x/index.db}\n" + minimalYAML,
			[]string{"index.database: must not be inside mirror.directory"}},
		{"index empty", "index: {database: \"\"}\n" + minimalYAML,
			[]string{"index.database: is required"}},
		{"history equal mirror", "history: {directory: /data/mirror}\n" + minimalYAML,
			[]string{"history.directory: must not be inside mirror.directory"}},
		{"history below mirror", "history: {directory: /data/mirror/x}\n" + minimalYAML,
			[]string{"history.directory: must not be inside mirror.directory"}},
		{"history sibling prefix", "history: {directory: /data/mirror2}\n" + minimalYAML, nil},
		{"history ints", "history: {retention_days: 0, minimum_revisions: 1001}\n" + minimalYAML,
			[]string{
				"history.retention_days: must be between 1 and 3650",
				"history.minimum_revisions: must be between 1 and 1000",
			}},
		{"logging", "logging: {level: trace, format: \"\"}\n" + minimalYAML,
			[]string{"logging.level: must be one of debug, info, warn, error", "logging.format: is required"}},
		{"no clients", strings.Split(minimalYAML, "clients:")[0] + "clients: []\n",
			[]string{"clients: at least one client is required"}},
		{"client name format", strings.Replace(minimalYAML, "name: agent", "name: Agent", 1),
			[]string{"clients[0].name: invalid format"}},
		{"client name empty", strings.Replace(minimalYAML, "name: agent", `name: ""`, 1),
			[]string{"clients[0].name: is required"}},
		{"duplicate client", minimalYAML + "  - name: agent\n    token_env: OTHER_MCP_TOKEN\n",
			[]string{`clients[1].name: duplicate client name "agent"`}},
		{"listen signed port", "server: {listen: \":+80\"}\n" + minimalYAML,
			[]string{"server.listen: must be host:port with a port between 1 and 65535"}},
		{"schema order across clients", minimalYAML + "    permissions: {write_mode: rw}\n  - name: Bad\n    token_env: OTHER_MCP_TOKEN\n",
			[]string{"clients[1].name: invalid format", "clients[0].permissions.write_mode: must be one of read_only, create_only, guarded, conditional"}},
		{"client permissions", minimalYAML + "    permissions: {read: [\"/x\"], write: [\"\"], deny: [\"a\\\\b\"], write_mode: rw, tools: [read_note, Bad-Tool]}\n",
			[]string{
				`clients[0].permissions.read[0]: invalid pattern "/x"`,
				`clients[0].permissions.write[0]: invalid pattern ""`,
				`clients[0].permissions.deny[0]: invalid pattern "a\\b"`,
				"clients[0].permissions.write_mode: must be one of read_only, create_only, guarded, conditional",
				"clients[0].permissions.tools[1]: invalid format",
			}},
		{"allowed origins valid", "server: {allowed_origins: [\"https://vault.example.com:8443\", \"http://localhost:3000\"]}\n" + minimalYAML, nil},
		{"allowed origins invalid", "server: {allowed_origins: [\"https://x.com/\", \"https://Vault.example.com\", \"https://x.com:443\", \"http://x.com:80\", \"ftp://x.com\", \"https://\", \"https://u@x.com\", \"https://x.com?a=b\", \"https://x.com#f\", \"x.com\", \"HTTPS://x.com\"]}\n" + minimalYAML,
			[]string{
				"server.allowed_origins[0]: must be an origin such as https://example.com",
				"server.allowed_origins[1]: must be lowercase without a default port",
				"server.allowed_origins[2]: must be lowercase without a default port",
				"server.allowed_origins[3]: must be lowercase without a default port",
				"server.allowed_origins[4]: must be an origin such as https://example.com",
				"server.allowed_origins[5]: must be an origin such as https://example.com",
				"server.allowed_origins[6]: must be an origin such as https://example.com",
				"server.allowed_origins[7]: must be an origin such as https://example.com",
				"server.allowed_origins[8]: must be an origin such as https://example.com",
				"server.allowed_origins[9]: must be an origin such as https://example.com",
				"server.allowed_origins[10]: must be lowercase without a default port",
			}},
		{"allowed origins after instructions", "server: {instructions_file: notes.md, allowed_origins: [\"https://x.com/\"]}\n" + minimalYAML,
			[]string{
				"server.instructions_file: must be an absolute, clean path",
				"server.allowed_origins[0]: must be an origin such as https://example.com",
			}},
		{"instructions too large", "server: {instructions_file: " + large + "}\n" + minimalYAML,
			[]string{"server.instructions_file: file must be at most 65536 bytes"}},
		{"instructions at limit", "server: {instructions_file: " + atLimit + "}\n" + minimalYAML, nil},
		{"stdio client ok", "server: {transport: stdio, stdio_client: agent}\n" + minimalYAML, nil},
		{"stdio client missing", "server: {transport: stdio}\n" + minimalYAML,
			[]string{"server.stdio_client: must name a configured client"}},
		{"stdio client unknown", "server: {transport: stdio, stdio_client: other}\n" + minimalYAML,
			[]string{"server.stdio_client: must name a configured client"}},
		{"stdio client with http", "server: {stdio_client: agent}\n" + minimalYAML,
			[]string{"server.stdio_client: only valid with transport stdio"}},
		{"stdio client invalid transport", "server: {transport: sse, stdio_client: nobody}\n" + minimalYAML,
			[]string{"server.transport: must be one of streamable-http, stdio"}},
		{"stdio client order", "server: {transport: stdio}\nlogging: {level: trace}\n" + minimalYAML + "    permissions: {tools: [nope]}\n",
			[]string{
				`clients[0].permissions.tools[0]: unknown tool "nope"`,
				"server.stdio_client: must name a configured client",
				"logging.level: must be one of debug, info, warn, error",
			}},
		{"tools known", minimalYAML + "    permissions: {tools: [list_notes, create_note, propose_note_update]}\n", nil},
		{"tools unknown", minimalYAML + "    permissions: {tools: [read_note, delete_note, Bad-Tool]}\n",
			[]string{
				`clients[0].permissions.tools[1]: unknown tool "delete_note"`,
				"clients[0].permissions.tools[2]: invalid format",
			}},
		{"duplicate token", minimalYAML + "  - name: second\n    token_env: OTHER_MCP_TOKEN\n  - name: third\n    token_env: AGENT_MCP_TOKEN\n",
			[]string{"clients[2].token_env: duplicate token (same as clients[0])"}},
		{"duplicate token file", minimalYAML + "  - name: second\n    token_file: " + tokenFile + "\n",
			[]string{"clients[1].token_file: duplicate token (same as clients[0])"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := Parse([]byte(c.yml), envMap(fullEnv()))
			if c.want == nil {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			want := make([]string, len(c.want))
			for i, w := range c.want {
				want[i] = "config: " + w
			}
			if got := problemLines(t, err); strings.Join(got, "\n") != strings.Join(want, "\n") {
				t.Fatalf("got:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
			}
		})
	}
}

func TestSecrets(t *testing.T) {
	dir := t.TempDir()
	write := func(name, content string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	tokenFile := write("token", testToken+"\n")
	tokenCRLF := write("token-crlf", testToken+"\r\n")
	shortFile := write("short", "short\n")
	emptyFile := write("empty", "\n")
	accessFile := write("access", testAccess+"\n")

	withClient := func(lines string) string {
		return strings.Replace(minimalYAML, "    token_env: AGENT_MCP_TOKEN\n", lines, 1)
	}
	cases := []struct {
		name      string
		yml       string
		env       map[string]string
		want      []string
		wantToken string
	}{
		{name: "token from file", yml: withClient("    token_file: " + tokenFile + "\n"), wantToken: testToken},
		{name: "token from file crlf", yml: withClient("    token_file: " + tokenCRLF + "\n"), wantToken: testToken},
		{name: "access key from file",
			yml:       strings.Replace(minimalYAML, "access_key_env: S3_ACCESS_KEY_ID", "access_key_file: "+accessFile, 1),
			wantToken: testToken},
		{name: "neither", yml: withClient(""),
			want: []string{"clients[0].token_env: one of token_env or token_file is required"}},
		{name: "both", yml: withClient("    token_env: AGENT_MCP_TOKEN\n    token_file: " + tokenFile + "\n"),
			want: []string{"clients[0].token_env: set only one of token_env or token_file"}},
		{name: "env unset", env: map[string]string{"S3_ACCESS_KEY_ID": testAccess, "S3_SECRET_ACCESS_KEY": testSecret}, yml: minimalYAML,
			want: []string{"clients[0].token_env: environment variable AGENT_MCP_TOKEN is not set"}},
		{name: "env empty", env: map[string]string{"S3_ACCESS_KEY_ID": "", "S3_SECRET_ACCESS_KEY": testSecret, "AGENT_MCP_TOKEN": testToken}, yml: minimalYAML,
			want: []string{"storage.access_key_env: environment variable S3_ACCESS_KEY_ID is empty"}},
		{name: "file relative", yml: withClient("    token_file: secrets/token\n"),
			want: []string{"clients[0].token_file: must be an absolute, clean path"}},
		{name: "file missing", yml: withClient("    token_file: " + filepath.Join(dir, "missing") + "\n"),
			want: []string{"clients[0].token_file: cannot read file " + filepath.Join(dir, "missing")}},
		{name: "file empty", yml: withClient("    token_file: " + emptyFile + "\n"),
			want: []string{"clients[0].token_file: file " + emptyFile + " is empty"}},
		{name: "file short token", yml: withClient("    token_file: " + shortFile + "\n"),
			want: []string{"clients[0].token_file: token must be at least 32 bytes"}},
		{name: "env short token", env: map[string]string{"S3_ACCESS_KEY_ID": testAccess, "S3_SECRET_ACCESS_KEY": testSecret, "AGENT_MCP_TOKEN": "too-short-token-value"}, yml: minimalYAML,
			want: []string{"clients[0].token_env: token must be at least 32 bytes"}},
		{name: "storage neither", yml: strings.Replace(minimalYAML, "  secret_key_env: S3_SECRET_ACCESS_KEY\n", "", 1),
			want: []string{"storage.secret_key_env: one of secret_key_env or secret_key_file is required"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			env := c.env
			if env == nil {
				env = fullEnv()
			}
			cfg, err := Parse([]byte(c.yml), envMap(env))
			if c.want == nil {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				if got := cfg.Clients[0].Token.Value(); got != c.wantToken {
					t.Fatalf("token = %q, want %q", got, c.wantToken)
				}
				if cfg.Storage.AccessKey.Value() != testAccess {
					t.Fatalf("access key not resolved")
				}
				return
			}
			got := problemLines(t, err)
			want := make([]string, len(c.want))
			for i, w := range c.want {
				want[i] = "config: " + w
			}
			if strings.Join(got, "\n") != strings.Join(want, "\n") {
				t.Fatalf("got:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
			}
			for _, secret := range []string{testToken, testAccess, testSecret, "too-short-token-value", "short"} {
				if strings.Contains(err.Error(), secret) && !strings.Contains(c.yml, secret) {
					t.Fatalf("error reveals secret value %q: %v", secret, err)
				}
			}
		})
	}
}

func TestSecretsNeverFormatted(t *testing.T) {
	cfg, err := Parse([]byte(minimalYAML), envMap(fullEnv()))
	if err != nil {
		t.Fatal(err)
	}
	for _, verb := range []string{"%v", "%+v", "%#v", "%s"} {
		out := fmt.Sprintf(verb, cfg)
		for _, secret := range []string{testToken, testAccess, testSecret} {
			if strings.Contains(out, secret) {
				t.Fatalf("%s output reveals a secret: %s", verb, out)
			}
		}
	}
}

func TestExampleConfigLoads(t *testing.T) {
	cfg, err := Load("../../config.example.yaml", envMap(fullEnv()))
	if err != nil {
		t.Fatalf("config.example.yaml: %v", err)
	}
	if len(cfg.Clients) == 0 {
		t.Fatal("example config has no clients")
	}
}

func TestExampleConfigComplete(t *testing.T) {
	data, err := os.ReadFile("../../config.example.yaml")
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	keys := []string{
		"listen", "transport", "instructions_file", "allowed_origins", "trusted_proxies", "stdio_client",
		"type", "endpoint", "region", "bucket", "prefix", "path_style", "tls_insecure_skip_verify",
		"access_key_env", "access_key_file", "secret_key_env", "secret_key_file",
		"request_timeout", "max_retries", "conditional_writes",
		"directory", "poll_interval", "download_concurrency", "max_note_size_bytes", "deletion_guard_percentage", "deletion_guard_min_notes", "exclude",
		"database", "retention_days", "minimum_revisions", "max_backup_size_bytes",
		"name", "token_env", "token_file", "read", "write", "deny", "write_mode", "tools",
		"level", "format",
	}
	for _, k := range keys {
		if !strings.Contains(text, k+":") {
			t.Errorf("config.example.yaml lacks key %s", k)
		}
	}
	for _, k := range []string{"instructions_file", "stdio_client", "access_key_file", "secret_key_file", "token_file"} {
		if !strings.Contains(text, "# "+k+":") {
			t.Errorf("%s should be commented out", k)
		}
	}
}

func TestLoadMissingFile(t *testing.T) {
	_, err := Load(filepath.Join(t.TempDir(), "nope.yaml"), envMap(fullEnv()))
	if lines := problemLines(t, err); len(lines) != 1 || !strings.Contains(lines[0], "cannot read file") {
		t.Fatalf("lines = %q", lines)
	}
}

func TestYAMLSyntaxError(t *testing.T) {
	_, err := Parse([]byte("server: [unclosed\n"), envMap(fullEnv()))
	lines := problemLines(t, err)
	if len(lines) == 0 || !strings.HasPrefix(lines[0], "config: ") {
		t.Fatalf("lines = %q", lines)
	}
}

func TestMaxBackupSizeRange(t *testing.T) {
	for value, ok := range map[string]bool{
		"1048575": false, "1048576": true, "1099511627776": true, "1099511627777": false,
	} {
		_, err := Parse([]byte(minimalYAML+"history: {max_backup_size_bytes: "+value+"}\n"), envMap(fullEnv()))
		if (err == nil) != ok {
			t.Errorf("%s: err = %v", value, err)
		}
	}
}

func TestTrustedProxies(t *testing.T) {
	parse := func(list string) (*Config, error) {
		return Parse([]byte("server: {trusted_proxies: "+list+"}\n"+minimalYAML), envMap(fullEnv()))
	}
	for list, want := range map[string]string{
		`[]`: "[]", `["10.0.0.2"]`: "[10.0.0.2/32]", `["2001:db8::1"]`: "[2001:db8::1/128]", `["10.0.0.0/8"]`: "[10.0.0.0/8]",
		`["::ffff:10.0.0.2"]`: "[10.0.0.2/32]", `["::ffff:10.0.0.0/104"]`: "[10.0.0.0/8]",
	} {
		cfg, err := parse(list)
		if err != nil || fmt.Sprint(cfg.Server.TrustedProxyPrefixes) != want {
			t.Errorf("%s: %v, %v", list, cfg, err)
		}
	}
	_, err := parse(`["10.0.0.2", "proxy.example.com"]`)
	got := problemLines(t, err)
	want := []string{"config: server.trusted_proxies[1]: must be an IP address or CIDR range"}
	if !slices.Equal(got, want) {
		t.Errorf("problems = %q", got)
	}
}
