# BetterRDP transport (BetterDesk side)

BetterRDP hosts connect outbound to the Go API and are exposed to the web viewer
as a `betterrdp` device family, separate from RustDesk peers, CDAP/Mesh agents and
`rt_*` remote targets. The full wire contract lives in the BetterRDP repository at
`docs/BETTERDESK-CONNECTOR.md`.

## Server surface

The integration is gated by `BETTERRDP_ENABLED` (default `false`, env/registry setting).
When disabled, the BetterRDP routes respond `503` (`betterrdp_disabled` in JSON for
info and viewer; plain text for pairing and agent) and the console hides the BetterDesk
remote-view entry points. Client-facing RustDesk routes and ports are unchanged.

| Route | Class | Purpose |
| --- | --- | --- |
| `POST /api/betterrdp/pair` | public, pairing limiter | Consumes an operator pairing code, stores the host P-256 key and SHA-256 fingerprint, creates a `device_type=betterrdp` peer. |
| `GET /ws/betterrdp/agent` | internal, own signature auth | Outbound host channel; verifies `X-BDRDP-*` headers against the stored key and replays no nonce. |
| `GET /api/betterrdp/devices/{id}/info` | panel, `device.view` | Returns fingerprint, online state and active session count for the console. |
| `GET /api/betterrdp/devices/{id}/session` | panel, `device.connect` | WebSocket relay pairing one browser viewer with the paired host. |
| `GET /api/account/betterrdp-credentials/{deviceId}` | panel, `device.connect`, account only | Returns the signed-in account's saved Windows user name and password for that device, or `404` with `saved:false`. |
| `PUT /api/account/betterrdp-credentials/{deviceId}` | panel, `device.connect`, account only | Encrypts and stores the Windows user name and password for that account and device. |
| `DELETE /api/account/betterrdp-credentials/{deviceId}` | panel, `device.connect`, account only | Clears the saved credential for that account and device (idempotent). |

No new port is introduced; all routes share the existing API listener. The relay hub
pairs and forwards opaque frames — unsaved credentials, input and video stay
end-to-end encrypted between browser and host. The explicit exception is the
opt-in saved credential vault described below, which by design can be decrypted by
the server for the owning account.

Deleting or banning a device closes its BetterRDP agent channel and every active
viewer relay (`betterRdpHub.revokeDevice`). Deleting a device (including cascade)
also purges its rows from `user_betterrdp_credentials`; banning blocks the account
credential endpoints and closes the channels, but keeps the row for a later unban.
Deleting a BetterDesk user removes that user's saved BetterRDP credentials.

The Go console feature flag is mirrored by the Node console: `BETTERRDP_ENABLED`
must be enabled for the `/ws/betterrdp/:deviceId` gateway and the `betterrdp` device
selection in the remote view. The host connector also requires the BetterRDP session
engine to report `Ready` and the Windows RDP listener to be available on loopback;
those checks happen on the host, not on the server.

## Saved credentials vault

Saving Windows credentials is opt-in, per BetterDesk account and device. The table
`user_betterrdp_credentials` is keyed by `(user_id, device_id)` and stores only an
encrypted JSON payload `{version, username, password}`, plus nonce and key id.
Encryption reuses `crypto/peervault.SealAAD` (AES-256-GCM) with AAD
`betterrdp-credential|v1|user:<id>|device:<id>`, so a row cannot be moved to another
account or device. Username and password are never stored separately and never logged.

- The Go handlers require a signed-in BetterDesk account (API keys are rejected),
  `device.connect`, an existing non-banned, non-deleted `betterrdp` device, and org
  and device-group scope checks. Responses carry `Cache-Control: no-store`.
- Saved credentials are intentionally decryptable by the server and returned only to
  the same signed-in account so `bdclient` can prefill the prompt. Leaving the
  checkbox unchecked keeps Windows credentials out of the vault and sends them only
  inside the end-to-end encrypted session; they are never written to browser storage.
- The remote viewer shows a BetterRDP-specific remember checkbox and vault
  explanation. Saved values are filled only into fields the operator has not edited;
  the vault is written only after a successful Windows login and cleared when the
  operator leaves the box unchecked for a previously saved device. A save or clear
  failure is shown as a non-blocking message and never fails the remote session.

## Console (Node)

- `web-nodejs/services/betterrdpGateway.js` exposes `/ws/betterrdp/:deviceId` on the
  console origin, checks origin, panel session, `device.connect` and device-group
  scope, then proxies to the Go viewer endpoint.
- `web-nodejs/routes/remote.routes.js` selects `betterrdp` for `device_type=betterrdp`
  and adds capabilities: `credential_mode: "windows"` and `host_fingerprint`.
- `web-nodejs/public/js/rdclient/betterrdp-client.js` performs the WebCrypto
  handshake (ECDH P-256 + HKDF + AES-256-GCM, pinned host fingerprint), shows the
  Windows user/password prompt instead of a peer password, decodes H.264 through
  WebCodecs and forwards mouse/keyboard input.
- `web-nodejs/routes/account-passwords.routes.js` proxies the dedicated per-account
  BetterRDP vault endpoints; they are separate from the peer-password vault.

## Pairing

The Pairing page in both consoles always shows a BetterRDP information card: what the
integration does, requirements (session engine `Ready`, Windows RDP/NLA on loopback,
`BETTERRDP_ENABLED=true`), the step-by-step pairing flow and a link to the BetterRDP
repository. The card also shows the integration state — **enabled**, **disabled**, or
**misconfigured** when enabled without a resolvable host API address — so the flow is
understandable even while the integration is off. The host API address itself is shown
only when it can be resolved (from `PUBLIC_API_URL` or the public console address and
API port).

1. Enable `BETTERRDP_ENABLED=true` on the server (Go API and Node console).
2. Open **Pairing** in the console and press **New code**.
3. In the BetterRDP HostApp open the **BetterDesk** page, enter the API address
   shown on the pairing page, the one-time code and a device name, then press **Pair**.
   The host stores the P-256 identity key (DPAPI-protected) and connects its outbound
   agent socket; the device appears on the Devices page.
4. Enter the Windows user name and password in the remote-view prompt. The browser
   verifies the host signature against the pinned fingerprint during the handshake;
   no manual fingerprint comparison is required. The remember checkbox optionally
   stores the pair in the account vault.

## Session semantics

Login credentials are sent only inside the end-to-end encrypted channel after the host
signature matches the pinned fingerprint, unless the operator opted into the vault
above. On the host, the connector opens a local RDP connection through IronRDP with the
supplied Windows account, so the session is a native RDP session (logon rules, UAC,
secure desktop). Closing the viewer or losing the BetterDesk connection disconnects
that session (`WTSDisconnectSession`) so reconnect can resume it during a 30-minute
grace period.

The BetterRDP connector service runs a cleanup loop independently of the WebSocket and
the HostApp window. Disconnected sessions created by the connector (RDP client name
`BRDP` + 11 hex characters) are logged off with the standard non-forced
`WTSLogoffSession` once 30 minutes have elapsed since disconnect. Reconnect cancels
the deadline; console sessions and ordinary `mstsc` sessions are never touched. When
BetterDesk revokes access (device ban or delete), the server closes the hub channels,
which disconnects the Windows session and starts the same deadline.

Host-side error codes include `invalid_credentials`, `account_unavailable`,
`engine_not_ready`, `session_limit`, `rdp_unavailable`, `rate_limited` and
`session_failed`; each locale includes a translated `remote.betterrdp.errors.*`
message for them.
