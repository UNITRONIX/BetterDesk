# External Reverse Proxy Guide

Use this guide when **Caddy, Nginx, Nginx Proxy Manager, or Traefik** already terminate TLS on port **443** and proxy HTTP to BetterDesk on localhost.

> **BetterDesk Next 4.0 — panel separation:** the administrator panel (`5443` native HTTPS, or
> `5000` HTTP) is **LAN-only** and is not published through a public proxy. A public hostname
> should terminate TLS for the **customer helpdesk panel** on its own listener (`5444` by
> default, one port per company) and never for the admin panel. See
> [HELPDESK_PANELS.md](HELPDESK_PANELS.md). Sections below describing a publicly proxied
> console panel are legacy 3.x layouts; if you intentionally keep that layout you must set
> `ADMIN_PANEL_LOCAL_ONLY=false` and accept that the administrator panel is reachable from the
> internet.
>
> Dedicated customer hostname example:
>
> ```caddyfile
> helpdesk.example.com {
>     reverse_proxy 127.0.0.1:5444
> }
> ```
>
> ```nginx
> server {
>     listen 443 ssl;
>     server_name helpdesk.example.com;
>     # ssl_certificate ...;
>     location / {
>         proxy_pass http://127.0.0.1:5444;
>         proxy_set_header Host $host;
>         proxy_set_header X-Real-IP $remote_addr;
>         proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
>         proxy_set_header X-Forwarded-Proto https;
>     }
> }
> ```

> **Quick answer for Caddy users:** TLS belongs on Caddy. BetterDesk panel stays **HTTP on `127.0.0.1:5000`**. Set `HTTPS_ENABLED=false`, `TRUST_PROXY=Y`, and `HOST=127.0.0.1`. Do **not** run the installer's Let's Encrypt for the panel when Caddy owns certificates.

See also: [HTTPS Setup](HTTPS_SETUP.md) (native panel TLS vs proxy), [Configuration](../wiki/Configuration.md) (env reference), and **[CONNECTION_PORTS.md](../CONNECTION_PORTS.md)** for the port table, firewall profiles and what short-code pairing needs.

---

## Directory / path-based reverse proxy (not supported)

BetterDesk expects the public HTTP/HTTPS surface at the **hostname root** (or on **separate subdomains**). A single shared host with a directory prefix is **not supported**, for example:

```text
https://example.com/betterdesk   ← not supported
```

Use one of these instead:

| Layout | Example | Notes |
|--------|---------|--------|
| Root vhost | `https://desk.example.com/` | Panel at `/`, Client API preferably on another host (see below) |
| Split subdomains | `console.` / `api.` / optional WSS host | Recommended production layout |

**Why path prefixes fail for a full stack**

- **RustDesk native ID/relay** are configured as **host:port**, not as an HTTP path. Signal/relay traffic on `21116` (TCP+UDP) and `21117` (TCP) is not HTTP and cannot sit under `/betterdesk`.
- Optional native WSS uses fixed root paths (`/ws/id`, `/ws/relay`) on the hostname.
- Agents and Mesh paths are root-relative (`/api`, `/cdap`, `/agent.ashx`, …).
- The web console currently emits absolute root URLs (`/api/...`, `/ws/...`, `/css/...`, `/js/...`); there is no configurable application base path.

Tracking: [#533](https://github.com/UNITRONIX/BetterDesk/issues/533) (possible future **panel-only** path prefix — not a supported full-stack deployment model).

---

## Short-code pairing over a proxy

Pairing needs the Client API reachable on one URL. With this guide's layout that means `/api`
(the Client API allowlist) must go to Go `:21114`, not to the panel catch-all. The client
probes `https://host`, so no port has to be typed; the code itself must never travel over
plaintext. Checklist:

- `PUBLIC_SERVER_ID` (or `RENDEZVOUS_SERVERS`) set to the public hostname, or the server
  reports the internal host it sees in the request and the client rejects the mismatch.
- `21116/tcp+udp` and `21117/tcp` open: pairing succeeds without them, but the session then
  fails.
- `POST /api/pairing/redeem` must not be blocked by a proxy rule that only allows `GET`.
- Verify: `curl -s -o /dev/null -w '%{http_code}\n' -X POST https://host/api/pairing/redeem -H 'Content-Type: application/json' -d '{"code":"ABC234","device_id":"1"}'`
  must print `401` (unknown code), not `404` or `405`.

---

## Choose your TLS model

| Model | When to use | Panel TLS | Signal/relay TLS | Cert management |
|-------|-------------|-----------|------------------|-----------------|
| **External reverse proxy** (this guide) | Caddy/Nginx/NPM on `:443` | Proxy (HTTPS → HTTP `:5000`) | Usually plain TCP/UDP; WSS via proxy paths | Your proxy (e.g. Caddy auto-LE) |
| **Native panel HTTPS** | No external proxy; direct access to server | BetterDesk `:5443` or `:443` | Optional Enterprise TLS on Go | Installer LE / custom cert |
| **Enterprise TLS** | Direct client access without HTTP proxy | BetterDesk HTTPS | Go `-tls-signal` / `-tls-relay` | Installer / custom cert |

**Do not combine** installer Let's Encrypt on the panel **and** external TLS on the same hostname — you get port conflicts, double certificates, and redirect loops.

---

## Architecture

```text
Internet
   │
   ▼
[Caddy/Nginx :443 TLS]
   ├── /                 ──► http://127.0.0.1:5000   (Node.js panel)
   ├── /ws/rendezvous    ──► http://127.0.0.1:5000   (Web Remote → hbbs TCP :21116)
   ├── /ws/relay         ──► http://127.0.0.1:5000   (Web Remote → hbbr TCP :21117)
   ├── /ws/id            ──► http://127.0.0.1:21118  (native RustDesk signal WSS, optional)
   └── /ws/relay (native)──► http://127.0.0.1:21119  (native RustDesk relay WSS — same path; see collision note)

Clients (RustDesk native) ──► TCP/UDP :21116, TCP :21117  (direct to host — not HTTP-proxied)
Client API                ──► TCP :21114 (split) or :21121 (single / compat) — see below
```

> **Web Remote vs native WSS:** Never route `/ws/rendezvous` to Go `:21118`. The browser client sends **TCP-framed** protobufs and the panel bridges them to hbbs TCP. Go WSS expects **raw** protobuf — a wrong upstream closes the socket immediately with code **1000** (see [#329](https://github.com/UNITRONIX/BetterDesk/issues/329)). `/ws/relay` is owned by **both** Web Remote (panel `:5000`) and optional native WebSocket Mode (Go `:21119`); on one hostname prefer the panel catch-all for Web Remote, or put native WSS on a separate host/port. The panel `:5000` owns `/remote*`, every `/ws/*` path and the `.ashx` endpoints in **both** console modes: under `CONSOLE_UI=go` the Go console proxies them to the Node console, so the proxy rules below stay identical.

### Console split under `CONSOLE_UI=go`

The Go console serves the panel pages; the Node console keeps the browser client
and every WebSocket path. Both listen on the same host, so one proxy target
(`:5000`) reaches both — the Go console proxies the Node-owned paths onward.

| Path | Owner | Notes |
|------|-------|-------|
| `/remote`, `/remote/*`, `/remote-cdap/*`, `/remote-desktop/*` | Node `:5000` | Browser client pages |
| `/api/remote/*` | Node `:5000` | Browser client session API |
| `/ws/*` | Node `:5000` | Rendezvous, relay, chat, device status, CDAP, terminal |
| `/meshrelay.ashx`, `/agent.ashx`, `/control.ashx` | Node `:5000` | MeshCentral compatibility |
| `/api/*` (everything else) | Go `:21114` | REST API and RustDesk client handlers |
| Panel pages (`/`, `/devices`, `/settings`, …) | Go `:5001` | `PANEL_UI=go`; `PANEL_UI=node` proxies them to Node |

`/api/remote-targets` belongs to Go even though it shares a prefix with
`/api/remote/`; the split matches on the trailing slash.

### Client API vs panel on the same hostname

Panel routes under `/api/...` (auth, settings, panel REST) and RustDesk **Client API** routes (`/api/login`, `/api/ab`, `/api/heartbeat`, …) share the `/api` prefix. Sending **all** `/api/` traffic to panel `:5000` is wrong for desktop clients; sending **only** `/api/ws/` to Go while login stays on `:5000` is a common VPS mistake and leads to `initiator_token_rejected` after a logged-in connect ([Discussion #452](https://github.com/UNITRONIX/BetterDesk/discussions/452)).

**Recommended:** separate public hostname (or port) for Client API.

| Hostname / port | Upstream | Client field |
|-----------------|----------|--------------|
| `console.example.com` → `:5000` | Panel + Web Remote | browser only |
| `api.example.com` → `:21114` (split) or `:21121` (single) | Go Client API | RustDesk **API Server** |
| `desk.example.com` → `/ws/id` `:21118`, `/ws/relay` `:21119` | Native WSS | ID / Relay + WebSocket Mode |

Nginx sketch (API vhost — adjust port for your layout):

```nginx
server {
    listen 443 ssl;
    server_name api.example.com;
    # ssl_certificate …;

    location / {
        proxy_pass http://127.0.0.1:21114;   # split Go; use 21121 for AIO / Node compat proxy
        proxy_http_version 1.1;
        proxy_set_header Host $host;
        proxy_set_header X-Real-IP $remote_addr;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto https;
        # WebSocket for /api/ws/events if used:
        proxy_set_header Upgrade $http_upgrade;
        proxy_set_header Connection "upgrade";
        proxy_read_timeout 86400s;
        proxy_buffering off;
    }
}
```

If you must share one hostname, you need an explicit allowlist of Client API paths to Go (or `:21121`) **before** the panel catch-all — and you must not leave `/api/login` on `:5000`. Prefer the separate API host above. Set `PUBLIC_API_URL` / Settings → Public client endpoints accordingly.

When TLS terminates on Nginx/Caddy, keep Go upstreams on **plain HTTP**. Do not set `TLS_API=Y` without `TLS_CERT`/`TLS_KEY`, and do not enable Go signal/relay TLS unless you intend Enterprise dual-TLS.

---

## BetterDesk configuration

### Installer (recommended)

```bash
sudo betterdesk.sh
```

Choose one of:

- **SSL Configuration (C)** → **External reverse proxy (Caddy/Nginx)**
- **Protocol Toggle (T)** → **External reverse proxy mode**

The installer applies `.env` + systemd settings and writes ready-to-copy snippets under:

```text
/opt/rustdesk/reverse-proxy/
  caddy.Caddyfile.snippet      # or nginx.betterdesk.conf.snippet
  betterdesk.env.snippet
  verify.sh
  firewall-notes.txt
```

### Manual `.env` (console)

```env
HOST=127.0.0.1
HTTPS_ENABLED=false
HTTP_REDIRECT_HTTPS=false
TRUST_PROXY=Y
PORT=5000

# When the public hostname differs from how you reach the server locally:
PANEL_PUBLIC_HOST=console.example.com
PANEL_PUBLIC_URL=https://console.example.com
PUBLIC_SERVER_ID=desk.example.com
PUBLIC_RELAY_SERVER=desk.example.com
PUBLIC_API_URL=https://api.example.com

# WebSocket origin allow-list (comma-separated); same-host browser upgrades are always allowed
WS_ALLOWED_ORIGINS=https://console.example.com
```

Restart after changes:

```bash
sudo systemctl restart betterdesk-console betterdesk-server
```

### Go server trust proxy

The Go REST API uses `X-Forwarded-For` for rate limits only when proxy trust is enabled. The Go **signal WebSocket** (`/ws/id` on port `21118`) also uses `X-Real-IP` / `X-Forwarded-For` for client session keys when trust is enabled — required for RustDesk WebSocket Mode behind Nginx/Caddy ([#276](https://github.com/UNITRONIX/BetterDesk/issues/276)).

Set **`TRUST_PROXY=Y`** and **`TRUSTED_PROXIES`** to the reverse proxy’s address(es) as CIDR or bare IP.

Same-host Nginx/Caddy (typical):

```bash
TRUST_PROXY=Y
TRUSTED_PROXIES=127.0.0.1/32,::1/128
```

Remote proxy on the LAN:

```bash
TRUST_PROXY=Y
TRUSTED_PROXIES=192.168.1.5/32
```

Or add `-trust-proxy` and `-trusted-proxies=127.0.0.1/32` to `ExecStart`. The installer sets `-trust-proxy` in reverse-proxy mode; after this release, also set `TRUSTED_PROXIES` in `.env` (panel update merges the key from `.env.example`).

> **Security:** `TRUST_PROXY=Y` alone is not enough. If `TRUSTED_PROXIES` is empty, the Go server **ignores** forwarded headers and logs a configuration warning. Bind signal/API so only the proxy can connect, or attackers could otherwise spoof client IPs.

> **Note:** `TRUST_PROXY=Y` in `.env` enables trust for **both** the Node.js panel and the Go server. Node also accepts `1` / `yes`; Go requires **`Y`**. `TRUSTED_PROXIES` is read by the **Go server** (session keys / API client IP).

> **UDP/TCP signal** on port **21116** cannot use HTTP headers. `TRUST_PROXY` / `TRUSTED_PROXIES` do not apply to native UDP/TCP rendezvous.

### Bind addresses

| Setting | Same-host proxy | Remote proxy (Caddy on another server) |
|---------|-----------------|----------------------------------------|
| `HOST` | `127.0.0.1` (default wizard) | `0.0.0.0` — wizard asks and sets this |
| Upstream in Caddy/Nginx | `127.0.0.1:5000` | BetterDesk LAN IP, e.g. `192.168.1.10:5000` |
| Firewall | Panel not WAN-exposed | Restrict `:5000` to proxy IP only |

`API_HOST` stays `0.0.0.0` by default so Client API (`:21121`) remains WAN-reachable unless you proxy it separately.

The installer wizard asks **“Is the reverse proxy on this server?”** — answer **No** when Caddy runs elsewhere; it sets `HOST=0.0.0.0` and uses your LAN IP in generated snippets.

---

## Caddy configuration

Caddy automatically obtains and renews Let's Encrypt certificates and sets `X-Forwarded-Proto`, `X-Forwarded-For`, and related headers on upstream requests.

### Panel only (browser console)

```caddy
console.example.com {
    reverse_proxy 127.0.0.1:5000

    encode gzip zstd
    header {
        X-Content-Type-Options nosniff
        X-Frame-Options DENY
        Referrer-Policy strict-origin-when-cross-origin
    }
}
```

### Panel + Web Remote (same hostname)

Web Remote needs `/ws/rendezvous` and `/ws/relay` on the **panel**. Do not add `/ws/rendezvous` to any Go `:21118` matcher. With `CONSOLE_UI=go` the Go console owns the same paths on the panel port and bridges them to local TCP `21116`/`21117` itself.

```caddy
desk.example.com {
    # Optional: native RustDesk WebSocket Mode (signal only)
    handle /ws/id {
        reverse_proxy http://127.0.0.1:21118
    }

    # Catch-all: panel UI + Web Remote (/ws/rendezvous, /ws/relay)
    reverse_proxy http://127.0.0.1:5000

    encode gzip zstd
    header {
        X-Content-Type-Options nosniff
        X-Frame-Options DENY
        Referrer-Policy strict-origin-when-cross-origin
    }
}
```

### Panel + native RustDesk WSS (same hostname, no Web Remote relay)

When desktop clients use `allow-websocket=Y` and you do **not** need browser Web Remote on this vhost, you may also route native relay WSS:

```caddy
desk.example.com {
    handle /ws/id {
        reverse_proxy http://127.0.0.1:21118
    }
    handle /ws/relay {
        reverse_proxy http://127.0.0.1:21119
    }
    reverse_proxy http://127.0.0.1:5000

    encode gzip zstd
    header {
        X-Content-Type-Options nosniff
        X-Frame-Options DENY
        Referrer-Policy strict-origin-when-cross-origin
    }
}
```

> **Collision:** `handle /ws/relay` → `:21119` steals Web Remote’s relay path. Use the Web Remote snippet above (no `/ws/relay` → Go), or separate hostnames for native WSS vs the console.

Upstream to BetterDesk is always **`http://`** unless you enabled Enterprise TLS on Go ports (unusual behind an external proxy).

#### Client settings (critical — avoids Caddy `308` and `initiator_not_registered`)

| Field | Value |
|-------|--------|
| ID / Relay server | `desk.example.com` (no `ws://` prefix) |
| API server | `https://desk.example.com:21121` **or** the public API URL you expose (HTTPS if Caddy terminates TLS) |
| Use WebSocket | On |

**Do not** configure the client with plain `ws://desk.example.com/ws/id`. Caddy’s automatic HTTPS redirects `ws://` → `https://` with **HTTP 308**, and the RustDesk client reports `WebSocket connection failed (HTTP error: 308)`. Always use **WSS** (the client builds `wss://` when the ID host is HTTPS / WebSocket mode behind TLS).

Also set on the BetterDesk host:

```env
TRUST_PROXY=Y
TRUSTED_PROXIES=<caddy-LAN-IP>/32
HOST=0.0.0.0
```

Without `TRUST_PROXY`, Go may key WebSocket sessions by the proxy’s LAN IP instead of the client’s public IP, so PunchHole sees `initiator_not_registered` even after a successful `/ws/id` upgrade ([#294](https://github.com/UNITRONIX/BetterDesk/issues/294), [#276](https://github.com/UNITRONIX/BetterDesk/issues/276)).

Reload Caddy after editing:

```bash
sudo systemctl reload caddy
# or: caddy validate --config /etc/caddy/Caddyfile && sudo systemctl reload caddy
```

---

## Desktop WebSocket Mode checklist (not server WebSocket-only)

BetterDesk supports RustDesk **desktop WebSocket Mode** (WSS signal/relay). There is **no** server toggle that disables native TCP/UDP listeners — “WS-only” means client settings plus optional firewall/proxy choices. Desktop WSS maturity is in **≥ 3.4.0** (proxy session keys, full WS relay frames); hbbr bridges mixed TCP↔WS for Web Remote → WS Mode ([#397](https://github.com/UNITRONIX/BetterDesk/issues/397)). **3.4.2** fixed Web Remote after the enrollment gate, not desktop WS-only. FAQ: [#344](https://github.com/UNITRONIX/BetterDesk/issues/344).

### Two stacks — do not mix

| Stack | Client | Public paths | Upstream |
|-------|--------|--------------|----------|
| Native desktop WSS | RustDesk with `allow-websocket=Y` / “Use WebSocket” | `/ws/id`, optional `/ws/relay` | Go `:21118` / `:21119` (raw protobuf) |
| Web Remote | Browser RdClient | `/ws/rendezvous`, `/ws/relay` | Panel `:5000` → TCP `:21116` / `:21117` (TCP-framed) |

Never route `/ws/rendezvous` to Go. On **one hostname**, `/ws/relay` cannot cleanly serve both stacks — prefer the panel catch-all for Web Remote, or put native WSS on a **separate hostname** (examples below).

### Operator checklist

1. **Client:** WebSocket Mode on; ID host is an HTTPS domain so the client builds **`wss://`**. Do not put `ws://…/ws/id` in the ID field (Caddy auto-HTTPS → HTTP **308** — [#294](https://github.com/UNITRONIX/BetterDesk/issues/294)).
2. **Proxy:** `/ws/id` → `:21118`. For desktop relay WSS, `/ws/relay` → `:21119` only when Web Remote is not on that vhost (or use a second hostname).
3. **Go env:** `TRUST_PROXY=Y` and `TRUSTED_PROXIES=<proxy CIDR>`; `X-Real-IP` / `X-Forwarded-For` as **IP-only** ([#276](https://github.com/UNITRONIX/BetterDesk/issues/276), [#294](https://github.com/UNITRONIX/BetterDesk/issues/294)).
4. **Homogeneous transport (desktop↔desktop):** both peers should use the same mode for best results. Mixed WSS (`:21119`) + native TCP/TLS (`:21117`) is bridged by hbbr with BytesCodec↔WS translation for Web Remote → WS Mode ([#397](https://github.com/UNITRONIX/BetterDesk/issues/397)); older builds rejected mixed pairs ([#290](https://github.com/UNITRONIX/BetterDesk/issues/290)).
5. **Optional hardening:** firewall WAN `21116` TCP/UDP and `21117` if you want traffic only on 443 WSS — BetterDesk does **not** enforce this.
6. **Config gap:** panel key/generator TOML does **not** emit `allow-websocket` — set it in a custom client build or manually.

### Separate hostnames (recommended when both Web Remote and native WSS are needed)

| Hostname | Role | Key proxy routes |
|----------|------|------------------|
| `console.example.com` | Panel + Web Remote | `/` and `/ws/*` → panel `:5000` (no `/ws/id` → Go required) |
| `desk.example.com` | Native desktop WSS | `/ws/id` → `:21118`, `/ws/relay` → `:21119`; set client ID/relay to this host |

Set `PANEL_PUBLIC_HOST`, `PUBLIC_SERVER_ID`, and related vars under [Split DNS / multiple hostnames](#split-dns--multiple-hostnames) (or **Settings → Public client endpoints**).

### How to verify

1. Desktop client stays online via `wss://YOUR_DOMAIN/ws/id` (proxy → `:21118`).
2. Two WebSocket Mode peers can connect (relay or punch as applicable).
3. Behind a proxy, Go logs show `effective=<client-ip>:<non-zero-port>` (not `:0`).
4. If Web Remote is used, browser `/ws/rendezvous` hits panel `:5000`, not Go.

More Nginx detail and troubleshooting: [HTTPS_SETUP.md — RustDesk Client WSS Through Nginx](HTTPS_SETUP.md#rustdesk-client-wss-through-nginx).

---

## Nginx configuration

Full examples with WebSocket timeouts and RustDesk WSS paths are in [HTTPS_SETUP.md — Option 4](HTTPS_SETUP.md#option-4-reverse-proxy-with-nginx) and [RustDesk Client WSS Through Nginx](HTTPS_SETUP.md#rustdesk-client-wss-through-nginx).

Critical rules:

1. **Never** route `/ws/rendezvous` to Go `:21118` — that path belongs to the panel Web Remote bridge (`:5000` → hbbs TCP).
2. **`location = /ws/id`** (and optional native **`location = /ws/relay`**) must appear **before** generic `location ~ ^/ws/` (panel routes). Native `/ws/relay` → `:21119` conflicts with Web Remote on the same hostname.
3. Set `proxy_set_header X-Forwarded-Proto $scheme` and `X-Forwarded-For`.
4. Use `proxy_buffering off` and long `proxy_read_timeout` for `/ws/` paths (86400s for web remote).
---

## Split DNS / multiple hostnames

When the panel, ID server, relay, and Client API use different public names:

| Env variable | Example | Purpose |
|--------------|---------|---------|
| `PANEL_PUBLIC_HOST` | `console.example.com` | Dashboard client-config hostname (a **client-facing** name — not the address you open the panel on) |
| `PUBLIC_SERVER_ID` | `desk.example.com` | RustDesk ID server in client settings |
| `PUBLIC_RELAY_SERVER` | `desk.example.com` | Relay hostname (defaults to ID server). Optional `host:port` (e.g. `desk.example.com:21119`) is kept as-is. A bare hostname is advertised to clients as `host:21117` in Dashboard / deploy strings / QR so RustDesk 1.4.8/1.4.9 does not fall back to the API port. |
| `PUBLIC_API_URL` | `https://api.example.com` | Full Client API URL for deploy strings / QR |

You can also edit these in **Settings → Public client endpoints** (no console restart required for display values). Native clients still need direct `21116`/`21117` (or WebSocket Mode on 443) — HTTPS reverse proxy alone does not replace those ports.

**Docker:** panel saves to `/app/data/public-endpoints.env` on the `console-data` volume (survives container recreate). Non-empty Compose `environment:` values for these keys take precedence over the file. Do not set empty `PUBLIC_*=` keys in compose. On first read after upgrade, values are migrated from console `.env` if the durable file is empty.

### Internal-only admin hostname, public client hostname

A common layout is to open the console through a private name (LAN DNS or a VPN
zone) while clients and Support Agents use a public one:

```
betterdesk.domain.internal  -> console (operators only, never published)
betterdesk.domain.com       -> Client API / ID / relay advertised to clients
```

None of the `PUBLIC_*` or `PANEL_PUBLIC_HOST` variables choose where the console
listens — they only choose which hostname gets handed to clients. So:

- **Never** set `PANEL_PUBLIC_HOST` to the internal name. It feeds the Dashboard
  client config, QR codes, deploy strings and the pairing bundle, and it also
  decides the HTTP→HTTPS redirect target. Agents outside that DNS zone then fail
  with a connect timeout.
- Set `PUBLIC_SERVER_ID`, `PUBLIC_RELAY_SERVER` and `PUBLIC_API_URL` to the
  **public** name. `PUBLIC_API_URL` additionally pins the Quick Support profile
  (scheme, port and host), so set it even when API and panel share one host.
- Keep the internal name out of the public proxy: the Go console binds all
  interfaces on `CONSOLE_UI_PORT`, and `ADMIN_PANEL_LOCAL_ONLY` is enforced on
  the Node console by **peer address**, not by hostname — a public router that
  reaches the console is exposed even with the flag on.
- Session cookies are host-only, so each hostname logs in separately. There is no
  Host allowlist and no Origin pinning to configure; both names work at once.
- Private-only names (`.internal`, `.local`, `.lan`, `home.arpa`, bare container
  names) are treated as unreachable for agents: they are never taken from the
  request `Host`/`X-Forwarded-Host` as a client-endpoint fallback, and the
  Dashboard and Keys pages warn when such a name ends up in a QR. LAN-routable
  addresses (`192.168.x.x`) stay allowed for offline deployments.

```env
PUBLIC_SERVER_ID=betterdesk.domain.com
PUBLIC_RELAY_SERVER=betterdesk.domain.com
PUBLIC_API_URL=https://betterdesk.domain.com
TRUST_PROXY=true
TRUSTED_PROXIES=172.16.0.0/12,127.0.0.0/8,::1/128
# PANEL_PUBLIC_HOST intentionally unset (or the public name)
```

See [RustDesk Client Deployment](RUSTDESK_CLIENT_DEPLOYMENT.md).

### Quick Support and Security Audit behind a proxy (issue #596)

`PUBLIC_API_URL`, `PUBLIC_SERVER_ID`, `PUBLIC_RELAY_SERVER` and `PANEL_PUBLIC_HOST` are now also passed to both containers in the Docker split profile (`docker-compose.quick.yml`) and to the single container. Leave them unset to manage them from **Settings → Public client endpoints**.

- **Quick Support** (`/quick-support`) uses `PUBLIC_API_URL` for the profile's `api-server` scheme/port (e.g. `https://desk.example.com` without `:21114`) and `PUBLIC_SERVER_ID`/`PANEL_PUBLIC_HOST` for the host. Without `PUBLIC_API_URL`, a console request arriving through a reverse proxy (`X-Forwarded-Proto: https`, `X-Forwarded-Host`) pre-fills `https` and port `443`; direct deployments keep `http` and `:21114`. The API port `21114` itself is unchanged.
- **Security Audit → API TLS** passes when at least one is true: local `TLS_CERT`/`TLS_KEY` is set, the request comes from a trusted proxy with `X-Forwarded-Proto: https`, or `PUBLIC_API_URL` starts with `https://`. For the trust check set `TRUST_PROXY=Y` (or `1`) and make sure `TRUSTED_PROXIES` covers Traefik/Node (the quick compose profiles default it to the Docker bridge plus loopback).
- **Short-code pairing** (`/pairing`, `POST /api/pairing/redeem`) is legacy compatibility. The supported flow is **Quick Support**: the console builds a per-instance installer with the signed profile and attested instance key embedded, so the agent connects without typing an address or code.

---

## Firewall and ports

### Through the reverse proxy (HTTPS on `:443`)

- Panel HTTP, Web Remote (`/ws/rendezvous`, `/ws/relay`), operator chat, MeshAgent `.ashx` paths → proxy to `:5000`
- RustDesk WSS (optional) → proxy `/ws/id` → `:21118`; native `/ws/relay` → `:21119` only when Web Remote is not needed on that hostname (path collision)
MeshAgent web-cert pin: when Go still has `TLS_CERT` (or you keep signal TLS), set **`MESH_WEB_CERT_FILE`** to the public certificate the agent sees on `:443` (e.g. Let's Encrypt fullchain). BetterDesk accepts the full leaf DER hash and the legacy SPKI hash derived from that same certificate. See [MeshAgent onboarding](../features/MESHAGENT_ONBOARDING.md#behind-an-external-reverse-proxy-nginx--npm--caddy). Do not confuse this with `MESH_AGENT_CERT_FILE` (`.msh` `ServerID`).

### Must reach the host directly (not HTTP reverse proxy)

| Port | Protocol | Service |
|------|----------|---------|
| 21116 | TCP + UDP | Signal (registration, hole punch) |
| 21117 | TCP | Relay data |
| 21121 | TCP | Client API (unless you add a separate API vhost) |

```bash
# Linux (ufw) — minimum for WAN RustDesk clients
sudo ufw allow 21116/tcp
sudo ufw allow 21116/udp
sudo ufw allow 21117/tcp
sudo ufw allow 21121/tcp
# Panel is localhost-only; proxy handles :443
sudo ufw allow 443/tcp
```

> **Cloudflare orange-cloud:** HTTP(S) and WebSocket can pass through; **UDP 21116 cannot**. Use DNS-only (grey cloud) for the ID server hostname or expose signal ports directly.

---

## Migration: already used installer Let's Encrypt

If you enabled Let's Encrypt in `betterdesk.sh` but Caddy should terminate TLS:

1. `sudo betterdesk.sh` → **SSL Configuration (C)** → **Disable SSL** (or **External reverse proxy**).
2. Confirm `.env`: `HTTPS_ENABLED=false`, `TRUST_PROXY=Y`, `HOST=127.0.0.1`.
3. Point Caddy at `http://127.0.0.1:5000`.
4. Open the panel at `https://your-domain/` (via Caddy), not `:5443`.
5. Clear browser HSTS/cache if you still get redirect loops (`chrome://net-internals/#hsts`).

BetterDesk LE files under `/opt/rustdesk/ssl/` are unused in external-proxy mode; Caddy keeps its own certificates.

---

## Troubleshooting

| Symptom | Likely cause | Fix |
|---------|--------------|-----|
| Login redirect loop | `TRUST_PROXY` off or wrong | Set `TRUST_PROXY=Y`; ensure proxy sends `X-Forwarded-Proto: https` |
| Session cookie not set | Same as above | Caddy/Nginx must forward `X-Forwarded-Proto` |
| Web Remote stuck on "requesting connection" | WebSocket not upgraded | Enable WebSockets in proxy; `proxy_buffering off` on `/ws/` |
| Web Remote WS closes with **1000** right after first binary frame (payload starts with `65 01`) | `/ws/rendezvous` (or `/ws/relay`) proxied to Go WSS `:21118`/`:21119` | Route those paths to panel `:5000`; never put `/ws/rendezvous` on the Go signal matcher ([#329](https://github.com/UNITRONIX/BetterDesk/issues/329)) |
| WSS `401` / `403` on `/ws/id` | Routed to panel `:5000` instead of Go | Use exact `/ws/id` → `:21118` before catch-all |
| Client log `HTTP error: 308` on `ws://…/ws/id` | Plain WS hit Caddy HTTPS redirect | Use WebSocket Mode with HTTPS/WSS host; never `ws://` when Caddy forces HTTPS ([#294](https://github.com/UNITRONIX/BetterDesk/issues/294)) |
| WSS upgrade OK but PunchHole `initiator_not_registered` | Proxy IP used as peer key / no RegisterPeer | `TRUST_PROXY=Y` + `TRUSTED_PROXIES`; ensure client completes registration (service on, or logged-in token / TCP RegisterPk) |
| Logged-in connect fails with `initiator_token_rejected` | Client API not hitting Go / stale token / wrong image update path | Point API Server at `:21114`/`:21121`, not panel `:5000`; rebuild local images or pull GHCR correctly; re-login — [DOCKER_TROUBLESHOOTING](../docker/DOCKER_TROUBLESHOOTING.md#problem-logged-in-client-fails-with-initiator_token_rejected) |
| `AlertReceived(UnrecognisedName)` | TLS cert hostname mismatch | Fix cert on proxy for client hostname |
| Double TLS / protocol error | Proxy uses `https://` upstream | Upstream must be `http://127.0.0.1:…` unless Enterprise TLS on Go |
| Panel works but clients timeout | Firewall | Open 21116 UDP/TCP, 21117 TCP |
| MeshAgent `bad web cert hash` | Agent sees proxy LE cert; Go hashes a different certificate | Set `MESH_WEB_CERT_FILE` to the public leaf/fullchain mounted in the Go container; do not disable pin validation as the normal fix |
### Diagnostic commands

```bash
# Panel via proxy
curl -sI https://console.example.com/ | head -5

# Panel locally (should work after reverse-proxy mode)
curl -sI http://127.0.0.1:5000/ | head -5

# Web Remote path ownership — use HTTP/1.1 (HTTP/2 cannot Upgrade → SPA 404 HTML)
curl --http1.1 -i -N \
  -H "Connection: Upgrade" -H "Upgrade: websocket" \
  -H "Sec-WebSocket-Version: 13" \
  -H "Sec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==" \
  http://127.0.0.1:5000/ws/rendezvous
# Expected: HTTP/1.1 401 Unauthorized (panel owns path; no session)

# Console WebSocket upgrade
curl --http1.1 -i -N \
  -H "Connection: Upgrade" -H "Upgrade: websocket" \
  -H "Sec-WebSocket-Version: 13" \
  -H "Sec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==" \
  https://console.example.com/ws/bd-signal

# RustDesk WSS (when configured)
curl --http1.1 -i -N \
  -H "Connection: Upgrade" -H "Upgrade: websocket" \
  -H "Sec-WebSocket-Version: 13" \
  -H "Sec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==" \
  https://desk.example.com/ws/id
# Expected: HTTP/1.1 101 Switching Protocols
```

Run `$RUSTDESK_PATH/reverse-proxy/verify.sh` after using the installer reverse-proxy wizard.

---

## Related documentation

- [Two Separate Panels — Administrator and Customer Helpdesk](HELPDESK_PANELS.md)
- [HTTPS Setup](HTTPS_SETUP.md) — native TLS, Nginx blocks, WSS troubleshooting table
- [Configuration](../wiki/Configuration.md) — full env reference
- [Docker + external proxy](../docker/DOCKER_SUPPORT.md#reverse-proxy-with-wss-rustdesk-clients)
- [OIDC SSO](../wiki/OIDC-SSO.md) — requires `TRUST_PROXY` for correct redirect URLs
