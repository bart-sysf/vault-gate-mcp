// Command vault-gate-mcp runs the Vault Gate MCP server.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/bart-sysf/vault-gate-mcp/internal/app"
	"github.com/bart-sysf/vault-gate-mcp/internal/config"
	"github.com/bart-sysf/vault-gate-mcp/internal/lock"
	"github.com/bart-sysf/vault-gate-mcp/internal/logging"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

const (
	defaultConfig         = "/config/config.yaml"
	defaultHealthcheckURL = "http://127.0.0.1:8080/healthz"
	healthcheckTimeout    = 3 * time.Second
)

func main() {
	os.Exit(run(os.Args[1:], os.LookupEnv, os.Stdout, os.Stderr))
}

// run executes the command and returns its exit code: 0 on success, 1 on a
// runtime failure, 2 on a usage or configuration error. stdout is used only
// by --version and the history command; everything else goes to stderr.
func run(args []string, env func(string) (string, bool), stdout, stderr io.Writer) int {
	if len(args) > 0 {
		switch args[0] {
		case "healthcheck":
			return healthcheck(args[1:], stderr)
		case "rebuild-index":
			return rebuildIndex(args[1:], env, stderr)
		case "history":
			return historyCmd(args[1:], env, stdout, stderr)
		}
	}

	fs := flag.NewFlagSet("vault-gate-mcp", flag.ContinueOnError)
	fs.SetOutput(stderr)
	configPath := fs.String("config", defaultConfig, "path to the YAML configuration file")
	showVersion := fs.Bool("version", false, "print the version and exit")
	fs.Usage = func() {
		fmt.Fprintf(stderr, "Usage:\n  vault-gate-mcp [--config <path>]\n  vault-gate-mcp --version\n  vault-gate-mcp healthcheck [--url <url>]\n  vault-gate-mcp rebuild-index [--config <path>]\n  vault-gate-mcp history [--config <path>] [--path <note>] [--operation <id>]\n\nFlags:\n")
		fs.PrintDefaults()
	}
	if code, ok := parseFlags(fs, args, stderr); !ok {
		return code
	}
	if *showVersion {
		fmt.Fprintln(stdout, version)
		return 0
	}

	cfg, log, code := loadConfig(*configPath, env, stderr)
	if cfg == nil {
		return code
	}
	log.Info("starting",
		"version", version,
		"listen", cfg.Server.Listen,
		"transport", cfg.Server.Transport,
		"endpoint", cfg.Storage.Endpoint,
		"bucket", cfg.Storage.Bucket,
		"clients", len(cfg.Clients),
	)
	if cfg.Storage.TLSInsecureSkipVerify {
		log.Warn("TLS certificate verification disabled for storage endpoint")
	}

	if err := app.EnsureDirs(cfg); err != nil {
		log.Error("startup failed", "error", err)
		return 1
	}
	a, err := app.New(cfg, log, version)
	if err != nil {
		log.Error("startup failed", "error", err)
		return 1
	}
	ln, err := net.Listen("tcp", cfg.Server.Listen)
	if err != nil {
		log.Error("startup failed", "error", err)
		_ = a.Close()
		return 1
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	serveErr := a.Serve(ctx, ln)
	closeErr := a.Close()
	if serveErr != nil {
		if !errors.Is(serveErr, app.ErrShutdownTimeout) {
			log.Error("server failed", "error", serveErr)
		}
		return 1
	}
	if closeErr != nil {
		log.Error("closing index failed", "error", closeErr)
		return 1
	}
	log.Info("stopped")
	return 0
}

// loadConfig loads and validates the configuration and builds the logger.
// On failure it reports the problems on stderr and returns exit code 2.
func loadConfig(path string, env func(string) (string, bool), stderr io.Writer) (*config.Config, *slog.Logger, int) {
	cfg, err := config.Load(path, env)
	if err != nil {
		var ve *config.ValidationError
		if errors.As(err, &ve) {
			for _, line := range ve.Lines() {
				fmt.Fprintln(stderr, line)
			}
		} else {
			fmt.Fprintf(stderr, "config: %v\n", err)
		}
		return nil, nil, 2
	}
	log, err := logging.New(stderr, cfg.Logging.Level, cfg.Logging.Format)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return nil, nil, 2
	}
	return cfg, log, 0
}

// rebuildIndex empties the index and rebuilds it from the mirror. It never
// contacts storage. Exit codes: 0 done, 1 runtime failure (including a held
// lock), 2 usage or configuration error.
func rebuildIndex(args []string, env func(string) (string, bool), stderr io.Writer) int {
	fs := flag.NewFlagSet("vault-gate-mcp rebuild-index", flag.ContinueOnError)
	fs.SetOutput(stderr)
	configPath := fs.String("config", defaultConfig, "path to the YAML configuration file")
	fs.Usage = func() {
		fmt.Fprintf(stderr, "Usage:\n  vault-gate-mcp rebuild-index [--config <path>]\n\nFlags:\n")
		fs.PrintDefaults()
	}
	if code, ok := parseFlags(fs, args, stderr); !ok {
		return code
	}
	cfg, log, code := loadConfig(*configPath, env, stderr)
	if cfg == nil {
		return code
	}
	if err := app.EnsureDirs(cfg); err != nil {
		log.Error("rebuild failed", "error", err)
		return 1
	}
	if _, err := app.RebuildIndex(context.Background(), cfg, log); err != nil {
		if errors.Is(err, lock.ErrLocked) {
			log.Error("index is in use by another process")
			return 1
		}
		log.Error("rebuild failed", "error", err)
		return 1
	}
	return 0
}

// parseFlags parses args and rejects positional arguments. It returns false
// with the exit code when the command should stop: 0 for -h, 2 otherwise.
func parseFlags(fs *flag.FlagSet, args []string, stderr io.Writer) (int, bool) {
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0, false
		}
		return 2, false
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "unexpected argument %q\n", fs.Arg(0))
		fs.Usage()
		return 2, false
	}
	return 0, true
}

// healthcheck exits 0 when url answers 200 within the timeout, 1 otherwise.
// It does not read the configuration file.
func healthcheck(args []string, stderr io.Writer) int {
	fs := flag.NewFlagSet("vault-gate-mcp healthcheck", flag.ContinueOnError)
	fs.SetOutput(stderr)
	url := fs.String("url", defaultHealthcheckURL, "health endpoint to check")
	if code, ok := parseFlags(fs, args, stderr); !ok {
		return code
	}
	client := &http.Client{Timeout: healthcheckTimeout}
	resp, err := client.Get(*url)
	if err != nil {
		fmt.Fprintf(stderr, "healthcheck: %v\n", err)
		return 1
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		fmt.Fprintf(stderr, "healthcheck: status %d\n", resp.StatusCode)
		return 1
	}
	return 0
}
