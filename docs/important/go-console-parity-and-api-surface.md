# Go panel vs Node — parity, integrity and API-surface compression

**Status:** current analysis (2026-12-13, branch `feat/go-console-parity-p1`, version 3.7.0) —
**stage E0 closed**, Go console parity pass 1 landed (see §1 panel pages and §2)
**Scope:** server-management features (not appearance), Node ↔ Go differences, the gaps left to
close, and the plan to reduce the endpoint count and the attack surface.
**Related:** [console-backend-strangler.md](./console-backend-strangler.md),
[panel-api-v1.md](./panel-api-v1.md), [betterdesk-go-centralization.md](./betterdesk-go-centralization.md),
[mesh-agent-interop.md](./mesh-agent-interop.md).

---

## 1. Current state in numbers

| Layer | Go (server + panel) | Node (`web-nodejs/`) |
|---|---|---|
| `/api/*` HTTP endpoints | **406** registrations on the API listener (`TestPublicRouteCounts`) + 5 MeshCentral gateway routes; `route_patterns.golden.txt` freezes 405 method-qualified patterns (405 OpenAPI operations in `docs/api/openapi.json`) + the method-agnostic catch-all + 3 WS channels | 692 handlers in 50 route files (P0 inventory, 2026-11) |
| `/api/panel/*` family | **94** routes | — (Go panel) |
| Panel pages (registry `web/pages.go`) | **25 of 35** (71%) | 57 EJS views, including login, remote preview, download portals |
| Domains with a Go backend | devices/peers, users, RBAC, org, billing, mesh, chat, CDAP, guest, remote-targets, pairing, strategies, tickets, reports, network, DataGuard, audit, settings, identity | — |
| Domains without a Go backend | — | inventory, languages, toolkit, scaling, resource-control, attestation, agent bundles, panel-access policies, update install, restore, PTY |
| Browser session | `bd_console_session` cookie + CSRF + `go_console_sessions` | own session store + CSRF |
| Authorization | global default-deny middleware + `requirePermission`/`requireRole`/`requireOrgMembership` | own copy of the permission catalog (`lib/panelAccessCatalog.js`, `middleware/auth.js`) |

The Go server is today the **sole owner of the database, API login, RBAC, Go sessions and most
data domains**. In movable domains Node is increasingly a UI/proxy layer over Go, but it still
keeps its own session store, its copy of the permission catalog and the host-level functions.

### Panel pages

Served by Go (27):
`/`, `/account`, `/devices`, `/users`, `/registrations`, `/server-management`, `/keys`,
`/automation`, `/activity`, `/security-audit`, `/tickets`, `/reports`, `/tokens`,
`/permissions`, `/network`, `/dataguard`, `/settings`, `/client-branding`, `/pairing`,
`/organizations`, `/policies`, `/strategies`, `/chat`, `/commercialization`, `/cdap`,
`/fleet`, `/agents`.

Delegated to Node (8):
`/attestation`, `/languages`, `/inventory`, `/toolkit`,
`/scaling`, `/cdap-studio`, `/resource-control`,
`/server-attestation`.

A delegated page does not pretend to be finished: Go renders the header, checks the section
permission and shows the link to Node (`NodeURL`). `/help-requests` redirects to
`/tickets?tab=help-requests`.

The four pages moved in phase C1 (`/strategies`, `/chat`, `/commercialization`, `/cdap`) are
the ones whose Go backend already existed. Three of them keep a small Node carve-out because
the storage or the transport is Node's: `/api/chat/upload`, `/api/chat/search` and
`/api/chat/files/*` (multipart writes to the Node data directory), and
`/api/panel/commercialization/*` (the email notification config and the SMTP status). The chat
relay (`/ws/chat*`) stays on Node, and the Go console proxies the upgrade to it with the same
signed handoff statement it uses for `/remote`; `services/chatRelay.js` verifies the statement
inside the upgrade handler, which Express middleware cannot reach.

`/remote`, `/remote/login`, `/remote/guest`, `/remote/{deviceId}` and the legacy
`/remote-cdap/*` + `/remote-desktop/*` aliases are the browser client (BDclient) and stay on
the Node console permanently — they are not a migration stage. The Go console carves them out
to the Node proxy in both `PANEL_UI` modes, together with every `/ws/*` path and the
MeshCentral `.ashx` endpoints, and mints a signed handoff statement
(`web/panel_handoff.go`, shared format in `panelauth/`) that Node verifies
(`middleware/panelHandoff.js`) to mint its own session. The Go console therefore keeps no
viewer code, no `bdclient/*` assets and no WebSocket bridge; the Node console owns port 5000
and the Go console listens on `CONSOLE_UI_PORT` (5001).

---

## 2. Functional differences (management, not appearance)

Legend: **G** — complete in Go, **B** — backend in Go, no screen, **N** — Node only.

| Management area | Go | Node | Notes |
|---|---|---|---|
| Devices/peers, status, telemetry, WOL, ban, ID change | G | duplicate | 31 peers routes, devices panel |
| Users, roles, permission overrides, TOTP | G | duplicate | Node keeps its own permission-catalog copy |
| Registrations, approval, key rotation | G | duplicate | shared tables |
| Server keys, API keys, device tokens | G | duplicate | naming is scattered (see §4) |
| Automation, activity, security audit | G | proxy | P5 domains |
| Tickets / help requests | G | duplicate | Go tickets board + `/helpdesk` overview close Gate A; two models: `/api/help/*` and `/api/panel/tickets/*`; the aggregated feed rides `GET /api/panel/tickets/activity` (webhooks stage, 2026-12-23) |
| Tenants (`tenants.ejs`, `/api/tenants/*` in Node) | — | — | **Ruling:** tenants is the legacy super-admin alias of organization management; the Go `/organizations` page and 4.0 org APIs (scoped to the operator by f491f8c8) are the single canonical entry — no Go tenants route or page will ship, Node `/tenants` stays admin-only until retirement |
| Reports, CSV/JSON exports | G | proxy | `internal/report` |
| Network (targets, tests, history), DataGuard | G | proxy | — |
| Settings: SMTP, 2FA policy, time, backup create/list, console branding (logo, zone colours, micro-texts) | G | duplicate | backup **restore** is Node only |
| SQLite→PostgreSQL migration inside the binary | G | — | Node has a separate migration route to retire |
| Identity: password reset, invitations, 2FA self-service, OIDC→Go session | G | duplicate | — |
| Organizations, memberships and org policies | G (29 routes) | duplicate | Go screen for members, groups, devices and policies |
| Chat | B (9 routes) | N (UI) | no Go screen |
| Fleet / MeshCentral | B (17 `/api/mesh/*` routes) | N (UI) | Go fleet screen (mesh devices, groups, recordings); org resources/tasks/builder stay Node |
| Billing / commercialisation | B (19 routes) | N (UI) | no Go screen |
| Pairing, strategies, client-branding | G (5 + 2) / B (6) | duplicate (strategies UI) | strategies screen still Node |
| Remote targets (RDP/VNC) | B (11 routes) | duplicate | BDclient viewer renders targets in Go; the live tunnel runs through the Go `/ws/*` bridge |
| Guest access links | G (5 routes + `/remote/guest` page) | duplicate | guest dashboard and viewer render in Go, and the Go `/ws/*` bridge enforces the grant target, consume-once and revocation |
| CDAP (devices, exec, files, terminal) | B (15 routes) | N (UI) | studio and part of the live session in Node |
| Panel access policies (`panel_access_policies`) | — | N | no Go model |
| Inventory, languages, toolkit, scaling, resource-control | — | N | no backend and no UI |
| Attestation / server-attestation | — | N | no backend |
| Agents (bundles/builds), generator | — | N | Go agents screen (mesh status, browser agents); bundles/generator stay host work in Node |
| Updates: install/rollback | G (4 `/api/system/updater/*` routes) | duplicate (H2) | Go renders check, status, real apply/rollback via `hostd` (stage H2: staged artifact fetch + identity gates, single-flight apply with journal, timestamped backup swap, rollback restores newest backup); the rollback UI control is back on `/settings?tab=updates`; image-based installs and running Node/host installs stay outside this path |
| Webhooks (outbound event push) | G (7 `/api/panel/webhooks*` routes) | — | Go-only domain (webhooks stage, 2026-12-23): settings `webhooks` tab, signed deliveries with retry/backoff and auto-disable, bus bridge over catalog events; contract in `docs/features/WEBHOOKS.md` |
| Service restarts, raw config, host PTY | — | N | restart/reload via `hostd` (H1); config and PTY pending |
| Remote preview/terminal/file transfer (live sessions) | document in Go | duplicate | BDclient viewer/login/dashboard are Go documents and the `/ws/*` session bridge runs in the Go console |

**Conclusion:** for day-to-day fleet management Go is sufficient. Node is still more functional
for **host operations** (running update installs, restore, PTY), for **languages and the agent
release importer**, and for the **screens of domains whose Go backend already exists**
(chat, billing, CDAP; fleet, strategies and the tickets module — board plus `/helpdesk`
overview — now have Go screens too; tenants stays Node-only as the legacy org alias).

---

## 3. What to implement to close integrity

Priorities from the largest gain/risk.

### P1 — Host daemon (`hostd`) and full host operations  *(size: L)*
The only area that cannot be moved safely into a network process without splitting privileges.

**Progress (2026-12-12, stage H0):** the Go server can now drive the existing fixed
root-owned update broker behind `HOST_UPDATE_MODE=off|broker` (default `off` — today's
behaviour). New panel routes: `GET /api/system/host/status`,
`POST /api/system/service/{restart,stop}`, `POST /api/system/daemon/reload`,
`POST /api/system/server-binary/{check,deploy}` (all class `panel`, `perm:server.config`),
with the allowlists mirrored on both sides and `control-plane/status` reporting the
updater owner dynamically (`node` while the bridge is off or the broker is stale).
Stages H1–H3 (hostd daemon, file actions, restore + native update install) follow the
approved plan; the sudoers rule is unchanged and the Node console keeps its own path.

**Progress (2026-12-13, stage H1):** the hostd daemon itself is in the tree and is the
Go-native path that works despite `NoNewPrivileges=yes` (no privilege transition: the panel
connects to a local socket/named pipe and the root daemon checks the peer). Shipped pieces:
`internal/hostproto` (HMAC-SHA256 envelope: 16 KB cap, 60 s timestamp window, bounded nonce
set, canonical payload digest, one request per connection, 4-byte length framing),
`cmd/hostd` (root daemon: `SO_PEERCRED` uid pinning on Linux, pipe DACL + token-SID pinning
on Windows; actions `check`, `daemon_reload`, `restart`, `stop` behind the
`/etc/betterdesk/hostd.json` allowlists; JSON audit lines with secret redaction), the
`hostexec` hostd client (`HOST_UPDATE_MODE=hostd`), socket-activated units
(`betterdesk-hostd.socket`/`.service`), installer support (`install_hostd` in `betterdesk.sh`,
`Install-BetterDeskHostd` in `betterdesk.ps1`, both opt-in via `BETTERDESK_INSTALL_HOSTD=1`)
and release artifacts `betterdesk-hostd-<platform>`. Deploy/backup/migration actions arrive in
H2; `HOST_UPDATE_MODE=hostd` without an installed daemon fails closed with
`host_path_unavailable`.

**Progress (2026-12-23, stage H2):** the file actions are real. `cmd/hostd` gained
`deploy_server_binary_check`, `stage_server_binary`, `deploy_server_binary` and
`restore_server_binary` behind a fail-closed `serverBinaryPath` + `allowDeploySourcePrefixes` +
`stagingDir` config (both installers render the fields; the Linux staging directory is
`root:root 0700`, the Windows one SYSTEM-only, and deploy accepts only staged copies from it).
Size + sha256 are mandatory for every file action; source containment resolves symlinks before the
prefix boundary match. The Go panel apply engine (`api/updater_apply.go`) fetches the commit-bound
CI artifact, verifies manifest identity (commit/goos/goarch/size/sha256), downloads into its own
scratch dir, hands the file to `stage_server_binary`, swaps the binary through the daemon with a
timestamped backup + provenance meta and a `.last-deploy.json` sidecar used for crash
reconciliation, and restarts the service — single-flight with a crash-recoverable journal, `dryRun`
preflight for install and rollback, observable progress on `/updater/status`, and the rollback
control restored in the Go settings UI. Trust boundary until H3 signed-artifact verification (the
daemon trusts caller-supplied checksums): see `docs/important/betterdesk-update-flow.md`. Native
installer-based updates (H3) remain stubbed.

- update install/rollback with signature and version verification,
- `systemctl restart` for selected services, config read/write behind a key allowlist,
- backup restore (Go has create/list; restore is missing),
- host PTY/terminal with a short-lived session and an audit trail,
- a local socket / named pipe authenticated on both sides; the Go panel never gets root directly.

Without P1, Node cannot be removed (condition 4.0).

### P2 — Move the screens whose API already exists in Go  *(M each)*
Pure UI move + contract tests, no new tables:

- organizations (29 routes), chat (9), fleet/mesh (17), billing/commercialisation (19),
- pairing (5), strategies (6), client-branding (2 + file uploads),
- remote targets (11) — without live preview,
- CDAP — list/actions, without live studio.

**Progress (2026-12-14, phase C1):** `/strategies`, `/chat`, `/commercialization` and `/cdap`
are Go pages. Each carries a contract test that renders it for admin, operator, viewer and pro,
gates its write affordances on the right permission and still answers 403 without the section
permission. The affordance checklist each of them had to satisfy is in
[§6](#6-affordance-parity-checklist-d4).

The browser client (`/remote*`) is **not** on this list: it stays on Node permanently, and the
Go console proxies it there (see §1).

### P3 — New backends for Node-only domains  *(L together)*
- inventory (software/hardware), languages (translation catalogs), toolkit (bulk actions),
- scaling, resource-control, attestation/server-attestation,
- panel-access policies (tables `panel_access_policies`, `client_feature_policies`),
- agent bundles/builds (host work → hostd, metadata → Go),
- remote preview/terminal/files: one session protocol + WS tickets in Go.

### P4 — Data and identity integrity  *(M/L)*
- **one write owner per domain** — today branding (flag `BACKEND_PANEL_BRANDING`), users
  (`services/userSync.js` with two-way backfill) and sessions (Node store + `go_console_sessions`)
  are written in parallel; target is Go only,
- one permission definition (the Go registry) instead of three copies (Go,
  `lib/panelAccessCatalog.js`, `middleware/auth.js`),
- one i18n catalog generating both `web/i18n` and the Node locales,
- one audit stream (today Node and Go can log independently),
- one owner of backups and migrations (Go),
- the `PANEL_TRUST_SECRET` bridge stays: it now carries both directions (Node→Go for panel
  API calls, Go→Node for the `/remote` handoff), so it is retired only when the Node console
  itself is retired — which the `/remote` split rules out.

### P5 — Quality and CI gates  *(S/M)*
- ~~route manifest generated from registration + CI test: every route has an auth class and a test~~ ✅ **E0**
- ~~OpenAPI 3.1 for the panel and a generated JS client~~ seed ✅ (`docs/api/openapi.json`,
  `TestOpenAPIDrift`); the generated JS client does not exist yet
- ~~page parity tests: Go renders 36/36 pages for every role~~ ✅ **D1**
  (`web/page_parity_test.go`: every registry page renders for admin, operator, viewer and pro,
  and none falls through to the error branch)
- ~~a "no double write" test: no domain is written by both processes~~ ✅ **D2**
  (`web/no_double_write_test.go`: the page layer never imports the database, every Node writer
  is behind an owner switch that defaults to Go, every rendered domain has a Go write route,
  and the two consoles use different session cookies).

---

## 4. API surface audit and compression plan

### 4.1 What generates the attack surface today

These numbers come from the manifest (`routereg`), not from an estimate:
`go test ./api -run TestPublicRouteCounts -v` inside `betterdesk-server/` prints the class and
audience histograms, and the CI gates stop them from drifting away from the code. State after
the console parity pass (406 registrations):

| Auth class | Routes | Audience | Routes |
|---|---|---|---|
| `panel` | 301 | `operator` | 334 |
| `public` | 47 | `rustdesk-client` | 57 |
| `admin` | 29 | `betterdesk-client` | 9 |
| `client` | 25 | `anonymous` | 4 |
| `internal` | 4 | `betterdesk-agent` | 2 |

- **406 routes on the API listener** + 5 MeshCentral gateway routes + 3 WS channels;
  `route_patterns.golden.txt` freezes 405 method-qualified patterns.
- **47 `public`-class routes** on the listener (allowlist + compatibility aliases), of which
  **4 are reachable with no credential at all** (`audience: anonymous`); the agent gateway adds
  4 more public routes gated by `mesh-binary-auth`. The anonymous ceiling is 4 and it is a gate.
- **23 `panel` routes with no guard of their own** (a session is enough) — the `bareAuthRoutes`
  list, checked in both directions; any change has to add or remove a pattern deliberately.
- **Several parallel names for the same resource** — each one is a separate handler, a separate
  validation and a separate place to forget an authorization check.
- **RustDesk compatibility endpoints** (`/api/login`, `/api/ab/*`, `/api/group*`,
  `/api/peers/list`, `/api/strategies*`, `/api/server-key*`, `/api/software`,
  `/api/audit/{conn,file,alarm}` POST) share the listener with the panel; the legacy port-21121
  alias still exists. **The 72 routes a deployed client calls are frozen by a golden file**
  (§4.5) — E1–E4 cannot rename them without an alias.
- **Generic `GET/PUT /api/config/{key}`** — convenient, but it needs a hard key allowlist or it
  becomes a universal config write.

The good part: the middleware is **default-deny** — everything outside the allowlist requires
authentication, and `/metrics` and `/api/auth/ldap/verify` are deliberately not public.
`/metrics` is class `internal` with guard `metrics-guard`, not `public`.

### 4.2 Duplicates and aliases to collapse

| Group | Current routes | Target |
|---|---|---|
| Client groups (compatibility stubs) | `GET /api/group`, `GET/POST /api/group/get`, `GET /api/device-group`, `GET /api/device-group/accessible`, `GET/POST /api/peers/list` (7 registrations) | 2 routes in a compatibility router: `GET /compat/groups`, `GET/POST /compat/peers` |
| OIDC | `POST /api/oidc/auth`, `GET /api/oidc/auth-query`, `GET /api/oidc/callback` plus `/api/auth/oidc/{status,authorize,callback,session,exchange}` (8) | 5 routes: client (`/compat/oidc/*`) + console (`/api/v1/auth/oidc/*`) |
| Session identity | `GET /api/auth/me` (JWT), `GET/POST /api/currentUser` (client), `GET /api/panel/session` (cookie) | all 3 stay (different credential domains), but one response schema and one field naming |
| Logout | `POST /api/logout` (client), `POST /api/panel/session/logout` | both stay, explicitly documented |
| Support | `GET/POST /api/help/requests/*` (4) + `/api/panel/tickets/*` (8) | one `/api/v1/tickets` domain with a `source` field; help becomes a 410 alias after the deprecation window |
| Keys | `/api/keys` (API), `/api/server-key*`, `/api/peer-key/{id}`, `/api/panel/keys*`, `/api/telemetry/key` | `/api/v1/keys/{api,server,peer,telemetry}` + one panel view |
| Audit | `/api/audit/{conn,file,alarm}` GET+POST, `/api/audit`, `/api/audit/events`, `/api/panel/security-audit/*` | ingest: `POST /api/v1/audit/ingest/{conn,file,alarm}`; reads: `/api/v1/audit/*` |
| Devices | `GET /api/devices` vs `GET /api/peers`; `POST /api/devices/register*` vs `/api/enrollment/*` | one panel list; client enrollment in `/compat/register`, operator approval in `/api/v1/enrollment/*` |
| Panel groups | `/api/panel/device-groups*`, `/api/panel/folders*`, `/api/device-group`, `/api/group*`, `/api/user-groups` | `/api/v1/device-groups`, `/api/v1/folders`, `/api/v1/user-groups` |
| Address book | `/api/ab/*` + `PATCH /api/panel/address-book/peers/{id}/alias` | aliasing inside the `/api/v1/address-book` domain |
| Tokens | `/api/tokens/*` (device tokens) vs `/api/keys` (API keys) | `/api/v1/device-tokens`, `/api/v1/api-keys` (unambiguous names) |
| Remote | `/api/mesh/*`, `/api/cdap/*`, `/api/remote-targets/*`, `/api/guest/*` | `/api/v1/remote/{mesh,cdap,targets,guest}/*` |

### 4.3 Compression stages

**E0 — inventory and freeze (S) — ✅ closed 2026-12-12.**
The `routereg` registry + wrapper `rs.Add(class, audience, "METHOD /path", guard, handler)`.
Every registration records: method, path, auth class (`public|client|panel|admin|internal`),
audience, guard, file and line. **395 registrations go through the registry, 0 through the raw
`ServeMux`** — `TestManifestGuardsMatchAST` fails on any `mux.Handle`. API behaviour is unchanged:
the wrapper only wraps, middleware order is untouched. The gates, the frozen-surface tests and the
OpenAPI seed are described in §4.5.

**E1 — remove aliases through a deprecation window (M).**
Aliases return `410 Gone` + `Link: ...; rel="successor-version"`, with a hit counter in the
metrics. After 2 releases the codes are deleted.

**E2 — one handler per resource (M).**
A shared `resourceHandler[T]` (List/Get/Create/Update/Delete) with one validation, one error
mapping and one permission wrapper; less copied authorization code = fewer mistakes.

**E3 — versioning and a compatibility router (M).**
Panel: `/api/v1/*`. RustDesk clients: a separate `/compat/*` router with its own rate limit, body
size limit and an off switch (`CLIENT_COMPAT_API=off`) for deployments without clients or behind a
reverse proxy. Legacy port 21121 retired once zero traffic is confirmed.

**E4 — close the public aliases (S/M).**
Merge OIDC, delete the group stubs, one registration-status endpoint, restrict
`GET /api/software*` to the versions a client actually needs.
Target: **46 `public`-class routes → ≤ 30**, with a hard ceiling of **4 anonymous routes**
(gate in `TestPublicRouteCounts`). The frozen client routes (§4.5) cannot disappear — they either
change class while keeping the path, or they get an alias.

**E5 — retire the Node layer (L, after P1–P4).**
Remove the proxy routes, `PANEL_TRUST_SECRET`, `PANEL_UI=node`, the Node session store and the
double writes. One process, one session, one database remain.

**E6 — hardening (S, continuous).**
Limit classes (login, enrollment, pairing, audit ingest, compat), a hard allowlist for
`/api/config/{key}`, input schemas (JSON Schema) for mutations, fuzzing of public routes,
"403 instead of 404" tests for unauthorized callers.

### 4.4 Success metrics

The "today" column is manifest output after E0, not an estimate; every row has a gate that fails
when it grows. Compression applies to the **operator surface** — the 72 client routes and the 5
MeshCentral agent routes are frozen (§4.5) and will not fit into any "≤".

| Metric | Today (manifest) | Target after E1–E5 | Gate |
|---|---|---|---|
| Total route registrations | **395** (390 API + 5 gateway) | must not grow | `route_patterns.golden.txt` |
| Operator-surface routes (`panel`+`admin`) | **315** | **≤ 250** | `TestPublicRouteCounts` (histogram) |
| `public`-class routes on the API listener | **46** | **≤ 30** | idem |
| Routes reachable without a credential | **4** | **≤ 4** | ceiling in `TestPublicRouteCounts` |
| `admin` routes | **29** | ≤ 29 (shrinking) | ceiling in `TestPublicRouteCounts` |
| `panel` routes with no guard of their own | **23** | ≤ 23 (shrinking) | `bareAuthRoutes` (both directions) |
| Routes a deployed client/agent calls today | **72** + 5 mesh | unchanged (alias on a rename) | `client_compat_routes.golden.txt`, `mesh_agent_routes.golden.txt` |
| OpenAPI operations | **389** (304 paths, 1 method-less pattern) | = manifest | `TestOpenAPIDrift` |
| Routes without an auth class in the manifest | **0** | **0** | an empty `guard` fails the build |
| Duplicate/alias domain groups | 12 | **0** | manual read of the OpenAPI diff |
| Domains with a double write | branding, users, sessions, backup, migration | **0** | "no double write" test (P5) |
| Browser session systems | 2 (Node, Go) | **1** | after E5 |
| Services needed for the panel | 2 (Node + Go) | **1** | after E5 |

### 4.5 What E0 froze, and what it deliberately leaves alone

**Gates in `betterdesk-server/api/`:**

| Test | What it protects |
|---|---|
| `TestRouteManifestIntegrity` | every route has a class, an audience and a non-empty guard; `(method, path)` matches the `ServeMux` pattern; no duplicates; a `public` route may not be filtered by `perm:`/`role:`; a client-called route may not be classed `panel` |
| `TestManifestGuardsMatchAST` | the runtime manifest equals the source registration (a `go/ast` walk); zero registrations on the raw `ServeMux`; zero classes/audiences outside the tables |
| `TestClientCompatSurfaceFrozen` | the 72 routes deployed RustDesk/BetterDesk clients and agents call |
| `TestMeshAgentSurfaceFrozen` | the 5 gateway routes (`/agent.ashx`, `/meshrelay.ashx`, `/control.ashx`, `/meshcore.js`, `/bettercore.js`) |
| `TestMeshMSHPayloadGolden` / `TestMeshRecordingListAndDownload` | the `.msh` agent config format (only `ServerID` masked) and the recording read path |
| `TestPublicRouteCounts` | ceilings: 4 anonymous, 23 session-only, 29 `admin`; prints the class/audience histogram quoted in §4.1 |
| `TestOpenAPIDrift` | `docs/api/openapi.json` describes what the server actually mounts, plus unique `operationId`s |

Regenerating goldens after a deliberate change: `go test ./api -run 'TestClientCompat|TestOpenAPI'
-update`, then read the diff — the flag does not replace the alias decision.

**Frozen surfaces:**

| Surface | Status | Guarantee |
|---|---|---|
| RustDesk routes (`rustdesk-client`) | frozen | 57 routes, golden + test |
| BetterDesk client and agent routes | frozen | 11 routes, golden + test |
| **MeshCentral agents** | **frozen** | 5 gateway routes + handshake + `p=2` relay + the `.mcrec` container; `TestMeshDesktopPictureFlow` proves the picture flows and is recorded (see [mesh-agent-interop.md](./mesh-agent-interop.md)) |
| `/api/config/{key}` | not frozen | needs a hard key allowlist (E6) |

**Deviations from the initial classification (deliberate decisions, not mapping bugs):**
- `GET /metrics` → class `internal`, guard `metrics-guard` (not `public`): the server does not
  publish metrics without the guard's condition being met.
- `GET /api/bd/mgmt/{device_id}/status`, `GET /api/bd/mgmt/connected` → class `panel`, guard `none`:
  console screens read them on an operator session; the agent uses `GET /ws/bd-mgmt/{device_id}`
  (class `internal`, ticket in the query).
- CDAP REST (`/api/cdap/*`) → class `panel`, audience `operator`; the agent-side layer stays in the
  live channels (`/ws/bd-mgmt/*`).
- `POST /api/panel/ws-ticket`, `POST /api/panel/ws-publish` → guard `none`: the handler requires a
  signed-in identity only (`api/ws_live.go:129`) and the ticket is single-use and bound to the
  issuing username. Left in `bareAuthRoutes` on purpose; re-evaluate at E1 whether the
  lowest-privileged role should get the `device-status` stream at all.

**Findings to fix in E1+ (E0 does not change API behaviour):**
- `GET /api/strategies` has no permission check beyond a session — RustDesk treats the endpoint as
  a stub, but the console should require a permission.
- 23 `panel` routes with no guard of their own (the `bareAuthRoutes` list) are reachable with a
  session alone, regardless of role.

**A finding E0 already fixed:** in `relay_ws.go` the context was read on the hot path while the
handler was still overwriting it. `go test -race` reported a real data race; the fix binds
`reqCtx`/`gwCtx` into locals before the watcher starts — without it the relay session's lifetime
depended on a race (request close vs gateway restart).

Compression is not a goal in itself: fewer routes means fewer places where a permission can be
skipped and less room for validation bugs. Every stage stays reversible — aliases and the
compatibility router keep working until zero traffic is confirmed.

---

## 5. Proposed implementation order

1. **E0 + P5** — route manifest, auth-class tests, OpenAPI (the foundation for the rest) —
   **E0 done**; the rest of P5 (generated JS client, page parity tests, double-write test) before E1.
2. **P1** — `hostd` (unblocks removing Node and gives the largest security gain).
3. **P2** — screens on existing APIs (org, chat, fleet, billing, pairing, strategies).
4. **E1–E3** — aliases, resource handler, `/api/v1` + `/compat`.
5. **P3** — inventory/languages/toolkit/scaling/resource-control/attestation/agents/remote live.
6. **P4** — one write owner, one session, one audit stream, one i18n catalog.
7. **E4–E5** — close the public aliases and switch Node off.
8. **E6** — continuous hardening.

Every step keeps a rollback flag (`CONSOLE_UI=node`, `PANEL_UI=node`) until the parity criteria are
met and zero traffic is confirmed on the routes being retired.


---

## 6. Affordance parity checklist (D4)

A page is not "moved" because it renders. The Node console's pages share an interaction model,
and an operator who learned it on one page expects it on the next. This is the inventory a
migrated page must satisfy before it counts as done; the per-page contract tests in
`betterdesk-server/web/web_test.go` and `web/page_parity_test.go` cover the parts a test can
assert, and the rest is a review checklist.

### 6.1 The shared interaction model

| Affordance | What it means | Where it lives |
|---|---|---|
| Context menu | Right-click (and the kebab button) opens the same actions as the row's inline buttons | `web/assets/js/ui.js` (`UI.contextMenu`), `devices.js` |
| Double-click | The primary action of a row (open detail, open conversation) | `devices.js`, `chat.js` |
| Drag & drop | Reordering or moving an item between containers, with a drop target highlight | `devices.js` (folders, groups) |
| Bulk actions | A selection bar appears when rows are checked, with the actions that apply to many | `devices.js` |
| Toolbar controls | Search, filters, refresh and the primary create button sit in the same place on every page | `console-pages.css` (`.console-page-header`, `.panel-toolbar`) |
| Keyboard | `Escape` closes the top overlay, `Enter` submits the focused form, `Tab` order follows the visual order | `ui.js` (`closeTopModal`), per-page forms |
| Empty state | A page with no data explains what to do, not just that there is nothing | `.empty-state` in each page's sheet |
| Loading state | A skeleton or spinner while the first request is in flight | `.skeleton` (`ui-polish.css`) |
| Error state | A failed request shows a message and leaves the page usable | `UI.toast.error`, `.form-error` |
| Permission gating | A control the role may not use is absent, not disabled-and-broken | `{{if .HasPermission "..."}}` in the template |
| i18n | Every visible string resolves through the locale catalogue; no hard-coded text | `{{.TOr "key" "fallback"}}` + the page's JSON island |
| Deep link | The page's state (tab, filter, selected item) survives a reload through the query string | `?tab=`, `?org=` read by the handler |

### 6.2 Per-page status

Legend: **✅** satisfied and covered by a test, **◐** satisfied, review only, **—** not applicable.

| Page | Context menu | Double-click | Drag & drop | Bulk actions | Toolbar | Keyboard | Empty | Loading | Error | Gating | i18n | Deep link |
|---|---|---|---|---|---|---|---|---|---|---|---|---|
| `/strategies` | ◐ | — | — | — | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | — |
| `/chat` | — | ✅ | — | — | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | — |
| `/commercialization` | ◐ | — | — | — | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ (`?tab=`) |
| `/cdap` | — | — | — | — | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | — |
| `/devices` | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ |
| `/users` | ✅ | — | — | — | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | — |
| `/registrations` | ◐ | — | — | — | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | — |
| `/tickets` | ◐ | — | — | — | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ (`?tab=`) |
| `/settings` | — | — | — | — | ✅ | ✅ | — | ✅ | ✅ | ✅ | ✅ | ✅ (`#tab`) |
| `/server-management` | — | — | — | — | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ (`?tab=`) |

The remaining registry pages follow the same model; the table is extended as each page is
reviewed. A page that cannot satisfy an affordance says why in its own sheet or template
comment rather than silently dropping it.

### 6.3 What the tests assert

`web/page_parity_test.go` (D1) walks the whole registry for admin, operator, viewer and pro and
asserts that every page renders, that a deferred page renders the migration notice and an
implemented one does not, and that no page falls through to the error branch. It also pins the
registry's shape: a page with no template must name its owner, and a page with a template must
not claim to be deferred.

The per-page contract tests assert the parts of §6.1 that are observable in the rendered HTML:
the page's shell marker, its stylesheet and script, the permission-gated controls, and the
section gate (403 without the read permission). The interaction affordances that only exist at
runtime — context menu, drag & drop, keyboard — are covered by the Node console's own UI tests
while a page is still shared, and by review after the move.
