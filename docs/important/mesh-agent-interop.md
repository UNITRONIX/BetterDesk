# MeshCentral / MeshAgent — interoperability and what is pinned

**Status:** frozen in CI (2026-12-12, stage E0). The desktop picture is proven by a test, `p=2` and
the recording container have golden files; live verification (E0b) needs separate approval.
**Scope:** the agent → Go server → console path only (remote desktop/KVM in BetterViewer).
BetterDesk and RustDesk transports are in [../CONNECTION_PORTS.md](../CONNECTION_PORTS.md); the
rest of the API surface is in [go-console-parity-and-api-surface.md](./go-console-parity-and-api-surface.md).

---

## 1. What the gateway implements

`betterdesk-server/meshcentral/` is a self-contained implementation of the MeshCentral protocol
hosted inside the Go process — no Node, no MeshCentral container. The gateway's five routes mount
on the same listener as the panel:

| Route | Method | Role |
|---|---|---|
| `/agent.ashx` | WebSocket (method-less) | agent: binary handshake, `SendTunnel`, heartbeat |
| `/meshrelay.ashx` | WebSocket | relay: browser and agent, `p=2` = KVM |
| `/meshcore.js`, `/bettercore.js` | GET | static assets for agent/core |
| `/control.ashx` | POST | console JSON, authorized by JWT + `X-MeshAuth` |

Manifest classes: the first four are `public` with audience `meshcentral-agent` (the agent protocol
is binary, so an HTTP method is not part of it); `/control.ashx` is `panel`/`operator`.
Golden file: `api/testdata/mesh_agent_routes.golden.txt` (`TestMeshAgentSurfaceFrozen`).

## 2. The contract that cannot change without an alias

A deployed agent cannot be upgraded from this repository, so the shapes below are an agreement with
binaries already running in fleets.

**Handshake (`/agent.ashx`).** `cmdAuthRequest` (98-byte nonce) → `cmdAuthVerify` signed with the
agent key → `authInfo` → `confirm` with `coreModuleHash`.
Test: `TestAgentHandshakeInterop` (`meshcentral/agent_interop_test.go`, helper `dialMeshAgent`).

**Tunnel request.** The server tells the agent:

```json
{"action":"msg","type":"tunnel","value":"*/meshrelay.ashx?p=2&id=<relayID>&rauth=<cookie>"}
```

**Address handed to the console.** `CreateDesktopTunnel` returns a `browser_url` with the prefix:

```
/meshrelay.ashx?browser=1&p=2&id=<relayID>&nodeid=<nodeID>&auth=<cookie>
```

BetterViewer is launched with this exact string, so its shape is part of the contract (asserted in
`TestMeshDesktopPictureFlow`). The `auth`/`rauth` cookies are sealed AES-GCM blobs with a TTL
(`CookieCodec.Decode(cookie, 240)` — 240 **minutes**); a corrupt or foreign value answers `403`
before `websocket.Accept` is reached.

**The `p` parameter.** `p=2` means MNG_KVM (the multiplexed `relayHub`); other values fall through
to plain two-peer pairing (`pairRelay`). The pairing signal is `c`, or `cr` when recording is on
(`RelayConnectSignal`, `meshcentral/terminal.go:4`) — both peers must receive it, because the client
waits for it before sending its first frame.

**MNG_KVM framing.** `[0]=0`, `[1]=cmd`, `[2:4]=total length BE`, payload from byte 4.
`CMD_TILE=3` (tile), `CMD_SCREEN=7` (whole screen), `CMD_KEYSTATE=18` (input).

**Recording container.** `<dataDir>/mesh-recordings/<peerID>_<type>_<timestamp>_<random>.mcrec`,
record layout `'T' | msgType | len24 BE | payload`, where `dataDir = filepath.Dir(cfg.DBPath)`.
The panel reads it through `GET /api/mesh/recordings` and `GET /api/mesh/recordings/{id}`; the
`{id}` resolves inside that directory only — `..\..\mesh.db`, `../../etc/passwd`, `sub/notes.txt`
and an empty string all give `404` (`TestMeshRecordingListAndDownload`).

**Agent configuration.** `GET /api/mesh/download.msh` returns the file an operator feeds to the
agent installer: `MeshName`, `MeshType=2`, `MeshID` (`0x` + 96 hex), `ServerID` (96 hex, SHA-384,
per installation), `MeshServer=wss://<host:port>/agent.ashx`. A non-standard port has to survive.
Golden file `api/testdata/mesh_msh.golden.txt` masks `ServerID` only.

## 3. Proof that a picture actually flows

`meshcentral/desktop_flow_test.go` simulates both sides without a network:

1. the agent completes the handshake and waits for `SendTunnel`,
2. the console requests `p=2` with `record=true`, `viewOnly=false`,
3. both sides dial `/meshrelay.ashx` with the issued credentials,
4. the agent sends 3 picture frames (screen + 2 tiles) and receives 1 input byte,
5. the test compares the bytes **identical in both directions**, checks `cr` reached both peers,
   then reads the `.mcrec` and confirms it holds all 4 records in order,
6. audit: `mesh_session_start` (`registry.go:258`), `mesh_relay_paired` (`relay_hub.go:142`),
   `mesh_session_end` (`relay_hub.go:215`), the last one carrying the recording path,
7. after close: the `relayHub` and `relayMeta` are empty and `relays` holds no entry.

Negatives: `TestMeshRelayRejectsBadCredential` (a guessed `rauth` → `403`, no leaked
`relayMeta`/`relays` entries), `TestMeshDesktopTunnelViewOnly` (input does not pass).
Failure messages never contain live credentials — `relayPathWithoutQuery` redacts the query string.

## 4. What E0 cost beyond the plan

`go test -race ./meshcentral/` on the new flow test surfaced a **real data race** in `relay_ws.go`:
the handler read `ctx` while it was assigning `ctx2`, and the watcher goroutine did the same. The
stakes were the relay session's lifetime — sometimes it died with the request, sometimes it waited
for a gateway restart. The fix binds `reqCtx, gwCtx := ctx, g.ctx` before the watcher starts. This
test would have shipped the race; CI runs `-race ./...` anyway
(`.github/workflows/go-server-ci.yml:43`).

## 5. Not verified yet (E0b — needs approval)

The tests prove the server speaks correctly to *the MeshCentral protocol documentation*, not to a
real agent binary. To close that, on the test host:

- run actual MeshAgents (Windows + Linux) against `MeshServer=wss://<test>/agent.ashx`,
- download the `.msh` from the panel and confirm the agent registers with no edits,
- open a KVM session from the console and confirm the picture, the input, and a playable `.mcrec`,
- check reconnect after a server restart and after the gateway's `Stop()`,
- observe behaviour when the read limit (`SetReadLimit(32 MiB)`) is exceeded.

Service restarts and any change on the shared host happen only after the operator's explicit decision.
