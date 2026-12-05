# Vault Gate MCP roadmap

This roadmap splits the project into milestones. Each milestone is planned separately, delivered as its own pull request, and leaves a server that builds, passes its tests and can be deployed.

The server is backend- and client-neutral: it targets any S3-compatible object storage and any MCP client. Specific products are compatibility targets, listed in [Compatibility targets](#compatibility-targets).

## Milestones

| # | Milestone | Outcome | Status |
|---|---|---|---|
| M0 | Compatibility research | Known storage and sync-plugin constraints, recorded before code depends on them | Done (in M1) |
| M1 | Skeleton | Configured container starts and reports healthy | Done |
| M2 | Mirror and index | Vault mirrored and searchable locally, without changing remote objects | Done |
| M3 | Read-only MCP server | An authenticated MCP client can list, read and search permitted notes | Done |
| M4 | Create-only writes | Clients create new notes and update proposals in permitted folders | Done |
| M5 | Guarded updates | Existing notes can be changed safely under an explicit write mode | Done |
| M6 | Obsidian metadata | Frontmatter, tags, links, backlinks, outlines and tasks are queryable | Done |
| M7 | Hardening and release | Definition of done met; ready to publish as open source | Done |

### M0 — Compatibility research

The research was done while planning M1 and delivered with it. Its findings (storage requirements, backend and sync-plugin behavior, and the design consequences for later milestones) are in [compatibility.md](compatibility.md).

### M1 — Skeleton

- Go module, `cmd/vault-gate-mcp`, and an `internal/` package per component.
- YAML configuration with environment-variable and secret-file references, validated at startup.
- Structured logging with `slog`, and graceful shutdown on SIGTERM.
- `GET /healthz` and `GET /readyz`.
- Multi-stage Dockerfile (non-root, static binary, read-only root filesystem) and an example `compose.yaml`.
- CI: formatting, `go vet`, race-enabled tests, and a check that the SQLite driver provides FTS5.

### M2 — Mirror and index

- S3 storage adapter limited to `ListObjectsV2`, `GetObject`, `HeadObject` and `PutObject`, with timeouts and bounded retries.
- Path validation and the global exclusions (`.obsidian/`, `.trash/`, `.git/`, hidden paths).
- Built-in exclusions and `mirror.exclude` glob semantics.
- Initial and periodic synchronization: paginated listing, change detection, atomic local replacement, deletion reconciliation with a deletion guard, and offline behaviour.
- SQLite in WAL mode with the `notes` table and FTS5 index; a full rebuild that never touches S3.
- Integration tests against an S3-compatible server running in Docker, alongside a mock storage adapter.

### M3 — Read-only MCP server

- Bearer-token authentication per configured client, with constant-time comparison; every request is bound to its client by its token (stateless Streamable HTTP).
- Permission engine: read, write and deny globs with documented segment-aware semantics and deny precedence, applied before pagination and to every indirect result.
- Streamable HTTP at `/mcp` with Origin validation, plus optional stdio.
- Read tools: `list_notes`, `list_folders`, `read_note`, `read_notes`, `search_notes`, `get_vault_status`, with stable error codes and correct tool annotations.
- Server instructions from an administrator-controlled file.
- Documented example configuration for connecting a generic MCP client.

This is the first milestone worth deploying.

### M4 — Create-only writes

- Content revisions (`sha256:` of the exact content) on every read.
- `create_only` write mode: server-generated, collision-resistant filenames and an existence check before upload, documented as non-atomic unless the backend supports conditional creates.
- `create_note` and `propose_note_update`.
- `create_note` with an exact `path`: creates that note only if nothing exists there, otherwise `ALREADY_EXISTS`; needs read and write permission on the path.
- Conditional-write capability probe (`storage.conditional_writes: auto`), see compatibility notes.
- Operation journal with reconciliation after ambiguous failures and the `OUTCOME_UNCERTAIN` error.

### M5 — Guarded updates

- `append_note`, `edit_note` and `replace_note`, each requiring the expected revision.
- `guarded` mode as an explicit opt-in; `conditional` mode that fails closed when the backend lacks the required conditional write.
- Pre-mutation backups with retention, conflict recovery copies, crash recovery from `pending/`, and an administrator-only history inspection mechanism.
- Clear documentation of the remaining race window with external writers.

### M6 — Obsidian metadata

- Frontmatter, aliases, tags, headings, wikilinks, Markdown links and tasks, ignoring fenced code blocks, inline code and `%%` comments.
- Link resolution that keeps ambiguous links ambiguous and treats unreadable notes as nonexistent.
- `get_note_metadata`, `get_note_outline`, `get_backlinks`, `get_outgoing_links`, `list_tags`, `list_tasks`, and a tag filter on `search_notes`, all permission-filtered.
- Migration `0004`; the first start after the upgrade re-extracts metadata from the mirror.

### M7 — Hardening and release

- Fault-injection and concurrency tests (write failures, timeouts, crashes).
- External-writer integration tests in CI and a manual sync-plugin checklist ([acceptance.md](acceptance.md)).
- Resource limits, a security review ([security.md](security.md)) and `govulncheck` in CI. Images are published for `linux/amd64` only.
- Complete user documentation: configuration reference, permission semantics, recovery procedure, compatibility notes and known limitations.
- Licence, contribution guide and release process for publishing as open source.

## Compatibility targets

The first deployment uses these; they are tested against, not required:

- Storage: Garage (self-hosted, S3-compatible).
- Sync plugin: Bring Your Own Cloud for Obsidian.
- MCP client: Hermes Agent.

Other S3-compatible backends, S3 sync plugins and MCP clients are expected to work. Limitations found for any of them belong in the compatibility notes.
