# Branching and versioning

BetterDesk uses two Git branches and automated product versioning across the repository.

## Branches

| Branch | Role | Version bump | GitHub Release |
|--------|------|--------------|----------------|
| **`dev`** | Active development; default target for pull requests | **+0.0.1** on every push (CI commit `[version-bump]`) | No — Docker images tagged `dev` / `sha-*` on GHCR |
| **`main`** | Stable production; stricter review and [PRE_RELEASE_CHECKLIST.md](../PRE_RELEASE_CHECKLIST.md) | **+0.1.0** when a PR is merged into `main` | Yes — tag `vX.Y.Z`, GitHub Release, server binaries, semver Docker tags |

### Typical flow

1. Feature branches merge into **`dev`** (patch version auto-increments).
2. When ready for production, open a PR **`dev` → `main`** and complete the release checklist.
3. On merge, CI bumps minor version, tags, and publishes a release.
4. Merge **`main` → `dev`** so development continues from the new minor baseline (e.g. `3.1.0` → next dev commits `3.1.1`, `3.1.2`, …).

### Merges into `main` — version behaviour

| PR marking | Effect |
|------------|--------|
| Normal release / `dev` → `main` | **+0.1.0** + tag + GitHub Release |
| Title or label **`hotfix`** | **+0.0.1** (stay on current minor, e.g. 3.5.x) + tag + Release |
| Title `docs(` / `docs:` / `[skip-release]`, or label `docs` / `skip-release` | **No bump** — no tag, no Release |

**Do not** merge docs-only / sponsors-only PRs with a `feat`/`fix`/`chore` title into
`main` — that still looks like a release and will mint the next minor (e.g. 3.6.0).
Land those on `dev` first; for a public default-branch update use the **no-bump**
markers above (Cursor rule: `.cursor/rules/main-skip-release.mdc`).

```mermaid
gitGraph
   commit id: "3.0.0"
   branch dev
   checkout dev
   commit id: "3.0.1"
   commit id: "3.0.2"
   checkout main
   merge dev id: "3.1.0 release"
   checkout dev
   merge main id: "sync 3.1.0"
   commit id: "3.1.1"
```

## Product version files (Tier 1 + 2)

Canonical version: root [`VERSION`](../../VERSION) file.

Every automated bump updates these together:

**Tier 1**

- `VERSION`
- `web-nodejs/package.json` (npm mirror; panel reads root `VERSION` via `web-nodejs/lib/productVersion.js`)
- `betterdesk-server/VERSION` and `betterdesk-server/internal/productversion/VERSION` (Go `go:embed` + builds)
- `betterdesk.sh`, `betterdesk.ps1`, `betterdesk-docker.sh`
- `CHANGELOG.md` (moves `[Unreleased]` → new section)
- `README.md` (version badge)

**Tier 2 (Docker)**

- `docker/Dockerfile`, `docker/Dockerfile.server`, `docker/Dockerfile.console`
- `docker/compose/docker-compose.quick.yml`, `docker/compose/docker-compose.quick.macvlan.yml`
- `docker/entrypoint.sh`, `docker/docker-entrypoint.sh`

The web console and Go server should report the **same product semver** after a normal install, panel update, or release build. Settings → Server Information shows both the product version and the live Go server version from `/api/health`.

Sub-project versions (`betterdesk-mgmt`, `betterdesk-agent-client`, SDKs) are **not** bumped with the main product unless explicitly requested.

### Maintainer commands

```bash
# Verify all Tier 1/2 files match VERSION (CI runs this too)
node scripts/bump-version.js --verify

# List every path touched by automated bumps (used by CI git add)
node scripts/bump-version.js --list-paths

# Manual bump (normally CI handles this)
node scripts/bump-version.js --patch    # +0.0.1
node scripts/bump-version.js --minor    # +0.1.0
node scripts/bump-version.js --set 3.2.0
node scripts/bump-version.js --patch --dry-run
```

## GitHub repository settings (operator)

Configure once in GitHub (not in git):

1. **Default branch → `dev`** — new clones and PRs target active development.
2. **Protect `main`** — require PR, require status checks (`test-and-audit`, `gitleaks`, `verify`), disallow direct push.
3. **Optional: protect `dev`** — require CI on PRs without release checklist.

## Update channel (stable / development)

Installations pull updates from a GitHub branch:

| Channel | Branch | Use case |
|---------|--------|----------|
| **Stable** | `main` | Production (default) |
| **Development** | `dev` | Early testing |

### Panel (Settings → Updates)

Select **Stable (main)** or **Development (dev)** and click **Apply channel**. The setting is stored in `web-nodejs/.env` as `UPDATE_GITHUB_BRANCH`. Systemd loads it via `EnvironmentFile`; Windows NSSM loads `.env` at console startup.

After switching channel, run **Check for updates** — the tracked commit SHA is kept, so the first check against a new branch may show a large diff.

### Installer scripts

- **Linux:** `betterdesk.sh` → Update → **Switch update channel**
- **Windows:** `betterdesk.ps1` → Update → **Switch update channel**
- **Docker:** `betterdesk-docker.sh` → Update → **Switch update channel**

Environment variable (all paths):

```bash
UPDATE_GITHUB_BRANCH=main   # stable
UPDATE_GITHUB_BRANCH=dev    # development
```

## CI workflows

| Workflow | Trigger | Action |
|----------|---------|--------|
| `version-bump.yml` | Push to `dev`; PR merged to `main` | dev: patch bump + direct commit `[version-bump]` (dev is lightly protected), then dispatch `docker-publish` `tag=dev`. main: minor bump (+0.1.0; `hotfix` label/title → +0.0.1), tag, GitHub Release, dispatch `release-server`/`docker-publish`, verify assets, open the bump PR |
| `security.yml` | Push/PR; weekly schedule; manual | Required `gitleaks` job (directory scan + policy gates), CodeQL (JavaScript/TypeScript, Go, Python, Actions) on push/PR, dependency review on PRs, weekly full-history secret scan and published-image rescan |
| `web-nodejs-ci.yml` | Push/PR touching `web-nodejs/**` or root package files | Jest, frontend syntax, npm audit for the console and the root tooling lockfile |
| `installer-ci.yml` | Push/PR touching installers, Docker assets or version files | Bash/PowerShell syntax, installer reliability tests, compose validation, required version parity (`verify`) |
| `go-server-ci.yml` | Push/PR touching `betterdesk-server/**` | `go vet`, race tests, govulncheck, mesh interop |
| `release-server.yml` | Tag `v*`; push touching the server | Go server, hostd and migration binaries; tag runs attach binaries + checksums to the Release |
| `docker-publish.yml` | Release published; dispatch from `version-bump` | GHCR images: multi-arch (amd64 then native ARM, soft-merge #476), SBOM + Trivy SARIF per image. `latest` on stable release, semver on `v*` tags, `dev` via dispatch (GITHUB_TOKEN pushes do not re-trigger workflows) |
| `remote-gateway-supply-chain.yml` | Push/PR touching `remote-gateway/**`; weekly | Pinned upstream source, checksum and license verification, Go tests |
| `remote-gateway-update.yml` | Weekly schedule | Dependency update PR against `dev` |
| `rustdesk-upstream-watch.yml` | Mon/Wed/Fri schedule | Upstream RustDesk release watch |

## First stable release note

If `VERSION` is `3.0.0` but no `v3.0.0` tag exists yet, create it once manually after enabling this workflow, or merge the first PR to `main` to let CI publish `v3.1.0`.
