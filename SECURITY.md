# Security policy

## Supported versions

Only the latest release receives security fixes.

## Reporting a vulnerability

Report vulnerabilities privately through GitHub's **Report a vulnerability** button on the repository's **Security** tab. Please don't open a public issue.

Include:

- the server version (`vault-gate-mcp --version`);
- the relevant configuration, without tokens, keys or other secrets;
- the steps to reproduce;
- the impact you expect.

Reports are handled on a best-effort basis. Fixes ship as a new release, and the advisory credits you if you want.

## Security model

The threat model, the controls and a deployment checklist are in [docs/security.md](docs/security.md).
