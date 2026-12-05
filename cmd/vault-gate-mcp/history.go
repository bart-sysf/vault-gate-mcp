package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"

	"github.com/bart-sysf/vault-gate-mcp/internal/history"
)

// historyCmd prints the backup, pending and conflict sidecars under
// history.directory as JSON lines on stdout. It reads only that directory
// and takes no lock, so it works while the server runs. It never prints note
// content. Exit codes: 0 done (also with skipped sidecars), 1 read failure,
// 2 usage or configuration error.
func historyCmd(args []string, env func(string) (string, bool), stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("vault-gate-mcp history", flag.ContinueOnError)
	fs.SetOutput(stderr)
	configPath := fs.String("config", defaultConfig, "path to the YAML configuration file")
	notePath := fs.String("path", "", "only entries of this vault path")
	opID := fs.String("operation", "", "only entries of this operation id")
	fs.Usage = func() {
		fmt.Fprintf(stderr, "Usage:\n  vault-gate-mcp history [--config <path>] [--path <note>] [--operation <id>]\n\nFlags:\n")
		fs.PrintDefaults()
	}
	if code, ok := parseFlags(fs, args, stderr); !ok {
		return code
	}
	cfg, log, code := loadConfig(*configPath, env, stderr)
	if cfg == nil {
		return code
	}
	recs, problems, err := history.List(cfg.History.Directory)
	for _, p := range problems {
		fmt.Fprintf(stderr, "history: skipping %v\n", p)
	}
	if err != nil {
		log.Error("history failed", "error", err.Error())
		return 1
	}
	for _, r := range recs {
		if (*notePath != "" && r.Path != *notePath) || (*opID != "" && r.OperationID != *opID) {
			continue
		}
		b, err := json.Marshal(r)
		if err != nil {
			log.Error("history failed", "error", err.Error())
			return 1
		}
		if _, err := fmt.Fprintf(stdout, "%s\n", b); err != nil {
			return 1
		}
	}
	return 0
}
