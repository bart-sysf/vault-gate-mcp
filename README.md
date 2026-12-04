# Vault Gate MCP

Vault Gate MCP is an MCP server that gives AI agents controlled access to an Obsidian vault stored as plain Markdown objects in S3-compatible object storage. It keeps a local mirror and search index of the vault, and lets each configured client read, search and (where allowed) write only the notes its permissions cover. It works with any S3-compatible backend and any MCP client.

> **Status: early development.** The server currently loads and validates its configuration, opens its index and serves health endpoints only. MCP tools arrive in milestone M3; see the [roadmap](docs/roadmap.md).

## Quick start

```sh
cp config.example.yaml config.yaml   # then edit endpoint, region, bucket and clients
cp .env.example .env                 # then fill in the credentials and token
docker compose up -d --build
curl http://127.0.0.1:8080/healthz
```

`/healthz` returns `{"status":"ok"}`. `/readyz` returns `503` until the initial synchronization exists (milestone M2).

Generate a client token with `openssl rand -hex 32`.

## Configuration

The server reads a YAML file (`--config`, default `/config/config.yaml`). Unknown keys are rejected, and every problem is reported at once on stderr with exit code 2. Durations use Go syntax (`30s`, `5m`, `24h`). Secrets are read from exactly one of an environment variable (`*_env`) or a file (`*_file`, absolute path, one trailing newline stripped); their values are never logged. [`config.example.yaml`](config.example.yaml) shows every key.

| Key | Type | Default | Rule |
|---|---|---|---|
| `server.listen` | string | `0.0.0.0:8080` | `host:port`, port 1–65535 |
| `server.transport` | string | `streamable-http` | `streamable-http` or `stdio` |
| `server.instructions_file` | string | empty | if set: absolute path to a readable file |
| `storage.type` | string | `s3` | must be `s3` |
| `storage.endpoint` | string | — | required; `http` or `https` URL with a host, no user info or query |
| `storage.region` | string | — | required |
| `storage.bucket` | string | — | required; 3–63 characters of `a-z`, `0-9`, `.` and `-`, starting and ending with a letter or digit |
| `storage.prefix` | string | empty | if set: ends with `/`, doesn't start with `/`, no `\`, control characters, empty, `.` or `..` segments |
| `storage.path_style` | bool | `false` | path-style requests |
| `storage.tls_insecure_skip_verify` | bool | `false` | logs a warning when `true` |
| `storage.access_key_env` / `_file` | string | — | exactly one required |
| `storage.secret_key_env` / `_file` | string | — | exactly one required |
| `storage.request_timeout` | duration | `30s` | 1s–5m |
| `storage.max_retries` | int | `3` | 0–10 |
| `storage.conditional_writes` | string | `auto` | `auto`, `none`, `create` or `full` (used from M4) |
| `mirror.directory` | string | `/data/mirror` | absolute, clean path |
| `mirror.poll_interval` | duration | `30s` | 5s–24h |
| `mirror.download_concurrency` | int | `4` | 1–32 |
| `mirror.max_note_size_bytes` | int | `2097152` | 1–67108864 |
| `mirror.deletion_guard_percentage` | int | `20` | 1–100 |
| `mirror.deletion_guard_min_notes` | int | `10` | 0–1000000 |
| `mirror.exclude` | list of strings | empty | valid glob patterns (see [Exclusions](#exclusions)) |
| `index.database` | string | `/data/index.db` | absolute, clean path ending in `.db`, not inside `mirror.directory` |
| `history.directory` | string | `/data/history` | absolute, clean path, not inside `mirror.directory` |
| `history.retention_days` | int | `90` | 1–3650 |
| `history.minimum_revisions` | int | `10` | 1–1000 |
| `clients` | list | — | at least one; names unique |
| `clients[].name` | string | — | `a-z`, `0-9`, `_` and `-`, starting with a letter or digit, at most 63 characters |
| `clients[].token_env` / `token_file` | string | — | exactly one required; token at least 32 bytes |
| `clients[].permissions.read` / `write` / `deny` | list of strings | empty | patterns as for `mirror.exclude` |
| `clients[].permissions.write_mode` | string | `read_only` | `read_only`, `create_only`, `guarded` or `conditional` |
| `clients[].permissions.tools` | list of strings | empty (all tools) | lowercase tool names |
| `logging.level` | string | `info` | `debug`, `info`, `warn` or `error` |
| `logging.format` | string | `json` | `json` or `text` |

## Commands

- `vault-gate-mcp --config <path>` runs the server. It stops gracefully on SIGINT or SIGTERM.
- `vault-gate-mcp healthcheck [--url <url>]` exits 0 when the URL (default `http://127.0.0.1:8080/healthz`) answers 200 within 3 seconds. The container health check uses it.
- `vault-gate-mcp --version` prints the version.

## Development

Requires Go 1.27.4. `make test` runs the race-enabled tests, `make vet` and `make fmt` the static checks, `make build` builds `bin/vault-gate-mcp`, and `make image` builds the container image.

## Further reading

- [Compatibility notes](docs/compatibility.md): storage requirements and known backend, sync-plugin and client behavior.
- [Roadmap](docs/roadmap.md): milestones and their status.

## License

MIT. See [LICENSE](LICENSE).
