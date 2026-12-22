# Test report — Go console parity batch 1

- **Build/revision:** branch `dev`, baseline HEAD `2817b1f8`, scope = uncommitted working tree (44 modified + 10 untracked files, +3997/−294)
- **Tested by:** Testing & acceptance agent, 2026-12-22
- **Method:** live boot of the Go server from the working tree (`CONSOLE_UI=go PANEL_UI=go`, console :5501, API :21940, fresh SQLite DB outside the repo), curl/Node HTTP with a real admin session (`bd_console_session` + `X-CSRF-Token`), live UI verification through the in-app browser (login → dashboard → settings/fleet/agents), and the repo test suite.
- **Evidence storage:** text excerpts only; no screenshots saved (not required by agreement). Temp artifacts lived outside the repo (`%TEMP%\bd-parity`, git worktree at HEAD) and were removed after the run.

## Overall verdict: **ACCEPTED** — all five criteria pass. No regressions attributable to this batch.

---

## 1. Advanced settings editor — PASS

- Page renders registry editor for admin: `GET /settings?tab=advanced` → 200 with `settings-advanced`, `settings-adv-list`, `data-group="db"|"env"|"node"` filters, `settings-advanced-i18n` island. Updates tab keeps its deferred notice (asserted by `TestSettingsUpdatesKeepsDeferredNotice`, ran in suite).
- Registry live: `GET /api/settings/registry` → 200, 165 visible definitions (63 editable db-backed, 82 env, 4 node-owned), kinds `string,int,bool,enum,json`; 5 keys carry `restart_required` (api_key, connection_strategy, enrollment_mode, jwt_secret, timesync_config); UI shows the "Restart required"/"Read-only" badges (live DOM: badges `string|int|bool|enum|domyślnie|baza danych|środowisko|Tylko do odczytu`).
- Read-only enforcement (admin session, live PUTs):
  - env-owned `ADMIN_PASSWORD` → **400** `"setting is read-only or not stored in the database"`
  - node-owned `backup_retention_count` → **400** same message
- Valid PUT: `PUT /api/settings/availability_history_retention_days {"value":"123"}` → 200 `{status:ok}`; `GET` → `source=db, set=true, value=123`; survived a full page reload (DOM input value `123` + "baza danych" badge).
- Invalid PUT: `{"value":"not-a-number"}` → **400** `"availability_history_retention_days must be an integer"`; out-of-range `4242` → **400** `"must be between 1 and 3650"` (server-side validation is authoritative and clear).
- Clearing: `{"value":""}` → 200; subsequent GET → `source=default, set=false` (reverts to default, matching the design shown in the editor).
- Protected secrets: `telemetry_x25519_private` and `browser_agent_vapid_private` are **absent** from the registry listing and page HTML; direct `GET`/`PUT` → **403** with explicit "private key material" messages.
- Sensitive values masked in the listing (13 sensitive defs visible, stored ones rendered as mask; saving the mask unchanged is a no-op `unchanged:true`).

## 2. Fleet & Agents pages — PASS

- `/fleet` → 200 with 3 tab links (Devices / Groups / Recordings); tab bodies render per `?tab=` (`fleet-nodes-body`, `fleet-groups`, `fleet-recordings`), assets `/js/fleet.js` + `/css/fleet.css` and `fleet-i18n` island present; no migration notice.
- Data endpoints live (admin): `GET /api/peers` → 200 `{data:[],total:0}` (empty instance; transport badges come from fleet.js rendering — markup contract covered by `TestFleetPageRendersWithoutMigrationNotice`); `GET /api/mesh/status` → 200 with `enabled:true`, mesh core version; `GET /api/mesh/groups` → 200 `{"groups":[{"id":"default",…}]}`; `GET /api/mesh/recordings` → 200.
- `/agents` → 200 with `agents-mesh-online`, `agents-browser-body`, `agents-enroll-form`, `.msh` download link (`/api/mesh/download.msh`).
- Browser-agent CRUD (live): POST `/api/browser-agents/enrollments` → 201 (id+token returned), list shows count=1 containing the id, DELETE → 200 `{revoked:true}`, list back to count=0. *(Test enrollment cleaned up.)*
- Permission gating (live, low-privilege `role=user` account): every fleet/agents API probe (`GET /api/peers`, `GET/POST /api/mesh/groups`, `/api/mesh/status`, `/api/mesh/recordings`, POST/DELETE enrollments, `/api/settings/registry`) → **403** `Insufficient permissions`, and pages `/fleet`, `/fleet?tab=groups`, `/agents`, `/settings?tab=advanced` → **403**. No write affordances reachable. *(Test user deleted after the run.)*
- `/attestation` → 200 still renders the deferred/Node notice.

## 3. i18n — PASS

- `pl`: live pages in Polish — advanced editor (title "Rejestr konfiguracji", group filter "Go database"→pl, restart badge "Wymagany restart", read-only badge "Tylko do odczytu"), fleet ("Zarządzanie flotą" + groups/recordings tabs + fleet-i18n island translated: "Otwórz pulpit"), agents ("Agenci BetterDesk", island: "Unieważnij", "Zaproszenie unieważnione"). Browser session negotiation (Accept-Language) also lands on Polish end-to-end including login.
- RTL spot-check `ar`: advanced page → 200, `<html dir="rtl">`, title translated ("سجل التكوين").
- `node web-nodejs/scripts/i18n-check.js --system go-web` → **exit 0** (27 files, en=5337 / pl=5337, 0 missing).
- Full audit `node web-nodejs/scripts/i18n-check.js` (= `npm run i18n:check:all` body) → **exit 0**. Note: the npm script has a `pre` hook that *patches* i18n files; the check itself was run directly to keep the tree unmodified.

## 4. Quality ports — PASS

- Topbar accessibility button present (`#accessibility-btn`, aria-label localized: "Accessibility" → "Dostępność", `aria-haspopup="dialog"`); `/js/accessibility.js` and `/js/mobile-nav.js` are loaded in the shell.
- Modal functional: opens with `role=dialog`, `aria-modal=true`, focus moves inside; 26 focusables; Tab at last element wraps to first and Shift+Tab at first wraps to last (focus trap verified); Escape closes and restores focus to the trigger; body lock class removed. Labels load from **`GET /api/panel/i18n/pl` → 200** (seen in the page's network log).
- Mobile drawer (mobile shell emulated via matchMedia stub + synthetic touch events, disclosed method): left-edge swipe (>80px from x<40) opens `ux35-drawer-open`, sets `aria-expanded=true`, moves focus into the sidebar; Tab/Shift-Tab trap wraps within sidebar focusables; right-to-left swipe closes; Escape closes.
- JS assets: all five served files fetched over HTTP and `node --check` → syntax OK (settings 51.6 KB, fleet 17 KB, agents 8.1 KB, accessibility 26.4 KB, mobile-nav 4.7 KB).
- Console errors on visited pages (`/`, `/settings?tab=advanced`, `/fleet`, `/fleet?tab=groups`, `/fleet?tab=recordings`, `/agents`): **no JS errors, no failed HTTP requests**. The only console errors were `WebSocket /ws/panel-events failed` — produced by the pre-existing `notif_center.js` because the companion Node console (which owns `/ws/*`) was not running in this isolated test boot; that file is untouched by the diff, so this is an environment gap, not a regression.

## 5. Test suite — PASS

- `go build ./...` (betterdesk-server) → exit 0.
- `go test -count=1 -timeout=40m ./...` → 44 packages ok; **only failure:** `api TestOpenAPIDrift` (0.03s).
- `go test -count=1 ./web/... ./config/... -run "Settings|Registry|Parity|Fleet|Agents"` → exit 0 (`ok web 0.705s`, `ok config 0.074s`).
- `TestOpenAPIDrift` reproduced on a clean worktree at HEAD `2817b1f8` (same assertion: "no longer describes the mounted surface — a class, audience or guard changed") → pre-existing, excluded from this verdict per the brief. Owner action: regenerate with `go test ./api -run TestOpenAPIDrift -update` (out of scope for this change).

## Regressions found

None attributable to this batch. Observations (non-blocking):

1. **Login via automation-tooling click** — clicking the login button through the SDK's pointer layer did not navigate; form `requestSubmit()` (the same path a keyboard user triggers) logged in fine. Likely a test-harness viewport quirk rather than an app defect; not reproducible with normal interaction — flagged for awareness only.
2. **OpenAPI golden drift** (pre-existing, also at HEAD): `docs/api/openapi.json` no longer matches mounted routes; needs regeneration by the owning change.
3. `POST /api/users` with `role:"viewer"` → 400 while `role:"user"` → 201; unrelated to this batch, noted in passing.

## Cleanup performed

- `availability_history_retention_days` override cleared (source=default), test browser-agent enrollment revoked (list empty), test user `parityviewer` deleted (lookup 404), test server stopped, git worktree `/tmp/bd-head` removed, temp dir `%TEMP%\bd-parity` (binary, DB, cookies, scripts) deleted. No repo files modified; nothing committed or pushed.
