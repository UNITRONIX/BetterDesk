# Deployment Center and Go Console Closure Plan

**Status:** active plan — P0–P12 are `DONE`; phases P13–P37 are `TODO` (execute one phase per new chat)
**Created:** 2026-12-31
**Branch:** `dev`
**Scope:** (A) Deployment Center ("Centrum Wdrożeń") with guided wizards in the Go-hosted console, and (B) final closure of the Node ↔ Go console differences so the Go-hosted console is fully functional and becomes the default console.
**Related:**
[console-backend-strangler.md](./console-backend-strangler.md),
[go-console-parity-and-api-surface.md](./go-console-parity-and-api-surface.md),
[betterdesk-go-centralization.md](./betterdesk-go-centralization.md),
[panel-api-v1.md](./panel-api-v1.md),
[settings-catalog.md](./settings-catalog.md),
[installer-contract.md](./installer-contract.md).

---

## 1. How to use this plan

- Work is split into many small phases. **Execute exactly one phase per new chat** by pasting that phase's prompt (section 6).
- The prompt for each phase is **self-contained** and includes the completion protocol:
  1. run real verification (integration tests / browser check / test host — never build or lint alone),
  2. mark that phase as `DONE` in the status table in section 5 **and** in its own `Status:` line (date + short evidence),
  3. report: scope, changed files, tests really run + results, environment, known limitations, dependency state,
  4. paste the ready-to-paste prompt for the next phase (or a continuation prompt if the phase is unfinished),
  5. commit and push the phase changes to `dev` (with the supporters `Thanks:` trailer) so the worktree is free for the next prompt.
- **Never mark a phase `DONE` when any acceptance criterion is unverified.** If blocked, keep it `TODO` and write down what remains.
- **Status discipline:** every finished phase must be marked `DONE` in both the status table (section 5) and its own `Status:` line, and all of its acceptance-criteria checkboxes must be ticked (`[x]`); every phase prompt must keep the completion protocol reminding the executor to do so. Before handing off a prompt, verify that no completed phase is still left `TODO` and no `DONE` phase still has unticked criteria.
- Dependencies are declared per phase; do not start a phase whose dependencies are still `TODO` unless its prompt explicitly allows parallel work.

### Repository rules that every phase must follow

- Read `AGENTS.md`, `.cursor/rules/` and `.github/copilot-instructions.md` first.
- Repository artifacts (code, docs, comments, commit messages, CHANGELOG) are written in **English**. Chat replies to the user are in **Polish**.
- Work on `dev`; do **not** bump versions locally (`node scripts/bump-version.js --verify` must stay green).
- When a phase/prompt is complete, commit and push its changes to `dev` (with the `Thanks:` trailer listing all supporters from `web-nodejs/config/supporters.json`, see `AGENTS.md`) so the worktree is free for the next prompt. Do not stage or commit unrelated dirty files; leave them untouched.
- Client-facing RustDesk API and ports are frozen (`docs/CONNECTION_PORTS.md`).
- Go console i18n keys must be nested objects (not dotted top-level) and every shipped locale must contain all English leaf keys.
- A Go console page = one `pageDef` entry in `betterdesk-server/web/pages.go` + template in `web/templates/pages/` + optional CSS/JS island in `web/assets/`, with contract tests (see `go-console-parity-and-api-surface.md` §6).
- New panel API routes go through `routereg` (`rs.Add(...)`), update `docs/api/openapi.json` / route goldens when deliberate, and follow the auth-class rules.

---

## 2. Locked decisions (from the planning Q&A, 2026-12-31)

| Topic | Decision |
|---|---|
| Target console | Go-hosted console (`betterdesk-server/web`) gets the Deployment Center and wizards; in the same plan the remaining Node-only screens/APIs are moved to Go so the Go panel is complete. |
| Visual model | New pinned button in the left sidebar, at the bottom edge of the navigation list, directly above the user info box. It opens a **page** (`/deployment`) with a grid of clickable boxes — one box per deployment wizard. Clicking a box opens a **modal wizard**. |
| Drafts | Wizard data is saved automatically while typing (debounced), on step change and on close, even when the wizard is not finished. Draft is **per account**, stored server-side (survives browser/machine change). Completion is **per instance**. Secrets/passwords are never stored in drafts in plaintext (filtered server-side by the wizard schema; masked/omitted fields must be re-entered). |
| Modal close safety | Backdrop click closes the modal only when the pointer interaction both started and ended on the backdrop. Selecting text inside the modal and releasing outside must not close it. Explicit close button + Esc handled with care; focus trap; regression test. |
| First wizard release | Four wizards: **First start** (onboarding), **Access security**, **Email & notifications**, **Updates & backup**. Sensitive settings in the Settings tab also get a dedicated "Configure with wizard" button that opens the same modal. |
| First start behaviour | Opens automatically on the first login of an administrator on a new instance. Can be skipped ("Skip for now"); then it returns as a dashboard card and as a "to finish" item in the Deployment Center until completed. Never blocks the rest of the panel. |
| Unused tabs on existing instances | "Unused" = the feature has no saved configuration or is disabled. Nothing is hidden automatically. After upgrade, existing instances show a one-time notice (per account, versioned) that unused tabs can be hidden and remain reachable from the Deployment Center. Operator hides/restores tabs manually in the hub; hidden = hidden from their sidebar only, access and direct URLs unchanged. |
| Change confirmation | Every wizard ends with a summary screen listing changes (old → new). **Critical changes** (TLS, ports, security, account, managed-instance apply) additionally require re-authentication (password or TOTP code) creating a short-lived elevated state (≈5 min) in the console session. Every applied change is audited. |
| Managed instance wizard | Full scope: managed config files, ports, TLS certificates, server address, service restart. Bare metal uses the `betterdesk` OS user (already created by installers/Docker images) with narrow hostd/broker privileges. Docker supported: hot settings/mounted config files; restart/pull via a configured host-side channel or, when absent, the wizard shows the exact `docker compose` command and marks "restart required". Never mount `docker.sock` into the container by default. |
| Boundary / permanent Node carve-outs | `/remote*` (browser client), `/ws/*` WebSocket relays, `/api/remote/*` and MeshCentral `.ashx` endpoints stay on the Node console permanently (`nodeOwnedPath` in `handler.go`) and are reached through the signed panel-handoff bridge. "Go console fully functional" means every panel page and every panel feature works from the Go console; these carve-outs are explicitly out of the closure matrix and are proxied transparently. (Exception: if a WS path is needed for server-management PTY in P22, narrow that single path deliberately.) |
| Verification standard | Every phase ends with real verification: Go/Node integration tests (httptest/jsdom), migration tests on SQLite and PostgreSQL, permission tests, and for UI phases a real browser check against a running Go console. Final phases also verify on the user's test host (bare metal + Docker). |
| Engine performance, stability & cluster (Track C) | Non-invasive optimizations only: no changes to user config files, env/flag names, API contracts or DB data semantics; additive idempotent migrations (CREATE INDEX IF NOT EXISTS, new tables) only; new tuning knobs optional with behavior-preserving defaults; every optimization backed by before/after benchmark numbers using the existing `scripts/perf` harness and pprof. Cluster: finish publication readiness of stage 1 (P32) and deliver stage 2 (shared presence, relay steering, shared artifacts, P33–P35) so multiple instances on one PostgreSQL can act as a real load-balanced deployment. |

---

## 3. Current state snapshot (static inspection, 2026-12-31)

### 3.1 Consoles and switches

- **Go console:** `betterdesk-server/web` — `pages.go` page registry (36 entries), `nav.go` sidebar, `render.go`, `embed.go` (templates/assets/i18n embedded into the binary), session/CSRF owned by Go API (`go_console_sessions`), served on `CONSOLE_UI_PORT` (default 5001). `PANEL_UI=go|node` selects whether Go renders pages or proxies them to Node (`PANEL_NODE_URL`, default Node port 5000). `CONSOLE_UI`/`PANEL_UI` defaults still favor Node in code.
- **Node console:** `web-nodejs/` — Express + EJS, its own session store, wizard layer (`public/js/wizard.js`, `public/css/wizard.css`, `public/js/settingsWizards.js`), `/setup` page (`views/setup.ejs`, `public/js/setup.js`).
- **Handoff bridge:** Go mints signed statements (`panelauth`, `web/panel_handoff.go`), Node verifies (`middleware/panelHandoff.js`). Used for `/remote*`, `/ws/*`, `.ashx` and proxied Node pages.
- **Wizard layer today:** exists **only in Node**. The Go console has no wizard shell, no `/setup` page, no `/deployment` page, no draft persistence.

### 3.2 Go page registry and Node closure matrix (verified by P0, 2026-12-31)

- **Go registry (`betterdesk-server/web/pages.go`, 36 entries):**
  - **Implemented in Go (29):** `/`, `/account`, `/devices`, `/users`, `/registrations`, `/server-management`, `/keys`, `/automation`, `/activity`, `/security-audit`, `/client-branding`, `/pairing`, `/tickets`, `/helpdesk`, `/reports`, `/agents`, `/tokens`, `/organizations`, `/policies`, `/strategies`, `/permissions`, `/scaling`, `/network`, `/cdap`, `/fleet`, `/chat`, `/dataguard`, `/commercialization`, `/settings`.
  - **Deferred to Node (`Deferred: "node"`, 7):** `/attestation`, `/languages`, `/inventory`, `/toolkit`, `/cdap-studio`, `/resource-control`, `/server-attestation`.
  - **Served outside `consolePages`:** `/login` and the public identity pages `/forgot-password`, `/reset-password`, `/accept-invite` (`publicIdentityPages` in `handler.go`); `/help-requests` redirects (302) to `/tickets?tab=help-requests`.
- **Node page routes (scanned by `betterdesk-server/web/closure_tracker_test.go` from `web-nodejs/routes` + `routes/index.js` mounts):** 62 GET routes that render or redirect. Classification in `betterdesk-server/web/testdata/console_closure_matrix.json`: **29 `go`**, **7 `node-deferred`**, **10 `node-only-to-port`**, **9 `redirect`**, **7 `permanent-node-carveout`**. The tracker fails if a Node page route exists in a `/`-mounted route module without a matrix entry, if a classification disagrees with the Go registry/`nodeOwnedPath`, or if a carve-out falls outside `/remote*`.
- Mapping differences confirmed by reading the code:
  - Node `/agents` and `/generator` are **301 redirects to `/client-builds`** (`generator.routes.js`), not generator screens. The Go console serves `/agents` as its **own** implemented page (`agents.html`: BetterDesk Agents / Mesh compatibility); `/generator` is still unhandled in Go.
  - The public downloads portal route is **`/portal`** (`phase4_5.routes.js`, view `downloads-portal.ejs`), not `/downloads-portal`.
  - `desktop-login` and `login-reset` are **views**, not routes: `/login` renders `desktop-login.ejs` when `?desktop=1` or cookie `betterdesk_desktop_mode=true`; the invite/reset landing page route is **`/login/reset`** (`guestOnly`).
  - `remote-terminal` and `remote-viewer` are views, not routes: `/remote/:deviceId` renders `remote.ejs` or `remote-terminal.ejs`; `rdclient-login.ejs` is rendered by `/remote/login`.
  - Go `/cdap` page links to `/cdap/devices/:id` (`web/assets/js/cdap-devices.js`), but the Go console does not register that route (404 under `PANEL_UI=go`); Node serves list/detail there.
  - Go `/organizations` already renders the detail view for `?org=<id>` (`data-org-id` / `ActiveOrg`), so the Node `/organizations/:id` route can become a redirect. Go `/policies` has an org selector but no URL preselect for the Node `/policies/:orgId` deep link.
- **Verified closure matrix (Node routes that are not plain Go-rendered pages, plus mapping differences; 2026-12-31):**

| Route | Node view | Auth/permission today (Node) | APIs called by the page / module | Classification | Closure action | Phase |
|---|---|---|---|---|---|---|
| `/setup` | `setup.ejs` | auth + `server.config` | `PUT /api/settings/public-endpoints`, `PUT /api/settings/enrollment`, `POST /api/panel/pairing/codes` | redirect | Replaced by `/deployment` hub + first-start wizard; redirect to `/deployment?wizard=first-start` | P3 |
| `/client-builds` | `client-builds.ejs` | auth + `device.view` | `/api/panel/client-builds*` (Go already implements all 5; Node proxies), `/api/generator/settings`, `/api/agent-releases*` | node-only-to-port | Port screen; generator settings/agent releases still Node-only (build workers in Node) | P18 |
| `/quick-support` | `quick-support.ejs` | auth + `enrollment.manage` | `/api/quick-support/signing`, `/api/quick-support/agents[...]` | node-only-to-port | Port screen + agents/signing APIs (Go has only `instance-keys` and `sign`) | P20 |
| `/qs/:agentId/download` | `quick-support-download.ejs` | public (`fileAccessLimiter`, `layout: false`) | `/qs/:agentId/manifest`, `/qs/:agentId/profile`, `/qs/:agentId/download/:platform/:arch/:format` | node-only-to-port | Port public download page + artifact endpoints | P20 |
| `/account/passwords` | `account-passwords.ejs` | auth + `device.connect` | `/api/account/peer-passwords*`, `/api/account/betterrdp-credentials/:deviceId` (both already in Go; Node proxies) | node-only-to-port | Port page only | P11 |
| `/cross-platform` | `cross-platform.ejs` | auth + `device.view` | `/api/panel/cross-platform/distribution`, `/protocols`, `/capabilities/:deviceId` (Node-only; aggregate Go `/peers`) | node-only-to-port | Port screen + panel APIs | P11 |
| `/browser-agent` | `browser-agent.ejs` | **public** (`rdClientPageLimiter`, `layout: false`) | `/api/browser-agents/*` (all Go-owned; Node routes are thin proxies) | node-only-to-port | Port public page only | P11 |
| `/portal` | `downloads-portal.ejs` | **public** (`layout: false`) | `/api/portal/installers`, `/downloads/generic-agent/:tag/:name`, `/downloads/configured-agent/:name` | node-only-to-port | Port public downloads portal (plan previously wrote `/downloads-portal`) | P11 |
| `/organizations/:id` | `organization-detail.ejs` | auth + `user.view` | `/api/org/:id/*`, `/api/panel/org/:id/*`, `/api/panel/helpdesk-accounts*`, `/api/panel/device-groups*` | redirect | Go `/organizations?org=<id>` already renders detail; redirect | P11 |
| `/policies/:orgId` | `policies.ejs` | auth + `requireAdmin` | `/api/panel/policies/:orgId*` (proxied to Go `/api/org/:id/policy`) | node-only-to-port | Add org preselect (`?org=`) to Go `/policies` and redirect/port deep link | P11 |
| `/cdap/devices` | `cdap-devices.ejs` | auth | `/api/cdap/status`, `/api/cdap/devices` | redirect | Alias of `/cdap` (desktop embed); redirect to `/cdap` | P17 |
| `/cdap/devices/:id` | `cdap-device.ejs` | auth | `/api/cdap/devices/:id/*` (manifest, state, command, audio/video/desktop/terminal/files), `/api/cdap/alerts`; Node-only `/api/cdap/devices/:id/linked` + `/link` | node-only-to-port | Port device detail page + linked/link APIs | P17 |
| `/d/:publicId` | `agent-download.ejs` | public | `/api/d/:publicId/manifest`, `/api/d/:publicId/download/:platform/:arch/:format` | node-only-to-port | Port public bundle download portal | P19 |
| `/lab` | `lab.ejs` | auth | none (links to `/cdap-studio`, `/cross-platform`, `/toolkit`, `/scaling`) | redirect | Retire: the Go sidebar already has its own Lab section; redirect to `/` | P11 |
| `/tenants` | `tenants.ejs` (not rendered) | auth + `requireRole('admin')` | none (redirects to `/organizations`) | redirect | Add same redirect in Go | P11 |
| `/login/reset` | `login-reset.ejs` | `guestOnly` | `POST /api/auth/reset-password`; tokens in Node `email_auth_tokens` | redirect | Go issues its own `/accept-invite?token=` and `/reset-password?token=` links (separate token store); map by `kind` | P11 |
| `/logout` | none (405 error page / redirect) | session optional | `POST /logout` (CSRF) / `POST /api/panel/session/logout` (Go) | redirect | GET `/logout` → redirect to `/login`; sign-out stays POST API | P11 |
| `/generator` | none | auth | none (301 to `/client-builds`) | redirect | Add redirect to `/client-builds` in Go | P11 |
| `/agents` | none | auth | none (Node 301 to `/client-builds`) | go | Go serves `/agents` as its own page (not a Node generator alias); no action | — |
| `/remote`, `/remote/login`, `/remote/guest`, `/remote-dashboard`, `/remote/:deviceId`, `/remote-cdap/:deviceId`, `/remote-desktop/:deviceId` | `remote-dashboard.ejs`, `rdclient-login.ejs`, `remote-guest.ejs`, `remote.ejs`/`remote-terminal.ejs` | `rdClientPageLimiter` + `requireRdClientAuth('device.connect')` / `requireRemoteAccess` / guest token; `/remote-dashboard` is a 301 into `/remote` | `/api/remote/*`, `/ws/*`, browser client assets | **permanent-node-carveout** | Proxied by Go with signed handoff (`nodeOwnedPath` / `remotePagePath`) | — |

Notes: `/forgot-password`, `/reset-password`, `/accept-invite` exist only in Go (Node embeds forgot-password in the login page and posts `/api/auth/forgot-password`); `/account` exists only in Go. Node `/login` desktop variant and `/api/login/lookup`, `/api/auth/totp/*` remain Node login-surface pieces until the Go login page absorbs them.

### 3.3 Non-page functional gaps (Node-owned pieces used by Go pages or missing features)

| Area | Current state | Closure action | Phase |
|---|---|---|---|
| Chat attachments | Go `/chat` page exists; Node serves `/api/chat/upload`, `/api/chat/files/:fileId`, `/api/chat/search` (`chat.routes.js`) and `handler.go` carves exactly those three out to Node; `/ws/chat*` relay stays Node (carve-out). All other chat REST routes are Go. | Port upload/search/files APIs to Go (WS relay remains proxied) | P21 |
| Commercialization email config | Node serves `GET/PUT /api/panel/commercialization/email-config` (`billing.view` / `billing.manage`) and `GET /api/panel/commercialization/smtp-status` (`billing.view`); `handler.go` carves the whole `/api/panel/commercialization/` prefix out to Node. Panel billing routes are Go. | Port to Go | P21 |
| Backup restore | Go has only `POST /api/system/backup/create` and `GET /api/system/backup/list`. Node-only: `POST /api/settings/restore` (multipart upload), `POST /api/settings/updates/restore`, `GET/DELETE /api/settings/updates/backups*`, `/api/settings/backup` (schedule/retention/SMB). | Implement restore in Go (DB + host path) with safety + audit | P22 |
| Host terminal / PTY, raw config editor, files | Go `/server-management` page and template exist (overview, backups, terminal, files, services) and its JS calls `GET /api/system/files?path=/` — **that route does not exist in the Go API (404 today)**. Node provides the whole surface under `/api/server-management/{info,resources,files,files/read,files/write,files/mkdir,files/rename,files/delete,services,services/:name/:action}` and the `/ws/server-management/terminal` PTY relay; the Go terminal section connects to that Node WebSocket through the `/ws/` carve-out. Other Node-only system routes: `GET /api/system/info`, `/api/system/exec`, `/api/logs/recent`, `/api/database/stats`, `/api/docker/containers`, `/api/speed-test`. | Move host PTY/files/services/raw config behind hostd in Go (fix the `/api/system/files` path or add alias), narrow the `/ws` carve-out for the terminal path if it becomes Go-native | P22 |
| Client builds / agent generator | Go `client_build_handlers.go` implements all five `/api/panel/client-builds*` routes (`GET`, `POST sync`, `POST packages`, `POST publish`, `POST refresh-tokens`) and Node `/api/panel/client-builds*` only proxies to them. The Node `/client-builds` page (`agents.js`) also calls Node-only `/api/generator/settings` and `/api/agent-releases*` (build workers/services run in Node). `/generator` and `/agents` in Node are 301 redirects to `/client-builds`; the Go `/agents` page is a separate agents/Mesh page. | Port `/client-builds` UI and generator settings/agent release integration to Go; add `/d/:publicId` + `/api/d/:publicId/*` bundle download page | P18, P19 |
| Quick support | Go has only `GET /api/quick-support/instance-keys` and `POST /api/quick-support/sign`. Node-only: `GET /api/quick-support/signing`, `GET/POST /api/quick-support/agents`, `GET/PUT/DELETE /api/quick-support/agents/:agentId`, plus the public `/qs/:agentId/{download,manifest,profile,download/:platform/:arch/:format}` endpoints and the `/quick-support` + `/qs/:agentId/download` pages. | Port screens + agents/signing/artifact endpoints to Go | P20 |
| Node-only domains backing the 7 deferred pages | inventory, languages, toolkit, attestation/server-attestation, resource-control, cdap-studio: Node services/tables/routes only | Add Go models/APIs/pages one domain per phase | P12–P17 |
| Panel access policies | Go owns `panel_access_policies` + `/api/panel/access/{migration,migration/ack,effective,users/{id}}` (GET/PUT). Node-only: `GET /api/panel/access/catalog`, `GET/PUT /api/panel/access/groups/:guid`, and `client_feature_policies` (`features` in access payloads; Go returns `features: []` / `{}` and ignores features in PUT). Go also lacks the Node `groups` array in the effective payload. | Port catalog, group access policies and feature policies (or formally retire `client_feature_policies`) so the Go users page has full parity | P0 audit → P11/P23 |
| Wizard settings endpoints missing in Go | The Node settings wizards write Node-only endpoints: `/api/settings/enrollment` (mode proxies to Go `/api/enrollment/mode`, but `rich_approve`/`tag_picker` live in Node `settings`), `/api/settings/email/sign-in` (email login code policy), `/api/settings/updates/channel` (writes `.env`), `/api/settings/backup/schedule` + `/run`, `/api/settings/updates/backup-before`, `/api/settings/public-endpoints` (writes `.env`). Go has no endpoints for these today (full map in section 7). | Add Go storage/endpoints for the missing wizard settings or scope the wizards to Go-owned settings; never create a second config path | P6–P8, P11 |
| Data ownership duplicates | Branding, users (`userSync.js`), backup/migration, sessions, permission catalog copies, i18n catalogs still duplicated/dual-written in places | Close to one write owner per domain; keep `no_double_write_test.go` green | P23 |
| Default console | Code defaults stay on Node (`CONSOLE_UI=node`, `PANEL_UI=node`); installers/Docker launch Node as primary console | Flip defaults to Go after closure; Node remains rollback + permanent carve-out proxy | P24 |
| Existing DataGuard/CDAP/fleet/etc. parity | Implemented in Go (29 pages) | No action unless P0 audit finds a regression | — |

### 3.4 Existing building blocks to reuse (do not reinvent)

- **Wizards (Node):** `web-nodejs/public/js/wizard.js` (`window.BetterDeskWizard` — `create`, `openModal`, `esc`, `t`), `public/css/wizard.css`, `public/js/settingsWizards.js` (openers: security, email, updates-backup, appearance), `views/setup.ejs` + `public/js/setup.js` (`/setup` quick start), `data-open-wizard` buttons in `views/settings.ejs`.
- **Settings:** Go settings registry `GET /api/settings/registry`, `GET/PUT /api/settings/{key}` (masking for secrets, catalog in `config` package, doc `docs/important/settings-catalog.md` test-synced with code); existing SMTP/enrollment/client-sessions/TOTP/update/backup endpoints used by the Go settings page.
- **DB:** single flat `db` package with paired SQLite + PostgreSQL implementations; migrations create tables in both engines. Notice acknowledgement pattern exists (`migration_notice_acknowledgements` keyed on `(version, user_id)`).
- **Host privileges:** `betterdesk-server/internal/hostops/hostops.go` (broker protocol, actions `check`, `daemon_reload`, `restart`, `stop`, `write_env`, `write_connection_env`, `backup-sqlite`, `migrate-database-to-postgres`, `deploy_server_binary*`, `restore_server_binary`), `cmd/hostd` (root daemon, `HOST_UPDATE_MODE=hostd`, allowlists in `/etc/betterdesk/hostd.json`), `hostexec` client, installer hooks (`install_hostd`, `Install-BetterDeskHostd`, `BETTERDESK_INSTALL_HOSTD=1`).
- **`betterdesk` OS user:** exists in Docker images (uid/gid 10001, `docker/entrypoint.sh`, `docker/Dockerfile*`) and in `betterdesk.sh` (installers); P9 extends its narrow privileges to hostd-managed instance operations.
- **Modal contract:** `.modal-overlay[hidden]` + `.open` class required for display (both consoles); dynamic overlays must add `open` and set `hidden=false`; regression assertions in `web-nodejs/tests/ui-kit-contract.test.js` and `betterdesk-server/web/ui_kit_parity_test.go`.
- **Audit:** `audit.Logger` (`ActionHostOperation` for privileged host mutations, secret redaction).
- **Handoff/trust:** `panelauth` package, `web/panel_handoff.go`, `middleware/panelHandoff.js`, `PANEL_TRUST_SECRET`, `PANEL_TRUST_ALLOWED_HOSTS`.

---

## 4. Target architecture

### 4.1 Deployment Center (Go console)

- **Page:** `/deployment` (new `pageDef`, section `settings` — verified in P0: the `settings` section maps to `server.config` in `testSectionRead` / panel catalog, so screen access needs `server.config`). Grid of boxes; each box: icon, title, short description, status badge (`Not configured` / `Draft` / `Done`), primary action "Open wizard", secondary link "Go to tab" when configured. Sections: To configure, Completed, Drafts, Hidden tabs (restore).
- **Pinned sidebar button:** rendered directly above the user box in the Go sidebar partial (`web/templates/partials/sidebar.html`, inside/above `.ux35-sidebar-footer`), not as a nav section item. In the Node console add only a link when the Go console URL is available (no second hub implementation).
- **Wizard registry (metadata-driven):** one server-side definition per wizard (id, title/description i18n keys, icon, page link, critical flag, draft schema/secret field list, `configured(settings)` detection). The hub renders from the registry; adding a wizard is one registry entry + its JS steps.
- **Wizard shell (Go assets):** port/adapt `wizard.js` + `wizard.css` into `betterdesk-server/web/assets/` as a global component exposing `window.BetterDeskWizard` (`openModal`, steps, validation, summary, apply, close-guard, autosave hook). Controls come from `console-kit.css` classes.
- **Draft lifecycle:** client debounces changes (≈400–600 ms), saves on step change/close; server filters the payload against the wizard schema (allow-list, size cap, never persists secret fields), stores per `(user_id, wizard_id)`; restore on open; delete on completion/cancel. localStorage fallback queue only if the request fails.
- **Completion & confirmation:** `POST complete` after applying settings through the **existing** endpoints; summary step computes diff (initial vs final); critical wizards/actions require session elevation from `POST /api/panel/session/reauth` (password or TOTP, ~5 min TTL stored in the Go session); every apply audited.
- **Navigation state:** `BuildNav` in `nav.go` gains optional flags (unconfigured from server-side detection, hidden per account preference); hidden items are excluded from that account's sidebar only; hub lists them for restore; direct URLs keep working. One-time upgrade notice per account via `panel_notice_acks` (`deployment_center_v1`).
- **First-start trigger:** auto-opens the First start wizard modal (or redirects to `/deployment?wizard=first-start&auto=1`) only for admins on fresh instances (`first-start` not completed/skipped and instance has no prior configuration markers — exact rule pinned in P5 with tests). "Skip for now" records per-account snooze state (not completion); dashboard card + hub item remain until completed.

### 4.2 Data model (new tables; SQLite + PostgreSQL)

| Table | Key | Purpose |
|---|---|---|
| `deployment_wizard_state` | `wizard_id` PK | Per-instance completion: `version`, `completed_by`, `completed_at` |
| `deployment_wizard_drafts` | `(user_id, wizard_id)` PK | Per-account draft JSON (secrets stripped), `updated_at` |
| `panel_nav_prefs` | `(user_id, page)` PK | Per-account hidden sidebar page |
| `panel_notice_acks` | `(notice_key, user_id)` PK | Versioned one-time notices per account |
| `go_console_sessions` extension | existing row | `elevated_until` for short-lived step-up re-auth |

### 4.3 API surface (all class `panel`, `routereg`, CSRF-protected)

- `GET /api/panel/deployment/state` — wizard registry with statuses, drafts, hidden tabs, notice flags, configured detection.
- `PUT /api/panel/deployment/wizards/{id}/draft` — save draft (schema-filtered).
- `DELETE /api/panel/deployment/wizards/{id}/draft` — discard draft.
- `POST /api/panel/deployment/wizards/{id}/complete` — mark completed (after apply).
- `POST /api/panel/session/reauth` — password or TOTP → elevate session.
- `PUT /api/panel/nav/prefs` — hide/restore pages for the current account.
- `POST /api/panel/notices/{key}/ack` — acknowledge a one-time notice.
- Managed instance: `GET /api/panel/instance/capabilities`, `POST /api/panel/instance/plan` (dry-run diff + impact), `POST /api/panel/instance/apply` (elevated + audited).

Reuse existing endpoints for actual settings writes (enrollment, client sessions, TOTP, SMTP, updates, backups, branding, server config). **No second configuration path.**

### 4.4 Managed instance manager (P9–P10)

- Environment adapter interface (`baremetal` | `docker`), auto-detected; the wizard renders only capabilities reported for the current environment.
- **Bare metal:** hostd/broker allow-list extended with managed-instance actions only: read/write a schema-validated allow-list of config keys/files (atomic write + timestamped backup + restore), validated ports/addresses, TLS cert/key (PEM validation), restart/reload of allow-listed units. `betterdesk` user gets narrow permissions for these hostd/broker operations in installers (no general root). Every operation audited (`ActionHostOperation`).
- **Docker:** hot settings via existing Go settings APIs; mounted config files when present; restart/pull through a configured host-side control channel; otherwise show the exact `docker compose` command and mark "restart required". No `docker.sock` mount by default. In-image update restrictions stay as they are.
- Safety: dry-run plan (diff + warnings such as port change dropping the current session), automatic config backup before write, re-auth required, audit entry per apply.

---

## 5. Phase status table

The status table is the single source of truth for progress. Update **both** this table and the phase's own `Status:` line when a phase completes.

| Phase | Title | Depends on | Size | Status | Completed (date · evidence) |
|---|---|---|---|---|---|
| P0 | Audit, closure matrix lock, parity tracker | — | S/M | DONE | 2026-12-31 · `closure_tracker_test.go` (2 tests PASS) + fixture `web/testdata/console_closure_matrix.json` (62 Node page routes classified); `go test -count=1 ./web/... ./api/...` ok; `npm test` 258 suites / 2071 tests pass; plan §3.2/§3.3/§7/§8 verified |
| P1 | Wizard state backend, drafts, re-auth, notices, nav prefs API | P0 | M/L | DONE | 2026-12-31 · `go test -count=1 ./db/... ./api/... ./web/...` ok (db 36.0s, api 115.3s, web 1.9s); route/OpenAPI drift tests ok; `db/deployment_test.go` (SQLite new+upgrade PASS; Postgres gated by `BETTERDESK_TEST_POSTGRES_DSN`, skipped here) + `api/deployment_handlers_test.go` (state/drafts/secrets/completion/elevation/TOTP/rate-limit/nav/notices); key files: `db/deployment*.go`, `db/panel_sessions*.go`, `api/deployment_registry.go`, `api/deployment_handlers.go`, `api/panel_elevation.go`, `audit/logger.go`, `web/pages.go`, `docs/api/openapi.json`, `docs/important/panel-api-v1.md` |
| P2 | Wizard shell in the Go console (assets, modal guard, autosave client) | P1 | M/L | DONE | 2026-12-31 · `go test -count=1 ./web/...` ok (`web` 2.755s, `web/i18n` 0.283s; new `wizard_shell_test.go`); `npx jest tests/goConsoleWizardShell.test.js` 21/21 pass + full `npx jest --runInBand --forceExit` 259 suites / 2092 tests pass; `i18n-check.js --system go-web` and full audit exit 0; drift/kit/version checks exit 0; manual in-app browser check on live `CONSOLE_UI=go PANEL_UI=go` console (login, modal contract + focus trap, validation, summary diff, close-guard cases, draft debounce/step/close/Esc save + restore without secrets, cancel/complete draft delete, critical re-auth wrong→correct password + complete) PASS; key files: `web/assets/js/wizard.js`, `web/assets/css/wizard.css`, `web/templates/layouts/app.html`, `web/render.go`, `web/i18n/*.json`, `web/wizard_shell_test.go`, `web-nodejs/tests/goConsoleWizardShell.test.js` |
| P3 | Deployment Center page, pinned sidebar button, `/setup` redirect | P1, P2 | M | DONE | 2026-12-31 · `go test -count=1 ./web/... ./api/...` ok (`web` 2.529s, `web/i18n` 0.350s, `api` 118.639s; new `web/deployment_page_test.go`); `npx jest --runInBand --forceExit` 260 suites / 2104 tests pass (new `tests/goConsoleDeploymentCenter.test.js`); `i18n-check.js --system go-web` + `--system web-nodejs` exit 0; drift/kit/version checks exit 0; manual in-app browser check on live `CONSOLE_UI=go PANEL_UI=go` console (:5505, fresh SQLite): pinned button in footer above user box with active/aria-current, 5 boxes/grid, status badges Not configured/Draft/Done, box+button modal open/close (close button/Esc/backdrop guard), deep link `?wizard=security`, unknown id notice, `/setup` → `/deployment?wizard=first-start` + modal; Node optional link via `GO_CONSOLE_URL`; key files: `web/pages.go`, `web/handler.go`, `web/templates/pages/deployment.html`, `web/templates/partials/sidebar.html`, `web/assets/js/deployment.js`, `web/assets/css/deployment.css`, `web/assets/css/ux35.css`, `web-nodejs/views/partials/ux35-sidebar.ejs`, `web-nodejs/config/config.js`, `web/deployment_page_test.go` |
| P4 | Navigation state: unconfigured badges, hidden tabs, upgrade notice | P1, P3 | M | DONE | 2026-12-31 · `go test -count=1 ./web/... ./api/... ./db/...` ok (web 2.811s, web/i18n 0.292s, api 127.883s, db 38.785s; new `web/nav_state_test.go`, `api/deployment_detection_test.go`, `web-nodejs/tests/goConsoleNavigationState.test.js`); full Jest 261 suites / 2112 tests pass; i18n audits go-web + web-nodejs exit 0; version verify + kit check exit 0; manual browser check on live `CONSOLE_UI=go PANEL_UI=go` console (:5515): unconfigured markers, fresh instance skips notice, existing-instance banner + ack, hide/restore tab, hidden direct URL still opens; key files: `api/deployment_detection.go`, `api/deployment_registry.go`, `api/deployment_handlers.go`, `api/panel_viewer.go`, `web/nav.go`, `web/viewer.go`, `web/pages.go`, `web/render.go`, `web/templates/partials/sidebar.html`, `web/templates/partials/deployment_notice.html`, `web/templates/layouts/app.html`, `web/assets/js/deployment.js`, `web/assets/js/console.js`, `web/assets/css/ux35.css`, `web/assets/css/deployment.css`, `web/i18n/*.json` |
| P5 | First-start onboarding wizard + auto-open trigger | P2, P3, P4 | M | DONE | 2026-12-31 · `go test -count=1 ./web/... ./api/... ./db/...` ok (web 3.392s, web/i18n 0.281s, api 131.579s, db 40.692s; new `api/deployment_first_start_test.go` fresh-marker matrix + skip/complete/cross-account + endpoint-manifest assertions, new `web/first_start_test.go` assets/card/locale contracts); full Jest 262 suites / 2125 tests pass (new `web-nodejs/tests/goConsoleFirstStart.test.js`); i18n audits go-web + web-nodejs exit 0; drift/kit/version checks exit 0; manual in-app browser check on live `CONSOLE_UI=go PANEL_UI=go` console (:5525, fresh SQLite): auto-open on fresh admin login, skip→per-account snooze (card + hub snoozed item stay), resume from card with restored draft, TOTP setup panel, server keys/QR step, final step grouped-change preview with per-section "Edytuj" jump buttons (always-visible summary aside removed after operator feedback), apply via existing endpoints, completion per instance, deep link, second admin login without auto-open seeing completed; key files: `api/deployment_detection.go`, `api/deployment_registry.go`, `api/deployment_handlers.go`, `api/panel_viewer.go`, `web/viewer.go`, `web/pages.go`, `web/templates/layouts/app.html`, `web/templates/pages/dashboard.html`, `web/assets/js/first_start.js`, `web/assets/css/first_start.css`, `web/assets/js/deployment.js`, `web/assets/js/wizard.js`, `web/assets/css/wizard.css`, `web/i18n/*.json`, `api/deployment_first_start_test.go`, `web/first_start_test.go`, `web-nodejs/tests/goConsoleFirstStart.test.js` |
| P6 | Access security wizard + Settings entry | P2, P3 | M | DONE | 2026-12-31 · `go test -count=1 ./web/... ./api/...` ok (web 3.079s, web/i18n 0.310s, api 123.375s; new `api/deployment_security_test.go` endpoint-manifest/secret-draft/re-auth/audit tests, new `web/security_wizard_test.go` asset/page/locale contracts); full Jest 263 suites / 2134 tests pass (new `web-nodejs/tests/goConsoleSecurityWizard.test.js`); i18n audits go-web + web-nodejs exit 0; drift/kit/version checks exit 0; manual in-app browser check on live `CONSOLE_UI=go PANEL_UI=go` console (:5536, fresh SQLite): hub box, deep link and Settings Security card button open the same modal; enrollment mode/rich approve/tag picker, TOTP setup/status/policy, client session expiry/sliding/max steps; grouped summary with "Edytuj" jump buttons; invalid `0` days blocked; critical re-auth wrong→correct password; apply via existing endpoints; TOTP secret/code absent from server draft; recovery codes shown once; audit trail reauth/enrollment/config/TOTP/completion; hub badge "Gotowe" after close; key files: `web/assets/js/security_wizard.js`, `web/assets/css/security_wizard.css`, `web/pages.go`, `web/templates/pages/settings.html`, `web/render.go`, `web/i18n/*.json`, `config/registry_catalog.go`, `docs/important/settings-catalog.md`, `api/deployment_registry.go`, `api/deployment_detection.go`, `api/panel_settings_handlers.go`, `api/deployment_security_test.go`, `web/security_wizard_test.go`, `web-nodejs/tests/goConsoleSecurityWizard.test.js` |
| P7 | Email & notifications wizard + Settings entry | P2, P3 | M | DONE | 2026-12-31 · `go test -count=1 ./web/... ./api/...` ok (web 3.664s, web/i18n 0.334s, api 159.705s; new `api/deployment_email_test.go` endpoint-manifest/draft-secret/masking/re-auth/test/audit tests with fake SMTP server, new `web/email_wizard_test.go` asset/page/locale contracts); targeted Jest `tests/goConsoleEmailWizard.test.js` 11/11 pass; i18n audits go-web + web-nodejs exit 0; drift/kit/version checks exit 0; manual in-app browser check on live `CONSOLE_UI=go PANEL_UI=go` console (:5547, fresh SQLite, fake SMTP :25250): hub box, deep link and Settings Email card button open the same modal; notifications + SMTP steps with none/STARTTLS/TLS, validation, draft without password, saved-password hint, send-test with re-auth save + test endpoint and real SMTP delivery, grouped summary with masked secret row, critical re-auth wrong→correct, apply via existing endpoints, hub badge "Gotowe", readback has_password kept when password left blank/masked, audit reauth/config_changed mail.smtp/completion without secret; key files: `web/assets/js/email_wizard.js`, `web/assets/css/email_wizard.css`, `web/pages.go`, `web/templates/pages/settings.html`, `web/render.go`, `web/i18n/*.json`, `internal/mail/mail.go`, `api/panel_settings_handlers.go`, `api/deployment_registry.go`, `api/deployment_email_test.go`, `web/email_wizard_test.go`, `web-nodejs/tests/goConsoleEmailWizard.test.js` |
| P8 | Updates & backup wizard + Settings entry | P2, P3 | S/M | DONE | 2026-12-31 · `go test -count=1 ./web/... ./api/...` ok (web 3.908s, web/i18n 0.287s, api 130.452s; new `api/deployment_updates_backup_test.go` endpoint-manifest/draft-secret/re-auth/apply/backup-create/audit/Docker tests, new `web/updates_backup_test.go` asset/page/locale contracts); full Jest 265 suites / 2155 tests pass (new `tests/goConsoleUpdatesBackupWizard.test.js` 10/10); i18n audits go-web + web-nodejs exit 0; drift/kit/version checks exit 0; manual check with real headless Chromium on live `CONSOLE_UI=go PANEL_UI=go` console: non-Docker flow (:5558, fresh SQLite, hub box/deep link/Settings card, validation, draft, backup-now file+list+audit, summary, re-auth wrong→correct, apply, readback, hub badge "Gotowe") and Docker-detected flow (:5559, `BETTERDESK_RUNNING_IN_CONTAINER=true` simulated, guidance + disabled channel + server 400 `docker_image_channel`, backup-only apply) PASS; key files: `config/registry_catalog.go`, `docs/important/settings-catalog.md`, `api/settings_registry_handlers.go`, `api/updater_handlers.go`, `api/controlplane_handlers.go`, `audit/logger.go`, `web/assets/js/updates_backup.js`, `web/assets/css/updates_backup.css`, `web/pages.go`, `web/templates/pages/settings.html`, `web/i18n/*.json`, `api/deployment_updates_backup_test.go`, `web/updates_backup_test.go`, `web-nodejs/tests/goConsoleUpdatesBackupWizard.test.js` |
| P9 | Managed-instance backend: capabilities, plan/apply, hostd allow-list, `betterdesk` permissions | P1, P0 | L | DONE | 2026-12-31 — `go test ./api/... ./internal/hostops/... ./cmd/hostd/... ./hostexec/...` ok; installer dry-runs (`scripts/test-hostd-managed-instance.sh`, `scripts/test-installer-safety.ps1`, `bash -n`, `sh -n`) pass; real Windows harness with `hostd.exe` + `betterdesk-server.exe` panel executed capabilities → plan → elevation gate → apply → real restart failure → rollback, with timestamped backups and audit verified; key files `internal/hostops/instance.go`, `cmd/hostd/instance.go`, `hostexec/instance.go`, `api/panel_instance_handlers.go`, installers, `docs/important/installer-contract.md`, `docs/important/panel-api-v1.md`, `docs/important/betterdesk-update-flow.md` |
| P10 | Managed-instance wizard UI + Docker adapter | P2, P3, P9 | L | DONE | 2026-12-31 · `go test -count=1 ./web/... ./api/... ./internal/hostops/... ./cmd/hostd/... ./hostexec/...` ok (web 4.232s, web/i18n 0.303s, api 135.694s, hostops/hostd/hostexec ok; new `api/deployment_managed_instance_test.go`, `web/managed_instance_test.go`); Jest `tests/goConsoleManagedInstanceWizard.test.js` 12/12; i18n audits go-web + web-nodejs exit 0; asset drift + version verify exit 0; real headless Chromium checks against real `betterdesk-server.exe` (bare-metal with real `hostd.exe` named pipe + real writes/backups; Docker-detected via simulated env marker + real mounted-config writes/backup; plus no-config guidance-only) PASS; key files: `betterdesk-server/api/panel_instance_docker.go`, `api/panel_instance_handlers.go`, `api/deployment_registry.go`, `web/assets/js/managed_instance.js`, `web/assets/css/managed_instance.css`, `web/pages.go`, `web/templates/pages/server_management.html`, `web/i18n/*.json`, docs |
| P11 | Small Node-only screens & deep links on Go APIs | P0 | M | DONE | 2026-12-31 · `go test -count=1 ./web/... ./api/...` ok (web 4.106s, web/i18n 0.301s, api 134.483s; new `web/p11_pages_test.go`, `api/p11_handlers_test.go`); `i18n-check.js --system go-web`, asset drift and `bump-version.js --verify` exit 0; live `CONSOLE_UI=go PANEL_UI=go` Chromium check (:35001, fresh SQLite + seeded release/configured Windows dir, admin/viewer/plain/anon sessions): `/account/passwords` save+reveal+remove, `/cross-platform` all tabs + 3 APIs, `/browser-agent` public standalone + invalid enroll, `/portal` cards/downloads/installers API, deep links + redirects + 403 role gates PASS (38 checks); key files: `web/p11_routes.go`, `web/templates/pages/{account_passwords,cross_platform,browser_agent,downloads_portal}.html`, `web/assets/{js,css}/{account-passwords,cross-platform,browser-agent,browser-agent-sw,portal}.*`, `api/cross_platform_handlers.go`, `api/portal_handlers.go`, `internal/portalreleases/portalreleases.go`, `web/i18n/*.json`, `web/testdata/console_closure_matrix.json`, `docs/api/openapi.json` |
| P12 | `/inventory` port (Go backend + page) | P0 | M/L | DONE | 2027-01-02 · `go test -count=1 ./web/... ./api/... ./db/...` ok (web 5.706s, web/i18n 0.372s, api 153.246s, db 42.681s; new `db/inventory_test.go`, `api/inventory_handlers_test.go`, `web/inventory_page_test.go`; Postgres cases skip locally without `BETTERDESK_TEST_POSTGRES_DSN`); `i18n-check.js --system go-web` exit 0 (27 locales, 6015-key baseline, 0 missing), `sync-console-kit.js --check` exit 0; live `CONSOLE_UI=go PANEL_UI=go` Chromium check (:5612, fresh SQLite + seeded `device_inventory`/`device_telemetry` rows): list/stats, search, detail modal sections/meters, `?device=` deep link, collect POST 202 + toast + queued `collect.hardware` row, missing-device message, peer-list fallback PASS (38/38 checks); key files: `db/inventory.go`, `db/inventory_sqlite.go`, `db/inventory_postgres.go`, `api/inventory_handlers.go`, `web/templates/pages/inventory.html`, `web/assets/js/inventory.js`, `web/assets/css/inventory.css`, `web/pages.go`, `web/handler.go`, `web/render.go`, `web/i18n/*.json`, `web/testdata/console_closure_matrix.json`, `docs/api/openapi.json` |
| P13 | `/languages` port (Go backend + page) | P0 | M/L | TODO | |
| P14 | `/toolkit` port (Go backend + page) | P0 | M | TODO | |
| P15 | `/attestation` + `/server-attestation` port | P0 | L | TODO | |
| P16 | `/resource-control` port | P0 | M | TODO | |
| P17 | `/cdap-studio` port (+ CDAP sub-routes/deep links) | P0 | L | TODO | |
| P18 | `/client-builds` screen + panel APIs in Go | P0 | L | TODO | |
| P19 | `/generator` + agent builds integration in Go | P0, P18 | L | TODO | |
| P20 | `/quick-support` port | P0 | L | TODO | |
| P21 | Chat attachments/search + commercialization email APIs to Go | P0 | M | TODO | |
| P22 | Host operations closure: backup restore, PTY terminal, raw config | P0, P9 | L | TODO | |
| P23 | Single-writer data ownership closure | P11–P22 | M/L | TODO | |
| P24 | Default console cutover to Go (flags, installers, Docker, docs) | P11–P23 | M | TODO | |
| P25 | Final verification on test host, documentation, release readiness | P24 | S/M | TODO | |
| P26 | Performance baseline, profiling harness, stability guardrails | — | S/M | TODO | |
| P27 | Database tuning & query efficiency (SQLite + PostgreSQL, non-invasive) | P26 | M/L | TODO | |
| P28 | Signal server hot-path optimization & stability | P26 | M/L | TODO | |
| P29 | Relay, HTTP API and background worker efficiency | P26 | M | TODO | |
| P30 | Stability & observability hardening (timeouts, leaks, soak) | P26 | M | TODO | |
| P31 | Storage growth, retention and maintenance | P27 | M | TODO | |
| P32 | Cluster stage-1 publication readiness (tests, fixes, docs) | — | M/L | TODO | |
| P33 | Cluster stage 2a: shared device presence & cross-instance signal forwarding | P32 | L | TODO | |
| P34 | Cluster stage 2b: relay scaling (shared/steered relay authorization) | P33 | L | TODO | |
| P35 | Cluster stage 2c: shared artifact storage & final HA verification | P34 | L | TODO | |
| P36 | BetterDesk Next performance & cluster release gate | P26–P35 | M | TODO | |
| P37 | Interface, backend and script standardization | — | M/L | TODO | |

---

## 6. Phases and copy-paste prompts

> Each prompt is written for a fresh chat. Paste everything inside the fenced block.

### P0 — Audit, closure matrix lock, parity tracker

**Status:** DONE (2026-12-31) — verified Node page inventory (62 routes: 29 go, 7 node-deferred, 10 node-only-to-port, 9 redirect, 7 carve-out) in plan §3.2; closure tracker fixture + tests in `betterdesk-server/web/testdata/console_closure_matrix.json` and `betterdesk-server/web/closure_tracker_test.go`; endpoint map in §7; baseline tests in §8 (`go test -count=1 ./web/... ./api/...` exit 0, `npm test` 258 suites/2071 tests pass, 0 failures).
**Depends on:** —
**Size:** S/M

**Goal:** Turn the static snapshot in section 3 into an exact, code-verified inventory and add an automated tracker so no Node page/API is silently forgotten.

**Scope:**
- Verify every row of the closure matrix (sections 3.2 and 3.3) against the actual code: enumerate Node page routes (path, auth/permission, view, API calls) and compare with the Go `consolePages` registry and Go API route manifest; flag anything inaccurate in this plan and update the plan tables with the verified list.
- Confirm the exact status of: `/downloads-portal`, `/browser-agent` auth, `/login-reset`, `/desktop-login`, `/lab`, `/tenants`, `/organizations/:id`, `/cdap/devices*`, `/setup`; whether Node `panel-access` routes still have unique behaviour not in Go (`client_feature_policies`); whether Go already covers `/api/system/files`, `/api/panel/client-builds*`, quick-support APIs; the exact existing settings endpoints for enrollment, client sessions, TOTP, SMTP, updates, backup, branding, server config.
- Add an automated closure tracker: a fixture/test that lists every Node-rendered page route with a classification (`go`, `node-deferred`, `node-only-to-port`, `redirect`, `permanent-node-carveout`) and fails if a Node page route exists that is neither served by Go nor classified. As later phases port pages, entries flip to `go`; the permanent set must stay limited to the agreed carve-outs.
- Record baseline test results (`go test ./...` targeted packages in `betterdesk-server`, `npm test` in `web-nodejs`, note pre-existing failures).

**Acceptance criteria:**
- [x] Plan section 3 tables updated with verified facts (no guessed rows).
- [x] Closure tracker test exists, passes today, and will fail if an unclassified Node page route appears.
- [x] The exact endpoint map for the 4 first-release wizards and managed instance is recorded in this plan (section 7).
- [x] Baseline test results recorded at the bottom of this plan.

**Verification:**
- `cd betterdesk-server && go test ./web/... ./api/...` (and the new tracker test).
- `cd web-nodejs && npm test` (record pre-existing failures).
- Manually diff Node route list against tracker fixture.

**Prompt:**

```text
You are working in the BetterDesk repository (F:\GitHub\BetterDesk, branch dev). Read AGENTS.md and docs/important/deployment-center-and-go-console-closure-plan.md, then execute ONLY phase P0 — Audit, closure matrix lock, parity tracker.

Goal: turn the plan's static inventory (sections 3.2 and 3.3) into a code-verified closure matrix and add an automated tracker test.

Tasks:
1. Enumerate every Node console page route from web-nodejs/routes (path, auth/permission, EJS view, API endpoints it calls). Compare with betterdesk-server/web/pages.go consolePages and the Go API route manifest. Verify each row in the plan tables and update the plan where the code differs.
2. Confirm status of: /downloads-portal, /browser-agent auth, /login-reset, /desktop-login, /lab, /tenants, /organizations/:id, /cdap/devices*, /setup; Node panel-access routes vs Go /api/panel/access/*; Go coverage of /api/system/files, /api/panel/client-builds*, quick-support endpoints; existing Go endpoints for enrollment, client sessions, TOTP, SMTP, updates, backup, branding, server config. Record the verified endpoint map for the 4 first-release wizards and managed instance in section 7 of the plan.
3. Add a closure tracker fixture/test (Go and/or Node as appropriate) classifying each Node page route as go | node-deferred | node-only-to-port | redirect | permanent-node-carveout. It must fail when a Node page route is neither served by Go nor classified.
4. Run and record baseline tests (cd betterdesk-server && go test ./web/... ./api/...; cd web-nodejs && npm test; note pre-existing failures) at the bottom of the plan.

Constraints: follow AGENTS.md and .cursor/rules; repository artifacts in English; reply to the user in Polish; work on dev; do not bump versions; leave unrelated dirty files untouched; when the phase is complete, commit and push the phase changes to dev so the worktree is free for the next prompt (include the supporters Thanks: trailer from AGENTS.md).

Completion protocol (mandatory):
- Run the verification and fix failures.
- Only when every acceptance criterion passes, update docs/important/deployment-center-and-go-console-closure-plan.md: change phase P0 status to DONE in the status table (date, short evidence: tests run + result, key files) and change its Status line.
- If blocked or incomplete, keep the status TODO and write down what remains.
- Commit and push the completed phase changes to dev (with the supporters Thanks: trailer from AGENTS.md) so the worktree is free for the next prompt; leave unrelated dirty files untouched.
- End your reply with: (a) completion report — scope, changed files, tests actually run and their results, environment used, known limitations, dependency state; (b) the ready-to-paste prompt for phase P1 copied from this plan (or a continuation prompt for P0 if unfinished).
```

---

### P1 — Wizard state backend, drafts, re-auth, notices, nav prefs API

**Status:** DONE (2026-12-31) — `deployment_wizard_state`, `deployment_wizard_drafts`, `panel_nav_prefs`, `panel_notice_acks` and `go_console_sessions.elevated_until` on SQLite + PostgreSQL (new + upgrade tests in `betterdesk-server/db/deployment_test.go`; Postgres tests gated by `BETTERDESK_TEST_POSTGRES_DSN`); 7 `routereg` panel endpoints with server-side wizard registry, schema/secret/size-filtered drafts, password/TOTP re-auth with 5-min elevation + `requireElevation`, per-account nav prefs and notice acks, audit events; `go test -count=1 ./db/... ./api/... ./web/...` ok incl. route/OpenAPI drift tests (`docs/api/openapi.json`, route golden, `docs/important/panel-api-v1.md` updated).
**Depends on:** P0
**Size:** M/L

**Goal:** Persistence and API foundation for the Deployment Center (no UI yet).

**Scope:**
- DB: add `deployment_wizard_state`, `deployment_wizard_drafts`, `panel_nav_prefs`, `panel_notice_acks` (SQLite + PostgreSQL paired implementations in `betterdesk-server/db`), plus `elevated_until` on the Go console session store. Migration/upgrade tests for both engines.
- API (class `panel`, `routereg`): `GET /api/panel/deployment/state`, `PUT/DELETE /api/panel/deployment/wizards/{id}/draft`, `POST /api/panel/deployment/wizards/{id}/complete`, `POST /api/panel/session/reauth`, `PUT /api/panel/nav/prefs`, `POST /api/panel/notices/{key}/ack`.
- Server-side wizard registry metadata in Go (ids: `first-start`, `security`, `email`, `updates-backup`, `managed-instance`; titles/descriptions i18n keys; page links; critical flag; draft schema with secret-field exclusion). Draft save validates wizard id, filters payload to the schema, caps size, strips secrets.
- Re-auth: verify current password or TOTP code using existing auth primitives; on success set `elevated_until = now + 5 min` on the session; helper `requireElevation` used by critical endpoints (defined now, consumed in P6–P10).
- Permissions and audit: hub state requires `server.config`; re-auth requires signed-in account; completions/prefs/notices are per account or per instance as specified; audit events for completion, re-auth, nav pref and notice changes (no secrets in payloads).
- Update route manifest/OpenAPI (`docs/api/openapi.json` if affected), `docs/important/panel-api-v1.md`, i18n keys if any server messages are translated.

**Acceptance criteria:**
- [x] Tables exist on new DB and upgraded DB for SQLite and PostgreSQL with tests.
- [x] All endpoints have auth/permission/CSRF/ID validation tests; draft secrets never stored (test with a password field).
- [x] Re-auth sets elevation TTL and expires correctly; wrong password/TOTP rejected and rate-limited as existing login paths.
- [x] Registry metadata drives the state response (status, draft, configured flag placeholder, hidden pages, notices).

**Verification:**
- `cd betterdesk-server && go test ./db/... ./api/... ./web/...` including new handler/DB tests.
- `go test ./api -run TestOpenAPI` (or the repo's drift test) after route additions.

**Prompt:**

```text
You are working in the BetterDesk repository (F:\GitHub\BetterDesk, branch dev). Read AGENTS.md and docs/important/deployment-center-and-go-console-closure-plan.md, then execute ONLY phase P1 — Wizard state backend, drafts, re-auth, notices, nav prefs API.

Build the backend foundation described in plan section 4.2 and 4.3:
- SQLite+PostgreSQL tables: deployment_wizard_state, deployment_wizard_drafts, panel_nav_prefs, panel_notice_acks; add elevated_until to the Go console session store; upgrade-path tests for both engines.
- routereg panel endpoints: GET /api/panel/deployment/state, PUT and DELETE /api/panel/deployment/wizards/{id}/draft, POST /api/panel/deployment/wizards/{id}/complete, POST /api/panel/session/reauth, PUT /api/panel/nav/prefs, POST /api/panel/notices/{key}/ack.
- Server-side wizard registry metadata (ids: first-start, security, email, updates-backup, managed-instance) with i18n keys, page link, critical flag, draft schema and secret-field exclusion; draft payloads filtered to schema, size-capped, secrets never stored.
- Re-auth by current password or TOTP using existing auth primitives; sets ~5 min session elevation; provide a shared elevation guard for critical endpoints.
- Permission/CSRF tests, audit events, route manifest/OpenAPI updates, panel-api-v1.md update.

Constraints: follow AGENTS.md and .cursor/rules; repository artifacts in English; reply to the user in Polish; work on dev; do not bump versions; leave unrelated dirty files untouched; when the phase is complete, commit and push the phase changes to dev so the worktree is free for the next prompt (include the supporters Thanks: trailer from AGENTS.md).

Completion protocol (mandatory):
- Run real verification: cd betterdesk-server && go test ./db/... ./api/... ./web/... plus the OpenAPI/route drift tests; fix failures.
- Only when every acceptance criterion passes, update docs/important/deployment-center-and-go-console-closure-plan.md: change phase P1 status to DONE in the status table (date, short evidence: tests run + result, key files) and change its Status line.
- If blocked or incomplete, keep the status TODO and write down what remains.
- Commit and push the completed phase changes to dev (with the supporters Thanks: trailer from AGENTS.md) so the worktree is free for the next prompt; leave unrelated dirty files untouched.
- End your reply with: (a) completion report — scope, changed files, tests actually run and their results, environment used, known limitations, dependency state; (b) the ready-to-paste prompt for phase P2 copied from this plan (or a continuation prompt for P1 if unfinished).
```

---

### P2 — Wizard shell in the Go console (assets, modal guard, autosave client)

**Status:** DONE (2026-12-31) — `wizard.js`/`wizard.css` embedded in the Go console shell with `window.BetterDeskWizard` (`openModal`, steps, validation, summary diff step, apply, Esc/close guard, focus trap, aria-modal, `.modal-overlay` + `hidden` + `open`), debounced draft autosave/restore/delete against the P1 Deployment Center API (secrets stripped client-side + `"Enter again"` hint, localStorage fallback only on request failure), and critical re-auth prompt via `POST /api/panel/session/reauth`; `wizard.*`/`deployment.*` keys added to `en.json` and all 26 other locales (nested, leaf-key parity). Verification: `cd betterdesk-server && go test -count=1 ./web/...` ok (new `wizard_shell_test.go` asset/render/UI-kit/i18n contract tests); `npx jest tests/goConsoleWizardShell.test.js` 21/21 + full `npx jest --runInBand --forceExit` 259 suites / 2092 tests pass; `i18n-check.js --system go-web` + full audit, `check-console-asset-drift.js`, `sync-console-kit.js --check`, `bump-version.js --verify` all exit 0; manual browser check on live Go console recorded below.
**Depends on:** P1
**Size:** M/L

**Goal:** Port and harden the wizard modal framework in the Go console asset tree, including close protection and draft autosave.

**Scope:**
- Add `wizard.js` and `wizard.css` to `betterdesk-server/web/assets/` (port from Node `web-nodejs/public/js/wizard.js` / `public/css/wizard.css`; keep `console-kit.css` controls), included globally in the Go app shell. Expose `window.BetterDeskWizard` (`openModal`, steps, validation, summary, apply, close, `esc`, `t`).
- Modal contract: `.modal-overlay` + `hidden` + `open` class, focus trap, aria-modal, Esc handled without accidental loss (autosave), explicit close button. **Close guard:** backdrop closes only when both pointerdown and click end on the backdrop; ignore when a text selection started inside the modal and ended outside; selection non-empty check; ignore drags. Extract the decision logic into a pure testable function and cover it with automated tests; add a manual browser check note.
- Draft autosave client: debounced save on input/change (~400–600 ms), on step change and on close; restore on open via `GET /api/panel/deployment/state`; delete on completion/cancel; "Draft saved" status; never auto-fills masked/secret fields (shows "enter again"); localStorage fallback queue only on request failure.
- Summary step helper: initial vs final diff rows; critical-flag re-auth prompt component calling `POST /api/panel/session/reauth` when a wizard/action is critical.
- i18n: add `wizard.*` and shared `deployment.*` keys to `betterdesk-server/web/i18n/en.json` and mirror leaf keys to all locales; nested objects only.
- Tests: asset presence in Go render tests, UI-kit contract regression (default-hidden overlays), pure close-guard and autosave timing tests (jsdom or Node test harness available in repo).

**Acceptance criteria:**
- [x] Wizard shell renders and navigates steps in the Go console using only console-kit controls.
- [x] Backdrop close guard prevents accidental close on text selection drag; test covers pointerdown-inside/click-outside.
- [x] Draft autosave/restore works with P1 API (including partial wizard); secrets are not auto-filled.
- [x] Critical action triggers re-auth prompt; i18n test passes for all locales.

**Verification:**
- `cd betterdesk-server && go test ./web/...`
- JS tests for close-guard + autosave (run with the repo's JS test runner).
- Manual browser check on a running Go console (temporary demo modal) — record steps and result.

**Manual browser check (2026-12-31, Windows host, temporary binary + fresh SQLite outside the repo, `CONSOLE_UI=go PANEL_UI=go`, console :5505, API :25050, in-app browser):**
- Logged in as `admin`; dashboard shell exposed `window.BetterDeskWizard` and injected Polish `wizardI18n` (`apply` = "Zastosuj ustawienia").
- Opened temporary demo modal (wizard id `security`, critical, 2 steps + auto summary step): overlay `modal-overlay wizard-overlay open`, `hidden=false`, `role=dialog`, `aria-modal=true`, `aria-labelledby` → title; focus moved to step title; Tab/Shift+Tab wrapped across 5 focusables; next label localized ("Dalej").
- Required validation blocked advance and showed "Wybierz tryb rejestracji"; after selecting `managed` + TOTP checkbox, step 2 opened and step-change save fired.
- Debounced input save showed "Szkic zapisany"; server draft (`GET /api/panel/deployment/state`) held `{enrollment_mode, require_totp_admins, client_session_expiry_days}` with no `admin_password` (secret kept in memory only).
- Summary step rendered old→new diff rows, secret row as "Zmienione (ukryte)", modal text contained no secret value; Apply label "Zastosuj ustawienia".
- Close guard: non-empty text selection inside + pointerdown inside/pointerup+click on backdrop, pointerdown inside + click outside, and 85px backdrop drag all left the modal open; pointerdown+pointerup+click on backdrop closed it, removed it from DOM, set `hidden=true`, removed `open`, and persisted the draft.
- Reopened modal: "Szkic przywrócony", restored values pre-filled, `admin_password` empty and hint "Wpisz ponownie ze względów bezpieczeństwa" shown (`state.admin_password` absent).
- Critical apply opened re-auth prompt ("Potwierdź swoją tożsamość", focus on password): empty submit showed "To pole jest wymagane."; wrong password got 403 → localized failure message + cleared field; correct password → `POST /api/panel/session/reauth` 200 → apply + `POST .../security/complete` 200 → done screen, `DELETE .../security/draft` 200; state showed `completed: true`, `draft: null`, log audit `panel_session_reauth` / `deployment_wizard_completed`.
- Second demo (`email`): typed host, debounce saved, `Escape` closed with hidden/open cleanup and draft persisted; reopened restored value + "Szkic przywrócony"; Cancel button sent `DELETE .../email/draft` 200 and state returned `draft: null`, `status: not_started`.
- Screenshot capture was unavailable because the in-app browser surface was hidden; structural/AX/network/DOM assertions and server audit log were recorded instead.

**Prompt:**

```text
You are working in the BetterDesk repository (F:\GitHub\BetterDesk, branch dev). Read AGENTS.md and docs/important/deployment-center-and-go-console-closure-plan.md, then execute ONLY phase P2 — Wizard shell in the Go console.

Port and harden the wizard modal framework in betterdesk-server/web/assets (wizard.js, wizard.css, wired globally in the Go console shell), following the modal contract (.modal-overlay + hidden + open class, focus trap, aria-modal) and console-kit.css controls. Implement: steps, validation, summary diff step, apply, Esc/close handling, and the close guard (backdrop closes only when pointerdown and click both happen on the backdrop; selecting text inside and releasing outside must not close; extracted pure testable logic + automated tests). Implement draft autosave/restore against the P1 API (debounced input/step/close save, restore on open, delete on completion/cancel, "Draft saved" indicator, never pre-fill secret fields, localStorage fallback only on request failure). Add the critical-change re-auth prompt calling POST /api/panel/session/reauth. Add wizard.* and deployment.* i18n keys to en.json and mirror all locale leaf keys (nested objects). Add Go render/asset and UI-kit contract tests plus JS tests for close guard and autosave.

Constraints: follow AGENTS.md and .cursor/rules; repository artifacts in English; reply to the user in Polish; work on dev; do not bump versions; leave unrelated dirty files untouched; when the phase is complete, commit and push the phase changes to dev so the worktree is free for the next prompt (include the supporters Thanks: trailer from AGENTS.md).

Completion protocol (mandatory):
- Run real verification: cd betterdesk-server && go test ./web/...; run the JS tests; run the repo i18n/locale checks; perform and record the manual browser check on a running Go console.
- Only when every acceptance criterion passes, update docs/important/deployment-center-and-go-console-closure-plan.md: change phase P2 status to DONE in the status table (date, short evidence: tests run + result, key files) and change its Status line.
- If blocked or incomplete, keep the status TODO and write down what remains.
- Commit and push the completed phase changes to dev (with the supporters Thanks: trailer from AGENTS.md) so the worktree is free for the next prompt; leave unrelated dirty files untouched.
- End your reply with: (a) completion report — scope, changed files, tests actually run and their results, environment used, known limitations, dependency state; (b) the ready-to-paste prompt for phase P3 copied from this plan (or a continuation prompt for P2 if unfinished).
```

---

### P3 — Deployment Center page, pinned sidebar button, `/setup` redirect

**Status:** DONE (2026-12-31) — `/deployment` registered in `pages.go` (section `settings` → `server.config`, 37th page); template/JS/CSS render the wizard grid from `GET /api/panel/deployment/state` with icon, title, description, status badge (Not configured/Draft/Done), Open wizard (shared P2 `window.BetterDeskWizard.openModal` via a `registerWizard` opener registry; default overview step navigates to `page_link`), Go to tab link, Continue draft indicator, Hidden tabs placeholder, load-error/retry and unknown-wizard notice; `?wizard=<id>` deep link opens after load; `/setup` redirects (302) to `/deployment?wizard=first-start` (login/403/405 gating). Pinned sidebar button in `templates/partials/sidebar.html` inside `.ux35-sidebar-footer` directly above `.ux35-sidebar-user`, gated by `server.config`, active + `aria-current` on `/deployment`; `.ux35-sidebar-deploy` rule mirrored in both `ux35.css` trees. Node console shows only an optional sidebar link to `$GO_CONSOLE_URL/deployment` (config/env/`.env.example`, permission-gated, new tab; no `/deployment` route in Node). i18n: `nav.deployment` in both consoles + 7 `deployment.*` keys in all 27 Go locales (translations, leaf parity). Verification: `go test -count=1 ./web/... ./api/...` ok; full Jest 260 suites / 2104 tests pass; Go+Node i18n audits, asset drift, kit sync and version verify exit 0; manual browser check recorded below.
**Depends on:** P1, P2
**Size:** M

**Goal:** The visible hub: `/deployment` page with a grid of wizard boxes and the pinned sidebar button above the user box.

**Scope:**
- Register `/deployment` in `pages.go` (section `settings`, permission `server.config`; add a `Perm` gate if the page layer needs it — keep tests), template `templates/pages/deployment.html`, `assets/js/deployment.js`, `assets/css/deployment.css`.
- Grid of clickable boxes rendered from `GET /api/panel/deployment/state`: icon, title, description, status badge (Not configured / Draft / Done), action "Open wizard" (opens P2 modal), link "Go to tab" for configured features, "Continue draft" indicator left over from saved drafts. Sections for hidden tabs restore placeholder (filled in P4).
- Pinned sidebar button in `web/templates/partials/sidebar.html` directly above the user footer box (not inside nav sections); active state on `/deployment`. Node console: optional small link to the Go console `/deployment` when available (no second hub).
- `/setup` route in Go: redirect to `/deployment?wizard=first-start` (and `/deployment` honors `?wizard=<id>` to open that modal after load when permitted).
- Deep link: `/deployment?wizard=<id>` opens the wizard modal; unknown wizard id ignored with message.
- i18n keys + locale mirroring; template/JS/CSS tests; page parity tests updated (registry count test in `web/page_parity_test.go` does not hardcode 36 once extended — adjust the expectation deliberately).

**Acceptance criteria:**
- [x] `/deployment` renders in Go console for admin with `server.config`; 403/redirect for users without the section as per existing page gating; boxes reflect state API.
- [x] Sidebar button appears above user box and is active on `/deployment`.
- [x] Clicking a box opens the wizard modal; `/deployment?wizard=<id>` deep link opens it; `/setup` redirects.
- [x] Tests updated and green; UI kit parity test passes.

**Verification:**
- `cd betterdesk-server && go test ./web/... ./api/...`
- Manual browser check on running Go console: login, sidebar button position, grid boxes, modal open/close, deep link, `/setup` redirect.

**Manual browser check (2026-12-31, Windows host, temporary binary + fresh SQLite outside the repo, `CONSOLE_UI=go PANEL_UI=go`, console :5505, API :25050, in-app browser, Polish locale):**
- Logged in as `admin`; `/deployment` rendered "Centrum wdrożeń" with 5 wizard boxes in a CSS grid (3 columns at 1227px viewport) from `GET /api/panel/deployment/state`: titles/descriptions/icons localized (Pierwsze uruchomienie, Bezpieczeństwo dostępu, E-mail i powiadomienia, Aktualizacje i kopie zapasowe, Zarządzana instancja), each with "Nie skonfigurowano" badge, "Otwórz kreator" button and "Przejdź do karty" link (`/settings?tab=auth`, `/settings?tab=email`, `/settings?tab=updates`, `/server-management`), plus "Ukryte karty" placeholder ("Brak ukrytych kart.").
- Pinned sidebar button: DOM/AX check confirmed `a.ux35-sidebar-deploy[href="/deployment"]` is the only deployment item, lives inside `.ux35-sidebar-footer` (not in `.ux35-sidebar-nav`), precedes `.ux35-sidebar-user` in DOM (`compareDocumentPosition` FOLLOWING), sits visually above it (link rect top/bottom 553–589px vs user 601–637px), and carries `active` + `aria-current="page"` on `/deployment`.
- Modal: clicking the first box button opened `modal-overlay wizard-overlay open` (`hidden=false`, `role=dialog`, `aria-modal=true`, computed `display:flex`) titled "Pierwsze uruchomienie" with overview step "Przegląd", description, "Nie skonfigurowano" badge, focus on `.wizard-step-title`, buttons close / Wstecz(disabled) / Anuluj / Przejdź do karty. Closed via the close button and via Escape (`overlays: 0`, overlay removed from DOM). Clicking the box title area (not the button) reopened the modal. Backdrop guard in the live modal: pointerdown inside dialog then pointerup+click on backdrop left the modal open; pointerdown+pointerup+click all on the backdrop closed it.
- State-driven grid: seeded via the browser session API (`PUT .../security/draft` 200, `POST .../first-start/complete` 200) and reloaded `/deployment`: Completed section showed `first-start` with badge "Gotowe"; Drafts section showed `security` with badge "Szkic" and "Kontynuuj szkic" indicator; To configure listed the remaining three with "Nie skonfigurowano".
- Deep links: `/deployment?wizard=security` auto-opened the modal "Bezpieczeństwo dostępu" (overview "Przegląd"); `/deployment?wizard=does-not-exist` opened no modal and showed the inline notice "Nieznany kreator."; `/setup` redirected to `/deployment?wizard=first-start` and auto-opened the "Pierwsze uruchomienie" modal.
- Note: the in-app browser surface was hidden, so screenshot capture and native pointer/key presses were unavailable; verification used AX snapshots, DOM/layout measurements, real fetch/network state and synthetic DOM events against the live server (the same constraint as the P2 check). Server was stopped and temporary files removed afterwards.

**Prompt:**

```text
You are working in the BetterDesk repository (F:\GitHub\BetterDesk, branch dev). Read AGENTS.md and docs/important/deployment-center-and-go-console-closure-plan.md, then execute ONLY phase P3 — Deployment Center page, pinned sidebar button, /setup redirect.

Implement /deployment in the Go console: pageDef entry (section settings, server.config gate), templates/pages/deployment.html, assets/js/deployment.js, assets/css/deployment.css. Render a grid of clickable boxes from GET /api/panel/deployment/state (icon, title, description, status badge Not configured/Draft/Done, Open wizard action opening the P2 modal, Go to tab link, resume-draft indicator). Add the pinned sidebar button in web/templates/partials/sidebar.html directly above the user info box (not inside nav sections), with active state on /deployment. Add /setup redirect to /deployment?wizard=first-start, and support /deployment?wizard=<id> deep links to open a wizard modal. Add an optional Node console link to the Go console /deployment when configured (no second hub). Add i18n keys and mirror locale leaf keys. Update page parity and contract tests and UI-kit tests.

Constraints: follow AGENTS.md and .cursor/rules; repository artifacts in English; reply to the user in Polish; work on dev; do not bump versions; leave unrelated dirty files untouched; when the phase is complete, commit and push the phase changes to dev so the worktree is free for the next prompt (include the supporters Thanks: trailer from AGENTS.md).

Completion protocol (mandatory):
- Run real verification: cd betterdesk-server && go test ./web/... ./api/...; run the locale/i18n checks; perform and record a manual browser check on a running Go console (sidebar button position above the user box, grid boxes, modal open/close, deep link, /setup redirect).
- Only when every acceptance criterion passes, update docs/important/deployment-center-and-go-console-closure-plan.md: change phase P3 status to DONE in the status table (date, short evidence: tests run + result, key files) and change its Status line.
- If blocked or incomplete, keep the status TODO and write down what remains.
- Commit and push the completed phase changes to dev (with the supporters Thanks: trailer from AGENTS.md) so the worktree is free for the next prompt; leave unrelated dirty files untouched.
- End your reply with: (a) completion report — scope, changed files, tests actually run and their results, environment used, known limitations, dependency state; (b) the ready-to-paste prompt for phase P4 copied from this plan (or a continuation prompt for P3 if unfinished).
```

---

### P4 — Navigation state: unconfigured badges, hidden tabs, upgrade notice

**Status:** DONE (2026-12-31) — solid server-side detection registry `api/deployment_detection.go` (wizards: email SMTP stored, security enrollment/TOTP/client-session customization, updates-backup backups/settings, first-start completion/history, managed-instance unknown=configured; sidebar pages: `/network`, `/dataguard`, `/automation`, `/scaling`, `/cdap` explicit disable; all other pages unknown=configured); `GET /api/panel/deployment/state` now returns `nav_pages` (path, label, configured, hidden) and notice `body_key`/`action_key`/`visible` (existing instance with history and not onboarding via first-start; fresh instances skip it). `BuildNav` in `web/nav.go` sets `Unconfigured`/`Hidden` from `Viewer` state and drops hidden items from that account's sidebar only; `PanelViewer` loads per-account `panel_nav_prefs`/notice acks; sidebar renders a subtle i18n `deployment.status_not_configured` marker with sr-only text. `/deployment` hub renders hidden tabs with "Show again" and unconfigured suggestions with "Hide tab" via `PUT /api/panel/nav/prefs` (reload updates sidebar); server-rendered dismissible `deployment_center_v1` banner partial links to `/deployment` and acknowledges via `POST /api/panel/notices/{key}/ack` (console.js handler). All 27 Go locales updated (nested keys) and `nav` group added to the client i18n island for hub labels. Verification: `go test -count=1 ./web/... ./api/... ./db/...` ok; full Jest 261 suites / 2112 tests pass; i18n audits, version verify and kit check exit 0; manual browser check recorded below.
**Depends on:** P1, P3
**Size:** M

**Goal:** Existing instances get the "unused tabs" experience: unconfigured marking, manual hiding in the hub, and a one-time notice.

**Scope:**
- Server-side "configured" detection registry for wizard/feature state (start with the clear signals: email SMTP configured, backup/update settings touched, security enrollment customized, helpdesk/tickets/CDAP/automation/network/DataGuard/fleet/chat/scaling/attestation etc. only where a solid signal exists; default to "configured/unknown" to avoid false labels). Expose in `GET /api/panel/deployment/state` and use in nav flags.
- `BuildNav` in `nav.go`: add optional `Unconfigured` and `Hidden` flags driven by detection + per-account `panel_nav_prefs`; hidden pages are excluded from that account's sidebar only; direct URLs and permission checks unchanged. Sidebar template renders a subtle "Not configured" marker where applicable (accessibility-friendly, i18n).
- Hub: "Hidden tabs" section listing hidden pages with "Show again" (calls `PUT /api/panel/nav/prefs`); "Not configured" suggestions where hiding is offered; hiding/restoring updates sidebar immediately.
- One-time upgrade notice for existing instances (fresh instances going through first-start don't need it): banner on dashboard or topbar, versioned key `deployment_center_v1`, per-account acknowledgement via `POST /api/panel/notices/{key}/ack`; dismissible and link to `/deployment`; test existing-instance vs fresh-instance behaviour.
- Tests: nav visibility per account, hidden page still reachable by URL and listed in hub, notice acknowledged once per account, configured detection functions covered.

**Acceptance criteria:**
- [x] Unconfigured detection has explicit tested rules; no page marked unconfigured without a solid signal.
- [x] Hiding/restoring a tab is per account and never changes access.
- [x] One-time notice shows once per account and links to the hub; fresh instances skip it.
- [x] Nav/template tests and browser check pass.

**Verification:**
- `cd betterdesk-server && go test ./web/... ./api/... ./db/...`
- Manual browser check: hide a tab, see it vanish from sidebar, restore it from hub, confirm direct URL still opens; notice appears/acknowledges.

**Manual browser check (2026-12-31, Windows host, temporary binary + fresh SQLite outside the repo, `CONSOLE_UI=go PANEL_UI=go`, console :5515, API :25061, in-app browser, Polish locale):**
- Logged in as `admin`; fresh dashboard rendered no `#deployment-upgrade-notice` banner. Sidebar carried `ux35-nav-unconfigured` markers (title "Nie skonfigurowano", sr-only text) only on Automation, Scaling, Network and DataGuard; configured/unknown pages (CDAP, Fleet, Tickets, Devices, ...) had no marker.
- `/deployment`: "Ukryte karty" showed the empty state "Brak ukrytych kart." and unconfigured suggestions Automation/Dataguard/Network/Scaling with "Ukryj kartę" buttons.
- Hiding `/automation` sent `PUT /api/panel/nav/prefs` and reloaded: sidebar item `data-nav-page="automation"` disappeared, hub listed `/automation` with "Pokaż ponownie" and removed it from suggestions; sidebar had `data-nav-page="network"` still present. Direct navigation to `/automation` still returned the working page (`data-console-page="automation"`, title "Automatyzacja - BetterDesk", no error page) without the sidebar item.
- Restoring `/automation` from the hub brought the sidebar item back and emptied the hidden list.
- Created a second admin account (existing-instance history marker): dashboard then rendered `#deployment-upgrade-notice` with the localized title/body, "Otwórz Centrum wdrożeń" link to `/deployment` and a dismiss button; clicking dismiss hid the banner, reload kept it absent, and `GET /api/panel/deployment/state` reported the notice `acknowledged=true, visible=false`. Before the second account existed, the same state response reported `visible=false` (fresh instance skipped it).
- Note: the in-app browser surface was hidden (same constraint as P2/P3), so native pointer/key actions were unavailable; verification used the live pages' real DOM/fetch, synthetic button clicks, navigation and state/network assertions against the running server. Server was stopped and temporary files removed afterwards.

**Prompt:**

```text
You are working in the BetterDesk repository (F:\GitHub\BetterDesk, branch dev). Read AGENTS.md and docs/important/deployment-center-and-go-console-closure-plan.md, then execute ONLY phase P4 — Navigation state: unconfigured badges, hidden tabs, upgrade notice.

Implement: (1) server-side configured/unconfigured detection for nav pages and wizards with solid, tested signals (default unknown = configured, avoid false labels); (2) BuildNav flags + sidebar template rendering of a subtle i18n "Not configured" marker; (3) per-account hidden tabs via panel_nav_prefs in nav rendering, hidden from that account's sidebar only, direct URL and permissions unchanged; (4) hub /deployment "Hidden tabs" section with restore action and unconfigured suggestions; (5) versioned one-time upgrade notice deployment_center_v1 via /api/panel/notices/{key}/ack shown to existing instances only (fresh instances using first-start skip it), banner linking to /deployment. Add tests for detection rules, nav visibility, hidden-page restore, notice acknowledgement, and update i18n keys and locale mirrors.

Constraints: follow AGENTS.md and .cursor/rules; repository artifacts in English; reply to the user in Polish; work on dev; do not bump versions; leave unrelated dirty files untouched; when the phase is complete, commit and push the phase changes to dev so the worktree is free for the next prompt (include the supporters Thanks: trailer from AGENTS.md).

Completion protocol (mandatory):
- Run real verification: cd betterdesk-server && go test ./web/... ./api/... ./db/...; run i18n checks; perform and record a manual browser check (hide/restore tab, direct URL still works, one-time notice).
- Only when every acceptance criterion passes, update docs/important/deployment-center-and-go-console-closure-plan.md: change phase P4 status to DONE in the status table (date, short evidence: tests run + result, key files) and change its Status line.
- If blocked or incomplete, keep the status TODO and write down what remains.
- Commit and push the completed phase changes to dev (with the supporters Thanks: trailer from AGENTS.md) so the worktree is free for the next prompt; leave unrelated dirty files untouched.
- End your reply with: (a) completion report — scope, changed files, tests actually run and their results, environment used, known limitations, dependency state; (b) the ready-to-paste prompt for phase P5 copied from this plan (or a continuation prompt for P4 if unfinished).
```

---

### P5 — First-start onboarding wizard + auto-open trigger

**Status:** DONE (2026-12-31) — first-start wizard in the Go console with steps Branding (client display name + console colours/footer/logo via existing branding APIs), Administrator account (account status, password change via existing account password API, optional TOTP setup via existing TOTP setup/enable APIs, admin TOTP policy), Server address & keys (effective client/relay/API addresses, public key, config QR/link, connection mode) and Device enrollment (open/managed/locked), followed by a final step that previews changes grouped per section with "Edit" jump buttons returning directly to that step; final apply uses only existing endpoints (endpoint literals asserted against the live route manifest; no first-start-specific route added). Fresh-instance rule pinned and tested in `api/deployment_first_start_test.go`: first-start not completed AND no peer, at most one account, no SMTP config, no backup file, no custom console/client branding, no completed deployment wizard, and default security/update-backup settings; drafts, nav prefs, notice acks and changed admin password do not flip it. Fresh super-admin login auto-opens the wizard (server-computed `FirstStartState` injected via `window.BetterDesk.firstStart`, card on dashboard, hub box, `/deployment?wizard=first-start` deep link); "Skip for now" records a per-account snooze through the existing notice-ack endpoint using an internal notice key hidden from the notice list, keeping the dashboard card and hub box (with snoozed indicator) until per-instance completion. Summary presentation was adjusted after operator browser feedback: the persistent summary aside was removed from the wizard shell and the final step now previews changes grouped per section with "Edit" jump buttons that return directly to that step (shell summary sections covered by Jest tests). All 27 Go locales carry `deployment.first_start` keys (nested, leaf parity). Verification: `go test -count=1 ./web/... ./api/... ./db/...` ok (web 3.392s, web/i18n 0.281s, api 131.579s, db 40.692s); full Jest 262 suites / 2125 tests pass (new `tests/goConsoleFirstStart.test.js`); `i18n-check.js --system go-web` + full audit, `check-console-asset-drift.js`, `sync-console-kit.js --check`, `bump-version.js --verify` exit 0; manual browser check recorded below.
**Depends on:** P2, P3, P4
**Size:** M

**Goal:** New instances greet the admin with a skippable First start wizard covering branding, admin account, server address/keys and basic enrollment.

**Scope:**
- Wizard steps (all writes through existing endpoints): branding (name/logo/colours/footer via existing branding/console-branding APIs), admin account (verify/change password, optional TOTP setup, status display), server address & keys (public URL/domain, key/config summary + client config/QR link, read/write via existing settings/server-config APIs), basic enrollment mode (reuse enrollment endpoint). Final summary + apply; critical steps use re-auth.
- Auto-open rule for fresh instances: `first-start` not completed and no prior configuration markers (define and test the exact rule: no devices, no backup history, no existing wizard state, no custom branding, etc.). Auto-open via modal on first admin login (or redirect to `/deployment?wizard=first-start&auto=1`); never auto-open for non-admin or when already skipped in this session.
- "Skip for now": records per-account snooze (not instance completion); dashboard card and hub box remain until completed; completion stored per instance.
- Entry points: dashboard card, hub box, `/deployment?wizard=first-start`.
- i18n keys + locale mirror; tests for fresh-instance detection, skip vs complete semantics, per-instance completion visibility across accounts.

**Acceptance criteria:**
- [x] Fresh instance admin sees the wizard automatically after login; skip hides it for now and leaves dashboard card + hub item.
- [x] Completing applies settings via existing endpoints and marks instance complete; another admin no longer gets auto-open.
- [x] No parallel config path (assert endpoints used).
- [x] Tests + browser verification on a fresh-like test state.

**Verification:**
- `cd betterdesk-server && go test ./web/... ./api/... ./db/...`
- Manual browser check: simulate fresh instance (clean DB or test fixture), see auto-open, skip, dashboard card, resume, complete, re-login as another admin.

**Manual browser check (2026-12-31, Windows host, temporary binary + fresh SQLite outside the repo, `CONSOLE_UI=go PANEL_UI=go`, console :5525, API :25062, in-app browser, Polish locale):**
- Fresh instance login as `admin`: dashboard rendered `#first-start-card` (`data-first-start-snoozed="false"`), `window.BetterDesk.firstStart` = `{visible:true, fresh:true, completed:false, snoozed:false, auto_open:true}`, and the first-start wizard auto-opened (`modal-overlay wizard-overlay open`, `hidden=false`, step "Marka", focus on `.wizard-step-title`); `GET /api/panel/deployment/state` reported `first_start.fresh=true, auto_open=true` and only the public notice (no internal snooze notice).
- Clicked "Pomiń na razie": `POST /api/panel/notices/first_start_snooze/ack` 200; page reloaded with no modal, `firstStart = {visible:true, fresh:true, completed:false, snoozed:true, auto_open:false}`, dashboard card still present with `data-first-start-snoozed="true"` and snooze hint, state wizard `snoozed=true`, `notices` still only `deployment_center_v1`; `/deployment` hub kept the first-start box with the "Pominięto na razie" indicator.
- Clicked the dashboard card action "Rozpocznij konfigurację": modal opened directly, restored saved draft ("Szkic przywrócony": display name "P5 Demo", accent "#123abc", footer "P5 footer"), no `aside.wizard-aside` summary panel (single-column modal). Administrator step showed account/role/TOTP/recovery status; clicking "Skonfiguruj uwierzytelniające" called `POST /api/panel/account/totp/setup` and revealed secret, `otpauth://` URI, code input and enable button without enabling TOTP. Server step showed client/relay/API addresses from `/api/panel/keys`, public key, QR image `/api/panel/keys/qr.png`, download/keys-page links (localized) and connection mode select.
- Final step "Sprawdź zmiany" previewed changes grouped per section (Marka rows: display name `BetterDesk → P5 Demo`, accent `— → #123abc`, footer; other sections "Brak zmian w tej sekcji.") with per-section "Edytuj" buttons; clicking the Marka "Edytuj" button (`data-wizard-jump="branding"`) returned to step 1 with values intact, then navigated forward again. Enrollment step was changed to "Wymagane zatwierdzenie" and the final step showed the enrollment diff row.
- Clicked "Zastosuj ustawienia": existing endpoints applied changes (`PUT /api/panel/settings/branding`, `POST /api/panel/branding`, `PUT /api/enrollment/mode`, `POST /api/panel/deployment/wizards/first-start/complete`), done screen "Gotowe / Ustawienia zostały zastosowane."; verified `GET /api/panel/settings/branding` colors accent `#123abc` + login footer "P5 footer", `GET /api/panel/branding` company_name "P5 Demo", `GET /api/enrollment/mode` `managed`, connection mode unchanged `p2p_first`; state `first_start.completed=true, fresh=false, auto_open=false`, wizard `completed=true, completed_by=admin, draft=null`.
- Closed the done screen: dashboard had no `#first-start-card` and no modal; created a second admin (`admin2`, role `admin`) via `POST /api/users`, logged out and logged in as `admin2` through the login form: dashboard rendered no card and no auto-opened modal (`firstStart = {visible:false, fresh:false, completed:true, snoozed:false, auto_open:false}`), state wizard `completed=true, completed_by=admin`, notices only public; `/deployment` hub showed first-start in the completed group with badge "Gotowe" and no snooze indicator. Deep link `/deployment?wizard=first-start` as `admin2` opened the first-start modal.
- Note: the in-app browser surface was hidden (same constraint as P2–P4), so native pointer/key presses and screenshot capture were replaced by live DOM/fetch/network assertions and synthetic clicks against the running server; server was stopped and temporary files removed afterwards.

**Prompt:**

```text
You are working in the BetterDesk repository (F:\GitHub\BetterDesk, branch dev). Read AGENTS.md and docs/important/deployment-center-and-go-console-closure-plan.md, then execute ONLY phase P5 — First-start onboarding wizard + auto-open trigger.

Build the first-start wizard with steps: branding (name/logo/colours/footer), admin account (verify/change password, optional TOTP setup), server address & keys (public URL, key/config summary + client config link/QR), basic enrollment mode; summary + apply; critical changes require re-auth. Use ONLY existing endpoints for reads/writes (assert this in tests). Implement fresh-instance detection (first-start not completed AND no prior configuration markers — define precise rules and test them), auto-open on first admin login on fresh instances, skip-for-now as per-account snooze (dashboard card + hub item stay until instance completion), per-instance completion stored via P1 state API. Add dashboard card, hub box, deep link support, i18n keys + locale mirrors, and tests for fresh-instance detection, skip vs complete, and cross-account completion visibility.

Constraints: follow AGENTS.md and .cursor/rules; repository artifacts in English; reply to the user in Polish; work on dev; do not bump versions; leave unrelated dirty files untouched; when the phase is complete, commit and push the phase changes to dev so the worktree is free for the next prompt (include the supporters Thanks: trailer from AGENTS.md).

Completion protocol (mandatory):
- Run real verification: cd betterdesk-server && go test ./web/... ./api/... ./db/...; run i18n checks; perform and record a manual browser check (fresh instance auto-open, skip, dashboard card, resume, complete, second admin login).
- Only when every acceptance criterion passes, update docs/important/deployment-center-and-go-console-closure-plan.md: change phase P5 status to DONE in the status table (date, short evidence: tests run + result, key files) and change its Status line.
- If blocked or incomplete, keep the status TODO and write down what remains.
- Commit and push the completed phase changes to dev (with the supporters Thanks: trailer from AGENTS.md) so the worktree is free for the next prompt; leave unrelated dirty files untouched.
- End your reply with: (a) completion report — scope, changed files, tests actually run and their results, environment used, known limitations, dependency state; (b) the ready-to-paste prompt for phase P6 copied from this plan (or a continuation prompt for P5 if unfinished).
```

---

### P6 — Access security wizard + Settings entry

**Status:** DONE (2026-12-31) — access security wizard in the Go console with steps Device enrollment (open/managed/locked + `enrollment_rich_approve` + `enrollment_tag_picker`), Account protection (admin TOTP status, setup via existing `/api/panel/account/totp/setup`, deferred enable via `/api/panel/account/totp/enable`, `require_totp_admins` policy), Client sessions (`client_session_expiry_days` 1–365, `client_session_sliding`, `client_session_max_days` 1–365) and a grouped summary step with per-section "Edit" jump buttons; apply uses only existing Go endpoints (endpoint literals asserted against the live route manifest; no security-specific route added) and starts with `POST /api/panel/deployment/wizards/security/complete` only after all writes succeed. The two enrollment options missing in Go were added to the shared settings catalog (`enrollment_rich_approve`, `enrollment_tag_picker`, bool default `true`, persisted through existing `/api/settings/{key}`; `docs/important/settings-catalog.md` synced). Critical changes (any security field or pending TOTP enablement) prompt re-auth via `POST /api/panel/session/reauth`; server also enforces elevation on completion. TOTP secrets and one-time codes never reach the draft table: setup secret/URI stay in memory, `totp_code`/`totp_secret`/`admin_password` are secret fields filtered server-side, and tests assert the stored draft payload contains none of them; recovery codes are shown once on the done screen. Auditing: existing enrollment/settings/TOTP/completion events plus a new `config_changed` event for `PUT /api/panel/settings/security`; sensitive material is not logged. Entry points: hub box `security`, `/deployment?wizard=security` and the "Configure with wizard" (`data-open-deployment-wizard="security"`) button on the Settings Security card; `clientI18n` now ships the explicit 10-key `settings` label subset the wizard renders at runtime. All 27 Go locales carry `wizard.security.*` and `deployment.security.*` keys (nested, leaf parity). Verification: `go test -count=1 ./web/... ./api/...` ok (web 3.079s, web/i18n 0.310s, api 123.375s); full Jest 263 suites / 2134 tests pass (new `tests/goConsoleSecurityWizard.test.js`); `i18n-check.js --system go-web` + `--system web-nodejs`, `check-console-asset-drift.js`, `sync-console-kit.js --check`, `bump-version.js --verify` exit 0; manual browser check recorded below.
**Depends on:** P2, P3
**Size:** M

**Goal:** Bring the Node "security" wizard to the Go console and expose it from the Settings tab.

**Scope:**
- Wizard steps mirroring the Node wizard (enrollment mode + rich approve + tag picker, client session expiry/sliding/max days, TOTP enable/status) using the existing Go endpoints verified in P0. Summary + re-auth for critical changes (enrollment mode, session policy, TOTP); audit entries.
- Entry points: hub box `security`, deep link `/deployment?wizard=security`, and a "Configure with wizard" button on the Security card in the Go Settings page (`data-open-deployment-wizard="security"`-style hook consumed by the shared wizard JS; works with direct modal opening on the Settings tab).
- Draft schema: no secrets stored (TOTP setup flow must not persist the secret in the draft).
- i18n keys + locale mirror; tests for step render, apply via existing endpoints, critical re-auth and audit.

**Acceptance criteria:**
- [x] Wizard works from hub, deep link and Settings card, applying settings through existing endpoints only.
- [x] Critical changes require elevated session and appear in audit; draft stores no TOTP secret.
- [x] Tests + browser verification.

**Verification:**
- `cd betterdesk-server && go test ./web/... ./api/...`
- Manual browser check from `/deployment` and from `/settings` (Security card).

**Manual browser check (2026-12-31, Windows host, temporary binary + fresh SQLite outside the repo, `CONSOLE_UI=go PANEL_UI=go`, console :5536, API :25070, in-app browser, Polish locale):**
- Signed in as `admin`, opened `/deployment`: hub box "Bezpieczeństwo dostępu" showed badge "Nie skonfigurowano"; clicking "Otwórz kreator" (`data-wizard-id="security"`) opened the shared modal "Bezpieczeństwo dostępu" with 4 steps. First render showed English `settings.*` labels because the client i18n tree lacked them; fixed by adding an explicit 10-key `settings` subset to `clientI18n` (`render.go`), rebuilt and re-verified full Polish labels in the wizard and summary.
- Step 1 "Dodawanie urządzeń": selected "Wymagane zatwierdzenie" and unchecked "Pełny formularz przy akceptacji…" and "Wybór tagów z listy istniejących". Step 2 "Ochrona konta": account `admin`, TOTP "Nie włączono", recovery "Nie wygenerowano"; clicking "Skonfiguruj uwierzytelniające" called `POST /api/panel/account/totp/setup` and revealed the secret, `otpauth://` URI and 6-digit code input; entered a computed code and checked `require_totp_admins`, pending hint "Włączone po zastosowaniu ustawień". After draft autosave, `GET /api/panel/deployment/state` draft contained only the seven non-secret fields and did not contain the secret or code.
- Step 3 "Sesje klientów": entering `0` and clicking "Dalej" stayed on the step with "Podaj liczbę całkowitą dni od 1 do 365."; set `14`, sliding off, max `60`. Summary step "Sprawdź zmiany" previewed all three sections with Polish labels, old→new values and per-section "Edytuj" buttons; jumping to step 1 via "Edytuj" and returning kept every value.
- Clicking "Zastosuj ustawienia" opened "Potwierdź swoją tożsamość"; a wrong password produced the failure message and kept the prompt open; correct password with a fresh code applied changes sequentially through existing endpoints and showed the done screen "Zaktualizowano bezpieczeństwo dostępu" with 10 escaped one-time recovery codes (`data-security-recovery-codes`). (An expired code was rejected with "Invalid TOTP code"; returning via "Edytuj" to step 2 to refresh the code recovered without losing the secret.)
- Verified via browser fetch: `GET /api/enrollment/mode` → `managed`; settings `enrollment_rich_approve=false`, `enrollment_tag_picker=false`, `client_session_expiry_days=14`, `client_session_sliding=false`, `client_session_max_days=60`; `GET /api/panel/settings/security` → `require_totp_admins=true`; account `totp_enabled=true`, `has_recovery_codes=true`. `GET /api/audit/events` returned `panel_session_reauth_failed`, `panel_session_reauth`, `enrollment_mode_changed`, six `config_changed` entries (`panel.security` + five settings), `user_updated` (field `totp`, state `enabled`) and `deployment_wizard_completed` target `security`; none of the audit JSON contained the TOTP secret, code or recovery code.
- Clicking "Zamknij" reloaded `/deployment` with hub badge "Gotowe" and state draft `null`. Deep link `/deployment?wizard=security` opened the same modal, and step 2 now showed "Włączone" / "Wygenerowane" plus the "Otwórz ustawienia 2FA" link. From `/settings?tab=auth`, the Security card `#settings-security-card` displayed the "Skonfiguruj kreatorem" button; clicking it opened the same modal directly on step 1 with the persisted `managed` / unchecked values restored.
- Note: the in-app browser surface was hidden (same constraint as P2–P5), so native pointer/key presses and screenshot capture were replaced by live DOM/fetch/network assertions and synthetic clicks against the running server; server was stopped and temporary files removed afterwards.

**Prompt:**

```text
You are working in the BetterDesk repository (F:\GitHub\BetterDesk, branch dev). Read AGENTS.md and docs/important/deployment-center-and-go-console-closure-plan.md, then execute ONLY phase P6 — Access security wizard + Settings entry.

Implement the access-security wizard in the Go console (steps: enrollment mode + rich approve + tag picker, client session expiry/sliding/max days, TOTP enable/status) using only existing Go endpoints verified in P0. Finish with a summary diff; critical changes (enrollment mode, session policy, TOTP) require session re-auth and produce audit entries. Entry points: hub box security, /deployment?wizard=security, and a "Configure with wizard" button on the Security card of the Go Settings page that opens the same modal. Ensure the draft schema never persists TOTP secrets. Add i18n keys and locale mirrors, tests for render/apply/reauth/audit, and perform a manual browser check.

Constraints: follow AGENTS.md and .cursor/rules; repository artifacts in English; reply to the user in Polish; work on dev; do not bump versions; leave unrelated dirty files untouched; when the phase is complete, commit and push the phase changes to dev so the worktree is free for the next prompt (include the supporters Thanks: trailer from AGENTS.md).

Completion protocol (mandatory):
- Run real verification: cd betterdesk-server && go test ./web/... ./api/...; run i18n checks; perform and record a manual browser check from /deployment and /settings.
- Only when every acceptance criterion passes, update docs/important/deployment-center-and-go-console-closure-plan.md: change phase P6 status to DONE in the status table (date, short evidence: tests run + result, key files) and change its Status line.
- If blocked or incomplete, keep the status TODO and write down what remains.
- Commit and push the completed phase changes to dev (with the supporters Thanks: trailer from AGENTS.md) so the worktree is free for the next prompt; leave unrelated dirty files untouched.
- End your reply with: (a) completion report — scope, changed files, tests actually run and their results, environment used, known limitations, dependency state; (b) the ready-to-paste prompt for phase P7 copied from this plan (or a continuation prompt for P6 if unfinished).
```

---

### P7 — Email & notifications wizard + Settings entry

**Status:** DONE (2026-12-31) — email & notifications wizard in the Go console with two configuration steps (Notifications: enabled + alert address; SMTP server: host, port, security none/STARTTLS/TLS, username, write-only password, from, TLS verification) plus the existing send-test action and a grouped summary with per-section "Edit" jump buttons; apply reuses only existing Go endpoints (`GET/PUT /api/panel/settings/mail`, `POST /api/panel/settings/mail/test`, `POST /api/panel/deployment/wizards/email/complete`; endpoint literals asserted against the live route manifest; no new mail route added). Added explicit `security` mode (`none|starttls|tls`) to `internal/mail.Config` and the panel mail endpoints while keeping the legacy `secure` flag in sync (empty legacy mode still derives tls/starttls; explicit STARTTLS now requires the extension); both PUT and GET expose the effective mode. Secret handling: `smtp_password` is a filtered secret field (never in the draft response or stored draft payload; asserted against `DeploymentStore`), an empty or masked password (`••••••••`/`********`) keeps the stored secret client-side and server-side (including `config.IsSensitiveMask` and registry masking), and the typed password stays only in browser memory for summary/apply. Criticality: every SMTP change is critical; apply and test-save prompt re-auth via `POST /api/panel/session/reauth` when not elevated and the server enforces elevation on completion; "Send test email" saves changed config first (after re-auth) then calls the existing test endpoint, keeping the baseline diff and typed password so the summary still shows old → new with the secret masked. Auditing: `PUT /api/panel/settings/mail` now emits `config_changed` for `mail.smtp` with non-secret details (host/port/security/tls_verify/has_password/password_changed) and completion emits `deployment_wizard_completed` target `email`. Entry points: hub box `email`, `/deployment?wizard=email` and the "Configure with wizard" (`data-open-deployment-wizard="email"`) button on the Settings Email card (`#settings-email-card`); `clientI18n` now ships the nested `settings.email` subtree. All 27 Go locales carry `wizard.email.*` (27 keys) and `deployment.email.open_wizard` (nested, leaf parity). Scope decision: the email wizard covers SMTP only; Go sign-in email-code policy storage/endpoints remain open (§7.4). Verification: `go test -count=1 ./web/... ./api/...` ok (web 3.664s, web/i18n 0.334s, api 159.705s); targeted Jest `tests/goConsoleEmailWizard.test.js` 11/11 pass; `i18n-check.js --system go-web` + `--system web-nodejs`, `check-console-asset-drift.js`, `sync-console-kit.js --check`, `bump-version.js --verify` exit 0; manual browser check recorded below.
**Depends on:** P2, P3
**Size:** M

**Goal:** Guided SMTP/notification configuration with connection test.

**Scope:**
- Wizard steps: enable/disable notifications, SMTP host, port, security mode (none/STARTTLS/TLS), username/password/from address, "Send test email" using the existing test endpoint, summary + apply via existing SMTP settings endpoints (verified in P0). Password field never persisted in the draft; masked value resend keeps stored secret (settings registry masking semantics).
- Entry points: hub box `email`, deep link, Settings card "Configure with wizard".
- Re-auth policy: apply counted as critical? (sensitive settings change) — follow the locked decision: credential changes are critical → require elevation; keep consistent with registry sensitivity.
- i18n keys + locale mirror; tests for masking/draft-secret exclusion/apply/test-action.

**Acceptance criteria:**
- [x] Wizard saves SMTP settings through existing endpoints, test button uses existing test path, secret never stored in draft.
- [x] Summary lists old → new (masked where secret); critical apply re-auth + audit.
- [x] Tests + browser verification.

**Verification:**
- `cd betterdesk-server && go test ./web/... ./api/...`
- Manual browser check from `/deployment` and `/settings`.

**Manual browser check (2026-12-31, Windows host, temporary binary + fresh SQLite outside the repo, `CONSOLE_UI=go PANEL_UI=go`, console :5547, API :25081, fake plaintext SMTP listener on 127.0.0.1:25250, in-app browser, Polish locale):**
- Signed in as `admin`, opened `/deployment`: hub box "E-mail i powiadomienia" showed badge "Nie skonfigurowano". Clicking "Otwórz kreator" (`data-wizard-id="email"`) opened the shared modal "E-mail i powiadomienia" with steps "Powiadomienia", "Serwer SMTP" and "Sprawdź zmiany". Step 1 enabled email sending and set alert address `alerts@example.test`; clicking "Dalej" on step 2 with an empty host stayed on the step with the inline error "Wpisz adres serwera SMTP."
- Filled step 2: host `127.0.0.1`, port `25250`, security "Brak", username `mailer`, password `smtp-browser-secret`, from `BetterDesk <noreply@example.test>`, TLS verification off. After draft debounce, `GET /api/panel/deployment/state` returned the email draft with only the eight non-secret fields and no `smtp_password`.
- Clicking "Wyślij testowy e-mail" opened the shared "Potwierdź swoją tożsamość" re-auth prompt; a wrong password produced the failure message and kept the prompt open, the correct password elevated the session, persisted the changed SMTP config (audited), and called the existing test endpoint. The first attempt surfaced the connection error when the fake listener was down; after restarting the listener, retrying showed "Wysłano testową wiadomość do alerts@example.test.", the saved-password hint "Hasło jest zapisane. Pozostaw to pole puste, aby je zachować." and the fake SMTP server received the message (`Subject: BetterDesk SMTP test`, expected body).
- The summary step "Sprawdź zmiany" listed all old → new rows (including "Hasło Zmienione (ukryte)" with no secret value) and per-section "Edytuj" jump buttons. Clicking "Zastosuj ustawienia" completed through the existing endpoints and showed the done screen "Zapisano ustawienia e-mail".
- After closing and reloading `/deployment`, the hub badge showed "Gotowe" and the wizard state reported `completed: true`, `draft: null`. `GET /api/panel/settings/mail` returned `enabled=true`, `host=127.0.0.1`, `port=25250`, `security=none`, `secure=false`, `username=mailer`, `from=BetterDesk <noreply@example.test>`, `alert_email=alerts@example.test`, `tls_verify=false`, `has_password=true`, `configured=true`, and no `password` field. `/tmp/.../audit.jsonl` contained `panel_session_reauth_failed`, `panel_session_reauth`, `config_changed` target `mail.smtp` (first with `password_changed: true`, later `false`) and `deployment_wizard_completed` target `email`; none contained the SMTP secret or mask.
- Deep link `/deployment?wizard=email` opened the same modal directly; step 2 restored all persisted values and showed an empty password field with the saved-password hint. From `/settings?tab=email`, the Email card `#settings-email-card` exposed a visible "Skonfiguruj kreatorem" button (`data-open-deployment-wizard="email"`), which opened the same modal. Edited only the alert address to `alerts2@example.test`, left the password blank, confirmed step 2 kept the saved-password hint, and saw the summary list only "Adres ostrzegawczy alerts@example.test → alerts2@example.test" with "Brak zmian w tej sekcji." for the SMTP section. Apply prompted re-auth again and finished with the done screen; API/readback and the Settings card showed `alert_email=alerts2@example.test`, `has_password=true` and all other SMTP fields unchanged; audit recorded `password_changed: false` and no secret.
- Note: the in-app browser surface was hidden (same constraint as P2–P6), so native pointer/key presses and screenshot capture were replaced by live DOM/fetch assertions and synthetic clicks against the running server; the temporary server and fake SMTP listener were stopped and temporary files removed afterwards.

**Prompt:**

```text
You are working in the BetterDesk repository (F:\GitHub\BetterDesk, branch dev). Read AGENTS.md and docs/important/deployment-center-and-go-console-closure-plan.md, then execute ONLY phase P7 — Email & notifications wizard + Settings entry.

Implement the email/notifications wizard in the Go console: enable/disable, SMTP host, port, security mode, username/password/from, "Send test email" using the existing test endpoint, summary + apply via existing SMTP settings endpoints verified in P0. Secrets must never be stored in drafts and masked values must keep the stored secret per settings-registry semantics. Treat credential changes as critical (re-auth) and audit the apply. Entry points: hub box email, deep link, Settings card "Configure with wizard". Add i18n keys + locale mirrors, tests for masking/draft exclusion/apply/test action, and perform a manual browser check.

Constraints: follow AGENTS.md and .cursor/rules; repository artifacts in English; reply to the user in Polish; work on dev; do not bump versions; leave unrelated dirty files untouched; when the phase is complete, commit and push the phase changes to dev so the worktree is free for the next prompt (include the supporters Thanks: trailer from AGENTS.md).

Completion protocol (mandatory):
- Run real verification: cd betterdesk-server && go test ./web/... ./api/...; run i18n checks; perform and record a manual browser check from /deployment and /settings.
- Only when every acceptance criterion passes, update docs/important/deployment-center-and-go-console-closure-plan.md: change phase P7 status to DONE in the status table (date, short evidence: tests run + result, key files) and change its Status line.
- If blocked or incomplete, keep the status TODO and write down what remains.
- Commit and push the completed phase changes to dev (with the supporters Thanks: trailer from AGENTS.md) so the worktree is free for the next prompt; leave unrelated dirty files untouched.
- End your reply with: (a) completion report — scope, changed files, tests actually run and their results, environment used, known limitations, dependency state; (b) the ready-to-paste prompt for phase P8 copied from this plan (or a continuation prompt for P7 if unfinished).
```

---

### P8 — Updates & backup wizard + Settings entry

**Status:** DONE (2026-12-31) — updates & backup wizard in the Go console with two configuration steps (Update channel: `update_channel` stable/development, Docker image guidance and disabled channel controls when the server reports an image-based deployment; Backups: scheduled backups enable + frequency presets daily/12h/weekly/custom 5-field cron validated server-side, retention 1–3650 days, pre-update backup toggle, and "Create backup now" via `POST /api/system/backup/create` with the result message and a link to the existing Settings Backup tab — restore stays out of scope for P22) plus the shared summary diff step with per-section "Edit" jump buttons. Apply reuses only existing endpoints (`GET/PUT /api/settings/{update_channel,backup_schedule_enabled,backup_schedule_cron,backup_retention_days,backup_before_update}`, `POST /api/system/backup/create`, `POST /api/panel/deployment/wizards/updates-backup/complete`, `POST /api/panel/session/reauth`; endpoint literals asserted against the live route manifest; no new route added). New settings catalog entries (`update_channel` enum, `backup_schedule_enabled` bool, `backup_schedule_cron` 5-field cron validator, `backup_retention_days` int 1–3650, `backup_before_update` bool) are persisted through the generic registry endpoints; `docs/important/settings-catalog.md` synced. Docker image deployments are guarded server-side: `PUT /api/settings/update_channel` returns 400 `code: docker_image_channel` with host compose instructions while backup settings remain writable; `GET /api/system/updater/status` now exposes `branch`, `channel`, `imageBased` and `canChangeChannel`, and update checks derive the branch from the stored `update_channel` (overriding `UPDATE_GITHUB_BRANCH`). Drafts are schema-filtered server-side with `backup_smb_password` kept as a secret field that never reaches the draft response or stored payload (asserted against `DeploymentStore`). Criticality: any channel or backup setting change prompts re-auth via `POST /api/panel/session/reauth` (server also enforces elevation on completion); the wrong password keeps the prompt open. Auditing: settings writes emit `config_changed` per key, completion emits `deployment_wizard_completed` target `updates-backup`, and backup creation emits a new `backup_created` action (name + size, no secrets) on both SQLite and PostgreSQL paths. Entry points: hub box `updates-backup`, `/deployment?wizard=updates-backup`, and the "Configure with wizard" (`data-open-deployment-wizard="updates-backup"`) button on the Settings Updates card (`#settings-updates-backup-card`). All 27 Go locales carry `wizard.updates.*` (32 keys) and `deployment.updates_backup.open_wizard` (nested, leaf parity). Scope decision: P8 stores the schedule/retention/pre-update preferences in the registry; executing the backup schedule/retention cleanup and restore remain outside this phase (restore is P22), and no fake "auto-apply updates" toggle was added. Verification: `go test -count=1 ./web/... ./api/...` ok (web 3.908s, web/i18n 0.287s, api 130.452s); full Jest 265 suites / 2155 tests pass (new `tests/goConsoleUpdatesBackupWizard.test.js` 10/10); `i18n-check.js --system go-web` + `--system web-nodejs`, `check-console-asset-drift.js`, `sync-console-kit.js --check`, `bump-version.js --verify` exit 0; manual Chromium check recorded below.
**Depends on:** P2, P3
**Size:** S/M

**Goal:** Guided update channel/schedule and backup retention configuration.

**Scope:**
- Wizard steps: update channel/automatic updates (respect Docker-image restrictions and show the Docker guidance message where applicable), backup schedule/retention + "Create backup now" via `POST /api/system/backup/create` (restore arrives in P22 — link to it, don't fake it), summary + apply via existing update/backup settings endpoints; critical apply re-auth + audit.
- Entry points: hub box `updates-backup`, deep link, Settings card "Configure with wizard".
- i18n keys + locale mirror; tests for apply endpoints, Docker-aware rendering, audit.

**Acceptance criteria:**
- [x] Wizard configures updates and backup schedule/retention via existing endpoints; backup-now works; Docker restrictions are surfaced clearly.
- [x] Summary, re-auth, audit, draft behavior consistent with P6/P7.
- [x] Tests + browser verification.

**Verification:**
- `cd betterdesk-server && go test ./web/... ./api/...`
- Manual browser check (including backup-now).

**Manual browser check (2026-12-31, Windows host, temporary binary + fresh SQLite outside the repo, `CONSOLE_UI=go PANEL_UI=go`, console :5558, API :25091, real headless Chromium driven through the DevTools protocol, Polish locale):**
- Signed in as `admin` on `/login?lang=pl` and opened `/deployment`: hub box `[data-wizard-id="updates-backup"]` showed title "Aktualizacje i kopie zapasowe", description "Kanał aktualizacji i harmonogram kopii zapasowych." and badge "Nie skonfigurowano". Clicking "Otwórz kreator" opened the shared modal with steps "Kanał aktualizacji", "Kopie zapasowe", "Sprawdź zmiany"; no Docker note was rendered and both channel radios were enabled. Selected "Rozwojowy (dev)" and advanced to Backups.
- Backups step validation: setting retention to `0` and clicking "Dalej" stayed on the step with "Wpisz liczbę całkowitą dni od 1 do 3650."; selecting "Własne wyrażenie cron" with `not a cron` stayed with "Podaj poprawne pięciopolowe wyrażenie cron.". Then enabled scheduled backups, selected "Co 12 godzin", retention `30`, unchecked "Utwórz kopię zapasową przed aktualizacją".
- After the draft debounce, `GET /api/panel/deployment/state` returned the `updates-backup` draft with status `draft` and only `{update_channel:"development", backup_schedule_enabled:true, backup_schedule_cron:"0 */12 * * *", backup_retention_days:30, backup_before_update:false}`; `backup_smb_password` was absent.
- Clicking "Utwórz kopię zapasową" (`[data-updates-backup-now]`) called `POST /api/system/backup/create` and showed "Utworzono kopię zapasową."; `GET /api/system/backup/list` returned one backup `betterdesk-20261231T193429.899198700Z-194632162.sqlite` and the file existed in `data/backups` (1,171,456 bytes).
- The summary step listed old → new rows for every changed field (Stabilny (main) → Rozwojowy (dev), Włącz zaplanowane kopie zapasowe Nie → Tak, Codziennie → Co 12 godzin, Retencja 14 → 30, kopia przed aktualizacją Tak → Nie) with two per-section "Edytuj" jump buttons and "Zastosuj ustawienia". Apply opened the re-auth prompt; a wrong password kept the prompt open with the error message, and the correct password applied the five settings writes and `complete`, then showed "Zapisano ustawienia aktualizacji".
- Closing via the done-screen action reloaded `/deployment`: the hub badge changed to "Gotowe" (`completed: true`, no draft). Readback returned `update_channel=development`, `backup_schedule_enabled=true`, `backup_schedule_cron="0 */12 * * *"`, `backup_retention_days=30`, `backup_before_update=false`; `GET /api/system/updater/status` returned `branch=dev`, `channel=development`, `imageBased=false`, `canChangeChannel=true`. `audit.jsonl` contained `panel_session_reauth_failed`, `panel_session_reauth`, five `config_changed` events (one per key), `backup_created` (backup name + size) and `deployment_wizard_completed` target `updates-backup`; no password was logged.
- Deep link `/deployment?wizard=updates-backup` opened the same modal directly with all persisted values restored (development channel, schedule enabled, 12h preset, retention 30, pre-update backup off). On `/settings?tab=updates`, `#settings-updates-backup-card` rendered above the Updates section with the visible "Skonfiguruj kreatorem" button (`data-open-deployment-wizard="updates-backup"`), which opened the same modal.
- **Docker-aware check (simulated Docker image deployment: second fresh SQLite instance with `BETTERDESK_RUNNING_IN_CONTAINER=true`, console :5559, API :25092, same real headless Chromium setup):** `GET /api/system/updater/status` returned `imageBased=true`, `canChangeChannel=false`, `branch=main`, `channel=stable`. Step 1 rendered `[data-updates-docker-note]` "Wdrożenie obrazów Docker" with the `BETTERDESK_IMAGE_TAG=latest|dev` guidance and `docker compose pull && docker compose up -d` command, and both channel radios were disabled. A direct `PUT /api/settings/update_channel` through the page helper returned HTTP 400 `code: docker_image_channel` and stored nothing. Backup settings remained editable: enabled the weekly preset, retention `21`, created a backup now ("Utworzono kopię zapasową.", file present in `data-docker/backups`), the summary showed "Brak zmian w tej sekcji." for Update channel and old → new rows for Backups only, re-auth + apply completed with badge "Gotowe"; readback stored `backup_schedule_enabled=true`, `backup_schedule_cron="0 2 * * 0"`, `backup_retention_days=21` and no `update_channel`, and the audit log had no `update_channel` `config_changed` event.
- Note: interactions were driven against the running server in real headless Chromium through DOM clicks/events and live fetch calls (no screenshot or physical pointer capture); the temporary servers and browser were stopped and temporary files removed afterwards.

**Prompt:**

```text
You are working in the BetterDesk repository (F:\GitHub\BetterDesk, branch dev). Read AGENTS.md and docs/important/deployment-center-and-go-console-closure-plan.md, then execute ONLY phase P8 — Updates & backup wizard + Settings entry.

Implement the updates & backup wizard in the Go console: update channel/automatic update settings (show Docker image restrictions when running in Docker), backup schedule/retention, "Create backup now" via POST /api/system/backup/create, summary + apply via existing settings endpoints (backup restore is out of scope — P22). Critical applies require re-auth and audit. Entry points: hub box updates-backup, deep link, Settings card "Configure with wizard". Add i18n keys + locale mirrors, tests for apply, Docker-aware rendering and audit, and perform a manual browser check.

Constraints: follow AGENTS.md and .cursor/rules; repository artifacts in English; reply to the user in Polish; work on dev; do not bump versions; leave unrelated dirty files untouched; when the phase is complete, commit and push the phase changes to dev so the worktree is free for the next prompt (include the supporters Thanks: trailer from AGENTS.md).

Completion protocol (mandatory):
- Run real verification: cd betterdesk-server && go test ./web/... ./api/...; run i18n checks; perform and record a manual browser check (including backup-now).
- Only when every acceptance criterion passes, update docs/important/deployment-center-and-go-console-closure-plan.md: change phase P8 status to DONE in the status table (date, short evidence: tests run + result, key files) and change its Status line.
- If blocked or incomplete, keep the status TODO and write down what remains.
- Commit and push the completed phase changes to dev (with the supporters Thanks: trailer from AGENTS.md) so the worktree is free for the next prompt; leave unrelated dirty files untouched.
- End your reply with: (a) completion report — scope, changed files, tests actually run and their results, environment used, known limitations, dependency state; (b) the ready-to-paste prompt for phase P9 copied from this plan (or a continuation prompt for P8 if unfinished).
```

---

### P9 — Managed-instance backend: capabilities, plan/apply, hostd allow-list, `betterdesk` permissions

**Status:** DONE (2026-12-31) — panel endpoints `GET /api/panel/instance/capabilities`, `POST /api/panel/instance/plan`, `POST /api/panel/instance/apply` (admin + `server.config`, session elevation, `host_operation` audit without values/PEM, rollback on failure) backed by mirrored `internal/hostops` allow-lists and `cmd/hostd` actions (`instance_capabilities/read_config/write_config/restore/write_tls`) with exact-path, symlink-free, schema-validated atomic writes, timestamped `.bak-*` siblings, restore and PEM key-pair validation; `hostexec.InstanceManager` implemented by `HostdClient` only (broker/Docker fail closed); installers render `managedEnvPaths`/`managedTLSCertPath`/`managedTLSKeyPath` with narrow root:betterdesk config/key/socket permissions and Docker entrypoints export `BETTERDESK_RUNNING_IN_CONTAINER=true`; fixed pre-existing Windows hostd pipe startup/peer-pinning bugs (Go-heap DACL, `CreateNamedPipe` flags, client SQOS, thread-token SID check) found by the harness. Verification: `cd betterdesk-server && go test ./api/... ./internal/hostops/... ./cmd/hostd/... ./hostexec/...` ok (api 124.6s, hostops/hostd/hostexec ok); installer dry-runs `scripts/test-hostd-managed-instance.sh` PASS, `scripts/test-installer-safety.ps1` PASS, `bash -n betterdesk.sh`, `sh -n docker/*.sh`, `node scripts/bump-version.js --verify` ok; harnessed real-process check on Windows (real `hostd.exe` named pipe + real `betterdesk-server.exe` panel, temp `.env` and TLS files): capabilities, dry-run plan (diff/warnings/predicted backup), 403 `reauth_required`, reauth, apply with real atomic writes + backups, apply with real SCM restart failure → real hostd restore rollback (`rolled_back:true`), hostd + panel audit verified without PEM/values; Linux systemd restart is simulated by the failing Windows SCM path, not exercised on Linux hardware. Key files: `betterdesk-server/internal/hostops/instance.go`, `betterdesk-server/cmd/hostd/instance.go`, `betterdesk-server/cmd/hostd/peercred_windows.go`, `betterdesk-server/hostexec/instance.go`, `betterdesk-server/api/panel_instance_handlers.go`, `betterdesk.sh`, `betterdesk.ps1`, `docker/*entrypoint.sh`, `docs/important/installer-contract.md`, `docs/important/panel-api-v1.md`, `docs/important/betterdesk-update-flow.md`, `scripts/test-hostd-managed-instance.sh`.
**Depends on:** P1 (re-auth), P0 audit
**Size:** L

**Goal:** Trustworthy privileged backend for managing the BetterDesk instance from the web panel, bare metal first.

**Scope:**
- New panel API (class `panel`, `server.config` + admin + session elevation): `GET /api/panel/instance/capabilities` (environment: baremetal/docker, available operations, restart support, reasons when unavailable), `POST /api/panel/instance/plan` (dry-run: validates inputs, returns diff old → new, warnings/impact e.g. port or address change, required restarts, backup path), `POST /api/panel/instance/apply` (re-validates plan, backs up config, applies, returns per-step result; audited with `ActionHostOperation`).
- Managed operations (bare metal): read/write schema-validated allow-listed config settings/files (server env/config keys, public URL/address, ports with range validation, TLS enable/disable + cert/key paths or uploaded PEM with validation, timezone/locale if needed), atomic timestamped write + rollback/restore action, restart/reload of allow-listed services through hostd/broker. No arbitrary file paths or free-form shell.
- Extend `internal/hostops` action allow-list and `cmd/hostd` config/actions/audit for these managed-instance operations (fail-closed; versioned protocol; both sides allow-list mirrored and tested). Keep existing actions intact.
- Installers (`betterdesk.sh`, `betterdesk.ps1`, Docker entrypoint where relevant): provision `betterdesk` user/group narrow permissions and hostd allow-list entries for managed-instance operations (no general root; document in `docs/important/installer-contract.md` and update hostd docs).
- Tests: validation/security tests (path traversal, PEM validation, port bounds, permission/elevation gates, audit presence), hostd unit tests, plan/apply integration tests with a faked host executor; SQLite/Postgres not involved unless new state is stored.

**Acceptance criteria:**
- [x] capabilities/plan/apply endpoints with full auth, elevation, validation and audit tests.
- [x] Bare-metal apply performs config write + service restart via hostd allow-list; backup before write and restore path work; failures roll back.
- [x] Installer changes grant only narrow permissions to `betterdesk`; documented and tested (script tests or dry-run checks).
- [x] Security review notes for path traversal/injection in the phase report.

**Verification:**
- `cd betterdesk-server && go test ./api/... ./internal/hostops/... ./cmd/hostd/... ./hostexec/...`
- Installer tests / dry-run; manual test of plan/apply against a local instance with hostd (or documented simulated harness) — record what is real vs simulated.

**Prompt:**

```text
You are working in the BetterDesk repository (F:\GitHub\BetterDesk, branch dev). Read AGENTS.md and docs/important/deployment-center-and-go-console-closure-plan.md, then execute ONLY phase P9 — Managed-instance backend: capabilities, plan/apply, hostd allow-list, betterdesk permissions.

Build the backend for the managed-instance wizard (plan section 4.4): panel endpoints GET /api/panel/instance/capabilities, POST /api/panel/instance/plan (dry-run diff + warnings/impact), POST /api/panel/instance/apply (elevated, audited with ActionHostOperation, config backup + rollback on failure). Managed operations for bare metal: schema-validated allow-listed config settings/files (server env/config, public URL/address, validated ports, TLS cert/key with PEM validation), atomic timestamped writes, restart/reload of allow-listed services through hostd/broker. Extend internal/hostops, cmd/hostd and hostexec with mirrored allow-lists and fail-closed behavior; keep existing actions intact. Update installers (betterdesk.sh, betterdesk.ps1, Docker entrypoint where relevant) to give the betterdesk user/group only narrow permissions for these managed-instance operations, and document in installer-contract.md and hostd docs. Add validation/security tests (path traversal, PEM, port bounds, permission/elevation gates, audit) and hostd tests.

Constraints: follow AGENTS.md and .cursor/rules; repository artifacts in English; reply to the user in Polish; work on dev; do not bump versions; leave unrelated dirty files untouched; when the phase is complete, commit and push the phase changes to dev so the worktree is free for the next prompt (include the supporters Thanks: trailer from AGENTS.md).

Completion protocol (mandatory):
- Run real verification: cd betterdesk-server && go test ./api/... ./internal/hostops/... ./cmd/hostd/... ./hostexec/...; run installer tests/dry-run; perform and record a manual or harnessed plan/apply check, clearly stating what is real hardware/daemon vs simulated.
- Only when every acceptance criterion passes, update docs/important/deployment-center-and-go-console-closure-plan.md: change phase P9 status to DONE in the status table (date, short evidence: tests run + result, key files) and change its Status line.
- If blocked or incomplete, keep the status TODO and write down what remains.
- Commit and push the completed phase changes to dev (with the supporters Thanks: trailer from AGENTS.md) so the worktree is free for the next prompt; leave unrelated dirty files untouched.
- End your reply with: (a) completion report — scope, changed files, tests actually run and their results, environment used, known limitations, dependency state; (b) the ready-to-paste prompt for phase P10 copied from this plan (or a continuation prompt for P9 if unfinished).
```

---

### P10 — Managed-instance wizard UI + Docker adapter

**Status:** DONE (2026-12-31) — capability-driven managed-instance wizard in the Go console (`web/assets/js/managed_instance.js`, shared shell modal) renders only operations reported by `GET /api/panel/instance/capabilities`: address, ports, TLS (paths + ephemeral PEM upload), managed settings, service actions, preview (real `POST /plan` diff, warnings, restart impact, TLS/config backup paths, rollback explanation) and guidance-only fallback; apply with shared critical re-auth calls `/apply` and completes through the existing wizard endpoint; PEM fields are secret fields stripped client-side and server-side from drafts (empty ports serialize as non-finite so drafts now save). Docker adapter (`api/panel_instance_docker.go`): environment detection from `BETTERDESK_RUNNING_IN_CONTAINER`, mounted config via `BETTERDESK_DOCKER_MANAGED_CONFIG_PATH` (shared `hostops.ParseInstanceEnv`/`UpdateInstanceEnv`, atomic write, `.bak-*`, rollback), optional host channel `BETTERDESK_DOCKER_HOST_CHANNEL_URL` + token (`POST /restart`, `/pull`, no redirects, failures roll back), TLS upload disabled with reason `docker_environment`, compose commands shown and change marked restart required without a channel, no `docker.sock` mount or requirement; capabilities/plan/apply Docker branches + docs (`panel-api-v1.md`, `betterdesk-update-flow.md`, `installer-contract.md`, `DOCKER_QUICKSTART.md`). Entry points: hub box, `/deployment?wizard=managed-instance`, button on Server management (`server.config`). All 27 Go locales carry `wizard.managed.*` (pl translated) and `deployment.managed_instance.open_wizard`. Verification: `cd betterdesk-server && go test -count=1 ./web/... ./api/... ./internal/hostops/... ./cmd/hostd/... ./hostexec/...` ok (web 4.232s, web/i18n 0.303s, api 135.694s); new `api/deployment_managed_instance_test.go`, `web/managed_instance_test.go`, Jest `tests/goConsoleManagedInstanceWizard.test.js` 12/12; i18n audits go-web + web-nodejs, asset drift and `bump-version.js --verify` exit 0. Manual browser checks with real headless Chromium against real `betterdesk-server.exe` on Windows: (1) bare-metal-like with real `hostd.exe` pipe and real file writes (restart not requested to avoid touching the host): 6 Polish steps, real PEM pair upload, preview diff/warnings/restart pending/TLS+config backup paths, server draft saved with no PEM, wrong→correct re-auth, apply wrote real `instance.env` and timestamped `.bak-*` backups for env and TLS, hostd audit `instance_write_tls`/`instance_write_config` contained keys only (no values/PEM); (2) Docker-detected environment — detection simulated via env marker (no Docker engine/container available), real Go console + real writes: mounted config/no channel 6 steps, no PEM upload, exact compose commands, preview restart-required + compose command, draft without PEM, wrong→correct re-auth, apply wrote real mounted `managed-instance.env` + `.bak-*` backup, done view restart-required/compose; (3) Docker no-config guidance-only: single guidance step, exact compose commands, `docker.sock` non-requirement note, `/settings` hot-settings link, no plan step. Key files: `betterdesk-server/api/panel_instance_docker.go`, `api/panel_instance_handlers.go`, `api/deployment_registry.go`, `internal/hostops/instance.go`, `cmd/hostd/instance.go`, `web/assets/js/managed_instance.js`, `web/assets/css/managed_instance.css`, `web/pages.go`, `web/templates/pages/server_management.html`, `web/i18n/*.json`, `api/deployment_managed_instance_test.go`, `web/managed_instance_test.go`, `web-nodejs/tests/goConsoleManagedInstanceWizard.test.js`.
**Depends on:** P2, P3, P9
**Size:** L

**Goal:** The user-facing managed-instance wizard with capability-driven steps for bare metal and Docker.

**Scope:**
- Wizard UI: steps driven by `/api/panel/instance/capabilities` — public address, ports, TLS (enable/disable, cert/key path or upload), managed config settings, service actions; a preview step calling `/plan` showing diff + warnings (e.g., port/address change may drop the current session) and restart impact; apply with re-auth calling `/apply`; success/failure with rollback hint; draft stores no secrets (uploaded PEM/key never persisted in draft).
- Docker adapter: detect container environment; capabilities reflect what is possible: hot settings via existing Go settings APIs, mounted config files when present, restart/pull only through a configured host-side channel; otherwise show the exact `docker compose` command (e.g., `docker compose up -d`, `BETTERDESK_IMAGE_TAG` change) and mark "restart required". Never require mounting `docker.sock` by default; document optional host channel configuration.
- Entry points: hub box `managed-instance`, deep link, button on the Go Server management page; summary/confirmation consistent with other wizards; audit via backend.
- i18n keys + locale mirror; tests for capability-driven steps, Docker fallback text/command, draft secret exclusion; manual browser checks for both environments (simulate Docker detection where needed).

**Acceptance criteria:**
- [x] Wizard renders only supported operations per environment and calls plan before apply.
- [x] Critical apply requires re-auth; errors are actionable and rollback/restore path is explained.
- [x] Docker path never exposes docker.sock requirement by default and shows exact compose guidance when restart channel is unavailable.
- [x] Tests + browser verification recorded.

**Verification:**
- `cd betterdesk-server && go test ./web/... ./api/...`
- Manual browser checks: bare-metal-like local instance (plan → apply dry run / real if harness available) and Docker-detected environment (mocked capabilities + real container if available).

**Prompt:**

```text
You are working in the BetterDesk repository (F:\GitHub\BetterDesk, branch dev). Read AGENTS.md and docs/important/deployment-center-and-go-console-closure-plan.md, then execute ONLY phase P10 — Managed-instance wizard UI + Docker adapter.

Build the managed-instance wizard UI in the Go console driven by GET /api/panel/instance/capabilities: steps for public address, ports, TLS (paths or PEM upload), managed config settings, service actions; a preview step calling /api/panel/instance/plan with diff + warnings + restart impact; apply with re-auth calling /api/panel/instance/apply; draft stores no secrets (PEM/key never persisted). Implement the Docker adapter: detect container environment, expose only possible capabilities (hot settings via existing APIs, mounted config files, restart/pull only via configured host channel; otherwise show exact docker compose commands and mark restart required; never require docker.sock by default; document optional host channel). Entry points: hub box managed-instance, deep link, button on the Server management page. Add i18n keys + locale mirrors, tests for capability-driven steps/Docker fallback/draft exclusion, and perform and record manual browser checks for both environments.

Constraints: follow AGENTS.md and .cursor/rules; repository artifacts in English; reply to the user in Polish; work on dev; do not bump versions; leave unrelated dirty files untouched; when the phase is complete, commit and push the phase changes to dev so the worktree is free for the next prompt (include the supporters Thanks: trailer from AGENTS.md).

Completion protocol (mandatory):
- Run real verification: cd betterdesk-server && go test ./web/... ./api/...; run i18n checks; perform and record manual browser checks for bare-metal-like and Docker-detected environments (state clearly what was real vs simulated).
- Only when every acceptance criterion passes, update docs/important/deployment-center-and-go-console-closure-plan.md: change phase P10 status to DONE in the status table (date, short evidence: tests run + result, key files) and change its Status line.
- If blocked or incomplete, keep the status TODO and write down what remains.
- Commit and push the completed phase changes to dev (with the supporters Thanks: trailer from AGENTS.md) so the worktree is free for the next prompt; leave unrelated dirty files untouched.
- End your reply with: (a) completion report — scope, changed files, tests actually run and their results, environment used, known limitations, dependency state; (b) the ready-to-paste prompt for phase P11 copied from this plan (or a continuation prompt for P10 if unfinished).
```

---

### P11 — Small Node-only screens & deep links on Go APIs

**Status:** DONE (2026-12-31) — Go console now serves `/account/passwords` (`device.connect`, pageDef + template + JS/CSS island, peer-password vault APIs already existed), `/cross-platform` (`device.view`, full matrix/distribution/protocols/limitations port + new Go `/api/panel/cross-platform/{distribution,protocols,capabilities/{deviceId}}` handlers mirroring Node aggregation/scoping), and the public standalone `/browser-agent` (rdClientPageLimiter budget, `X-Robots-Tag: noindex, nofollow, noarchive`, `browser-agent.js/css` + `/browser-agent-sw.js`) and `/portal` pages (`publicPages` allowlist; public `GET /api/portal/installers` + `/downloads/{generic-agent,configured-agent}` handlers reading the shared release cache via `internal/portalreleases`; `/downloads-portal` alias redirects to `/portal`). Legacy Node deep links/redirects handled by `web/p11_routes.go`: `/organizations/:id` → `/organizations?org=:id` (organizations section), `/policies/:orgId` → `/policies?org=:orgId` (settings section) with Go `/policies` org preselect from `data-org-id`/`?org`, `/lab` → `/`, `/tenants` → `/organizations` (admin/super_admin; 403 otherwise), `/generator` → `/client-builds`, `/logout` GET → `/login` (POST 405; sign-out stays API), `/desktop-login` → `/login?desktop=1`, `/login/reset` + `/login-reset` mapped by `kind` to `/accept-invite?token=` or `/reset-password?token=`. Added `pageDef.Permission` direct RBAC gate, `TGroup` i18n helper, portal/file rate limiters, public PATH allowlist entry for `/api/portal/installers` (anonymous ceiling 4→5, route manifest 514→518), 27-locale `portal` + `browser_agent_page` groups (pl translated; other locales mirror English), closure tracker matrix updated (11 routes closed as go/redirect). Verification: `cd betterdesk-server && go test -count=1 ./web/... ./api/...` ok; `i18n-check.js --system go-web` exit 0 with only tracked soft fallbacks; asset drift and version verify exit 0; live `CONSOLE_UI=go PANEL_UI=go` Chromium checks on Windows with fresh SQLite + seeded release cache/configured Windows dir passed 38 checks across admin/viewer/plain/anon sessions (all ported pages, public pages, downloads, deep links, redirects and 403 gates; browser console showed only expected login-probe 401s, intentional 403/409 checks, and `/ws/panel-events` 502 because Node proxy is not configured in this isolated setup; no page errors). Known limitation: `/cross-platform` protocols returns empty codec/feature maps because `db.Peer` does not store `supported_codecs`/`supported_features`; release importing remains Node-owned by plan. Key files: `betterdesk-server/web/p11_routes.go`, `web/handler.go`, `web/pages.go`, `web/render.go`, `web/ratelimit.go`, `web/templates/pages/{account_passwords,cross_platform,browser_agent,downloads_portal,policies}.html`, `web/assets/{js,css}/{account-passwords,cross-platform,browser-agent,browser-agent-sw,portal}.*`, `api/cross_platform_handlers.go`, `api/portal_handlers.go`, `api/auth_public_paths.go`, `api/server.go`, `internal/portalreleases/portalreleases.go`, `web/i18n/*.json`, `web/testdata/console_closure_matrix.json`, `docs/api/openapi.json`, `api/testdata/route_patterns.golden.txt`.
**Depends on:** P0
**Size:** M

**Goal:** Close the small missing screens that do not need a new large backend.

**Scope (exact list from P0 audit):**
- `/account/passwords` — port `account-passwords.ejs` + JS/CSS to Go; add Go APIs for peer-password vault if missing (`/api/account/peer-passwords*`); betterrdp credentials already have Go handlers (`api/betterrdp_credentials.go`).
- `/cross-platform` — port screen (+ APIs if missing).
- `/browser-agent` — public support page (verify public/auth contract in P0; public routes need allowlist updates and tests).
- `/downloads-portal` — public page (verify auth), port or intentionally keep? P0 decided; implement accordingly.
- `/organizations/:id` — deep link parity (route or Go detail state); if Go `/organizations` already supports detail via query/state, add redirect/deep link.
- `/lab` → retire/redirect; `/tenants` → redirect to `/organizations`; `/login-reset`, `/desktop-login` → redirect to Go identity pages if legacy still reachable.
- For every ported page: template + JS island + CSS + `pageDef`, remove any deferral, contract tests (renders for roles, permission gating, 403), i18n keys + locale mirrors, update closure tracker from P0.

**Acceptance criteria:**
- [x] All listed routes are served by Go (page or redirect) with permission parity; no 404/placeholder.
- [x] Public pages keep correct auth/public allowlist tests.
- [x] Contract tests + tracker updated; browser check recorded.

**Verification:**
- `cd betterdesk-server && go test ./web/... ./api/...`
- Manual browser check of each route under appropriate role(s).

**Prompt:**

```text
You are working in the BetterDesk repository (F:\GitHub\BetterDesk, branch dev). Read AGENTS.md and docs/important/deployment-center-and-go-console-closure-plan.md (including the updated matrix from P0), then execute ONLY phase P11 — Small Node-only screens & deep links on Go APIs.

Port or redirect in the Go console: /account/passwords (port view + JS/CSS; add Go peer-password vault APIs if missing), /cross-platform, /browser-agent (public page per P0 auth finding), /downloads-portal, /organizations/:id deep link, /lab and /tenants and legacy /login-reset, /desktop-login redirects as decided in P0. For each ported page add template + JS island + CSS + pageDef, permission parity, contract tests (render for roles, gating, 403), i18n keys + locale mirrors, and update the P0 closure tracker entries. Add public-route allowlist tests where applicable.

Constraints: follow AGENTS.md and .cursor/rules; repository artifacts in English; reply to the user in Polish; work on dev; do not bump versions; leave unrelated dirty files untouched; when the phase is complete, commit and push the phase changes to dev so the worktree is free for the next prompt (include the supporters Thanks: trailer from AGENTS.md).

Completion protocol (mandatory):
- Run real verification: cd betterdesk-server && go test ./web/... ./api/...; run i18n checks; perform and record a manual browser check of every route under the correct role.
- Only when every acceptance criterion passes, update docs/important/deployment-center-and-go-console-closure-plan.md: change phase P11 status to DONE in the status table (date, short evidence: tests run + result, key files) and change its Status line.
- If blocked or incomplete, keep the status TODO and write down what remains.
- Commit and push the completed phase changes to dev (with the supporters Thanks: trailer from AGENTS.md) so the worktree is free for the next prompt; leave unrelated dirty files untouched.
- End your reply with: (a) completion report — scope, changed files, tests actually run and their results, environment used, known limitations, dependency state; (b) the ready-to-paste prompt for phase P12 copied from this plan (or a continuation prompt for P11 if unfinished).
```

---

### P12 — `/inventory` port (Go backend + page)

**Status:** DONE (2027-01-02) — inventory domain moved to Go: `db.InventoryStore` on SQLite and PostgreSQL reading/writing the shared `device_inventory`/`device_telemetry` tables, panel API via routereg (`GET /api/panel/inventory`, `GET /api/panel/inventory/{deviceId}`, `POST /api/panel/inventory/{deviceId}/collect` with `device.view`/`device.edit` and peer org scope; collect queues `collect.hardware` through the existing telemetry command queue), and the `/inventory` console page (template + `inventory.js` island + `inventory.css` + pageDef section `devices`, deferral removed) with contract tests, 4 new `inventory.*` keys in en/pl and English-fallback mirrors in the other 25 locales, closure tracker and OpenAPI updates. Verification: `cd betterdesk-server && go test -count=1 ./web/... ./api/... ./db/...` ok; `i18n-check.js --system go-web` exit 0; `sync-console-kit.js --check` exit 0; manual headless Chromium check on live `CONSOLE_UI=go PANEL_UI=go` console (:5612, fresh SQLite + seeded sample inventory) 38/38 checks passed (list, stats, search, detail modal, deep link, collect write, missing-device state, peer-list fallback). Node `/api/bd/*` ingestion stays in Node as rollback until P23.
**Depends on:** P0
**Size:** M/L

**Goal:** Move the hardware/software inventory domain and its screen from Node to Go.

**Scope:**
- Audit Node inventory implementation (routes/services/tables/API) and port data model + queries (SQLite + Postgres) + Go panel API (routereg, permissions: devices section `device.view` as in catalog).
- Go page `templates/pages/inventory.html` + `inventory.js` + CSS, `pageDef` with section `devices`, remove `Deferred: "node"`, rewrite placeholder/migration tests, add contract test; feature parity checklist from parity doc §6 (toolbar, empty/loading/error, gating, i18n, deep links).
- i18n keys + locale mirror; Node fallback stays until P24.
- Update closure tracker.

**Acceptance criteria:**
- [x] Inventory list/detail/actions available in Go with same permission gates; data read/write paths unified (no double write in Node after cutover noted for P23).
- [x] Contract tests + DB tests (SQLite/Postgres) pass; page renders without deferral.

**Verification:**
- `cd betterdesk-server && go test ./web/... ./api/... ./db/...`
- Manual browser check with sample devices/inventory data.

**Prompt:**

```text
You are working in the BetterDesk repository (F:\GitHub\BetterDesk, branch dev). Read AGENTS.md and docs/important/deployment-center-and-go-console-closure-plan.md, then execute ONLY phase P12 — /inventory port (Go backend + page).

Port the inventory domain from Node (web-nodejs/routes/inventory.routes.js and related services) to Go: DB models/queries for SQLite and PostgreSQL, Go panel API via routereg with catalog permissions, and the Go console page /inventory (template + JS + CSS + pageDef with section devices, remove Deferred node, rewrite placeholder tests, contract test per the affordance checklist). Add i18n keys + locale mirrors and update the P0 closure tracker. Keep Node writer intact for rollback until P23 but ensure the Go page reads/writes through Go.

Constraints: follow AGENTS.md and .cursor/rules; repository artifacts in English; reply to the user in Polish; work on dev; do not bump versions; leave unrelated dirty files untouched; when the phase is complete, commit and push the phase changes to dev so the worktree is free for the next prompt (include the supporters Thanks: trailer from AGENTS.md).

Completion protocol (mandatory):
- Run real verification: cd betterdesk-server && go test ./web/... ./api/... ./db/...; run i18n checks; perform and record a manual browser check with sample inventory data.
- Only when every acceptance criterion passes, update docs/important/deployment-center-and-go-console-closure-plan.md: change phase P12 status to DONE in the status table (date, short evidence: tests run + result, key files) and change its Status line.
- If blocked or incomplete, keep the status TODO and write down what remains.
- Commit and push the completed phase changes to dev (with the supporters Thanks: trailer from AGENTS.md) so the worktree is free for the next prompt; leave unrelated dirty files untouched.
- End your reply with: (a) completion report — scope, changed files, tests actually run and their results, environment used, known limitations, dependency state; (b) the ready-to-paste prompt for phase P13 copied from this plan (or a continuation prompt for P12 if unfinished).
```

---

### P13 — `/languages` port (Go backend + page)

**Status:** TODO
**Depends on:** P0
**Size:** M/L

**Goal:** Move the translation catalogue/language management domain and screen to Go.

**Scope:**
- Audit Node languages implementation (routes, services, tables/files, endpoints) and port to Go: catalogue storage/read/write, validation rules, any export/import or language pack behavior, permissions (`languages` section / `server.config`).
- Go page `/languages` + JS/CSS, `pageDef` section `languages`, remove deferral, rewrite placeholder tests, contract test, i18n keys + locale mirrors.
- Coordinate with Go console i18n leaf-key parity tests (nested keys only); update closure tracker.

**Acceptance criteria:**
- [ ] Language catalogue management available in Go with same gates and data semantics.
- [ ] Contract/DB tests pass; placeholder removed.

**Verification:**
- `cd betterdesk-server && go test ./web/... ./api/... ./db/...`
- Manual browser check: list/edit/save a language string and verify persistence.

**Prompt:**

```text
You are working in the BetterDesk repository (F:\GitHub\BetterDesk, branch dev). Read AGENTS.md and docs/important/deployment-center-and-go-console-closure-plan.md, then execute ONLY phase P13 — /languages port (Go backend + page).

Port the languages domain from Node (web-nodejs/routes/languages.routes.js and related services) to Go: storage, validation, panel API via routereg with the languages section permission, and the Go console page /languages (template + JS + CSS + pageDef with section languages, remove Deferred node, rewrite placeholder tests, contract test). Preserve the Go console i18n leaf-key parity rules (nested keys). Add i18n keys + locale mirrors and update the P0 closure tracker.

Constraints: follow AGENTS.md and .cursor/rules; repository artifacts in English; reply to the user in Polish; work on dev; do not bump versions; leave unrelated dirty files untouched; when the phase is complete, commit and push the phase changes to dev so the worktree is free for the next prompt (include the supporters Thanks: trailer from AGENTS.md).

Completion protocol (mandatory):
- Run real verification: cd betterdesk-server && go test ./web/... ./api/... ./db/...; run i18n checks; perform and record a manual browser check (list/edit/save a string and verify persistence).
- Only when every acceptance criterion passes, update docs/important/deployment-center-and-go-console-closure-plan.md: change phase P13 status to DONE in the status table (date, short evidence: tests run + result, key files) and change its Status line.
- If blocked or incomplete, keep the status TODO and write down what remains.
- Commit and push the completed phase changes to dev (with the supporters Thanks: trailer from AGENTS.md) so the worktree is free for the next prompt; leave unrelated dirty files untouched.
- End your reply with: (a) completion report — scope, changed files, tests actually run and their results, environment used, known limitations, dependency state; (b) the ready-to-paste prompt for phase P14 copied from this plan (or a continuation prompt for P13 if unfinished).
```

---

### P14 — `/toolkit` port (Go backend + page)

**Status:** TODO
**Depends on:** P0
**Size:** M

**Goal:** Move the bulk-operations toolkit screen and its backend to Go.

**Scope:**
- Audit Node toolkit routes/services/actions and port to Go: bulk actions over selected devices, permission gates (`toolkit`/`remote` section access, `device.connect`/`device.edit`), any long-running job semantics/audit.
- Go page `/toolkit` + JS/CSS, `pageDef` section `toolkit`, remove deferral, placeholder tests rewrite, contract test, i18n keys + locale mirrors, closure tracker update.

**Acceptance criteria:**
- [ ] Toolkit actions work in Go with same gates and audit; no deferred placeholder.
- [ ] Tests + browser check.

**Verification:**
- `cd betterdesk-server && go test ./web/... ./api/...`
- Manual browser check of at least one bulk action path (or harnessed command).

**Prompt:**

```text
You are working in the BetterDesk repository (F:\GitHub\BetterDesk, branch dev). Read AGENTS.md and docs/important/deployment-center-and-go-console-closure-plan.md, then execute ONLY phase P14 — /toolkit port (Go backend + page).

Port the toolkit domain from Node (web-nodejs/routes/toolkit.routes.js and related services) to Go: bulk-action endpoints via routereg with matching permission gates and audit, and the Go console page /toolkit (template + JS + CSS + pageDef with section toolkit, remove Deferred node, rewrite placeholder tests, contract test). Add i18n keys + locale mirrors and update the P0 closure tracker.

Constraints: follow AGENTS.md and .cursor/rules; repository artifacts in English; reply to the user in Polish; work on dev; do not bump versions; leave unrelated dirty files untouched; when the phase is complete, commit and push the phase changes to dev so the worktree is free for the next prompt (include the supporters Thanks: trailer from AGENTS.md).

Completion protocol (mandatory):
- Run real verification: cd betterdesk-server && go test ./web/... ./api/...; run i18n checks; perform and record a manual browser check of a toolkit action path.
- Only when every acceptance criterion passes, update docs/important/deployment-center-and-go-console-closure-plan.md: change phase P14 status to DONE in the status table (date, short evidence: tests run + result, key files) and change its Status line.
- If blocked or incomplete, keep the status TODO and write down what remains.
- Commit and push the completed phase changes to dev (with the supporters Thanks: trailer from AGENTS.md) so the worktree is free for the next prompt; leave unrelated dirty files untouched.
- End your reply with: (a) completion report — scope, changed files, tests actually run and their results, environment used, known limitations, dependency state; (b) the ready-to-paste prompt for phase P15 copied from this plan (or a continuation prompt for P14 if unfinished).
```

---

### P15 — `/attestation` + `/server-attestation` port

**Status:** TODO
**Depends on:** P0
**Size:** L

**Goal:** Move both attestation screens and their backends to Go.

**Scope:**
- Audit Node `attestation` (policies route -> attestation view) and `server-attestation` implementations (routes, services, tables, benchmark/attestation logic, permissions `server.attestation`).
- Port backends to Go (DB SQLite+Postgres where persisted; computation/benchmark code paths) with routereg APIs, permission gates and audit; port both pages (`/attestation`, `/server-attestation`) with templates/JS/CSS, remove deferrals, rewrite placeholder tests, contract tests; i18n keys + locale mirrors; closure tracker update.

**Acceptance criteria:**
- [ ] Both pages fully functional in Go with matching permission gates and data.
- [ ] Tests (DB, handlers, page contracts) + browser check.

**Verification:**
- `cd betterdesk-server && go test ./web/... ./api/... ./db/...`
- Manual browser check of both pages including an attestation run where applicable.

**Prompt:**

```text
You are working in the BetterDesk repository (F:\GitHub\BetterDesk, branch dev). Read AGENTS.md and docs/important/deployment-center-and-go-console-closure-plan.md, then execute ONLY phase P15 — /attestation + /server-attestation port.

Port the attestation and server-attestation domains from Node (web-nodejs/routes/policies.routes.js attestation render, server-attestation.routes.js and related services) to Go: persistence (SQLite + PostgreSQL where applicable), computation/benchmark paths, routereg APIs with matching permissions and audit, and both Go console pages /attestation and /server-attestation (templates + JS + CSS + pageDef, remove Deferred node, rewrite placeholder tests, contract tests). Add i18n keys + locale mirrors and update the P0 closure tracker.

Constraints: follow AGENTS.md and .cursor/rules; repository artifacts in English; reply to the user in Polish; work on dev; do not bump versions; leave unrelated dirty files untouched; when the phase is complete, commit and push the phase changes to dev so the worktree is free for the next prompt (include the supporters Thanks: trailer from AGENTS.md).

Completion protocol (mandatory):
- Run real verification: cd betterdesk-server && go test ./web/... ./api/... ./db/...; run i18n checks; perform and record a manual browser check of both pages (including an attestation run where applicable).
- Only when every acceptance criterion passes, update docs/important/deployment-center-and-go-console-closure-plan.md: change phase P15 status to DONE in the status table (date, short evidence: tests run + result, key files) and change its Status line.
- If blocked or incomplete, keep the status TODO and write down what remains.
- Commit and push the completed phase changes to dev (with the supporters Thanks: trailer from AGENTS.md) so the worktree is free for the next prompt; leave unrelated dirty files untouched.
- End your reply with: (a) completion report — scope, changed files, tests actually run and their results, environment used, known limitations, dependency state; (b) the ready-to-paste prompt for phase P16 copied from this plan (or a continuation prompt for P15 if unfinished).
```

---

### P16 — `/resource-control` port

**Status:** TODO
**Depends on:** P0
**Size:** M

**Goal:** Move the resource-control screen and backend to Go.

**Scope:**
- Audit Node resource-control routes/services/tables and port to Go: settings/limits enforcement logic + APIs with `resource-control` section permission (`server.config`), DB SQLite+Postgres; port page with template/JS/CSS, remove deferral, rewrite placeholder tests, contract test; i18n + locale mirrors; closure tracker update.

**Acceptance criteria:**
- [ ] Resource-control configuration works in Go with same gates and persisted effect.
- [ ] Tests + browser check.

**Verification:**
- `cd betterdesk-server && go test ./web/... ./api/... ./db/...`
- Manual browser check: change a resource limit and confirm it is saved/applied.

**Prompt:**

```text
You are working in the BetterDesk repository (F:\GitHub\BetterDesk, branch dev). Read AGENTS.md and docs/important/deployment-center-and-go-console-closure-plan.md, then execute ONLY phase P16 — /resource-control port.

Port the resource-control domain from Node (web-nodejs/routes/resource-control.routes.js and related services) to Go: persistence and enforcement logic (SQLite + PostgreSQL), routereg APIs with the resource-control section permission, and the Go console page /resource-control (template + JS + CSS + pageDef, remove Deferred node, rewrite placeholder tests, contract test). Add i18n keys + locale mirrors and update the P0 closure tracker.

Constraints: follow AGENTS.md and .cursor/rules; repository artifacts in English; reply to the user in Polish; work on dev; do not bump versions; leave unrelated dirty files untouched; when the phase is complete, commit and push the phase changes to dev so the worktree is free for the next prompt (include the supporters Thanks: trailer from AGENTS.md).

Completion protocol (mandatory):
- Run real verification: cd betterdesk-server && go test ./web/... ./api/... ./db/...; run i18n checks; perform and record a manual browser check (change a limit and verify persistence/effect).
- Only when every acceptance criterion passes, update docs/important/deployment-center-and-go-console-closure-plan.md: change phase P16 status to DONE in the status table (date, short evidence: tests run + result, key files) and change its Status line.
- If blocked or incomplete, keep the status TODO and write down what remains.
- Commit and push the completed phase changes to dev (with the supporters Thanks: trailer from AGENTS.md) so the worktree is free for the next prompt; leave unrelated dirty files untouched.
- End your reply with: (a) completion report — scope, changed files, tests actually run and their results, environment used, known limitations, dependency state; (b) the ready-to-paste prompt for phase P17 copied from this plan (or a continuation prompt for P16 if unfinished).
```

---

### P17 — `/cdap-studio` port (+ CDAP sub-routes/deep links)

**Status:** TODO
**Depends on:** P0
**Size:** L

**Goal:** Move the CDAP flow studio and CDAP device deep links to Go.

**Scope:**
- Audit Node cdap-studio implementation (flows CRUD, deploy, test, export/import, templates; storage; permissions operator/`cdap` section) and port backend to Go (SQLite+Postgres if persisted) with routereg APIs, permission gates and audit; port `/cdap-studio` page with template/JS/CSS, remove deferral, rewrite placeholder tests, contract test.
- Verify `/cdap/devices` and `/cdap/devices/:id` Node deep links: either Go `/cdap` handles them (add redirect/query mapping) or port the sub-routes.
- i18n keys + locale mirrors; closure tracker update.

**Acceptance criteria:**
- [ ] Studio flows CRUD/deploy/test/import/export work in Go with matching permissions; deep links open the right Go view.
- [ ] Tests + browser check.

**Verification:**
- `cd betterdesk-server && go test ./web/... ./api/... ./db/...`
- Manual browser check: create/edit/test a flow, open a CDAP device deep link.

**Prompt:**

```text
You are working in the BetterDesk repository (F:\GitHub\BetterDesk, branch dev). Read AGENTS.md and docs/important/deployment-center-and-go-console-closure-plan.md, then execute ONLY phase P17 — /cdap-studio port (+ CDAP sub-routes/deep links).

Port the CDAP studio domain from Node (web-nodejs/routes/cdap-studio.routes.js and related services) to Go: flow storage (SQLite + PostgreSQL where applicable), routereg APIs for flows CRUD/deploy/test/export/import/templates with matching permissions and audit, and the Go console page /cdap-studio (template + JS + CSS + pageDef, remove Deferred node, rewrite placeholder tests, contract test). Verify and close the /cdap/devices and /cdap/devices/:id deep links (redirect/mapping in Go /cdap or ported sub-routes). Add i18n keys + locale mirrors and update the P0 closure tracker.

Constraints: follow AGENTS.md and .cursor/rules; repository artifacts in English; reply to the user in Polish; work on dev; do not bump versions; leave unrelated dirty files untouched; when the phase is complete, commit and push the phase changes to dev so the worktree is free for the next prompt (include the supporters Thanks: trailer from AGENTS.md).

Completion protocol (mandatory):
- Run real verification: cd betterdesk-server && go test ./web/... ./api/... ./db/...; run i18n checks; perform and record a manual browser check (create/edit/test a flow, open a CDAP device deep link).
- Only when every acceptance criterion passes, update docs/important/deployment-center-and-go-console-closure-plan.md: change phase P17 status to DONE in the status table (date, short evidence: tests run + result, key files) and change its Status line.
- If blocked or incomplete, keep the status TODO and write down what remains.
- Commit and push the completed phase changes to dev (with the supporters Thanks: trailer from AGENTS.md) so the worktree is free for the next prompt; leave unrelated dirty files untouched.
- End your reply with: (a) completion report — scope, changed files, tests actually run and their results, environment used, known limitations, dependency state; (b) the ready-to-paste prompt for phase P18 copied from this plan (or a continuation prompt for P17 if unfinished).
```

---

### P18 — `/client-builds` screen + panel APIs in Go

**Status:** TODO
**Depends on:** P0
**Size:** L

**Goal:** Bring the client builds catalogue screen and its panel APIs to Go.

**Scope:**
- Audit Node client-builds routes/services (`client-builds.routes.js`, `services/clientBuildService.js` or equivalent, `/api/panel/client-builds*`: list, sync, packages, publish, refresh-tokens; build catalogue tables) and the existing Go `api/client_build_handlers.go` coverage; port missing endpoints/persistence to Go, keep response shapes compatible with existing islands or adapt the Go page JS.
- Go page `/client-builds` (`pageDef` section `devices`), template/JS/CSS matching current Go console look, permission gates (`device.view` read, `device.edit` writes), contract test, i18n keys + locale mirrors, closure tracker update. Build execution itself is P19; this phase covers the catalogue screen and metadata APIs in Go.

**Acceptance criteria:**
- [ ] `/client-builds` renders and manages the build catalogue in Go; all panel client-builds endpoints exist in Go with tests.
- [ ] Contract + handler tests + browser check.

**Verification:**
- `cd betterdesk-server && go test ./web/... ./api/... ./db/...`
- Manual browser check: list, sync/publish path (harnessed if host build absent), permission gating.

**Prompt:**

```text
You are working in the BetterDesk repository (F:\GitHub\BetterDesk, branch dev). Read AGENTS.md and docs/important/deployment-center-and-go-console-closure-plan.md, then execute ONLY phase P18 — /client-builds screen + panel APIs in Go.

Audit web-nodejs/routes/client-builds.routes.js, related services and existing Go api/client_build_handlers.go. Port missing /api/panel/client-builds* endpoints and catalogue persistence to Go (SQLite + PostgreSQL), with device.view read and device.edit write gates. Add the Go console page /client-builds (pageDef section devices, template + JS + CSS, contract test, deep-link/state support), matching the Go console's look. Add i18n keys + locale mirrors and update the P0 closure tracker. Build execution itself belongs to P19; do not duplicate it here.

Constraints: follow AGENTS.md and .cursor/rules; repository artifacts in English; reply to the user in Polish; work on dev; do not bump versions; leave unrelated dirty files untouched; when the phase is complete, commit and push the phase changes to dev so the worktree is free for the next prompt (include the supporters Thanks: trailer from AGENTS.md).

Completion protocol (mandatory):
- Run real verification: cd betterdesk-server && go test ./web/... ./api/... ./db/...; run i18n checks; perform and record a manual browser check (catalogue list, publish/sync path, permission gating).
- Only when every acceptance criterion passes, update docs/important/deployment-center-and-go-console-closure-plan.md: change phase P18 status to DONE in the status table (date, short evidence: tests run + result, key files) and change its Status line.
- If blocked or incomplete, keep the status TODO and write down what remains.
- Commit and push the completed phase changes to dev (with the supporters Thanks: trailer from AGENTS.md) so the worktree is free for the next prompt; leave unrelated dirty files untouched.
- End your reply with: (a) completion report — scope, changed files, tests actually run and their results, environment used, known limitations, dependency state; (b) the ready-to-paste prompt for phase P19 copied from this plan (or a continuation prompt for P18 if unfinished).
```

---

### P19 — `/generator` + agent builds integration in Go

**Status:** TODO
**Depends on:** P0, P18
**Size:** L

**Goal:** Bring the agent generator and bundle build flow to the Go console without requiring the Node console process.

**Scope:**
- Audit Node `generator.routes.js` (bundles, defaults, settings, build-status, platforms, config, `/d/:publicId` public download routes, `agent-download.ejs`, build workers `clientBuilderService` / `localClientBuilder` / `agentClientBuildWorker`).
- Port generator UI routes (`/generator`, `/agents` alias) and `/api/generator/*` + `/d/:publicId` public download endpoints to Go (routereg class public/client/panel as appropriate; public allowlist tests). Move build invocation to a host-side path available without Node (e.g., Go orchestrating the build worker binary/script through hostd/exec with allow-listed commands, or port the worker) — document the chosen architecture in this plan/phase report and keep artifact verification/checksums.
- Bundle persistence in Go (SQLite+Postgres) where stored; permission gates (admin / `enrollment.manage` per current routes); contract tests, public-route allowlist tests, i18n keys + locale mirrors, closure tracker update.

**Acceptance criteria:**
- [ ] Generator screen, bundle APIs and public download endpoints work from Go; build can be triggered and completed without Node console.
- [ ] Security tests for public download routes and host exec allow-list.
- [ ] Tests + browser check; clear note on what was verified on real build toolchain vs simulated.

**Verification:**
- `cd betterdesk-server && go test ./web/... ./api/... ./db/...`
- Manual browser check: generator page, create/trigger build (or documented harness), public download link.

**Prompt:**

```text
You are working in the BetterDesk repository (F:\GitHub\BetterDesk, branch dev). Read AGENTS.md and docs/important/deployment-center-and-go-console-closure-plan.md, then execute ONLY phase P19 — /generator + agent builds integration in Go.

Audit web-nodejs/routes/generator.routes.js, agent-download view and build worker services. Port to Go: generator UI routes (/generator and /agents alias), /api/generator/* endpoints, /d/:publicId public download routes and bundle persistence (SQLite + PostgreSQL), with matching permission gates and public-route allowlist tests. Move build invocation to a host-side path that works without the Node console (Go orchestrating the build worker through hostd/exec with an allow-list, or porting the worker) and document the architecture; keep artifact verification/checksums. Add contract tests, i18n keys + locale mirrors, and update the P0 closure tracker.

Constraints: follow AGENTS.md and .cursor/rules; repository artifacts in English; reply to the user in Polish; work on dev; do not bump versions; leave unrelated dirty files untouched; when the phase is complete, commit and push the phase changes to dev so the worktree is free for the next prompt (include the supporters Thanks: trailer from AGENTS.md).

Completion protocol (mandatory):
- Run real verification: cd betterdesk-server && go test ./web/... ./api/... ./db/...; run i18n checks; perform and record a manual browser check (generator page, build trigger or documented harness, public download link), stating clearly what was real toolchain vs simulated.
- Only when every acceptance criterion passes, update docs/important/deployment-center-and-go-console-closure-plan.md: change phase P19 status to DONE in the status table (date, short evidence: tests run + result, key files) and change its Status line.
- If blocked or incomplete, keep the status TODO and write down what remains.
- Commit and push the completed phase changes to dev (with the supporters Thanks: trailer from AGENTS.md) so the worktree is free for the next prompt; leave unrelated dirty files untouched.
- End your reply with: (a) completion report — scope, changed files, tests actually run and their results, environment used, known limitations, dependency state; (b) the ready-to-paste prompt for phase P20 copied from this plan (or a continuation prompt for P19 if unfinished).
```

---

### P20 — `/quick-support` port

**Status:** TODO
**Depends on:** P0
**Size:** L

**Goal:** Move the Quick Support screens and artifact endpoints to Go.

**Scope:**
- Audit Node `quick-support.routes.js` (page `/quick-support`, `/quick-support-download`, `/qs/:agentId/download`, `/qs/:agentId/manifest`, `/qs/:agentId/profile`, `/qs/:agentId/download/:platform/:arch/:format`, related services/storage, and existing Go `quick_support_*` endpoints) and port missing pieces to Go, keeping rate limiting and operator permission parity.
- Go pages `/quick-support` (+ download page), template/JS/CSS, `pageDef`, contract tests, i18n keys + locale mirrors, closure tracker update, security tests for artifact download paths (path confinement, headers).

**Acceptance criteria:**
- [ ] Quick Support builder and download endpoints work from Go with operator gating and rate limiting.
- [ ] Path-confinement/security tests; contract tests; browser check.

**Verification:**
- `cd betterdesk-server && go test ./web/... ./api/...`
- Manual browser check: page loads, package/artifact endpoints answer correctly (or documented harness).

**Prompt:**

```text
You are working in the BetterDesk repository (F:\GitHub\BetterDesk, branch dev). Read AGENTS.md and docs/important/deployment-center-and-go-console-closure-plan.md, then execute ONLY phase P20 — /quick-support port.

Audit web-nodejs/routes/quick-support.routes.js, quick-support views and related services plus existing Go quick_support endpoints. Port missing endpoints and storage to Go: /quick-support page, /quick-support-download, /qs/:agentId/download|manifest|profile and platform artifact downloads, with operator permission gating, rate limiting and path confinement. Add Go pageDef entries, templates, JS/CSS, contract tests, security tests for artifact paths, i18n keys + locale mirrors, and update the P0 closure tracker.

Constraints: follow AGENTS.md and .cursor/rules; repository artifacts in English; reply to the user in Polish; work on dev; do not bump versions; leave unrelated dirty files untouched; when the phase is complete, commit and push the phase changes to dev so the worktree is free for the next prompt (include the supporters Thanks: trailer from AGENTS.md).

Completion protocol (mandatory):
- Run real verification: cd betterdesk-server && go test ./web/... ./api/...; run i18n checks; perform and record a manual browser check of the page and artifact endpoints (or documented harness).
- Only when every acceptance criterion passes, update docs/important/deployment-center-and-go-console-closure-plan.md: change phase P20 status to DONE in the status table (date, short evidence: tests run + result, key files) and change its Status line.
- If blocked or incomplete, keep the status TODO and write down what remains.
- Commit and push the completed phase changes to dev (with the supporters Thanks: trailer from AGENTS.md) so the worktree is free for the next prompt; leave unrelated dirty files untouched.
- End your reply with: (a) completion report — scope, changed files, tests actually run and their results, environment used, known limitations, dependency state; (b) the ready-to-paste prompt for phase P21 copied from this plan (or a continuation prompt for P20 if unfinished).
```

---

### P21 — Chat attachments/search + commercialization email APIs to Go

**Status:** TODO
**Depends on:** P0
**Size:** M

**Goal:** Remove the two remaining Node-owned REST carve-outs used by Go pages (`/api/chat/upload`, `/api/chat/search`, `/api/chat/files/*`, `/api/panel/commercialization/*`).

**Scope:**
- Port chat attachment upload storage, file serving (safe names, content-type, auth, size limits), message search and commercialization email-config/SMTP-status endpoints to Go (DB/file storage migration path documented; Node carve-outs in `nodeOwnedPath` removed for these paths). The `/ws/chat*` relay stays on Node per the permanent carve-out and is still proxied.
- Removed carve-out paths must be covered by tests (Go handlers, auth, path/traversal, upload limits, permission gates); update `handler.go` tests and closure tracker.
- i18n N/A (API only); update `panel-api-v1.md` / OpenAPI if routes change.

**Acceptance criteria:**
- [ ] Chat upload/search/files and commercialization email config are served by Go; Node carve-out entries removed; existing Go pages work end-to-end.
- [ ] Security tests (upload validation, path confinement, permissions) pass.

**Verification:**
- `cd betterdesk-server && go test ./web/... ./api/... ./db/...`
- Manual browser check: upload/search a chat attachment from the Go chat page; save commercialization email config.

**Prompt:**

```text
You are working in the BetterDesk repository (F:\GitHub\BetterDesk, branch dev). Read AGENTS.md and docs/important/deployment-center-and-go-console-closure-plan.md, then execute ONLY phase P21 — Chat attachments/search + commercialization email APIs to Go.

Port to Go: /api/chat/upload, /api/chat/search, /api/chat/files/* (storage, safe names, content type, auth, size limits) and /api/panel/commercialization/* (email-config, smtp-status) from web-nodejs/routes and services. Remove those carve-outs from nodeOwnedPath (keep /ws/chat* relay proxied on Node). Document storage migration for existing attachments. Add handler/auth/upload/path-confinement/permission tests, update handler and closure tracker tests, and update API docs/OpenAPI.

Constraints: follow AGENTS.md and .cursor/rules; repository artifacts in English; reply to the user in Polish; work on dev; do not bump versions; leave unrelated dirty files untouched; when the phase is complete, commit and push the phase changes to dev so the worktree is free for the next prompt (include the supporters Thanks: trailer from AGENTS.md).

Completion protocol (mandatory):
- Run real verification: cd betterdesk-server && go test ./web/... ./api/... ./db/...; perform and record a manual browser check (upload/search an attachment from the Go chat page; save commercialization email config).
- Only when every acceptance criterion passes, update docs/important/deployment-center-and-go-console-closure-plan.md: change phase P21 status to DONE in the status table (date, short evidence: tests run + result, key files) and change its Status line.
- If blocked or incomplete, keep the status TODO and write down what remains.
- Commit and push the completed phase changes to dev (with the supporters Thanks: trailer from AGENTS.md) so the worktree is free for the next prompt; leave unrelated dirty files untouched.
- End your reply with: (a) completion report — scope, changed files, tests actually run and their results, environment used, known limitations, dependency state; (b) the ready-to-paste prompt for phase P22 copied from this plan (or a continuation prompt for P21 if unfinished).
```

---

### P22 — Host operations closure: backup restore, PTY terminal, raw config

**Status:** TODO
**Depends on:** P0, P9
**Size:** L

**Goal:** Close the remaining host-operation gaps so the Go console's server management is complete without Node-only functionality.

**Scope:**
- **Backup restore in Go:** port restore semantics (SQLite and PostgreSQL, safety checks, service stop/backup-of-current, restart via hostd; Docker messaging) as panel API endpoints with elevation + audit + tests; wire the restore control in the Go settings/backup UI (P8 left a link; complete it here or expose the action).
- **Host PTY terminal / raw config:** move the server-management terminal/config capabilities behind hostd/hostexec (allow-listed commands/paths, audit, short-lived session, permission `server.config`); decide and implement whether `/ws/server-management/terminal` is served natively by Go (narrow the nodeOwnedPath carve-out for this one path) or remains proxied; make sure the files tab (`/api/system/files`) and services tab work through Go with safe confinement.
- Port any Node-only APIs needed (`/api/system/files`, terminal WS, config read/write) with security tests (path confinement, injection, allow-lists) and route manifest/OpenAPI updates; closure tracker update.

**Acceptance criteria:**
- [ ] Backup create/list/restore works from Go on SQLite and PostgreSQL (tested on real fixtures); failure path leaves service recoverable.
- [ ] Server-management tabs (overview, terminal, files, services) are fully functional from the Go console; no Node-only endpoint required for them.
- [ ] Security tests + audit events; route docs updated.

**Verification:**
- `cd betterdesk-server && go test ./web/... ./api/... ./db/... ./cmd/hostd/... ./internal/hostops/...`
- Manual/harness check: create and restore a backup; run a command in the Go terminal; read/write an allow-listed config; state clearly what was real daemon vs simulated.

**Prompt:**

```text
You are working in the BetterDesk repository (F:\GitHub\BetterDesk, branch dev). Read AGENTS.md and docs/important/deployment-center-and-go-console-closure-plan.md, then execute ONLY phase P22 — Host operations closure: backup restore, PTY terminal, raw config.

Implement in Go: (1) backup restore (SQLite + PostgreSQL semantics, safety checks, current-state backup, service stop/restart via hostd, Docker guidance) with panel endpoints, elevation, audit, tests, and wire the restore control into the Go backup UI; (2) host terminal/PTY and raw config read/write behind hostd/hostexec allow-lists with audit, short-lived session and server.config permission; make /api/system/files and services work through Go with safe path confinement; decide and implement whether /ws/server-management/terminal is served natively by Go (narrow nodeOwnedPath for that single path) or stays proxied. Add security tests (confinement, injection, allow-lists), update route manifest/OpenAPI and the P0 closure tracker.

Constraints: follow AGENTS.md and .cursor/rules; repository artifacts in English; reply to the user in Polish; work on dev; do not bump versions; leave unrelated dirty files untouched; when the phase is complete, commit and push the phase changes to dev so the worktree is free for the next prompt (include the supporters Thanks: trailer from AGENTS.md).

Completion protocol (mandatory):
- Run real verification: cd betterdesk-server && go test ./web/... ./api/... ./db/... ./cmd/hostd/... ./internal/hostops/...; perform and record manual or harnessed checks (backup restore, terminal command, allow-listed config read/write), stating clearly what was real daemon vs simulated.
- Only when every acceptance criterion passes, update docs/important/deployment-center-and-go-console-closure-plan.md: change phase P22 status to DONE in the status table (date, short evidence: tests run + result, key files) and change its Status line.
- If blocked or incomplete, keep the status TODO and write down what remains.
- Commit and push the completed phase changes to dev (with the supporters Thanks: trailer from AGENTS.md) so the worktree is free for the next prompt; leave unrelated dirty files untouched.
- End your reply with: (a) completion report — scope, changed files, tests actually run and their results, environment used, known limitations, dependency state; (b) the ready-to-paste prompt for phase P23 copied from this plan (or a continuation prompt for P22 if unfinished).
```

---

### P23 — Single-writer data ownership closure

**Status:** TODO
**Depends on:** P11–P22
**Size:** M/L

**Goal:** Ensure every moved domain has one write owner (Go) and remove the remaining double-write/duplication risks listed in the parity document (P4).

**Scope:**
- Apply the P0 audit findings: branding (Node `services/brandingService.js` vs Go handlers), users (`services/userSync.js` and Node role map vs Go user CRUD), backup/migration ownership, sessions/handoff contract, panel access policies / `client_feature_policies`, permission catalog copies, i18n catalog duplication (only if still split), audit streams. Goal: Go is the single writer for every domain now served by the Go console; Node remains only reader/proxy/permanent carve-out.
- Use/extend `web/no_double_write_test.go` and add tests proving Node writers are behind owner switches defaulting to Go (or removed where the domain is fully Go-owned). Keep rollback switches where the strangler doc requires them during transition.
- Document remaining intentional dual paths (if any) in `console-backend-strangler.md` / `go-console-parity-and-api-surface.md`.

**Acceptance criteria:**
- [ ] Each domain has exactly one write owner (Go); tests enforce it; no regressions in Node console fallback paths that remain.
- [ ] Docs updated; parity document status tables reflect the closed items.

**Verification:**
- `cd betterdesk-server && go test ./...` (full relevant suite)
- `cd web-nodejs && npm test` (record known pre-existing failures if still present)
- Spot-check runtime writes on both engines where feasible.

**Prompt:**

```text
You are working in the BetterDesk repository (F:\GitHub\BetterDesk, branch dev). Read AGENTS.md and docs/important/deployment-center-and-go-console-closure-plan.md (P0 audit + sections 3.3), then execute ONLY phase P23 — Single-writer data ownership closure.

Close the remaining data-ownership duplications from the parity audit: branding (Node brandingService vs Go handlers), users (userSync and Node role map vs Go user CRUD), backup/migration ownership, sessions/handoff contract, panel access policies / client_feature_policies, permission catalog copies, i18n catalog duplication (if still split), audit streams. Make Go the single writer for every domain served by the Go console; Node stays reader/proxy/permanent carve-out. Extend web/no_double_write_test.go and add tests proving each Node writer is behind an owner switch defaulting to Go or removed. Keep required rollback flags during transition and document any intentional dual path in console-backend-strangler.md and go-console-parity-and-api-surface.md. Update the plan's closure notes.

Constraints: follow AGENTS.md and .cursor/rules; repository artifacts in English; reply to the user in Polish; work on dev; do not bump versions; leave unrelated dirty files untouched; when the phase is complete, commit and push the phase changes to dev so the worktree is free for the next prompt (include the supporters Thanks: trailer from AGENTS.md).

Completion protocol (mandatory):
- Run real verification: cd betterdesk-server && go test ./... (relevant packages at minimum) and cd web-nodejs && npm test; record results and any pre-existing failures; spot-check runtime writes where feasible.
- Only when every acceptance criterion passes, update docs/important/deployment-center-and-go-console-closure-plan.md: change phase P23 status to DONE in the status table (date, short evidence: tests run + result, key files) and change its Status line.
- If blocked or incomplete, keep the status TODO and write down what remains.
- Commit and push the completed phase changes to dev (with the supporters Thanks: trailer from AGENTS.md) so the worktree is free for the next prompt; leave unrelated dirty files untouched.
- End your reply with: (a) completion report — scope, changed files, tests actually run and their results, environment used, known limitations, dependency state; (b) the ready-to-paste prompt for phase P24 copied from this plan (or a continuation prompt for P23 if unfinished).
```

---

### P24 — Default console cutover to Go (flags, installers, Docker, docs)

**Status:** TODO
**Depends on:** P11–P23
**Size:** M

**Goal:** Make the complete Go-hosted console the shipped default while keeping `PANEL_UI=node`/`CONSOLE_UI=node` as rollback and Node for permanent carve-outs.

**Scope:**
- Flip defaults in code/config: `CONSOLE_UI` and `PANEL_UI` default to `go` (with Node proxy/handoff for carve-outs); verify `CONSOLE_UI=node` rollback still works; update installer env templates (`betterdesk.sh`, `betterdesk.ps1`, Docker entrypoints/compose defaults, docs example env files) so new and upgraded installs serve the Go console on the primary panel port; keep Node running for `/remote*`, `/ws/*`, MeshCentral and as rollback.
- Ensure every page in `pages.go` has `Deferred` empty (zero deferred entries), parity test updated from "36 registry pages" assertion to the new registry size, closure tracker permanent set only.
- Update docs: `console-backend-strangler.md`, `go-console-parity-and-api-surface.md` (status tables), `docs/CONNECTION_PORTS.md` if ports wording changes, installation/upgrade docs; CHANGELOG entry (English).
- Tests: config default tests, installer tests/dry-run, Docker smoke (if harness exists), rollback test for `PANEL_UI=node`.

**Acceptance criteria:**
- [ ] Default startup serves the Go console end-to-end; no deferred pages remain; parity/tracker tests pin `go` for every closed route.
- [ ] Rollback flags documented and tested; installers/Docker updated and verified.
- [ ] Docs + CHANGELOG updated.

**Verification:**
- `cd betterdesk-server && go test ./...` (or full relevant suite incl. config/web/api)
- `cd web-nodejs && npm test`
- Installer/Docker config checks; manual smoke: fresh Go console login on default config.

**Prompt:**

```text
You are working in the BetterDesk repository (F:\GitHub\BetterDesk, branch dev). Read AGENTS.md and docs/important/deployment-center-and-go-console-closure-plan.md, then execute ONLY phase P24 — Default console cutover to Go (flags, installers, Docker, docs).

Verify prerequisites: zero Deferred pages in betterdesk-server/web/pages.go, closure tracker shows all panel routes as go or permanent-node-carveout, and P11-P23 are DONE in the plan status table. Then switch defaults: CONSOLE_UI and PANEL_UI default to go (Node proxy/handoff remains for /remote*, /ws/*, MeshCentral; CONSOLE_UI=node / PANEL_UI=node remain working rollback). Update installer env templates (betterdesk.sh, betterdesk.ps1), Docker entrypoints/compose defaults and docs example envs so new and upgraded installs serve the Go console on the primary panel port. Update parity tests, docs (console-backend-strangler.md, go-console-parity-and-api-surface.md, ports/installation docs), and add an English CHANGELOG entry. Add config default and rollback tests; run installer checks and a default-config Go console smoke.

Constraints: follow AGENTS.md and .cursor/rules; repository artifacts in English; reply to the user in Polish; work on dev; do not bump versions; leave unrelated dirty files untouched; when the phase is complete, commit and push the phase changes to dev so the worktree is free for the next prompt (include the supporters Thanks: trailer from AGENTS.md).

Completion protocol (mandatory):
- Run real verification: cd betterdesk-server && go test ./... (relevant packages) and cd web-nodejs && npm test; installer/Docker config checks; manual smoke on default config; record results.
- Only when every acceptance criterion passes, update docs/important/deployment-center-and-go-console-closure-plan.md: change phase P24 status to DONE in the status table (date, short evidence: tests run + result, key files) and change its Status line.
- If blocked or incomplete, keep the status TODO and write down what remains.
- Commit and push the completed phase changes to dev (with the supporters Thanks: trailer from AGENTS.md) so the worktree is free for the next prompt; leave unrelated dirty files untouched.
- End your reply with: (a) completion report — scope, changed files, tests actually run and their results, environment used, known limitations, dependency state; (b) the ready-to-paste prompt for phase P25 copied from this plan (or a continuation prompt for P24 if unfinished).
```

---

### P25 — Final verification on test host, documentation, release readiness

**Status:** TODO
**Depends on:** P24
**Size:** S/M

**Goal:** Prove the whole scope works end-to-end and leave the repository release-ready.

**Scope:**
- Run the complete verification on the user's test host (bare metal + Docker): fresh install → first-start wizard; existing instance upgrade → one-time notice + hiding tabs; all four wizards + settings entries + drafts + modal guard; managed instance plan/apply (TLS/ports/restart) on bare metal and Docker; every ported Node-only page/feature; default Go console with Node carve-out proxy working; `PANEL_UI=node` rollback.
- Run full test suites (`go test ./...` in `betterdesk-server`, `npm test` in `web-nodejs`, JS tests, i18n/locale gates, UI-kit parity, route/OpenAPI drift, asset drift).
- Update docs: final status in this plan, parity docs status tables, any installation/troubleshooting docs affected; add English CHANGELOG entry if not yet; verify release-notes readiness (never empty for stable).
- Produce a final summary of residual risks and known limitations (e.g., permanent Node carve-outs).

**Acceptance criteria:**
- [ ] Every phase P0–P24 is DONE in the status table; this phase's checklist complete.
- [ ] Test-host evidence recorded for bare-metal and Docker; rollback verified.
- [ ] Docs/CHANGELOG consistent; all gates green or documented pre-existing failures.

**Verification:**
- The full suite commands above + recorded test-host session evidence.

**Prompt:**

```text
You are working in the BetterDesk repository (F:\GitHub\BetterDesk, branch dev). Read AGENTS.md and docs/important/deployment-center-and-go-console-closure-plan.md, then execute ONLY phase P25 — Final verification on test host, documentation, release readiness.

Confirm every phase P0-P24 is DONE in the plan status table. Run complete verification on the test host (bare metal and Docker): fresh install first-start wizard; upgrade path notice and tab hiding; all four wizards + settings entries + drafts + modal close guard; managed-instance plan/apply on both environments; every ported Node-only page/feature; default Go console with Node carve-out proxy; PANEL_UI=node rollback. Run full suites: cd betterdesk-server && go test ./..., cd web-nodejs && npm test, JS tests, i18n/locale/UI-kit/route/OpenAPI/asset drift gates. Update docs status tables and add an English CHANGELOG entry if missing; verify release notes readiness. Record residual risks and known limitations.

Constraints: follow AGENTS.md and .cursor/rules; repository artifacts in English; reply to the user in Polish; work on dev; do not bump versions; leave unrelated dirty files untouched; when the phase is complete, commit and push the phase changes to dev so the worktree is free for the next prompt (include the supporters Thanks: trailer from AGENTS.md).

Completion protocol (mandatory):
- Run the full verification and record exact commands, environments and results.
- Only when every acceptance criterion passes, update docs/important/deployment-center-and-go-console-closure-plan.md: change phase P25 status to DONE in the status table (date, short evidence) and change its Status line; mark the plan status as COMPLETE at the top.
- If blocked or incomplete, keep the status TODO and write down what remains.
- Commit and push the completed phase changes to dev (with the supporters Thanks: trailer from AGENTS.md) so the worktree is free for the next prompt; leave unrelated dirty files untouched.
- End your reply with: (a) completion report — scope, changed files, tests actually run and their results, environment used, known limitations, dependency state; (b) a final summary since this is the last phase (no next prompt needed).
```

---

### Track C — Go engine performance, stability, database optimization, and cluster publication readiness (P26–P36)

**Non-invasive rule for all Track C phases:** no changes to user configuration files, env/flag names, API contracts, client-facing ports or DB data semantics. Additive, idempotent migrations only (`CREATE INDEX IF NOT EXISTS`, new tables). New tuning knobs, if needed, are optional with defaults that preserve current behavior. Every optimization must be backed by before/after benchmark numbers produced with the existing `scripts/perf` harness / Go benchmarks / `--pprof-port` profiler.

### P26 — Performance baseline, profiling harness, stability guardrails

**Status:** TODO
**Depends on:** —
**Size:** S/M

**Goal:** Measure before optimizing: record a reproducible performance and stability baseline and pin the guardrails (benchmarks, race, leak checks).

**Scope:**
- Use the existing harness: `scripts/perf/run-baseline.(ps1|sh)`, `scripts/perf/baseline.json` / `results/`, Go benchmarks in `betterdesk-server/bench` and `signal/bench_fleet_test.go`, k6 scenarios, loopback-only `--pprof-port` profiler. Add `docs/important/go-performance-baseline.md` (English) with environment, commands, raw numbers/charts summary and identified hot spots (e.g., signal hot-path DB lookups and verbose log lines, SQLite single-connection serialization, PostgreSQL pool settings, API middleware/DB queries, relay copy path) and prioritized optimization candidates.
- Add missing benchmark coverage for the hot spots that will be touched in P27–P30 (DB CRUD/auth lookups, signal punch/relay with realistic peer counts, relay throughput, API list endpoints) without changing behavior.
- Record a `go test -race` baseline on core packages (`peer`, `signal`, `relay`, `db`, `api` targeted subsets) and existing goroutine/leak checks; note any pre-existing failures or races separately (do not fix here unless trivial and isolated).
- Add or document a repeatable "perf guardrail" command set in the new doc (and optionally a CI-friendly script) so later phases can report deltas.

**Acceptance criteria:**
- [ ] Baseline documented with reproducible commands and recorded results; candidate optimizations listed with expected impact area.
- [ ] New benchmarks compile/run; race baseline recorded.
- [ ] No user-facing config/format changed.

**Verification:**
- `cd betterdesk-server && go test ./bench/... -run '^$' -bench . -benchmem` (record), `go test ./signal -run '^$' -bench 'BenchmarkSignalFleet' -benchmem`.
- `./scripts/perf/run-baseline.sh <label>` (or PowerShell equivalent) — record output path and numbers.
- Targeted `go test -race` baseline; pprof capture if a runnable server is available.

**Prompt:**

```text
You are working in the BetterDesk repository (F:\GitHub\BetterDesk, branch dev). Read AGENTS.md and docs/important/deployment-center-and-go-console-closure-plan.md, then execute ONLY phase P26 — Performance baseline, profiling harness, stability guardrails.

Goal: measure before optimizing. Use the existing scripts/perf harness (README.md, run-baseline scripts, baseline.json/results), Go benchmarks in betterdesk-server/bench and signal/bench_fleet_test.go, k6 scenarios and the loopback-only --pprof-port profiler to record a reproducible baseline. Create docs/important/go-performance-baseline.md (English) with environment, commands, numbers and prioritized hot-spot candidates (signal hot-path DB lookups/logging, SQLite single-connection serialization, PostgreSQL pool settings, API query patterns, relay copy path). Add missing benchmarks for hot paths that P27-P30 will touch without changing behavior. Record a go test -race baseline on core packages (peer, signal, relay, db, api targeted) and note pre-existing issues. Document repeatable guardrail commands. Non-invasive: no config/env/API/DB schema changes.

Constraints: follow AGENTS.md and .cursor/rules; repository artifacts in English; reply to the user in Polish; work on dev; do not bump versions; leave unrelated dirty files untouched; when the phase is complete, commit and push the phase changes to dev so the worktree is free for the next prompt (include the supporters Thanks: trailer from AGENTS.md).

Completion protocol (mandatory):
- Run the verification (benchmarks, baseline script, targeted race runs) and record exact commands + results.
- Only when every acceptance criterion passes, update docs/important/deployment-center-and-go-console-closure-plan.md: change phase P26 status to DONE in the status table (date, short evidence: tests run + result, key files) and change its Status line.
- If blocked or incomplete, keep the status TODO and write down what remains.
- Commit and push the completed phase changes to dev (with the supporters Thanks: trailer from AGENTS.md) so the worktree is free for the next prompt; leave unrelated dirty files untouched.
- End your reply with: (a) completion report — scope, changed files, tests/benchmarks actually run and their results, environment used, known limitations, dependency state; (b) the ready-to-paste prompt for phase P27 copied from this plan (or a continuation prompt for P26 if unfinished).
```

---

### P27 — Database tuning & query efficiency (SQLite + PostgreSQL, non-invasive)

**Status:** TODO
**Depends on:** P26
**Size:** M/L

**Goal:** Make the database layer measurably faster without touching user configs or breaking upgrades.

**Scope:**
- **SQLite (`db/sqlite.go`, read-only auth handles):** keep WAL, busy_timeout, foreign_keys; add safe internal defaults for `synchronous=NORMAL`, `cache_size`, `temp_store=MEMORY` where supported by `modernc.org/sqlite` DSN, with optional env overrides that preserve current defaults; verify snapshots/backups and durability expectations still hold; review single-connection (`SetMaxOpenConns(1)`) contention: keep transactions short, avoid long locks in hot paths, batch multi-statement writes.
- **PostgreSQL (`db/postgres.go`):** fix pool defaults: `config.MinConns = 1` currently overrides a DSN-provided `pool_min_conns` — only set defaults when unset (`MinConns`, `MaxConns=10`, sensible `MaxConnLifetime`, `MaxConnIdleTime`, `HealthCheckPeriod`); document DSN/env overrides (`pool_max_conns`, etc.) without breaking existing DSNs; add pool stats visibility if cheap and non-invasive.
- **Queries & indexes:** audit hot queries (auth/session middleware, device/peer lists, tickets, audit, settings, sessions); measure with `EXPLAIN QUERY PLAN` (SQLite) / `EXPLAIN ANALYZE` (PostgreSQL); add additive idempotent indexes in both engines' migrations for proven gaps; wrap multi-write operations in transactions; remove measured N+1 patterns; keep SQLite/PostgreSQL parity and migration idempotency.
- Add DB benchmarks/tests and record before/after numbers; test upgrade on a copy of an existing DB (existing data preserved, no manual step required).

**Acceptance criteria:**
- [ ] SQLite/PostgreSQL settings improved with safe defaults and tests; DSN overrides respected.
- [ ] New indexes/migrations are additive, idempotent and tested on both engines (PostgreSQL tests gated by `BETTERDESK_TEST_POSTGRES_DSN` when present, documented otherwise).
- [ ] Measured before/after benchmark numbers recorded; existing test suite stays green; no user config change required.

**Verification:**
- `cd betterdesk-server && go test ./db/... ./api/...` (+ new DB benchmarks) and existing suites.
- Upgrade-path test on a copy of a pre-existing database file.
- `./scripts/perf/run-baseline.sh <label>` comparison.

**Prompt:**

```text
You are working in the BetterDesk repository (F:\GitHub\BetterDesk, branch dev). Read AGENTS.md and docs/important/deployment-center-and-go-console-closure-plan.md, then execute ONLY phase P27 — Database tuning & query efficiency (SQLite + PostgreSQL, non-invasive).

Improve the db layer measurably: (1) SQLite: keep WAL/busy_timeout/foreign_keys, add safe internal defaults for synchronous=NORMAL, cache_size, temp_store=MEMORY where supported, optional env overrides preserving current behavior, verify snapshots/durability; review single-connection contention and keep hot-path transactions short. (2) PostgreSQL: only set pool defaults when unset — fix config.MinConns=1 overriding DSN pool_min_conns — and set sensible MaxConns/MaxConnLifetime/MaxConnIdleTime/HealthCheckPeriod defaults; document DSN overrides without breaking existing DSNs. (3) Audit hot queries (auth/session middleware, devices/peers, tickets, audit, settings, sessions) with EXPLAIN QUERY PLAN / EXPLAIN ANALYZE; add additive idempotent CREATE INDEX IF NOT EXISTS migrations in both engines for proven gaps; wrap multi-writes in transactions; remove measured N+1s; keep both backends in parity. Add DB benchmarks/tests, test upgrade on a copy of an existing DB, and record before/after numbers using scripts/perf. Non-invasive: no user config changes, additive migrations only.

Constraints: follow AGENTS.md and .cursor/rules; repository artifacts in English; reply to the user in Polish; work on dev; do not bump versions; leave unrelated dirty files untouched; when the phase is complete, commit and push the phase changes to dev so the worktree is free for the next prompt (include the supporters Thanks: trailer from AGENTS.md).

Completion protocol (mandatory):
- Run real verification: cd betterdesk-server && go test ./db/... ./api/... plus new benchmarks; upgrade-path test on a copied existing DB; baseline comparison recorded.
- Only when every acceptance criterion passes, update docs/important/deployment-center-and-go-console-closure-plan.md: change phase P27 status to DONE in the status table (date, short evidence: tests run + result, key files) and change its Status line.
- If blocked or incomplete, keep the status TODO and write down what remains.
- Commit and push the completed phase changes to dev (with the supporters Thanks: trailer from AGENTS.md) so the worktree is free for the next prompt; leave unrelated dirty files untouched.
- End your reply with: (a) completion report — scope, changed files, tests/benchmarks actually run and their results, environment used, known limitations, dependency state; (b) the ready-to-paste prompt for phase P28 copied from this plan (or a continuation prompt for P27 if unfinished).
```

---

### P28 — Signal server hot-path optimization & stability

**Status:** TODO
**Depends on:** P26
**Size:** M/L

**Goal:** Reduce per-message cost and noise in the signal server without changing the RustDesk-compatible protocol.

**Scope:**
- Profile-guided work in `signal/` (`handler.go`, `server.go`, `ws.go`): reduce per-message DB lookups (bounded TTL caches for peer/PK/authorization data with correct invalidation on update/ban/revocation/cluster events), avoid blocking the UDP/TCP read loop on slow DB calls, demote or rate-limit verbose hot-path logs (registration/heartbeat/target lookup messages) while keeping errors and diagnostics available, reuse timers instead of per-iteration allocations, reduce allocations in packet decode/encode paths.
- Review bounded-map/rate-limiter cleanup, goroutine lifecycles and context cancellation around sockets; keep existing peer map secondary indexes in use.
- Add/extend microbenchmarks and fleet benchmarks (`signal/bench_fleet_test.go`); record before/after numbers; all compatibility/protocol tests must stay green (`compat_flow_test.go`, `proto_compat_test.go`, `correlation_test.go`, `lan_exchange_test.go`, ws tests).

**Acceptance criteria:**
- [ ] Before/after benchmarks recorded; no protocol/behaviour change proven by existing compat tests.
- [ ] No per-message unbounded DB or log pressure; caches are bounded and invalidated correctly (tests).
- [ ] Race tests for touched packages pass; stability under bench load described.

**Verification:**
- `cd betterdesk-server && go test ./signal/... ./peer/...`
- `go test -race ./signal/... ./peer/...` (targeted) and benchmarks with `-benchmem`.
- `./scripts/perf/run-baseline.sh` comparison.

**Prompt:**

```text
You are working in the BetterDesk repository (F:\GitHub\BetterDesk, branch dev). Read AGENTS.md and docs/important/deployment-center-and-go-console-closure-plan.md, then execute ONLY phase P28 — Signal server hot-path optimization & stability.

Use the P26 baseline and profiles to optimize the signal server (signal/handler.go, server.go, ws.go) without changing the RustDesk-compatible protocol: reduce per-message DB lookups with bounded TTL caches and correct invalidation (update/ban/revocation/cluster events), avoid blocking the read loop on slow DB work, demote or rate-limit verbose hot-path logs while keeping errors, reuse timers, reduce allocations in packet paths, review goroutine/context safety and bounded rate-limiter maps. Add/extend benchmarks (signal/bench_fleet_test.go), record before/after numbers with -benchmem, keep all compat/protocol/correlation/LAN/WS tests green, run targeted -race.

Constraints: follow AGENTS.md and .cursor/rules; repository artifacts in English; reply to the user in Polish; work on dev; do not bump versions; leave unrelated dirty files untouched; when the phase is complete, commit and push the phase changes to dev so the worktree is free for the next prompt (include the supporters Thanks: trailer from AGENTS.md).

Completion protocol (mandatory):
- Run real verification: cd betterdesk-server && go test ./signal/... ./peer/...; targeted go test -race; benchmarks before/after recorded; scripts/perf comparison.
- Only when every acceptance criterion passes, update docs/important/deployment-center-and-go-console-closure-plan.md: change phase P28 status to DONE in the status table (date, short evidence: tests run + result, key files) and change its Status line.
- If blocked or incomplete, keep the status TODO and write down what remains.
- Commit and push the completed phase changes to dev (with the supporters Thanks: trailer from AGENTS.md) so the worktree is free for the next prompt; leave unrelated dirty files untouched.
- End your reply with: (a) completion report — scope, changed files, tests/benchmarks actually run and their results, environment used, known limitations, dependency state; (b) the ready-to-paste prompt for phase P29 copied from this plan (or a continuation prompt for P28 if unfinished).
```

---

### P29 — Relay, HTTP API and background worker efficiency

**Status:** TODO
**Depends on:** P26
**Size:** M

**Goal:** Keep relay throughput and API latency efficient under load and remove avoidable middleware/job overhead.

**Scope:**
- **Relay (`relay/`):** verify pooled buffer usage (`copypool.go`), read/write deadlines, TCP keepalive/NODELAY, slow-client backpressure, per-IP limiter map cleanup, mixed/WS path costs; fix only measured bottlenecks.
- **HTTP API (`api/`, middleware):** review compression pooling (`api/compress.go`), repeated config/permission/settings lookups per request (add cached lookups with proper invalidation; never cache authorization decisions in a way that delays revocation), large JSON encode/decode costs, response buffering; keep body/timeout limits intact.
- **Background jobs / pollers:** batch DB writes where safe, remove redundant polling work, confirm lease-gated cluster jobs do not multiply load per instance.
- **Lifecycle:** graceful shutdown and goroutine leak checks on server paths touched.
- Extend `bench/api_bench_test.go` benchmarks as needed; record before/after results; run k6 scenarios if a live harness is available (state clearly if not).

**Acceptance criteria:**
- [ ] Before/after benchmark/k6 numbers recorded; API semantics and auth/security unchanged (tests).
- [ ] Relay path unchanged semantically; no unbounded memory growth in limiters/buffers.
- [ ] Race tests for touched packages pass.

**Verification:**
- `cd betterdesk-server && go test ./relay/... ./api/... ./ratelimit/...` (or package names as present) and targeted `-race`.
- `go test ./bench/... -bench . -benchmem` before/after; baseline script comparison.

**Prompt:**

```text
You are working in the BetterDesk repository (F:\GitHub\BetterDesk, branch dev). Read AGENTS.md and docs/important/deployment-center-and-go-console-closure-plan.md, then execute ONLY phase P29 — Relay, HTTP API and background worker efficiency.

Using the P26 baseline, measure and optimize: relay/ (pooled buffers already exist in copypool.go — verify, deadlines, keepalive, backpressure, limiter map cleanup, mixed/WS paths); HTTP API middleware/compression/settings-permission lookups (add caching with safe invalidation, never delaying revocation/security), JSON hotspots, response buffering; background jobs/pollers (batching, redundant polling, lease-gated job load per instance); graceful shutdown/goroutine leak checks. Extend bench/api_bench_test.go as needed, record before/after Go benchmarks (and k6 if a live harness is available, stating clearly if not), keep API/auth/security semantics unchanged, run targeted -race.

Constraints: follow AGENTS.md and .cursor/rules; repository artifacts in English; reply to the user in Polish; work on dev; do not bump versions; leave unrelated dirty files untouched; when the phase is complete, commit and push the phase changes to dev so the worktree is free for the next prompt (include the supporters Thanks: trailer from AGENTS.md).

Completion protocol (mandatory):
- Run real verification: cd betterdesk-server && go test for relay/api/ratelimit-related packages; targeted -race; before/after benchmarks recorded; scripts/perf comparison.
- Only when every acceptance criterion passes, update docs/important/deployment-center-and-go-console-closure-plan.md: change phase P29 status to DONE in the status table (date, short evidence: tests run + result, key files) and change its Status line.
- If blocked or incomplete, keep the status TODO and write down what remains.
- Commit and push the completed phase changes to dev (with the supporters Thanks: trailer from AGENTS.md) so the worktree is free for the next prompt; leave unrelated dirty files untouched.
- End your reply with: (a) completion report — scope, changed files, tests/benchmarks actually run and their results, environment used, known limitations, dependency state; (b) the ready-to-paste prompt for phase P30 copied from this plan (or a continuation prompt for P29 if unfinished).
```

---

### P30 — Stability & observability hardening

**Status:** TODO
**Depends on:** P26
**Size:** M

**Goal:** Make long-running operation predictable: no leaked goroutines/handles, clear diagnostics, bounded queues, useful metrics.

**Scope:**
- Audit long-lived goroutines and error paths across `signal/`, `relay/`, `api/` (WebSocket/SSE), `cdap/`, `meshcentral/`, hostexec/cluster loops: context cancellation, panic recovery, bounded channels/queues, timer/connection/file cleanup; fix real leak/race findings.
- Review timeouts on all listeners/clients (HTTP servers present on API listener: ReadHeaderTimeout/ReadTimeout/WriteTimeout/IdleTimeout/MaxHeaderBytes — verify the console and other listeners too); graceful shutdown ordering and in-flight request handling.
- Observability: additive metrics where missing (goroutine count, DB pool stats, signal/relay active counts, queue depths) exposed through the existing metrics endpoint without breaking clients; health/diagnostics improvements; keep pprof loopback-only and opt-in.
- Build/run a repeatable soak/leak check (using existing bench/fleet or a small script) with recorded evidence; document operational tuning in English (`docs/important/` or `docs/performance/`).

**Acceptance criteria:**
- [ ] Findings fixed or documented with tests; no leaked goroutines in new leak tests; bounded queues.
- [ ] Metrics/diagnostics added additively; soak run evidence recorded.
- [ ] No user config change required.

**Verification:**
- `cd betterdesk-server && go test ./signal/... ./relay/... ./api/... ./cdap/...` (packages touched) + `-race` on touched packages.
- Soak/bench run evidence; metrics endpoint smoke check.

**Prompt:**

```text
You are working in the BetterDesk repository (F:\GitHub\BetterDesk, branch dev). Read AGENTS.md and docs/important/deployment-center-and-go-console-closure-plan.md, then execute ONLY phase P30 — Stability & observability hardening.

Audit long-lived goroutines, error paths, timeouts, context propagation, panic recovery, bounded channels/queues, cleanup of connections/files/timers across signal, relay, api (WS), cdap, meshcentral and hostexec/cluster loops; fix real leak/race findings. Verify listener timeouts on API/console/other servers and graceful shutdown ordering. Add additive metrics where missing (goroutines, DB pool stats, active counts/queues) exposed via the existing metrics endpoint without breaking clients; keep pprof loopback-only/opt-in. Run a repeatable soak/leak check and record evidence; document operational findings in English. Non-invasive: no user config changes.

Constraints: follow AGENTS.md and .cursor/rules; repository artifacts in English; reply to the user in Polish; work on dev; do not bump versions; leave unrelated dirty files untouched; when the phase is complete, commit and push the phase changes to dev so the worktree is free for the next prompt (include the supporters Thanks: trailer from AGENTS.md).

Completion protocol (mandatory):
- Run real verification: cd betterdesk-server && go test for touched packages plus targeted -race; soak/leak run; metrics smoke check; record commands, environments and results.
- Only when every acceptance criterion passes, update docs/important/deployment-center-and-go-console-closure-plan.md: change phase P30 status to DONE in the status table (date, short evidence: tests run + result, key files) and change its Status line.
- If blocked or incomplete, keep the status TODO and write down what remains.
- Commit and push the completed phase changes to dev (with the supporters Thanks: trailer from AGENTS.md) so the worktree is free for the next prompt; leave unrelated dirty files untouched.
- End your reply with: (a) completion report — scope, changed files, tests actually run and their results, environment used, known limitations, dependency state; (b) the ready-to-paste prompt for phase P31 copied from this plan (or a continuation prompt for P30 if unfinished).
```

---

### P31 — Storage growth, retention and maintenance

**Status:** TODO
**Depends on:** P27
**Size:** M

**Goal:** Keep the database lean over months: know which tables grow, ensure existing pruning runs, and make retention safe and optional.

**Scope:**
- Audit tables that can grow without bound (audit events, activity, notifications, telemetry/metrics, session history, webhook deliveries, client builds, cluster events/outbox, expired WS tickets and auth handoffs, backups metadata). Verify existing pruning functions (`PruneClusterEvents`, `PruneWSTickets`, `PruneAuthHandoffs`, similar cleanup jobs) are all scheduled and bounded, and fix the gaps found.
- Add safe maintenance: SQLite `PRAGMA optimize`/`ANALYZE` where appropriate, retention delete indexes on both engines (additive migrations); retention policies for non-critical growing data are opt-in via new optional env/flag with defaults preserving current behavior (never delete user data silently by default); tests for pruning/retention functions; document storage planning in English docs.

**Acceptance criteria:**
- [ ] Growth/retention audit table recorded in the phase report; all pruning jobs scheduled safely.
- [ ] Retention knobs optional, documented, default behavior unchanged; tests cover pruning and index usage.
- [ ] No user config change required.

**Verification:**
- `cd betterdesk-server && go test ./db/... ./cluster/... ./api/...` (touched packages).
- Pruning tests with fixtures; upgrade-path test on existing DB copy.

**Prompt:**

```text
You are working in the BetterDesk repository (F:\GitHub\BetterDesk, branch dev). Read AGENTS.md and docs/important/deployment-center-and-go-console-closure-plan.md, then execute ONLY phase P31 — Storage growth, retention and maintenance.

Audit unbounded-growth tables (audit events, activity, notifications, telemetry/metrics, webhook deliveries, client builds, cluster events/outbox, WS tickets, auth handoffs, backups metadata). Verify existing pruning functions (PruneClusterEvents, PruneWSTickets, PruneAuthHandoffs and similar) are scheduled and bounded and fix gaps. Add safe maintenance: SQLite PRAGMA optimize/ANALYZE where appropriate, additive retention indexes on both engines, opt-in retention knobs with defaults preserving current behavior (never delete user data silently by default), tests for pruning/retention, and English documentation of storage planning. Non-invasive: no user config change required.

Constraints: follow AGENTS.md and .cursor/rules; repository artifacts in English; reply to the user in Polish; work on dev; do not bump versions; leave unrelated dirty files untouched; when the phase is complete, commit and push the phase changes to dev so the worktree is free for the next prompt (include the supporters Thanks: trailer from AGENTS.md).

Completion protocol (mandatory):
- Run real verification: cd betterdesk-server && go test for touched packages; pruning fixture tests; upgrade-path test on a copied existing DB; record commands and results.
- Only when every acceptance criterion passes, update docs/important/deployment-center-and-go-console-closure-plan.md: change phase P31 status to DONE in the status table (date, short evidence: tests run + result, key files) and change its Status line.
- If blocked or incomplete, keep the status TODO and write down what remains.
- Commit and push the completed phase changes to dev (with the supporters Thanks: trailer from AGENTS.md) so the worktree is free for the next prompt; leave unrelated dirty files untouched.
- End your reply with: (a) completion report — scope, changed files, tests actually run and their results, environment used, known limitations, dependency state; (b) the ready-to-paste prompt for phase P32 copied from this plan (or a continuation prompt for P31 if unfinished).
```

---

### P32 — Cluster stage-1 publication readiness (tests, fixes, docs)

**Status:** TODO
**Depends on:** —
**Size:** M/L

**Goal:** Decide and make true: cluster mode stage 1 is publishable (shared PostgreSQL, API/console capacity, controlled global config, maintenance without downtime, independent relay capacity) — and state clearly what it is not yet (signal/relay round-robin load balancing, stage 2).

**Scope (grounded in the 2026-12-31 audit):**
- The `cluster` package has **no test files** (`go test ./cluster/...` reports `[no test files]` for the root package; only `cluster/cli/cli_test.go` and `api/panel_scaling_handlers_test.go` exist). Add direct unit/integration tests for: identity sealing/adoption/key-mismatch, instance registration/heartbeat/stopped, `RunIfLeader` acquire/renew/loss/cancel semantics, event outbox/consumer/NOTIFY wakeup/own-origin skip + pruning, management operations (rename/approve/reject/promote/set-role/capability/revoke/join token) with audit, operational key signing/verification.
- Add a two-instance integration test against shared PostgreSQL (gated by `BETTERDESK_TEST_POSTGRES_DSN`; document how to run): migrations serialized by advisory lock, first-writer-wins secrets, member gets 403 on global config without capability, join-token → pending → approve flow, revocation stops the instance, lease-gated job runs on only one instance, WS tickets / OIDC/2FA handoffs shared, offline reset only for dead/stopped/revoked instance owners.
- Fix defects found; verify `docker/compose/docker-compose.cluster.yml` (default image tag `3.6.106` is stale vs the repo version — make the default track the current release variable or document overriding `BETTERDESK_IMAGE_TAG`; keep template usable) and run a two-instance compose smoke where possible.
- Update `docs/wiki/Scaling-and-HA.md` with an exact publication status: what is supported today (API/console LB, controlled config authority, independent relay capacity) and the explicit non-goals (no round-robin signal LB until P33, no automatic primary failover, PostgreSQL-only). Add English CHANGELOG entry if appropriate.

**Acceptance criteria:**
- [ ] `cluster` package has real tests; two-instance PostgreSQL integration test exists and passes (or is documented gated + run evidence recorded).
- [ ] Findings fixed; compose template defaults sane; docs accurately describe publishable scope and warnings.
- [ ] Publication readiness verdict recorded in the plan/report.

**Verification:**
- `cd betterdesk-server && go test ./cluster/... ./db/... ./api/...` (+ Postgres integration with `BETTERDESK_TEST_POSTGRES_DSN` when available).
- Two-instance compose/CLI smoke with recorded commands and outcome.

**Prompt:**

```text
You are working in the BetterDesk repository (F:\GitHub\BetterDesk, branch dev). Read AGENTS.md and docs/important/deployment-center-and-go-console-closure-plan.md (Track C and section 11 audit findings), then execute ONLY phase P32 — Cluster stage-1 publication readiness (tests, fixes, docs).

The audit found: cluster mode stage 1 is implemented and documented in docs/wiki/Scaling-and-HA.md, but the cluster package root has no test files (only cluster/cli and api/panel_scaling_handlers tests), the cluster compose default image tag is stale (3.6.106), and docs explicitly exclude signal round-robin LB until stage 2. Tasks: add direct tests for cluster package (identity sealing/adoption/key mismatch, instance registration/heartbeat/stopped, RunIfLeader lease semantics, event outbox/consumer/NOTIFY, management operations with audit, opkey signing). Add a two-instance shared-PostgreSQL integration test (gated by BETTERDESK_TEST_POSTGRES_DSN, documented) covering serialized migrations, first-writer-wins secrets, capability 403 on member, join token -> pending -> approve, revocation stopping the instance, lease-gated single-run job, shared WS tickets/OIDC/2FA handoffs, owner-scoped offline reset. Fix defects found. Fix the compose template default/image-tag handling. Update Scaling-and-HA.md to state exactly what is publishable now and what is non-goal (no round-robin signal LB before P33, no automatic primary failover, PostgreSQL only). Add an English CHANGELOG entry if appropriate.

Constraints: follow AGENTS.md and .cursor/rules; repository artifacts in English; reply to the user in Polish; work on dev; do not bump versions; leave unrelated dirty files untouched; when the phase is complete, commit and push the phase changes to dev so the worktree is free for the next prompt (include the supporters Thanks: trailer from AGENTS.md).

Completion protocol (mandatory):
- Run real verification: cd betterdesk-server && go test ./cluster/... ./db/... ./api/...; run the Postgres two-instance integration when the DSN is available and record results; run a two-instance compose/CLI smoke and record outcome (state clearly what was real vs simulated).
- Only when every acceptance criterion passes, update docs/important/deployment-center-and-go-console-closure-plan.md: change phase P32 status to DONE in the status table (date, short evidence: tests run + result, key files) and change its Status line.
- If blocked or incomplete, keep the status TODO and write down what remains.
- Commit and push the completed phase changes to dev (with the supporters Thanks: trailer from AGENTS.md) so the worktree is free for the next prompt; leave unrelated dirty files untouched.
- End your reply with: (a) completion report — scope, changed files, tests actually run and their results, environment used, known limitations, dependency state; (b) the ready-to-paste prompt for phase P33 copied from this plan (or a continuation prompt for P32 if unfinished).
```

---

### P33 — Cluster stage 2a: shared device presence & cross-instance signal forwarding

**Status:** TODO
**Depends on:** P32
**Size:** L

**Goal:** Any signal instance can answer "where is this device" and route punch/relay signalling to the instance that owns the peer's live connection — the main change needed before signal traffic can be load-balanced.

**Scope:**
- Design and implement shared presence: instance ownership of connected peers stored in the shared PostgreSQL store (with TTL/lease refreshed by heartbeat, cleared on disconnect/revocation via cluster events; bounded write rate), plus resolution of target → owning instance + verify/advertise URL.
- Cross-instance forwarding for the signalling actions that need the target's live connection (`PunchHole`, `RequestRelay`/relay correlation, NAT test, PK update fan-out as applicable) using authenticated inter-instance calls signed with per-instance operational keys (`cluster/opkey.go` canonical signing); reject unsigned/expired calls, rate-limit, audit failures. Fallback when owner is offline/unreachable: answer target offline, never hang.
- Preserve the RustDesk-compatible protocol and client-facing ports; no client changes. Ensure own-instance path keeps the same fast path (no extra latency).
- Tests: unit tests for presence store/signing/forwarding; two-instance integration on shared PostgreSQL (initiator on A reaches target on B; relay correlation works; disconnect clears presence; owner crash/expiry); benchmarks for added overhead; update `docs/wiki/Scaling-and-HA.md` (remove the "do not round-robin signal" warning only with evidence that this works).

**Acceptance criteria:**
- [ ] Two-instance integration proves punch/relay signalling works with initiator and target on different instances.
- [ ] Presence is shared, lease/TTL-safe, cleaned on disconnect/revocation; forwarding is authenticated and bounded.
- [ ] Protocol tests green; overhead measured; docs updated.

**Verification:**
- `cd betterdesk-server && go test ./signal/... ./cluster/... ./db/... ./api/...` + two-instance Postgres integration test.
- Test-host smoke: two instances behind a round-robin TCP+UDP signal LB (or documented harness) — record evidence.

**Prompt:**

```text
You are working in the BetterDesk repository (F:\GitHub\BetterDesk, branch dev). Read AGENTS.md and docs/important/deployment-center-and-go-console-closure-plan.md (P33 and section 11), then execute ONLY phase P33 — Cluster stage 2a: shared device presence & cross-instance signal forwarding.

Implement shared device presence across cluster instances on one PostgreSQL: peer ownership by instance with TTL/lease, cleared on disconnect/revocation via cluster events, bounded writes; resolve target to owning instance; authenticated inter-instance forwarding (signed with per-instance operational keys via cluster/opkey.go, rejecting invalid/expired calls, rate-limited, audited) for punch/relay correlation/NAT/PK flows as applicable; target-offline fallback without hanging; preserve the RustDesk-compatible protocol and fast own-instance path. Add unit tests and a two-instance shared-Postgres integration test (initiator on A, target on B; relay correlation; disconnect cleanup; owner expiry/crash), measure overhead with benchmarks, and update Scaling-and-HA.md (only remove the round-robin signal warning with evidence).

Constraints: follow AGENTS.md and .cursor/rules; repository artifacts in English; reply to the user in Polish; work on dev; do not bump versions; leave unrelated dirty files untouched; when the phase is complete, commit and push the phase changes to dev so the worktree is free for the next prompt (include the supporters Thanks: trailer from AGENTS.md).

Completion protocol (mandatory):
- Run real verification: cd betterdesk-server && go test for signal/cluster/db/api packages; two-instance integration; test-host or documented harness smoke with two instances behind a round-robin signal LB; record commands, environments and results.
- Only when every acceptance criterion passes, update docs/important/deployment-center-and-go-console-closure-plan.md: change phase P33 status to DONE in the status table (date, short evidence: tests run + result, key files) and change its Status line.
- If blocked or incomplete, keep the status TODO and write down what remains.
- Commit and push the completed phase changes to dev (with the supporters Thanks: trailer from AGENTS.md) so the worktree is free for the next prompt; leave unrelated dirty files untouched.
- End your reply with: (a) completion report — scope, changed files, tests actually run and their results, environment used, known limitations, dependency state; (b) the ready-to-paste prompt for phase P34 copied from this plan (or a continuation prompt for P33 if unfinished).
```

---

### P34 — Cluster stage 2b: relay scaling (shared/steered relay authorization)

**Status:** TODO
**Depends on:** P33
**Size:** L

**Goal:** Allow relay units to scale independently across instances: relay authorization recorded by one signal instance must work when the two peers are paired on any relay unit, without weakening replay/expiry/revocation protection.

**Scope:**
- Relay authorization currently lives in process memory (`relay/authorization.go` tickets map): design and implement shared/steered authorization (shared DB/store entries or signed steering to the owning relay unit) preserving one-time claim, short expiry, `RevokeForPeer` across instances, and replay rejection.
- Support mixed transport pairs and WebSocket relay paths; authenticated inter-instance operations signed with operational keys; rate limits and audit for internal calls.
- Tests: unit tests (claim once, expiry, revoke across instances, forged/replayed attempts rejected), two-instance integration with shared PostgreSQL; verify `relay/...` existing connection-security and WS tests stay green; client-facing relay ports and protocol frozen.
- Update `docs/wiki/Scaling-and-HA.md` roadmap/status; measure overhead.

**Acceptance criteria:**
- [ ] Relay authorization is shareable/steerable across instances with identical security guarantees (tests).
- [ ] Two-instance integration proves pairing works regardless of which instance authorized; revocation propagates.
- [ ] Docs updated; protocol/ports unchanged; existing tests green.

**Verification:**
- `cd betterdesk-server && go test ./relay/... ./signal/... ./cluster/... ./db/...` + two-instance integration.
- Test-host smoke with two relay units behind a TCP LB or documented steering route.

**Prompt:**

```text
You are working in the BetterDesk repository (F:\GitHub\BetterDesk, branch dev). Read AGENTS.md and docs/important/deployment-center-and-go-console-closure-plan.md (P34), then execute ONLY phase P34 — Cluster stage 2b: relay scaling (shared/steered relay authorization).

Relay authorization is currently in-memory (relay/authorization.go). Make it shared or steered across cluster instances so relay units scale independently: preserve single-use claim, short expiry, RevokeForPeer propagation, replay rejection, mixed and WebSocket pairs; authenticated inter-instance operations signed via cluster/opkey.go, rate-limited and audited. Add unit tests (claim once, expiry, cross-instance revoke, forged/replayed rejection) and a two-instance shared-Postgres integration test proving pairing works regardless of which instance authorized. Keep client-facing relay ports/protocol frozen and existing relay security/WS tests green; measure overhead; update Scaling-and-HA.md.

Constraints: follow AGENTS.md and .cursor/rules; repository artifacts in English; reply to the user in Polish; work on dev; do not bump versions; leave unrelated dirty files untouched; when the phase is complete, commit and push the phase changes to dev so the worktree is free for the next prompt (include the supporters Thanks: trailer from AGENTS.md).

Completion protocol (mandatory):
- Run real verification: cd betterdesk-server && go test ./relay/... ./signal/... ./cluster/... ./db/...; two-instance integration; test-host or documented harness smoke; record commands, environments and results.
- Only when every acceptance criterion passes, update docs/important/deployment-center-and-go-console-closure-plan.md: change phase P34 status to DONE in the status table (date, short evidence: tests run + result, key files) and change its Status line.
- If blocked or incomplete, keep the status TODO and write down what remains.
- Commit and push the completed phase changes to dev (with the supporters Thanks: trailer from AGENTS.md) so the worktree is free for the next prompt; leave unrelated dirty files untouched.
- End your reply with: (a) completion report — scope, changed files, tests actually run and their results, environment used, known limitations, dependency state; (b) the ready-to-paste prompt for phase P35 copied from this plan (or a continuation prompt for P34 if unfinished).
```

---

### P35 — Cluster stage 2c: shared artifact storage & final HA verification

**Status:** TODO
**Depends on:** P34
**Size:** L

**Goal:** Finish stage 2: files/artifacts available from any instance, and record end-to-end HA verification behind a load balancer.

**Scope:**
- Shared artifact storage: identify local-disk artifacts that break multi-instance use (uploads, chat attachments, quick-support artifacts, client-build artefacts, backups, branding files as applicable). Choose the least invasive mechanism that fits the repo (shared volume contract documented + validation, DB blob storage, or pluggable storage interface with local fallback); implement with safe defaults and migration/compatibility notes; tests for reading an artifact written by another instance.
- Final HA verification: console sessions DB-backed without sticky sessions; WebSocket ticket/handoff flow through the LB; primary offline → members serve traffic, global config read-only, operator promotion works; revocation; lease failover; cluster metrics/health.
- Update `docs/wiki/Scaling-and-HA.md` roadmap statuses to delivered, add a publication/HA checklist, verify `docker-compose.cluster.yml` with current images; record residual limitations (no automatic primary failover by design, etc.).

**Acceptance criteria:**
- [ ] Artifacts created on instance A are usable from instance B (tested); local-only fallback documented where intentional.
- [ ] End-to-end LB smoke recorded: API/console round-robin, signal (P33), relay (P34), primary outage/promotion.
- [ ] Docs/roadmap updated; residual limitations listed.

**Verification:**
- `cd betterdesk-server && go test ./...` (relevant packages) + two-instance artifact test.
- Test-host two-instance compose smoke behind nginx/HAProxy (or documented equivalent) with recorded evidence.

**Prompt:**

```text
You are working in the BetterDesk repository (F:\GitHub\BetterDesk, branch dev). Read AGENTS.md and docs/important/deployment-center-and-go-console-closure-plan.md (P35), then execute ONLY phase P35 — Cluster stage 2c: shared artifact storage & final HA verification.

Identify local-disk artifacts that break multi-instance use (uploads, chat attachments, quick-support artifacts, client-build artefacts, backups, branding files as applicable) and implement a least-invasive shared mechanism (shared volume contract, DB blobs, or pluggable storage interface with local fallback) with safe defaults and compatibility notes; test reading an artifact written on another instance. Run final HA verification: DB-backed console sessions without sticky sessions, WS ticket/handoff through LB, primary offline read-only + operator promotion, revocation, lease failover, cluster metrics/health. Update Scaling-and-HA.md roadmap to delivered with an HA publication checklist, verify the cluster compose template with current images, and record residual limitations.

Constraints: follow AGENTS.md and .cursor/rules; repository artifacts in English; reply to the user in Polish; work on dev; do not bump versions; leave unrelated dirty files untouched; when the phase is complete, commit and push the phase changes to dev so the worktree is free for the next prompt (include the supporters Thanks: trailer from AGENTS.md).

Completion protocol (mandatory):
- Run real verification: cd betterdesk-server && go test for affected packages; two-instance artifact test; test-host two-instance compose smoke behind nginx/HAProxy or documented equivalent; record commands, environments and results.
- Only when every acceptance criterion passes, update docs/important/deployment-center-and-go-console-closure-plan.md: change phase P35 status to DONE in the status table (date, short evidence: tests run + result, key files) and change its Status line.
- If blocked or incomplete, keep the status TODO and write down what remains.
- Commit and push the completed phase changes to dev (with the supporters Thanks: trailer from AGENTS.md) so the worktree is free for the next prompt; leave unrelated dirty files untouched.
- End your reply with: (a) completion report — scope, changed files, tests actually run and their results, environment used, known limitations, dependency state; (b) the ready-to-paste prompt for phase P36 copied from this plan (or a continuation prompt for P35 if unfinished).
```

---

### P36 — BetterDesk Next performance & cluster release gate

**Status:** TODO
**Depends on:** P26–P35
**Size:** M

**Goal:** Prove the whole Track C outcome in one place and leave release-ready evidence.

**Scope:**
- Run the combined verification: final benchmark comparison against the P26 baseline (record table of before/after for DB, signal, relay, API), race/soak results, DB upgrade-path verification, two-instance cluster smoke covering P32–P35, and a non-regression check that user configs/env/DSN formats were not broken.
- Update docs: `docs/important/go-performance-baseline.md` (results), `docs/wiki/Scaling-and-HA.md` final state, CHANGELOG entry (English), release-notes readiness (never empty for stable), final status in this plan.
- Produce the release gate summary: what was verified, environments, residual risks and known limitations.

**Acceptance criteria:**
- [ ] Before/after numbers table recorded; no regressions against baseline.
- [ ] Cluster stage 1+2 verification evidence present; rollback paths unchanged.
- [ ] Docs/CHANGELOG updated; phase P0–P35 statuses confirmed; summary written.

**Verification:**
- All commands from P26–P35 in one consolidated run; recorded evidence.

**Prompt:**

```text
You are working in the BetterDesk repository (F:\GitHub\BetterDesk, branch dev). Read AGENTS.md and docs/important/deployment-center-and-go-console-closure-plan.md, then execute ONLY phase P36 — BetterDesk Next performance & cluster release gate.

Confirm phases P26-P35 are DONE in the plan status table. Run the consolidated verification: final benchmark comparison against the P26 baseline (record before/after table for DB, signal, relay, API), race/soak results, DB upgrade-path check, two-instance cluster smoke covering P32-P35, and verify user config/env/DSN formats were not broken. Update docs/important/go-performance-baseline.md with results, docs/wiki/Scaling-and-HA.md final state, English CHANGELOG entry, release-notes readiness, and the plan statuses. Produce a release gate summary with verified scope, environments, residual risks and known limitations.

Constraints: follow AGENTS.md and .cursor/rules; repository artifacts in English; reply to the user in Polish; work on dev; do not bump versions; leave unrelated dirty files untouched; when the phase is complete, commit and push the phase changes to dev so the worktree is free for the next prompt (include the supporters Thanks: trailer from AGENTS.md).

Completion protocol (mandatory):
- Run the consolidated verification and record exact commands, environments and results.
- Only when every acceptance criterion passes, update docs/important/deployment-center-and-go-console-closure-plan.md: change phase P36 status to DONE in the status table (date, short evidence) and change its Status line.
- If blocked or incomplete, keep the status TODO and write down what remains.
- Commit and push the completed phase changes to dev (with the supporters Thanks: trailer from AGENTS.md) so the worktree is free for the next prompt; leave unrelated dirty files untouched.
- End your reply with: (a) completion report — scope, changed files, tests actually run and their results, environment used, known limitations, dependency state; (b) a final summary since this is the last phase of Track C (no next prompt needed for Track C; if P0-P25 remain, reference the next unfinished phase prompt from the plan).
```

---

### P37 — Interface, backend and script standardization

**Status:** TODO
**Depends on:** —
**Size:** M/L

**Goal:** Codify and enforce one BetterDesk standard for console interfaces and for backend/automation scripts, so new screens, APIs and operational scripts stop diverging in look, behaviour, error handling and safety.

**Scope:**
- **UI standard** (`docs/important/console-ui-standards.md`): `console-kit.css` as the only source of interactive controls (buttons, fields, badges, tabs, tables, modals, toasts, empty states, wizard steps); page anatomy (`pageDef` + template + optional CSS/JS island, `console-pages` layout classes, page header/subtitle); modal contract (`.modal-overlay` + `hidden` + `open`, focus trap, `aria-modal`, backdrop close guard, default-hidden overlays); flat surfaces (no gradients/`backdrop-filter`/entrance animations); status/badge/empty/error/loading/retry patterns; sidebar/nav/pinned-entry conventions (active + `aria-current`, permission gating, footer placement); form layout, validation and secret re-entry hints; i18n rules (nested keys, all locales mirrored, no English fallback in non-English locales, client island translation injection); accessibility checklist (keyboard, focus, labels, `aria-live`, reduced motion); deep-link/query-param conventions; asset cache-busting (`?v=`), icon subset coverage, Go↔Node parity and drift-check rules; responsive grid/table breakpoints.
- **Backend standard** (`docs/important/backend-and-script-standards.md`): `routereg` registration anatomy (class, audit, guard, CSRF, path params, OpenAPI/route goldens + `panel-api-v1.md`/`settings-catalog.md` sync); standard JSON envelope (`success/data`, error shape, `writeInternalError`, status codes); auth/permission catalog usage and per-account vs per-instance scoping; startup validation (fail fast on invalid config, no silent fallbacks); config precedence (env/CLI/registry/config store) and secret masking/encryption; paired SQLite+PostgreSQL store implementations with additive idempotent migrations and upgrade-path tests; input validation/limits (body caps, allow-lists, pagination, timeouts); structured logging + audit events without secrets; background job lifecycle/lease gating/cluster safety; test requirements per new endpoint (auth, permission, CSRF, validation, happy path, storage).
- **Script standard** (`docs/important/backend-and-script-standards.md`, scripts section): naming and location conventions for root scripts, `web-nodejs/scripts`, `betterdesk-server` tools and `scripts/perf`; shebang/encoding/CRLF rules; `--help`, `--check` (read-only verification) and `--dry-run` where mutation is possible; idempotency, atomic writes and pre-change backups; safe defaults (no destructive changes without explicit confirmation, never overwrite operator secrets, use `envMerge`/`buildEnvSubstitutions` for `.env`); exit codes and machine-readable/quiet output modes; Windows (PowerShell/Node) and POSIX parity; secret redaction and log hygiene; release/version tooling contracts (`bump-version.js --verify`, `i18n-check.js`, drift/kit checks, release notes, supporter list); automated contract tests for scripts and their `--check` modes.
- **Enforcement & migration:** publish both standard documents, reference them from `AGENTS.md`, `.cursor/rules/` and the PR checklist; add or extend automated checks where practical (e.g. kit/control redefinition scan, gradient/flat scan, modal contract, i18n/leaf parity, route/OpenAPI goldens, `--check` modes, script shellcheck/node --check syntax gate) and list intentionally deferred checks; audit existing console pages and operational scripts against the standards and fix high-risk deviations or record explicit follow-up items (with file references) in the docs.

**Acceptance criteria:**
- [ ] `console-ui-standards.md` and `backend-and-script-standards.md` exist with concrete do/don't rules referencing real repo files and checks.
- [ ] Standards are linked from `AGENTS.md` / `.cursor/rules` so agents and contributors find them before adding a page, endpoint or script.
- [ ] Automated enforcement added for the mechanical rules (at minimum: kit/control parity, flat-surface guard, modal contract, i18n leaf parity, route/OpenAPI drift, script syntax/`--check` availability) and passing.
- [ ] Audit of existing UI/script deviations recorded; high-risk violations fixed or tracked with owners/phases.
- [ ] Full targeted Go/Node test suites and i18n/drift/version checks remain green.

**Verification:**
- `cd betterdesk-server && go test ./web/... ./api/...` plus new standard checks.
- `cd web-nodejs && npm test` plus `npm run i18n:check:all`, `npm run kit:check`, `node ../scripts/check-console-asset-drift.js`, `node ../scripts/bump-version.js --verify`.
- Run each new script check mode (`--check` / `--dry-run`) and spot-check one console page and one operational script against the published checklists.

**Prompt:**

```text
You are working in the BetterDesk repository (F:\GitHub\BetterDesk, branch dev). Read AGENTS.md and docs/important/deployment-center-and-go-console-closure-plan.md, then execute ONLY phase P37 — Interface, backend and script standardization.

Goal: establish and enforce BetterDesk-wide standards so the console UI, backend endpoints and automation/operational scripts follow one documented contract. Publish docs/important/console-ui-standards.md (console-kit as only control source, pageDef/template/CSS/JS-island anatomy, modal contract, flat styling, status/badge/empty/error/loading/retry patterns, sidebar/nav/pinned-entry conventions, forms/validation, i18n nested keys + locale mirroring, accessibility, deep-link and cache-busting conventions, Go/Node parity/drift rules, responsive layout) and docs/important/backend-and-script-standards.md (routereg route anatomy, permissions/CSRF/audit, JSON envelope and error helpers, config precedence/startup validation/secret handling, paired SQLite+PostgreSQL stores and migrations, test requirements; script naming/help/check/dry-run/idempotency/atomicity/exit codes/env-merge/secret redaction, Windows+POSIX parity, release/version/i18n/drift tooling contracts). Link the standards from AGENTS.md and .cursor/rules. Add or extend automated checks for the mechanical rules (control redefinition, flat surfaces, modal contract, i18n leaf parity, route/OpenAPI drift, script syntax/--check) and audit existing pages/scripts: fix high-risk deviations or record them as tracked follow-ups with file references. Keep all existing tests green and run the verification commands above.

Constraints: follow AGENTS.md and .cursor/rules; repository artifacts in English; reply to the user in Polish; work on dev; do not bump versions; leave unrelated dirty files untouched; when the phase is complete, commit and push the phase changes to dev so the worktree is free for the next prompt (include the supporters Thanks: trailer from AGENTS.md).

Completion protocol (mandatory):
- Run real verification: cd betterdesk-server && go test ./web/... ./api/...; cd web-nodejs && npm test; run i18n/drift/kit/version checks and each new script check mode; record results.
- Only when every acceptance criterion passes, update docs/important/deployment-center-and-go-console-closure-plan.md: change phase P37 status to DONE in the status table (date, short evidence: tests run + result, key files) and change its Status line.
- If blocked or incomplete, keep the status TODO and write down what remains.
- Commit and push the completed phase changes to dev (with the supporters Thanks: trailer from AGENTS.md) so the worktree is free for the next prompt; leave unrelated dirty files untouched.
- End your reply with: (a) completion report — scope, changed files, tests actually run and their results, environment used, known limitations, dependency state; (b) the ready-to-paste prompt for the next unfinished phase from this plan (or a continuation prompt for P37 if unfinished).
```

---

## 7. Verified endpoint map (filled by P0, 2026-12-31)

Verified against `rs.Add(...)` registrations in `betterdesk-server/api` (509 method+path entries) and `config/registry_catalog.go`. All routes are Go API (`/api/...`) unless marked Node-only. Guard = `routereg` guard expression. Wizards must reuse these routes; where the final column names a gap, that phase adds the missing Go storage/endpoint instead of calling Node.

### 7.1 Shared settings and identity building blocks (Go, existing)

| Purpose | Method + path | Guard | Storage / notes |
|---|---|---|---|
| Settings catalog | `GET /api/settings/registry` | `perm:server.config` | Lists all catalog definitions with masked values; `settings_storage` flag. |
| Single setting read/write | `GET /api/settings/{key}`, `PUT /api/settings/{key}` | `perm:server.config` | Writable only for `StoreServerConfig` / `StoreServerSettings` keys; read-only for `StoreNodeSettings` and patterns; masks sensitive values; `PUT` skips unchanged masked secrets; some keys return `restart_required`. |
| Legacy config KV | `GET /api/config/{key}`, `PUT /api/config/{key}` | `perm:server.config` | Permissive key/value used by Node `betterdeskApi.getConfig/setConfig` (e.g. client session keys). |
| Panel settings overview | `GET /api/panel/settings` | `perm:server.config` | Ports, engine, active-device ceiling, console UI mode, mail state. |
| Panel security policy | `GET /api/panel/settings/security`, `PUT /api/panel/settings/security` | `perm:server.config` | `server_settings` key `panel.security` (`{require_totp_admins}`). |
| SMTP / mail | `GET /api/panel/settings/mail`, `PUT /api/panel/settings/mail`, `POST /api/panel/settings/mail/test` | `perm:server.config` | `server_settings` key `mail.smtp`; Go `mail.Config` fields `enabled, host, port, username, password, from, alert_email, secure, security (none|starttls|tls, added in P7, legacy secure kept in sync), tls_verify`; password write-only (`has_password`, empty or mask keeps stored secret); `configured` flag; PUT audits `config_changed` target `mail.smtp` without secret material. Node wizard uses a different shape via `/api/settings/email/smtp` (`host, port, secure, user, pass, from, alert_email, tlsVerify`; Node settings `smtp_config`). |
| Console branding | `GET /api/panel/settings/branding`, `PUT /api/panel/settings/branding` | `perm:server.config` | `server_settings` key `console.branding`. |
| Client / agent branding | `GET /api/branding` (public), `POST /api/branding` (`role:admin`), `GET /api/panel/branding`, `POST /api/panel/branding` | `perm:branding.edit` for panel | Also `branding_*` keys via `/api/settings/{key}` (logo hidden, revision read-only). Node appearance wizard calls `/api/settings/branding` (Node service). |
| Connection policy | `GET /api/connection/config`, `PUT /api/connection/config` | `perm:server.config` | Mode/P2P/relay flags, persisted in `connection_strategy` and applied without restart. |
| Public endpoints (`PUBLIC_SERVER_ID`, `PUBLIC_RELAY_SERVER`, `PUBLIC_API_URL`) | — (not exposed) | — | Go treats them as startup config/env (`config.Config`); Node `GET/PUT /api/settings/public-endpoints` writes `.env` + dataDir file. Gap for wizards/managed instance. |
| Account + TOTP status | `GET /api/panel/account` | signed-in panel account | Returns `totp_enabled`, `has_recovery_codes` and profile fields. No Go `/api/auth/totp/status` (Node-only). |
| Account password / TOTP enrollment | `POST /api/panel/account/password`, `POST /api/panel/account/totp/setup`, `POST /api/panel/account/totp/enable`, `POST /api/panel/account/totp/disable`, `POST /api/panel/account/recovery-codes` | signed-in panel account | Uses existing auth primitives. Admin TOTP: `POST /api/users/{id}/totp/setup`, `POST /api/users/{id}/totp/confirm`, `DELETE /api/users/{id}/totp` (`role:admin`). Login step-up: `POST /api/panel/session/totp`, `POST /api/panel/session/totp/skip`. |
| Panel session | `GET /api/panel/session`, `POST /api/panel/session`, `POST /api/panel/session/logout` | public/signed-in | TOTP step-up in `POST /api/panel/session`. |
| Password reset / invite | `POST /api/panel/auth/forgot`, `POST /api/panel/auth/reset`, `POST /api/panel/auth/accept-invite`, `GET /api/panel/auth/invite-preview` | public + rate limited | Go emails link to `/reset-password?token=` and `/accept-invite?token=`. |
| Re-auth elevation | `POST /api/panel/session/reauth` | signed-in | **New in P1**; no Go equivalent today. |

### 7.2 First-start wizard (`first-start`, P5; `/setup` replacement P3)

| Step / data | Existing Go endpoint(s) | Gap |
|---|---|---|
| Enrollment mode | `GET /api/enrollment/mode`, `PUT /api/enrollment/mode` (`role:admin`; stored as `enrollment_mode`, also writable via `PUT /api/settings/enrollment_mode` with `perm:server.config` — enum `open|managed|locked`); `GET /api/enrollment/pending` (`role:operator`) for pending count | Node `rich_approve` / `tag_picker` live in Node `settings` (`ENROLLMENT_SETTING_RICH` / `ENROLLMENT_SETTING_TAG_PICKER`) with no Go equivalent — drop from the Go wizard or add settings. |
| Pairing / connection address | `POST /api/pairing/codes`, `GET /api/pairing/codes`, `DELETE /api/pairing/codes/{id}` (`role:operator`); `POST /api/pairing/config` (public preview, rate limited; Node exposes `/api/panel/pairing/codes` alias) | Pairing page already displays the host hint. |
| Public endpoints / server address | `GET /api/connection/config` + `PUT /api/connection/config` for connection policy only | `public_server_id`, `public_relay_server`, `public_api_url` are not readable/writable through the Go API. `hostops` broker action `write_connection_env` exists in the protocol but is not wired to a Go handler and `cmd/hostd` does not implement it. |
| Admin account hardening | `GET /api/panel/account`, `POST /api/panel/account/password`, TOTP endpoints above, `GET/PUT /api/panel/settings/security` | none for the referenced actions. |
| Completion / skip / draft | new P1 endpoints (`/api/panel/deployment/state`, drafts, complete, notices) | New in P1. |

### 7.3 Access security wizard (`security`, P6)

| Step / data | Existing Go endpoint(s) | Gap |
|---|---|---|
| Device enrollment | `GET/PUT /api/enrollment/mode` | Resolved in P6: Go settings catalog now owns `enrollment_rich_approve` and `enrollment_tag_picker` (bool, default `true`) via existing `GET/PUT /api/settings/{key}`. |
| Client sessions | `GET/PUT /api/settings/client_session_expiry_days`, `client_session_sliding`, `client_session_max_days` (`perm:server.config`, validated ranges 1–365 / bool / 1–365, defaults 7 / true / 30) or the same keys via `GET/PUT /api/config/{key}` | Node wraps these three keys as `GET/PUT /api/settings/client-sessions`; the Go wizard can read/write each key (or P1 adds a grouped endpoint). Node PUT also writes `.env` (`API_TOKEN_EXPIRY_DAYS`) — Go ignores that env fallback. |
| TOTP status | `GET /api/panel/account` → `totp_enabled` | none. |
| Admin 2FA policy | `GET/PUT /api/panel/settings/security` → `require_totp_admins` | none. |
| Re-auth before apply | `POST /api/panel/session/reauth` | New in P1. |

### 7.4 Email & notifications wizard (`email`, P7)

| Step / data | Existing Go endpoint(s) | Gap |
|---|---|---|
| SMTP config + test | `GET/PUT /api/panel/settings/mail`, `POST /api/panel/settings/mail/test` (`perm:server.config`; storage `mail.smtp`) | Resolved in P7: explicit `security` mode (`none|starttls|tls`) added to `mail.Config` and exposed on the panel mail endpoints (legacy `secure` kept in sync); wizard reads/writes through these endpoints only. Go stores in `server_settings`, Node in Node `settings.smtp_config` (P23 single-writer). |
| Sign-in email-code policy (`enabled`, `required`) | — | Node-only `GET/PUT /api/settings/email/sign-in` (`emailAuthService`); Go has no equivalent. **P7 scoped the email wizard to SMTP-only**; adding Go storage/endpoints for the sign-in email-code policy remains open (tracked with the other Node-only wizard settings in §3.3, P11/P23). |
| Re-auth before apply | `POST /api/panel/session/reauth` | New in P1. |

### 7.5 Updates & backup wizard (`updates-backup`, P8)

| Step / data | Existing Go endpoint(s) | Gap |
|---|---|---|
| Update check / status / install / rollback | `POST /api/system/updater/check`, `GET /api/system/updater/status`, `POST /api/system/updater/install`, `POST /api/system/updater/rollback` (`perm:server.config`; install/rollback need hostd/broker update applier) | Update channel is not writable: Go derives it from `UPDATE_GITHUB_BRANCH` (`main`→stable, `dev`→development, otherwise custom). Node `GET/POST /api/settings/updates/channel` writes Node `.env`. P8 adds Go channel setting/endpoint. |
| Backup create / list | `POST /api/system/backup/create`, `GET /api/system/backup/list` (`perm:server.config`) | Schedule, retention, SMB destination, `updates/backup-before` and schedule run are Node-only (`/api/settings/backup/schedule` GET/PUT, `/schedule/run` POST, `/api/settings/backup/retention`, `/api/settings/updates/backup-before`, `/api/settings/backup/smb*`). P8 adds Go storage/endpoints for schedule, retention and backup-before. |
| Restore | — | Node-only `POST /api/settings/restore` (multipart) and `POST /api/settings/updates/restore` (JSON); P22 implements restore in Go. |
| Re-auth before apply | `POST /api/panel/session/reauth` | New in P1. |

### 7.6 Managed instance (P9–P10)

| Capability | Existing Go / host pieces | Gap |
|---|---|---|
| Host status and service lifecycle | `GET /api/system/host/status`, `POST /api/system/service/restart`, `POST /api/system/service/stop`, `POST /api/system/daemon/reload` (`perm:server.config`) → hostd allowlist `allowRestart` / `allowStop` (`hostops.RestartableServices` / `StoppableServices`) | none for the listed services. |
| Binary update / rollback | `POST /api/system/updater/check|install|rollback`, `POST /api/system/server-binary/check`, `POST /api/system/server-binary/deploy`, `GET /api/system/updater/status` | deploy/restore swap the server binary through hostd stage-H2 actions. |
| Database state / migration | `GET /api/system/database-status`, `POST /api/system/database/migrate-postgres`, `GET /api/system/database/migrate-postgres/{job_id}`, `GET /api/system/control-plane/status` | migration runs through broker/hostd `migrate-database-to-postgres`; SQLite backup action exists in broker protocol (`backup-sqlite-database`). |
| Settings / mail / security / connection writes | `GET/PUT /api/settings/{key}`, `GET/PUT /api/connection/config`, `GET/PUT /api/panel/settings/mail`, `GET/PUT /api/panel/settings/security`, branding routes | database-backed hot settings only; no file/port/TLS writes. |
| hostd (`cmd/hostd`, `/etc/betterdesk/hostd.json`) | actions: `check`, `daemon_reload`, `restart`, `stop`; conditional stage-H2: `deploy_server_binary_check`, `stage_server_binary`, `deploy_server_binary`, `restore_server_binary`. Config fields: `serviceUser`, `serviceUserUid`/`Sid`, `allowRestart`, `allowStop`, `managedEnvPaths`, `connectionDropinPath`, `dbPath`, `keyPath`, `auditPath`, `serverBinaryPath`, `allowDeploySourcePrefixes`, `stagingDir` | P9 extends the allowlist with schema-validated config key/file read-write (atomic + timestamped backup + restore), validated ports/addresses, TLS cert/key PEM validation, restart/reload of allow-listed units, and narrow `betterdesk` user permissions. |
| Privileged broker protocol (`internal/hostops`, v5) | constants include `check`, `daemon_reload`, `restart`, `stop`, `write_env`, `restore_env`, `write_connection_env`, `backup-sqlite-database`, `migrate-database-to-postgres`, `stage_server_binary`, `deploy_server_binary`, `deploy_server_binary_check`, `restore_server_binary` | Go API currently wires check/daemon_reload/restart/stop/deploy/migrate; `write_env`/`write_connection_env`/`restore_env` are not wired and hostd does not implement them yet. |
| Managed-instance API | — | New in P9: `GET /api/panel/instance/capabilities`, `POST /api/panel/instance/plan`, `POST /api/panel/instance/apply` (elevated + audited); Docker adapter uses existing Go settings APIs for hot settings, mounted files when present, host-side control channel or exact `docker compose` command + restart-required; never `docker.sock` by default. |

---

## 8. Baseline test results (filled by P0, 2026-12-31)

Environment: Windows 10.0.26300 (Git Bash), Go toolchain in `betterdesk-server` module, Node v24.18.0 with `web-nodejs/node_modules` installed, branch `dev`, working tree only had the untracked plan document before P0. No pre-existing test failures observed in the commands below.

| Command | Result |
|---|---|
| `cd betterdesk-server && go test ./web/... ./api/...` (baseline, cached results) | `ok web`, `ok web/i18n`, `ok api` — exit 0 |
| `cd betterdesk-server && go test -count=1 ./web/... ./api/...` (after P0 changes, fresh run) | `ok web 2.075s`, `ok web/i18n 0.309s`, `ok api 107.108s` — exit 0; includes new `TestClosureTrackerClassifiesEveryNodePageRoute` and `TestClosureMatrixMatchesGoRegistry` (both PASS) |
| `cd betterdesk-server && go test ./web -run TestClosure -v -count=1` | both closure tracker tests PASS (`0.357s`) |
| `cd web-nodejs && npm test` (`jest --detectOpenHandles --forceExit`) | Test Suites: 258 passed, 3 skipped, 258 of 261 total; Tests: 2071 passed, 13 skipped, 2084 total; Time 51.445 s — exit 0 |

Notes:
- The Go baseline was recorded before the P0 test file existed and re-run with `-count=1` afterwards; the fresh run is the authoritative P0 verification.
- `web-nodejs` tests were not modified by P0, so the baseline run above covers the final tree.
- Known pre-existing failures: none in these commands. (The Node suite prints warnings such as WS origin rejections and open-handle messages by design under `--detectOpenHandles --forceExit`.)

---

## 9. Risks and mitigations

| Risk | Mitigation |
|---|---|
| Wizard and tab drift into two configuration paths | Wizards only call existing endpoints; tests assert the endpoint usage; settings registry stays the single source of truth. |
| Secrets leak into draft storage | Server-side schema filtering (allow-list), secret fields never persisted, masked values keep stored secrets; tests per wizard. |
| Accidental modal close during text selection | Backdrop close only when pointerdown and click both on backdrop; selection check; regression tests (P2). |
| Managed-instance misconfiguration locks out the operator | Dry-run plan with warnings, automatic config backup + restore, re-auth, audit, allow-listed operations only. |
| Docker restart unavailable from container | Capability-driven UI; host-side channel when configured; otherwise exact compose command + "restart required". |
| Hidden tab makes a feature undiscoverable | Manual hide only, per account, listed in hub, direct URL unchanged, one-time notice explains it. |
| Two console asset trees drift | New work targets the Go tree; Node changes limited to rollback/link compatibility; shared-file drift check stays green. |
| Node-only implementation gaps surface late | P0 closure tracker + parity tests fail on unclassified Node page routes; each port has contract tests. |
| Default cutover breaks existing installs | `PANEL_UI=node` / `CONSOLE_UI=node` rollback kept and tested (P24). |

---

## 10. Out of scope

- Removing the permanent Node carve-outs (`/remote*` browser client, `/ws/*` relays, MeshCentral `.ashx` gateway) — separate future decision beyond this plan.
- Further feature wizards beyond the first release (branding-only, network/relay, CDAP, helpdesk, automation, etc.) — the wizard registry supports adding them later with one entry.
- Installer TUI redesign and unrelated troubleshooting tooling.
- Automatic primary failover in cluster mode — explicit operator promotion is the documented design decision (P32/P35 verify it; changing it would need a separate plan).

---

## 11. Track C audit findings (2026-12-31)

### 11.1 Cluster / shared-database multi-instance readiness

**Verdict:** stage 1 is implemented and documented, but it is **not yet a full transparent load balancer** — publishable as "Cluster mode (stage 1)" after P32, with signal/relay load balancing closed by P33–P35 and gated by P36.

**Delivered (stage 1, per `docs/wiki/Scaling-and-HA.md` and code):**
- Sealed cluster identity (server key, Quick Support keys, API key, JWT secret) encrypted with `BETTERDESK_MASTER_KEY`; mismatch fails startup.
- Instance registry with stable `INSTANCE_ID`, per-instance operational Ed25519 key, heartbeats, graceful stop; join token → pending → operator approval; remote revocation stops the instance.
- Exactly one primary + capability matrix (`write_global_config`, `manage_instances`, `serve_*`, `run_jobs`) enforced server-side (403 on members without capability); promotion is explicit operator action (no automatic takeover).
- Shared PostgreSQL: serialized migrations (advisory lock), first-writer-wins bootstrap secrets, owner-scoped offline reset, DB-backed console sessions, shared hashed WS tickets and OIDC/2FA handoffs.
- Cross-instance invalidation events over PostgreSQL outbox + `LISTEN/NOTIFY` (`bd_cluster`), lease-gated background jobs (`cluster.RunIfLeader`), cluster audit trail, panel Scaling → Instances UI, CLI/installer/Docker parity, `docker/compose/docker-compose.cluster.yml`.

**Missing for a true load balancer (stage 2, still process-local):**
- Live device presence forwarding between signal instances (any instance answering "where is this device" and routing punch/relay signalling to the owner) — roadmap item 6 / P33.
- Relay authorization tickets shared/steered across relay units (`relay/authorization.go` keeps tickets in memory) — roadmap item 7 / P34.
- Shared artifact storage (uploads, attachments, artifacts, backups) — roadmap item 8 / P35.
- No automatic primary failover (intentional; members serve traffic, global config read-only until operator promotes).
- SQLite is single-instance only; cluster requires PostgreSQL; the same `BETTERDESK_MASTER_KEY` and distinct ports/key dirs per instance are mandatory.

**Code / ops findings from this audit:**
- `betterdesk-server/cluster` root package has **no test files** (`go test ./cluster/...` → `[no test files]`; only `cluster/cli/cli_test.go` and `api/panel_scaling_handlers_test.go` cover it indirectly) → blocker for a confident publication (P32).
- `docker/compose/docker-compose.cluster.yml` still defaults `BETTERDESK_IMAGE_TAG:-3.6.106` while the repo is at 3.6.115+ → must track the current release variable or require explicit override (P32).
- Docs explicitly warn: "Do not put signal traffic behind a round-robin balancer that sends a peer to an instance that does not own its presence yet" — safe stage-1 scale targets are API/console traffic and independent relay capacity (P33 changes this with evidence).
- Connection budget: Go pool defaults to 10, Node console pool to 20 per instance; `max_connections` must be sized for the instance count (documented).

### 11.2 Go engine performance & stability starting points

**Existing harness to reuse (P26):** `scripts/perf` (README, `run-baseline.(ps1|sh)`, `baseline.json`, k6 scenarios, `results/`), Go benchmarks in `betterdesk-server/bench/api_bench_test.go` and `signal/bench_fleet_test.go`, relay copy-pool benchmarks (`relay/copypool_test.go`), loopback-only pprof (`--pprof-port`, `profiler.go`), `metrics/` collector. Already landed previously: peer map secondary indexes `byAddr`/`byIP`/`byWS` (measured in `docs/performance/PEER_MAP_INDEX_2026-12-13.md`) and relay copy buffer pool (`relay/copypool.go`).

**Database layer:**
- SQLite: `SetMaxOpenConns(1)` + `sync.RWMutex` single-writer serialization; DSN sets `_journal_mode=WAL&_busy_timeout=5000&_foreign_keys=ON`; no `synchronous`, `cache_size`, `temp_store` tuning; read-only auth handles also use 1 connection.
- PostgreSQL: `pgxpool` with `MaxConns` default 10; `config.MinConns = 1` is assigned unconditionally (overrides DSN `pool_min_conns`); no explicit `MaxConnLifetime`/`MaxConnIdleTime`/`HealthCheckPeriod` defaults; query timeout 30 s; index/query audit and N+1 review not yet recorded.

**Signal server (`signal/`):** many `log.Printf` lines in registration/heartbeat/target-lookup paths (hot-path logging), per-message DB lookups (target lookup, PK load); peer map lookups already indexed; timer/alloc audit needed (P28).

**Relay (`relay/`):** pooled 32 KiB copy buffers already implemented and tested; deadline/keepalive/backpressure and limiter cleanup need verification (P29).

**HTTP API (`api/`, `main.go`):** server timeouts exist on listeners (`ReadHeaderTimeout` 5 s, `IdleTimeout` 60 s on one; `ReadTimeout` 15 s, `WriteTimeout` 30 s, `MaxHeaderBytes` 64 KiB on the other); gzip writer pool exists (`api/compress.go`); per-request config/permission/settings lookups and JSON hotspots to audit in P29; other listeners (console) timeouts to verify in P30.

**Non-invasive rule:** all Track C changes keep user configs, env/flag names, DSN formats, DB data semantics and frozen client ports intact; new knobs optional with behavior-preserving defaults; migrations additive and idempotent; each optimization reported with before/after measured numbers.
