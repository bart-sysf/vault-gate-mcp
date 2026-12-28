package config

import (
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/bart-sysf/vault-gate-mcp/internal/toolnames"
	"github.com/bart-sysf/vault-gate-mcp/internal/vaultpath"
)

const (
	msgRequired = "is required"
	msgAbsClean = "must be an absolute, clean path"
	msgFormat   = "invalid format"
	minTokenLen = 32
	// MaxInstructionsBytes is the largest allowed server.instructions_file.
	MaxInstructionsBytes = 65536
)

var (
	bucketRe     = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]*[a-z0-9]$`)
	clientNameRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,62}$`)
	toolRe       = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)
)

type validator struct {
	problems  []Problem
	lookupEnv func(string) (string, bool)
}

func (v *validator) add(path, format string, args ...any) {
	v.problems = append(v.problems, Problem{Path: path, Message: fmt.Sprintf(format, args...)})
}

// validate checks cfg in schema order, resolves secrets and parses
// durations. It returns every problem found.
func validate(cfg *Config, lookupEnv func(string) (string, bool)) []Problem {
	v := &validator{lookupEnv: lookupEnv}

	// server
	v.listen("server.listen", cfg.Server.Listen)
	before := len(v.problems)
	v.enum("server.transport", cfg.Server.Transport, "streamable-http", "stdio")
	transportValid := len(v.problems) == before
	if f := cfg.Server.InstructionsFile; f != "" {
		if !absClean(f) {
			v.add("server.instructions_file", msgAbsClean)
		} else if size, ok := readableRegularFile(f); !ok {
			v.add("server.instructions_file", "cannot read file %s", f)
		} else if size > MaxInstructionsBytes {
			v.add("server.instructions_file", "file must be at most %d bytes", MaxInstructionsBytes)
		}
	}
	for i, o := range cfg.Server.AllowedOrigins {
		v.origin(fmt.Sprintf("server.allowed_origins[%d]", i), o)
	}
	cfg.Server.TrustedProxyPrefixes = nil
	for i, p := range cfg.Server.TrustedProxies {
		prefix, err := netip.ParsePrefix(p)
		if a, aerr := netip.ParseAddr(p); aerr == nil {
			prefix, err = netip.PrefixFrom(a, a.BitLen()), nil
		}
		if err != nil {
			v.add(fmt.Sprintf("server.trusted_proxies[%d]", i), "must be an IP address or CIDR range")
			continue
		}
		// The address of a connection is compared as IPv4 when it is one.
		if a := prefix.Addr(); a.Is4In6() && prefix.Bits() >= 96 {
			prefix = netip.PrefixFrom(a.Unmap(), prefix.Bits()-96)
		}
		cfg.Server.TrustedProxyPrefixes = append(cfg.Server.TrustedProxyPrefixes, prefix)
	}

	// storage
	s := &cfg.Storage
	v.enum("storage.type", s.Type, "s3")
	v.endpoint("storage.endpoint", s.Endpoint)
	v.required("storage.region", s.Region)
	if v.required("storage.bucket", s.Bucket) && (len(s.Bucket) < 3 || len(s.Bucket) > 63 || !bucketRe.MatchString(s.Bucket)) {
		v.add("storage.bucket", msgFormat)
	}
	v.prefix("storage.prefix", s.Prefix)
	s.AccessKey, _ = v.secret("storage.", "access_key", s.AccessKeyEnv, s.AccessKeyFile)
	s.SecretKey, _ = v.secret("storage.", "secret_key", s.SecretKeyEnv, s.SecretKeyFile)
	s.RequestTimeoutDuration = v.duration("storage.request_timeout", s.RequestTimeout, time.Second, 5*time.Minute)
	v.intRange("storage.max_retries", s.MaxRetries, 0, 10)
	v.enum("storage.conditional_writes", s.ConditionalWrites, "auto", "none", "create", "full")

	// mirror
	m := &cfg.Mirror
	mirrorOK := v.path("mirror.directory", m.Directory)
	m.PollIntervalDuration = v.duration("mirror.poll_interval", m.PollInterval, 5*time.Second, 24*time.Hour)
	v.intRange("mirror.download_concurrency", m.DownloadConcurrency, 1, 32)
	v.intRange("mirror.max_note_size_bytes", m.MaxNoteSizeBytes, 1, 67108864)
	v.intRange("mirror.deletion_guard_percentage", m.DeletionGuardPercentage, 1, 100)
	v.intRange("mirror.deletion_guard_min_notes", m.DeletionGuardMinNotes, 0, 1000000)
	v.patterns("mirror.exclude", m.Exclude)

	// index
	if v.path("index.database", cfg.Index.Database) {
		if !strings.HasSuffix(cfg.Index.Database, ".db") {
			v.add("index.database", "must end in .db")
		}
		if mirrorOK && inside(m.Directory, filepath.Dir(cfg.Index.Database)) {
			v.add("index.database", "must not be inside mirror.directory")
		}
	}

	// history
	h := &cfg.History
	if v.path("history.directory", h.Directory) && mirrorOK && inside(m.Directory, h.Directory) {
		v.add("history.directory", "must not be inside mirror.directory")
	}
	v.intRange("history.retention_days", h.RetentionDays, 1, 3650)
	v.intRange("history.minimum_revisions", h.MinimumRevisions, 1, 1000)
	v.intRange("history.max_backup_size_bytes", h.MaxBackupSizeBytes, 1<<20, 1<<40)

	// clients
	if len(cfg.Clients) == 0 {
		v.add("clients", "at least one client is required")
	}
	// Problems are reported per schema key, then by list index.
	clients := cfg.Clients
	prefix := func(i int) string { return fmt.Sprintf("clients[%d].", i) }
	seen := map[string]bool{}
	for i, c := range clients {
		p := prefix(i) + "name"
		if v.required(p, c.Name) {
			if !clientNameRe.MatchString(c.Name) {
				v.add(p, msgFormat)
			} else if seen[c.Name] {
				v.add(p, "duplicate client name %q", c.Name)
			}
			seen[c.Name] = true
		}
	}
	tokens := map[string]int{}
	for i := range clients {
		c := &clients[i]
		token, tokenPath := v.secret(prefix(i), "token", c.TokenEnv, c.TokenFile)
		if tokenPath != "" && len(token.Value()) < minTokenLen {
			v.add(tokenPath, "token must be at least %d bytes", minTokenLen)
		}
		if tokenPath != "" {
			if j, dup := tokens[token.Value()]; dup {
				v.add(tokenPath, "duplicate token (same as clients[%d])", j)
			} else {
				tokens[token.Value()] = i
			}
		}
		c.Token = token
	}
	for _, field := range []struct {
		key string
		get func(Permissions) []string
	}{
		{"read", func(p Permissions) []string { return p.Read }},
		{"write", func(p Permissions) []string { return p.Write }},
		{"deny", func(p Permissions) []string { return p.Deny }},
	} {
		for i, c := range clients {
			v.patterns(prefix(i)+"permissions."+field.key, field.get(c.Permissions))
		}
	}
	for i, c := range clients {
		v.enum(prefix(i)+"permissions.write_mode", c.Permissions.WriteMode, "read_only", "create_only", "guarded", "conditional")
		if cw := cfg.Storage.ConditionalWrites; c.Permissions.WriteMode == "conditional" && (cw == "none" || cw == "create") {
			v.add(prefix(i)+"permissions.write_mode", "conditional requires storage.conditional_writes auto or full")
		}
	}
	for i, c := range clients {
		for j, tool := range c.Permissions.Tools {
			p := fmt.Sprintf("%spermissions.tools[%d]", prefix(i), j)
			if !toolRe.MatchString(tool) {
				v.add(p, msgFormat)
			} else if !toolnames.IsKnown(tool) {
				v.add(p, "unknown tool %q", tool)
			}
		}
	}

	// server.stdio_client needs the client names.
	if transportValid {
		sc := cfg.Server.StdioClient
		switch {
		case cfg.Server.Transport == "stdio" && (sc == "" || !hasClient(clients, sc)):
			v.add("server.stdio_client", "must name a configured client")
		case cfg.Server.Transport != "stdio" && sc != "":
			v.add("server.stdio_client", "only valid with transport stdio")
		}
	}

	// logging
	v.enum("logging.level", cfg.Logging.Level, "debug", "info", "warn", "error")
	v.enum("logging.format", cfg.Logging.Format, "json", "text")

	return v.problems
}

// required reports an empty value and returns whether the value is present.
func (v *validator) required(path, value string) bool {
	if value == "" {
		v.add(path, msgRequired)
		return false
	}
	return true
}

func (v *validator) enum(path, value string, allowed ...string) {
	if !v.required(path, value) {
		return
	}
	for _, a := range allowed {
		if value == a {
			return
		}
	}
	v.add(path, "must be one of %s", strings.Join(allowed, ", "))
}

func (v *validator) intRange(path string, value, lo, hi int) {
	if value < lo || value > hi {
		v.add(path, "must be between %d and %d", lo, hi)
	}
}

func (v *validator) duration(path, value string, lo, hi time.Duration) time.Duration {
	if !v.required(path, value) {
		return 0
	}
	d, err := time.ParseDuration(value)
	if err != nil {
		v.add(path, "invalid duration %q", value)
		return 0
	}
	if d < lo || d > hi {
		v.add(path, "must be between %s and %s", lo, hi)
	}
	return d
}

// path checks a required absolute, clean path and returns whether it is valid.
func (v *validator) path(path, value string) bool {
	if !v.required(path, value) {
		return false
	}
	if !absClean(value) {
		v.add(path, msgAbsClean)
		return false
	}
	return true
}

func (v *validator) listen(path, value string) {
	if !v.required(path, value) {
		return
	}
	_, port, err := net.SplitHostPort(value)
	if err == nil {
		var n int
		n, err = strconv.Atoi(port)
		if err == nil && (n < 1 || n > 65535 || port[0] < '0' || port[0] > '9') {
			err = fmt.Errorf("port out of range")
		}
	}
	if err != nil {
		v.add(path, "must be host:port with a port between 1 and 65535")
	}
}

func (v *validator) endpoint(path, value string) {
	if !v.required(path, value) {
		return
	}
	u, err := url.Parse(value)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery {
		v.add(path, "must be an http or https URL with a host")
	}
}

func (v *validator) prefix(path, value string) {
	if value == "" {
		return
	}
	if strings.HasPrefix(value, "/") {
		v.add(path, `must not start with "/"`)
	}
	if !strings.HasSuffix(value, "/") {
		v.add(path, `must end with "/"`)
	}
	if hasBackslashOrControl(value) {
		v.add(path, `must not contain "\" or control characters`)
	}
	trimmed := strings.TrimSuffix(strings.TrimPrefix(value, "/"), "/")
	for _, seg := range strings.Split(trimmed, "/") {
		if seg == "" || seg == "." || seg == ".." {
			v.add(path, `must not contain empty, "." or ".." segments`)
			break
		}
	}
}

func (v *validator) patterns(path string, values []string) {
	for i, p := range values {
		if vaultpath.ValidatePattern(p) != nil {
			v.add(fmt.Sprintf("%s[%d]", path, i), "invalid pattern %q", p)
		}
	}
}

// secret resolves the secret <name> under prefix from exactly one of
// <name>_env or <name>_file. It returns the secret (empty on failure) and the
// path of the key that was set, or "" when the key choice itself is invalid.
// Messages name the variable or file but never the value.
func (v *validator) secret(prefix, name, env, file string) (Secret, string) {
	envPath, filePath := prefix+name+"_env", prefix+name+"_file"
	switch {
	case env == "" && file == "":
		v.add(envPath, "one of %s_env or %s_file is required", name, name)
		return Secret{}, ""
	case env != "" && file != "":
		v.add(envPath, "set only one of %s_env or %s_file", name, name)
		return Secret{}, ""
	case env != "":
		val, ok := v.lookupEnv(env)
		if !ok {
			v.add(envPath, "environment variable %s is not set", env)
			return Secret{}, ""
		}
		if val == "" {
			v.add(envPath, "environment variable %s is empty", env)
			return Secret{}, ""
		}
		return newSecret(val), envPath
	default:
		if !absClean(file) {
			v.add(filePath, msgAbsClean)
			return Secret{}, ""
		}
		data, err := os.ReadFile(file)
		if err != nil {
			v.add(filePath, "cannot read file %s", file)
			return Secret{}, ""
		}
		val := string(data)
		if s, ok := strings.CutSuffix(val, "\r\n"); ok {
			val = s
		} else {
			val = strings.TrimSuffix(val, "\n")
		}
		if val == "" {
			v.add(filePath, "file %s is empty", file)
			return Secret{}, ""
		}
		return newSecret(val), filePath
	}
}

func absClean(p string) bool {
	return filepath.IsAbs(p) && filepath.Clean(p) == p
}

// inside reports whether p equals dir or lies below it.
func inside(dir, p string) bool {
	rel, err := filepath.Rel(dir, p)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

// readableRegularFile reports whether p opens as a regular file, and its size.
func readableRegularFile(p string) (int64, bool) {
	f, err := os.Open(p)
	if err != nil {
		return 0, false
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return 0, false
	}
	return info.Size(), true
}

func hasClient(clients []Client, name string) bool {
	for _, c := range clients {
		if c.Name == name {
			return true
		}
	}
	return false
}

// origin checks one allowed_origins entry. Entries are compared byte for
// byte with the Origin header, so they must also be canonical: lowercase
// scheme and host, and no default port.
func (v *validator) origin(path, value string) {
	u, err := url.Parse(value)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || strings.HasSuffix(u.Host, ":") || u.User != nil ||
		u.Opaque != "" || (u.Path != "" || u.RawPath != "") || u.RawQuery != "" || u.ForceQuery ||
		u.Fragment != "" || u.RawFragment != "" || strings.HasSuffix(value, "#") {
		v.add(path, "must be an origin such as https://example.com")
		return
	}
	host := strings.ToLower(u.Host)
	if port := u.Port(); (u.Scheme == "https" && port == "443") || (u.Scheme == "http" && port == "80") {
		host = strings.TrimSuffix(host, ":"+port)
	}
	if value != u.Scheme+"://"+host {
		v.add(path, "must be lowercase without a default port")
	}
}

func hasBackslashOrControl(s string) bool {
	for _, r := range s {
		if r == '\\' || unicode.IsControl(r) {
			return true
		}
	}
	return false
}
