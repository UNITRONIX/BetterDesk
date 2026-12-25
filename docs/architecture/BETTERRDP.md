# BetterRDP transport (BetterDesk side)

BetterRDP hosts connect outbound to the Go API and are exposed to the web viewer
as a `betterrdp` device family, separate from RustDesk peers, CDAP/Mesh agents and
`rt_*` remote targets. The full wire contract lives in the BetterRDP repository at
`docs/BETTERDESK-CONNECTOR.md`.

## Server surface

The integration is gated by `BETTERRDP_ENABLED` (default `false`, env/registry setting).
When disabled, all four routes respond `503` (`betterrdp_disabled` in JSON for info
and viewer; plain text for pairing and agent) and the console hides the BetterDesk
remote-view entry points. Client-facing RustDesk routes and ports are unchanged.

| Route | Class | Purpose |
| --- | --- | --- |
| `POST /api/betterrdp/pair` | public, pairing limiter | Consumes an operator pairing code, stores the host P-256 key and SHA-256 fingerprint, creates a `device_type=betterrdp` peer. |
| `GET /ws/betterrdp/agent` | internal, own signature auth | Outbound host channel; verifies `X-BDRDP-*` headers against the stored key and replays no nonce. |
| `GET /api/betterrdp/devices/{id}/info` | panel, `device.view` | Returns fingerprint, online state and active session count for the console. |
| `GET /api/betterrdp/devices/{id}/session` | panel, `device.connect` | WebSocket relay pairing one browser viewer with the paired host. |

No new port is introduced; all routes share the existing API listener. The hub only
pairs and forwards opaque frames — the server cannot read credentials, input or
video.

The Go console feature flag is mirrored by the Node console: `BETTERRDP_ENABLED`
must be enabled for the `/ws/betterrdp/:deviceId` gateway and the `betterrdp` device
selection in the remote view. The host connector also requires the BetterRDP session
engine to report `Ready` and the Windows RDP listener to be available on loopback;
those checks happen on the host, not on the server.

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

## Pairing

1. Enable `BETTERRDP_ENABLED=true` on the server (Go API and Node console).
2. Open **Pairing** in the console and press **New code**. With the integration
   enabled the page also shows the BetterRDP host API address (public server host
   plus the Go API port, e.g. `http://server:21114`).
3. In the BetterRDP HostApp open the **BetterDesk** page, enter that API address,
   the one-time code and a device name, then press **Pair**. The host stores the
   P-256 identity key (DPAPI-protected) and connects its outbound agent socket.
4. Enter the Windows user name and password in the remote-view prompt. The
   browser verifies the host signature against the pinned fingerprint during
   the handshake; no manual fingerprint comparison is required.

## Session semantics

Login credentials are sent only inside the end-to-end encrypted channel after the
host signature matches the pinned fingerprint. On the host, the connector opens a
local RDP connection through IronRDP with the supplied Windows account, so the
session is a native RDP session (logon rules, UAC, secure desktop). Closing the
viewer disconnects that session (`WTSDisconnectSession`, never logoff) — the account
stays logged in and resumes on reconnect, and the local screen remains available
without locking. Host-side error codes include `invalid_credentials`,
`account_unavailable`, `engine_not_ready`, `session_limit`, `rdp_unavailable`,
`rate_limited` and `session_failed`; each locale includes a translated
`remote.betterrdp.errors.*` message for them.
