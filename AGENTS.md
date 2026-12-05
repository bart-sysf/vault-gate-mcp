# Vault Gate MCP

Vault Gate MCP (`vault-gate-mcp`) is an MCP server that gives AI agents controlled access to an Obsidian vault stored as plain Markdown objects in S3-compatible object storage.

## Scope and audience

- The project is meant to be open-sourced and usable by anyone who keeps an Obsidian vault in S3. Keep code, configuration, docs and examples generic: any S3-compatible backend, any MCP client.
- Specific backends, sync plugins and agents (listed in `docs/compatibility.md`) are compatibility targets we test against, not assumptions. Name them only in compatibility notes, test setups and example configurations, never in core types, defaults or error messages.
- Discover backend capabilities (such as conditional writes) or make them configurable; never hard-code them for one vendor.

## Roadmap

- `docs/roadmap.md` is the plan: milestones M0–M7, each delivered as its own pull request. Keep its status column current as milestones are planned and delivered.

## Development

- Go 1.27.4 (see `go.mod`). Before committing, run `gofmt -l .` (no output), `go vet ./...` and `go test -race ./...`; CI runs the same checks and builds the container image.
- Logs go to stderr only, through `log/slog`. stdout is reserved for the stdio transport; the only stdout output is `--version` and the `history` command.
- Never log secrets or include them in errors. Resolved secrets live in `config.Secret`, which never prints its value.
- A new config key goes in `config.example.yaml` and the README configuration table in the same change.
- Permission checks fail closed: deny patterns also match folded (case and NFC); never make read or write matching looser. Update `docs/security.md` when authentication, permissions or limits change.
