# Protocol conformance suite

This package is an independent reference client for the BetterDesk rendezvous
wire contract: it encodes the protocol behaviour the RustDesk client relies on,
implemented from the specification rather than by reusing server helpers, so it
can detect contract drift in the server.

## Coverage

| Area | What is pinned |
| --- | --- |
| Framing | BytesCodec variable-length TCP headers (boundary lengths 0/63/64/16383/16384/4194303/4194304), raw protobuf UDP datagrams, one protobuf per WebSocket binary frame, empty-frame keepalives |
| Secure handshake | Server-signed Curve25519 KeyExchange key (96-byte blob: 64-byte Ed25519 signature + 32-byte pubkey), NaCl-box-wrapped 32-byte symmetric key, secretbox framing with pre-increment nonce (`[u64 LE counter][16 zero bytes]`, first message = 1), wrong-server-key refusal |
| Registration | RegisterPeer `request_pk` semantics on UDP/WebSocket, RegisterPk identity immutability (UUID_MISMATCH on foreign UUID, NOT_SUPPORT on foreign PK / empty ID, INVALID_ID_FORMAT on invalid ID), 12 s keep-alive suggestion |
| Punch / relay | RequestRelay echo + signed target IdPk fingerprint, forwarded RequestRelay to the target, relay-leg UUID claim handshake, unauthorized relay UUID refusal, framed PunchHoleResponse refusing with OFFLINE + relay server for unknown targets, relay health-check token echo |

Server-dependent tests build and boot a real BetterDesk server
(`-mode=all` with helpdesk/CDAP/mesh panels disabled via env) on reserved
ephemeral ports. **A build or start failure FAILS the suite** (it runs
automatically in CI, so a silent skip would be a false green); the only clean
opt-out is `BETTERDESK_CONFORMANCE_SKIP=1`.

## Running

```sh
cd betterdesk-server
go test ./conformance/... -count=1
```

The framing tests (`framing_test.go`) always run — they need no server and
cross-check the reference primitives against `codec` and `crypto` in both
directions. CI already includes this package automatically because
`.github/workflows/go-server-ci.yml` runs `go test -race -count=1 -timeout=20m ./...`.

Environment overrides:

- `BETTERDESK_CONFORMANCE_SKIP=1` — skip all server-dependent tests.
- `BETTERDESK_CONFORMANCE_SERVER_BIN=/path/to/binary` — use a prebuilt server
  binary instead of running `go build`.

## Known gaps

- The full punch loop (PunchHole → PunchHoleSent → PunchHoleResponse with
  signed peer key) is not covered end-to-end: the server branches into LAN
  exchange detection on loopback connections, which makes the outcome
  nondeterministic in this harness. Only the framed refusal for unknown
  targets is pinned.
- Punch authorization fallbacks (panel-signal-proxy loopback CIDR,
  FindAllByIP single-peer, legacy outbound) are server-internal policies, not
  wire contract; they are deliberately not asserted here.
- WebSocket relay transport (`relay/ws.go`) is not covered; only the TCP relay
  leg handshake is pinned.
- Port reservation validates TCP and UDP listeners on every candidate port and
  closes them only immediately before launching the server, but a residual
  TOCTOU window remains (the server must be able to bind the ports). A lost
  race fails loudly with the server log tail rather than skipping.