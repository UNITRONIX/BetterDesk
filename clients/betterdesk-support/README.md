# BetterDesk Support — controller workspace (skeleton)

Controller-only Go client workspace for BetterDesk support sessions. This is
the **C1 skeleton**: project layout, configuration and a stubbed connection
module built on the C0 protocol conformance primitives. There is no session
engine, no host engine and no Rust code here by design.

## Milestones

- **C0 — done.** Protocol conformance suite in `betterdesk-server/conformance/`:
  an independent reference client pinning the wire contract the RustDesk client
  relies on (BytesCodec framing, secure handshake, registration, punch/relay
  request framing, fingerprint validation). Run it with
  `cd betterdesk-server && go test ./conformance/... -count=1`.
- **C1 — skeleton (this workspace).** Runnable CLI shell that loads config and
  can probe a signal server through the conformance primitives. The connection
  module is an honest stub: it registers an ephemeral identity and performs a
  health check, but opens no remote-desktop session.
- **C2 — planned.** Go core library: session negotiation, relay/punch session
  engine, and the WebView-based controller UI on top of this skeleton.

## Relationship to the old client

`betterdesk-desktop_old` (Rust/Flutter) at the repository root is inspiration
only — it is not modified, vendored or depended on here. This workspace is a
fresh controller-only implementation; the old desktop client's feature set is
the reference for what the C2 controller shell should eventually cover.

## Layout

```
cmd/bdsupport/          CLI entry point (config dump, milestone status, --probe)
internal/config/        Environment-driven configuration
internal/connection/    Stubbed controller connection built on conformance.*
```

## Running

```sh
cd clients/betterdesk-support
go build ./...
go run ./cmd/bdsupport            # config + milestone status
go run ./cmd/bdsupport --probe    # dial a signal server, register, health-check
```

## Configuration

Environment variables (see `internal/config`):

- `BDS_SUPPORT_SIGNAL_ADDR` — signal server address, default `127.0.0.1:21117`
- `BDS_SUPPORT_KEY_FILE` — path to the server's base64-encoded Ed25519
  **private** key file (the same `-key-file` the server runs with, e.g.
  `id_ed25519`); the public fingerprint is derived from it. Optional: when
  unset, `--probe` runs a **plain, unverified session** (server fingerprint
  NOT checked) and says so — acceptable for local testing only.
- `BDS_SUPPORT_TIMEOUT` — probe timeout, default `10s`