# Contributing

Thanks for helping improve Vault Gate MCP.

## Scope

The server is vendor-neutral: it works with any S3-compatible backend, any S3 sync plugin and any MCP client. Keep code, configuration, docs and examples generic. Name specific products only in compatibility notes ([docs/compatibility.md](docs/compatibility.md)) and test setups. Discover backend capabilities or make them configurable; never hard-code them for one vendor.

## Prerequisites

Go 1.27.4 (see `go.mod`).

## Checks

Before opening a pull request, run:

```sh
gofmt -l .        # no output
go vet ./...
go test -race ./...
```

or the `make fmt`, `make vet` and `make test` targets. CI runs the same checks, plus `govulncheck`, and builds the container image.

## Integration tests

The integration tests (`go test -run Integration ./internal/storage ./internal/syncer ./internal/app`) run against a real S3-compatible server. They skip unless these variables are set:

| Variable | Meaning |
|---|---|
| `VAULT_GATE_TEST_S3_ENDPOINT` | Endpoint URL, for example `http://127.0.0.1:3900` |
| `VAULT_GATE_TEST_S3_REGION` | Region |
| `VAULT_GATE_TEST_S3_BUCKET` | A disposable bucket; each test uses a random prefix in it |
| `VAULT_GATE_TEST_S3_ACCESS_KEY` | Access key |
| `VAULT_GATE_TEST_S3_SECRET_KEY` | Secret key |

The tests use path-style addressing. CI runs them against a single-node Garage container; see the `integration` job in `.github/workflows/test.yml` for its setup. Never point them at a bucket that holds data you care about.

## Commits and pull requests

- Commit messages and pull request titles start with `feat:`, `fix:`, `chore:` or `breaking:`. They drive the releases (see [Releases](README.md#releases)); describe the required update in the body of a `breaking:` commit.
- Add or update tests for every behavior change.
- A new configuration key goes in `config.example.yaml` and the README configuration table in the same change.
- Update the docs that describe what you changed: the README, `docs/`, and [docs/security.md](docs/security.md) when authentication, permissions or limits change.

## Security issues

Don't open a public issue for a vulnerability. Follow [SECURITY.md](SECURITY.md).
