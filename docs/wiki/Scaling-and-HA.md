# Scaling & High Availability

How to size a BetterDesk deployment, and what you can and cannot run in parallel.

> **Status:** BetterDesk runs **one server instance per database**. PostgreSQL buys capacity and safe concurrent access, not horizontal scaling. Multi-instance / high availability is planned but **not implemented** — see [Roadmap](#roadmap).

---

## How the server is structured

A single BetterDesk server process is the signal server (device registration and hole-punch coordination), the relay server (traffic forwarding when direct connection fails) and the API/console backend at once. They share one in-process state:

- When a device connects, it is recorded in the **in-memory peer registry** of that process. Connection requests are resolved from that registry — the database is never consulted for addressing.
- When a session is approved, the signal side stores a short-lived relay authorization for that peer pair. RustDesk's `RequestRelay` frame carries no extra credential, so the relay side has to read that ticket from the same process. **Signal and relay cannot be split across two machines**, and neither can be duplicated behind a round-robin balancer.

This is why adding a second instance is a design change, not a configuration option.

---

## Choosing the database

| Backend | Limit | Notes |
|---------|-------|-------|
| **SQLite** (default) | Cap of **50 active devices**; new enrollments are blocked above it | Single-writer by design. Raise the cap with `SQLITE_MAX_ACTIVE_DEVICES` for labs only. |
| **PostgreSQL** | No device ceiling | Recommended from ~1,000 devices. Concurrent writes, row-level locking, connection pooling. |

PostgreSQL is the right answer to *"my one server is running out of capacity"*. It is not the answer to *"I want two servers"*.

Connection budget, per server instance: the Go server pool defaults to **10** connections (tune through `pool_max_conns` in the DSN) and the Node console pool to **20**. Size `max_connections` on the database for the number of instances you actually run.

Migrate SQLite → PostgreSQL with option `M` in `betterdesk.sh`, or with the **Migrate to PostgreSQL** action the console shows once the SQLite limit is reached. See [[Migration]].

---

## What a shared database shares — and what it does not

Pointing two instances at one PostgreSQL database shares the durable records correctly. Nothing gets corrupted: schema setup is idempotent, row ids come from database sequences, and seat/limit and ticket paths use `FOR UPDATE` and advisory locks.

| Shared correctly | Not shared — per process |
|------------------|--------------------------|
| Users, roles, organizations, permissions | Device presence (peer registry) |
| Devices and their stored metadata | Relay authorization tickets |
| Tickets and workflow state | Live console views (device status, panel events, ticket chat) |
| Audit and connection history | Per-IP rate limits, bandwidth limits, blocklist |
| Console login sessions | One-time WS tickets, OIDC / 2FA handoff state |
| API keys and server settings | Webhook delivery, alert rules, scheduled backups, billing meters |
| | Instance keys (`id_ed25519`) and the config master key |

Consequences you would actually observe with two instances on one database:

- **Intermittent connection failures.** A client balanced to instance B cannot reach a device registered on instance A. Which sessions work depends on where the balancer put the peers.
- **Stale online state.** A starting instance marks **every** peer in the shared database offline, not only its own, so restarting one node makes the other node's devices disappear.
- **Split-brain credentials.** Each node keeps its own API key and instance key pair on disk, and the booting node writes its key over the shared stored value — so the last one to start wins. Agents that pinned the first node's public key stop trusting the second.
- **Duplicated side effects.** Webhooks, alert notifications and scheduled backups run on every instance, so recipients get them N times.
- **Weakened limits.** Rate limits and bans are per process, so effective limits multiply by the instance count and a ban applied on one node does not hold on the other.
- **Revocations that do not propagate.** Client token epoch changes (which force agents to re-authenticate) are cached in memory.

---

## Supported scaling patterns

**1. Scale up the single server.** Roughly:

- 100 devices → 1 CPU, 512 MB RAM
- 1,000 devices → 2 CPUs, 2 GB RAM, PostgreSQL
- 10,000+ devices → 4+ CPUs, 4+ GB RAM, PostgreSQL

Relay traffic is bandwidth-bound rather than CPU-bound: each active session streams 1-10 Mbps. For large fleets, network capacity is usually the first limit you hit, so check the uplink before the database.

**2. Independent installations per site or tenant.** This is the supported way to exceed one machine. Each installation has its own database and its own key pair, so nothing is shared and nothing can disagree. It costs a separate console login per installation, which is the honest trade-off.

**3. A reverse proxy for TLS in front of the API and console.** Terminate HTTPS for the API/console ports and keep signal and relay pinned to the one host that runs them. The ports and protocols are listed in the repository at [`docs/CONNECTION_PORTS.md`](https://github.com/UNITRONIX/BetterDesk/tree/dev/docs/CONNECTION_PORTS.md); the signal port is **UDP as well as TCP**, so an HTTP-only balancer cannot carry it. When a proxy fronts the console, set `TRUST_PROXY` / `PANEL_SIGNAL_PROXY_CIDRS` so per-IP limits see real client addresses.

---

## Do not attempt

- Round-robin or DNS-rotating load balancing across two servers on one database.
- Two instances on one SQLite file — SQLite is single-writer.
- Running signal on one host and relay on another.
- A second console instance without the same config master key (`BETTERDESK_MASTER_KEY` / `master.key`): it cannot read the settings that are encrypted at rest, and startup fails when the key file is absent.
- Placing the signal/relay ports behind an L7-only balancer, which drops the UDP path.

---

## Roadmap

No release dates are attached to these phases; the phases are ordered so that each one is useful on its own.

| Phase | Goal | Status |
|-------|------|--------|
| **1. Safe shared-database startup** | Locked migrations, first-writer-wins secret bootstrap, no global offline reset on boot | Planned — unlocks hot standby and zero-downtime restarts |
| **2. Cross-instance invalidation** | Push token-epoch revocations, blocklist changes and live console events between instances over PostgreSQL `LISTEN/NOTIFY` | Planned — the database helper exists, it is not wired to the event bus yet |
| **3. Shared device presence** | Let any instance answer *"where is this device"* so signal can be scaled | Planned — the main architectural change |
| **4. Relay scaling** | Scale relay capacity by steering clients to a relay unit rather than sharing tickets across nodes | Direction |
| **5. Background-job coordination** | Leader election and row claiming so webhooks, alerts and backups fire once | Direction |
| **6. Shared artifact storage** | Offload uploads, attachments and backups from local disk | Direction |

If your deployment needs a phase that is not yet delivered, say so on the issue tracker — demand decides the order.

---

## See also

- [[FAQ]] — sizing and database questions
- [[Migration]] — SQLite → PostgreSQL
- [[Monitoring]] — health checks and metrics
- [[TLS / SSL Certificates|TLS-SSL]] and [[Configuration]]
- [[Security]] — what the per-IP limits protect
