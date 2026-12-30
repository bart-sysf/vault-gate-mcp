# Security model

This document describes what Vault Gate MCP protects, from whom, and how. Report vulnerabilities as described in [SECURITY.md](../SECURITY.md).

## Assets

- **Note content**: the notes in the bucket, their copies in the local mirror and index, and their titles, tags and links.
- **Tokens and storage credentials**: the client bearer tokens and the S3 access key and secret.
- **History copies**: backups, pending copies, conflict copies and recovery copies under `history.directory`, which hold note content outside the vault.

## Actors and trust boundaries

- **Unauthenticated network peers** can reach the HTTP port. They may only get `/healthz`, `/readyz` and a `401` from `/mcp`.
- **Authenticated clients**, including agents steered by prompt injection from the notes they read. Treat every client as able to call any tool it was granted, with any input. A client's permissions are the boundary, not its intentions.
- **Other writers to the bucket**: people, sync plugins and other tools. Their objects are untrusted input: keys are validated before they become local paths, and content is parsed under size limits.
- **The local administrator**, who controls the configuration, the instructions file, the `/data` volume and the `history` command, is trusted.

## Controls

| Control | Enforced in | Proven by |
|---|---|---|
| Constant-time token check: every client's token digest is compared, without stopping at the first match | `internal/app/mcp.go` (`verifyToken`) | `TestMCPAuthentication`, `TestDuplicateTokensRejected` |
| Identity only from the token: each request is bound to the client whose token it carries (stateless HTTP) | `internal/app/mcp.go` (`serverFor`) | `TestMCPClientIdentity` |
| Origin check and DNS-rebinding protection | `internal/app/mcp.go` (`originCheck`), MCP SDK | `TestMCPOriginAndMethods`, `TestMCPDNSRebinding` |
| Tool allowlist: tools that aren't granted are absent and can't be called | `internal/policy`, `internal/mcpserver` | `TestGrants`, `TestToolsAndAnnotations` |
| Note-by-note permission filtering before paging, for listings, search, tags, tasks, links and backlinks | `internal/mcpserver` | `TestListNotes`, `TestSearchNotes`, `TestListTags`, `TestListTasks`, `TestGetBacklinks`, `TestGetOutgoingLinks` |
| Fail-closed deny folding: deny patterns also match after case folding and NFC normalization | `internal/policy`, `internal/vaultpath` (`Fold`) | `TestDenyFolding`, `TestFold` |
| An exact-path create needs read permission, so `ALREADY_EXISTS` reveals nothing | `internal/mcpserver/write.go` | `TestCreateNoteErrors`, `TestCreateExactPath` |
| Updates need read and write permission | `internal/mcpserver/update.go` | `TestUpdateToolErrors` |
| Path validation and dot-segment exclusion, so remote keys can't escape the mirror | `internal/vaultpath`, `internal/mirror` | `TestCheckPath`, `TestClassify`, `TestEscapeFails`, `TestInvalidPathSkipped` |
| Paths of at most 1,024 bytes, checked before any pattern is matched | `internal/vaultpath` | `TestCheckPathLength`, `TestPathLength`, `TestLongPathSkipped` |
| New notes are refused in folders that look like notes, with the same answer whether the note exists or not | `internal/writer` | `TestCreateBelowNoteName`, `TestCreateBelowNoteNameTool` |
| Bounded space for conflict copies and backups; nothing is deleted to make room | `internal/history` | `TestConflictNumber`, `TestConflictBytes`, `TestBackupBytes`, `TestUpdateBackupSpace`, `TestUpdateConflictSpace` |
| A crash in a tool ends only that call, and its log has no input or note text | `internal/mcpserver`, `internal/index` | `TestCrashInTool`, `TestInTxRollsBackAfterCrash` |
| The client address in the log comes from `X-Forwarded-For` only behind a trusted proxy | `internal/app` (`clientIP`) | `TestClientIP`, `TestMCPLogsClientAddress` |
| Secrets never logged (`config.Secret`), and logs carry no note content | `internal/config`, `internal/mcpserver` | `TestSecretsNeverFormatted`, `TestLogs`, `TestLogsWriteTools`, `TestMetadataErrorsNoLeak` |
| YAML and parser size limits for frontmatter and Markdown | `internal/markdown` | `TestParseLimits`, `TestLineLength`, `TestTagAndAliasMaximum`, `TestFrontmatterSize`, `TestParseAllocationsStayProportional` |
| Search query validation (length, term count, syntax) | `internal/mcpserver/query.go` | `TestBuildQuery` |
| One message per request, and request, header, rate and concurrency limits | `internal/app` (`newHTTPServer`, `bodyDeadline`, `readBodyWithin`, `ratePerClient`, `limitPerClient`) | `TestHTTPServerLimits`, `TestUnauthenticatedBodyNotRead`, `TestRejectedRequestReleasesConnection`, `TestReadBodyWithinStalledBody`, `TestReadBodyWithinLongHandler`, `TestLimitPerClient`, `TestLimitSkipsUnauthenticated`, `TestMCPOneMessagePerRequest`, `TestRatePerClient`, `TestMCPRequestsPerMinute` |
| Non-root, read-only container with `cap_drop: ALL`, `no-new-privileges` and memory and pids limits, and at most 3 log files of 10 MB | `Dockerfile`, `compose.yaml` | `TestComposeFile` |
| Releases only from merged pull requests, publishing the image CI verified | `internal/release`, `cmd/release-gate`, `.github/workflows/test.yml`, `release-images.yml` | `TestAuthorize` |
| `govulncheck` on every pull request and a Trivy scan before each release (a warning) | `.github/workflows/test.yml`, `release-images.yml` | CI |

## Review (M7)

The M7 review covered every row of the table above. It found:

- **F1: byte-exact deny matching.** A deny pattern such as `Private` didn't hide `private/x.md` or a folder uploaded in NFD form. Fixed: deny patterns also match folded forms (README [Permissions](../README.md#permissions)).
- **F2: no body-read or idle timeouts, and the 1 MB default header cap.** A slow client could hold a connection and a handler indefinitely. Fixed: a 30 s body-read deadline, a 120 s idle timeout and a 64 KiB header cap. The body is read and buffered only after the token check and the concurrency slot. A rejected request (`403`, `401`, `429`) is answered at once and closes its connection, and the 30 s read deadline, set before any check, bounds how long the server drains an unread body afterwards. `ReadTimeout` was deliberately not used, because net/http cancels the request context when it passes, which would cut off long-running write tools.
- **F3: unbounded concurrent requests per client.** A runaway agent could exhaust the server. Fixed: at most 8 in-flight `/mcp` requests per client; more get `429`. Since then also at most 300 per minute per client, and one message per request.
- **F4: no dependency vulnerability check before release.** Trivy only scanned released images. Fixed: `govulncheck` runs in CI on every pull request and fails on a reachable known vulnerability.
- **F5: plain HTTP only.** The server doesn't terminate TLS. Documented under [Deployment checklist](#deployment-checklist) and in the README's known limitations.

The other areas (token comparison, identity binding, Origin checks, the tool allowlist, filtering before paging, the create and update permission rules, path validation, secret handling and logging, parser and query limits, the container, and the release flow) had no findings.

## Deployment checklist

- Give each client its own token, generated with `openssl rand -hex 32`.
- Grant least privilege: narrow `read` and `write`, `deny` for private folders, and `tools` for clients that need only some tools.
- Use a dedicated storage key limited to the vault's bucket.
- Expose `/mcp` only on a private network, over a VPN, or behind a TLS-terminating reverse proxy.
- Behind a reverse proxy, set `server.trusted_proxies` to its address, so that the log names the client.
- Leave `allowed_origins` empty unless a browser-based client needs it.
- Back up the bucket and the `/data` volume, and protect both: they hold note content.

## Reporting

See [SECURITY.md](../SECURITY.md).
