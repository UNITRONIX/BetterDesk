# GitHub Actions — troubleshooting

Quick map of CI workflows, common failures, and local commands that mirror branch protection checks.

## Accidental stable release (e.g. 3.6.0 from a docs PR)

Merging any non-`[version-bump]` PR into `main` used to always mint a **minor**
release. That is wrong for sponsors/docs. Guard is in
[`version-bump.yml`](../../.github/workflows/version-bump.yml) job
`release-stable` (`docs(` / `skip-release`).

If a bad release already published: delete the GitHub Release + tag `vX.Y.Z` +
branch `release/vX.Y.Z`, confirm Latest points back at the previous stable, then
land the guard before re-enabling the workflow.

## Required checks (branch protection)

| Check context | Workflow / job | What it enforces | Local mirror |
|---|---|---|---|
| **`verify`** | Installer CI — `verify` | Tier 1/2 files match `VERSION` | `node scripts/bump-version.js --verify` |
| **`gitleaks`** | Security — `gitleaks` | Gitleaks + operator fingerprint ban + port/i18n/security policy scripts | `gitleaks detect --source . --config .gitleaks.toml` and `bash scripts/check-no-sensitive-paths.sh` |
| **`test-and-audit`** | Web Console CI — `test-and-audit` | `npm ci`, moderate+ audit, Jest | `cd web-nodejs && npm ci && npm audit --omit=dev --audit-level=moderate && npm run test:ci` |

## Why many jobs run after one push

A single push to `dev` can trigger:

1. First wave: Security (Gitleaks + CodeQL), path-filtered CI (console, installer, Go server), Version Bump (`bump-dev`)
2. Second wave: Version Bump commit → version bump runs again; Docker Publish `:dev` (explicit dispatch)

Merges to `main` add tag + release + server binary builds. This is expected; failures look worse than they are when several independent checks fail for different reasons.

## Common failures

### Version parity (`verify`) — `betterdesk.sh: expected X, got Y`

Version drift in installer scripts. Fix:

```bash
node scripts/bump-version.js --sync
node scripts/bump-version.js --verify
```

### Gitleaks (`gitleaks`) — `leaks found`

Operator fingerprints must not appear in tracked sources:

- Lab LAN host `192.168.0.x` (specific test IP blocked — use `203.0.113.x` in docs/examples)
- Developer home paths under `/home/...` (build machines must not leak into commits)
- SSH `user@internal-ip` patterns from private runbooks

Sidecar binaries under `betterdesk-agent-client/src-tauri/binaries/` are **not** committed; they are built locally/CI with `go build -trimpath` via `build.rs`.

### Web Console CI — Jest failures

```bash
cd web-nodejs
npm ci
npm run test:ci
```

### Web Console CI — `npm audit`

Moderate+ production vulnerabilities fail CI. Fix with dependency bumps or documented `overrides` in `web-nodejs/package.json`.

### CodeQL red on Dependabot PRs

Dependabot PRs skip SARIF upload (GitHub permission limitation). Analysis still runs; push to `dev`/`main` uploads results. This is intentional in [`.github/workflows/security.yml`](../../.github/workflows/security.yml) (job `analyze`).

### Version Bump (`bump-dev`) — `GH006: Protected branch update failed`

`dev` is **not** meant to use the same branch protection as `main`. Direct pushes
(including the bot bump) should work. If Actions fails with GH006 / “Changes must
be made through a pull request”, remove pull-request / required-check rules from
**`dev` only** (leave `main` fully protected).

[`version-bump.yml`](../../.github/workflows/version-bump.yml) job `bump-dev`
pushes `chore: bump version … [version-bump]` straight to `dev`, then dispatches
`docker-publish` for `:dev`.

### Version Bump (`bump-dev`) — `failed to push some refs` (rebase loop)

Concurrent pushes to `dev`. Workflow retries with `git pull --rebase`. If it
persists, wait for the other push to finish and re-run the failed job.

### Release server — Go version mismatch

[`release-server.yml`](../../.github/workflows/release-server.yml) uses `go-version-file: betterdesk-server/go.mod` (same as Go Server CI).

## Pre-merge checklist (`dev` → `main`)

See [PRE_RELEASE_CHECKLIST.md](../PRE_RELEASE_CHECKLIST.md). Minimum before opening the release PR:

```bash
node scripts/bump-version.js --verify
cd web-nodejs && npm ci && npm audit --omit=dev --audit-level=moderate && npm run test:ci
gitleaks detect --source . --config .gitleaks.toml
bash scripts/check-no-sensitive-paths.sh
```
