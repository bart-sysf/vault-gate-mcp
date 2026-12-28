# Recovery runbook

What to do when something goes wrong. Each section starts with the symptom, a log message or a tool error, and links the README section that has the detail. Run the `history` command as `docker compose exec vault-gate-mcp /vault-gate-mcp history --config /config/config.yaml …` when you use Compose.

## OUTCOME_UNCERTAIN

**Symptom:** a write tool returned `OUTCOME_UNCERTAIN` naming an operation id (`op_…`) and a path.

1. Don't retry the write. The server checks the path again after every poll.
2. Wait for the log record `operation resolved` with that `operation_id`. Its `state` is `applied` or `not_applied`.
3. Check the operation with `history --operation <id>`. For an update, the new content is kept in `pending/<id>.md` until the operation is resolved.
4. If it was not applied and the change is still wanted, read the note again and repeat the change.

Details: README [Writes](../README.md#writes) and [Updates](../README.md#updates).

## REVISION_CONFLICT and conflict copies

**Symptom:** an update returned `REVISION_CONFLICT`, naming the current revision and a conflict id.

1. The note changed since the agent read it, and nothing of the agent's change was kept in the note. The mirror already has the current content.
2. Read the note again with `read_note` and redo the change on the current content.
3. The attempted change is saved in `conflicts/<time>-<conflict id>.json` under `history.directory`. Use `history --path <note>` to find it.
4. Conflict copies are never pruned. Delete reviewed files from `conflicts/` by hand.
5. A `REVISION_CONFLICT` without a conflict id means that no copy was saved, usually because the folder is full (1,000 copies or 64 MiB; the log shows `conflict copy failed`). Clean `conflicts/` by hand; there is room again after the next poll.

Details: README [Updates](../README.md#updates) and [History](../README.md#history).

## The space for backups is full

**Symptom:** an update returned `WRITE_FAILED: the space for backups is full; nothing was written`.

Do one of these; nothing has to be restarted for the last one:

1. Raise `history.max_backup_size_bytes` and restart.
2. Lower `history.retention_days` and restart. Older backups are pruned after the next poll, except the newest `history.minimum_revisions` of each note.
3. Move old files out of `backups/` to another place. There is room again after the next poll.

Details: README [History](../README.md#history).

## Restoring a note from a backup

**Symptom:** an agent's update damaged a note.

1. Run `history --path <note>` and pick the backup from before the change (the `.json` sidecar names the operation, client and time).
2. Copy the backup's `.md` content back, either with `replace_note` using the note's current revision, or into the vault with Obsidian.
3. Backups older than `history.retention_days` are pruned, except the newest `history.minimum_revisions` per note. For older states, use the bucket's own backups.

Details: README [History](../README.md#history).

## Recovering a note deleted remotely

**Symptom:** a note disappeared from the vault, and the server logged its removal after a poll.

1. Look in `<history.directory>/removed/<poll start>/<vault path>` for its last local copy.
2. Copy it back into the vault with Obsidian, or create it again with `create_note` and an exact `path`.

Details: README [Recovery copies](../README.md#recovery-copies).

## deletion guard tripped

**Symptom:** the log shows `deletion guard tripped` at error level, and notes deleted remotely stay in the mirror.

1. Check the bucket and `storage.prefix`. A wrong prefix, an empty listing or a broken backend trips the guard on purpose; fix the cause and the next poll proceeds.
2. If the large deletion was intended, follow "Accepting a large intended deletion" in the README.

Details: README [Deletion guard](../README.md#deletion-guard).

## Storage outage

**Symptom:** the log shows `sync failed`, and `get_vault_status` reports `storage_reachable: false` and `stale: true`.

1. Reads continue from the mirror: `read_note`, `list_notes` and `search_notes` keep answering, and `/readyz` stays ready. Nothing is removed locally.
2. Write tools return `STORAGE_UNAVAILABLE`, and nothing is written.
3. Restore the storage. Nothing else is needed: the next poll succeeds, `storage_reachable` turns `true`, and writes work again. Uncertain operations are resolved after that poll.

Details: README [Synchronization](../README.md#synchronization).

## A damaged index

**Symptom:** search or listings return wrong or missing results, or the index file is corrupt.

1. Stop the server.
2. Run `rebuild-index`. It rebuilds the index from the mirror without contacting storage.
3. Start the server. The next poll verifies the notes against storage.

Details: README [Rebuilding the index](../README.md#rebuilding-the-index).

## A lost /data volume

**Symptom:** the `/data` volume (mirror, index and history) was lost or replaced by an empty one.

1. Start the server. The mirror and the index rebuild from storage on the first poll.
2. History and the operation journal are gone: backups, pending and conflict copies, recovery copies, and the state of uncertain operations. Restore them from a backup of `/data` if you have one, with the server stopped.
3. If an operation was uncertain when the volume was lost, check that note by hand.

## The server doesn't start

**Symptom:** the container restarts or exits right away.

1. Exit code 2 means a configuration error. The log names the key; fix `config.yaml` or the environment it references.
2. `startup failed` with `lock: held by another process` (from the server) or `index is in use by another process` (from `rebuild-index`) means another process holds `<index.database>.lock`: a second server, or a `rebuild-index` still running on the same volume. Stop it, then start the server.
3. For other errors, read the log record before the exit; storage problems at startup don't stop the server, only configuration and local-disk problems do.
