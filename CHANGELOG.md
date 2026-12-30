Newer releases are on [GitHub](https://github.com/bart-sysf/vault-gate-mcp/releases). This file ends at version 1.4.0.

# [1.4.0](https://github.com/bart-sysf/vault-gate-mcp/compare/v1.3.1...v1.4.0) (2026-12-28)


### Bug Fixes

* bound path length and treat folder names that end in .md alike ([164f821](https://github.com/bart-sysf/vault-gate-mcp/commit/164f821aaecc65d93267bc47d3dddc8eb0d59668))
* bound the space conflict copies and backups take ([2ef97b2](https://github.com/bart-sysf/vault-gate-mcp/commit/2ef97b22fd6c7770ea03638e0bacb79e31f1f68a))
* build with Go 1.27.5 for its standard library security fixes ([a767827](https://github.com/bart-sysf/vault-gate-mcp/commit/a7678273c08c91631d4538590d691fedd41a217c))
* document the limits per client ([89d7339](https://github.com/bart-sysf/vault-gate-mcp/commit/89d73395e2e254d6587204958f2012a8e04a3e3d))
* keep running after a crash in a tool and shorten long paths in the log ([8137e2c](https://github.com/bart-sysf/vault-gate-mcp/commit/8137e2ccab59f808052d1146b519ae6d255edd83))
* match trusted proxies written as mapped or zoned addresses ([6d1497e](https://github.com/bart-sysf/vault-gate-mcp/commit/6d1497e337a62cb6a051f66fe12f7f6b8cbd00c2))
* read note metadata in proportion to its size ([f5f2961](https://github.com/bart-sysf/vault-gate-mcp/commit/f5f296134d515eb31a2a10b946d60877d4834fa7))
* take one message per request and limit requests per minute ([3e41782](https://github.com/bart-sysf/vault-gate-mcp/commit/3e417821dd0b75f3d5cca48277e106b53f573c48))


### Features

* log the client address behind a proxy and limit the container log ([e1a1992](https://github.com/bart-sysf/vault-gate-mcp/commit/e1a19925feefc15e214bc5552df333585af596d2))

## [1.3.1](https://github.com/bart-sysf/vault-gate-mcp/compare/v1.3.0...v1.3.1) (2026-12-05)


### Bug Fixes

* bound /mcp body reads, idle connections, header size and per-client concurrency ([c603b84](https://github.com/bart-sysf/vault-gate-mcp/commit/c603b84084b4c03adb4ab999a57f7e2562106420))
* bound how long a rejected /mcp request can hold its connection ([c6e5594](https://github.com/bart-sysf/vault-gate-mcp/commit/c6e5594ad901d245f064ee10a3bce76959835fde))
* match deny patterns after case folding and NFC normalization ([430adcf](https://github.com/bart-sysf/vault-gate-mcp/commit/430adcfca6740478d25d6c3047ccc766286534cb))
* read /mcp bodies only after authentication and the concurrency slot ([afc2ce7](https://github.com/bart-sysf/vault-gate-mcp/commit/afc2ce7df3a57d22c4b1d955e7b3438387564a88))

# [1.3.0](https://github.com/bart-sysf/vault-gate-mcp/compare/v1.2.0...v1.3.0) (2026-12-05)


### Bug Fixes

* count YAML keys toward the frontmatter cap and split tags on any whitespace ([82b571a](https://github.com/bart-sysf/vault-gate-mcp/commit/82b571ab429df6d30666a0e9f85fa045733b410a))


### Features

* add the Obsidian metadata parser ([9cdffd2](https://github.com/bart-sysf/vault-gate-mcp/commit/9cdffd223c80000c3d56eba941a8635e80ad552d))
* add the Obsidian metadata tools and tag filter for search ([6409f94](https://github.com/bart-sysf/vault-gate-mcp/commit/6409f940970ee28bb5d3aee041fe402a1f9053ea))
* cover metadata tools and the metadata upgrade end to end ([482923b](https://github.com/bart-sysf/vault-gate-mcp/commit/482923b72493322ff54e06ac0c7083f446bf579d))
* re-extract outdated note metadata during Reconcile ([ccfae0c](https://github.com/bart-sysf/vault-gate-mcp/commit/ccfae0c0ed04b7763ba9108009a19c52c911d5c3))
* store note metadata in the index with migration 0004 ([5b2f1ab](https://github.com/bart-sysf/vault-gate-mcp/commit/5b2f1ab7bdf45a74833668c626ff3447bff64bc8))

# [1.2.0](https://github.com/bart-sysf/vault-gate-mcp/compare/v1.1.0...v1.2.0) (2026-12-05)


### Bug Fixes

* review follow-ups for guarded updates ([186daa6](https://github.com/bart-sysf/vault-gate-mcp/commit/186daa6e4202db8438668a44c28fd549dc2c8431))


### Features

* add append and edit content rules for note updates ([3d3e817](https://github.com/bart-sysf/vault-gate-mcp/commit/3d3e817c6120f293844c2f39b5ca51ffe84a432c))
* add append_note, edit_note and replace_note MCP tools ([fd0bab3](https://github.com/bart-sysf/vault-gate-mcp/commit/fd0bab3a775e1071f6c553f74240a2d2b5c46f65))
* add base_hash to the operation journal (migration 0003) ([d978a53](https://github.com/bart-sysf/vault-gate-mcp/commit/d978a53f1161cf3881d5b263a0fa1db5155615a2))
* add CanUpdate and WriteMode to the client policy ([966d321](https://github.com/bart-sysf/vault-gate-mcp/commit/966d3213fe7df01982abb95033a5a0e3092b7d94))
* add the history command to list backups, pending and conflict copies ([37866ee](https://github.com/bart-sysf/vault-gate-mcp/commit/37866ee6f1ff50aae7c686cef014c0be097f80f1))
* guarded and conditional note updates in the writer ([91ffbd5](https://github.com/bart-sysf/vault-gate-mcp/commit/91ffbd57f0487c7b8e1554c7d15cb4bcb53742c3))
* reject conditional write mode without conditional overwrites ([3c61213](https://github.com/bart-sysf/vault-gate-mcp/commit/3c612132caff49f97929d0ab3f6ff8a405fd560d))
* store backup, pending and conflict records in the history directory ([fe435f6](https://github.com/bart-sysf/vault-gate-mcp/commit/fe435f6847058203bad4283a4b6211ebfb9a5c8e))

# [1.1.0](https://github.com/bart-sysf/vault-gate-mcp/compare/v1.0.0...v1.1.0) (2026-12-05)


### Bug Fixes

* reject creating a note at a path that is a folder of existing notes ([666d7d6](https://github.com/bart-sysf/vault-gate-mcp/commit/666d7d6ec5f702e6ed6bc436858c8630e54fe5dd))
* review follow-ups for create-only writes ([ad69112](https://github.com/bart-sysf/vault-gate-mcp/commit/ad691128f31cca200fb66c2653fe47a193e8c774))
* test the sibling-prefix case and folder-before-size order ([cc373d1](https://github.com/bart-sysf/vault-gate-mcp/commit/cc373d1ee76b4e4a3a6bfea87e3e7c10278b67e7))


### Features

* create_note and propose_note_update MCP tools ([1b49b9b](https://github.com/bart-sysf/vault-gate-mcp/commit/1b49b9bd8f82dffeee12a74939b6ca4e0f0238b7))
* document create-only writes ([eb7d790](https://github.com/bart-sysf/vault-gate-mcp/commit/eb7d790f9511d6d506278d718de890b62640156f))
* operation journal in index migration 0002 ([a274e19](https://github.com/bart-sysf/vault-gate-mcp/commit/a274e1922613049da5b26d787fbc4ad820994b67))
* policy CanWrite and CanCreate ([6f40a0c](https://github.com/bart-sysf/vault-gate-mcp/commit/6f40a0c695095a160d41721c007a97ac44969f8f))
* single-attempt conditional Put, Memory conditions and the conditional-write probe ([8bb0411](https://github.com/bart-sysf/vault-gate-mcp/commit/8bb04110d3bc1fb9030dc4efc1fb0d02f092ffa5))
* syncer ApplyLocal and after-poll hook ([991f990](https://github.com/bart-sysf/vault-gate-mcp/commit/991f9904bc17bbf2a5589baf4f8f7df9b77acaf1))
* wire the writer, capability probe and write tools into the app ([0332839](https://github.com/bart-sysf/vault-gate-mcp/commit/0332839c9567dad693a5ded3478167f7b9a8698e))
* writer package for create-only, journaled note creation ([d02fc4b](https://github.com/bart-sysf/vault-gate-mcp/commit/d02fc4bcb3c237aefec16bdc909c067b1c81d644))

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
