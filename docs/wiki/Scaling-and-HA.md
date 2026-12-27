# Scaling & High Availability

How to size a BetterDesk deployment and how to run several server instances on
one shared PostgreSQL database in **cluster mode**.

> **Status:** cluster mode (issue #597, stage 1) is implemented for PostgreSQL:
> sealed cluster identity, instance registry and heartbeats, primary/member
> roles with an enforced capability matrix, join-token approval, remote
> revocation, instance-management audit, shared transient state, cross-instance
> invalidation events and lease-gated background jobs. Active-active device
> presence forwarding and shared relay authorization tickets are stage 2; see
> [Roadmap](#roadmap).

---

## Choosing the topology

| Topology | Database | When to use |
|----------|----------|-------------|
| Single server | SQLite (default, cap 50 active devices, raise with `SQLITE_MAX_ACTIVE_DEVICES` for labs) | Small installs, one host |
| Single server | PostgreSQL | From ~1,000 devices or when you want encrypted config and migrations |
| **Cluster** (several instances, one PostgreSQL) | PostgreSQL only | Horizontal API/console capacity, maintenance without downtime, controlling which node may change global configuration |

A cluster shares one PostgreSQL database; SQLite remains single-instance only.
Every cluster instance needs its own key directory, its own ports on the host,
and the **same** `BETTERDESK_MASTER_KEY` (or `master.key`) because the sealed
cluster identity is encrypted with it. Never copy a populated key directory from
one running instance to another; a joining node starts with an empty key
directory and receives the sealed identity after approval.

Connection budget per instance: Go server pool defaults to **10** connections
(`pool_max_conns` in the DSN) and the Node console pool to **20**. Size
`max_connections` for the number of instances you actually run.

---

## Cluster mode

### Identity and startup safety

- The first instance on a PostgreSQL database runs `cluster-init` (or starts
  with `CLUSTER_ENABLED=Y` on an empty registry) and **seals** the shared server
  key, Quick Support signing keys, API key and JWT secret inside the database
  encrypted with `BETTERDESK_MASTER_KEY`. Later instances adopt the sealed
  identity; a local key that differs stops startup with a key-mismatch error.
- Database migrations are serialized with a shared advisory lock; the Node
  console uses the same lock. Bootstrap secrets are first-writer-wins
  (`GetOrCreateConfig`), enrollment mode is cluster-aware, and a starting
  instance never marks other instances' devices offline.
- Each instance has a stable `INSTANCE_ID` (env or `instance-id` file beside the
  key) and its own operational Ed25519 key (`instance-op`). The operational key
  is bound to the instance row, so another node cannot take over the id.

### Joining requires a token and approval

1. On an authorized instance (primary or one holding `manage_instances`) issue a
   one-time join token:
   `betterdesk.sh --cluster-join-token` (or Console **Scaling → Instances →
   Join token**, `-cluster-join-token`, Docker menu `K`).
2. On the new node register as **pending**:
   `betterdesk.sh --cluster-join postgres://... --join-token <TOKEN> --instance-name "Edge B"`.
   The node generates its own operational key and does **not** materialize the
   sealed identity yet.
3. The operator approves or rejects the pending request on the primary
   (**Instances** tab or `--cluster-approve <id>`). Approval activates the row;
   rejection removes it. Pending requests expire and can be cleaned with
   `--cluster-repair pending`.
4. Start (or restart) the approved instance. It opens the sealed identity,
   materializes missing keys, verifies the operational key bound to its id and
   begins heartbeating. A revoked or pending instance refuses to start.

### Roles, capabilities and configuration protection

- Exactly **one primary** exists at a time. Promotion is an operator action
  (`cluster.manage` permission) that atomically demotes the previous primary;
  instances cannot change their own role or capabilities. If the primary goes
  offline, members keep serving traffic but global configuration stays
  read-only until an operator promotes another instance — there is no automatic
  takeover.
- Capabilities are enforced server-side on every request:

| Capability | Default primary | Default member | Meaning |
|------------|-----------------|----------------|---------|
| `write_global_config` | yes | no | Change global settings, branding, LDAP/OIDC, webhooks, blocklist, enrollment policy |
| `manage_instances` | yes | no | Approve/reject, promote/demote, capabilities, revoke, join tokens |
| `serve_signal`, `serve_relay`, `serve_api`, `serve_console` | yes | yes | Serve client/console traffic |
| `run_jobs` | yes | yes | Eligible for lease-held background work |

- Without `write_global_config`, global configuration endpoints return `403`
  and the console shows the instance as read-only in **Scaling → Instances**.
  An operator can grant individual capabilities to a member to delegate a
  specific duty without giving full primary control.
- Every management action (rename, approve, reject, role/capability change,
  revoke, join token, repair, credential rotation) is written to the shared
  cluster audit trail (`GET /api/panel/scaling/audit`, `--cluster-audit`).

### Naming instances

Every connected instance appears in **Scaling → Instances** with its name, id,
role, effective status (`online`, `offline`, `stopped`, `pending`, `revoked`),
capabilities, hostname, mode, version, last heartbeat and key fingerprint. The
operator can rename any instance; the display name is stored in the database and
survives restarts and reinstalls. Renaming is audited. The same operation is
available from every installer/CLI (`--cluster-set-name <name>` /
`-ClusterSetName`), and the name is included in the installer status JSON.

### Remote revocation

Revoking an instance (`cluster.manage`, confirmation + reason):

- sets `status=revoked`, increments `credential_epoch`, stores who/when/why;
- clears its operational public key so it cannot authenticate or be reused;
- drops its leases, marks its owned devices offline and deletes unused join
  tokens;
- publishes `instance_revoked`; the revoked process stops its heartbeat and
  shuts down gracefully on the next heartbeat/event. Pending/revoked ids cannot
  rejoin under the same id — enroll a new instance id instead. The row stays in
  history until an operator runs `--cluster-forget`.
- With `--rotate-credentials`, the shared API key and JWT secret in the sealed
  identity are replaced as well; restart remaining instances and consoles to
  adopt them. For database-level credential destruction use per-instance
  PostgreSQL roles managed by the installer helpers (see the installer contract);
  `--rotate-credentials` covers the application secrets when nodes share one
  DSN.

### What cluster mode coordinates today

| Shared correctly across instances | Notes |
|-----------------------------------|-------|
| Sealed identity (server key, Quick Support keys, API key, JWT secret) | AES-256-GCM at rest with `BETTERDESK_MASTER_KEY` |
| Instance registry, roles, capabilities, audit | Console/CLI/Docker share the same tables |
| One-time WebSocket tickets and OIDC/2FA login handoffs | Stored hashed in the database with memory fallback |
| Blocklist entries and client token epoch | Persisted and propagated through cluster events |
| Invalidation events | `config_changed`, `blocklist_changed`, `token_epoch`, `instance_revoked`, settings invalidation |
| Offline reset ownership | Only devices owned by dead/stopped/revoked instances are reset |
| Background jobs | Webhooks, billing, cleanup, leader lease and Node jobs (alerts, backups, housekeeping, status sync, session cleanup) run only while holding a database lease |
| Console sessions | Database-backed in PostgreSQL |

Still process-local (stage 2): live device presence forwarding between signal
instances, relay authorization tickets shared/steered across relay instances,
and shared artifact storage. Do not put signal traffic behind a round-robin
balancer that sends a peer to an instance that does not own its presence yet;
API/console traffic and independent relay capacity are the safe stage-1 scale
targets.

---

## CLI and scripts (same features as the panel)

All cluster operations are implemented once in the server binary and exposed by
the manager scripts so the web panel and scripts stay at parity:

```bash
# Native Linux (betterdesk.sh)
sudo ./betterdesk.sh --cluster-init
sudo ./betterdesk.sh --cluster-join-token
sudo ./betterdesk.sh --cluster-join postgres://user:pass@host:5432/betterdesk --join-token TOKEN --instance-name "Edge B"
sudo ./betterdesk.sh --cluster-pending
sudo ./betterdesk.sh --cluster-approve <id>
sudo ./betterdesk.sh --cluster-set-name "Warsaw edge" [--instance-id <id>]
sudo ./betterdesk.sh --cluster-promote <id>
sudo ./betterdesk.sh --cluster-set-role <id> member
sudo ./betterdesk.sh --cluster-set-capability <id> write_global_config on
sudo ./betterdesk.sh --cluster-revoke <id> --reason "compromised host" --rotate-credentials
sudo ./betterdesk.sh --cluster-forget <id>
sudo ./betterdesk.sh --cluster-status --json
sudo ./betterdesk.sh --cluster-verify
sudo ./betterdesk.sh --cluster-repair identity|config|pending|leases|peers|permissions
sudo ./betterdesk.sh --cluster-add-instance
```

The interactive menu has **K. Cluster instances** with status, initialize,
join, join token, pending requests, approve/reject, rename, promote/role,
capabilities, revoke, forget, verify, repair, audit and add local instance.
Repair (`3`) also includes **Cluster verify / repair**, and diagnostics
bundles include a redacted `cluster.txt` with status/verify/audit output.
Installer status JSON (`betterdesk.installer.status.v1`) includes
`cluster_enabled`, `instance_id`, `instance_name`, `instance_role`,
`instance_status`, `leader`, `instances_online`, `instances_total`,
`pending_instances` and `revoked_instances`.

Windows (`betterdesk.ps1`, Administrator PowerShell) provides the same
operations with `-ClusterInit`, `-ClusterJoin -PgUri ... -JoinToken ...`,
`-ClusterStatus`, `-ClusterVerify`, `-ClusterRepair`, `-ClusterApprove`,
`-ClusterRevoke -Reason ... -RotateCredentials`, `-ClusterSetName`,
`-ClusterSetCapability`, `-ClusterAddInstance` and menu **K**.

Direct server binary flags (used by scripts) include `-cluster-init`,
`-cluster-join`, `-cluster-join-token`, `-cluster-status`, `-cluster-verify`,
`-cluster-repair`, `-cluster-pending`, `-cluster-approve`, `-cluster-reject`,
`-cluster-revoke`, `-cluster-promote`, `-cluster-set-role`,
`-cluster-set-capability`, `-cluster-set-name`, `-cluster-forget`,
`-cluster-audit` plus `-json`, `-join-token`, `-reason`, `-rotate-credentials`,
`-instance-id`, `-instance-name`, `-cluster-advertise-url`. Join tokens are
passed through the environment in scripts so they do not appear in process
arguments.

Docker (`betterdesk-docker.sh`) exposes the same flags and menu **K**, runs the
CLI inside the running server container, persists cluster settings into the
compose environment, and has a cluster compose template:
[`docker/compose/docker-compose.cluster.yml`](https://github.com/UNITRONIX/BetterDesk/blob/dev/docker/compose/docker-compose.cluster.yml)
(postgres + two all-in-one instances with separate key/data volumes and ports).
`install.sh` forwards all `--cluster-*` options to the native or Docker manager.

---

## Supported scaling patterns

**1. Scale up a single server.** Roughly:

- 100 devices → 1 CPU, 512 MB RAM
- 1,000 devices → 2 CPUs, 2 GB RAM, PostgreSQL
- 10,000+ devices → 4+ CPUs, 4+ GB RAM, PostgreSQL

Relay traffic is bandwidth-bound rather than CPU-bound (1–10 Mbps per active
session); check uplink capacity before database capacity.

**2. Cluster instances on one PostgreSQL.** Run two or more instances (native,
Windows service with suffixed instance dirs, or Docker compose) with distinct
ports and key directories. Use it for API/console capacity, safe restarts and
maintenance, and controlled configuration authority (one primary). Instances
can be revoked remotely without rotating the client-pinned server key.

**3. Independent installations per site or tenant.** Each has its own database
and keys. This remains the simplest way to separate tenants.

**4. TLS reverse proxy in front of API and console.** Signal is UDP **and** TCP;
an HTTP-only balancer cannot carry it. Set `TRUST_PROXY` /
`PANEL_SIGNAL_PROXY_CIDRS` when a proxy fronts the console. See
`docs/CONNECTION_PORTS.md` for frozen client-facing ports.

---

## Do not attempt

- Two instances on one SQLite file — SQLite is single-writer and cluster mode
  requires PostgreSQL.
- Sharing a key directory or `INSTANCE_ID` between two running instances.
- Promoting two primaries or expecting automatic primary failover; promotion is
  an explicit operator action.
- Round-robin load balancing of signal traffic across instances before stage 2
  shared presence/forwarding is enabled.
- Starting a granted join without approval, or re-enabling a revoked id.

---

## Roadmap

| Phase | Goal | Status |
|-------|------|--------|
| **1. Safe shared-database startup** | Locked migrations, first-writer-wins secrets, owner-scoped offline reset | **Delivered** |
| **2. Cross-instance invalidation** | Token epoch, blocklist, config and instance events over PostgreSQL `LISTEN/NOTIFY` outbox | **Delivered** |
| **3. Instance registry, roles, capabilities, revocation** | Naming, approval, primary/member, capability enforcement, audit, remote disconnect | **Delivered** |
| **4. Background-job coordination** | Database leases for webhooks, billing, cleanup and Node alert/backup/housekeeping/status jobs | **Delivered** |
| **5. Shared transient state** | Hashed WS tickets, OIDC/2FA handoffs, blocklist across instances | **Delivered** |
| **6. Shared device presence** | Any instance answers "where is this device" with signed forwarding | Stage 2 — main architectural change |
| **7. Relay scaling** | Shared/steered relay authorization tickets so relay units scale independently | Stage 2 |
| **8. Shared artifact storage** | Move uploads, attachments and backups off local disk | Stage 2 |

---

## See also

- [[FAQ]] — sizing, database and multi-instance questions
- [[Migration]] — SQLite → PostgreSQL
- [[Installation]] — install options and cluster flags
- [[Docker]] — compose stacks and cluster template
- [[Monitoring]] — health checks and metrics
- [[Security]] — capability model, revocation and limits
