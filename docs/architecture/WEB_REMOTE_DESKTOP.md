# Browser remote desktop — architecture

BetterDesk can open a remote desktop session in the web browser: the operator
logs in to the console, opens `/remote/:deviceId`, and controls the target
through a `<canvas>` in the page. No native client is installed on the
operator's machine.

This document explains how a session is assembled — the entry point, the
transports, the media and input pipeline, and the security boundaries — and
how the design relates to Apache Guacamole. It describes the current code on
the `dev` branch; the code is the source of truth when this document and the
implementation disagree.

## 1. Two ways to put a desktop in a browser

A browser cannot speak RDP, VNC or the RustDesk protocol by itself. There are
two ways to bridge that gap:

| | Thin client of the native protocol | Protocol gateway |
|---|---|---|
| Where the protocol ends | In the browser (JavaScript) | On the server, in a gateway such as `guacd` |
| What the server sees | Opaque, end-to-end encrypted frames | The full protocol session: screen, input, clipboard |
| Server cost | Relay and framing only | Protocol translation and re-encoding |
| Protocol coverage | Only protocols a browser client implements | Anything the gateway supports (RDP, VNC, SSH, …) |
| Example | BetterDesk `rd` transport (RDClient) | Apache Guacamole |

BetterDesk is a hybrid. RustDesk peers use the thin-client model: the browser
is a real RustDesk controller and the Go server is an unmodified-compatible
signal/relay server. RDP/VNC hosts use the gateway model through an optional
Guacamole `guacd`. BetterDesk agents have two additional first-party paths:
`cdap` (BetterDesk agents streaming JPEG frames) and `mesh` (MeshCentral
agents using the MNG_KVM protocol).

## 2. Components at a glance

```text
Operator browser
  /remote/:deviceId   (Node console page: views/remote.ejs + public/js/remote.js)
  └─ createTransportClient() picks a session class for the negotiated transport
       ├─ RDClient             rdclient/client.js        transport rd
       ├─ CDAPSession          rdclient/cdap-adapter.js  transport cdap
       ├─ MeshSession          rdclient/mesh-adapter.js  transport mesh
       └─ RemoteTargetSession  rdclient/remote-target.js transport rdp / vnc

Node console (web-nodejs/)
  routes/remote.routes.js      page route, transport selection, capabilities
  services/wsRelay.js          /ws/rendezvous + /ws/relay  -> TCP hbbs / hbbr
  services/remoteTargetGateway.js  /ws/remote-target/rt_* -> Go tunnel
  services/remoteRelay.js      legacy JPEG agent relay
  services/meshAshxProxy.js    /meshrelay.ashx and other .ashx -> Go API WS

Go server (betterdesk-server/)
  signal/                      hbbs-compatible rendezvous (RustDesk peers)
  relay/                       hbbr-compatible relay (opaque byte pipe)
  cdap/                        CDAP gateway: agent desktop/audio/files/terminal
                               + WebRTC signaling (cdap/webrtc.go)
  api/cdap_handlers.go         browser-facing CDAP WebSocket endpoints
  api/browser_agent_handlers.go enrollment, credentials, Web Push, notify/revoke
  browseragent/store.go        hash-only one-time enrollment links
  webpush/webpush.go           VAPID + RFC 8291 aes128gcm delivery
  api/remote_target_gateway.go browser -> guacd tunnel for RDP/VNC targets
  meshcentral/                 agent-facing .ashx endpoints and KVM tunnels
  web/handler.go               Go console carve-out: proxies /remote* and /ws/*
                               to the Node console (nodeOwnedPath)
```

The browser never connects to a target device directly. Every path terminates
in a WebSocket on the console origin and is authorized there. The one deliberate
exception to "console session required" is the public `/browser-agent` page and
its `/ws/browser-agent` relay: that page authenticates with a device credential
issued at enrollment, and the Go CDAP gateway validates it.

## 3. Entry point and transport selection

`GET /remote/:deviceId` is the single viewer entry point
(`web-nodejs/routes/remote.routes.js`). The handler:

1. validates the device id and checks that the user may access that device
   (device-group/folder scope; guests use an access-link grant);
2. loads the device record and its Go-side peer record (device type,
   `cdap_connected`, `mesh_connected`);
3. chooses a transport:

```text
rt_* (RDP/VNC remote target)        -> rdp | vnc (from the target record)
?transport=mesh|cdap|rd (forced)    -> that transport
mesh_agent and connected            -> mesh
os_agent, or cdap_connected         -> cdap
browser_agent (online or offline)   -> cdap (forced; view-only)
otherwise                           -> rd
```

4. renders `views/remote.ejs` with a `capabilities` object: transport, device
   type, guest and view-only flags, and the non-secret remote-target config
   (name, username, credential mode, TLS mode, certificate fingerprint).
   Browser agents always report `browser_agent: true` and `view_only: true`;
   the client locks out input, clipboard and control UI instead of trusting the
   operator to leave view-only on.

On the client, `createTransportClient()` in `public/js/remote.js` instantiates
the matching session class. `RDClient` is the default and fallback. Legacy
`/remote-cdap/:id` and `/remote-desktop/:id` routes only redirect to the
unified page.

## 4. Transport `rd` — RustDesk peers (RDClient)

### 4.1 Roles

The Go server is a RustDesk-compatible signal server (hbbs) and relay server
(hbbr) in `betterdesk-server/signal/` and `betterdesk-server/relay/`. It is
**not** a RustDesk controller and does not decode session media: the relay is
an opaque byte pipe. The controller is the browser, in
`web-nodejs/public/js/rdclient/`:

- `client.js` — connection state machine, handshake, session messages;
- `protocol.js` — RustDesk protobuf (`RendezvousMessage`, `Message`), static
  definitions in `rdclient/generated/protos-static.js`;
- `crypto.js` — NaCl box key exchange and Ed25519 `SignedId` verification;
- `connection.js` — WebSocket transport to the signal and relay endpoints;
- `video.js`, `renderer.js`, `audio.js` — decode and canvas rendering;
- `input.js`, `keyboard-scancode.js`, `keyboard-encoder.js`, `touch.js` —
  pointer, keyboard and touch input;
- `clipboard.js`, `cliprdr.js`, `clipboard-hub.js` — clipboard sync;
- `filetransfer.js`, `file-connection.js`, `file-modal.js`,
  `local-files.js`, `desktop-dnd.js` — file transfer and drag-and-drop.

### 4.2 WebSocket bridge

The browser cannot open raw TCP sockets, so the Node console exposes two
WebSocket endpoints in `services/wsRelay.js` and proxies them to the local Go
server. The two endpoints differ in framing:

| Endpoint | Target | Framing |
|---|---|---|
| `/ws/rendezvous` | hbbs signal TCP port | Raw byte pipe. The browser performs RustDesk BytesCodec framing itself; the bridge copies bytes unchanged. |
| `/ws/relay?transport=message` | hbbr relay TCP port | Message framing. One WebSocket message is one unframed BytesCodec payload; the bridge adds the length prefix toward TCP and strips it back toward the browser. |

Because the relay carries end-to-end encrypted peer traffic, the bridge can
only bound and pair frames — it cannot inspect or filter session payloads.
Frame size is capped at 64 MB.

The upgrade handler authenticates every WebSocket connection before it reaches
the Go server:

- cross-origin checks (`enforceOrigin`) against cross-site WebSocket hijacking;
- an authenticated console session from the real Express session store, **or**
  a guest access token validated against the Go API and bound to the requested
  `peer_id` and `guest_session`;
- the `device.connect` permission for logged-in operators;
- when the page binds the upgrade to `?peer_id=...`, the same device-group
  scope check as the inventory APIs;
- guests must target the peer granted by their link, may consume the grant
  once per session across both the rendezvous and relay legs, are revalidated
  periodically, produce opened/closed audit events, and are disconnected when
  the grant is revoked;
- at most 5 concurrent connections per IP, 120 s idle timeout.

One deployment detail: the RustDesk relay treats loopback TCP connections as an
admin command interface, so the bridge dials the relay through a non-loopback
address when the configured relay host is localhost.

### 4.3 Session handshake

`RDClient.connect()` in `rdclient/client.js` follows the normal RustDesk
handshake, with one browser-forced difference: `force_relay=true` (a browser
cannot perform UDP hole punching).

1. Open `/ws/rendezvous` and send `PunchHoleRequest`.
2. hbbs answers with `PunchHoleResponse` or `RelayResponse`; a relay UUID is
   obtained (or generated and confirmed with `RequestRelay` on the same
   rendezvous connection, which hbbs forwards to the peer).
3. Close rendezvous, open `/ws/relay?transport=message`, and send
   `RequestRelay` to hbbr as the first message to pair with the peer.
4. The peer sends `SignedId` first: an Ed25519 signature over `IdPk` carrying
   the peer's ephemeral Curve25519 key. The client verifies it against the
   server-signed peer key from the relay response.
5. The client generates its own key pair and a symmetric session key, sends
   `PublicKey` with the symmetric key sealed in a NaCl box.
6. The peer sends the encrypted password challenge (`Hash`). The client answers
   with `LoginRequest` using `sha256(sha256(password) + salt)`; TOTP/2FA is
   supported when the peer requests it.

After key exchange, session control and media messages are encrypted between
the browser and the peer. The Go relay and the Node bridge only see ciphertext.

### 4.4 Media, input and session features

- **Video.** The peer encodes video (H.264, VP9, AV1 or VP8 depending on
  negotiation). The browser advertises decode support through
  `Misc.supported_encoding`; the peer chooses an encoding the browser can
  decode. `video.js` prefers WebCodecs `VideoDecoder` (hardware-accelerated,
  required secure context). Over plain HTTP it falls back to JMuxer with MSE,
  which supports H.264 only. Decoded frames are painted onto a `<canvas>` by
  `renderer.js`; background tabs pause rendering, and the client can request a
  keyframe when the decoder needs one.
- **Audio.** `audio.js` decodes Opus with WebCodecs `AudioDecoder` and falls
  back to raw PCM playback. RustDesk sends 48 kHz stereo Opus by default.
  Audio is playback only — there is no microphone capture from the browser.
- **Input.** DOM mouse, keyboard and touch events become RustDesk
  `MouseEvent`/`KeyEvent` messages with the browser-side scancode tables;
  pointer lock and touch gestures are supported.
- **Clipboard, files, displays, quality.** Bidirectional text and image
  clipboard, file transfer over a dedicated relay connection that reuses the
  session password, monitor selection (`SwitchDisplay`), quality presets mapped
  to `OptionMessage{image_quality, custom_fps}`, a one-shot screenshot, and
  WebM recording via `canvas.captureStream`.
- **Windows sessions and privacy mode.** The viewer parses peer session info
  and exposes a session picker; privacy-mode toggling is available where the
  peer supports it.

### 4.5 Browser-specific limits

The full capability matrix against the native RustDesk client is maintained in
[../RDCLIENT_VS_RUSTDESK_AUDIT.md](../RDCLIENT_VS_RUSTDESK_AUDIT.md). The main
structural limits:

- no UDP hole punching and no LAN discovery — sessions always go through the
  relay;
- no microphone forwarding, no file-transfer resume, no PTY terminal;
- no consent/permission prompt on the peer for unattended sessions;
- plain HTTP loses WebCodecs and therefore every codec except H.264.

## 5. Transport `cdap` — BetterDesk agents

Devices whose device type is `os_agent`, or that report `cdap_connected`, use
the CDAP transport. The agent keeps a persistent WebSocket to the Go CDAP
gateway (`betterdesk-server/cdap/gateway.go`); the browser connects to the
same-origin endpoint `/api/cdap/devices/{id}/desktop` with WebSocket
subprotocol `cdap-desktop` (`api/cdap_handlers.go`, `handleCDAPDesktop`). The
Go gateway is a relay between the two connections — the browser never talks to
the agent directly.

- **Control plane.** JSON messages: an init message with viewport size,
  quality, FPS/FPS mode and codecs; the server replies with `ready` plus a
  session id; then input, resize, clipboard, quality and control messages
  (lock screen, privacy mode, …) flow as JSON.
- **Video.** The agent captures the screen and sends JPEG frames. The fast
  path is a binary WebSocket frame with the layout
  `[64-byte NUL-padded session id][raw JPEG]`; the gateway routes it by the
  session-id prefix and forwards the JPEG bytes to the browser as a single
  binary frame (`handleDesktopFrameBinary` in `cdap/desktop.go`). A JSON +
  base64 frame message exists as a fallback.
- **View-only.** The client may request `view_only`, which can only narrow its
  own privileges. The gateway enforces it server-side: input, control and
  clipboard writes are rejected with `ErrViewOnly`, and the browser receives a
  `view_only` notice when a blocked message is dropped.
- **WebRTC media (optional).** A CDAP agent that advertises the `webrtc_media`
  capability can deliver video over WebRTC instead of JPEG frames. The browser
  init message carries `media: "webrtc"`; `ready` and `desktop_start` carry
  `media`, `browser_agent`, and `ice_servers`. Signaling is JSON on the existing
  desktop WebSocket: `webrtc_offer`, `webrtc_answer`, `webrtc_ice` and
  `webrtc_end`. Browser-originated signals are wrapped in a CDAP envelope with
  `session_id`, `type` and `source: "operator"` (the agent can tell them apart
  from server control messages); device-originated signals are forwarded flat
  to the operator browser. Signaling is transport setup and is allowed in
  view-only sessions. Agents without `webrtc_media`, or sessions that do not
  request it, keep the JPEG/frame path unchanged.
- **Browser support agents.** A browser can act as a view-only CDAP device
  (see section 5.1). Device type `browser_agent`, capability
  `remote_desktop` + `webrtc_media`; the gateway forces `view_only=true` and
  `media=webrtc` regardless of what the operator asks for.
- **Dead-man switch.** Every browser read has a 30 s deadline; the web client
  sends `presence_ping` every 15 s, so a crashed browser does not leave an
  agent capturing forever.
- **Sibling channels.** Audio, file browser and terminal are separate
  endpoints on the same gateway (`cdap/audio.go`, `cdap/filebrowser.go`,
  `cdap/terminal.go`). Passive Support Agent targets additionally require a
  server-signed `SessionGrant` before the agent starts a desktop session.
- **Authorization.** The endpoint requires an admin-level effective role (a
  delegation may raise the effective role). Input and control events are
  translated server-side to the agent's input payload schema.

The wire protocol is documented in [CDAP_PROTOCOL.md](CDAP_PROTOCOL.md).

### 5.1 Browser support agent (end-user browser as a view-only CDAP device)

An end user does not install anything. The operator creates a one-time link in
the Devices page (`Browser support link`), sends it to the user, and the user
opens `/browser-agent?enroll=<token>` in any modern browser. That page:

1. redeems the single-use enrollment token at `POST /api/browser-agents/enroll`;
   the Go server creates a `browser_agent` peer (`BRW-<12 hex>`), a bound active
   device token, and returns the credential once;
2. stores the credential in the page's `localStorage`, then keeps a WebSocket
   open to `/ws/browser-agent` on the console origin. The Node relay
   (`services/browserAgentProxy.js`) validates the Origin and forwards frames to
   the Go CDAP gateway (`/cdap`, subprotocol `cdap-v1`). The browser performs
   the normal CDAP `auth` (`device_token`) + `register` handshake, so device
   authentication and revocation stay authoritative in Go;
3. shows the device as online/offline in the console device list. When the
   browser is offline the operator can queue a request and send a Web Push
   notification; the user still has to open the page and approve sharing.

When an operator opens `/remote/:deviceId` for a `browser_agent`, the console
forces transport `cdap` and view-only, connects to the desktop WebSocket with
`view_only=1`, and the adapter (`rdclient/cdap-adapter.js`) starts a WebRTC
receive-only offer (`webrtc_offer`) once `ready` arrives. The support page
answers with `webrtc_answer` only after the user approves the consent dialog
and picks a source via `getDisplayMedia`. Declining sends
`desktop_consent_denied`, which ends the session with reason `consent_denied`.
Screen capture stops when the user presses Stop sharing or ends the session.

Web Push is implemented in Go without external dependencies
(`betterdesk-server/webpush`): VAPID P-256 keys are generated once and stored in
`server_config`; payloads are encrypted with RFC 8291 `aes128gcm`. Public
endpoints under `/api/browser-agents/*` use the enrollment token or bound
device credential and are exempt from the panel CSRF cookie check; operator
endpoints (`enrollments`, `devices/:id`, `notify`, `revoke`) use the panel
session, CSRF and `device.view` / `device.edit` / `device.connect` permissions.
The service worker `public/browser-agent-sw.js` shows notifications and focuses
or opens `/browser-agent?pending=1`.

Environment variables:

| Variable | Default | Purpose |
|---|---|---|
| `BETTERDESK_WEBRTC_ICE_SERVERS` | `stun:stun.l.google.com:19302` | JSON array of `{urls, username?, credential?}` or comma-separated STUN/TURN URLs passed to browsers as `ice_servers` |
| `BETTERDESK_WEBRTC_ICE_USERNAME` / `BETTERDESK_WEBRTC_ICE_CREDENTIAL` | — | Shared TURN credentials applied to comma-separated entries |
| `BETTERDESK_WEBPUSH_SUBJECT` | `mailto:support@betterdesk.local` | VAPID subject (`mailto:` or `https:`) |
| `BETTERDESK_CDAP_URL` | derived from `BETTERDESK_API_URL` + `CDAP_PORT` | CDAP gateway URL used by the Node `/ws/browser-agent` relay; the derived URL uses `wss://` when `BETTERDESK_API_URL` is HTTPS or `CDAP_TLS` / `CDAP_TLS_REQUIRED` is enabled |
| `CDAP_PORT` | `21122` | CDAP gateway port used when deriving the relay URL |

Deployment notes: `getDisplayMedia` and service workers require a secure
context (HTTPS or localhost), so production browser support needs HTTPS.
Browsers and operators on different NATs need a TURN server configured through
`BETTERDESK_WEBRTC_ICE_SERVERS`; without one, WebRTC may fail to connect and
the session stays at the consent/connecting state. No new listening ports are
introduced: `/browser-agent` and `/ws/browser-agent` are served by the Node
console on its existing origin.

## 6. Transport `mesh` — MeshCentral agents

Devices of type `mesh_agent` with an active MeshCentral connection use the
MNG_KVM protocol:

1. The browser calls `POST /api/mesh/devices/{id}/desktop` on the console. The
   Node route checks authentication, `device.connect`, device scope and CSRF
   (guest and share links are validated and proxied separately), then proxies
   the request to the Go API.
2. The Go `meshcentral` gateway creates a relay tunnel and returns a
   `browser_url` of the form `/meshrelay.ashx?browser=1&p=2&id=...` plus the
   tunnel URL it sends to the agent (`*/meshrelay.ashx?p=2&id=...&rauth=...`).
3. The browser opens a WebSocket to that URL. `services/meshAshxProxy.js`
   proxies `/meshrelay.ashx` (and `/agent.ashx`, `/control.ashx`) to the Go
   API listener.
4. `MeshSession` in `rdclient/mesh-adapter.js` drives `BetterViewer`
   (`rdclient/betterviewer.js`, MNG_KVM, AGPL-3.0): tile/screen updates are
   drawn to the canvas, KVM input is encoded as MNG_KVM input records, and
   view-only and optional relay recording are passed through the tunnel
   request.

## 7. Transport `rdp` / `vnc` — RDP/VNC remote targets (Guacamole)

RDP/VNC hosts are stored as `remote_targets` (ids prefixed `rt_`). They are not
RustDesk peers and receive no agent identity. This is BetterDesk's protocol
gateway path:

```text
RemoteTargetSession (rdclient/remote-target.js)
  └─ ws(s)://console/ws/remote-target/rt_*
        Node services/remoteTargetGateway.js
          origin check + session + remote_target.connect + device scope
        └─ ws(s)://Go API/api/remote-targets/{id}/tunnel
              Go api/remote_target_gateway.go
                look up target, resolve and pin its address,
                check optional certificate fingerprint,
                dial loopback guacd, rewrite select/connect instructions
              └─ guacd (Apache Guacamole, loopback only)
                    └─ RDP/VNC target
```

The browser never receives the target host or the stored password. The Go
gateway rewrites the Guacamole `select` and `connect` instructions from the
server-side target record and the decrypted vault password; saved passwords
are sealed with AES-GCM under `REMOTE_TARGET_VAULT_KEY` and never returned by
list APIs. Loopback, link-local, metadata and multicast destinations are
rejected, and a configured certificate fingerprint is verified before dialing.

On the browser side, `RemoteTargetSession` parses Guacamole instructions and
renders PNG/JPEG image blobs to the canvas. Its capability set is deliberately
small and fixed: screen, mouse, keyboard and text clipboard. File transfer,
audio, multiple monitors and recording are not implemented in this viewer.

Operational and licensing constraints live in
[../features/RDP_VNC_REMOTE_TARGETS.md](../features/RDP_VNC_REMOTE_TARGETS.md)
and [../../remote-gateway/README.md](../../remote-gateway/README.md):

- `guacd` is pinned to Apache Guacamole 1.6.0 and must listen on loopback;
- the gateway is fail-closed when the supply-chain manifest is missing;
- the VNC path is blocked because LibVNCServer is GPL-2.0, outside the
  project's permissive-license policy; RDP still requires the transitive
  runtime audit described in the gateway manifest.

## 8. Legacy JPEG snapshot relay

`web-nodejs/services/remoteRelay.js` is an older agent path: the agent connects
to `/ws/remote-agent/<id>`, the viewer to `/ws/remote-viewer/<id>`, and the
relay forwards binary JPEG frames (2 MB cap, up to 5 viewers per device) plus
JSON input events. Its page is `views/remote-viewer.ejs` and it is marked
beta. The audit notes that the analogous bd-signal snapshot path is limited to
roughly 30 input events per second and is a fallback for low-bandwidth or
relay-unavailable cases, not a replacement for the streaming transports.

## 9. How this compares with Apache Guacamole

Guacamole separates the browser from remote protocols with a server-side
gateway: `guacd` runs the protocol client (RDP/VNC/SSH), decodes the remote
display, and sends the browser a stream of drawing instructions (`img`, `blob`,
`img`, clipboard, audio streams) over the Guacamole protocol. The browser side
is a thin renderer, so any protocol `guacd` supports works without a
protocol-specific browser client. The costs are server CPU and bandwidth for
every session, and the gateway necessarily terminates the protocol and sees
the session content.

BetterDesk's `rd` path moves that work into the browser: the browser holds the
RustDesk session keys and protocol state, while the server is a relay that
cannot read the media. That scales better and preserves end-to-end encryption,
but it only works for devices that speak a protocol the browser implements —
in practice RustDesk peers. For RDP/VNC hosts, where no native browser
protocol client exists, BetterDesk takes the Guacamole route instead of
reimplementing RDP/VNC in JavaScript. Both models coexist behind the same
`/remote/:deviceId` page and the same permission/scope checks.

## 10. Security model

- **Page access.** The viewer requires an authenticated console session with
  the relevant permission (`device.connect`; `remote_target.connect` for
  RDP/VNC targets) and device-group/folder scope. Guest access is granted per
  peer through an access link, optionally view-only; see
  [../features/GUEST_ACCESS_LINKS.md](../features/GUEST_ACCESS_LINKS.md).
- **WebSocket upgrades.** Every transport validates the Origin before
  upgrading, rejects unauthenticated requests, checks the transport-specific
  permission and scope, and enforces connection limits and idle timeouts.
  Cross-site WebSocket hijacking is blocked in the shared upgrade path
  (`middleware/wsOrigin.js`, `services/wsUpgradeRouter.js`).
- **End-to-end encryption.** RustDesk sessions are encrypted between the
  browser and the peer; the relay and the Node bridge forward opaque frames.
  CDAP sessions are relayed and terminated by the Go gateway (not end-to-end
  between browser and agent); view-only is enforced there. Remote-target
  sessions are terminated by `guacd` by design, and credentials stay
  server-side.
- **View-only.** Each transport enforces it where it can do so
  authoritatively: CDAP in the Go gateway (`ErrViewOnly`), MeshCentral through
  the tunnel request and agent, the RDClient through session flags and
  disabled clipboard/file actions. Guests may additionally be restricted to
  named peers. Browser support agents are always view-only: the gateway forces
  `view_only=true`, the remote route forces view-only capabilities, and the
  page never sends input, control or clipboard messages.
- **Browser support agent surface.** Enrollment links are stored hash-only
  (`bae_` + SHA-256 prefix), are single-use and expire (default 60 min, max
  24 h). Device credentials are bound device tokens; revoking a device revokes
  all of its tokens, disconnects its CDAP session, clears pending requests and
  push subscriptions, and marks the peer offline. Public POST endpoints are
  exempt from panel CSRF only for the exact paths listed in `server.js`; they
  authenticate with the enrollment token or device credential in the body.
  The public WebSocket relay validates Origin and does no cookie
  authentication. The service worker and page are `noindex`.

Related specifications: [../security/THREAT_MODEL.md](../security/THREAT_MODEL.md)
and [../security/ENCRYPTION_SPEC.md](../security/ENCRYPTION_SPEC.md).

## 11. Deployment constraints

- **HTTPS matters for media quality.** WebCodecs requires a secure context, so
  serving the console over HTTPS enables hardware decoding and every
  negotiated codec. Over plain HTTP the viewer silently falls back to the
  H.264-only JMuxer path. See
  [../setup/HTTPS_SETUP.md](../setup/HTTPS_SETUP.md) and the audit linked
  above.
- **The viewer lives in the Node console.** `/remote*`, `/ws/*`,
  `/api/remote/*` and the MeshCentral `.ashx` endpoints are owned by the Node
  console; the Go console proxies them to Node with a signed handoff statement
  (`betterdesk-server/web/handler.go`, `nodeOwnedPath`) and returns 502 when
  Node is absent. See
  [../important/go-console-parity-and-api-surface.md](../important/go-console-parity-and-api-surface.md).
- **Ports.** The port map and firewall requirements are defined once in
  [../CONNECTION_PORTS.md](../CONNECTION_PORTS.md); this document deliberately
  does not duplicate port numbers.
- **Guacamole gateway.** Only needed for RDP/VNC remote targets; without a
  configured, valid `guacd` the `rt_*` path is unavailable, while RustDesk,
  CDAP and MeshCentral paths keep working.

## 12. Known limitations and roadmap pointers

From [../RDCLIENT_VS_RUSTDESK_AUDIT.md](../RDCLIENT_VS_RUSTDESK_AUDIT.md):

- no direct hole punching or LAN discovery in the browser;
- microphone capture, file-transfer resume, PTY terminal and peer consent
  prompts are not implemented;
- HTTP deployments lose WebCodecs (H.264 fallback only);
- the Guacamole viewer has no file transfer, audio, multi-monitor or
  recording;
- the agent JPEG path is a fallback, not a continuous video pipeline;
- browser support agents are view-only by design (no input, clipboard or file
  transfer), require HTTPS for screen capture and Web Push, and need a TURN
  server for reliable WebRTC across NATs;
- Web Push delivery depends on a browser push service and VAPID keys stored in
  the server database; pending requests expire after 10 minutes and screen
  sharing always needs the user's click.

The phased browser-client plan in
[../features/WEB_REMOTE_CLIENT_PLAN.md](../features/WEB_REMOTE_CLIENT_PLAN.md)
is retained for product history only and is not an implementation
specification.

## 13. Source map

| Area | Files |
|---|---|
| Viewer page and transport selection | `web-nodejs/routes/remote.routes.js`, `web-nodejs/views/remote.ejs`, `web-nodejs/views/layouts/viewer.ejs`, `web-nodejs/public/js/remote.js` |
| RustDesk browser client | `web-nodejs/public/js/rdclient/client.js`, `connection.js`, `protocol.js`, `crypto.js`, `video.js`, `renderer.js`, `audio.js`, `input.js`, `filetransfer.js`, `clipboard.js` |
| Signal/relay WebSocket bridge | `web-nodejs/services/wsRelay.js`, `web-nodejs/services/wsUpgradeRouter.js`, `web-nodejs/middleware/wsOrigin.js` |
| Go signal and relay servers | `betterdesk-server/signal/`, `betterdesk-server/relay/`, `betterdesk-server/protos/rendezvous.proto`, `message.proto` |
| CDAP transport | `web-nodejs/public/js/rdclient/cdap-adapter.js`, `betterdesk-server/api/cdap_handlers.go`, `betterdesk-server/cdap/gateway.go`, `cdap/desktop.go`, `cdap/webrtc.go` |
| Browser support agent | `web-nodejs/views/browser-agent.ejs`, `public/js/browser-agent.js`, `public/browser-agent-sw.js`, `services/browserAgentProxy.js`, `routes/browserAgent.routes.js`, `betterdesk-server/api/browser_agent_handlers.go`, `betterdesk-server/browseragent/`, `betterdesk-server/webpush/` |
| MeshCentral transport | `web-nodejs/public/js/rdclient/mesh-adapter.js`, `betterviewer.js`, `web-nodejs/routes/meshcentral.routes.js`, `web-nodejs/services/meshAshxProxy.js`, `betterdesk-server/meshcentral/` |
| RDP/VNC remote targets | `web-nodejs/public/js/rdclient/remote-target.js`, `web-nodejs/services/remoteTargetGateway.js`, `betterdesk-server/api/remote_target_gateway.go`, `betterdesk-server/api/remote_target_handlers.go`, `remote-gateway/` |
| Legacy JPEG relay | `web-nodejs/services/remoteRelay.js`, `web-nodejs/views/remote-viewer.ejs` |
| Parity audit | `docs/RDCLIENT_VS_RUSTDESK_AUDIT.md` |
| Console ownership boundary | `betterdesk-server/web/handler.go` (`nodeOwnedPath`), `betterdesk-server/web/panel_handoff.go` |

## 14. References

- [RDClient ↔ RustDesk feature parity audit](../RDCLIENT_VS_RUSTDESK_AUDIT.md)
- [RDP/VNC remote targets](../features/RDP_VNC_REMOTE_TARGETS.md)
- [Guest access links](../features/GUEST_ACCESS_LINKS.md)
- [Go console parity and API surface](../important/go-console-parity-and-api-surface.md)
- [CDAP protocol](CDAP_PROTOCOL.md)
- [RDP/VNC gateway contract](../../remote-gateway/README.md)
- [Connection ports](../CONNECTION_PORTS.md)
- [Threat model](../security/THREAT_MODEL.md)
- [Encryption specification](../security/ENCRYPTION_SPEC.md)
- [HTTPS setup](../setup/HTTPS_SETUP.md)
- [Web remote client plan (historical)](../features/WEB_REMOTE_CLIENT_PLAN.md)
