# Vault Gate MCP

Vault Gate MCP (`vault-gate-mcp`) is an MCP server that gives AI agents controlled access to an Obsidian vault stored as plain Markdown objects in S3-compatible object storage.

## Scope and audience

- The project is meant to be open-sourced and usable by anyone who keeps an Obsidian vault in S3. Keep code, configuration, docs and examples generic: any S3-compatible backend, any MCP client.
- Specific backends, sync plugins and agents (for example Garage, Bring Your Own Cloud, Hermes Agent) are compatibility targets we test against, not assumptions. Name them only in compatibility notes, test setups and example configurations, never in core types, defaults or error messages.
- Discover backend capabilities (such as conditional writes) or make them configurable; never hard-code them for one vendor.

## Roadmap

- `docs/roadmap.md` is the plan: milestones M0–M7, each delivered as its own pull request. Keep its status column current as milestones are planned and delivered.
