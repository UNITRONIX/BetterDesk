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
- **Linux privilege boundary:** the panel never executes a repository JavaScript file through `sudo` and never writes root-owned systemd units or Go binaries. A root operator must run `sudo node <install>/scripts/linux-ensure-console-user.js` (absolute path from Settings → Updates / broker banner — not a separate clone) after installation or after a privileged layout change; this installs the fixed root-owned update broker at `/usr/local/libexec/betterdesk/betterdesk-privileged-update.js`. The broker permits `systemctl daemon-reload`, allowlisted service restarts/stops, validated BetterDesk `.env` writes and rollback from a generated backup. Explicit Rebuild failures keep that absolute command on a sticky panel so it can be copied (#535).
- **Go panel broker bridge (stage H0, 2026-12-12):** the Go server can drive the same fixed
  broker via `HOST_UPDATE_MODE=broker` (default `off`; no client-facing route or Node behaviour
  changes). `betterdesk-server/hostexec` invokes the exact sudoers-allowed argv
  (`sudo -n <node> /usr/local/libexec/betterdesk/betterdesk-privileged-update.js`, stdin JSON,
  35 s timeout) and the panel routes `GET /api/system/host/status`,
  `POST /api/system/service/{restart,stop}`, `POST /api/system/daemon/reload`,
  `POST /api/system/server-binary/{check,deploy}` mirror the broker's service and source-path
  allowlists before invoking it. A stale broker (protocol < 5) fails closed with the one-time
  root ensure command in the response, identical to the Node helper's maintenance banner.
  `GET /api/system/control-plane/status` now reports the updater owner dynamically
  (`node` / `hostexec(broker)` / `hostexec(hostd)`).
  **Verified on the test host (2026-12-12): the `betterdesk-server` systemd unit ships
  `NoNewPrivileges=yes`, so the Go service cannot invoke sudo and the broker bridge stays
  unavailable there by design — the route reports `host_path_unavailable` with the ensure
  command instead of degrading the unit. A broker path from the Go server only works on hosts
  that remove that hardening; the intended Go-native path is the hostd local socket (stage H1),
  which needs no privilege transition. Default `HOST_UPDATE_MODE=off` keeps today's behaviour
  everywhere.**
- **Host daemon (stage H1, 2026-12-13):** `betterdesk-server/cmd/hostd` is a small root-owned
  daemon the Go panel talks to over `/run/betterdesk/hostd.sock` (systemd socket activation;
  `SO_PEERCRED` must match the service uid) or `\\.\pipe\betterdesk-hostd` on Windows (pipe DACL
  pinned to SYSTEM + the panel virtual account, token-SID peer check). Wire protocol lives in
  `internal/hostproto`: one JSON envelope per connection (≤16 KB, 4-byte length framing),
  HMAC-SHA256 over a canonical serialization with a domain separator, unix-ms timestamp inside
  ±60 s, in-memory nonce FIFO (4096) against replay, fail-closed error codes the panel maps to
  HTTP. Actions in H1 are `check`, `daemon_reload`, `restart`, `stop`, each service checked
  against `/etc/betterdesk/hostd.json` allowlists (mirrored pre-invocation in the panel); file
  and deploy actions follow in H2. The key is `/etc/betterdesk/hostd.key`
  (`root:betterdesk 0640`, ≥16 bytes hex). Audit: one JSON line per request to journald plus
  `/var/log/betterdesk/hostd-audit.log` (0600), secret-shaped payload fields redacted.
  Installation is opt-in (`BETTERDESK_INSTALL_HOSTD=1` on both installers) and `HOST_UPDATE_MODE`
  stays the single switch; when the daemon is unreachable the routes fail closed with
  `host_path_unavailable` and never fall back to sudo or Node.
- **Host file actions (stage H2, 2026-12-23):** `deploy_server_binary_check`, `stage_server_binary`,
  `deploy_server_binary` and `restore_server_binary` are live in `cmd/hostd` and fail closed unless
  `hostd.json` configures all three of `serverBinaryPath` (absolute), `allowDeploySourcePrefixes`
  (absolute) and `stagingDir` (absolute); the installers render all of them. Linux: target
  `/usr/local/bin/betterdesk-server`, staging directory `/var/lib/betterdesk/updater-staging`
  (`root:root 0700`, the allowlisted source prefix itself, listed in the unit's `ReadWritePaths`);
  Windows: target `C:\BetterDesk\betterdesk-server.exe`, staging directory
  `%ProgramData%\BetterDesk\hostd\updater-staging` (SYSTEM-only DACL). Size + sha256 are **mandatory**
  for every file action: a deploy or stage without the full identity is refused (`invalid_payload`), and
  the panel computes the checksum from the staged file before it ever calls the runner. Source
  containment resolves symlinks first: the source and each prefix go through `EvalSymlinks` before the
  separator-boundary match, so a symlinked directory component inside the prefix cannot smuggle a file
  from outside it, and an unresolvable source is refused. `stage_server_binary` verifies the
  caller-supplied download (size + sha256 must match) and copies it into the daemon's root-owned staging
  directory with a post-copy re-verification; `deploy_server_binary` accepts **only** sources under that
  staging directory, backs up the **live** binary to a timestamped `.bak-*` sibling with a `.meta.json`
  provenance record (0644: the backed-up binary's commit, sha256 and size), re-verifies the staged copy,
  pins `0755 root:root` and swaps via atomic rename plus a `.last-deploy.json` sidecar. Restore picks the
  newest backup (meta files excluded), copies through a `.restore-pid` temp file and reports the restored
  commit. The Go panel (`api/updater_apply.go`) drives the whole apply: it fetches the commit-bound
  GitHub workflow artifact, gates on manifest identity (commit, goos/arch, size, sha256), downloads into
  its own scratch directory `data/updater-download/`, hands the file to `stage_server_binary`, deploys
  the returned staged path, runs single-flight with a crash-recoverable journal
  (`data/.updater_apply.json`, reconciled against the daemon's `.last-deploy.json` sidecar on startup so a
  crash between the swap and the journal update still finalizes the baseline), and restarts the service
  through the same daemon. Image-based installs keep their 409 refusal, `HOST_UPDATE_MODE=off` keeps 503,
  every mutation (including failures) is audited, and `dryRun` — for install **and** rollback — returns
  the preflight plan (rollback rehearses the newest backup and its baseline commit) without touching the
  host.
- **Managed-instance host operations (P9, Deployment Center, 2026-12-31):** `cmd/hostd` exposes five
  additional actions, advertised by `check` and served only when `hostd.json` configures
  `managedEnvPaths` and/or the `managedTLSCertPath`/`managedTLSKeyPath` pair (an older config keeps
  its exact H1/H2 surface and refuses the actions with `instance_not_configured`):
  `instance_capabilities`, `instance_read_config`, `instance_write_config`, `instance_restore` and
  `instance_write_tls`. The shared schema and validators live in `internal/hostops/instance.go` and
  are re-applied by the daemon for every call: allow-listed `.env` keys only (public address/URL,
  ports 1-65535, TLS toggles/path keys, timezone; secret-shaped keys such as `DATABASE_URL`,
  `JWT_SECRET` or `SMTP_PASS` are absent), exact absolute path allow-list matches (traversal,
  sibling prefixes, symlinked targets and symlinked parent components are refused), TLS path keys
  may only name the configured managed pair, and uploaded cert/key PEM is bounded to 8 KiB each,
  parsed as X.509, checked as a matching pair (`tls.X509KeyPair`) before any write. Config writes
  preserve unrelated `.env` lines, keep a timestamped `.bak-*` sibling, replace through a
  same-directory temp file + fsync + atomic rename and preserve the original file owner/mode; TLS
  writes are all-or-nothing (a failed key write restores/removes the certificate). `instance_restore`
  accepts only timestamped `.bak-*` siblings of an allow-listed target (or `remove` for files a
  previous write created) and keeps the backup after a restore. Restart/reload reuses the existing
  `restart`/`daemon_reload` allow-lists; there is no arbitrary file path or shell. Hostd audit lines
  now carry safe identity fields (`target`, `backupPath`, `keys`, `service`) and never values or PEM.
  The Go panel (`hostexec.InstanceManager` on the hostd client only; the JS broker is not an
  `InstanceManager` and fails closed with `instance_not_supported`) serves
  `GET /api/panel/instance/capabilities`, `POST /api/panel/instance/plan` and
  `POST /api/panel/instance/apply` (class panel, `server.config` + `role:admin`, apply also needs
  session elevation and is audited as `host_operation` action `instance_apply`, plus
  `instance_rollback` when a later step fails). Apply re-validates the plan against live host state,
  writes TLS first, then config, then restarts the allow-listed services; any failure restores the
  prior config/TLS from the timestamped backups. Containers report `environment: "docker"` and
  refuse plan/apply (`environment_not_supported`); the Docker adapter is P10. Installers render the
  narrow allow-list with read-only `0640 root:betterdesk` hostd config/key and the existing `0660`
  group socket (no sudo/root for `betterdesk`); see `docs/important/installer-contract.md`.
- **Managed-instance Docker adapter and wizard (P10, Deployment Center, 2026-12-31):** the Go console
  wizard (`web/assets/js/managed_instance.js`) renders steps from
  `GET /api/panel/instance/capabilities`: public address, ports, TLS (paths or PEM upload on bare
  metal), managed settings, service actions and a preview step that always calls
  `POST /api/panel/instance/plan` before `POST /api/panel/instance/apply` (elevation + audit). Drafts
  never persist `tls_cert_pem` or `tls_key_pem`. In a container the adapter reports `environment:
  "docker"` and never requires or mounts `docker.sock`: `write_tls` stays disabled (mount the TLS pair
  on the host), hot runtime settings stay on the existing Go settings APIs (`/settings`), and an
  optional mounted env config file named by `BETTERDESK_DOCKER_MANAGED_CONFIG_PATH` opens the same
  schema-validated read/write/restore path (atomic write, timestamped `.bak-*` backup, rollback on
  failure) inside the container. Restart and pull are offered only when an optional host-side control
  channel is configured with `BETTERDESK_DOCKER_HOST_CHANNEL_URL` (http/https base URL) and
  `BETTERDESK_DOCKER_HOST_CHANNEL_TOKEN` (optional bearer token): the panel sends
  `POST <base>/restart` (recreate the compose stack, e.g. `docker compose up -d --force-recreate`)
  and `POST <base>/pull` (pull the current image tag and recreate, e.g. `docker compose pull &&
  docker compose up -d`); the host-side service behind that URL is operator-provided and stays
  outside the container. Without a channel the plan/apply response is marked `restart_required` with
  the exact `docker compose` commands (`compose_command` / `restart_command`) for the operator to run
  on the Docker host, and the wizard shows them instead of attempting a restart.
- **Trust boundary (stage H2, stated honestly):** staging is root-owned and deploy accepts only staged
  copies, but until stage H3 the sha256 the panel hands the daemon is the checksum of the artifact **the
  panel** downloaded (verified against the workflow manifest at fetch time). A compromised panel process
  could stage arbitrary bytes that match a checksum it supplies itself, and the daemon cannot tell. The
  containment guarantees (root-owned 0700 staging, mandatory identity, symlink-resolved prefixes,
  verified atomic swap, timestamped backups) constrain *where* and *how* a file gets installed, not
  *whether the caller is trustworthy*. H3 adds signed-artifact verification so the daemon validates
  provenance independently of the caller.
- **Post-update verification and manual rollback (hostd, 2026-12-23):** after a panel apply or rollback,
  verify on the host: `systemctl is-active betterdesk-server`, then compare the live binary against the
  deploy record — `sha256sum /usr/local/bin/betterdesk-server` and
  `cat /usr/local/bin/betterdesk-server.last-deploy.json` (the sidecar names the deployed commit, sha256,
  size and backup path); `data/.update_sha` should carry the same commit. An automated post-restart
  health probe (service up + panel answering within N seconds, automatic restore on failure) is **stage
  H3** and does not exist yet — the check above is the current procedure. The daemon has no CLI surface:
  rollback is the `restore_server_binary` action on the hostd socket, triggered through the panel's
  "Roll back update" button or `POST /api/system/updater/rollback` (with `"dryRun":true` to rehearse
  first). A root operator can also restore a backup by hand:
  `sudo cp /usr/local/bin/betterdesk-server.bak-<stamp> /usr/local/bin/betterdesk-server && sudo systemctl restart betterdesk-server`,
  then record the baseline commit named in that backup's `.meta.json` into `data/.update_sha`.
- **Go data directory modes (#568):** `$RUSTDESK_PATH` (typically `/opt/rustdesk`) is **`2770 root:betterdesk`** so SQLite can create `-wal`/`-shm` when services run as `User=betterdesk`. `$RUSTDESK_PATH/ssl` stays **`2750`**. The Go binary remains **`/usr/local/bin/betterdesk-server`** (`root:root`). Ensure refuses to migrate `User=root` → `User=betterdesk` until the service account can write the data directory. Do not add `betterdesk` to the root group.
- **Broker protocol version (audit H10, 2026-11-13):** the panel reads `version` from a stdin `{ action: 'check' }` call — the same argv sudoers allows. An extra `--check` argument does not match the exact sudoers rule and is reported as "broker not installed". A broker installed by an older release predates the secrets cleanup and must be replaced by rerunning the ensure script; the panel treats a stale broker as unavailable rather than assuming feature parity. **Version 3** adds the gated `deploy_server_binary` action. **Version 4** adds an allowlisted stop operation and a dedicated SQLite→PostgreSQL environment commit. **Version 5** adds a backup operation restricted to the configured SQLite database and its sidecars; **Version 6** adds `sync_panel_trust_env`, which reads `PANEL_TRUST_SECRET` (and optional `PANEL_TRUST_ALLOWED_HOSTS`) from an allowlisted console `.env` and writes them to a private `0640 root:<service-group>` `/etc/betterdesk/panel-trust.env` loaded through a fixed `60-betterdesk-panel-trust.conf` systemd drop-in (the secret is never placed in a world-readable unit or accepted from the panel payload). None of these actions adds database secrets to the general managed-key manifest. A host whose broker predates v6 needs one root run of `node web-nodejs/scripts/linux-ensure-console-user.js`, which also syncs the panel-trust environment and restarts `betterdesk-server` when it changes. The ensure script also moves `betterdesk-server` from `User=root` (or a missing `User=`) to `User=betterdesk`; a custom service account is left unchanged and still needs the manual binary deploy.
- The fixed broker also permits only validated BetterDesk `.env` writes and
  rollback from a generated backup. Environment keys are loaded from the
  root-owned management manifest, and paths, ports, booleans and branch names
  are validated before a write.
- **No secret keys in the managed manifest (audit H10, 2026-11-13):** `DATABASE_URL`, `DB_URL`, `SESSION_SECRET`, `DEFAULT_ADMIN_PASSWORD`, `UPDATE_GITHUB_TOKEN`, `ORG_PEER_VAULT_KEY`, `API_KEY_PATH`, `API_TOKEN_EXPIRY_DAYS` and `SMTP_PASS` remain absent from `web-nodejs/config/management-capabilities.json`. Arbitrary database credential edits remain unavailable to panel configuration. The sole exception is the `migrate-database-to-postgres` broker action: after the wizard has preflighted the destination and migrated SQLite, it atomically sets only `DB_TYPE=postgres`, `DATABASE_URL` and `DB_URL`, preserving the rest of `.env` and keeping a backup. This is intentionally not a general-purpose secret-writing interface.
- **Root-owned Go binary:** when the Go server target is not writable by the console user, the panel asks the fixed root broker instead of writing directly. The broker's `deploy_server_binary` action fails closed unless the Go server runs as the **same non-root account as the console** — in that layout replacing the binary adds no privilege, because the service account already executes arbitrary code. Every other layout (Go server as root, or a different account) still requires the documented root deploy step, and the panel returns that command ready to paste. Do not add a sudoers rule for `linux-deploy-server-binary.js`, `linux-ensure-console-user.js`, or any script under the writable console tree.
- **Migration:** the panel stops the Go service before creating a timestamped SQLite/WAL backup next to the configured database. It copies a working snapshot to the console data directory so the migrator can run without write access to the root-owned Go data directory. Before migration it refuses to switch if it finds populated SQLite tables or non-default columns outside the Go migrator’s supported set, including an active legacy `auth.db`; this avoids silently dropping console-owned data. The console blocks API writes while the migration runs; existing panel sessions are not copied and users will need to sign in again after the console restart. It commits the new DSN only after migration succeeds, then restarts the server and schedules a console restart. Failures before the environment commit retain the SQLite configuration and restart the server against it. This wizard currently supports native Linux/systemd installs only; Docker and Windows service environments require separate environment-update workflows. A root operator must rerun the ensure script once to install the current broker (v6) on existing hosts and replace older broad sudoers entries; also remove any legacy `ExecStartPre=+...linux-ensure-console-user.js` line from the console unit. Verify with `sudo visudo -cf /etc/sudoers.d/betterdesk-console-updates` and `sudo systemctl cat betterdesk-console`.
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

## Retired Go-only single-container image

`Dockerfile.single` and `docker-compose.single-go.yml` were removed in 3.6.x.
Use the official installers or the single Go binary. `CONSOLE_UI=go` remains an
opt-in runtime mode, but it is no longer packaged as a separate image.

## Docker Compose (GHCR images)

When the console runs from `ghcr.io/.../betterdesk-console` (see `docker/compose/docker-compose.quick.yml`):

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
