# BetterDesk device telemetry contract

Version: `1`

This contract is shared by BetterDesk desktop clients, the Go server, and the
web console. It is additive to the RustDesk-compatible `/api/heartbeat` and
`/api/sysinfo` endpoints.

## Device modes

`product_sku` inside a **verified** `betterdesk_envelope` is authoritative for
product labeling (`peers.device_type`) and hybrid connection-mode eligibility:

- `betterdesk-desktop`: managed desktop client (hybrid: `normal` ↔ `incoming-only`)
- `betterdesk-support`: Support Agent (permanent incoming-only)

`conn_mode` is `normal` or `incoming-only`. Client-reported capabilities are
never an authorization decision by themselves.

### Verified vs claimed identity

| Source | Trust | Effect on `peers.device_type` / panel badge |
|--------|-------|---------------------------------------------|
| Sealed `betterdesk_envelope` with allowlisted SKU | **Verified** (`identity_verified`) | Promote to `betterdesk` / `betterdesk-support` |
| Sealed envelope with empty / unknown SKU | Verified absence | Demote to `rustdesk` |
| Plaintext heartbeat / sysinfo `product_sku` | **Claimed only** | Never promote. If a BetterDesk label is stale (>2 minutes without a fresh verified envelope), demote to `rustdesk` |
| Enrollment without proof | Untrusted | Defaults to `rustdesk`; self-reported `betterdesk*` is not stored as durable type |

Stock RustDesk (including Pro mode) cannot build a BetterDesk envelope, so it
cannot keep a BetterDesk badge in the panel. The server re-checks presentation
on **every** heartbeat.

## Collection status

Every optional collector may return one of these short codes:

`ok`, `unsupported`, `permission_denied`, `unavailable`, `error`.

The payload may include a short, localized-by-the-panel `message_key`, but
must not include stack traces, command output, usernames, paths, or secrets.

## Heartbeat envelope

The existing heartbeat remains small and frequent. New clients may include:

```json
{
  "telemetry_schema": 1,
  "id": "DEVICE_ID",
  "uuid": "DEVICE_UUID",
  "product_sku": "betterdesk-desktop",
  "conn_mode": "normal",
  "capabilities": ["telemetry.metrics", "inventory.hardware"],
  "telemetry": {
    "sample_id": "uuid",
    "collected_at": "2026-09-12T17:00:00Z",
    "metrics": {
      "cpu_percent": 12.5,
      "memory_percent": 44.1,
      "disk_percent": 61.0
    },
    "status": {"metrics": "ok", "hardware": "unavailable"}
  }
}
```

Legacy `cpu`, `memory`, and `disk` fields remain accepted and are mapped to the
same metric sample. Samples are idempotent by `(device_id, sample_id)`.

Recommended defaults (BetterDesk Desktop):

- heartbeat/status: ~15 seconds;
- resource sample (`telemetry.metrics`): every heartbeat;
- hardware inventory: attached every heartbeat from a cache refreshed about
  every 5 minutes (plus on-demand refresh commands);
- services/processes/events: on-demand commands only;
- activity: opt-in, aggregated application/window metadata only, no URLs,
  document contents, keystrokes, screenshots, or clipboard data.

## Inventory and cached snapshots

Inventory and snapshots are sent as bounded records:

```json
{
  "telemetry_schema": 1,
  "device_id": "DEVICE_ID",
  "kind": "hardware",
  "sample_id": "uuid",
  "collected_at": "2026-09-12T17:00:00Z",
  "status": "ok",
  "data": {}
}
```

Supported `kind` values are `hardware`, `services`, `processes`, `events`, and
`activity`. The server stores only the latest inventory plus bounded history.
Events and activity have independent retention policies.

## Commands

Commands are addressed to one device and contain a unique `command_id`,
`command`, bounded `args`, an expiry, and the operator audit identity. The
agent returns `queued`, `ok`, `rejected`, `unsupported`, `permission_denied`,
or `error`. Service changes, process termination, file writes/deletes, and
downloads require an explicit capability and operator permission.

Commands must be allowlisted. An arbitrary shell command is not part of this
contract.

## Desktop connection mode

Operators with `device.connection_mode` may switch a BetterDesk Desktop client
between `normal` and `incoming-only`:

`POST /api/peers/{id}/connection-mode` with `{ "mode", "reason" }`.

The panel exposes the same action as `POST /api/devices/{id}/connection-mode`.
The server stores the requested mode per device and delivers
`connection_mode_command` only inside a sealed `betterdesk_envelope` on
heartbeat. HTTP and HTTPS are both supported; the sealed envelope (not TLS) is
the trust boundary for mode commands. Plaintext heartbeats, `strategy`, and
`config_options` never carry the command. Retries keep the same `command_id`
and revision. A command that expires is not replaced by an automatic return to
`normal`.

Control requires a **verified** signed identity of `product_sku=betterdesk-desktop`
and capability `connection-mode.remote-control`. Official BetterDesk Desktop
builds enable remote mode control by default; permanent Support Agent builds
do not. `betterdesk-support` stays incoming-only. A desktop client switched to
`incoming-only` remains `betterdesk-desktop` (hybrid policy), not Support.

The next signed heartbeat may report `effective_conn_mode`, `policy_revision`,
`policy_status`, `last_command_id`, and `policy_error`.

## Application-level protection

HTTPS/WSS remains the required production transport. For deployments that
still expose HTTP, telemetry may additionally use an envelope containing:

- a server deployment public key for authenticated encryption;
- a signed X25519 key fetched from `/api/telemetry/key`, verified against the
  BetterDesk server public key configured in the client's existing `key`
  connection setting;
- a device key for signing;
- a unique nonce and monotonic sequence;
- the schema version and device ID as authenticated additional data.

The server rejects invalid signatures, stale sequences, mismatched device IDs,
and payloads above the endpoint limit. BetterDesk heartbeats and command
responses use the same envelope when the signed key is available. Private
keys never leave their owner. Ordinary RustDesk heartbeats remain
plaintext-compatible. Plaintext `product_sku` claims are stored as claimed
identity only and never promote the device to BetterDesk.

After the first authenticated device heartbeat, BetterDesk JSON API requests
may use `X-BetterDesk-Envelope: 1` and `X-BetterDesk-Device`. The server
decrypts the request before invoking the normal handler and encrypts the
response. Bootstrap endpoints such as login, enrollment, branding, health,
and `/api/telemetry/key` remain compatible so a device can establish identity.
Production deployments should still use HTTPS/WSS.

Replay state is scoped to the device ID and is persisted by the server. It is
cleared only after permanent device removal or an authorized fresh enrollment
when the previous peer row is gone. Soft-deleted peers and failed public-key
registration attempts must not clear this state or rotate the device identity.
For installations upgraded from 3.5.201, an orphaned
`telemetry_seq_<DEVICE_ID>` row may remain after a permanent delete. Back up
the database, remove only that exact row, restart the Go API, and update the
server before enrolling the replacement device.
