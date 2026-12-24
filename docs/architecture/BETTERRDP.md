# BetterRDP transport (BetterDesk side)

BetterRDP hosts connect outbound to the Go API and are exposed to the web viewer
as a `betterrdp` device family, separate from RustDesk peers, CDAP/Mesh agents and
`rt_*` remote targets. The full wire contract lives in the BetterRDP repository at
`docs/BETTERDESK-CONNECTOR.md`.

## Server surface

| Route | Class | Purpose |
| --- | --- | --- |
| `POST /api/betterrdp/pair` | public, pairing limiter | Consumes an operator pairing code, stores the host P-256 key and SHA-256 fingerprint, creates a `device_type=betterrdp` peer. |
| `GET /ws/betterrdp/agent` | internal, own signature auth | Outbound host channel; verifies `X-BDRDP-*` headers against the stored key and replays no nonce. |
| `GET /api/betterrdp/devices/{id}/info` | panel, `device.view` | Returns fingerprint, online state and active session count for the console. |
| `GET /api/betterrdp/devices/{id}/session` | panel, `device.connect` | WebSocket relay pairing one browser viewer with the paired host. |

No new port is introduced; all routes share the existing API listener. The hub only
pairs and forwards opaque frames — the server cannot read credentials, input or
video.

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

## Session semantics

Login credentials are sent only inside the end-to-end encrypted channel after the
host signature matches the pinned fingerprint. On the host, the connector opens a
local RDP connection, so the session is a native RDP session. Closing the viewer
disconnects that session (account stays logged in and resumes on reconnect).
