# Compatibility notes

Vault Gate MCP targets any S3-compatible object storage, any S3-based Obsidian sync plugin that stores notes as plain objects, and any MCP client. This document records what the server relies on, what specific products are known to do, and the design decisions that follow. Product names appear only in the per-product notes.

Sources were read on 2026-12-04. Each fact names its source and the version it applies to. Report new findings for any backend, plugin or client by opening an issue or pull request against this file.

## Storage requirements

- The server needs only four S3 operations: `ListObjectsV2`, `GetObject`, `HeadObject` and `PutObject`. `PutObject` is sent exactly once, without SDK retries, so a lost response is never followed by a second write; the server reads the object back instead.
- Conditional writes are optional. Where a backend supports them, `PutObject` with `If-None-Match: *` creates an object only when the key is absent (otherwise `412 Precondition Failed`), and `If-Match: <etag>` overwrites only a matching version. A `409 ConditionalRequestConflict` means the request should be retried. Sources: `PutObjectInput.IfNoneMatch` in aws-sdk-go-v2 `service/s3/api_op_PutObject.go` (`service/s3` v1.117.1), and the [AWS S3 conditional requests guide](https://docs.aws.amazon.com/AmazonS3/latest/userguide/conditional-requests.html).
- The conditional-write probe (`storage.conditional_writes: auto`, run only when a client can write) uses the marker key `<storage.prefix>.vault-gate-mcp/conditional-probe`, which is never deleted and never mirrored. Steps: (1) `PUT` with `If-None-Match: *` (success or `412` continues); (2) the same `PUT` again: `412` means `If-None-Match` works, success means it was ignored → `none`; (3) `HEAD` for the ETag; (4) `PUT` with a mismatching `If-Match`: `412` continues, success → `create`; (5) `PUT` with the real ETag in `If-Match`: success → `full`, otherwise `create`. A `400` or `501` at a step counts as unsupported. Any other error makes the probe fail; it is retried after the next poll.
- Request checksums: aws-sdk-go-v2 calculates request checksums by default (`RequestChecksumCalculationWhenSupported`), and for `PutObject` it can send `aws-chunked` trailing checksums. `RequestChecksumCalculationWhenRequired` turns that off unless an operation requires it, which some S3-compatible servers need. Source: aws-sdk-go-v2 `aws/checksum.go`. The server uses `WhenRequired` for request checksum calculation and response validation.
- The server never relies on ETag format or on `LastModified` precision beyond seconds (see [Design consequences](#design-consequences)).

## Backend notes

### Garage

Version: v2.6.0 (latest stable, tagged 2026-11-24; v3.0.0-beta1 is a pre-release). Sources: [S3 compatibility reference](https://github.com/deuxfleurs-org/garage/blob/main-v2/doc/book/reference-manual/s3-compatibility.md), [known issues](https://github.com/deuxfleurs-org/garage/blob/main-v2/doc/book/reference-manual/known-issues.md), [tags](https://github.com/deuxfleurs-org/garage/tags).

- No conditional writes. The known-issues page says this "is structurally impossible to implement in Garage due to the lack of a consensus algorithm".
- No bucket versioning. `GetBucketVersioning` is a stub that always reports versioning disabled.
- `ListObjectsV2`, `GetObject`, `HeadObject` and `PutObject` are implemented. v2.6.0 fixed listing when `start-after` sorts before the prefix.
- Checksum handling exists and has had fixes throughout v2.x (v2.1.0 to v2.6.0). Content-MD5 mismatches return `BadDigest` since v2.5.0.
- Metadata performance degrades with very large object counts (millions), which is not a concern for a vault.
- Integration-tested with v2.6.0 (single node, CI job `integration`, 2026-12-04):
  - `x-amz-meta-*` user metadata round-trips unchanged through `GetObject` and `HeadObject` (`mtime: "1764842400.123"`).
  - The ETag of a single-part `PutObject` is the quoted hex MD5 of the body.
  - A `PutObject` with the SDK's default `WhenSupported` checksums (`aws-chunked` trailing checksums) is accepted. The server still uses `WhenRequired`.
  - `If-None-Match: *` is ignored: a `PutObject` carrying it on an existing key overwrites the object. This matches the missing conditional-write support above; never rely on it for create-only writes. The `auto` probe reports `none` here (integration-tested), so set `storage.conditional_writes: none` to skip the probe and its marker object.

### AWS S3

Source: the [AWS S3 conditional requests guide](https://docs.aws.amazon.com/AmazonS3/latest/userguide/conditional-requests.html), read 2026-12-04.

- Supports conditional `PutObject` with `If-None-Match: *` and `If-Match: <etag>`, as described under [Storage requirements](#storage-requirements).

### Other backends

Untested. Any backend that implements the four operations above should work. Conditional-write support is detected at startup (`storage.conditional_writes: auto`) or declared in configuration. Please report findings, including checksum and metadata behavior, so they can be added here.

## Sync plugins

### Remotely Save family

Covers Remotely Save ([source](https://github.com/remotely-save/remotely-save), `master` branch) and its fork Bring Your Own Cloud ([source](https://github.com/winters27/obsidian-byoc), 1.0.19), read 2026-12-04.

- Without a password, each file is a plain object whose key is `<prefix><vault-relative path>`. No key encoding or Unicode normalization is applied, so keys are whatever bytes the device produced.
- Folders are not stored by default (`generateFolderObject: false`). When enabled, a folder is a zero-byte object whose key ends with `/`.
- With a password, file names and contents are encrypted (OpenSSL or rclone-crypt formats). Such a vault is unreadable to any third party, so encrypted vaults are unsupported.
- On upload the plugins set user metadata `MTime` and `CTime` (sent as `x-amz-meta-mtime` and `x-amz-meta-ctime`): decimal seconds as strings, for example `"1764842400.123"`. Older uploads use milliseconds (values of 1e12 or more). The plugins read this metadata back only with the opt-in `useAccurateMTime`; otherwise they use the object's `LastModified` (truncated to seconds) and size.
- Reserved objects: the code defines `_remotely-save-metadata-on-remote.json` and `_remotely-save-metadata-on-remote.bin` (deletion records, obfuscated JSON). Bring Your Own Cloud's sync path does not appear to write them, but older Remotely Save versions did, so a bucket may contain them. Sync state is otherwise kept locally on each device; there are no lock or manifest objects.
- Remote changes are detected from `LastModified` and size against a local baseline, with a conflict policy (default in Bring Your Own Cloud: keep a renamed local copy, then pull). An object written by a third party without `MTime` metadata is picked up as a normal remote change.
- Deletions are real `DeleteObject` calls (no tombstones). The plugins guard against mass deletes with a "protect modify %" threshold and abort when the remote lists zero files.
- Remotely Save treats paths starting with `.` or `_` as hidden and does not sync them by default. `.obsidian/` syncs only when opted in.

## MCP clients

- Any client that speaks MCP Streamable HTTP (served at `/mcp`) or stdio is expected to work. The server runs Streamable HTTP in stateless mode, so it never sends requests to the client.
- A request holds one message. The server refuses lists of messages, which only revision `2025-03-26` allowed.

### Hermes Agent

The first client to be tested. A server-side client entry that lets it read the whole vault except private folders and templates, with the read tools only:

```yaml
clients:
  - name: hermes
    token_env: HERMES_MCP_TOKEN
    permissions:
      read:
        - "**"
      deny:
        - "Private"
        - "Templates"
      tools: [list_notes, list_folders, read_note, read_notes, search_notes, get_vault_status]
```

Point the agent's MCP server entry at `http://<host>:8080/mcp` (Streamable HTTP) with the header `Authorization: Bearer <value of HERMES_MCP_TOKEN>`.

## Design consequences

1. Keys are treated as exact byte strings and never Unicode-normalized. Two keys that differ only in NFC/NFD form are two notes. Deny patterns are the exception: they also match case-insensitively and after NFC normalization, so a variant can't slip past them (see README Permissions).
2. ETags are opaque; revisions are the SHA-256 of the content. `LastModified` may have only second precision.
3. Conditional-write support varies by backend. `storage.conditional_writes: auto` probes it at startup (see [Storage requirements](#storage-requirements)); with `none`, creates check with `HEAD` before the `PUT` and report `atomic_create: false`. The `conditional` write mode fails closed without `full`: a declared `none` or `create` is a configuration error, and with `auto` the update tools return `UNSUPPORTED_WRITE_MODE`. The `guarded` mode sends `If-Match` with the fetched ETag when the capability is `full`, and otherwise compares and writes (`atomic_update: false`).
4. Built-in exclusions: any path segment starting with `.` (covering `.obsidian/`, `.trash/`, `.git/` and the server's own `.vault-gate-mcp/`), non-`.md` objects, zero-byte keys ending in `/`, and the two `_remotely-save-metadata-on-remote.*` files. Users add more with `mirror.exclude`. Segments starting with `_` are not excluded by default.
5. Objects created by the server carry no sync-plugin metadata; the plugins fall back to `LastModified`. Updates keep the content type and all metadata and set an existing `mtime` to the write time (decimal seconds with three decimals); no `mtime` is added when absent.
6. Sync-plugin encryption is unsupported and documented as such.
