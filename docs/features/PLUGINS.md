# Plugins
> Version 1 — disk-loaded extensions: console pages and UI injections, event
> hooks, and an optional backend service exposed through the API.

A plugin is a directory on the server filesystem that extends BetterDesk. It
ships no Go code: the server reads a JSON manifest at startup and mounts the
declared surface through the same registries as built-in pages. Installing a
plugin means writing files into the plugins directory and restarting the
server, the same trust level as editing the server configuration. A plugin can
also run a backend service — either an externally managed HTTP process or a
child process the server supervises on an assigned loopback port — which lets
it act as an integration server (IoT bridges, protocol gateways, custom APIs).

## Extension points

| Extension point | What a plugin can do | Where it is defined |
| --- | --- | --- |
| Console page | Render an HTML fragment inside the Go console shell at `/plugins/{id}` or `/plugins/{id}/{slug}` | `pages[]` — fragment read at load time |
| Sidebar entry | Link the page under an existing sidebar section or its own **Plugins** section | `pages[].nav_section` |
| UI injections | Load console-wide CSS/JS and inject HTML fragments into built-in pages (shell, dashboard, devices, login) | `inject.styles`, `inject.scripts`, `inject.slots[]` |
| Settings tab | Add a tab to `/settings` with its own HTML panel | `inject.settings_tabs[]` |
| Static assets | Serve CSS, JS, images and fonts from the plugin directory | `/plugins/{id}/assets/...`; allowlisted extensions |
| Event hooks | Receive signed HTTP POST callbacks for server event bus types | `hooks` |
| Backend service | Run or point at an HTTP backend, reached through `/api/plugins/{id}/...` | `service` |
| Inventory API | Read-only listing of loaded, disabled and invalid plugins plus their pages, hooks, injections and service state | `GET /api/panel/plugins` |

## Console pages

- The page body is the HTML fragment named by `pages[].body` (`.html`, max 1 MiB).
  It is inserted into `<main>` of the console shell, so the sidebar, topbar,
  session and styling come from the console itself.
- The fragment is trusted markup from the plugin directory, rendered as trusted
  HTML. Review plugin HTML before installing it.
- A small JSON island is exposed to page scripts:
  `window.BetterDeskPlugin = {"id","name","version","slug","title"}`.
- The content security policy applies unchanged: inline `<script>` blocks in
  the fragment do **not** run, and inline event handlers are blocked
  (`script-src-attr 'none'`). Put JavaScript in files listed in `scripts[]`;
  they load as `<script defer>` from the same origin with the operator session.
- Access gates are evaluated server-side:
  - `section` — console section key; the viewer must have read access to that
    section (the same check as built-in pages, e.g. `devices`, `settings`).
  - `permission` — permission string; the viewer must hold it (e.g.
    `device.view`, `server.config`).
  - When both are set, both must pass. Omitting both leaves the page open to
    any signed-in operator. An unknown section or permission fails closed.
- Requests require a signed-in viewer (unauthenticated requests redirect to
  `/login`); only `GET` and `HEAD` are accepted; unknown plugin or slug returns
  404; a failed gate returns 403.
- The sidebar highlight token for the page is `plugin:{id}:{slug}`, which makes
  the nav entry active while the page is open.

### Sidebar entry

Set `pages[].nav_section` to place the page in the sidebar. Allowed values are
`main`, `management`, `tools`, `system`, `lab`, `commercialization`, `settings`
and `plugins` (the latter creates a **Plugins** section with the `extension`
icon when it does not exist yet). Omit `nav_section` for a page reachable only
by URL. The entry label is `pages[].title`; the translation key used for it is
`plugin.{id}.{slug}`, so a locale catalogue can override the label if it ships
that key. The entry is hidden when the viewer fails the page's gates.

## UI injections

`inject` lets a plugin affect the built-in console surfaces, from global
styling up to its own settings tab. The whole injection is gated by
`inject.section` / `inject.permission` (optional, both must pass); slots and
tabs inherit that gate and may narrow it with their own `section` /
`permission` fields.

```json
"inject": {
  "permission": "device.view",
  "styles": ["global.css"],
  "scripts": ["badge.js"],
  "slots": [
    {"name": "dashboard.widgets", "body": "widget.html"}
  ],
  "settings_tabs": [
    {"id": "hello-settings", "title": "Hello", "icon": "extension", "body": "tab.html", "permission": "server.config"}
  ]
}
```

### Global console assets

`inject.styles` (`.css`) and `inject.scripts` (`.js`) are added to **every**
authenticated console page the viewer is allowed to see, after the built-in
styles and scripts. Use them for themes, shared styles for injected fragments,
and script behaviour that has to be available on more than one page. Asset URLs
are served from `/plugins/{id}/assets/...` with `?v={version}` cache busting;
the asset route requires a signed-in viewer that passes the plugin's gate.

### Slots

A slot is an HTML fragment placed at a named mount point inside a built-in
template. Fragments from several plugins are appended in plugin load order
(directory name, alphabetical). Allowed slot names — anything else fails
validation, so an injection can never silently do nothing:

| Slot | Mount point | Visibility |
| --- | --- | --- |
| `console.shell.before` | Top of the console `<main>`, before the page content | Every signed-in console page |
| `console.shell.after` | Bottom of the console `<main>`, after the page content | Every signed-in console page |
| `dashboard.widgets` | Dashboard main column, right after the statistics cards | `/` |
| `dashboard.sidebar` | Dashboard right column, after the activity feed | `/` |
| `devices.toolbar` | Devices page, between the header and the folder/group bars | `/devices` |
| `login.after` | Login page, below the login card | `/login`, anonymous |

Slots are rendered without evaluation: the fragment is trusted HTML, like a
plugin page. Inline scripts inside slot fragments are blocked by CSP; use
`inject.scripts` (or a page `scripts[]` entry) for behaviour. A slot gated by
`section`/`permission` is omitted for viewers who fail the gate, and
`login.after` is only rendered for anonymous visitors when both the slot and the
injection are gate-free.

### Settings tabs

`inject.settings_tabs` adds tabs to the built-in `/settings` page. Each tab has:

- `id` — URL slug used as `/settings?tab={id}` (lowercase, 1–32 characters).
  Built-in ids are reserved: `general`, `auth`, `email`, `time`, `backup`,
  `branding`, `updates`, `webhooks`, `advanced`.
- `title` — tab label (1–60 characters), rendered in the tab bar.
- `icon` — Material Symbols name; defaults to `extension`.
- `body` — relative `.html` fragment rendered inside the shell when the tab is
  selected.
- `section` / `permission` — optional gate, inherited from the injection when
  empty.

Selecting a plugin tab renders the shell, the tab bar (with the plugin tab
active) and the fragment inside `<div class="settings-plugin-tab"
data-plugin-tab="{id}">`. An unknown or unauthorized `?tab=` value falls back to
`general`. Up to 8 tabs per plugin. Because the whole settings shell stays
available, plugin tab scripts can use `inject.scripts` and select their panel by
`data-plugin-tab`.

## Static assets

- Assets are files in the plugin directory served from
  `/plugins/{id}/assets/{path}`. Manifest references (`styles`, `scripts`) are
  checked at load time: they must be relative paths under the plugin directory
  with `.css` / `.js` extensions and at most 1 MiB each.
- The asset route accepts only these extensions: `.css`, `.js`, `.json`, `.txt`,
  `.png`, `.jpg`, `.jpeg`, `.gif`, `.svg`, `.webp`, `.ico`, `.woff2`. HTML and
  other document types are refused so a plugin cannot serve a page outside the
  shell.
- Asset requests require a signed-in viewer who passes the gate of at least one
  page of that plugin; the path is confined to the plugin directory (`..`,
  absolute paths and backslashes are rejected).
- Responses carry `Cache-Control: public, max-age=300`; append `?v=` (the shell
  does this automatically for page assets, global injections and plugin pages)
  to bust caches after a plugin update.

## Event hooks

A plugin can subscribe to server event bus types and receive signed HTTP POST
deliveries at the URL named in `hooks.url`.

```json
"hooks": {
  "events": ["peer_online", "peer_offline", "ticket_created"],
  "url": "http://127.0.0.1:8787/hooks/my-plugin",
  "secret": "at-least-16-characters-replace-me"
}
```

- `events` lists bus event type names, or `["*"]` for every event. Any type
  matching `[a-z0-9][a-z0-9_.-]{0,63}` is accepted, so both the named constants
  and literal publishers work. Common types include `peer_online`,
  `peer_offline`, `peer_banned`, `peer_unbanned`, `peer_deleted`,
  `enrollment_pending`, `help_request`, `session_started`, `session_closed`,
  `ticket_created`, `ticket_assigned`, `ticket_status_changed`,
  `organization_updated` and `device_approved`.
- `url` must be `http` or `https`, with a host and no embedded credentials.
  Plain `http` is allowed so a plugin can run a local receiver on loopback; the
  manifest is administrator-authored, so the URL is trusted configuration.
- `secret` is the HMAC key (16–256 characters). It is never returned by the
  API; anyone who can read the console can still read it from the plugin
  directory, so protect that directory accordingly.
- Delivery request:
  - Method `POST`, `Content-Type: application/json`.
  - Body is the Webhooks v1 envelope:
    `{"id":"evt_<hex>","event":"<bus type>","occurredAt":"<RFC3339 UTC>","data":{...}}`.
    `data` is the bus event payload (string values; `{}` when empty).
  - Headers: `User-Agent: BetterDesk-Plugin-Hooks/1`,
    `X-BetterDesk-Plugin: <plugin id>`, `X-BetterDesk-Event: <bus type>`,
    `X-BetterDesk-Signature: t=<unix>,v1=<hex HMAC-SHA256(secret, "<t>.<body>")>`.
    The signature format is identical to Webhooks v1; verify it with the same
    routine (`webhooks.VerifyHeader` in Go) and reject timestamps older than
    5 minutes.
  - Any 2xx response is success; non-2xx and transport errors are logged.
- Delivery is **best-effort**: one attempt per event, a bounded in-process
  queue (256 deliveries; overflow drops and logs), two workers, and a 10 second
  timeout. Redirects are not followed. There is no durable queue and no retry —
  use [Webhooks v1](WEBHOOKS.md) when delivery must survive restarts. A plugin
  that needs guaranteed processing should verify the signature and enqueue on
  its own side.

## Backend services

`service` turns a plugin into a running backend (and, with `hooks` and its own
listeners, into an integration server — for example an MQTT/Modbus/SNMP bridge
or a custom API). Declare exactly one of:

```json
"service": {
  "url": "http://127.0.0.1:9001",
  "permission": "device.view"
}
```

for a service you run yourself (systemd, Windows service, another container on
the same host), or:

```json
"service": {
  "command": ["python", "-u", "service.py"],
  "workdir": ".",
  "env": {"MY_OPTION": "value"},
  "health_path": "/health",
  "startup_timeout_seconds": 10,
  "permission": "device.view"
}
```

for a process the server supervises.

### Managed process lifecycle

- On startup the server picks a free loopback port, sets
  `BD_PLUGIN_LISTEN=127.0.0.1:<port>`, and starts `command` in `workdir`
  (default: the plugin directory). The process must bind that address.
- Environment received by the child:
  - a small allowlist of system variables (`PATH`, `PATHEXT`, `SystemRoot`,
    `windir`, `ComSpec`, `TEMP`, `TMP`, `TMPDIR`, `HOME`, `USERPROFILE`,
    `HOMEDRIVE`, `HOMEPATH`, `LANG`, `LC_ALL`, `TZ`, `OS`,
    `PROCESSOR_ARCHITECTURE`, `NUMBER_OF_PROCESSORS`, `APPDATA`, `LOCALAPPDATA`,
    `PROGRAMDATA`);
  - `service.env` entries (variable names `[A-Za-z_][A-Za-z0-9_]*`, values up
    to 4 KiB; the `BD_PLUGIN_` prefix is reserved);
  - server-injected variables: `BD_PLUGIN_ID`, `BD_PLUGIN_NAME`,
    `BD_PLUGIN_VERSION`, `BD_PLUGIN_DATA_DIR` (the persistent directory
    `<plugins dir>/.data/<id>`, created with mode 0750),
    `BD_PLUGIN_LISTEN`, `BD_PLUGIN_API_BASE` (`/api/plugins/<id>`).
- The server's own environment (JWT secret, database DSNs, vault keys) is
  **not** inherited.
- stdout and stderr are captured into the server log with a `[plugin:<id>]`
  prefix.
- If `health_path` is set, the server polls `GET http://127.0.0.1:<port><path>`
  every 200 ms until it answers 2xx or `startup_timeout_seconds` (default 10,
  range 1–120) elapses; a process that never becomes healthy is killed and
  retried.
- A process that exits is restarted with backoff starting at 1 second and
  doubling up to 30 seconds (reset after one minute of uptime). If the plugin is
  disabled, invalid or missing, nothing is started. Shutdown cancels the process
  context and waits for it to exit.

### API proxy

A running service is reachable through the API listener:

```
GET|POST|PUT|PATCH|DELETE /api/plugins/{id}/{path}?{query}
```

- The request is forwarded to `<service base URL>/{path}?{query}` (`/api/plugins/{id}` maps to the service root). Hop-by-hop headers, `Cookie`,
  `Authorization` and `Host` are removed; identity headers are added:
  `X-BetterDesk-Plugin`, `X-BetterDesk-User`, `X-BetterDesk-Role`,
  `X-BetterDesk-Forwarded-Prefix` (`/api/plugins/{id}`). The console session is
  never exposed to the plugin.
- The response status, headers and body are returned to the caller. Hop-by-hop
  headers and `Set-Cookie` are stripped; redirects are not followed.
- Access is gated by `service.permission` (default `server.config`) through the
  same panel RBAC check as every other panel route. The permission is checked
  against the authenticated operator; the plugin backend sees the resolved user
  and role in the identity headers.
- `404` when the plugin is unknown or declares no service; `503` when the
  service is declared but not running (yet); `502` when the backend cannot be
  reached.
- Because the console proxies `/api/*` to the API listener, plugin page scripts
  can call `/api/plugins/{id}/...` directly with the operator session.

The managed service listens on loopback only. A plugin that has to accept
connections from IoT devices or webhooks should bind its own listener (for
example an MQTT port) inside its service process and keep the console API
behind the proxy gate; the proxy is for operator-driven features, not a public
ingress.

### Inventory API

`GET /api/panel/plugins` — class `panel`, audience `operator`, guard
`perm:server.config`. Returns every directory outcome with its pages, hooks,
injections and service state:

```json
{
  "plugins": [
    {
      "id": "example-hello",
      "name": "Example Hello",
      "version": "1.1.0",
      "status": "loaded",
      "pages": [{"slug":"index","path":"/plugins/example-hello","title":"Hello Plugin","permission":"device.view","nav_section":"tools"}],
      "hooks": {"events":["peer_online","peer_offline"],"url":"http://127.0.0.1:8787/hooks/example-hello"},
      "inject": {"slots":["dashboard.widgets"],"settings_tabs":["example-hello"]},
      "service": {"mode":"managed","permission":"device.view","running":true,"url":"http://127.0.0.1:50321","pid":1234}
    }
  ]
}
```

`status` is `loaded`, `disabled` or `invalid`; invalid entries carry an `error`
string and are not mounted. Hook secrets and `service.env` values are never
returned.

## Manifest reference

`plugin.json` lives at the root of each plugin directory. Unknown fields are
rejected (strict decode), so a typo fails the plugin instead of silently
disabling it.

| Field | Required | Rules |
| --- | --- | --- |
| `api_version` | yes | Must be `1`. |
| `id` | yes | Lowercase letters, digits and hyphens, 2–48 characters, `^[a-z0-9][a-z0-9-]{1,47}$`. Unique across the directory; the first directory (alphabetical) wins and a duplicate is `invalid`. |
| `name` | yes | 1–80 characters. |
| `version` | yes | `^[A-Za-z0-9][A-Za-z0-9._+-]{0,31}$`. |
| `description` | no | Up to 280 characters. |
| `author` | no | Up to 80 characters. |
| `homepage` | no | Up to 200 characters. |
| `enabled` | no | Default `true`. `false` lists the plugin as `disabled` without mounting pages, injections, hooks or services. |

`pages[]` (up to 8):

| Field | Required | Rules |
| --- | --- | --- |
| `slug` | no | Default `index`. `^[a-z0-9][a-z0-9-]{0,31}$`; unique per plugin; `assets` is reserved. `index` maps to `/plugins/{id}`. |
| `title` | yes | 1–120 characters. Page title and sidebar label fallback. |
| `icon` | no | Material Symbols name; defaults to `extension`. |
| `nav_section` | no | One of the sidebar sections above. Omit for a URL-only page. |
| `section` / `permission` | no | Access gates (fail-closed). |
| `body` | yes | Relative `.html` path inside the plugin directory, max 1 MiB. |
| `styles[]` / `scripts[]` | no | Relative `.css` / `.js` paths, max 1 MiB each. |

`inject`:

| Field | Required | Rules |
| --- | --- | --- |
| `section` / `permission` | no | Gate for the whole injection; inherited by slots and tabs. |
| `styles[]` / `scripts[]` | no | Console-wide assets, same rules as page assets. |
| `slots[]` | no | Up to 16 entries (`name`, `body`, optional `section` / `permission`). `name` must be one of the slot names; `body` is a relative `.html` path. |
| `settings_tabs[]` | no | Up to 8 entries (`id`, `title`, optional `icon`, `body`, optional `section` / `permission`). `id` cannot shadow a built-in settings tab and must be unique. |

`hooks`:

| Field | Required | Rules |
| --- | --- | --- |
| `events[]` | yes | Non-empty, unique, each `*` or `[a-z0-9][a-z0-9_.-]{0,63}`. |
| `url` | yes | `http`/`https`, host present, no credentials, max 2048 characters. |
| `secret` | yes | 16–256 characters. |

`service`:

| Field | Required | Rules |
| --- | --- | --- |
| `url` | one of | External HTTP service base URL (`http`/`https`, host, no credentials). Mutually exclusive with `command`. |
| `command[]` | one of | Managed process argv (1–32 non-empty arguments). |
| `workdir` | no | Relative directory inside the plugin directory; default `.`. |
| `env` | no | Map of up to 32 variables; names `[A-Za-z_][A-Za-z0-9_]*`; `BD_PLUGIN_*` reserved. |
| `health_path` | no | Absolute path polled until it answers 2xx. |
| `startup_timeout_seconds` | no | 1–120, default 10. |
| `permission` | no | Panel permission required for the API proxy; default `server.config`. |

## Directory and lifecycle

- Default plugins directory: `<directory of the key file>/plugins` (for the
  default `id_ed25519` that is `./plugins`). Override with `PLUGINS_DIR`.
- Each direct subdirectory containing `plugin.json` is one plugin candidate;
  directories without a manifest, dot-prefixed directories (including the
  service data directory `.data/`) and symlinked directories are skipped. The
  manifest `id` is independent of the directory name.
- Loading happens once at server start. Adding, removing or editing a plugin
  requires a restart; there is no hot reload.
- One broken plugin never blocks the server or the other plugins: validation
  errors are recorded as `status: "invalid"` with the reason, and surfaced by
  `GET /api/panel/plugins` and the server log (`[plugins]` prefix).
- The loader checks that every referenced file exists, is a regular file and
  fits the size limits before a plugin becomes `loaded`.
- Plugin pages and injections are served by the Go console (`CONSOLE_UI=go`).
  With `PANEL_UI=node` the page layer belongs to the Node console, which knows
  nothing about `/plugins/`; the inventory API, event hooks and backend services
  still work.

## Security model

- **Filesystem trust.** Anyone who can write to the plugins directory can
  render arbitrary HTML and JavaScript inside the console origin with the
  operator's session, call any API the operator can call, and — through
  `service.command` — execute a process as the server user. Keep the plugins
  directory writable only by the server's service account, and review plugin
  contents like server configuration.
- **No server-side Go code.** Manifest fields are validated and all file access
  is confined to the plugin directory. Plugin behaviour on the server side runs
  only as the supervised child process, with a scrubbed environment.
- **Gates fail closed.** Pages, injections, slots and settings tabs are mounted
  only when a signed-in viewer passes their `section` / `permission` gates;
  login slots must be gate-free. The service proxy enforces
  `service.permission` on every request and strips `Cookie` / `Authorization`
  before forwarding.
- **Secrets stay out of the API and logs.** `hooks.secret` and `service.env`
  values are used only internally and are never included in
  `GET /api/panel/plugins` or log lines.

## What v1 does not cover

- No in-process Go plugins or custom route handlers registered by the manifest
  (use the service proxy).
- No public (unauthenticated) ingress on the API listener; IoT device traffic
  must reach a listener the plugin service opens itself.
- No injection into JS-rendered internals such as the device detail drawer; the
  available slots are the documented mount points.
- No plugin storage API or database migrations: a plugin keeps state in its
  `BD_PLUGIN_DATA_DIR` or in its own database.
- No manifest signing, marketplace, registry or update channel.
- No hot reload of manifests, pages or services.
- Hooks are fire-and-forget; durable event delivery is the Webhooks v1 surface.

## Reference plugin

[`plugins/example-hello/`](../../plugins/example-hello) exercises every
extension point: a console page with a sidebar entry under **Tools**,
console-wide CSS/JS, a dashboard widget, a **Settings → Hello Plugin** tab,
signed `peer_online` / `peer_offline` hooks with a local receiver
(`hooks/receiver.py`), and a managed Python service (`service.py`) answering
`/health` and `/ping` through `/api/plugins/example-hello/ping`. Copy the
directory into the plugins directory, restart, and open
`/plugins/example-hello`. Change the shipped `hooks.secret` before any use
outside a lab; remove the `service` block if Python is not available.

## Code map

| Area | File |
| --- | --- |
| Manifest schema and validation | `betterdesk-server/plugins/manifest.go` |
| Directory loading, statuses, lookups, injections | `betterdesk-server/plugins/registry.go` |
| Relative-path confinement | `betterdesk-server/plugins/safepath.go` |
| Event hook delivery and signing | `betterdesk-server/plugins/hooks.go` |
| Managed services, supervision, env scrubbing | `betterdesk-server/plugins/service.go` |
| Console pages, nav, assets, injection rendering | `betterdesk-server/web/plugins.go` |
| Slot mount points | `betterdesk-server/web/templates/layouts/app.html`, `web/templates/pages/{dashboard,devices,settings,login,plugin}.html` |
| Inventory API and service proxy | `betterdesk-server/api/plugins_handlers.go` |
| Startup wiring | `betterdesk-server/main.go` (`startPlugins`) |
