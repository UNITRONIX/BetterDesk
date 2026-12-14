# BetterDesk security audit for corporate production (2026-04-10)

**Scope:** the Go server (`betterdesk-server/`), the Node.js web console (`web-nodejs/`), the ALL-IN-ONE scripts, Docker images, dependencies, deployment configuration.

**Out of scope (on request):** `betterdesk-mgmt/`, `betterdesk-agent-client/`, `betterdesk-agent/` — desktop clients in the alpha phase.

**Methodology:** static code analysis, attack-surface mapping, OWASP Top 10 2021 verification, check of dependencies and default configuration.

**Overall verdict:** the project has a **good security baseline** (RBAC, CSRF, helmet/CSP, rate-limiting, audit log, HSTS, parameterized SQL queries, PBKDF2 in Go, bcrypt cost 12 in Node), but **it is not yet fit for direct Internet exposure in corporate production without the fixes from the "Critical" and "High" sections**. The most serious problems are the missing `Origin` validation on WebSockets (CSWSH), the CSRF bypass for "trusted" Tauri origins (spoofable), the automatic creation of a local user after a successful login against the Go server, and outdated / vulnerable Node dependencies.

---

## 1. Summary of findings

| Sev. | # | Component | Title |
|------|---|-----------|-------|
| 🔴 CRIT | C-01 | Node.js (`services/wsRelay.js`, `chatRelay.js`, `remoteRelay.js`, `bdRelay.js`, `cdapMediaProxy.js`, `cdapTerminalProxy.js`) | Missing `Origin` header validation on authenticated WebSockets → CSWSH |
| 🔴 CRIT | C-02 | Node.js (`server.js`) | CSRF is skipped when `Origin` matches the "trusted" Tauri list — `Origin` is controlled by non-browser clients |
| 🔴 CRIT | C-03 | Node.js (`web-nodejs/package.json`) | Outdated / vulnerable dependencies (`multer 1.x`, `express 4.18.2`, `protobufjs ^8.0.0` does not exist, no `npm audit` in CI) |
| 🟠 HIGH | H-01 | Node.js (`services/authService.js`) | Auto-creating a local account after successful auth on the Go server → privilege escalation upon Go compromise |
| 🟠 HIGH | H-02 | Node.js (`routes/bd-api.routes.js`) | `/api/bd/*` endpoints accept session-cookie authentication while CSRF is disabled for them → CSRF on operator operations |
| 🟠 HIGH | H-03 | Go (`api/auth_handlers.go::authMiddleware`) | `/api/branding`, `/api/devices/register`, `/api/devices/register/status`, `/ws/bd-mgmt/*` public without per-endpoint rate-limit |
| 🟠 HIGH | H-04 | Node.js (`config/config.js`) | The `RUSTDESK_API_DISABLE_TOTP=true` option disables 2FA on WAN port 21121 — no hard guardrails when enabled |
| 🟠 HIGH | H-05 | Go (`auth/password.go`) | Home-grown PBKDF2 implementation instead of `golang.org/x/crypto/pbkdf2`; 100,000 iterations is below the OWASP 2023 recommendation (600,000) |
| 🟡 MED  | M-01 | Go (`auth/jwt.go`) | Hand-rolled JWT — no validation of `nbf`, `aud`, `iss`; no JWT secret rotation |
| 🟡 MED  | M-02 | Node.js (`middleware/security.js`) | CSP has `'unsafe-inline'` for `scriptSrcAttr` and `'unsafe-eval'` for `/remote*` |
| 🟡 MED  | M-03 | Node.js (`middleware/rateLimiter.js`) | `apiLimiter.skip()` bypasses the limit for widgets based on `Referer` (client-controlled) |
| 🟡 MED  | M-04 | Scripts (`betterdesk.sh:4569`) | `eval "$cmd"` in the migration tool — potential shell injection with paths containing spaces / metacharacters |
| 🟡 MED  | M-05 | Scripts (`betterdesk.sh:1515, 3108`) | Admin passwords generated with `openssl rand -base64 12 \| tr -d '/+=' \| head -c 16` — effectively ~88 bits and sometimes <16 characters |
| 🟡 MED  | M-06 | Node.js (`routes/system.routes.js`) | `/api/logs/recent`, `/api/system/info`, `/api/database/stats`, `/api/docker/containers` require only `requireAuth` — information leaks to the `viewer` role |
| 🟡 MED  | M-07 | Go (`api/auth_handlers.go`) | `tryGoServerAuth`/PBKDF2 fallback accepts passwords up to 128 characters; no global per-user attempt limit (per-IP only) |
| 🟢 LOW | L-01 | Config (`server.js`) | `TRUST_PROXY=false` by default — behind a reverse proxy the rate-limit and audit log use the wrong IP |
| 🟢 LOW | L-02 | Docker (`docker/supervisord.conf`) | `user=root` for supervisord; OK for the parent process, but no `no-new-privileges` in docker-compose |
| 🟢 LOW | L-03 | Scripts | `curl ... \| bash -` when installing Node.js and Rust from NodeSource/rustup — no SHA checksum pinning |
| 🟢 LOW | L-04 | Go | Logging full URL paths with PII (peer ID, hostname) in `authMiddleware` |
| ℹ️ INFO | I-01 | Config | `HOST=127.0.0.1` by default (good); `API_HOST=127.0.0.1` for port 21121 — requires a reverse proxy with TLS for WAN exposure |
| ℹ️ INFO | I-02 | Go | No global WebSocket payload size limit on CDAP / mgmt |
| ℹ️ INFO | I-03 | Go | No rotation of `id_ed25519` (server keys are long-lived — document it) |
| ℹ️ INFO | I-04 | Missing | No `SECURITY.md` with a vulnerability reporting procedure |

**OWASP Top 10 2021 mapping:** A01 (C-02, H-02), A02 (H-05, M-05), A03 (M-04), A04 (H-01, H-04), A05 (M-02, L-02, L-03), A07 (M-07), A08 (C-03), A09 (M-06, L-04), A10 — no SSRF in the main paths.

---

## 2. Critical (fix before production)

### C-01 — Missing `Origin` validation on WebSockets (CSWSH)

**Files:** [web-nodejs/services/wsRelay.js](../../web-nodejs/services/wsRelay.js#L70), [web-nodejs/services/chatRelay.js](../../web-nodejs/services/chatRelay.js#L499), [web-nodejs/services/remoteRelay.js](../../web-nodejs/services/remoteRelay.js#L250), [web-nodejs/services/bdRelay.js](../../web-nodejs/services/bdRelay.js#L211)

**Description:** All `server.on('upgrade', ...)` handlers in the Node.js console verify the session (`req.session.userId`) but **do not check the `Origin` header**. SOP (Same-Origin Policy) does **not** protect WebSockets — a browser will let an attacker's page (`evil.example.com`) open `ws://panel.firma.pl/ws/remote`, sending the authenticated operator's session cookie.

**Consequences:** Cross-Site WebSocket Hijacking. The attacker takes over the operator's active session → they can perform remote-desktop operations, view the screen, send input, download chat data, download CDAP channels.

**Reproduction:**
1. The operator is logged into the panel, session active.
2. The operator visits `evil.example.com` (e.g. via phishing).
3. The page runs: `new WebSocket('wss://panel.firma.pl/ws/remote?device=BD-XXXX')`.
4. The browser attaches the `bd.sid` cookie → the upgrade succeeds → `req.session.userId` is set → the connection is accepted.

**Fix:** Check `request.headers.origin` in all `upgrade` handlers (allowlist). Example:

```js
const ALLOWED_WS_ORIGINS = (process.env.WS_ALLOWED_ORIGINS || '')
  .split(',').map(s => s.trim()).filter(Boolean);

server.on('upgrade', (request, socket, head) => {
  const origin = request.headers.origin || '';
  if (ALLOWED_WS_ORIGINS.length && !ALLOWED_WS_ORIGINS.includes(origin)) {
    socket.write('HTTP/1.1 403 Forbidden\r\n\r\n'); socket.destroy(); return;
  }
  // ... rest of the session validation
});
```

For connections from Tauri (clients without Origin) → require a Bearer token instead of a cookie.

---

### C-02 — CSRF skipped based on a spoofable `Origin`

**File:** [web-nodejs/server.js](../../web-nodejs/server.js)

**Description:** In the CSRF middleware, the `skipCsrf` logic exempts from the double-submit cookie every request whose `Origin` matches the list `http://localhost:1420`, `tauri://localhost`, `https://tauri.localhost`. The `Origin` header is **fully controlled** by non-browser HTTP clients (curl, Postman, an attacker's script). A browser will not set it for a cross-origin POST unless the attacker wants it to.

**Consequences:** CSRF bypass for all mutating endpoints if the attacker sends the request from any non-browser client. Less critical than classic CSRF (the attacker does not have the victim's session cookie from the outside), but **combined with C-01 or XSS** it enables a full attack chain.

**Fix:** Instead of an `Origin`-based exemption, exempt based on an `X-BetterDesk-Client: tauri` header set with a secret (an HMAC of the installation token). Or — preferred — require a CSRF token for all clients, including Tauri (Tauri can fetch it from `/api/auth/me`).

---

### C-03 — Outdated / vulnerable Node.js dependencies

**File:** [web-nodejs/package.json](../../web-nodejs/package.json)

| Package | Version | Problem |
|---------|---------|---------|
| `multer` | `^1.4.5-lts.1` | EOL since 2024-03; **multer 2.x** is the current stable. The 1.x version has unpatched CVEs (prototype pollution, denial of service). |
| `express` | `^4.18.2` | The current 4.x is 4.21.x; 4.18 carries CVEs in `path-to-regexp` (DoS), `cookie` (CVE-2024-47764). The `path-to-regexp: ^0.1.13` override partially mitigates. |
| `protobufjs` | `^8.0.0` | **There is no version 8.x**. The latest is 7.4.x. This causes either an install error or pulling an arbitrary version from npm. |
| `qrcode` | `^1.5.4` | Current; OK, but audit on every update. |
| `tweetnacl` | `^1.0.3` | Not updated since 2020; consider migrating to `@noble/curves`. |
| `axios` | `^1.7.7` | Current is `^1.9.x`, no known critical CVEs in 1.7.7, but better to bump. |
| `node-pty` | `^1.0.0` (opt) | OK |

**Fix:**
1. Bump `multer` to `^2.0.0`, `express` to `^4.21.2`, fix `protobufjs` to `^7.4.0`.
2. Run `npm audit --omit=dev` and fix all HIGH/CRITICAL.
3. Add to CI: `npm audit --omit=dev --audit-level=high` as a blocking step.
4. For `betterdesk-server/go.mod` run `govulncheck ./...` in CI.

---

## 3. High

### H-01 — Auto-create-local-user fallback in `tryGoServerAuth`

**File:** [web-nodejs/services/authService.js](../../web-nodejs/services/authService.js#L200)

**Description:** If the login against the local Node database fails, `authService` tries auth through the Go server (`/api/auth/login`). On success it **automatically creates a local account** with the role returned by Go. This means: compromise of the Go server = automatic creation of admin accounts in the Node panel.

**Fix:** Disable auto-create by default. Add a flag `BETTERDESK_AUTH_AUTOCREATE=false` as the default. Require explicit account provisioning by an admin before the first login.

### H-02 — CSRF disabled for `/api/bd/*` with session auth

**File:** [web-nodejs/routes/bd-api.routes.js](../../web-nodejs/routes/bd-api.routes.js#L134)

**Description:** `requireDeviceAuth` accepts **a Bearer token or a session cookie**. CSRF is skipped for this route (it assumes Bearer). The attacker's browser hits POST `/api/bd/operator/sessions` with the session cookie → the operation is executed.

**Fix:** For the `/api/bd/*` paths reject session-cookie auth — require Bearer only. Or enable CSRF for them when a session cookie is present.

### H-03 — Public Go endpoints without per-endpoint rate-limit

**File:** [betterdesk-server/api/auth_handlers.go](../../betterdesk-server/api/auth_handlers.go#L850)

**Public list:** `/api/health`, `/metrics`, `/api/auth/login`, `/api/auth/login/2fa`, `/api/server/pubkey`, `/api/server/stats`, `/api/login`, `/api/login-options`, `/api/logout`, `/api/heartbeat`, `/api/sysinfo`, `/api/sysinfo_ver`, `/api/branding`, `/api/org/login`, `/ws/bd-mgmt/*`, `/api/devices/register`, `/api/devices/register/status`.

Most have a rate-limit (loginLimiter, heartbeatLimiter), but `/metrics`, `/api/branding`, `/api/devices/register*`, `/ws/bd-mgmt/*` do not. `/metrics` in Prometheus can leak business metrics; `/ws/bd-mgmt/*` is an WS authenticated later in the handler, but the `upgrade` itself can be spammed.

**Fix:** Wrap every public endpoint in a local limiter (e.g. `enrollmentLimiter` for `/api/devices/register`). Restrict `/metrics` to an IP allowlist or require auth scoped to `metrics.view`.

### H-04 — `RUSTDESK_API_DISABLE_TOTP` as a 2FA bypass path

**File:** [web-nodejs/config/config.js](../../web-nodejs/config/config.js)

**Description:** Issue #104 introduced the flag `RUSTDESK_API_DISABLE_TOTP=true` which **disables TOTP only on port 21121 (RustDesk Client API, WAN-facing)**. The panel console (5000) still requires TOTP. The code comment warns about the risk, but an operator can set this unknowingly.

**Fix:** 
1. Require an additional flag `RUSTDESK_API_DISABLE_TOTP_ACKNOWLEDGED=true` in `.env`.
2. Log a warning in the startup banner: `⚠️ TOTP DISABLED ON WAN PORT 21121`.
3. Documentation: a firewall is required to allowlist client IPs on 21121, plus a dedicated service account with minimal privileges.

### H-05 — Home-grown PBKDF2, low iteration count

**File:** [betterdesk-server/auth/password.go](../../betterdesk-server/auth/password.go#L15)

**Description:** `pbkdfIterations = 100_000` with SHA-256. OWASP 2023 for PBKDF2-SHA256 recommends **600,000**. In addition, this is a **home-grown PBKDF2 implementation** instead of the stdlib `golang.org/x/crypto/pbkdf2`.

**Fix:**
1. Replace the home-grown implementation with `golang.org/x/crypto/pbkdf2.Key(...)`.
2. Raise the iterations to **600,000** (or move to Argon2id / scrypt — `golang.org/x/crypto/argon2`).
3. Add auto-migration: on a successful login, if the hash uses old parameters, recompute with the new ones.

---

## 4. Medium (abridged list)

### M-01 — Hand-rolled JWT without `nbf`/`iss`/`aud`
**File:** [betterdesk-server/auth/jwt.go](../../betterdesk-server/auth/jwt.go). I recommend `github.com/golang-jwt/jwt/v5`. Add `iss=betterdesk`, `aud` per service, `nbf` validation.

### M-02 — CSP: `unsafe-inline` for `scriptSrcAttr`, `unsafe-eval` for `/remote*`
**File:** [web-nodejs/middleware/security.js](../../web-nodejs/middleware/security.js). Refactor inline event handlers in EJS into named JS functions and attach them with `addEventListener`. For `/remote*` consider WASM-only protobuf to eliminate `unsafe-eval`.

### M-03 — `apiLimiter.skip()` based on `Referer`
**File:** [web-nodejs/middleware/rateLimiter.js](../../web-nodejs/middleware/rateLimiter.js). `Referer` is client-controlled. Instead: a dedicated widget endpoint with its own limiter (e.g. 600/min) without `skip`.

### M-04 — `eval "$cmd"` in `betterdesk.sh`
**File:** [betterdesk.sh:4569](../../betterdesk.sh#L4569). Rewrite to array execution:
```bash
local args=("-mode" "nodejs2go" "-src" "$src_db")
[ -f "$auth_db" ] && args+=("-node-auth" "$auth_db")
[ -n "$dst_db" ] && args+=("-dst" "$dst_db")
"$migrate_bin" "${args[@]}"
```

### M-05 — Weaker admin passwords from `head -c 16`
**Files:** [betterdesk.sh:1515](../../betterdesk.sh#L1515), [betterdesk.sh:3108](../../betterdesk.sh#L3108). Generate with: `openssl rand -base64 24 | tr -d '/+=' | head -c 20` (≥120 bits of entropy). Or `openssl rand -hex 16` (128 bits, unambiguous 32-character length).

### M-06 — System endpoints reachable by `viewer`
**File:** [web-nodejs/routes/system.routes.js](../../web-nodejs/routes/system.routes.js#L111). Add `requirePermission('metrics.view')` or `requireRole('operator')` to `/api/logs/recent`, `/api/system/info`, `/api/database/stats`, `/api/docker/containers`.

### M-07 — No per-username rate-limit for logins
**File:** [betterdesk-server/api/auth_handlers.go](../../betterdesk-server/api/auth_handlers.go). `loginLimiter.Allow(clientIP)` — behind NAT the whole network shares the limit. Add a parallel `loginLimiter.Allow("user:"+body.Username)`.

---

## 5. Low / Informational

- **L-01** — `TRUST_PROXY=false` by default. Document it in `.env.example` and check it in startup-checks.
- **L-02** — `supervisord` running as root in the container. Add to `docker-compose.yml`:
  ```yaml
  security_opt: [no-new-privileges:true]
  read_only: true
  tmpfs: [/tmp]
  cap_drop: [ALL]
  ```
- **L-03** — `curl ... | bash` for NodeSource/rustup. Consider distributing static binaries with SHA-256 pinning.
- **L-04** — Logging full URLs in Go includes peer ID, hostname → possible PII leak into system logs.
- **I-01** — Keep the default `127.0.0.1` on 5000; expose through nginx with TLS + WAF.
- **I-04** — Add a `SECURITY.md` with a PGP key and a vulnerability reporting procedure.

---

## 6. Recommended steps before production deployment

**Must-have (deployment blockers):**
1. ✅ Fix C-01 (Origin check for all WS upgrades)
2. ✅ Fix C-02 (remove/harden the Origin-based CSRF bypass)
3. ✅ Fix C-03 (`npm audit fix`, bump `multer`, `express`, `protobufjs`)
4. ✅ Fix H-01 (disable auto-create-local-user)
5. ✅ Fix H-02 (Bearer-only for `/api/bd/*` or CSRF for cookie auth)
6. ✅ Fix H-05 (stdlib PBKDF2 + 600k iterations or Argon2id)

**Should-have (1-2 weeks after deployment):**
7. ✅ H-03, H-04, M-01–M-07

**Operational (deployment hardening):**
- Reverse proxy nginx / Caddy with TLS termination, HTTP/2, HSTS preload.
- `TRUST_PROXY=true` + nginx `proxy_set_header X-Real-IP`.
- WAF in front of port 21121 (RustDesk Client API).
- Firewall: 5000 local only, 21114/21116/21117/21118/21119 public, 21121 with an allowlist or VPN.
- `STORE_ADMIN_CREDENTIALS=false` (secure default since Phase 15).
- Configure `WS_ALLOWED_ORIGINS=https://panel.firma.pl,tauri://localhost`.
- Logs into SIEM / ELK + audit log retention ≥1 year.
- Backup of `auth.db` + `db_v2.sqlite3` (or a PG dump) with at-rest encryption.
- Monitoring: Prometheus `/metrics` behind auth, alerts on `login_failed`, `banned`, `2fa_failed` with a threshold.
- Rotation plan: admin passwords every 90 days, `id_ed25519` upon suspected compromise (requires resetting all clients).
- Add `SECURITY.md` + a GitHub Actions workflow with `npm audit` and `govulncheck`.

**Tests required before go-live:**
- Penetration test by an external pentester (focus: C-01, C-02, H-02).
- Load test of heartbeat / signal at the target volume (~devices × 1 heartbeat / 15s).
- PostgreSQL failover test (LISTEN/NOTIFY, replication).
- Backup/restore test from `data/backups/`.
- Test of the full authentication cycle with 2FA + recovery codes.

---

## 7. Executive summary

In its current state (commit `2026-04-21`), BetterDesk is **not fit** for **direct exposure to the public Internet** in a company's production environment.

After fixing the 6 blocking items (C-01, C-02, C-03, H-01, H-02, H-05), the project **qualifies for deployment behind a reverse proxy with TLS and a WAF**, provided all "Should-have" items are implemented within the first month.

Positive aspects: solid RBAC (Phase 52/52b: 7 roles + 28 permissions), correctly implemented CSRF (double-submit), an audit log with a ring buffer, parameterized SQL queries (column allowlist in `UpdatePeerFields`), key management (keys 0600), session regeneration after login and TOTP, timing-safe password comparison, peer ID validation via regex, HSTS, `httpOnly` cookies, multi-stage Docker images with a non-root user.

Next steps: wire `npm audit` and `govulncheck` into CI, enable Dependabot for `web-nodejs/package.json` and `betterdesk-server/go.mod`, run an external pentest after the blocking items are fixed.
