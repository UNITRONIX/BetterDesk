# BetterDesk Update Flow

## Panel (in-app) update

- Restarting `betterdesk-server` clears the in-memory peer map. The install response sets `outboundClientsNeedReregister` when that restart succeeds, and the Updates dialog tells the operator that outbound clients can show “ID not found” until they register again on UDP 21116 (#547).

- **Reverse proxy timeouts (#464):** in-app `POST /api/settings/updates/install` and server binary rebuild can run for several minutes (Go `mod download` + `go build`). The Node route allows up to **600s**, but Nginx Proxy Manager / custom nginx often default to **`proxy_read_timeout` 60–120s**, which returns HTML 502/504 while the update may still finish on the server. Set panel location timeouts to **≥ 600s** (e.g. `proxy_read_timeout 600s; proxy_send_timeout 600s;`). Bypass: on the host run `cd /opt/BetterDeskConsole && node scripts/update-cli.js` (localhost, no proxy). The panel polls `GET /api/settings/updates/install-status` after a gateway disconnect to recover.
- Browser self-update restart confirmation should use lightweight `/api/settings/restart-status`, not heavy/authenticated `/api/settings/info`; DB/Go backend warmup can cause false restart-timeout reports.
- Use `window.BetterDesk.cacheVersion` to distinguish the old Node.js process from the restarted one, and reload with a cache-busting query after update.
- `GET /api/settings/updates/preflight?serverUpdate=1` when server files change — checks writable paths, disk space and local Go/toolchain readiness before install.
- After update, if server source changed but binary build/deploy failed, `applyUpdate` attempts **auto-rebuild** via `rebuildServerBinary` before leaving a stale marker.
- The panel always builds the Go server locally from the exact update commit. It downloads only the required `betterdesk-server/` subtree through the GitHub tree API, installs the pinned Go toolchain into the console data directory when needed, runs `go mod download` and `go build`, then deploys the resulting binary.
- The panel does not download or install a pre-built server binary from GitHub Releases or GitHub Actions. This keeps source, dependencies and the compiled binary on the same selected branch/SHA.
- Console update merges new keys from `web-nodejs/.env.example` into existing `.env` using `buildEnvSubstitutions()` (resolved paths, no raw `__PLACEHOLDER__` values).
- After server updates, `patchServiceDefinitions()` sanitizes writable/NSSM units in place; protected Linux systemd units require the explicit root maintenance step below.
- Update preflight now includes the shared management capability report. It
  separately reports whether the panel can update files, write allowlisted
  `.env` settings, restart BetterDesk services, repair permissions, create
  backups and complete a post-operation health check.
- **Linux privilege boundary:** the panel never executes a repository JavaScript file through `sudo` and never writes root-owned systemd units or Go binaries. A root operator must run `sudo node web-nodejs/scripts/linux-ensure-console-user.js` after installation or after a privileged layout change; this installs the fixed root-owned update broker at `/usr/local/libexec/betterdesk/betterdesk-privileged-update.js`. The broker permits `systemctl daemon-reload`, restart of `betterdesk-console` / `betterdesk-server`, validated BetterDesk `.env` writes and rollback from a generated backup.
- **Broker protocol version (audit H10, 2026-11-13):** the panel reads `version` from a stdin `{ action: 'check' }` call — the same argv sudoers allows. An extra `--check` argument does not match the exact sudoers rule and is reported as "broker not installed". A broker installed by an older release predates the secrets cleanup and must be replaced by rerunning the ensure script; the panel treats a stale broker as unavailable rather than assuming feature parity. **Version 3** adds the gated `deploy_server_binary` action, so a host updated only through the panel needs one root run of `node web-nodejs/scripts/linux-ensure-console-user.js` before the panel can deploy a server binary again (`tests/privilegedBroker.manifest.test.js` keeps both constants in lockstep). After that bootstrap, Settings → Updates runs as `betterdesk` and does not need root. The ensure script also moves `betterdesk-server` from `User=root` (or a missing `User=`) to `User=betterdesk`; a custom service account is left unchanged and still needs the manual binary deploy.
- The fixed broker also permits only validated BetterDesk `.env` writes and
  rollback from a generated backup. Environment keys are loaded from the
  root-owned management manifest, and paths, ports, booleans and branch names
  are validated before a write.
- **No secret keys in the managed manifest (audit H10, 2026-11-13):** `DATABASE_URL`, `SESSION_SECRET`, `DEFAULT_ADMIN_PASSWORD`, `UPDATE_GITHUB_TOKEN`, `ORG_PEER_VAULT_KEY`, `API_KEY_PATH`, `API_TOKEN_EXPIRY_DAYS` and `SMTP_PASS` are deliberately absent from `web-nodejs/config/management-capabilities.json`. Changing the DB password, the session signing key, the bootstrap admin password or the update token is a root CLI operation, never a panel action — otherwise a `server.config` session could rotate credentials and take over the account and the update channel. `tests/privilegedBroker.manifest.test.js` fails the build if a secret-bearing key creeps back in.
- **Root-owned Go binary:** when the Go server target is not writable by the console user, the panel asks the fixed root broker instead of writing directly. The broker's `deploy_server_binary` action fails closed unless the Go server runs as the **same non-root account as the console** — in that layout replacing the binary adds no privilege, because the service account already executes arbitrary code. Every other layout (Go server as root, or a different account) still requires the documented root deploy step, and the panel returns that command ready to paste. Do not add a sudoers rule for `linux-deploy-server-binary.js`, `linux-ensure-console-user.js`, or any script under the writable console tree.
- **Migration:** a root operator must rerun the ensure script once to replace older broad sudoers entries and remove any legacy `ExecStartPre=+...linux-ensure-console-user.js` line from the console unit. Verify with `sudo visudo -cf /etc/sudoers.d/betterdesk-console-updates` and `sudo systemctl cat betterdesk-console`.
- **Windows path root (#272):** `resolveProjectRoot()` must never resolve to a drive root (`C:\`). Default layout `C:\BetterDeskConsole` + `C:\BetterDesk` writes Scripts & Docker files under the console directory. `ensureParentDirForFile()` skips `mkdir` on filesystem roots (Node throws `EPERM` on `mkdir('C:\\')`). NSSM OpenService Access Denied when restarting `BetterDeskServer` is non-critical — restart the Go service manually or via `betterdesk.ps1` if needed.

### Embedded Support Client rebuild phase

When embedded Client generation is enabled, `applyUpdate()` checks the pinned
BetterDesk-Client ref separately from the BetterDesk ref. A changed Client
commit is downloaded into `data/modules/betterdesk-client-builder/` outside
the BetterDesk checkout, verified, and passed to the embedded build provider.
The worker then queues one new generation for every non-revoked Support
configuration. Each generation contains every target exposed by the active
build provider and is promoted only after every artifact passes its
manifest/checksum/SKU and no-`custom.txt` checks. The built-in local provider
is host-only; it does not queue unsupported cross-platform targets.

The update does not rebuild on every download. Existing public links continue
to serve their previous active generation until the replacement is complete.
After a restart, `clientBuilderService.syncAndQueueRebuilds()` resumes
retryable work without changing an active link to a partial generation.

## Issue #158 — server build / config preservation

### Root cause (original report)

GitHub `compare` API caps `files` at 300, so large diffs are truncated and changed Go callee files were not downloaded → inconsistent on-disk source and `undefined` build errors.

**Fix:** `ensureServerSource(remoteSHA, { force: true })` before every server compile/rebuild (panel update + Rebuild button). The helper resolves and downloads only the `betterdesk-server/` Git tree for that SHA; it never clones the complete repository. This remains required because the GitHub compare API caps `files` at 300 entries.

### Installer GitHub update

- Bash: `cp -rf src/. dest/` — PS1: `Copy-Item "$src\*" $dest` (never nest source inside existing dir if rename failed).

### Configuration merge (Skansmer / boruto79 follow-ups)

- **`.env`:** `web-nodejs/lib/envMerge.js`, `scripts/merge-env.js`, `scripts/write-installer-env-subst.js` (JSON subst file — safe for special characters in passwords). Update paths append **missing keys only** with resolved values.
- **Passwords:** Panel login uses `users.password_hash` in `auth.db` / PostgreSQL. Updates must **not** change DB passwords.
- **Services:** `patch_service_definitions` / `Patch-ServiceDefinitions` on every update when units exist; full `Setup-Services` only when missing or when operator confirms recreate (`[y/N]` prompt) / `UPDATE_REFRESH_SERVICES=true`.
- **Script update failure:** GitHub update returns non-zero if Go server binary compile fails.
- **Tracked commit:** both Bash and PowerShell installers resolve the downloaded
  commit SHA through Git or the GitHub API. Tar/ZIP fallback updates refuse to
  advance tracking when the commit cannot be verified.
- **Failure recovery:** panel updates create a manifest for changed console,
  server and installer files. Critical failures automatically restore the
  manifest and any deployed server binary backup unless `autoRollback` is
  explicitly disabled.

### Stale panel warning after script / Docker update (#192)

`data/.last_update_result.json` stores the last **in-panel** update outcome. A failed panel attempt (e.g. `EACCES` on root-owned `/opt/` files) can leave a red banner even when a later **script** or **Docker** update succeeded.

An update is not considered complete until the critical source/binary steps
finish. `.update_sha`, `.agent_source_sha` and the stale-result marker are
updated only after that point. Before applying changes, the panel also checks
the writable data path and available disk space (override the 512 MiB minimum
with `UPDATE_MIN_FREE_MB` when a deployment has a documented different
requirement). If the host exposes `statfsSync` without usable block
statistics, the check is reported as unsupported rather than blocking every
Windows update.

The same cross-platform protocol harness is available after installation:

```bash
node scripts/installer-protocol-check.js \
  --api-url http://127.0.0.1:21114/api/health \
  --panel-url http://127.0.0.1:5000/health \
  --port 127.0.0.1:21116
```

Use `21121` instead of `21114` for the Docker single-container layout. The
harness distinguishes TCP reachability from HTTP success, accepts a recorded
3xx redirect, validates HTTPS certificate SANs by default, and supports
`--insecure` only for explicitly disposable/self-signed checks.

| Update path | Clears stale banner |
|-------------|---------------------|
| Settings → Updates (panel, success) | Yes — or only critical failures persisted |
| `betterdesk.sh` GitHub update | Yes — removes `.last_update_result.json` when writing `.update_sha` |
| `betterdesk.ps1` GitHub update | Yes — same as Bash |
| `betterdesk-docker.sh` GitHub rebuild | Yes — host `web-nodejs/data` + running console volume |
| `docker compose pull` (GHCR images) | Yes — console startup syncs image SHA and prunes stale result |

## Docker Compose (GHCR images)

When the console runs from `ghcr.io/.../betterdesk-console` (see `docker-compose.quick.yml`):

- Updates are **image-based**, not in-app GitHub file download + Go compile.
- Each console image embeds the build commit (`BETTERDESK_IMAGE_SHA` / `/app/.image-commit`). On startup the panel syncs `data/.update_sha` to that value, clears stale `.server_binary_stale` markers, and drops obsolete `data/.last_update_result.json` from earlier in-app attempts (#192).
- Settings → Updates shows **pull instructions** (`docker compose pull && docker compose up -d`) instead of Install / Rebuild server binary.
- `POST /api/settings/updates/install` and `rebuildServerBinary()` are rejected in this mode.

After pulling new images, recreate containers so the console picks up the embedded commit from the new image tag.

**GHCR tags:** prefer pinning `BETTERDESK_IMAGE_TAG` to a release semver (compose / `install.sh` default). `latest` is the rolling tip of the last successful **stable** image publish (Release / `main`); `dev` tracks development builds and is republished after each `dev` version bump via an explicit workflow dispatch (#401 — GITHUB_TOKEN bump pushes do not start image builds by themselves). See [DOCKER_QUICKSTART.md](../docker/DOCKER_QUICKSTART.md), [#387](https://github.com/UNITRONIX/BetterDesk/issues/387), and [#401](https://github.com/UNITRONIX/BetterDesk/issues/401).

## Update channel (stable / development)

Native installs track GitHub **branch HEAD** (not tags) via `UPDATE_GITHUB_BRANCH` in `web-nodejs/.env`:

| Channel | Branch | Default |
|---------|--------|---------|
| Stable | `main` | Yes — production releases |
| Development | `dev` | Opt-in — latest work-in-progress |

Operators can switch in **Settings → Updates → Update channel**, or via installer scripts (Update → Switch update channel). See [branching-and-versioning.md](branching-and-versioning.md).

Changing channel does **not** reset `data/.update_sha`; the next update check may show a large diff against the new branch.
