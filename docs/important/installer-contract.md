# BetterDesk installer contract

This document defines the supported lifecycle contract for BetterDesk
installation paths. The contract is intentionally platform-neutral; each
installer may use native service tooling, but must provide the same observable
result.

## Supported entry points

| Path | Runtime | Scope |
|---|---|---|
| `install.sh` | Linux | Docker quick install, native bootstrap, Docker rescue/uninstall |
| `betterdesk.sh` | Linux | Native server and console lifecycle manager |
| `betterdesk.ps1` | Windows | Native server and console lifecycle manager |
| `betterdesk-docker.sh` | Linux + Docker | Compose lifecycle, rescue, migration and diagnostics |
| `betterdesk-agent/install/install.sh` | Linux | Native agent install/uninstall |
| `betterdesk-agent/install/install.ps1` | Windows | Native agent install/uninstall |
| `betterdesk-support-agent/install.go` | Linux, Windows, macOS | Support-agent self-install/uninstall |
| `scripts/installer-protocol-check.js` | Linux, Windows, Docker | Shared HTTP/HTTPS, redirect, SAN and TCP verification |

`install.sh` defaults to the stable `main` channel on every branch. Development
installations must explicitly pass `--branch dev` (or `BETTERDESK_BRANCH=dev`),
including when downloading the script from `dev`. The bootstrap resolves one
commit SHA and pins downloaded components and the native checkout to that SHA.
The selected branch is persisted as `UPDATE_GITHUB_BRANCH` so future updates
stay on the same channel. The default is interactive; unattended installation
requires `--auto`. Download the complete script before executing it, as shown
in the repository README; HTTPS and syntax checks are not publisher signatures.

## Manager commands and self-update

Linux managers register themselves as callable commands (idempotent symlinks in
`/usr/local/bin`):

| Command | Manager |
|---|---|
| `betterdesk-config` | `betterdesk.sh` |
| `betterdesk-docker` | `betterdesk-docker.sh` |

Windows registers `%ProgramData%\BetterDesk\bin\betterdesk-config.cmd`, a shim
that runs `betterdesk.ps1` and is appended to the machine `PATH`.

All managers accept a channel and a script-only update:

```sh
betterdesk-config --branch main|dev
betterdesk-config --update          # full update, no menu
betterdesk-config --self-update     # replace betterdesk.sh only
```

The self-update downloads the manager script from the resolved commit SHA,
rejects syntax errors (`bash -n` / PowerShell parser), records
`.update-meta` and only then replaces the file atomically. It never touches the
server, console or database. The update channel is stored in
`UPDATE_GITHUB_BRANCH`; `--branch` wins for the current run and is persisted
when an installation exists.

The legacy `build-betterdesk.*` wrappers and `betterdesk-server/deploy.sh` were
removed in 3.6.x. Use the official entries above; they are the only supported
production install and update paths.

## Instance ownership and the managing account

Native Linux installs start as root but hand the instance to one service
account, `betterdesk`. Install, update and repair create or reuse that account
and then `chown -R betterdesk:betterdesk` the console tree and the
`/opt/rustdesk` data and configuration (`.env`, `auth.db`, SQLite/PostgreSQL
state, `.api_key`, `id_ed25519`, `mesh_agent_server.pem`, `master.key`) with
mode `0600` for secrets. Server and hostd binaries stay `root:root 0755`; TLS
material stays `root:betterdesk 0640` because certbot and its reload hook run
as root. Systemd units already use `User=betterdesk`; `betterdesk-hostd`
remains the root helper.

Because the account owns the files, `--status` and `--diagnostics-bundle`
return the same result for `betterdesk` as for root. Mutating commands invoked
without root escalate through a narrow sudoers entry installed beside the
command:

```
# /etc/sudoers.d/betterdesk-config (0440 root:root)
betterdesk ALL=(root) NOPASSWD: /usr/local/bin/betterdesk-config
```

The installer refuses to write that entry unless the resolved manager target
is root-owned and not group or world writable; a writable target would turn
the grant into full root access. Docker images already run the services as the
remapped `PUID/PGID` account (`docker/ensure-app-user.sh` remaps it and the
entrypoints `chown` the bind mounts before `su-exec`), so containers follow
the same single-owner model.

## Managed-instance host operations (P9)

The Deployment Center managed-instance wizard manages a bare-metal instance
only through the root-owned `betterdesk-hostd` daemon over its group-scoped
socket. The installers render a closed allow-list into `/etc/betterdesk/hostd.json`
(Windows: `%ProgramData%\BetterDesk\hostd\hostd.json`):

- `managedEnvPaths` — the single instance `.env` file the daemon may read and
  atomically rewrite (`<CONSOLE_PATH>/.env`, overridable with
  `HOSTD_MANAGED_ENV_PATH`).
- `managedTLSCertPath` / `managedTLSKeyPath` — the fixed TLS cert/key pair the
  daemon may replace after PEM validation (`<RUSTDESK_PATH>/ssl/betterdesk.crt`
  and `.key`, overridable with `HOSTD_MANAGED_TLS_CERT_PATH` /
  `HOSTD_MANAGED_TLS_KEY_PATH`). Both must share one directory.
- `allowRestart` / `allowStop` — the existing BetterDesk service allow-list
  (`betterdesk-server`, `betterdesk-console`); the managed-instance restart step
  uses the same list.

The `betterdesk` account receives no general root/Administrator rights and no
sudoers entry for hostd. Its only access is:

- read-only `0640 root:betterdesk` on `hostd.json` and `hostd.key`;
- membership in the `0660 betterdesk` hostd socket
  (`/run/betterdesk/hostd.sock`, systemd socket activation);
- on Windows, read-only `icacls` entries for the panel service SID on the key
  and config plus the pipe DACL.

The daemon runs as root/LocalSystem with `ProtectSystem=strict`; its
`ReadWritePaths` are limited to the audit log directory, the server binary
directory, the root-owned staging directory, the managed `.env` directory and
the managed TLS directory. `.env` and TLS rewrites go through a same-directory
temp file plus atomic rename, keep a timestamped `.bak-*` sibling and preserve
the original ownership/mode (new TLS files are `0640` owned by
`root:betterdesk`). The `betterdesk` service account itself still cannot write
TLS material, hostd config or the server binary. Docker entrypoints export
`BETTERDESK_RUNNING_IN_CONTAINER=true`; containers never run hostd and never
mount `docker.sock` by default, so the panel reports the `docker` environment
instead of offering privileged file operations. The Docker adapter (P10)
exposes only what the container can do: hot settings through the existing Go
settings APIs, an optional mounted env config file named by
`BETTERDESK_DOCKER_MANAGED_CONFIG_PATH` (same allow-list, atomic write,
timestamped backup and rollback), and restart/pull only through an optional
host-side control channel configured with `BETTERDESK_DOCKER_HOST_CHANNEL_URL`
(+ optional `BETTERDESK_DOCKER_HOST_CHANNEL_TOKEN`), which receives
`POST /restart` and `POST /pull`. Without that channel the wizard reports
"restart required" and shows the exact `docker compose` commands; no installer
or compose file mounts `docker.sock` for this feature.

Dry-run check: `scripts/test-hostd-managed-instance.sh` renders
`render_hostd_config_json` and verifies the allow-list and permission rules
without touching users or services; `scripts/test-installer-safety.ps1` checks
the PowerShell `Get-HostdManagedInstanceConfig` equivalent.

## Read-only status and diagnostics bundles

All managers expose the same inspection commands:

```sh
betterdesk-config --status --json
betterdesk-docker --status --json
betterdesk-config --diagnostics-bundle --out /tmp/bd
```

- `--status` prints installation state (manager, version, branch, install
  status, binaries/database/services, master key presence, update SHA) and a
  `problems` list. `--json` emits one line with schema
  `betterdesk.installer.status.v1`. Linux managers allow both without root.
- `--diagnostics-bundle [--out DIR]` writes a local `tar.gz`/`.zip` with
  `status.json`, system info, service state/log tails, paths, ports, container
  state, version markers and a redacted `.env`. With `--json` only the archive
  path is printed. Bundles are created locally and never uploaded; redaction is
  pattern-based, so operators must review the archive before attaching it to a
  GitHub issue.
- Menu entry `G` runs the same bundle locally on all managers.

Linux managers also write a redacted per-run log to
`/var/log/betterdesk/installer-<timestamp>-<pid>.log` (root runs, override with
`BETTERDESK_LOG_DIR`, disable with `BETTERDESK_NO_LOG=1`). On failure the last
40 lines are copied to `<log>.failure.log` and the path is printed.

## Lifecycle guarantees

Every official installer must implement or explicitly reject these operations
with a clear message and non-zero exit code:

1. **Preflight** — verify platform, privilege, dependencies, writable paths,
   available disk space, required ports, network access and compatible version.
   Official managers also expose a read-only capability report for `update`,
   `config`, `restart`, `permissions`, `backup` and `health`. Use
   `--check-permissions` before panel-managed maintenance when diagnosing a
   host.
2. **Fresh install** — create only the required directories and services,
   preserve operator-supplied secrets, initialize the selected database and
   finish with a health check.
3. **Update** — download a complete, validated source/image, preserve runtime
   state, apply migrations, deploy writable binaries atomically, restart
   affected services and write the commit/version marker only after
   verification. Root-owned Linux systemd units and Go binaries require the
   documented root maintenance/deploy step; the panel must not sudo mutable
   repository scripts.
4. **Repair** — restore missing binaries, dependencies, permissions, service
   definitions and TLS material without requiring legacy RustDesk artifacts for
   the Go deployment. `--repair-permissions` is idempotent and does not delete
   databases, keys or Docker volumes.
5. **Validate/diagnose** — report actionable errors and warnings without
   changing data in read-only diagnostic mode.
6. **Backup and restore** — include the database, keys, `.env` and other
   runtime credentials; restore must validate the backup manifest before
   writing files.
7. **Uninstall** — stop and remove all service variants created by the
   installer. Default uninstall preserves data; an explicit purge may remove
   data, volumes and generated firewall rules.
8. **Reinstall** — be safe after a non-purge uninstall and preserve state when
   the operator chooses to keep it.

## Self-healing and conflict checks

Native managers must recover from an interrupted installation without manual
edits:

- **Node.js runtime** — NodeSource is tried first; if the distribution release
  is not supported by NodeSource yet, the manager falls back to the
  distribution `nodejs`/`npm` packages and still requires Node.js 22+. A unit
  is never written with an `ExecStart` that points at a missing binary.
- **Console runtime repair** — `betterdesk.sh --repair-console-dependencies`
  and Repair → Repair console dependencies also restore a missing `.env`,
  `node_modules` and `betterdesk-console.service`, preserve the selected
  database backend and existing secrets, then verify the panel health. A
  failed console start triggers the same repair (with confirmation in
  interactive mode). The bootstrap unit generated by older scripts could name
  `/usr/bin/node` and loop with `status=203/EXEC`; repair reads the effective
  (drop-in-aware) `ExecStart`, rewrites a dead `ExecStart=` in
  `betterdesk-console.service.d/*.conf` with a backup, and Repair services
  never restores a backup unit whose `ExecStart` is not executable.
- **Conflicting Docker deployments** — the native installer, repair and
  validation detect BetterDesk containers (by name or image). Cleanup only
  clears `restart=no` and stops the container; it never removes containers,
  volumes or data. Unattended install fails with instructions instead.
- **Atomic updates** — an update aborts before touching console files when the
  Go server binary was not rebuilt or deployed, and rolls back the console
  tree when `npm ci` fails, so mixed Go/console versions are not left behind.
- **Validation** — read-only validation/diagnostics flag a relay address that
  matches neither the LAN nor public IP, missing UPnP forwards for
  21116/UDP, 21117/TCP and 21119/TCP, large SQLite WAL files, TLS material
  left under `docker/ssl`, `ENROLLMENT_MODE=open` without TLS, plaintext
  `.admin_credentials`, missing swap and version skew. Repair → Repair
  database checkpoints a large SQLite WAL.

## Cluster management commands

Cluster operations share one implementation in the server binary (`-cluster-*`
flags) and are wrapped by every manager so panel, CLI and scripts stay at
parity. Tokens are passed through the environment and never echoed in
diagnostics; revocation requires a reason and confirmation.

| Operation | Linux `betterdesk.sh` | Windows `betterdesk.ps1` | Docker `betterdesk-docker.sh` |
|-----------|-----------------------|--------------------------|-------------------------------|
| Initialize primary | `--cluster-init` | `-ClusterInit` | `--cluster-init` |
| Issue join token | `--cluster-join-token` | `-ClusterJoinToken` | `--cluster-join-token` |
| Join pending node | `--cluster-join [PG_URI] --join-token T` | `-ClusterJoin -PgUri ... -JoinToken T` | `--cluster-join [PG_URI] --join-token T` |
| Pending/approve/reject | `--cluster-pending`, `--cluster-approve ID`, `--cluster-reject ID` | same switches | same flags |
| Rename | `--cluster-set-name NAME [--instance-id ID]` | `-ClusterSetName NAME [-InstanceId ID]` | `--cluster-set-name NAME` |
| Role/capabilities | `--cluster-promote ID`, `--cluster-set-role ID ROLE`, `--cluster-set-capability ID CAP on\|off` | same switches | same flags |
| Revoke/forget | `--cluster-revoke ID --reason R [--rotate-credentials]`, `--cluster-forget ID` | same switches | same flags |
| Status/verify/audit | `--cluster-status [--json]`, `--cluster-verify`, `--cluster-audit` | same switches | same flags |
| Repair | `--cluster-repair identity\|keys\|config\|pending\|leases\|peers\|permissions` | `-ClusterRepair KIND` | `--cluster-repair KIND` |
| Add local instance | `--cluster-add-instance` | `-ClusterAddInstance` | `--cluster-add-instance` |

Read-only status/verify/pending/audit work without root on Linux. Mutations
require root/Administrator. `--cluster-verify` exits non-zero on errors.
Status JSON schema `betterdesk.installer.status.v1` includes `cluster_enabled`,
`instance_id`, `instance_name`, `instance_role`, `instance_status`, `leader`,
`instances_online`, `instances_total`, `pending_instances` and
`revoked_instances`. Diagnostics bundles include a redacted `cluster.txt`
(status, verify, audit). Repair menus include a cluster verify/repair entry,
and main menus expose **K. Cluster instances**. `install.sh` forwards all
`--cluster-*` options to the selected manager.

Safety rules: never overwrite mismatched key files automatically (report and
require an explicit re-enrollment/revocation instead); never revoke or rotate
credentials without a reason/confirmation; never print master keys, API keys or
join tokens in diagnostics; Docker cluster environment files are mode `0600`.

## Completion criteria

An operation is successful only when all of the following are true:

- the process exits with code `0`;
- the installed product version and update SHA describe the deployed code;
- required services are running under the intended account;
- configured HTTP/API/TLS health checks pass;
- database, key material and operator configuration remain usable;
- a repeated invocation does not duplicate services, rules, files or data;
- failures leave the previous binary/configuration usable or provide a
  verified rollback path.

An update must not advance `.update_sha`, `.agent_source_sha` or clear a
previous failure marker while a critical source, binary, migration or service
step is incomplete.

## Platform-specific endpoints

- Native Linux and Windows: panel health on the configured HTTP/HTTPS port,
  Go API on `21114`, client API on `21121`, and signal/relay listeners as
  configured.
- Docker single layout: Go/client API on `21121` and console on `5000`.
- Docker split layout: Go API on `21114` and console on `5000`.

The protocol verification must distinguish a successful TCP listener from a
successful HTTP response and, for HTTPS, a valid certificate/SAN and TLS
handshake.

## Safety rules

- Never overwrite existing `.env` secrets with template values.
- Never remove database, keys, volumes or firewall rules without explicit
  confirmation or a purge flag.
- Never require `hbbs`, `hbbr` or `hbbs-patch-v2` to repair a Go
  `betterdesk-server` installation.
- Never grant sudoers permission to execute a mutable repository script as
  root. Linux panel restarts use only the fixed root-owned
  `betterdesk-privileged-update.js` broker with an allowlisted action set.
- Never report success after a partial update merely because the process
  restarted.
- Runtime configuration changes use an allowlist generated from
  `web-nodejs/.env.example`, validate ports/booleans/enums, create a backup,
  write atomically and require a dependent-service restart plus health check.
  Unknown environment keys, arbitrary service names and shell fragments are
  rejected.

## Capability and configuration commands

Native Linux:

```bash
sudo ./betterdesk.sh --check-permissions
sudo ./betterdesk.sh --repair-permissions
sudo ./betterdesk.sh --set-config HTTPS_ENABLED=true --set-config HTTPS_PORT=5443
```

Native Windows (Administrator PowerShell):

```powershell
.\betterdesk.ps1 -CheckPermissions
.\betterdesk.ps1 -RepairPermissions
.\betterdesk.ps1 -SetConfig "HTTPS_ENABLED=true","HTTPS_PORT=5443"
```

Docker:

```bash
sudo ./betterdesk-docker.sh --check-permissions
sudo ./betterdesk-docker.sh --repair-permissions
sudo ./betterdesk-docker.sh --set-config LOG_LEVEL=info
```

The web console exposes the same read-only report at
`GET /api/settings/management/capabilities` and allowlisted configuration
operations at `GET/PUT /api/settings/management/config`. Linux root operations
use only the fixed root-owned BetterDesk broker; the panel never executes a
mutable repository script through `sudo`.
