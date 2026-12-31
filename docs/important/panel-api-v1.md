# Panel API v1 — thin SPA contract

This is the compatibility surface for the experimental Go-hosted console. Keep
existing response shapes stable; additions should be backward-compatible. Go
route registrations and permission wrappers are the implementation source of
truth.

## Surface

- **Authentication/session (future):** browser-session and cookie semantics are
  not part of v1 yet. Go currently exposes `POST /api/auth/login`,
  `POST /api/auth/login/2fa`, and `GET /api/auth/me` for its existing token
  authentication; these do not replace the Node panel session/CSRF contract.
- **Database status:** `GET /api/system/database-status`
  (`api/system_handlers.go`), requires `server.config`. Returns `engine`,
  `activeDevices`, `limit`, `migrationRequired`, and `migrationAvailable`.
- **Panel catalog:** `GET /api/panel/catalog`
  (`api/panel_catalog.go`), authenticated read of section and permission
  metadata.
- **Device groups:** `GET|POST /api/panel/device-groups`,
  `DELETE /api/panel/device-groups/{guid}`, plus `/peers` and `/acl` routes
  (`api/panel_groups_handlers.go`). Reads require `device.view`; writes require
  `device.edit`.
- **Folders:** `GET|POST /api/panel/folders`,
  `PUT|DELETE /api/panel/folders/{id}`, and
  `PUT /api/panel/devices/{id}/folder` (`api/panel_groups_handlers.go`).
- **Per-user device grants:** `GET|PUT /api/panel/users/{id}/grants`
  (`api/panel_groups_handlers.go`); reads require `user.view`, writes require
  `user.edit`.
- **Peers list:** `GET|POST /api/peers/list`
  (`api/client_api_handlers.go`), the RustDesk-compatible grouped peer list.
- **Branding read:** `GET /api/branding` (`api/branding_handlers.go`) is public
  and supports ETag revalidation. Branding writes remain admin-only.
- **PostgreSQL migration:** `POST /api/system/database/migrate-postgres` requires
  `server.config`. The body is `{"target_dsn":"postgres://...","dry_run":false}`.
  The Go server takes a `VACUUM INTO` snapshot of the live SQLite database and
  copies it into PostgreSQL asynchronously, returning HTTP 202 with
  `{ "job_id": "...", "status": "running", "status_url": "..." }`.
  `GET /api/system/database/migrate-postgres/{job_id}` reports
  `{ "status": "running|completed|failed", "report": { "tables": [...],
  "totalCopied": N, ... }, "restart_required": true, "steps": [...] }`.
  The copy is schema-driven: tables absent from the target are reported as
  drift, source-only columns are listed per table, and serial sequences are
  reset after the copy. Switching engines is still a restart with `DB_URL`
  pointing at PostgreSQL; the SQLite file stays untouched for rollback.
  The same copy is available from the binary without starting listeners:
  `betterdesk-server -migrate-to-postgres -target-db postgres://... ` (plus
  `-migrate-source-db`, `-migrate-dry-run`, `-migrate-backup-dir`), which prints
  a JSON report and exits.
- **Control-plane status:** `GET /api/system/control-plane/status` requires
  `server.config` and reports `{ "updater":"node", "backup":"go",
  "migrate":"go", "consoleUI":"node" }`. `consoleUI` reflects `CONSOLE_UI`
  (default `node`). The Go backup endpoints snapshot SQLite and, with `pg_dump`
  on PATH, PostgreSQL:
  `POST /api/system/backup/create` creates a timestamped file in
  `DATA_DIR/backups` (or beside the configured SQLite database when `DATA_DIR`
  and `CONSOLE_DATA_DIR` are unset), and `GET /api/system/backup/list` returns
  those files. Both require `server.config`. This does not replace Node's full
  backup/restore ownership.
- **Native updater check:** `POST /api/system/updater/check` requires
  `server.config` and returns HTTP 200 with `owner: "node"` and
  `nativeInstall: false`. Installing and rolling back a release stays on the
  Node console.
- **PostgreSQL backup:** `POST /api/system/backup/create` runs `pg_dump` when
  the engine is PostgreSQL and `pg_dump` is on PATH. A missing `pg_dump`
  returns HTTP 501 `backup_pg_dump_missing`. Custom dumps use the `.dump`
  suffix and appear in the backup list next to SQLite snapshots.
- **Tickets:** `/api/panel/tickets` CRUD, comments, stats (`api/panel_tickets_handlers.go`).
- **Network and DataGuard:** `/api/panel/network/targets` CRUD, history, recorded checks and stats; `/api/panel/dataguard/policies` and `/events`. Network reads and writes require `server.config`. Policy reads require `device.view`; policy writes and event inserts require `server.config`; event reads require `audit.view`.
- **Browser session (only when `CONSOLE_UI=go`):** `POST /api/panel/session` sets an HttpOnly cookie and a CSRF token. Mutating cookie requests must send `X-CSRF-Token`. Accounts with an authenticator app receive `requires_2fa` and a `pending_token`, then complete the login with a TOTP or a single-use recovery code on `POST /api/panel/session/totp`. API-key and panel-trust auth are unchanged. `POST /api/panel/session/reauth` (signed-in account) verifies the current password or a TOTP/recovery code against the existing auth primitives and sets `elevated_until = now + 5 min` on the session row; it shares the login rate limiter and returns `elevated_until` plus `ttl_seconds`. Critical Deployment Center actions check that elevation window (`requireElevation`): browser sessions without a live elevation get HTTP 403 `{ "error": "...", "code": "reauth_required", "reauth_required": true }`, while non-browser credentials (API key, JWT, panel-trust) are not ambient sessions and are not part of the browser step-up flow. Sessions are stored in `go_console_sessions`, which now carries `elevated_until` (added on upgraded SQLite and PostgreSQL databases).
- **Deployment Center foundation (P1):** all routes are registered through `routereg` and require a signed-in console account (cookie mutations need `X-CSRF-Token`).
  - `GET /api/panel/deployment/state` requires `server.config`. Returns `{ "wizards": [...], "hidden_pages": [...], "notices": [...] }`: the server-side wizard registry (`first-start`, `security`, `email`, `updates-backup`, `managed-instance`) with i18n keys, icon, page link, critical flag, version, draft field schema (including `secret: true` fields), per-instance completion status (`completed`/`draft`/`not_started`), the caller's own secret-free draft, a `configured` flag (placeholder until P5–P8 fill the detection hooks), the caller's hidden sidebar pages, and known one-time notices (`deployment_center_v1`) with per-account acknowledgement state.
  - `PUT /api/panel/deployment/wizards/{id}/draft` (requires `server.config`) body `{ "data": { ... } }`. The wizard id must exist (404 otherwise). The payload is filtered against the wizard's draft schema: unknown keys are dropped, typed/range/enum violations return 400, secret fields are dropped without being inspected or stored (reported in `omitted_secrets`), field lengths are capped, the request body is capped at 64 KiB (413) and the stored JSON at 32 KiB (413). The response returns the stored draft, `updated_at`, `omitted_secrets` and `dropped_fields`. Drafts are per account and stored in `deployment_wizard_drafts`.
  - `DELETE /api/panel/deployment/wizards/{id}/draft` (requires `server.config`) discards the caller's draft; idempotent.
  - `POST /api/panel/deployment/wizards/{id}/complete` (requires `server.config`) marks the wizard completed for this instance in `deployment_wizard_state` (per-instance, visible to all accounts), clears the caller's draft and writes a `deployment_wizard_completed` audit event. Critical wizards additionally require session elevation (403 `reauth_required`), audited as `panel_session_reauth` / `panel_session_reauth_failed`.
  - `PUT /api/panel/nav/prefs` (any signed-in console account) body `{ "hidden_pages": ["/devices", ...] }` replaces the caller's hidden sidebar pages. Paths must name a registered Go console page (or `/remote`); unknown paths return 400. State is stored in `panel_nav_prefs` and audited as `panel_nav_prefs_changed`.
  - `POST /api/panel/notices/{key}/ack` (any signed-in console account) acknowledges a known notice key for the caller in `panel_notice_acks`; unknown keys return 404. Audited as `panel_notice_acknowledged`.
- **Managed instance backend (P9–P10):** `routereg` panel routes gated by `server.config` + admin role (`requireRole(auth.RoleAdmin)`), with JSON bodies capped at 64 KiB and unknown fields rejected.
  - `GET /api/panel/instance/capabilities` (no elevation) returns `{ "environment": "baremetal"|"docker", "operations": { "read_config", "write_config", "write_tls", "restore", "restart", "pull" }, "reasons": { op: code }, "services": [...], "restart_supported": bool, "config": { "path", "paths", "exists", "values", "schema": [{ "key", "kind", "allow_empty", "max_length" }] }, "tls": { "enabled", "cert_path", "key_path", "supports_pem_upload" } }`. The schema is the closed `internal/hostops` allow-list (public address/URL, ports, TLS toggles/paths, timezone; no secrets). In a container (`BETTERDESK_RUNNING_IN_CONTAINER=true` or image-based data dir) it reports `environment: "docker"` and a `docker` block (`hot_settings`, `restart_channel`, `compose_command`, `restart_command`, `hot_settings_url`). Container capabilities: `write_tls` stays false with reason `docker_environment` (no PEM upload); when `BETTERDESK_DOCKER_MANAGED_CONFIG_PATH` names a writable mounted env config file, `read_config`/`write_config`/`restore` become true with allow-listed `config.values` (read-only/missing files report `config_unreadable` / `config_unwritable` / `config_missing`), otherwise they report `docker_config_not_mounted`; `restart` and `pull` become true only when `BETTERDESK_DOCKER_HOST_CHANNEL_URL` is a valid http(s) host channel, otherwise `docker_host_channel_unavailable`. Unavailable bare-metal host paths report `host_mode_off`, `instance_not_supported` (broker), `instance_not_configured`, `host_path_unavailable`, or `config_unreadable` per operation instead of failing the request.
  - `POST /api/panel/instance/plan` (no elevation, dry-run) body `{ "config": { "KEY": "value" }, "tls": { "cert_pem", "key_pem" }, "services": [...], "restart": bool, "pull": bool }`. Validates every key/value, PEM pair (certificate + key must match), services (host allow-list) and TLS path keys (must equal the managed pair); reads current values and returns the diff old → new (`diff.config[]`, `diff.tls`), warnings/impact (`console_port_change`, `api_port_change`, `signal_port_change`, `relay_port_change`, `public_address_change`, `tls_change`, `restart_required`, `restart_pending`), `required_restarts`, `backup_path` (planned timestamped sibling), `steps`, `no_changes`, and for Docker `restart_required` + `compose_command`/`restart_command` when no host channel is configured, without writing anything. In Docker, a request without a mounted managed config returns 409 `environment_not_supported`; TLS upload returns 409 `docker_tls_unavailable`; `pull:true` without a host channel returns 409 `docker_host_channel_unavailable`; explicit service selection returns 400 `service_not_allowlisted`. Validation failures return 400 `invalid_instance_config` / `invalid_tls_material` / `service_not_allowlisted`; host failures map through the host-operation error codes.
  - `POST /api/panel/instance/apply` (requires session elevation; 403 `reauth_required` and audited when missing) accepts the same body, re-validates the plan against live state, writes uploaded TLS first (bare metal), then the allow-listed config keys (`backup_path` from the timestamped `.bak-*` sibling), then restarts the required allow-listed services, and returns per-step results. Bare-metal failures roll back reverse order (config restore, TLS restore or remove for newly created files) and return 502 `instance_apply_failed` with `failed_step`, `rolled_back` and `rollback_steps`. In Docker the mounted config write uses the same validation/backup/atomic-rename path inside the container; `pull` and `restart` are sent as `POST <host-channel>/pull` and `POST <host-channel>/restart` with an optional `Authorization: Bearer <BETTERDESK_DOCKER_HOST_CHANNEL_TOKEN>` header, a failed channel call restores the config backup and returns 502 `instance_apply_failed`, and without a channel the write succeeds with `restart_required: true` plus `compose_command`/`restart_command` guidance. Docker never mounts or requires `docker.sock`. Responses never include PEM material. Every outcome (refusal, success, failure, no-op) emits an `action=host_operation` audit event `instance_apply` (`environment`, `result`, `changed_keys`, `backup_path`, `tls_uploaded`, `restarted`, `pulled`, `host_channel`, `restart_pending`, `failed_step`; no values/PEM); rollbacks emit `instance_rollback`. The P9 bare-metal path requires `HOST_UPDATE_MODE=hostd` and hostd `managedEnvPaths` plus the managed TLS pair; the JS broker returns `instance_not_supported`.
- **Ops domains:** activity, alert rules/history, remote-command list, saved
  reports under `/api/panel/...` (`api/panel_ops_handlers.go`). Network checks
  and DataGuard are Go-owned behind `BACKEND_PANEL_NETWORK` and
  `BACKEND_PANEL_DATAGUARD`.

## Thin-console ownership switches

| Env | Default | Domain |
|-----|---------|--------|
| `BACKEND_PANEL_GROUPING` | `go` | device groups, folders, grants |
| `BACKEND_PANEL_USERS` | `go` | user create/update/delete |
| `BACKEND_PANEL_BRANDING` | `go` | branding writes |
| `BACKEND_PANEL_TICKETS` | `go` | tickets |
| `BACKEND_PANEL_ACTIVITY` | `go` | activity reads |
| `BACKEND_PANEL_AUTOMATION` | `go` | alert rules / history |
| `BACKEND_PANEL_REPORTS` | `go` | saved reports |
| `BACKEND_PANEL_NETWORK` | `go` | network targets and recorded checks |
| `BACKEND_PANEL_DATAGUARD` | `go` | DLP policies and events |
| `CONSOLE_UI` | `node` | `go` serves embedded SPA on `CONSOLE_UI_PORT` |

Set any `BACKEND_PANEL_*=node` to restore the previous writer without redeploying
the Go binary. Unavailable Go endpoints (404/501/503) fall back once; 400/403 do not.

The Go UI serves this API through a same-origin proxy. Do not put API keys or
panel-trust credentials in browser code; a future browser-session design must
authorize each request server-side.
