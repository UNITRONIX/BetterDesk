# BetterDesk Agent Client — Roadmap (2026-04-21)

> Goal: make `betterdesk-agent-client` (Tauri v2 + SolidJS) a fully functional
> **remote management agent** running invisibly in the operating system background
> (tray, no taskbar entry) — the counterpart of the RustDesk desktop app running
> on the managed device side.
>
> The operator client is **exclusively** `betterdesk-mgmt` (Tauri v2, a separate application).
> `betterdesk-agent-client` is visible to the end user only through the tray
> icon and an optional settings window.

---

## 1. Target architecture

```
┌─────────────────────────────────────────────────────┐
│   betterdesk-agent-client (Tauri, visible in tray)  │
│                                                     │
│  ┌─────────────────┐   ┌────────────────────────┐  │
│  │  UI / Tray      │   │  Sidecar Manager (Rust)│  │
│  │  SolidJS 4 tabs │   │  (sidecar.rs)          │  │
│  │  SetupWizard    │   │  start / stop / monitor│  │
│  │  StatusPanel    │   │  exponential backoff   │  │
│  │  ChatPanel      │   └──────────┬─────────────┘  │
│  │  SettingsPanel  │              │spawn + watch    │
│  └─────────────────┘              ▼                 │
│                          ┌────────────────┐         │
│                          │ betterdesk-    │         │
│                          │ agent (Go bin) │         │
│                          │ CDAP WS client │         │
│                          └───────┬────────┘         │
└──────────────────────────────────┼──────────────────┘
                                   │ ws://host:21122/cdap
                          ┌────────▼────────┐
                          │ BetterDesk      │
                          │ Server (Go)     │
                          │ CDAP Gateway    │
                          └────────┬────────┘
                                   │
                          ┌────────▼────────┐
                          │ betterdesk-mgmt │
                          │ (Operator)      │
                          └─────────────────┘
```

### Key principles

| # | Principle |
|---|--------|
| 1 | The agent **never** appears on the taskbar (`skipTaskbar: true` in `tauri.conf.json`) |
| 2 | The agent window is hidden by default — it appears only when the user clicks the tray icon or double-clicks |
| 3 | Heavy logic (CDAP, terminal, file browser, capture) = the **Go sidecar** `betterdesk-agent` |
| 4 | Tauri manages: registration, configuration, tray, keyring, the user UI, the consent dialog |
| 5 | The operator sees and controls the device **through the server**, not directly through the agent |
| 6 | User consent before a remote session is controlled by `require_consent` (Settings) |

---

## 2. Current state (2026-04-21)

### 2.1 What works

| Component | Status |
|-----------|------|
| Tray icon (hidden from the taskbar) | ✅ `skipTaskbar: true` |
| Window hidden by default | ✅ `visible: false` |
| Setup wizard (5-step validation) | ✅ HTTP REST |
| Registration via `/api/heartbeat` | ✅ |
| Device ID with 16 bytes of entropy | ✅ (Phase 54) |
| URL whitelist + private IP guard | ✅ (Phase 54) |
| Keyring (OS) token storage | ✅ (Phase 54) |
| Sysinfo via `/api/sysinfo` | ✅ |
| Single instance | ✅ tauri-plugin-single-instance |
| Autostart | ✅ tauri-plugin-autostart |
| Chat (local buffer) | ⚠️ no connection to the server |
| Help request | ✅ HTTP POST |

### 2.2 New in this session (Phase 55)

| Component | File | Status |
|-----------|------|------|
| `SidecarManager` | `sidecar.rs` | ✅ NEW |
| CDAP config fields in `AgentConfig` | `config.rs` | ✅ |
| `to_sidecar_config()` helper | `config.rs` | ✅ |
| Sidecar IPC commands (start/stop/restart/status) | `commands.rs` | ✅ |
| Auto-start the sidecar after Tauri loads | `lib.rs` | ✅ |
| Tray "Restart CDAP agent" | `lib.rs` | ✅ |
| Sidecar commands in `generate_handler!` | `lib.rs` | ✅ |

### 2.3 What does NOT work (required for full remote)

| Area | Status | Priority |
|--------|------|-----------|
| Go sidecar binary bundled in the installer | ❌ | **P0** |
| Continuous screen capture (H.264 / VP8) | ❌ Go agent only 1 JPEG | **P0** |
| Input injection (mouse, keyboard) | ❌ Go agent stub | **P0** |
| Chat via server (WS) | ❌ local Vec only | **P1** |
| Audio streaming | ❌ | **P1** |
| TLS cert pinning | ❌ | **P1** |
| Sidecar status UI in StatusPanel | ❌ missing | **P1** |
| Consent dialog before a session | ❌ missing | **P1** |
| Auto-update | ❌ | **P2** |
| Policy enforcement (USB/app/files) | ❌ | **P2** |
| E2E NaCl encryption (media) | ❌ | **P2** |

---

## 3. Deployment phase plan

### Phase 55 — Sidecar Foundation ✅ COMPLETED (2026-04-21)

Completed in this session:

1. **`sidecar.rs`** — a complete manager:
   - `find_binary()` — looks in `$BETTERDESK_AGENT_BIN`, the exe directory, the data dir, PATH
   - `write_go_config()` — writes JSON compatible with `betterdesk-agent/agent/config.go`
   - `spawn_process()` — launches the Go agent with `-config <path>`
   - `monitor_loop()` — tokio task, polls every 5s, exponential backoff (5s×2^n, max 5min)
   - `terminate_child()` — SIGTERM + 5s grace + force kill
   - `Clone` via `Arc<Inner>` — safe for multiple threads

2. **`config.rs`** new fields:
   - `api_key` — the API key for the CDAP gateway
   - `cdap_port` (default 21122)
   - `allow_screen_capture`, `require_consent`, `allow_terminal`, `allow_file_browser`, `allow_clipboard`
   - `auto_start_sidecar` (default true)
   - `to_sidecar_config()` → `SidecarConfig`

3. **`commands.rs`** — 4 new commands:
   - `get_sidecar_status` → `SidecarStatus { running, pid, restart_count, state, binary_path, cdap_url }`
   - `start_sidecar` — stops the previous one, writes the config, launches
   - `stop_sidecar` — SIGTERM + cleanup
   - `restart_sidecar` — alias of start
   - `restart_agent_service` — now delegates to `start_sidecar` (no longer returns Err "manually")
   - `AgentSettings` extended with the new capability fields

4. **`lib.rs`** integration:
   - `SidecarManager` in `AgentState`
   - Auto-start after boot if `auto_start_sidecar && is_registered`
   - Tray: "Restart CDAP agent" → immediate sidecar restart

---

### Phase 56 — Sidecar Bundling & UI Status (next session)

**Goal:** the agent binary available without manual installation; the UI shows the connection state.

#### 56.1 — Bundling Go binary

```
betterdesk-agent-client/
└── src-tauri/
    ├── build.rs           ← compile Go binary if CARGO_CFG_TARGET_OS matches
    └── binaries/
        ├── betterdesk-agent-x86_64-pc-windows-msvc.exe
        ├── betterdesk-agent-x86_64-unknown-linux-gnu
        └── betterdesk-agent-aarch64-apple-darwin
```

`build.rs` logic:
```rust
// If betterdesk-agent source available in parent workspace, compile it.
// Otherwise the binary must be placed manually / downloaded by installer.
fn main() {
    tauri_build::build();
    let target = std::env::var("CARGO_CFG_TARGET_OS").unwrap_or_default();
    let bin_name = if target == "windows" {
        "betterdesk-agent.exe"
    } else {
        "betterdesk-agent"
    };
    let src = format!("../betterdesk-agent/{}", bin_name);
    let dst = format!("binaries/betterdesk-agent-{}-{}-{}",
        env!("CARGO_CFG_TARGET_ARCH"),
        env!("CARGO_CFG_TARGET_VENDOR"),
        env!("CARGO_CFG_TARGET_OS"));
    // copy if exists (graceful — sidecar still works from PATH)
}
```

Alternatively: the ALL-IN-ONE script `betterdesk.sh/ps1` copies the binary file next to the Tauri agent `.exe`.

#### 56.2 — StatusPanel — the "Connection Status" section

A new section in `StatusPanel.tsx`:
```tsx
// Poll every 5s via invoke("get_sidecar_status")
// Show: status dot (green=running/orange=stopped/red=not_configured)
// Show: CDAP URL, PID, restarts
// Button: "Reconnect" → invoke("restart_sidecar")
```

#### 56.3 — SettingsPanel — new fields

- API Key field (password, type password)
- CDAP Port field  
- Toggle switches: Allow screen capture, Allow terminal, Allow file browser, Allow clipboard, Require consent
- "Auto-start CDAP agent" toggle

---

### Phase 57 — Continuous Screen Capture in Go Agent (weeks 2-3)

**Goal:** instead of a single JPEG per `desktop_start`, the Go agent streams a continuous feed.

#### Strategy

Modification of `betterdesk-agent/agent/`:
- `desktop.go` — new capture loop module
- Crate (via CGo or exec): `screencapture`, `screenshot-rs` → PNG → JPEG → CDAP frame
- Or: invoking system tools:
  - Linux: `ffmpeg -f x11grab` or `scrot -` (stdout pipe)  
  - Windows: `ffmpeg -f gdigrab` or Windows GDI `BitBlt`
  - macOS: `screencapture -t jpg -` or `AVFoundation`
- Protocol: `desktop_frame` every ~33ms (30fps) with `format: "jpeg"`, `sequence_no`, `timestamp`

The server-side CDAP `desktop.go` already supports a frame stream — the agent only has to keep sending frames.

```go
// agent/desktop.go (new file in betterdesk-agent)
type DesktopStream struct {
    sessionID string
    stop      chan struct{}
    ticker    *time.Ticker
    agent     *Agent
}

func (s *DesktopStream) Run() {
    for {
        select {
        case <-s.stop:
            return
        case <-s.ticker.C:
            data, err := CaptureScreenshot()
            if err != nil { continue }
            s.agent.sendMessage("desktop_frame", map[string]any{
                "session_id": s.sessionID,
                "format":     "jpeg",
                "data":       base64.StdEncoding.EncodeToString(data),
                "timestamp":  time.Now().UnixMilli(),
            })
        }
    }
}
```

Files to change:
- `betterdesk-agent/agent/agent.go` — `handleDesktopStart` launches `DesktopStream`, `handleDesktopStop` stops it
- `betterdesk-agent/agent/desktop.go` — new file with `CaptureStream`

#### User consent (consent dialog)

When the server sends `desktop_start`:
1. The Go agent checks `cfg.RequireConsent` (new field)
2. If true: it sends to Tauri over stdout the JSON `{"type":"consent_request","session_id":"..."}`
3. Tauri reads the sidecar stdout and emits the Tauri event `consent-request`
4. The frontend (SolidJS) shows the dialog: "Operator XYZ wants to access the screen. Allow?"
5. The frontend invokes `start_sidecar` or an event → the Go agent gets the answer via stdin

---

### Phase 58 — Input Injection in Go Agent (weeks 3-4)

**Goal:** the operator can control the remote device's mouse and keyboard.

#### Go agent — new handlers

```go
// agent/input.go (new file)

// handleKeyboardInput — pressing keys
func (a *Agent) handleKeyboardInput(msg *Message) {
    var p struct {
        Key       string `json:"key"`    // "a", "Enter", "F1", etc.
        Modifiers []string `json:"modifiers"` // ["ctrl", "shift"]
        Type      string `json:"type"`   // "keydown" | "keyup" | "keypress"
        Unicode   string `json:"unicode,omitempty"` // Unicode char
    }
    _ = json.Unmarshal(msg.Payload, &p)
    injectKey(p) // platform-specific
}

// handleMouseInput — movement, clicks, scroll
func (a *Agent) handleMouseInput(msg *Message) {
    var p struct {
        X      int    `json:"x"`
        Y      int    `json:"y"`
        Button string `json:"button"` // "left"|"right"|"middle"|""
        Type   string `json:"type"`   // "move"|"down"|"up"|"scroll"
        DeltaY int    `json:"delta_y,omitempty"`
    }
    _ = json.Unmarshal(msg.Payload, &p)
    injectMouse(p)
}
```

#### Platform implementations

| Platform | Library/Syscall |
|----------|--------------------|
| Linux (X11) | `XTest` via cgo: `XTestFakeKeyEvent`, `XTestFakeMotionEvent` |
| Linux (Wayland) | `ydotool` (external process) or `uinput` device |
| Windows | `SendInput` (Win32 API) via `windows-sys` cgo |
| macOS | `CGEventPost` (Carbon) via cgo |

Files to create:
- `betterdesk-agent/agent/input.go` — dispatcher + high-level API
- `betterdesk-agent/agent/input_linux.go` — X11 + Wayland
- `betterdesk-agent/agent/input_windows.go` — SendInput
- `betterdesk-agent/agent/input_darwin.go` — CGEventPost

---

### Phase 59 — H.264 Encoding (weeks 4-5)

**Goal:** instead of JPEG (large sizes, low framerate), the Go agent encodes H.264.

#### Encoder options

| Option | Pro | Con |
|-------|-----|-----|
| `x264` via CGo | best quality/bitrate | requires CGo + license |
| `ffmpeg -encode_cmd` | zero CGo, simple | fork latency |
| `openh264` via CGo | open source, low overhead | worse quality |
| VP8 (`libvpx`) | WebRTC standard | higher overhead |

**Recommendation for the MVP:** a JPEG stream with a higher FPS (15-20 fps instead of 1) via
Phase 57. H.264 as a Phase 59+ option once JPEG is stable.

**Frame protocol:**
```json
{
  "type": "desktop_frame",
  "payload": {
    "session_id": "uuid",
    "format": "h264",
    "data": "base64_nalu",
    "keyframe": true,
    "width": 1920,
    "height": 1080,
    "timestamp": 1714000000000
  }
}
```

---

### Phase 60 — Audio Streaming (weeks 5-6)

Go agent:
- Capture: `beep` / `PortAudio` via CGo or `ffmpeg -f alsa/dshow`
- Encode: Opus via `libopus` CGo or an external process
- Message: `audio_frame` with the payload `{codec, data, timestamp}`

---

### Phase 61 — E2E NaCl + Consent Protocol + TLS Pinning (week 6+)

- **E2E NaCl**: `golang.org/x/crypto/nacl/box` — the Go agent generates an X25519 keypair,
  exchanged via CDAP `key_exchange`, the server sees only ciphertext
- **Consent**: Go agent → stdout JSON → Tauri event → SolidJS dialog → stdin ACK
- **TLS pinning**: `tls.Config.VerifyPeerCertificate` in the Go agent + the fingerprint from
  `registration.rs` stored in the keyring

---

## 4. Sidecar installation (current procedure without bundling)

Until Phase 56 (bundling), users must install `betterdesk-agent` manually
or via the ALL-IN-ONE scripts.

### Option A — ALL-IN-ONE script

```bash
# Linux: the script installs betterdesk-agent to /opt/betterdesk/
sudo ./betterdesk.sh

# After installation the Tauri agent finds the binary in PATH or /opt/betterdesk/
```

### Option B — Manual installation

```bash
# Download the binary (GitHub Releases)
wget https://github.com/UNITRONIX/BetterDesk/releases/latest/betterdesk-agent-linux-amd64
chmod +x betterdesk-agent-linux-amd64
sudo mv betterdesk-agent-linux-amd64 /usr/local/bin/betterdesk-agent

# Set the API key in the Tauri agent Settings
# Click "Restart CDAP agent" in the tray menu
```

### Option C — Environment variable (dev)

```bash
BETTERDESK_AGENT_BIN=/path/to/betterdesk-agent ./BetterDesk\ Agent
```

---

## 5. Testing

### Smoke test (after Phase 55)

```bash
# 1. Run the agent in debug mode
RUST_LOG=debug ./betterdesk-agent-client --console

# 2. Check whether the sidecar started (if betterdesk-agent is in PATH)
# Expected in the logs:
# [sidecar] Using binary: /usr/local/bin/betterdesk-agent
# [sidecar] Spawned betterdesk-agent (pid=XXXX)

# 3. Check the status via IPC
# In DevTools:
await window.__TAURI__.core.invoke("get_sidecar_status")
# Expected: { running: true, pid: XXXX, restart_count: 0, state: "running", ... }
```

### Crash recovery test

```bash
# Kill the sidecar manually
kill -9 $(pidof betterdesk-agent)

# After 5s Tauri should restart the sidecar
# Log: [sidecar] Process exited: ... Restarting in 5s (attempt #1)
```

### Tray test

1. Right-click the tray icon
2. Select "Restart CDAP agent"  
3. Check the log: `[tray] Sidecar restarted`

---

## 6. Design decisions

| Decision | Rationale |
|---------|-------------|
| Go sidecar instead of Rust | The Go agent has 3K LOC of working code. A rewrite in Rust = 4-6 weeks. A sidecar = 1-2 days. |
| `skipTaskbar: true` | The agent is meant to run quietly — the user only sees the tray icon |
| `visible: false` by default | The window appears only on demand (tray click, help request, first registration) |
| Stdout/stdin IPC for consent | There is no point adding a separate WS server between Tauri and Go — stdout is sufficient |
| Exponential backoff (max 5min) | Prevents a `thundering herd` during a mass server outage |
| `find_binary()` 4-step search | Works without bundling (dev), with bundling (prod), and with a system installation |
| `require_consent` per capability | User privacy — not every device needs full remote |

---

## 7. Dependencies — new (required for Phase 57-60)

### betterdesk-agent (Go sidecar)

```
# Phase 57 — screen capture
# Linux (X11): cgo + Xlib (no external deps)
# Linux (Wayland): execute ydotool or /dev/uinput (kernel module)
# Windows: Windows GDI API (builtin in Go via windows-sys/syscall)
# macOS: CGo + Quartz (builtin)

# Phase 58 — input injection
# Linux X11: CGo + XTest (libXtst-dev)
# Windows: windows-sys (already in Cargo.lock for Tauri, for Go: syscall)
# macOS: CGo + CGEvent

# Phase 59 — H.264
go get github.com/gen2brain/x264-go   # wrapper x264 via CGo
# ALT: ffmpeg subprocess (simpler, no CGo)

# Phase 60 — Audio
go get github.com/gordonklaus/portaudio  # PortAudio CGo
go get github.com/hraban/opus          # Opus CGo
```

### betterdesk-agent-client (Tauri Rust) — Phase 56

```toml
# build.rs — copying the Go binary
# No new deps in Cargo.toml required for sidecar.rs
# (uses std::process::Command + tokio + libc — already present)
```

---

*Last updated: 2026-04-21 by GitHub Copilot (Phase 55: Sidecar Foundation — sidecar.rs, config.rs capabilities, commands.rs IPC, lib.rs auto-start + tray restart).*
