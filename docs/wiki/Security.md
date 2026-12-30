# Security

Practical hardening for a self-hosted BetterDesk install. License: [[Licensing]]. Privacy / no vendor analytics: [[Privacy]]. SSO: [[OIDC SSO|OIDC-SSO]].

---

## Production minimum checklist

1. Keep the panel on localhost or behind TLS reverse proxy (`HOST=127.0.0.1`, see [REVERSE_PROXY](https://github.com/UNITRONIX/BetterDesk/blob/dev/docs/setup/REVERSE_PROXY.md)).
2. Strong admin password + TOTP for operators who need it.
3. Prefer enrollment **`managed`** or **`locked`** over default **`open`** once you are past lab testing (Settings / Go env `ENROLLMENT_MODE`).
4. Do not expose `:21114` admin API to the WAN; clients use **`:21121`**.
5. Turn on TLS for signal/relay/API when clients are off your LAN — [[TLS / SSL Certificates|TLS-SSL]].
6. Gate `/metrics` (auth or IP allowlist) — [[Monitoring]].
7. Disable LAN mDNS if you do not need it (`PANEL_MDNS=off`) — [[Privacy]].

### Enrollment modes

| Mode | Behaviour |
|------|-----------|
| `open` | **Default.** Accept new device registrations (lab-friendly). |
| `managed` | New devices need approval or a valid token. |
| `locked` | Only devices with valid tokens register. |

---

## Encryption

### Signal (NaCl)

Client–server signal (:21116) uses NaCl:

1. Server Ed25519 key pair (`id_ed25519` / `.pub`)
2. DH session key
3. Encrypted messages after handshake

### Relay

Relay (:21117) forwards opaque peer traffic. Peers set up E2E through signal; the relay does not hold your session keys.

Stock RustDesk clients show a **green lock** when E2E is up (P2P or relay). That is client–client crypto on your infrastructure — not a cloud “trust us” feature.

### TLS transport

Optional TLS on signal / relay / API — see [[TLS / SSL Certificates|TLS-SSL]]. Dual-mode listeners accept TLS or plain on the same port when configured.

Chat crypto details: [[Chat E2E Encryption|Chat-E2E]] (operator summary up front; protocol appendix for developers).

---

## Authentication

### Web Console

| Mechanism | Description |
|-----------|-------------|
| **Session cookies** | `HttpOnly`, `Secure`, `SameSite=Lax` |
| **Session regeneration** | New session ID after login (prevents fixation) |
| **Bcrypt passwords** | Automatic salt, timing-safe comparison |
| **TOTP 2FA** | 30-second TOTP with one-window tolerance |
| **Partial 2FA token** | 5-minute TTL JWT for 2FA step |

### API Authentication

| Method | Usage |
|--------|-------|
| **API Key** (`X-API-Key` header) | Server-to-server and service calls (Node.js ↔ Go) |
| **Panel trust statement** (`X-BetterDesk-Panel`) | Operator-attributed panel calls signed by the Node console with `PANEL_TRUST_SECRET` |
| **JWT Bearer** (`Authorization: Bearer` header) | User API access, including org-scoped tokens |
| **Session cookie** | Web panel requests |

### Panel trust bridge

When a request carries a valid signed panel statement, the Go server resolves
the operator's effective role from its own database and never falls back to the
shared `console-bridge` API key. Organization statements are always resolved as
org-scoped through `org_users`, even if a global account shares the username.
If `PANEL_TRUST_SECRET` is missing or mismatched, non-super-admin users receive
a fail-closed 503 instead of silently using administrator credentials.

### Credential rotation

The `console-bridge` API key (the `.api_key` value shared by the Go server and
Node console) is automatically rotated **once** on upgrade when:

- the deployment is not clustered;
- `API_KEY` is not set in the environment; and
- a pre-existing `.api_key` file matches an active `console-bridge` key row.

The rotation is transactional in `api_keys`/`server_config`: a new 32-byte key
is generated, the old `console-bridge` row is revoked, and `.api_key` is
rewritten atomically. The Node console reloads `.api_key` on the next request.
The one-time marker is stored in `server_config.console_bridge_key_rotated`.

**Environment-managed and clustered deployments** intentionally skip the
automatic path. Rotate them manually:

1. Generate a new key, for example `openssl rand -hex 32`.
2. Update `API_KEY` in the Go server environment and the matching key used by
   the Node console (`BETTERDESK_API_KEY` or `.api_key` on the shared volume).
   For a cluster, update the sealed cluster identity consistently for all nodes
   instead of setting conflicting per-node values; a mismatched `API_KEY` stops
   the node at startup.
3. Restart the Go server so `loadAPIKey` syncs the new value to
   `server_config` and the scoped `api_keys` row; restart the Node console when
   its key comes from environment variables.
4. Verify the panel can authenticate, then revoke/delete the previous
   `console-bridge` API key row through API key management (`GET /api/keys`,
   `DELETE /api/keys/{id}`) or the equivalent database cleanup. Do not leave the
   old key active longer than the maintenance window.

`GET /api/keys/api?show=true` and `/api/keys/server-info` (plus
`/api/settings/server-info`) require the `server.keys` permission and are served
with `Cache-Control: no-store`.

### RustDesk Client Auth

| Method | Description |
|--------|-------------|
| **Public key** | Ed25519 key exchange on signal connection |
| **Registration token** | Optional token required for client registration |
| **User login** | Username/password via `/api/login` on Client API (port 21121) |

---

## Authorization (RBAC)

Four-tier role-based access control:

Server roles are `super_admin`/`admin`, `server_admin`, `global_admin`,
`operator`, `viewer` and `pro` (client API only). Organization roles (`owner`,
`admin`, `operator`, `user`) are a separate tenant namespace and never inherit
server permissions — an organization admin cannot read users, API keys, server
settings or act on another organization's devices.

Device access is fail-closed for non-global principals: devices must be
assigned to an organization the principal belongs to, and unassigned devices are
visible only to global roles. The rule is enforced centrally on path-addressed
device routes and in hand-written lists (peers, CDAP, chat, remote targets,
device groups/folders). See [[Organizations and RBAC|Organizations-and-RBAC]]
for the full matrix.

See [[User Management|User-Management]] for role administration details.

---

## Rate Limiting

### IP-Based Limits

| Endpoint | Limit | Description |
|----------|-------|-------------|
| `POST /api/auth/login` | 5/min per IP | Login attempts |
| `POST /api/auth/login/2fa` | 5/min per IP | TOTP verification |
| TCP signal connections | Configurable | Per-IP connection rate |
| WebSocket upgrades | Per-IP | Signal and relay |

### Connection Limits

| Resource | Limit | Description |
|----------|-------|-------------|
| TCP punch connections | 10,000 max, 2-min TTL | DDoS protection |
| Relay sessions | Idle timeout (configurable) | Stale session cleanup |
| API WebSocket | Per-IP | Event stream connections |

---

## Input Validation

### API Endpoints

| Validation | Rule |
|-----------|------|
| **Peer ID** | Alphanumeric, 1-32 characters |
| **New peer ID** (rename) | `[A-Za-z0-9_-]{6,16}` |
| **Config keys** | `[a-zA-Z0-9._-]{1,64}` |
| **SQL LIKE patterns** | `%` and `_` escaped with `\` |
| **Tags** | String or JSON array accepted |
| **Device IDs** | Coerced to string (numeric accepted) |

### WebSocket

| Check | Description |
|-------|-------------|
| **Origin validation** | `WS_ALLOWED_ORIGINS` env var (signal + relay) |
| **API origin validation** | `API_WS_ALLOWED_ORIGINS` env var |
| **Session required** | WebSocket upgrade requires valid session cookie |

---

## CSRF Protection

The web console uses double-submit cookie pattern:
- CSRF token generated per session
- Token included in forms and AJAX requests
- Server validates token against cookie
- Implemented via `csrf-csrf` middleware

---

## Audit Logging

All security-relevant events are logged:

| Event | Details Logged |
|-------|---------------|
| Login success/failure | IP, user agent, username |
| 2FA attempts | IP, success/failure |
| Password changes | User, IP |
| Device ban/unban | Device ID, admin |
| Device deletion | Device ID, admin, revoke flag |
| API key usage | Key ID, endpoint |
| Config changes | Key, old/new values |
| Sysinfo updates | Device ID, hostname, OS |
| Connection audit | Host ID, peer ID, action, IP |

Audit entries are stored in the Go server's ring buffer and queryable via API.

---

## Device Security

### Soft Delete

Deleted devices are soft-deleted (marked `soft_deleted=1`). They:
- Cannot re-register on the signal server
- Are filtered from device list queries
- Prevent "zombie device" reappearance

### Device Revocation

The `?revoke=true` flag on device deletion:
1. Soft-deletes the device
2. Blocks the device ID (`IsPeerBanned`)
3. Disconnects all active TCP and WebSocket connections
4. Logs `ActionPeerRevoked` audit entry
5. Optionally cascades to linked devices (`?cascade=true`)

### Peer Banning

Banned devices:
- Cannot register on the signal server
- Cannot establish relay connections
- Ban is per-device-ID (not per-IP)

---

## Dependency Security

### Node.js Console

- `npm audit --omit=dev --audit-level=moderate` must report **0 vulnerabilities** (CI enforced)
- `tar` package overridden to ^7.5.16+ (GHSA-vmf3-w455-68vh)
- Dependencies pinned via committed `web-nodejs/package-lock.json`; production installs use `npm ci`

### Go Server

- Go toolchain version pinned in `go.mod`
- `govulncheck ./...` in CI
- No CGO dependencies (static binary)
- Minimal external dependencies

### Rust (Tauri clients)

- `cargo audit` in CI (known glib RUSTSEC-2024-0429 ignored until GTK stack migration)
- Dependabot weekly for Cargo, npm (`web-nodejs`), and Go modules

---

## Logging (3.4+)

| Component | Control | Default (production) |
|-----------|---------|-------------------|
| Node console | `LOG_LEVEL=error\|warn\|info\|debug` | `warn` |
| Go server | `LOG_LEVEL` or `-log-level` | `info` |

Auth and audit details redact usernames and secrets before stdout/DB insert. Set `LOG_LEVEL=info` temporarily when debugging auth issues.

Operational logs: use systemd journal or Docker log driver; optional Go audit JSONL via `AUDIT_LOG_FILE` (configure logrotate externally).

---

## Production deployment (3.4+)

Recommended before Internet-facing deployment:

| Control | Variable | Recommended |
|---------|----------|-------------|
| Signal TLS | `TLS_SIGNAL=Y` | Required on WAN |
| Relay TLS | `TLS_RELAY=Y` | Required on WAN |
| Enrollment | `ENROLLMENT_MODE` | `managed` or `locked` |
| WS origins | `WS_ALLOWED_ORIGINS` | Explicit panel URL(s) |
| Panel bind | `HOST` | `127.0.0.1` behind reverse proxy |
| Panel TLS | `SSL_CERT_PATH` / `SSL_KEY_PATH` | Valid public certificate |
| Relay limits | `RELAY_MAX_CONNS_PER_IP` | `20` (adjust for NAT scale) |
| Signal rate limit | `SIGNAL_RATE_LIMIT_PER_IP` | Default `20`; raise for large NAT |

Startup banners log **ERROR** when open enrollment is combined with missing signal/relay TLS (Go) or HTTP panel on `0.0.0.0` with open enrollment (Node).

---

## Security Headers

The web console sets standard security headers:
- `X-Content-Type-Options: nosniff`
- `X-Frame-Options: DENY`
- `X-XSS-Protection: 1; mode=block`
- `Referrer-Policy: strict-origin-when-cross-origin`
- `Content-Security-Policy` (configured per environment)

---

## See also

- [[TLS / SSL Certificates|TLS-SSL]] — transport encryption
- [[Chat E2E Encryption|Chat-E2E]] — operator chat crypto
- [[User Management|User-Management]] — 2FA and sessions
- [[Licensing]] — AGPL and Commercial Grant
