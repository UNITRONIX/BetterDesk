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
- **PostgreSQL migration:** `POST /api/system/database/migrate-postgres` is
  admin-only and currently returns HTTP 501 with
  `{"code":"migrate_not_native_yet","message":"use panel orchestrator"}`.
  Migration remains owned by the Node panel orchestrator.
- **Control-plane status:** `GET /api/system/control-plane/status` requires
  `server.config` and reports `{ "updater":"node", "backup":"go",
  "migrate":"node", "consoleUI":"node" }`. `consoleUI` reflects `CONSOLE_UI`
  (default `node`). The Go backup endpoints currently snapshot SQLite only:
  `POST /api/system/backup/create` creates a timestamped file in
  `DATA_DIR/backups` (or beside the configured SQLite database when `DATA_DIR`
  and `CONSOLE_DATA_DIR` are unset), and `GET /api/system/backup/list` returns
  those files. Both require `server.config`; PostgreSQL backup creation returns
  HTTP 501 with `{"code":"backup_engine_unsupported"}`. This does not replace
  Node's full backup/restore ownership.
- **Native updater check:** `POST /api/system/updater/check` requires
  `server.config` and returns HTTP 501 with
  `{"code":"updater_not_native_yet"}`. Update and rollback remain Node-owned.
- **Tickets:** `/api/panel/tickets` CRUD, comments, stats (`api/panel_tickets_handlers.go`).
- **Ops domains:** activity, alert rules/history, remote-command list, saved
  reports under `/api/panel/...` (`api/panel_ops_handlers.go`). Network checks
  and DataGuard remain Node-owned for now.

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
| `CONSOLE_UI` | `node` | `go` serves embedded SPA on `CONSOLE_UI_PORT` |

Set any `BACKEND_PANEL_*=node` to restore the previous writer without redeploying
the Go binary. Unavailable Go endpoints (404/501/503) fall back once; 400/403 do not.

The Go UI serves this API through a same-origin proxy. Do not put API keys or
panel-trust credentials in browser code; a future browser-session design must
authorize each request server-side.
