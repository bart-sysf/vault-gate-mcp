# 1.0.0 (2026-12-04)


### Bug Fixes

* keep write tool names out of the MCP server tests and assert the search ranking premise ([02cb119](https://github.com/bart-sysf/vault-gate-mcp/commit/02cb119451ffb98f195a8870210de2f6789f6462))
* reject broken listing pagination and stop fetching after a local index error ([0a6c12d](https://github.com/bart-sysf/vault-gate-mcp/commit/0a6c12dbb0567a103112b1f1542b9f80758adf26))
* report client problems in schema order and reject signed listen ports ([7d79648](https://github.com/bart-sysf/vault-gate-mcp/commit/7d796482ef1c870ec7c3196e1a282c0243948d95))


### Features

* add client policies and validate origins, stdio client, tool names and duplicate tokens ([57ef3c5](https://github.com/bart-sysf/vault-gate-mcp/commit/57ef3c5fb7402723c90e1b3133cec4ce9c757219))
* add configuration loading, defaults, secrets and validation ([74922a9](https://github.com/bart-sysf/vault-gate-mcp/commit/74922a9aa0b159c327385e61457affe8401370ff))
* add index schema migrations, note storage and full-text search ([8ce2c0e](https://github.com/bart-sysf/vault-gate-mcp/commit/8ce2c0e02a22c0375e8dc17edf36a53ddef33f67))
* add integration tests against an S3-compatible server in CI ([2865665](https://github.com/bart-sysf/vault-gate-mcp/commit/28656651681eef2d614e6b2cfee7374b3a07dc3e))
* add mirror files, recovery copies and the process lock ([5e6a286](https://github.com/bart-sysf/vault-gate-mcp/commit/5e6a28641328a17a57510d58c9b3d0426a97ee62))
* add non-root container image and compose example ([65ffad1](https://github.com/bart-sysf/vault-gate-mcp/commit/65ffad14edc6372daaa62a1453d0ea5d46145f3f))
* add note lookup, ordered iteration and folder-filtered search to the index ([8ff6a14](https://github.com/bart-sysf/vault-gate-mcp/commit/8ff6a146ee59555de7ab2496e2a0a8f8344fead3))
* add S3 storage adapter and in-memory test storage ([2b5ee9b](https://github.com/bart-sysf/vault-gate-mcp/commit/2b5ee9bd969fd276b7b3425228d81f59ae3a8297))
* add structured logging to stderr ([5447776](https://github.com/bart-sysf/vault-gate-mcp/commit/5447776ab6550a594c7c980e58f5ecf6a3a7faca))
* add the read-only MCP tools with policy filtering, stable errors and call logging ([061fcff](https://github.com/bart-sysf/vault-gate-mcp/commit/061fcff1afc9cd6f41a86bfdf2cfed968a93bede))
* add the synchronization engine with deletion guard and local reconciliation ([fa4dbda](https://github.com/bart-sysf/vault-gate-mcp/commit/fa4dbda80154f2e349e1a45f314b2b612a988d32))
* add the vault-gate-mcp command with version and healthcheck ([1bdc26d](https://github.com/bart-sysf/vault-gate-mcp/commit/1bdc26d540862175a62520140840ed3d0a85e6b9))
* add vault path rules, glob matcher and deletion guard floor setting ([be864f5](https://github.com/bart-sysf/vault-gate-mcp/commit/be864f5dfb6e24d4f10ed8a0eada4d1de6703508))
* document connecting clients, permissions, tools, errors and search syntax ([221405b](https://github.com/bart-sysf/vault-gate-mcp/commit/221405bb3db9429626c22b70787b9e2303f0efab))
* document exclusions, synchronization, the deletion guard and rebuild-index ([e49c88a](https://github.com/bart-sysf/vault-gate-mcp/commit/e49c88a91e7615962533ff1d722f015b014cefb3))
* open the SQLite index in WAL mode and verify FTS5 ([02377f2](https://github.com/bart-sysf/vault-gate-mcp/commit/02377f2d67786f065c0645b805078cebd44223af))
* serve health endpoints with graceful shutdown ([0f0dcbe](https://github.com/bart-sysf/vault-gate-mcp/commit/0f0dcbe99ea45b7082fab21d5cfd50a845a67d22))
* serve the MCP tools over authenticated Streamable HTTP and stdio ([4391fa3](https://github.com/bart-sysf/vault-gate-mcp/commit/4391fa321253a04546ea0be2646722cb123ba545))
* wire synchronization, readiness and the process lock, and add rebuild-index ([9945c13](https://github.com/bart-sysf/vault-gate-mcp/commit/9945c1375bef47e3e6f850caa9741d46428215db))
