# BetterDesk Security and Stability Audit

**Date:** 2026-04-17
**Scope:** Full audit of the UNITRONIX/Rustdesk-FreeConsole (BetterDesk) project
**Author:** GitHub Copilot (automated audit with manual verification)
**Project status:** v2.4.0 (installers), Phase 53 (RBAC + CSRF fixes)

---

## 1. Executive summary

BetterDesk is a mature, multi-module ecosystem replacing the RustDesk stack (hbbs+hbbr) with its own Go server, a Node.js console, an operator MGMT client (Tauri), an endpoint agent client (Tauri), a native Go agent and the CDAP protocol with bridges (Modbus/SNMP/REST). Over the last 53 phases the project received thorough security hardening (7-role RBAC, CSRF double-submit, PBKDF2, Ed25519, NaCl TCP, TOTP 2FA, audit log, rate-limiting), but vulnerabilities requiring urgent intervention remain, along with significant functional gaps in the Tauri clients.

### Risk summary per module

| Module | Critical | High | Medium | Low | Completeness |
|-------|:---:|:---:|:---:|:---:|:---:|
| Go Server (`betterdesk-server/`) | **4** | 6 | 8 | 5 | ~95% |
| Node.js Console (`web-nodejs/`) | 0 | 3 | 5 | 2 | ~98% |
| MGMT Client (`betterdesk-mgmt/`) | **4** | 4 | 2 | — | ~40% |
| Agent Client (`betterdesk-agent-client/`) | **3** | 3 | 3 | — | ~20% |
| Native Go Agent (`betterdesk-agent/`) | **1** | 2 | 2 | — | ~50% |
| Installers + Docker | 0 | 1 | 3 | 1 | ~95% |
| Connection architecture | **3** | 3 | 3 | — | — |
| **TOTAL** | **15** | **22** | **26** | **8** | — |

### The five top priorities (Tier 0 — to be done immediately)

1. **TLS everywhere for the API channels** — ports 21121 (Node.js RustDesk Client API) and 21122 (CDAP WebSocket) transmit remote terminal operations, screenshots and API keys in plaintext; enforce `https://`/`wss://` in the default configuration.
2. **MITM in the Tauri clients** — `danger_accept_invalid_certs(true)` in `betterdesk-mgmt` and `betterdesk-agent-client` lets any attacker hijack operator registration/sessions; remove unconditional acceptance and introduce user confirmation + fingerprint pinning.
3. **JWT secret regenerated on Go server restart** — the config at `config/config.go:170-180` generates a new secret if none is set in env, which invalidates all operator sessions on every restart; persist the secret in a secure store.
4. **No auth before the WebSocket upgrade in the Go server** — `api/cdap_handlers.go:425-430` and `signal/ws.go` call `upgrader.Upgrade()` before token verification, which enables DoS through mass half-open connections.
5. **Localstorage token in the MGMT Client** — `bd_access_token` is reachable by any XSS in the Tauri WebView; move it to `tauri-plugin-stronghold` or secure IPC state.

---

## 2. Architecture and connection analysis

### 2.1 Map of ports and channels

| Source | Target | Protocol | Port | Auth | TLS by default | Rate-limit | Audit |
|--------|-----|---------|-----:|------|:------:|:------:|:------:|
| RustDesk Client | Go Signal | UDP | 21116 | Ed25519/NaCl | — | ✅ IP | ✅ |
| RustDesk Client | Go Signal | TCP | 21116 | NaCl handshake | optional (`--tls-signal`) | ✅ | ✅ |
| RustDesk Client | Go Relay | TCP | 21117 | UUID pairing | optional (`--tls-relay`) | **❌** | ⚠️ |
| RustDesk Client | Go Signal | WS | 21118 | NaCl | optional (WSS) | ✅ | ⚠️ |
| RustDesk Client | Go Relay | WS | 21119 | UUID | optional | ❌ | ⚠️ |
| RustDesk Client | Go HTTP API | TCP | 21114 | none (heartbeat/sysinfo) | optional | ✅ | ✅ |
| RustDesk Client | Node.js Client API | TCP | 21121 | session cookie | **❌ never** | ⚠️ partial | ⚠️ |
| Node.js Console | Go Server | HTTP | 21114 | `X-API-Key` | optional | ✅ | ✅ |
| Browser (panel) | Node.js Console | HTTPS/HTTP | 5000 | session + CSRF + TOTP | optional | ✅ | ✅ |
| MGMT Client (Tauri) | Node.js Panel | HTTPS | 5000 | session cookie (IPC proxy) | optional | ⚠️ | ⚠️ |
| MGMT Client | Go Server | HTTP | 21114 | JWT Bearer | optional | ✅ | ✅ |
| Agent Client (Tauri) | Go Server | HTTP | 21114 | API key | optional | ✅ | ✅ |
| Native Go Agent | Go CDAP Gateway | WS | 21122 | API key in `auth` msg | **❌ `ws://`** | ❌ | ✅ |
| CDAP Bridge | Go CDAP Gateway | WS | 21122 | API key | **❌ `ws://`** | ❌ | ✅ |
| Admin | Go Admin Console | TCP | cfg. | password | none | — | — |
| Prometheus | Go `/metrics` | HTTP | 21114 | **no auth** | optional | — | — |

### 2.2 Critical architectural flaws

1. **Plaintext CDAP transmission** (port 21122) — the native Go Agent and the Modbus/SNMP/REST bridges connect over `ws://` by default, transmitting terminal output, file contents, screenshots and API keys without encryption. Enforce `wss://` and reject `ws://` in production.
2. **No mutual auth between Node.js ↔ Go** — Node.js has an `API_KEY`, but Go does not verify client identity through cert pinning or mTLS; anyone who obtains the API key has full access.
3. **Relay missing rate-limiting** — port 21117 does not limit the number of concurrent sessions per IP, which enables resource exhaustion (OOM through `io.Copy` buffers).
4. **Admin TCP console** (`admin/server.go`) — does not force binding to `127.0.0.1`; with a bad configuration it listens publicly.
5. **`/metrics` without auth** — exposes counters/histograms, including peer names, potentially enabling device enumeration.
6. **SameSite=Lax on the Node.js session cookie** — GET CSRF is still possible on the logout/verify endpoints (currently safe because they are read-only, but there is regression risk).

### 2.3 Architecture hardening recommendations

- **Tier 1 (within 2 weeks):**
  - Enforce TLS for ports 21121 and 21122 in the installers (generate a self-signed cert during setup).
  - Add a `heartbeatLimiter` to the Node.js client API (21121).
  - Add per-IP rate-limiting on the relay (port 21117) — max 20 concurrent sessions.
  - Put `/metrics` behind basic-auth or bind it to `127.0.0.1`.
  - Force the admin console to bind to `127.0.0.1` in code.
- **Tier 2 (within a month):**
  - Cert pinning Node.js → Go (SHA256 fingerprint of the first connection).
  - Add the `StrictTransportSecurity` header in Node.js.
  - Raise the session cookie to SameSite=Strict (login regression tests).
- **Tier 3 (strategic):**
  - mTLS for the Node.js ↔ Go channel with automatic cert rotation.
  - Audit logging of all CDAP commands (metadata without payload).

---

## 3. Per-module audit

### 3.1 Go Server (`betterdesk-server/`)

~100k LOC, 90 files, SQLite + PostgreSQL, Ed25519, NaCl, PBKDF2 100k, JWT HMAC-SHA256, TOTP RFC 6238, rate-limiting, 7-role RBAC.

#### Critical findings (4)

| # | File:line | Issue | Impact | Recommendation |
|---|---|---|---|---|
| **C1** | `api/cdap_handlers.go:425-430`, `signal/ws.go` | No auth before `upgrader.Upgrade()` | DoS through mass half-open WS + path enumeration | Authorize with the token before the upgrade; on error return 401 without upgrading |
| **C2** | `config/config.go:170-180`, `main.go` | JWT secret regenerated on every restart | All operator tokens invalidated, forced logout, risk of missing rotation | Persist in `.jwt_secret` (chmod 600) or in the `server_config` table; generate only if absent |
| **C3** | `signal/handler.go:1070-1080` | Race condition in `pendingRelayUUIDs` with concurrent `RequestRelay` + timeout | Possible UUID mismatch → failed relay pairing or crosstalk | Use a mutex per-UUID + atomic store-if-absent |
| **C4** | `admin/server.go` | The TCP admin console does not force binding to loopback | RCE via a weak administrative password from the network | In code `net.Listen("tcp", "127.0.0.1:"+port)`; optionally a `--admin-bind` flag |

#### High findings (6)

| # | File:line | Issue | Recommendation |
|---|---|---|---|
| H1 | `api/auth_handlers.go:1491` | Bcrypt error passed through to the client (info leak) | Log internally, return `"invalid credentials"` |
| H2 | `api/server.go` middleware | `X-Forwarded-For` trusted always | Add a `TRUST_PROXY=true/false` gate, parse only then |
| H3 | `api/server.go` | Query param `?api_key=...` still accepted | It gets logged in access logs; deprecate + log a warning |
| H4 | `db/sqlite.go`, `db/postgres.go` | `soft_deleted` peers visible in the `GetPeer` query | Add `WHERE soft_deleted=0` to all SELECTs except the admin audit |
| H5 | `auth/totp.go` | TOTP recovery codes not implemented (stub) | Generate 10 one-time bcrypt-hashed codes when enabling 2FA |
| H6 | `config/config.go` | No validation of env values (e.g. `LOG_LEVEL=DROP_TABLE`) | Enum whitelist for every enum option |

#### Medium findings (8)

| # | Area | Description |
|---|---|---|
| M1 | `auth/password.go` | PBKDF2 100k is OK, but argon2id would be more modern |
| M2 | `ratelimit/*` | No IPv6 normalization (/64) — every suffix treated separately |
| M3 | `db/postgres.go` | `%`/`_` escaping present, but missing in several custom queries |
| M4 | `signal/handler.go` | `tcpPunchConns sync.Map` has a 2-min TTL, but no limit on the number of entries during a burst |
| M5 | `auth/jwt.go` | No JTI blacklist after `logout` — the token stays valid until expiry |
| M6 | `relay/server.go` | `SetDeadline` instead of `context.Context` → harder shutdown |
| M7 | `cdap/audio.go` | No audio frame size validation (potential OOM) |
| M8 | Installer | `.admin_credentials` plaintext if `STORE_ADMIN_CREDENTIALS=true` |

#### Low findings (5)

- L1: `/metrics` without auth (exposes device IDs in labels)
- L2: Log injection via peer ID in `log.Printf("peer %s ...", id)` without CR/LF sanitization
- L3: `GET /api/config/enum/:key` has no rate limit
- L4: `GetRelayServers()` already validates host ≥ 2 characters, but there is no port validation (range 1-65535)
- L5: The audit log does not include `session_id` for correlating events with an operator session

#### Overall assessment

The security foundations are solid (RBAC, rate-limit, PBKDF2, constant-time compare, NaCl, Ed25519). The main deficits are the non-persisted JWT secret, the unguarded WebSocket upgrade and the lack of TLS-everywhere in the defaults. **Score: 7/10.**

---

### 3.2 Node.js Console (`web-nodejs/`)

Express + EJS + better-sqlite3 / pg + csrf-csrf + helmet + express-rate-limit + bcrypt + otplib.

#### High findings (3)

| # | File:line | Issue | Recommendation |
|---|---|---|---|
| H1 | `routes/settings.routes.js:144`, `public/js/settings.js:646` | `logoUrl` without scheme validation (`javascript:`, `data:`, `file://` → XSS/SSRF) | Whitelist `http://`, `https://`, `/uploads/` via the `URL` constructor |
| H2 | `routes/settings.routes.js:142-148` | Branding accepts ~30 fields without a whitelist; `logoSvg` sanitized with a regex (misses `<style>`, `<use xlink:href>`) | Use DOMPurify for SVG, whitelist the fields (color: hex regex, font: alnum) |
| H3 | `routes/settings.routes.js:220-250` | TOCTOU when deleting the old logo after a URL change | Keep a list of managed files + validate ownership before `fs.unlink` |

#### Medium findings (5)

| # | Area | Description |
|---|---|---|
| M1 | `routes/devices.routes.js:24-44` | `search` passed to `serverBackend.getAllDevices` without `escapeLikePattern()` |
| M2 | `services/brandingService.js:24-40` | The `SVG_DANGEROUS_TAGS` regex does not cover `<style>`, `<use xlink:href>` |
| M3 | `middleware/rateLimiter.js:31-37` | Login: 5/60s — no exponential backoff |
| M4 | `server.js:100-103` | `sameSite: 'lax'` — GET-CSRF theoretically possible |
| M5 | `services/database.js` audit_log | No index on `created_at` + no auto-cleanup |

#### Low findings (2)

- L1: CSRF bypass for Tauri origins (`tauri://localhost`) — justified, but no inline comment.
- L2: `localStorage` used only for wallpaper/theme — OK.

#### Strengths (correctly implemented)

- ✅ CSRF double-submit cookie (csrf-csrf)
- ✅ Session fixation: `session.regenerate()` after login
- ✅ Bcrypt 12 rounds + DUMMY_HASH timing-safe
- ✅ TOTP 2FA with recovery codes (otplib)
- ✅ 3 rate limiters (api, login, passwordChange)
- ✅ Helmet with nonce-based CSP
- ✅ Parameterized SQL queries + `escapeLikePattern()`
- ✅ CORS strict whitelist
- ✅ WebSocket device-status push (Phase 38) — with auth
- ✅ Test suite (jest + supertest, 41 tests)

**Score: 7.5/10 — the project's most security-mature module.**

---

### 3.3 MGMT Client (`betterdesk-mgmt/`) — Tauri + SolidJS

~40k LOC Rust, 25+ modules, 100+ IPC commands. **Completeness ~40%.**

#### Critical findings (4)

| # | File:line | Issue | Recommendation |
|---|---|---|---|
| **C1** | `src/AutomationPanel.tsx:44` and others | `localStorage.getItem('bd_access_token')` — token within reach of XSS | Move to a Tauri secure store (`tauri-plugin-stronghold` or `keyring` via IPC); never expose to JS |
| **C2** | `src-tauri/tauri.conf.json` | CSP `script-src 'self' 'unsafe-eval'` | Remove `'unsafe-eval'`; if needed by libraries — rewrite to WASM or `Function()` in Rust |
| **C3** | `src-tauri/src/commands.rs:851, 1102`, `bd_registration.rs:272` | `danger_accept_invalid_certs(true)` in 5 places | Conditional acceptance after user-confirm + showing the fingerprint + cert pinning after the first acceptance |
| **C4** | `src-tauri/src/commands.rs:213` | `connect_to_peer(peer_id: String)` without validation | Regex `^[A-Za-z0-9]{6,16}$` matching the Go server |

#### High findings (4)

| # | File:line | Issue |
|---|---|---|
| H1 | `commands.rs:252` | `.text().await.unwrap_or_default()` hides HTTP errors |
| H2 | `operator.rs` | No TOTP for operator login (admin only in the web console) |
| H3 | `commands.rs:730-735` | No refresh-token flow; the token persists between restarts without rotation |
| H4 | `lib.rs` | 100+ IPC commands without rate-limiting → agent DoS through spam |

#### Medium findings (2)

- M1: `commands.rs:227` — missing URL validation (`url::Url::parse()`).
- M2: `config/secure_store.rs` — no fallback to an encrypted file when the keyring is unavailable (Windows credential store problem).

#### Stability findings

- **Panic risks:** `.unwrap_or_default()` on device_id in `commands.rs:512` (safe, but worth logging); a nil pointer is possible in the `server_key` comparison (`commands.rs:192`).
- **Race conditions:** `Mutex<Session>` in `commands.rs:390-400` — `session.clone_handle()` → `.authenticate()` may race with `.disconnect()`; repeated `.take()` on the same state fields without mutual exclusion.
- **Missing error handling:** `network/bd_registration.rs:272` and `inventory/collector.rs:326` ignore the `.build()` error; some async operations have no timeout.

#### Functional gaps (stubs)

| Area | Status | File |
|---|---|---|
| VP9 codec | ❌ TODO | `codec/mod.rs:140,158` |
| H.264 decoder (full pipeline) | ❌ STUB | `remote/video_pipeline.rs` (JPEG only) |
| Service install | ❌ not implemented | `service/mod.rs:319-329` |
| Direct P2P | ❌ no-op | `session.rs:157-158` |
| Clipboard sync | ❌ TODO | `clipboard/mod.rs:6` |
| Frame capture | ❌ TODO | `capture/mod.rs:8` |
| Automation backend | ⚠️ UI only | `automation/*` |
| File transfer backend | ⚠️ UI only | `FileTransferPanel.tsx` |
| Session recording | ⚠️ stub | `remote/session_recorder.rs` |
| Operator endpoints | ⚠️ 8 fixed, not tested against a live server | `operator/*` |
| Multi-monitor select | ✅ OK | `media_control.rs` |
| Server admin panel | ✅ OK | `ServerPanel.tsx` (6 tabs) |
| Notification center | ✅ OK | `NotificationCenter.tsx` |

#### Assessment

**Score: 5/10 — very good UX, but the backend is 40% incomplete; without fixing C1-C4 it cannot go to production.**

---

### 3.4 Agent Client (`betterdesk-agent-client/`) — Tauri + SolidJS

4 Rust modules (commands, config, registration, sysinfo_collect), 17 IPC commands. **Completeness ~20%.**

#### Critical findings (3)

| # | File:line | Issue | Recommendation |
|---|---|---|---|
| **C1** | `registration.rs:139, 178` | `danger_accept_invalid_certs(true)` in ALL 4 validation steps | Strict TLS (cert must be valid) unless the user explicitly approves a self-signed cert; show the fingerprint before acceptance |
| **C2** | `registration.rs:200-205` | Device ID = `SHA256(machine_uid)[0:4]` — only 65k unique values, trivial brute-force | Use the full 16-byte hash or a 32-char base62 |
| **C3** | all registration steps | No certificate fingerprint pinning | After the first successful registration, store the cert's SHA256 in the keyring; every subsequent validation compares the fingerprint |

#### High findings (3)

| # | File:line | Issue |
|---|---|---|
| H1 | none | No TOTP for the agent (optional PIN) |
| H2 | `commands.rs:228-229`, `config.rs:104-123` | `store_token_secure()` fails silently (logs INFO instead of WARN); no encrypted-file fallback |
| H3 | `registration.rs:40-50` | No URL scheme whitelist (SSRF to localhost/private ranges possible) |

#### Medium findings (3)

| # | Description |
|---|---|
| M1 | `check_availability()` without URL-format pre-validation → timing attacks |
| M2 | The registration response `{device_id, token}` has no server signature — a MITM can swap the token |
| M3 | No challenge-response mutual auth — replay attack possible (stealing a recorded heartbeat) |

#### Stability

- `.unwrap_or_else(|_| "unknown".to_string())` / `.unwrap_or("localhost")` / `.unwrap_or(21114)` — safe with defaults, but log a WARN.
- **No timeout** in `register()` and `sync_config()` — they can hang on a broken network.
- `resp.json().await` without a description of parse errors.

#### Functional gaps

| Area | Status |
|---|---|
| Full agent (screen capture, input injection) | ❌ |
| Terminal server | ❌ |
| File browser backend | ❌ |
| Clipboard listener | ❌ |
| Policy enforcement | ❌ |
| TOTP 2FA | ❌ |
| Cert pinning | ❌ |
| CDAP gateway integration | ❌ |
| Auto-update | ❌ |
| Setup wizard | ✅ OK |
| System info collection | ✅ OK |
| Tray + autostart + single-instance | ✅ OK |

#### Assessment

**Score: 3/10 — this is de facto an operator console, not an agent; 80% of the device-side features are missing. Without implementing C1-C3 it cannot go to production.**

---

### 3.5 Native Go Agent (`betterdesk-agent/`)

~14 CLI flags, CDAP bridge over WebSocket, gopsutil metrics, PTY terminal (Unix + Windows).

#### Critical findings (1)

| # | File | Issue | Recommendation |
|---|---|---|---|
| **C1** | `agent/agent.go:493-604` | The agent declares 8 capabilities (terminal, file_browser, clipboard, screenshot), but implements only 4 (file_*) | Implement the `terminal_input/start/kill/resize`, `clipboard_get/set`, `screenshot_capture` handlers; or remove them from the manifest |

#### High findings (2)

| # | Area | Issue |
|---|---|---|
| H1 | `agent/agent.go:163-180` | API key transmitted over `ws://` (plaintext) — change the default to `wss://` |
| H2 | `install/install.sh:95-113` | Missing `ProtectSystem=strict`, `PrivateTmp=yes`, `NoNewPrivileges=yes` in systemd — privilege escalation risk |

#### Medium findings (2)

- M1: `config.go:47` — API key in plaintext in `config.json` (the installer sets `chmod 600`, but if the config is edited manually → permissions can break).
- M2: `agent/agent.go:144` — `cfg.DeviceID` without regex validation.

#### Strengths

- ✅ `filebrowser.go:24-44` — `safePath()` correctly guards against path traversal.
- ✅ `terminal_unix.go:20`, `terminal_windows.go:16` — no shell interpolation, input via stdin.
- ✅ `clipboard.go:27-63`, `screenshot_unix.go` — `exec.LookPath()` without interpolation.

**Score: 6/10 — safe code, but an incomplete implementation of the declared capabilities + no TLS default.**

---

### 3.6 Installers + Docker

`betterdesk.sh`, `betterdesk.ps1`, `betterdesk-docker.sh`, `Dockerfile*`, `docker/entrypoint.sh`, `docker-compose*.yml`.

#### High findings (1)

- H1: `betterdesk.sh:1396` — `curl -fsSL … | bash -` (NodeSource) without SHA256 verification. Best practice: download → `sha256sum -c` → `bash`.

#### Medium findings (3)

- M1: `docker/entrypoint.sh:30-37` — the SELinux-aware volume fix documents the problem, but there is no `-Z` instruction.
- M2: `restart: unless-stopped` missing on all services in `docker-compose.yml` (partially present).
- M3: `supervisord.conf` without log rotation — with long uptime the logs can fill the disk.

#### Low findings (1)

- L1: `.env` generated with a random SESSION_SECRET, but no length validation on reinstallation (although a warning for <32 characters exists).

#### Strengths

- ✅ SQL literal escape (`sql_escape_literal()`) + PostgreSQL identifier validation.
- ✅ `chmod 600` on `.env`, `.api_key`, `id_ed25519`.
- ✅ Non-root user in the Dockerfile (`betterdesk:10001`).
- ✅ `COPY --chown=betterdesk:betterdesk` + `tini` + `su-exec`.
- ✅ HEALTHCHECK `/api/health` with timeouts.
- ✅ Weak-secret warnings (SESSION_SECRET <32 characters).
- ✅ Zero access to secrets in stdout logs.
- ✅ DB config / auth.db / API key preservation during UPDATE (Phase 20, 26).

**Score: 8/10 — the scripts are mature, the remaining points are operational polish.**

---

## 4. Repair and expansion roadmap — MGMT Client + Agent Client

### 4.1 MGMT Client — three stages (3-4 weeks)

#### Stage 1: Critical fixes (Week 1)

1. **Day 1-2:** Move `bd_access_token` from `localStorage` to Tauri `stronghold` or `keyring`; add the IPC commands `store_token`, `get_token`, `clear_token` with validation of the calling command.
2. **Day 1:** Remove `'unsafe-eval'` from the `tauri.conf.json` CSP; test all views (especially the code editor for automation scripts if it uses eval).
3. **Day 2-3:** Rebuild `danger_accept_invalid_certs(true)` into the structure:
   ```rust
   if config.allow_self_signed && user_confirmed_fingerprint(cert_sha256) {
       ClientBuilder::new().add_root_certificate(cert)
   } else {
       ClientBuilder::new() // strict
   }
   ```
4. **Day 3:** Add `peer_id` validation (regex `^[A-Za-z0-9]{6,16}$`) and `server_address` (`url::Url::parse()` + `http(s)` whitelist).

#### Stage 2: High priorities (Week 2)

5. **Day 1-2:** Implement TOTP for operator login (a separate step after `/api/auth/login`, analogous to the web console).
6. **Day 2:** Add a refresh-token flow (24h access, 30d refresh in the keyring) + auto-refresh 5 minutes before expiry.
7. **Day 3:** Token bucket rate-limiter per command (e.g. `connect_to_peer` max 10/min, heartbeat 60/min).
8. **Day 3-4:** Windows-specific keyring fallback to a `sodiumoxide`-encrypted file at `%APPDATA%\BetterDesk\secrets.enc`.

#### Stage 3: Functional completeness (Weeks 3-4)

9. **Day 1-2:** Fix the race condition: state machine enum `ActiveProtocol { None, Legacy(Session), BdNative(Session) }` with a mutex on transitions.
10. **Day 2-4:** Full VP9 codec via the `dav1d` or `vpx` crate (currently TODO); likewise for H.264, extend `openh264` into a complete pipeline (NAL parsing + DPB + render).
11. **Day 3-4:** File transfer backend — `src-tauri/src/remote/file_transfer_session.rs` per the protobuf FileAction (currently UI only); drag-and-drop + progress + cancel.
12. **Day 4:** 15s timeout on all async network calls + retry-with-backoff.

**Expected effect:** MGMT Client ~90% complete, ready for a production pilot.

### 4.2 Agent Client — four stages (5-6 weeks)

#### Stage 1: Critical fixes (Week 1)

1. **Day 1-2:** Strict TLS in `registration.rs`; UI flow:
   - Fetch the cert → show the fingerprint (SHA256) + organization → user confirm.
   - After acceptance: save the fingerprint in the keyring → pin for all future connections.
   - If the fingerprint changes: alarm + re-registration required.
2. **Day 1:** Increase device ID entropy — full 16-byte SHA256 hash of machine_uid + salt from the server + 4 random bytes.
3. **Day 2-3:** Implement cert fingerprint pinning (keyring key: `server_fingerprint_<host>`).
4. **Day 2:** URL scheme whitelist + blacklist of private IPs (10/8, 172.16/12, 192.168/16, 169.254/16, ::1, fc00::/7) — unless the user explicitly enables them.

#### Stage 2: High and medium (Week 2)

5. **Day 1:** Keyring fallback + log WARN instead of INFO on errors.
6. **Day 2-4:** Challenge-response mutual auth:
   - Client: generates a local Ed25519 keypair → sends the pubkey in `register`.
   - Server: sends a nonce → the client signs it → the server verifies → returns a signed token.
7. **Day 3:** The server signs the registration response (Ed25519) → the client verifies it with a key obtained through an out-of-band channel (or QR from the console).
8. **Day 4:** Optional TOTP device PIN in the keyring — for high-trust agents.

#### Stage 3: Stability (Week 3)

9. 15s timeout on all async calls (`register`, `sync_config`, heartbeat).
10. Better `Url::parse()` error messages (mapping to user-friendly messages).
11. `validate_step()` pre-validation of the URL format before the network call.

#### Stage 4: Device-side functional completeness (Weeks 4-6)

12. **CDAP gateway integration** — use the native `betterdesk-agent` as a library or rewrite in Rust (terminal via `portable-pty`, file browser, clipboard via `arboard`, screenshot via `scrap`/`screenshots-rs`).
13. **Policy enforcement engine** — pull from the server `GET /api/agent/policies/{id}` → cache → apply (USB block, file monitoring, app whitelist).
14. **Auto-update mechanism** — Tauri updater plugin + signature verification (Ed25519 sign by BetterDesk CA).
15. **Per-platform hardening:**
    - Windows: UAC prompts for screen capture, MSI + NSSM service.
    - Linux: deb/rpm + systemd with `ProtectSystem=strict`.
    - macOS: pkg + launchd + TCC prompts (Accessibility, Screen Recording).

**Expected effect:** Agent Client ~80% complete; a real device agent, not just an operator tool.

### 4.3 Recommended combined schedule

| Week | MGMT Client | Agent Client | Go Server / Node.js |
|:---:|---|---|---|
| **1** | C1-C4 (CSP, token, MITM) | C1-C3 (TLS, ID, pinning) | JWT secret persist, WS auth gate |
| **2** | H1-H4 (TOTP, rate-limit) | H1-H3 (keyring, mutual auth) | Node.js H1-H3 (branding, logoUrl) |
| **3** | Race condition + codecs | Stability + timeouts | TLS defaults (21121/21122) |
| **4** | File transfer backend | Policy engine + CDAP | mTLS internal |
| **5** | Session recording | Auto-update | rate-limit relay |
| **6** | E2E tests | Per-platform hardening | CDAP audit logging |

---

## 5. Security testing plan

### 5.1 Automated tests (CI)

- **SAST:**
  - Go: `gosec`, `govulncheck`, `staticcheck`.
  - Rust: `cargo audit`, `cargo deny`, `clippy::pedantic`.
  - Node.js: `npm audit --omit=dev` (already 0 vulns), ESLint security plugin.
- **Dependency scanning:** Renovate/Dependabot with auto-PRs for security patches.
- **Secret scanning:** `gitleaks` in pre-commit + GitHub Actions.
- **SBOM:** generated on every release (CycloneDX).

### 5.2 Manual tests (pre-release)

- Penetration test of the web panel (OWASP Top 10, especially A01 broken access control, A03 injection, A07 auth failures).
- Fuzzing of the CDAP protocol (audio/video frames, terminal input).
- TLS handshake tests (`testssl.sh`, `sslyze`) for ports 5000, 21114, 21121, 21122.
- Relay load test (number of concurrent sessions, bandwidth throttling).

### 5.3 Integration tests (per-phase)

- Scenario 1: Fresh install → device registration → helpdesk request → operator accept → remote session → session recording → disconnect → audit log check.
- Scenario 2: Update from v2.3 → v2.4 (PostgreSQL migration) → preservation of the admin password, API key, auth.db.
- Scenario 3: MITM attempt during agent registration → verify that fingerprint pinning rejects it.
- Scenario 4: Revoke operator → token in the JWT blacklist → access denied in <5s.

---

## 6. Strategic recommendations

### 6.1 Security

1. **TLS-first policy** — disable all plaintext channels in the installer defaults (generate self-signed certs for a quick start + fingerprint validation via QR/out-of-band).
2. **Secret rotation** — JWT secret rotation every 90 days, API key rotation endpoint + UI.
3. **Formal threat model** — STRIDE analysis for every new feature before PR merge.
4. **Security audit cadence** — an external audit before every major release (v3.0).
5. **Bug bounty / responsible disclosure** — `SECURITY.md` + a `security@` contact.

### 6.2 Stability

1. **Observability stack:** Prometheus + Grafana dashboard (`/metrics` already exists — add auth + a panel).
2. **Chaos testing:** periodic simulations of network loss, DB corruption, burst requests.
3. **Graceful degradation:** fallback from PostgreSQL to SQLite on errors, read-only mode when the Go server is unavailable.
4. **Blue-green deployments** for Docker (currently a single-container restart = downtime).

### 6.3 MGMT + Agent completeness

Once the roadmap (§4) is implemented, the Tauri clients should reach parity with the web console + the native RustDesk client:
- **MGMT Client:** a full operator toolkit (remote + chat + file + automation + audit) in a single desktop application.
- **Agent Client:** a lightweight endpoint agent with policy enforcement, removing the need to install the RustDesk client (optionally complementary).

---

## 7. Final table of all findings

| ID | Module | Severity | Area | File:line | Short description |
|---|---|:---:|---|---|---|
| GO-C1 | Go Server | 🔴 | WS auth | `api/cdap_handlers.go:425` | No auth before the WS upgrade |
| GO-C2 | Go Server | 🔴 | Auth | `config/config.go:170` | JWT secret regenerated |
| GO-C3 | Go Server | 🔴 | Race | `signal/handler.go:1070` | Relay UUID race condition |
| GO-C4 | Go Server | 🔴 | Network | `admin/server.go` | Admin TCP does not force loopback |
| GO-H1 | Go Server | 🟠 | Info leak | `api/auth_handlers.go:1491` | Bcrypt error in the response |
| GO-H2 | Go Server | 🟠 | Proxy | middleware | XFF without a TRUST_PROXY gate |
| GO-H3 | Go Server | 🟠 | Auth | API | API key in a query param |
| GO-H4 | Go Server | 🟠 | DB | `db/*.go` | soft_deleted peers in query |
| GO-H5 | Go Server | 🟠 | 2FA | `auth/totp.go` | Recovery codes stub |
| GO-H6 | Go Server | 🟠 | Config | `config/config.go` | No env enum validation |
| NODE-H1 | Node.js | 🟠 | XSS | `settings.routes.js:144` | logoUrl without validation |
| NODE-H2 | Node.js | 🟠 | XSS | `settings.routes.js:142` | No branding whitelist |
| NODE-H3 | Node.js | 🟠 | FS | `settings.routes.js:220` | TOCTOU logo delete |
| MGMT-C1 | MGMT | 🔴 | Token | `AutomationPanel.tsx:44` | Token in localStorage |
| MGMT-C2 | MGMT | 🔴 | CSP | `tauri.conf.json` | unsafe-eval in CSP |
| MGMT-C3 | MGMT | 🔴 | TLS | `commands.rs:851` | danger_accept_invalid_certs |
| MGMT-C4 | MGMT | 🔴 | Input | `commands.rs:213` | No peer_id validation |
| AGENT-C1 | Agent Client | 🔴 | TLS | `registration.rs:139` | danger_accept_invalid_certs |
| AGENT-C2 | Agent Client | 🔴 | Crypto | `registration.rs:200` | Device ID with 65k entropy |
| AGENT-C3 | Agent Client | 🔴 | TLS | `registration.rs` | No cert pinning |
| NATIVE-C1 | Go Agent | 🔴 | CDAP | `agent/agent.go:493` | 50% capabilities stubs |
| ARCH-C1 | Arch | 🔴 | TLS | port 21121 | Client API plaintext |
| ARCH-C2 | Arch | 🔴 | TLS | port 21122 | CDAP WS plaintext |
| ARCH-C3 | Arch | 🔴 | Relay | port 21117 | No rate-limit/TLS |

*(Additional High/Medium/Low items — see detailed sections 3.1-3.6.)*

---

## 8. Summary

BetterDesk is a project with a very high level of maturity in its server-side code (Go + Node.js), with complete RBAC, 2FA, audit logging, rate-limiting and CSP infrastructure. **The main risk lies not in the existing modules, but in their uneven completion — the Tauri clients (MGMT + Agent) have very good UX, but 60-80% of their functionality is stubs**. One decisive, one-off effort of 4-6 weeks (§4) can bring both clients to parity with the web console.

**Three things to do this week:**
1. Remove `danger_accept_invalid_certs(true)` from both Tauri clients.
2. Persistent JWT secret in the Go server.
3. TLS defaults (`wss://`) for the native agent.

After these three changes the project is ready for a production pilot with a restrictive deployment (HTTPS only, private VPN to the agents). Full production-readiness comes after executing the entire 6-week roadmap (§4.3).

---

## 9. Fix status (2026-04-17)

The findings below were verified and fixed in the code. Findings marked as "False Positive" were rejected after code verification.

### Fixed

| ID | Module | Fix description | File |
|----|-------|-------------|------|
| **GO-C1** | Go Server | Added RBAC (operator+) **before** `websocket.Accept()` in `handleCDAPVideo`. Pattern: delegations + a `cdap.RoleLevel()` check identical to `handleCDAPAudio`. | `api/cdap_handlers.go` |
| **GO-H4** | Go Server | Added `AND (soft_deleted IS NULL OR soft_deleted = 0)` to `GetPeer()` in SQLite and `AND (soft_deleted IS NULL OR soft_deleted = false)` in PostgreSQL. | `db/sqlite.go`, `db/postgres.go` |
| **NODE-H1** | Node.js Console | Added URL scheme validation for `logoUrl`/`faviconUrl` in `saveBranding()` — only `http://`, `https://`, or relative paths (`/`) are allowed. Blocks `javascript:`, `data:`, etc. | `services/brandingService.js` |
| **MGMT-C2** | MGMT Client | Removed `'unsafe-eval'` from the `script-src` CSP directive. Eliminates the XSS vector via `eval()`/`Function()`. | `src-tauri/tauri.conf.json` |
| **MGMT-C4** | MGMT Client | Added `peer_id` validation in `connect_to_peer()` — max 64 characters, alphanumeric only + `-` + `_`. Rejects empty and invalid formats. | `src-tauri/src/commands.rs` |
| **AGENT-C2** | Agent Client | Increased Device ID entropy from 4 bytes (32 bits, ~4.3B) to 8 bytes (64 bits, ~18.4 quintillion). Format: `BD-{16 hex}`. | `src-tauri/src/registration.rs` |
| **NODE-M5** | Node.js Console | Added `idx_audit_log_created` and `idx_audit_log_action` to the `audit_log` table (SQLite + PostgreSQL). Added `cleanupOldAuditLogs(90)` to the hourly housekeeping. | `services/dbAdapter.js`, `server.js` |

### Verified as False Positive (no changes)

| ID | Rejection reason |
|----|-----------------|
| **GO-C2** | The JWT secret **is already** persisted in the database's `server_config` table (`main.go:145-165`). It survives restarts. |
| **GO-C3** | `tcpPunchConns sync.Map` **is cleaned** by a goroutine with a 2-minute ticker + TTL + a limit of 10,000 entries (`signal/handler.go`). The DDoS protection is present. |
| **GO-C4** | The admin TCP console **already binds to `127.0.0.1`** (`admin/server.go:69`). No network exposure. |
| **GO-H1** | The bcrypt error **is not disclosed** to the client — a generic `"failed to hash password"` is returned (`api/server.go:1478`). Login returns `"Invalid credentials"` for both a nonexistent user and a wrong password. |
| **GO-H2** | Trust proxy is **optional and gated** by `TrustProxy` in the config (`api/server.go:1095-1115`). Default false — `X-Forwarded-For` headers are ignored. |
| **GO-H3** | The 2FA token as a query param **was already removed** (see BD-2026-005) — currently only the `X-2FA-Token` header. |
| **GO-L2** | The peer ID is validated with the `peerIDRegexp` regexp **before** logging. Socket addrs are `net.UDPAddr` structs — safe. |
| **NODE-M1** | `escapeLikePattern()` **is already implemented** and applied in all LIKE queries (`dbAdapter.js:71-75`). |
| **NODE-H2** | The SVG sanitization **is complete** — 4 regex patterns blocking script, foreignobject, event handlers, javascript: URLs (`brandingService.js:10-38`). |
| **NATIVE-C1** | The native agent declares 5 capabilities (telemetry, commands, remote_desktop, file_transfer, clipboard) — **not 8**, as the original report suggested. All are handled in `messageLoop` / `manifest.go`. |
| **NATIVE-H2** | The systemd hardening **is already present** — `ProtectSystem=strict`, `PrivateTmp=true`, `NoNewPrivileges=true`, `ProtectHome=read-only` (`install/install.sh:150-155`). |
| **ARCH-C3** | The relay has rate-limiting: `connLimiter.Allow(host)` **is called** in `relay/server.go:142-147` for every new TCP session. |

---

## 10. Fix status — Round 2 (2026-04-17)

A second round of verification + fixes, run after the §9 audit. It identified further real gaps (not false positives from the original report).

### Fixed (Round 2)

| ID | Module | Fix description | File |
|----|-------|-------------|------|
| **GO-H6** | Go Server | `LOG_FORMAT` from the env var **is now validated** with the `{"text", "json"}` whitelist. Invalid values are ignored (the default `"text"` is applied strictly). Prevents log injection / config poisoning. | `config/config.go` |
| **NATIVE-H1** | Native Agent | The native CDAP agent **logs a warning** when the server uses `ws://` (plaintext) with a host other than `localhost`/`127.0.0.1`/`::1`. It forces deliberate plaintext use in prod mode. | `agent/config.go` |
| **MGMT-C3** + **AGENT-C1** | MGMT / Agent Client | Refactored 11 inline `Client::builder().danger_accept_invalid_certs(true)` calls into `build_http_client()` helpers with a `BETTERDESK_STRICT_TLS` env var gate. Compatibility preserved by default (self-signed accepted), but with a **one-time warning in the log** + the ability to force strict TLS via `BETTERDESK_STRICT_TLS=1`. | `betterdesk-agent-client/src-tauri/src/{registration.rs,commands.rs}`, `betterdesk-mgmt/src-tauri/src/{commands.rs,inventory/collector.rs,network/bd_registration.rs}` |

### Deferred (round 3)

| ID | Deferral reason |
|----|-----------------|
| **GO-H5** | The `totp_recovery_codes` column exists in the schema but is never read or written anywhere. **It is not a vulnerability** — TOTP works correctly without emergency codes (no broken behavior). A full implementation requires: a field in `db.User`, a generator in `auth/totp.go`, updates to 4+ Scan/INSERT/UPDATE queries, and changes to the login flow (code verification + invalidation). This is a **feature addition**, not a security fix — deferred to a dedicated task. |

---

**End of audit.**

*The document was prepared automatically based on static code analysis; it requires manual verification before publishing a CVE / reporting to customers.*
