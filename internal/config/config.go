// Package config loads and validates the Vault Gate MCP configuration file.
package config

import (
	"errors"
	"fmt"
	"net/netip"
	"os"
	"strings"
	"time"

	"go.yaml.in/yaml/v4"
)

// Config is the complete server configuration.
//
// Resolved secrets are held in Secret values, which never print their
// contents. Config deliberately has no String or MarshalJSON method.
type Config struct {
	Server  Server   `yaml:"server"`
	Storage Storage  `yaml:"storage"`
	Mirror  Mirror   `yaml:"mirror"`
	Index   Index    `yaml:"index"`
	History History  `yaml:"history"`
	Clients []Client `yaml:"clients"`
	Logging Logging  `yaml:"logging"`
}

// Server configures the listener and transport.
type Server struct {
	Listen           string   `yaml:"listen"`
	Transport        string   `yaml:"transport"`
	InstructionsFile string   `yaml:"instructions_file"`
	AllowedOrigins   []string `yaml:"allowed_origins"`
	TrustedProxies   []string `yaml:"trusted_proxies"`
	StdioClient      string   `yaml:"stdio_client"`

	// TrustedProxyPrefixes is TrustedProxies parsed during validation.
	TrustedProxyPrefixes []netip.Prefix `yaml:"-" json:"-"`
}

// Storage configures the S3-compatible object storage.
type Storage struct {
	Type                  string `yaml:"type"`
	Endpoint              string `yaml:"endpoint"`
	Region                string `yaml:"region"`
	Bucket                string `yaml:"bucket"`
	Prefix                string `yaml:"prefix"`
	PathStyle             bool   `yaml:"path_style"`
	TLSInsecureSkipVerify bool   `yaml:"tls_insecure_skip_verify"`
	AccessKeyEnv          string `yaml:"access_key_env"`
	AccessKeyFile         string `yaml:"access_key_file"`
	SecretKeyEnv          string `yaml:"secret_key_env"`
	SecretKeyFile         string `yaml:"secret_key_file"`
	RequestTimeout        string `yaml:"request_timeout"`
	MaxRetries            int    `yaml:"max_retries"`
	ConditionalWrites     string `yaml:"conditional_writes"`

	// RequestTimeoutDuration is RequestTimeout parsed during validation.
	RequestTimeoutDuration time.Duration `yaml:"-" json:"-"`
	// AccessKey and SecretKey are resolved during validation.
	AccessKey Secret `yaml:"-" json:"-"`
	SecretKey Secret `yaml:"-" json:"-"`
}

// Mirror configures the local copy of the vault.
type Mirror struct {
	Directory               string   `yaml:"directory"`
	PollInterval            string   `yaml:"poll_interval"`
	DownloadConcurrency     int      `yaml:"download_concurrency"`
	MaxNoteSizeBytes        int      `yaml:"max_note_size_bytes"`
	DeletionGuardPercentage int      `yaml:"deletion_guard_percentage"`
	DeletionGuardMinNotes   int      `yaml:"deletion_guard_min_notes"`
	Exclude                 []string `yaml:"exclude"`

	// PollIntervalDuration is PollInterval parsed during validation.
	PollIntervalDuration time.Duration `yaml:"-" json:"-"`
}

// Index configures the SQLite search index.
type Index struct {
	Database string `yaml:"database"`
}

// History configures local revision history.
type History struct {
	Directory          string `yaml:"directory"`
	RetentionDays      int    `yaml:"retention_days"`
	MinimumRevisions   int    `yaml:"minimum_revisions"`
	MaxBackupSizeBytes int    `yaml:"max_backup_size_bytes"`
}

// Client is one MCP client allowed to connect.
type Client struct {
	Name        string      `yaml:"name"`
	TokenEnv    string      `yaml:"token_env"`
	TokenFile   string      `yaml:"token_file"`
	Permissions Permissions `yaml:"permissions"`

	// Token is resolved during validation.
	Token Secret `yaml:"-" json:"-"`
}

// Permissions describes what a client may do.
type Permissions struct {
	Read      []string `yaml:"read"`
	Write     []string `yaml:"write"`
	Deny      []string `yaml:"deny"`
	WriteMode string   `yaml:"write_mode"`
	Tools     []string `yaml:"tools"`
}

// Logging configures the structured logger.
type Logging struct {
	Level  string `yaml:"level"`
	Format string `yaml:"format"`
}

// Secret holds a resolved secret. Formatting it with fmt or slog never
// reveals the value; call Value to use it.
type Secret struct {
	v *string
}

func newSecret(v string) Secret { return Secret{v: &v} }

// Value returns the secret value, or "" when unset.
func (s Secret) Value() string {
	if s.v == nil {
		return ""
	}
	return *s.v
}

// String implements fmt.Stringer without revealing the value.
func (s Secret) String() string { return "[redacted]" }

// GoString implements fmt.GoStringer without revealing the value.
func (s Secret) GoString() string { return "[redacted]" }

// MarshalText keeps encoders from revealing the value.
func (s Secret) MarshalText() ([]byte, error) { return []byte("[redacted]"), nil }

// Defaults returns a Config pre-filled with every default value.
func Defaults() *Config {
	return &Config{
		Server: Server{
			Listen:    "0.0.0.0:8080",
			Transport: "streamable-http",
		},
		Storage: Storage{
			Type:              "s3",
			RequestTimeout:    "30s",
			MaxRetries:        3,
			ConditionalWrites: "auto",
		},
		Mirror: Mirror{
			Directory:               "/data/mirror",
			PollInterval:            "30s",
			DownloadConcurrency:     4,
			MaxNoteSizeBytes:        2097152,
			DeletionGuardPercentage: 20,
			DeletionGuardMinNotes:   10,
		},
		Index: Index{Database: "/data/index.db"},
		History: History{
			Directory:          "/data/history",
			RetentionDays:      90,
			MinimumRevisions:   10,
			MaxBackupSizeBytes: 1 << 30,
		},
		Logging: Logging{Level: "info", Format: "json"},
	}
}

// Problem is one configuration error. Path is empty for errors that are not
// tied to a single key, such as YAML syntax errors.
type Problem struct {
	Path    string
	Message string
}

// ValidationError lists every problem found while loading a configuration.
type ValidationError struct {
	Problems []Problem
}

// Lines returns one "config: <path>: <message>" line per problem.
func (e *ValidationError) Lines() []string {
	lines := make([]string, 0, len(e.Problems))
	for _, p := range e.Problems {
		if p.Path == "" {
			lines = append(lines, "config: "+p.Message)
			continue
		}
		lines = append(lines, "config: "+p.Path+": "+p.Message)
	}
	return lines
}

func (e *ValidationError) Error() string { return strings.Join(e.Lines(), "\n") }

// Load reads the YAML file at path, applies defaults, resolves secrets through
// lookupEnv and secret files, and validates the result. Any failure is
// returned as a *ValidationError.
func Load(path string, lookupEnv func(string) (string, bool)) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, &ValidationError{Problems: []Problem{{Message: fmt.Sprintf("cannot read file %s", path)}}}
	}
	return Parse(data, lookupEnv)
}

// Parse is Load for YAML already in memory.
func Parse(data []byte, lookupEnv func(string) (string, bool)) (*Config, error) {
	cfg := Defaults()
	if err := yaml.Load(data, cfg, yaml.WithKnownFields()); err != nil {
		return nil, &ValidationError{Problems: yamlProblems(err)}
	}
	for i := range cfg.Clients {
		if cfg.Clients[i].Permissions.WriteMode == "" {
			cfg.Clients[i].Permissions.WriteMode = "read_only"
		}
	}
	if problems := validate(cfg, lookupEnv); len(problems) > 0 {
		return nil, &ValidationError{Problems: problems}
	}
	return cfg, nil
}

// yamlProblems turns a YAML error into one problem per decoding error.
func yamlProblems(err error) []Problem {
	var loadErrs *yaml.LoadErrors
	if errors.As(err, &loadErrs) && len(loadErrs.Errors) > 0 {
		problems := make([]Problem, 0, len(loadErrs.Errors))
		for _, e := range loadErrs.Errors {
			msg := e.Message
			if e.Mark.Line > 0 {
				msg = fmt.Sprintf("yaml: line %d: %s", e.Mark.Line, e.Message)
			}
			problems = append(problems, Problem{Message: msg})
		}
		return problems
	}
	var problems []Problem
	for _, line := range strings.Split(err.Error(), "\n") {
		if line = strings.TrimSpace(line); line != "" {
			problems = append(problems, Problem{Message: line})
		}
	}
	return problems
}
