# Acceptance checklist

A manual check that the server works together with a real S3 sync plugin and Obsidian. Run it once per combination of storage backend and sync plugin, after deploying, and record the run at the end of this file.

## Setup

- A disposable vault and its own bucket prefix, never a vault you depend on.
- One desktop device running Obsidian with an S3 sync plugin pointed at that prefix.
- The server pointed at the same prefix, with one client in `guarded` mode that may read everything, write `Inbox`, and is denied `Private`:

  ```yaml
  clients:
    - name: acceptance
      token_env: ACCEPTANCE_TOKEN
      permissions: {read: ["**"], write: [Inbox, Private], deny: [Private], write_mode: guarded}
  ```

- An MCP client connected with that client's token.

In the steps, "sync" means running the plugin's sync on the desktop device, and "poll" means waiting for the server to log `sync completed` (or restarting it).

## Checks

| # | Check | Steps | Expected | Result |
|---|---|---|---|---|
| 1 | A note created in Obsidian is visible to MCP | Create `Inbox/From Obsidian.md` in Obsidian, sync, poll. Call `read_note`. | The content matches. | |
| 2 | A note created through MCP is visible in Obsidian | Call `create_note` with `path` `Inbox/From MCP.md`. Sync. | The note appears in Obsidian with the same content. | |
| 3 | A note edited in Obsidian is updated in the mirror | Edit `Inbox/From Obsidian.md` in Obsidian, sync, poll. Call `read_note`. | The new content, with a new revision. | |
| 4 | A note edited through MCP in `guarded` mode is downloaded by Obsidian | Call `edit_note` on `Inbox/From Obsidian.md` with the current revision. Sync. | Obsidian shows the edit. | |
| 5 | A concurrent change is detected | Call `read_note`, then edit the note in Obsidian and sync, then call `replace_note` with the revision from the read. | `REVISION_CONFLICT`; the note keeps the Obsidian edit, and a conflict copy is saved. | |
| 6 | Frontmatter is preserved | Add frontmatter in Obsidian, sync, poll, then make an `edit_note` below it. Sync. | The frontmatter is byte for byte unchanged in Obsidian. | |
| 7 | The plugin's `mtime`/`ctime` metadata stays intact | After check 6, inspect the object's metadata in the bucket. | `ctime` and the content type are unchanged; `mtime` is the time of the MCP edit. The plugin doesn't re-upload the note or report a conflict on the next sync. | |
| 8 | A write to `Private` is refused | Call `create_note` with folder `Private`. | `PERMISSION_DENIED`; no object appears under `Private/`. | |
| 9 | Obsidian keeps syncing while the server is stopped | Stop the server. Edit a note in Obsidian and sync. Start the server and poll. | The plugin syncs without errors; after the poll, `read_note` returns the edit. | |

## Automated coverage

`TestIntegrationExternalWriter` (`internal/app/integration_test.go`) covers rows 1–8 in CI against an S3-compatible server, with a test acting as the sync plugin through plain `PUT`s with `mtime` and `ctime` metadata:

| Row | Test step |
|---|---|
| 1 | Step 1: a plugin-created note is readable after a poll. |
| 2 | Step 2: a note created with `create_note` is stored with exactly its content. |
| 3 | Step 3: a plugin edit shows up after a poll, with a new revision. |
| 4 | Step 4: `edit_note` with the current revision updates the stored object. |
| 5 | Step 5: a plugin write between read and `replace_note` gives `REVISION_CONFLICT`, and the plugin's content stays. |
| 6 | Step 4: the frontmatter before the edited text is unchanged. |
| 7 | Step 4: `mtime` changes to a new write time, while `ctime` and the content type are unchanged. |
| 8 | Step 6: `create_note` in `Private` gives `PERMISSION_DENIED`, and no object appears. |

Row 9, and how a real plugin reacts to the server's writes, need the manual run.

## Recorded runs

| Date | Server version | Backend | Sync plugin and version | Result | Notes |
|---|---|---|---|---|---|
