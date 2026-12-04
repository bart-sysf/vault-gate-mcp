# Vault Gate MCP

Vault Gate MCP is an MCP server that gives AI agents controlled access to an Obsidian vault stored as plain Markdown objects in S3-compatible object storage. It keeps a local mirror and search index of the vault, and lets each configured client read, search and (where allowed) write only the notes its permissions cover. It works with any S3-compatible backend and any MCP client.

> **Status: early development.** The server mirrors the vault to local disk and keeps a full-text index of it, and serves health endpoints. MCP tools arrive in milestone M3; see the [roadmap](docs/roadmap.md).

## Quick start

```sh
cp config.example.yaml config.yaml   # then edit endpoint, region, bucket and clients
cp .env.example .env                 # then fill in the credentials and token
docker compose up -d --build
curl http://127.0.0.1:8080/healthz
```

`/healthz` returns `{"status":"ok"}` and never depends on storage. `/readyz` returns `503 {"ready":false,"reason":"initial_sync_pending"}` until a first complete synchronization has succeeded, then `200 {"ready":true}`. That state is kept across restarts, so a restarted server is ready at once, even while storage is unreachable.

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

## Exclusions

Each object key under `storage.prefix` becomes a vault path (the key without the prefix, kept byte for byte with no Unicode normalization). These are never mirrored:

- keys that are empty or end in `/` (folder markers);
- paths with any segment starting with `.` (such as `.obsidian/`, `.trash/`, `.git/`);
- paths that don't end in `.md` (case-sensitive), including attachments;
- paths that match a `mirror.exclude` pattern.

Paths that are not valid UTF-8, contain `\` or control characters, have an empty segment or a segment longer than 255 bytes are skipped and logged as `invalid_path`. Notes larger than `mirror.max_note_size_bytes` are skipped as `too_large` without being downloaded, and notes whose content isn't valid UTF-8 as `invalid_utf8`. Each skipped key is logged once at warn level (`note skipped`) until it changes.

### Glob patterns

`mirror.exclude` and the client `permissions` lists use vault-relative glob patterns:

- Patterns are split on `/`. `*`, `?` and `[…]` match within one segment and never cross `/`.
- `**` as a whole segment matches zero or more segments. It can't be part of a longer segment (`a**` and `x/**y` are invalid).
- A pattern that matches a folder covers everything below it: `Templates` excludes `Templates/Daily.md`.
- Matching is case-sensitive and byte-exact.
- Patterns must not be empty, start or end with `/`, contain `\`, control characters, empty, `.` or `..` segments, or invalid bracket expressions.

| Pattern | Path | Match |
|---|---|---|
| `Templates` | `Templates/Daily.md` | yes |
| `Templates` | `Templates.md` | no |
| `Templates` | `templates/Daily.md` | no |
| `Templates/**` | `Templates/a/b.md` | yes |
| `*.md` | `a.md` | yes |
| `*.md` | `x/a.md` | no |
| `**/*.excalidraw.md` | `x/y/a.excalidraw.md` | yes |
| `Daily/2024-*` | `Daily/2024-archive/x.md` | yes |
| `Projects/**/Private` | `Projects/a/b/Private/x.md` | yes |
| `Projects/**/Private` | `Projects/PrivateNotes.md` | no |
| `[ab].md` | `b.md` | yes |
| `*` | `x/y.md` | yes |

## Synchronization

The server only reads from storage. At startup it indexes the existing mirror without contacting storage, then polls: immediately, and `mirror.poll_interval` after each poll ends. A poll lists every object under the prefix first. If the listing fails, nothing changes locally and the poll is retried on schedule; the mirror and index stay readable. New and changed notes (by ETag, `LastModified` or size) are downloaded with at most `mirror.download_concurrency` requests at a time and written atomically. Unchanged notes cost no download. A note that fails to download keeps its previous local copy.

Every poll logs `sync completed` (info) with its counts, or `sync failed` (warn) with the reason.

### Deletion guard

A note missing from a complete listing was deleted remotely and is removed locally. The deletion guard protects the mirror from a broken or wrong listing: a poll skips all its deletions when

- the listing is empty while the mirror has notes, or
- it would delete more than `mirror.deletion_guard_min_notes` notes **and** more than `mirror.deletion_guard_percentage` percent of the mirrored notes.

A tripped poll still applies its downloads, logs `deletion guard tripped` at error level, and retries on the next poll. With the defaults (20 %, floor 10), deleting 1 of 3 notes or 11 of 100 proceeds, and 11 of 50 trips the guard.

**Accepting a large intended deletion:** temporarily raise `mirror.deletion_guard_percentage` to `100` (or raise `mirror.deletion_guard_min_notes`), restart the server, wait for a poll to log `sync completed`, then restore the setting. This doesn't cover an empty listing, which always trips the guard. To empty a vault on purpose, stop the server, delete the contents of `mirror.directory`, run `rebuild-index` (the mirror then has no notes, so an empty listing is accepted), and start the server.

Notes that stop being eligible while still present remotely (a new `mirror.exclude` rule, too large, invalid content) are dropped from the mirror and the index. They don't count towards the guard.

### Recovery copies

Before a remotely deleted note is removed from the mirror, its last local copy is saved to `<history.directory>/removed/<poll start, UTC, YYYYMMDDTHHMMSSZ>/<vault path>`. Recovery copies are not pruned yet.

### Rebuilding the index

`vault-gate-mcp rebuild-index [--config <path>]` empties the index and rebuilds it from the mirror without contacting storage. Stop the server first: both hold a lock on `<index.database>.lock`, and a second process exits with `index is in use by another process`. With Compose:

```sh
docker compose stop vault-gate-mcp && docker compose run --rm vault-gate-mcp rebuild-index --config /config/config.yaml && docker compose start vault-gate-mcp
```

A missing or empty index is also rebuilt automatically at startup. Notes indexed from the mirror this way are verified against storage on the next poll.

## Commands

- `vault-gate-mcp --config <path>` runs the server. It stops gracefully on SIGINT or SIGTERM.
- `vault-gate-mcp rebuild-index [--config <path>]` rebuilds the index from the mirror (see [Rebuilding the index](#rebuilding-the-index)). It exits 0 on success, 1 on a runtime error (including a running server) and 2 on a configuration error.
- `vault-gate-mcp healthcheck [--url <url>]` exits 0 when the URL (default `http://127.0.0.1:8080/healthz`) answers 200 within 3 seconds. The container health check uses it.
- `vault-gate-mcp --version` prints the version.

## Development

Requires Go 1.27.4. `make test` runs the race-enabled tests, `make vet` and `make fmt` the static checks, `make build` builds `bin/vault-gate-mcp`, and `make image` builds the container image.

## Further reading

- [Compatibility notes](docs/compatibility.md): storage requirements and known backend, sync-plugin and client behavior.
- [Roadmap](docs/roadmap.md): milestones and their status.

## License

MIT. See [LICENSE](LICENSE).
