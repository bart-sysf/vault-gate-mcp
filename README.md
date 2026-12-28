# Vault Gate MCP

Vault Gate MCP is an MCP server that gives AI agents controlled access to an Obsidian vault stored as plain Markdown objects in S3-compatible object storage. It keeps a local mirror and search index of the vault, and lets each configured client read, search and (where allowed) write only the notes its permissions cover. It works with any S3-compatible backend and any MCP client.

> **Status:** feature-complete for its first public release (milestones M0–M7 in the [roadmap](docs/roadmap.md)). Read [Known limitations](#known-limitations) before relying on it.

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
| `server.instructions_file` | string | empty | if set: absolute path to a readable file of at most 65536 bytes, sent to MCP clients as server instructions |
| `server.allowed_origins` | list of strings | empty | origins such as `https://app.example.com`: `http` or `https`, lowercase, no default port, path, query or fragment |
| `server.trusted_proxies` | list of strings | empty | IP addresses or CIDR ranges of reverse proxies. Only for the log: `authentication failed` then logs the client address from `X-Forwarded-For` (see [Limits](#limits)) |
| `server.stdio_client` | string | empty | with `transport: stdio`: required, names a configured client; must be empty with `streamable-http` |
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
| `storage.conditional_writes` | string | `auto` | `auto`, `none`, `create` or `full`: the backend's conditional-write support. `auto` probes it at startup when a client can write (see [Writes](#writes)); a declared value is used as is. Updates use it too: `guarded` sends `If-Match` with `full`, and `conditional` needs `full` |
| `mirror.directory` | string | `/data/mirror` | absolute, clean path |
| `mirror.poll_interval` | duration | `30s` | 5s–24h |
| `mirror.download_concurrency` | int | `4` | 1–32 |
| `mirror.max_note_size_bytes` | int | `2097152` | 1–67108864 |
| `mirror.deletion_guard_percentage` | int | `20` | 1–100 |
| `mirror.deletion_guard_min_notes` | int | `10` | 0–1000000 |
| `mirror.exclude` | list of strings | empty | valid glob patterns (see [Exclusions](#exclusions)) |
| `index.database` | string | `/data/index.db` | absolute, clean path ending in `.db`, not inside `mirror.directory` |
| `history.directory` | string | `/data/history` | absolute, clean path, not inside `mirror.directory` |
| `history.retention_days` | int | `90` | 1–3650; update backups older than this are pruned after each poll, and resolved journal entries are deleted (see [History](#history)) |
| `history.minimum_revisions` | int | `10` | 1–1000; the newest backups of each note that pruning always keeps |
| `history.max_backup_size_bytes` | int | `1073741824` | 1048576–1099511627776; the most the backups of updates take together. When one doesn't fit, updates are refused (see [History](#history)) |
| `clients` | list | — | at least one; names unique |
| `clients[].name` | string | — | `a-z`, `0-9`, `_` and `-`, starting with a letter or digit, at most 63 characters |
| `clients[].token_env` / `token_file` | string | — | exactly one required; token at least 32 bytes; no two clients may share a token |
| `clients[].permissions.read` / `write` / `deny` | list of strings | empty | patterns as for `mirror.exclude`; `write` names where the client may create and, with an update mode, change notes |
| `clients[].permissions.write_mode` | string | `read_only` | `read_only`, `create_only`, `guarded` or `conditional`; any mode but `read_only`, together with `write` patterns, gives the client the write tools. `create_only` only creates notes. `guarded` adds the update tools on any backend. `conditional` adds them only for storage with full conditional writes: a declared `none` or `create` is a configuration error, and with `auto` the update tools return `STORAGE_UNAVAILABLE` until the probe has run and `UNSUPPORTED_WRITE_MODE` if it doesn't find `full` (see [Writes](#writes)) |
| `clients[].permissions.tools` | list of strings | empty (all tools) | known tool names (see [Tools](#tools)); names of tools from later milestones are accepted and have no effect yet |
| `logging.level` | string | `info` | `debug`, `info`, `warn` or `error` |
| `logging.format` | string | `json` | `json` or `text` |

## Connecting an MCP client

With `transport: streamable-http` (the default) the MCP endpoint is `http://<host>:8080/mcp` (Streamable HTTP). Every request needs the client's token in an `Authorization: Bearer <token>` header; the token alone decides which client, and so which permissions, apply. A missing or wrong token gets `401`. The server is stateless: it issues no `Mcp-Session-Id`, and `GET` and `DELETE` on `/mcp` return `405`. Request bodies are limited to 1 MiB and hold one message each, not a JSON list.

List the tools with `curl`:

```sh
curl -s http://127.0.0.1:8080/mcp \
  -H "Authorization: Bearer $TOKEN" \
  -H 'Content-Type: application/json' \
  -H 'Accept: application/json, text/event-stream' \
  -d '{"jsonrpc":"2.0","id":1,"method":"tools/list"}'
```

Browser-based clients send an `Origin` header. A request whose `Origin` isn't exactly one of `server.allowed_origins` gets `403 forbidden origin`; requests without `Origin` are allowed. The server also refuses requests that arrive on a loopback address with a non-loopback `Host` header (DNS-rebinding protection). A reverse proxy on the same host that forwards to `127.0.0.1` while passing the public `Host` therefore gets `403`: forward to a non-loopback address instead, or rewrite `Host`. Published container ports are not affected.

With `transport: stdio` the server speaks MCP on stdin and stdout for the client named in `server.stdio_client`, whose permissions apply. `/mcp` isn't served; the health endpoints still are, on `server.listen`. When stdin closes, the server shuts down and exits 0. stdout carries only MCP messages; logs go to stderr.

## Permissions

A client may read a note when its path matches at least one `permissions.read` pattern and no `permissions.deny` pattern (patterns as in [Glob patterns](#glob-patterns), so a folder pattern covers everything below it). An empty `read` list allows nothing. Paths excluded from the mirror can't be granted. Every listing, count and search result is filtered note by note before paging and limits, so a client never sees, or loses a result slot to, a note it can't read.

With `read: ["**"]` and `deny: ["Private", "Templates/**"]`:

| Path | Readable |
|---|---|
| `Inbox/a.md` | yes |
| `Private/x.md`, `Private/sub/y.md` | no |
| `Templates/t.md` | no |
| `PrivateNotes.md`, `InboxBackup/b.md` | yes |

With `read: ["Inbox/**"]`, `InboxBackup/b.md` is not readable.

Deny patterns fail closed: besides the exact match, they also match case-insensitively and after Unicode NFC normalization of both the pattern and the path, so a note uploaded in another case or in decomposed (NFD) form, as macOS does, can't slip past them. `read` and `write` patterns match exactly, so folding can only remove access, never grant it. With `read: ["**"]` and `deny: ["Private", "Privé"]`:

| Path | Readable |
|---|---|
| `private/x.md`, `PRIVATE/sub/y.md` | no |
| `Privé/x.md` in NFD form, `privé/x.md` | no |
| `PrivateNotes.md` | yes |

With `read: ["Inbox"]`, `inbox/a.md` is not readable.

`permissions.tools` limits the tools a client sees: empty grants every tool, otherwise exactly the named ones. A tool that isn't granted is absent from `tools/list` and can't be called.

A client gets the write tools (`create_note`, `propose_note_update`) when its `write_mode` is not `read_only` and its `write` list is non-empty; `tools` can still narrow them. It may create a note where the path matches a `write` pattern and no `deny` pattern. `create_note` with an exact `path` also needs read permission on that path, so `ALREADY_EXISTS` never reveals a note the client can't read. See [Writes](#writes).

A client with `write_mode` `guarded` or `conditional` and a non-empty `write` list also gets the update tools (`append_note`, `edit_note`, `replace_note`), again narrowed by `tools`. An update needs both read and write permission on the note.

## Tools

The read tools, including the [Obsidian metadata](#obsidian-metadata) tools, are read-only (`readOnlyHint: true`, `idempotentHint: true`, `destructiveHint: false`, `openWorldHint: false`). The write tools, registered only for clients that may write (see [Permissions](#permissions)), create new notes and never change existing ones (`readOnlyHint: false`, `idempotentHint: false`, `destructiveHint: false`, `openWorldHint: false`). The update tools change existing notes and are registered only for the `guarded` and `conditional` write modes (`readOnlyHint: false`, `idempotentHint: false`, `openWorldHint: false`; `destructiveHint` is `false` for `append_note` and `true` for `edit_note` and `replace_note`). Until the first synchronization completes, every tool except `get_vault_status` returns `INITIAL_SYNC_PENDING`. Outputs that carry `stale: true` come from a mirror that may be out of date: storage was unreachable at the last poll, or no poll has succeeded within three poll intervals.

| Tool | Inputs | Returns |
|---|---|---|
| `list_notes` | `folder` (default the whole vault), `recursive` (default `true`), `cursor`, `limit` (1–1000, default 100) | `notes` (`path`, `title`, `revision`, `size_bytes`, `last_modified`) in path order, `next_cursor` when more follow, `stale` |
| `list_folders` | `parent` (default the root), `recursive` (default `false`) | `folders` (`path`, `note_count` of readable notes below it), at most 1000, `truncated` |
| `read_note` | `path` | `path`, `title`, `content`, `revision` (`sha256:` of the content), `size_bytes`, `last_modified`, `stale` |
| `read_notes` | `paths` (1–20 distinct) | `notes`: per path, in input order, a `note` or an `error` (`code`, `message`); at most 4 MiB of content in total, later notes get `CONTENT_TOO_LARGE`; `stale` |
| `search_notes` | `query` (see [Search syntax](#search-syntax)), `folder`, `in` (`all` or `title`, default `all`), `tags` (0–10; only notes with every tag or a tag nested below it), `limit` (1–50, default 10) | `results` (`path`, `title`, `snippet` with matches in `[`…`]`, `revision`) best match first, `stale`; with `tags` and an empty `query`, the tagged notes in path order with an empty `snippet` |
| `get_note_metadata` | `path` | `path`, `title`, `revision`, `frontmatter` (a JSON object, `{}` when none), `frontmatter_error` (only when the frontmatter can't be used), `aliases`, `tags`, `stale` |
| `get_note_outline` | `path` | `headings` (`level`, `text`, `line`) in document order, at most 1000, `truncated`, `stale` |
| `get_outgoing_links` | `path` | `links` (`raw`, `kind` `wikilink` or `markdown`, `embed`, `target`, `subpath`, `display`, `line`, `status` `resolved`, `unresolved` or `ambiguous`, plus `path` when resolved or `candidates` when ambiguous) in document order, at most 1000, `truncated`, `stale` |
| `get_backlinks` | `path` | `backlinks` (`source_path`, `source_title`, `line`, `raw`, `kind`, `embed`, `ambiguous`): the links in notes you can read that resolve to this note, also when they are ambiguous, ordered by source path and position, at most 1000, `truncated`, `stale` |
| `list_tags` | `prefix` (optional; only that tag and its nested tags) | `tags` (`tag`, `note_count` of readable notes) in tag order, at most 1000, `truncated`, `stale` |
| `list_tasks` | `status` (`open`, `done` or `all`, default `open`), `path` or `folder` (not both), `cursor`, `limit` (1–500, default 100) | `tasks` (`path`, `line`, `status` (the checkbox character), `done`, `text`, `heading` (the nearest heading above)) ordered by path and line, `next_cursor` when more follow, `stale` |
| `get_vault_status` | none | `initial_sync_complete`, `last_success_at`, `storage_reachable`, `stale`, `accessible_notes` (notes this client can read) |
| `create_note` | `content`; either `path` (an exact note path that must not exist yet) or `folder` (default the root) and `title` (at most 1024 bytes) | `path`, `title`, `revision`, `size_bytes`, `atomic_create`, `operation_id` |
| `propose_note_update` | `target_path`, `target_revision` (the revision you read), `changes` (free-form Markdown), `reason` (at most 1000 bytes), `folder` (writable, empty for the root) | as `create_note`, for the new proposal note; the target is not changed |
| `append_note` | `path`, `expected_revision` (the revision you last read), `content` (non-empty; a newline is inserted first when the note doesn't end with one) | `path`, `title`, `revision`, `previous_revision`, `size_bytes`, `atomic_update`, `operation_id`, `changed` |
| `edit_note` | `path`, `expected_revision`, `old_text` (must occur exactly once, matched byte for byte), `new_text` (different from `old_text`) | as `append_note` |
| `replace_note` | `path`, `expected_revision`, `content` (the whole new note, may be empty) | as `append_note`; identical content gives `changed: false` and no write |

Paths are vault-relative, such as `Projects/Plan.md`; folders have no trailing `/`. Every list in an output is an array, `[]` when empty.

### Search syntax

- Words separated by spaces; every word must match (AND). `NOT`, `OR` and `:` are ordinary text.
- `"a phrase"` matches the words in that order.
- `word*` matches words starting with `word`.
- Matching ignores case and diacritics (`cafe` finds `Café`).
- At most 256 bytes and 16 terms. Every term needs a letter or digit; quotes must surround a whole term; `*` only ends a word.

| Query | Finds notes containing |
|---|---|
| `docker compose` | both words |
| `"docker compose" backup` | the phrase and the word |
| `compo*` | a word starting with `compo` |
| `plan` with `in: title` | `plan` in the title |

Anything else returns `INVALID_SEARCH_QUERY` with the reason.

`tags` narrows the search to notes that have every listed tag, or a tag nested below it (`project` matches `project/a`). Tags are written with or without `#` and compared ignoring case. With `tags`, `query` may be empty: the result is every matching note in path order, without snippets, and `in` has no effect. An empty `query` without `tags` still returns `INVALID_SEARCH_QUERY`.

## Obsidian metadata

The server extracts metadata from each note when it indexes it and never changes the note. Extraction is line-based and never fails: whatever it can't parse is simply missing from the metadata, and the note stays readable and searchable.

- **Frontmatter**: a YAML block between a first line `---` (after an optional byte order mark) and the next line `---`. It is returned as a JSON object: numbers, booleans and `null` keep their type, and everything else, including dates, is a string. Invalid YAML, a repeated key, a block that isn't a mapping, or one with more than 10000 YAML nodes (keys and values), aliases nested deeper than 32, or more than 256 KiB, as written or with every YAML alias replaced by its value, gives `frontmatter: {}` with `frontmatter_error`. A note without that block has `frontmatter: {}`.
- **Aliases**: the `aliases` list (or the older `alias`), or a comma-separated string. Aliases are returned but never resolve links.
- **Tags**: from the frontmatter `tags` (or `tag`) list, or a string separated by commas or spaces, and from `#tag` in the text at the start of a line or after whitespace. A tag holds letters, numbers, `_`, `-`, `/` and symbols such as emoji, needs at least one character that isn't a number (`#1984` isn't a tag), and nests with `/`. Tags are compared and returned in lowercase.
- **Headings**: ATX headings (`#` to `######` followed by a space), with their 1-based line in the file, frontmatter included.
- **Links**: wikilinks `[[target#subpath|display]]`, embeds `![[…]]`, and Markdown links `[text](target)` to local files (URLs, `mailto:` and same-note `#heading` links are skipped; `%20` is decoded). A link resolves against the notes **you** can read:
  - a bare name such as `[[Plan]]` matches every readable note named `Plan.md`, in any folder;
  - a path such as `[[Projects/Plan]]` matches that exact path, or else every readable note whose path ends with it;
  - a Markdown link is first resolved relative to the linking note's folder;
  - matching ignores case, and `.md` is optional.

  One match is `resolved`, none is `unresolved`, and two or more same-named notes give `ambiguous` with every candidate: the server never picks one. Notes you can't read are treated as if they don't exist, so they never make a link resolved, unresolved or ambiguous.
- **Tasks**: list items with a checkbox (`- [ ] open`, `- [x] done`, `1. [/] other`). `done` is true for `x` and `X`; any other character is returned as `status`.

Text in fenced code blocks (```` ``` ```` or `~~~`), inline code spans and `%%` comments is ignored for tags, links, headings and tasks. Each note keeps at most 10000 headings, links, tasks, tags and aliases. A line of more than 64 KiB below the frontmatter gives no headings, links, tags or tasks.

Heading and task `text` is the rest of the line as written, so inline code or a `%%` comment on that line stays in it. Known limitations: setext headings (underlined with `===`), indented code blocks, tasks inside block quotes, reference-style links (`[a][ref]`) and HTML comments aren't recognized; Unicode normalization of paths isn't applied; plugin task syntax (dates, priorities) is kept as plain text; aliases, block ids (`#^id`) and headings in link subpaths aren't used for resolution; unlinked mentions aren't reported. No tool writes metadata.

## Errors

A failed tool call returns a tool error (`isError: true`) whose text is `<CODE>: <message>`. Messages never contain the requested path, note content or server details, except `OUTCOME_UNCERTAIN`, which names the path that was written.

| Code | Meaning |
|---|---|
| `INVALID_PATH` | The path or folder is malformed: empty segments, a leading or trailing `/`, a segment starting with `.`, or (for notes) not ending in `.md`. A path or folder of more than 1,024 bytes is refused too. For the write tools, also a path excluded from the mirror, a folder with a part that ends in `.md` (whether or not such a note exists), or a path that is already a folder of notes. |
| `PERMISSION_DENIED` | The client may not read this path, or, for the write tools, write it. Decided from the path alone, so it never reveals whether a note exists. |
| `NOT_FOUND` | No such note (or it is excluded from the mirror). |
| `INVALID_INPUT` | An argument is out of range: `limit`, `in`, the number or uniqueness of `paths`, an invalid `cursor`, more than 10 `tags` or an invalid tag in `tags` or `prefix`, a `status` other than `open`, `done` or `all`, `path` together with `folder` for `list_tasks`, or a write tool's fields (`path` together with `folder` or `title`, a `title` or `reason` too long, an empty `reason`, `changes` or `target_revision`), or an update tool's fields (an empty `expected_revision`, `content` for `append_note` or `old_text`, `new_text` equal to `old_text`). |
| `INVALID_SEARCH_QUERY` | The query breaks the [search syntax](#search-syntax). |
| `INITIAL_SYNC_PENDING` | The vault hasn't been synchronized yet. |
| `CONTENT_TOO_LARGE` | A `read_notes` item didn't fit in the response size limit; read it separately. Or the content to write exceeds `mirror.max_note_size_bytes`. |
| `ALREADY_EXISTS` | A note already exists at the exact `path` given to `create_note`. Nothing was written. |
| `REVISION_CONFLICT` | `target_revision` or `expected_revision` isn't the note's current revision, or the storage rejected the update because the note changed, or another writer replaced the change right after it was written. The message gives the current revision when known, the conflict id of the saved conflict copy and, for a write that reached storage, the operation id; never the path. Read the note again before retrying. |
| `NO_MATCH` | `edit_note`: `old_text` doesn't occur in the note. Nothing was written. |
| `AMBIGUOUS_MATCH` | `edit_note`: `old_text` occurs more than once (the message gives the count, overlapping matches included). Include more surrounding text. Nothing was written. |
| `UNSUPPORTED_WRITE_MODE` | The client's write mode is `conditional` and the storage doesn't support conditional overwrites (`full`). Nothing was written. |
| `STORAGE_UNAVAILABLE` | Storage can't be written now: the conditional-write probe hasn't succeeded yet, the existence check failed, or the note to update couldn't be fetched. Nothing was written. |
| `WRITE_FAILED` | Storage rejected the write, or the space for backups is full (see [History](#history)). Nothing was written. |
| `OUTCOME_UNCERTAIN` | The write may or may not have been applied, for example after a timeout. The message names the operation and the path. Don't retry; check the path with `read_note` or `list_notes` after the next sync. |
| `INTERNAL_ERROR` | An unexpected local error; details are in the server log. For an update, `the backup could not be saved; nothing was written` means the backup or pending copy under `history.directory` failed, so the note was left unchanged. |

## Writes

`create_note` and `propose_note_update` only create notes; they never overwrite or delete an existing note. The update tools change existing notes under the client's write mode. No tool deletes, moves or renames a note.

- **Exact path or generated name.** `create_note` with `path` creates exactly that note, or returns `ALREADY_EXISTS` if a note exists there. An exact path needs both read and write permission. Without `path`, the server names the note `<title> <8 random hex>.md` in `folder`, for example `Inbox/Meeting notes 4f9a01c2.md`. The title is cleaned for file names: `\ / : * ? " < > | # ^ [ ]` and control characters become spaces, whitespace collapses, leading dots are dropped, it is cut to 200 bytes, and an empty title becomes `Untitled`. A taken name gets a new suffix, up to three tries.
- **Proposals.** `propose_note_update` checks that the target is readable and still at `target_revision`, then creates `<folder>/Proposal <target title> <8 hex>.md` with frontmatter (`vault_gate_proposal: true`, `target`, `target_revision`, `reason`, `client`, `created_at`), a link to the target, the reason and the changes. The target isn't changed.
- **Folder names.** No note is created in a folder with a part that ends in `.md`, or at an exact path with such a part before the last one. Reading and updating notes in such folders works.
- **Visible at once.** A created note is in the mirror and the index before the tool returns, so `read_note` finds it right away.
- **Atomic creates.** With `storage.conditional_writes` `create` or `full`, a write is a single `PUT` with `If-None-Match: *`, so it can't replace an object created at the same moment (`atomic_create: true`). With `none`, the server checks with `HEAD` and then writes (`atomic_create: false`): an object created by someone else between those two requests can be overwritten. Creates within one server are serialized, so the server never races with itself.
- **The probe.** With `auto` and at least one client that can write, the server probes the backend in the background at startup, and again after each poll until a probe succeeds. Write tools return `STORAGE_UNAVAILABLE` until then. The probe writes a marker object at `<storage.prefix>.vault-gate-mcp/conditional-probe`, which is never deleted and never mirrored. It logs `conditional writes detected` with the result. Declare the value to skip the probe.
- **Journal and uncertain outcomes.** Every write attempt is recorded in the index before its `PUT` and is never retried automatically. When a `PUT` gets no clear answer, the server reads the object back once. If the outcome is still unknown, the tool returns `OUTCOME_UNCERTAIN` with the operation id and path, and the server checks the path again after every poll, logging `operation resolved` once it knows. Resolved entries are kept for `history.retention_days`.

### Updates

`append_note`, `edit_note` and `replace_note` change one existing note per call. Updates and creates within one server are serialized.

- **Expected revision.** Each call names the revision the agent last read. The server fetches the note from storage and compares its revision with `expected_revision` byte for byte. On a mismatch it returns `REVISION_CONFLICT` with the current revision, saves the attempted change as a conflict copy, and refreshes the mirror and index from storage, so the next `read_note` returns the current revision.
- **Backup first.** Before the `PUT`, the fetched content is saved as a backup under `history.directory` (see [History](#history)), the operation is journaled with the revision it is based on, and the new content is kept in `pending/` until the outcome is known. If the backup or pending copy can't be saved, nothing is written (`INTERNAL_ERROR`, or `WRITE_FAILED` when the space for backups is full).
- **Write modes.** With `storage.conditional_writes` `full`, the `PUT` carries `If-Match` with the fetched ETag, so the storage rejects it if the note changed in the meantime (`atomic_update: true`). Otherwise (`guarded` on a backend without conditional overwrites) the server compares and then writes (`atomic_update: false`). The `conditional` mode never falls back: without `full` it returns `UNSUPPORTED_WRITE_MODE`, and a declared `none` or `create` is rejected at startup.
- **Read-back.** After a successful `PUT` the server reads the note back. If another writer replaced it right away, the tool returns `REVISION_CONFLICT` naming the conflict copy and the operation, and the mirror gets the content found. Otherwise the new content is in the mirror and the index before the tool returns.
- **Uncertain outcomes.** As for creates: a `PUT` without a clear answer is checked once, then reported as `OUTCOME_UNCERTAIN` and resolved after later polls. The new content stays in `pending/<operation id>.md` until then.
- **Metadata.** An update keeps the note's `Content-Type` and every `x-amz-meta-*` value, because an S3 `PUT` replaces them. An existing `mtime` value is set to the write time in decimal seconds with three decimals (for example `1796378400.000`), so sync plugins that read it see the change; no `mtime` is added when absent.
- **The race window of `guarded`.** Without conditional overwrites, the check and the `PUT` are two requests. A write by a person or a sync plugin that lands between them is overwritten: the backup holds the content the server read, not the content that slipped in, and the read-back only catches writes that land after the server's own. `atomic_update: false` tells the agent which case applies. Use `conditional` (or `guarded` on a backend with `full`) where this matters.

## History

The server keeps local copies under `history.directory`, outside the mirror. Directories are created `0700` and files `0600`.

- `backups/<vault path>/<UTC YYYYMMDDTHHMMSSZ>-<operation id>.md`: the content of a note before an update, with a `.json` sidecar (revision, ETag, operation, client, tool, time).
- `pending/<operation id>.md`: the new content of an update in flight, with a `.json` sidecar. It is removed once the operation is applied, failed or found not applied; copies of uncertain operations stay until they are resolved.
- `conflicts/<UTC YYYYMMDDTHHMMSSZ>-<conflict id>.json`: an update that couldn't be applied or was replaced, with the expected and current revisions and the tool input.
- `removed/`: recovery copies of notes deleted remotely (see [Recovery copies](#recovery-copies)).

After every poll, backups older than `history.retention_days` are deleted, except the newest `history.minimum_revisions` of each note, which are always kept. Conflict copies, pending copies and `removed/` are never pruned; clean `conflicts/` by hand when you have reviewed them.

The space is bounded, and nothing is deleted to make room:

- At most 1,000 conflict copies are kept, together at most 64 MiB. When one more doesn't fit, no copy is saved: the update still returns `REVISION_CONFLICT` with the current revision, without a conflict id, and the log gets a warning.
- The backups together take at most `history.max_backup_size_bytes`. When a backup doesn't fit, the update returns `WRITE_FAILED` and nothing is written to storage. Reading, creating and synchronizing go on.

The space is counted on disk at the start and again after every poll, so files you clean up by hand make room without a restart.

`vault-gate-mcp history [--config <path>] [--path <note>] [--operation <id>]` prints one JSON object per line for every backup, pending and conflict sidecar, sorted by time, with `file` naming the content file relative to `history.directory`. It reads only that directory and takes no lock, so it works while the server runs; it never prints the content files. Unreadable sidecars are reported on stderr and skipped.

To restore a note, find its backup with `history --path <note>`, then copy the backup `.md` content back with `replace_note` or into the vault. History is a safety net for agent edits, not a substitute for backups of the bucket.

## Exclusions

Each object key under `storage.prefix` becomes a vault path (the key without the prefix, kept byte for byte with no Unicode normalization). These are never mirrored:

- keys that are empty or end in `/` (folder markers);
- paths with any segment starting with `.` (such as `.obsidian/`, `.trash/`, `.git/`);
- paths that don't end in `.md` (case-sensitive), including attachments;
- paths that match a `mirror.exclude` pattern.

Paths that are not valid UTF-8, contain `\` or control characters, are longer than 1,024 bytes, have an empty segment or a segment longer than 255 bytes are skipped and logged as `invalid_path`. Notes larger than `mirror.max_note_size_bytes` are skipped as `too_large` without being downloaded, and notes whose content isn't valid UTF-8 as `invalid_utf8`. Each skipped key is logged once at warn level (`note skipped`) until it changes.

### Glob patterns

`mirror.exclude` and the client `permissions` lists use vault-relative glob patterns:

- Patterns are split on `/`. `*`, `?` and `[…]` match within one segment and never cross `/`.
- `**` as a whole segment matches zero or more segments. It can't be part of a longer segment (`a**` and `x/**y` are invalid).
- A pattern that matches a folder covers everything below it: `Templates` excludes `Templates/Daily.md`.
- Matching is case-sensitive and byte-exact. Only `permissions.deny` also matches folded forms (see [Permissions](#permissions)).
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

Synchronization only reads from storage; the write tools are the only writers (see [Writes](#writes)). At startup it indexes the existing mirror without contacting storage, then polls: immediately, and `mirror.poll_interval` after each poll ends. A poll lists every object under the prefix first. If the listing fails, nothing changes locally and the poll is retried on schedule; the mirror and index stay readable. New and changed notes (by ETag, `LastModified` or size) are downloaded with at most `mirror.download_concurrency` requests at a time and written atomically. Unchanged notes cost no download. A note that fails to download keeps its previous local copy.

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

After an upgrade that changes the extracted [Obsidian metadata](#obsidian-metadata), the first start re-extracts it from the mirror for every note, without contacting storage; the `index reconciled` log record counts these notes as `reindexed`.

## Limits

- `/mcp` request bodies are capped at 1 MiB. Note content is JSON-escaped inside the request, so one write call carries somewhat less than 1 MiB of note content, even when `mirror.max_note_size_bytes` is larger.
- An `/mcp` request holds one message. A JSON list gets `400`.
- Each client has at most 300 `/mcp` requests per minute. More get `429` with `Retry-After` set to the seconds until the minute ends, and the log gets `request limit reached` once per client per minute.
- Each client has at most 8 concurrent `/mcp` requests; more get `429` with `Retry-After: 1` and log `request limit reached`.
- History takes at most 1,000 conflict copies of 64 MiB together, and `history.max_backup_size_bytes` of backups (see [History](#history)).
- HTTP limits: request headers are at most 64 KiB and must arrive within 10 s, an `/mcp` request body must arrive within 30 s (otherwise `408`), and idle keep-alive connections are closed after 120 s. Tool calls themselves have no overall time limit beyond the storage timeouts.
- The example `compose.yaml` limits memory to 512 MiB (`GOMEMLIMIT` 460MiB) and processes to 256. Raise them for very large vaults. It keeps at most 3 log files of 10 MB.

## Known limitations

- Search results are ranked over the whole index, so their order can depend on notes the client can't read. Those notes, their number and their text are never returned.
- Without conditional overwrites, `guarded` updates have a race window with other writers (see [Updates](#updates)).
- With `storage.conditional_writes: none`, creates are not atomic: an object created by someone else between the existence check and the write can be overwritten.
- Keys are exact bytes, so notes whose paths differ only in case or in NFC/NFD form are separate notes. `read`, `write` and `mirror.exclude` patterns match exactly; only `deny` folds.
- Run one server per vault: writes are serialized only within one server.
- The server speaks plain HTTP. Expose `/mcp` only on a private network, over a VPN, or behind a TLS-terminating reverse proxy.
- `history.directory` and the mirror hold note content in plain files. Protect the `/data` volume and its backups.
- One vault per server. There are no delete, move or rename tools, and no automatic merging of conflicting changes.
- Vaults encrypted by a sync plugin are unsupported.
- Stateless Streamable HTTP sends no server-initiated requests or notifications.
- Published images are `linux/amd64` only.

## Commands

- `vault-gate-mcp --config <path>` runs the server. It stops gracefully on SIGINT or SIGTERM.
- `vault-gate-mcp rebuild-index [--config <path>]` rebuilds the index from the mirror (see [Rebuilding the index](#rebuilding-the-index)). It exits 0 on success, 1 on a runtime error (including a running server) and 2 on a configuration error.
- `vault-gate-mcp history [--config <path>] [--path <note>] [--operation <id>]` lists backups, pending copies and conflict copies as JSON lines on stdout (see [History](#history)). It exits 0 on success, including when sidecars were skipped, 1 on a read error and 2 on a configuration error.
- `vault-gate-mcp healthcheck [--url <url>]` exits 0 when the URL (default `http://127.0.0.1:8080/healthz`) answers 200 within 3 seconds. The container health check uses it.
- `vault-gate-mcp --version` prints the version.

## Development

Requires Go 1.27.4. `make test` runs the race-enabled tests, `make vet` and `make fmt` the static checks, `make build` builds `bin/vault-gate-mcp`, and `make image` builds the container image. See [CONTRIBUTING.md](CONTRIBUTING.md) for integration tests and pull requests.

## Releases

Every merge of a pull request into `main` that contains a `breaking:`, `feat:`, `fix:` or `chore:` commit is released with semantic-release: `breaking:` bumps the major version, `feat:` the minor version, `fix:` and `chore:` the patch version. A release tags `v<version>`, updates `CHANGELOG.md` and `VERSION`, creates a GitHub release, and publishes the image that CI built and tested for that commit as `ghcr.io/bart-sysf/vault-gate-mcp:<version>`. Version tags are never overwritten. `vault-gate-mcp --version` prints the release version.

```sh
docker pull ghcr.io/bart-sysf/vault-gate-mcp:<version>
```

The release rules live in `.releaserc.json` and `internal/release` (run in CI through `cmd/release-gate`).

## Further reading

- [Compatibility notes](docs/compatibility.md): storage requirements and known backend, sync-plugin and client behavior.
- [Roadmap](docs/roadmap.md): milestones and their status.
- [Security model](docs/security.md): threat model, controls and deployment checklist.
- [Recovery runbook](docs/recovery.md): what to do after conflicts, outages and lost data.
- [Acceptance checklist](docs/acceptance.md): the manual check with a real sync plugin.
- [Contributing](CONTRIBUTING.md) and [security reporting](SECURITY.md).

## License

MIT. See [LICENSE](LICENSE).
