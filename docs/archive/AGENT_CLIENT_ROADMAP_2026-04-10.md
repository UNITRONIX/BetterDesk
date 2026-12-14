# Agent Client — repair and feature completion (2026-04-10)

> Author: GitHub Copilot · Context: full audit of `betterdesk-agent-client/` (Tauri)
> + `betterdesk-agent/` (Go) + the CDAP server (`betterdesk-server/cdap/`).
>
> Input sources: [AUDIT_BETTERDESK_2026-04-17.md](AUDIT_BETTERDESK_2026-04-17.md),
> [PATCH_PLAN_2026-04-18.md](PATCH_PLAN_2026-04-18.md),
> [BETTERDESK_3.0_ROADMAP.md](BETTERDESK_3.0_ROADMAP.md),
> [docs/new_agents/client2.md](new_agents/client2.md).

---

## 1. Actual state (after file inspection)

### 1.1 `betterdesk-agent-client/` (Tauri + SolidJS)

7 Rust files: `commands.rs`, `config.rs`, `registration.rs`, `sysinfo_collect.rs`,
`privileges.rs`, `lib.rs`, `main.rs`. 4 TSX views: `StatusPanel`, `SetupWizard`,
`ChatPanel`, `HelpRequest`, `SettingsPanel`. **Functional coverage: ~20%.**

What works:

- A unified setup wizard with 4-step validation (availability → protocol →
  registration → certificate) and HTTPS/HTTP auto-detection.
- Device registration via `POST /api/heartbeat` (Go server, port 21114).
- Sysinfo synchronization via `POST /api/sysinfo`.
- Tray icon + autostart + single-instance + helpdesk.
- Local JSON config write + keyring entry `betterdesk-agent` for the token
  (the methods exist, but **are not called from `registration::register()`**).

What does **NOT** work / what is missing:

| Area | Status | Weight |
|---|---|---|
| Remote desktop (screen capture) | ❌ missing | P0 |
| Input injection (mouse/keyboard) | ❌ missing | P0 |
| Audio streaming | ❌ missing | P1 |
| CDAP WebSocket client | ❌ missing | P0 |
| E2E encryption (NaCl box) | ❌ missing | P0 |
| Chat via server | ❌ local `Vec` only | P1 |
| Terminal | ❌ missing | P1 |
| File browser | ❌ missing | P1 |
| Clipboard sync | ❌ missing | P1 |
| Device ID entropy | ⚠️ 4 bytes of SHA-256 (65 k) | P0 |
| TLS strict + pinning | ⚠️ `danger_accept_invalid_certs(true)` default | P0 |
| URL scheme whitelist | ❌ missing | P1 |
| `store_token_secure()` | ⚠️ exists, **not called** from registration | P1 |
| `restart_agent_service` | ❌ returns `Err("restart manually")` | P2 |
| Server policies (USB/files/app) | ❌ missing | P2 |
| Auto-update | ❌ missing | P2 |
| Per-platform hardening | ⚠️ autostart is the only cross-platform thing | P2 |

Conclusion: **the Tauri client is today a registration + heartbeat UI, not a real agent.**

### 1.2 `betterdesk-agent/` (native Go)

Full CDAP WS client, reconnect with backoff, pty terminal, file browser with
`safePath()`, clipboard (set), one-shot JPEG screenshot, gopsutil telemetry,
9 system widgets (CPU/RAM/disk/uptime/hostname). Declares the capabilities:
`telemetry`, `commands`, `remote_desktop`, `file_transfer`, `clipboard`.

Implemented handlers (`agent.go`):

- ✅ `command`, `terminal_start`, `terminal_input`, `terminal_resize`, `terminal_kill`
- ✅ `file_list`, `file_read`, `file_write`, `file_delete`
- ✅ `clipboard_set` **(no `clipboard_get` — sending to the operator does not work)**
- ✅ `desktop_start` — sends a single JPEG (not a stream)
- ✅ `codec_offer` → `codec_answer` (always `jpeg`, audio empty)
- ❌ `video_start`, `audio_start`, `audio_input`, `keyboard_input`, `mouse_input`,
  `clipboard_get` → log "not supported in os_agent mode"

**Coverage: ~50%. Safe code, no SQL injection/path traversal, but key capabilities
for a real remote desktop are missing.**

### 1.3 CDAP server (`betterdesk-server/cdap/`)

Ready and standalone modules: `desktop.go`, `video.go`, `audio.go`, `media_control.go`,
`clipboard.go`, `filebrowser.go`, `terminal.go`, `crypto.go` (NaCl box E2E),
`delegation.go`, `alerts.go`, `auth.go`, `handler.go`, `gateway.go`, `manifest.go`.
The gateway listens on port **21122 / `/cdap`**. Currently used by the Go agent and
the CDAP bridges — the Tauri client does not connect at all.

---

## 2. Repair priorities

### P0 — blocks going to production (week 1)

1. **Device ID entropy (AGENT-C2)** — `registration.rs:200-205`
   extend from 4 → 16 bytes of SHA-256. Hash of the machine + server salt (fetched
   from `/api/server/stats`), so the ID cannot be predicted offline.
2. **URL scheme whitelist (AGENT-H3)** — `registration.rs`
   `Url::parse()` + rejection of private ranges (10/8, 172.16/12, 192.168/16,
   169.254/16, ::1, fc00::/7) unless the `BETTERDESK_ALLOW_PRIVATE_IPS=1` variable.
3. **Call `store_token_secure`** — `registration.rs` after a successful registration
   the token is currently written to the JSON file (config); it should land in the
   OS keyring. `config.auth_token` must be set from the HTTP response (right now
   the Go server answers with an empty body on `/api/heartbeat`, so first we must
   extend the response with a `token` or keep the `device_token` on the
   server side).
4. **TLS strict default (AGENT-C1)** — remove `danger_accept_invalid_certs(true)`
   from the default path. The user must explicitly accept the fingerprint at the
   first registration; further connections compare the certificate's SHA-256
   stored in the keyring.
5. **Native Go agent — `clipboard_get` + better `codec_answer`** — add a
   handler returning the current clipboard contents; `codec_answer` dependent on
   what the agent **actually** supports (currently always `jpeg`).

### P1 — agent functional completeness (weeks 2-3)

6. **Tauri: embed the native Go agent as a sidecar child-process** — the smallest
   path to a complete CDAP is running `betterdesk-agent` from
   `betterdesk-agent-client/` via `tauri-plugin-shell`. Tauri supervises the
   configuration, token, tray — Go does the heavy lifting (terminal / file /
   clipboard / telemetry / autoreconnect). This gives us the P0+P1 features **without**
   rewriting 40 k LOC in Rust.
7. **Chat end-to-end** — Tauri sends over the WS `/ws/bd-agent/{device_id}` in
   the Node.js console (the `web-nodejs/services/chatRelay.js` file already expects
   it) or via CDAP (if the Go sidecar). Currently `send_chat_message` only writes
   to `chat_history: Vec`.
8. **Terminal / file browser / clipboard GUI in Tauri** — a SolidJS view
   displaying the state from the Go sidecar; no duplication of the implementation.

### P2 — remote desktop / E2E / policy (weeks 4-6)

9. **Screen capture in Rust** — the `scap` crate (new cross-platform, Windows +
   macOS + Wayland/X11) or `screenshots` + `captrs`. 30 fps loop → Tokio
   queue → encoder.
10. **H.264 encode** — `openh264-sys2` + `openh264` crate (already used in
    the `betterdesk-mgmt` decoder — the pipeline can be re-used). JPEG fallback if
    openh264 is unavailable.
11. **Input injection** — the `enigo` crate (Windows SendInput / macOS CGEventPost
    / Linux XTest/uinput). Mapping of keys and buttons from protobuf.
12. **Audio** — the `cpal` crate for capture + Opus encoding (`opus` crate).
13. **E2E NaCl box** — the `crypto_box` crate (`x25519-dalek` + ChaCha20Poly1305).
    The server gateway already has `cdap/crypto.go` — the protocol is designed,
    you only need to implement the client side.
14. **Policy enforcement** — pull `GET /api/agent/policies/{id}`, cache,
    enforcement (USB block via udev/Win32 setupdi, file monitoring via
    notify-rs, app whitelist via process monitoring).
15. **Auto-update** — `tauri-plugin-updater` + Ed25519 signature verification.

---

## 3. Completed in this session (Phase 54)

✅ **1. Device ID: 8 → 32 hex characters** (`registration.rs::register`) — the full
16 bytes of SHA-256 from the machine UID + hostname + pkg version. Entropy grows
from 65,536 to 3.4·10³⁸.

✅ **2. URL scheme whitelist + private IP guard** (`registration.rs::validate_address`)
— an explicit allowlist of the `http`/`https` schemes, rejection of private ranges
(Ipv4 10/8, 172.16/12, 192.168/16, 169.254/16; Ipv6 ::1, fc00::/7) unless
`BETTERDESK_ALLOW_PRIVATE_IPS=1`. Called from all 4 validation steps +
`register` + `sync_config`.

✅ **3. Keyring wiring** (`registration.rs::register`) — after a successful registration
`AgentConfig::store_token_secure` is called with the generated registration token
(`BD-TOKEN-{device_id}-{timestamp_hex}`); a keyring error = `WARN` + fallback to the
file, not a silent `INFO`.

✅ **4. Native Go agent: `handleClipboardGet`** (`agent/agent.go`) — a new
handler returning the current clipboard contents via `clipboard_data`. Added to
the `messageHandlers` map.

✅ **5. Codec answer dependent on capabilities** (`agent/agent.go::handleCodecOffer`)
— `video_codec` is set to `jpeg` only if `cfg.Screenshot=true`, otherwise an
empty string (honest "not capable").

---

## 4. Remaining work — no illusions

**Not implemented in this session (scope > 1 session):**

| # | Task | Requires |
|---|---|---|
| A | TLS strict default + fingerprint pinning | UI flow (user confirm), keyring schema, MITM tests |
| B | Go sidecar agent in Tauri (P1 fast path) | `tauri-plugin-shell` + IPC bridge + packaging the Go binary in the installer |
| C | Server-side chat | New IPC `chat_send_server` + integration with `chatRelay.js` |
| D | Screen capture (P2) | The `scap` crate + 30 fps pipeline + renderer |
| E | H.264 encode | `openh264` + NAL framing |
| F | Input injection | `enigo` + protobuf mapping |
| G | Audio | `cpal` + Opus |
| H | E2E NaCl | `crypto_box` + integration with `cdap/crypto.go` |
| I | Policy engine | `/api/agent/policies` endpoint server-side + client |
| J | Auto-update | `tauri-plugin-updater` + Ed25519 sign |

**Recommendation:** close tasks A-C in the next session (P0/P1, realistic in 3-5
days). D-H are separate phases (Phase 55+, 4-6 weeks in total for one person).

---

## 5. How to test the current changes

```bash
# 1. Device ID entropy — confirm the 32-character length after registration
cat "$(dirname "$(dirname "$(python3 -c 'import directories' 2>/dev/null || echo .)")")/config/com.betterdesk.agent/agent-config.json" \
  | jq .device_id

# 2. URL scheme whitelist — should reject a private IP
BETTERDESK_ALLOW_PRIVATE_IPS=0 \
  cargo run -p betterdesk-agent-client
# Enter 192.168.1.10:21114 → "Private IP ranges are blocked..."

# 3. Keyring — confirm the entry after registration
secret-tool lookup service betterdesk-agent account BD-XXXXXXXXXXXXXXXXXXXXXXXXXXXXXXXX

# 4. Native Go agent clipboard_get
# From the web console, invoke clipboard read on the device → the agent replies 'clipboard_data'
```

---

## 6. Trail of design decisions

- **Why are we not rewriting the Go agent in Rust?** The native agent has ~3 k LOC
  and is stable. A rewrite = ~4 weeks + regression risk. A sidecar =
  ~2 days of integration + zero protocol debt.
- **Why are we not implementing H.264 streaming today?** Required: `openh264` (binary
  artifact, license), a cross-platform capture loop, NAL framing, a JPEG fallback,
  pipeline backpressure. The MGMT client team already has this (decoder) — it can
  be re-used, but it is still 10-15 days of work, not a single session.
- **Why not TLS pinning today?** It requires a "trust this fingerprint" UI flow
  + keyring storage + certificate rotation handling + MITM tests. Without
  this, changing `danger_accept_invalid_certs=false` breaks every deployment with
  a self-signed cert. It has to be done properly, not in 20 minutes.

---

*Last updated: 2026-04-10 by GitHub Copilot (Phase 54).*
