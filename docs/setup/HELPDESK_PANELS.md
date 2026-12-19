# Two Separate Panels — Administrator and Customer Helpdesk

BetterDesk Next 4.0 separates the operator console from the public customer helpdesk
panel. They run as different applications, on different ports, with different session
stores and cookies, and are never exposed through the same hostname.

See also: [`docs/CONNECTION_PORTS.md`](../CONNECTION_PORTS.md) (port contract),
[`HTTPS_SETUP.md`](HTTPS_SETUP.md) and [`REVERSE_PROXY.md`](REVERSE_PROXY.md).

---

## 1. Administrator panel — port `5443`, local network only

* Served by the Node console (`betterdesk-console`) on `HTTPS_PORT` (default **5443**).
* TLS is **enabled by default** and uses an **auto-generated self-signed certificate**
  when `SSL_CERT_PATH` / `SSL_KEY_PATH` are empty.
* A custom certificate still takes precedence: set both `SSL_CERT_PATH` and
  `SSL_KEY_PATH` (and optionally `SSL_CA_PATH`) in the console `.env`.
* The panel is **LAN-only**: requests from public addresses are rejected with `403`
  before session, JSON or API handlers run. This check uses the socket peer address,
  not only `X-Forwarded-*` headers.

Relevant console variables:

| Variable | Default | Meaning |
|----------|---------|---------|
| `HTTPS_ENABLED` | `true` on native installs, `false` in Docker/test | Enables HTTPS for the admin panel |
| `HTTPS_PORT` | `5443` | Admin panel HTTPS listener |
| `SSL_CERT_PATH`, `SSL_KEY_PATH`, `SSL_CA_PATH` | empty | Custom certificate; empty paths mean auto self-signed |
| `ADMIN_TLS_AUTO_SELF_SIGNED` | `true` | Generate a self-signed certificate when custom paths are empty |
| `ADMIN_TLS_DIR` | `<DATA_DIR>/tls` | Where `admin-panel.crt` and `admin-panel.key` (mode `0600`) are stored |
| `ADMIN_PANEL_HOSTNAME` | — | Extra DNS name included in the self-signed certificate SANs |
| `ADMIN_PANEL_LOCAL_ONLY` | `true` | Reject public addresses on the admin panel |

**Never publish the administrator panel externally.** Do not create a public reverse
proxy host for `:5443` or `:5000`, and keep both ports closed on the WAN firewall.
Update the self-signed certificate SANs by setting `ADMIN_PANEL_HOSTNAME` to the LAN
name (for example `console.lan`) before first start, or set a custom certificate.

To rotate the self-signed certificate, delete `ADMIN_TLS_DIR/admin-panel.crt` and
`admin-panel.key` and restart the console. Only the certificate path and SHA-256
fingerprint are logged; the private key never leaves the server.

---

## 2. Customer helpdesk panel — dedicated port per company

The public customer panel is a separate Go application (`clientpanel` package inside
`betterdesk-server`). It has its own listener(s), its own templates and assets, its own
cookies (`bd_helpdesk_sid` / `bd_helpdesk_csrf`) and its own database session table
(`helpdesk_client_sessions`). It does not share routes, sessions or views with the
administrator console, and unregistered paths — including every admin console/API
path — return `404`.

Only accounts with the `helpdesk` role can sign in. Role membership is re-checked on
every request; a demoted or deleted account loses its session immediately. Login
errors return the same generic response for unknown users, wrong passwords and
non-helpdesk accounts so accounts cannot be enumerated.

Go server variables:

| Variable | Default | Meaning |
|----------|---------|---------|
| `HELPDESK_CLIENT_ENABLED` | `true` | Start customer panel listeners |
| `HELPDESK_CLIENT_HOST` | `127.0.0.1` | Bind address for customer panels (use loopback behind a proxy) |
| `HELPDESK_CLIENT_PORT` | `5444` | Primary listener port |
| `HELPDESK_CLIENT_COMPANY` | `default` | Company served on the primary port |
| `HELPDESK_CLIENT_TENANTS` | empty | Additional per-company listeners, e.g. `acme:5444,globex:5445` |

A session is bound to the company of the listener that created it: a cookie issued on
the `acme` listener is rejected on every other company listener.

The panel speaks HTTP and is intended to sit behind a TLS-terminating reverse proxy on
its own domain. Do not expose `:5444` directly to the internet without TLS. When the
proxy runs on the same host, set in the **Go server** environment:

```env
TRUST_PROXY=Y
TRUSTED_PROXIES=127.0.0.1/32,::1/128
```

so rate limiting and audit records see the real client IP. Never list the proxy's WAN
address in `TRUSTED_PROXIES`.

---

## 3. Separate domain for the customer panel

Use a dedicated hostname per public customer panel, for example `helpdesk.example.com`,
with its own TLS certificate. Never mount the customer panel under a path of the admin
console domain (`console.example.com/helpdesk` is not supported).

### Caddy

```caddyfile
helpdesk.example.com {
    reverse_proxy 127.0.0.1:5444
}
```

### Nginx

```nginx
server {
    listen 443 ssl;
    server_name helpdesk.example.com;
    # ssl_certificate / ssl_certificate_key for this hostname

    client_max_body_size 16m;

    location / {
        proxy_pass http://127.0.0.1:5444;
        proxy_http_version 1.1;
        proxy_set_header Host $host;
        proxy_set_header X-Real-IP $remote_addr;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto https;
    }
}
```

Multiple companies can share the default `:5444` listener (sessions are still separated
by company) or use one port and/or hostname per company via `HELPDESK_CLIENT_TENANTS`,
for example `acme:5444,globex:5445` with `helpdesk.acme.example` and
`helpdesk.globex.example` proxy hostnames.

---

## 4. Company groups and automatic client registration

A **company group** is the tenant group for one company. Every company gets one
unique client download link; there is no per-company binary build. The same
installer package is served to every company and the token in the link assigns
the device to the right group **server-side** during enrollment. The client
never chooses its company or group.

* The download token is generated with 256 bits of randomness and shown only in
  the create/rotate response. It is stored as a SHA-256 hash and never returned
  by list/update calls, logs or audit entries.
* Rotating the link invalidates the previous token immediately. Revoking clears
  the token until a new one is rotated.
* A company group can bind an organization (`organization_id`), a seat limit
  (`seat_limit`, `0` = unlimited) and a public slug. Existing organizations are
  migrated automatically (`next_company_groups_v1`): each organization receives
  a linked company group, its existing `org_devices` become group members, and
  an existing device group with `team_id = organization.id` is reused. Migrated
  organizations start with no active download token; rotate one when ready to
  publish their link.
* Devices enrolled with a valid company token consume a seat. When the seat
  limit is reached, further devices enter the existing pending enrollment queue
  (`status: "pending"`). An operator approves the overage with the existing
  `POST /api/enrollment/approve/{id}` endpoint; the approval attaches the device
  to the company group and records the overage in the audit log.
* An invalid, revoked or wrong-company token is rejected with a generic `403`
  (`company_token_rejected`) and never falls back to open enrollment. A device
  that already belongs to another company cannot be moved by opening a foreign
  link.
* Company group membership is a device group with `source_type = "company"`.
  It grants no panel account or administrator permissions.

Go server variables:

| Variable | Default | Meaning |
|----------|---------|---------|
| `HELPDESK_CLIENT_PUBLIC_URL` | empty | Public base URL used to build full download links (for example `https://helpdesk.example.com`) |
| `HELPDESK_CLIENT_DOWNLOAD_DIR` | empty | Directory with the generic installer files offered on the download page |
| `HELPDESK_CLIENT_API_URL` | empty | Public Go API URL embedded in the `betterdesk://enroll` deep link |

Public download page (served by the customer-panel listener, no login):

* `GET /company/<slug>/download/<token>` — company download page with the
  installer list and a **Register this device** button that opens
  `betterdesk://enroll?company_token=<token>[&server=<api>]`.
* `GET /company/<slug>/download/<token>/file/<name>` — downloads a regular file
  from `HELPDESK_CLIENT_DOWNLOAD_DIR`. Path traversal, hidden files and
  non-regular files are rejected with `404`.
* Invalid, revoked and wrong-slug links all return the same generic `404`.

Administrator API (also proxied by the Node console):

| Method | Path | Permission | Meaning |
|--------|------|------------|---------|
| `GET` | `/api/panel/company-groups` | `device.view` | List company groups |
| `POST` | `/api/panel/company-groups` | `device.edit` | Create group; returns the plaintext download token once |
| `PUT` | `/api/panel/company-groups/{guid}` | `device.edit` | Update name, slug, note, seat limit or organization |
| `DELETE` | `/api/panel/company-groups/{guid}` | `device.edit` | Delete group and its device membership |
| `POST` | `/api/panel/company-groups/{guid}/rotate-token` | `device.edit` | Replace the download token |
| `POST` | `/api/panel/company-groups/{guid}/revoke-token` | `device.edit` | Disable the download link |

Enrollment accepts the token from the JSON request field `company_token` or the
`X-BD-Company-Token` header on the existing `POST /api/devices/register`
endpoint (no new public API route or port is added). Audit actions:
`company_group_created`, `company_group_updated`, `company_group_deleted`,
`company_group_token_rotated`, `company_group_token_revoked`,
`company_device_assigned`, `company_device_unassigned`, plus the existing
enrollment actions carrying `company_group_guid`/`company_group_slug`.

---

## 5. Hybrid client builds and the token epoch

Installer packages are assembled by the Go server from base binaries imported
once per upstream client release (`UNITRONIX/BetterDesk-Client` `v*` tags,
verified against the signed appcast feed and the desktop manifest). The admin
console page `/client-builds` (section *Devices*) drives the whole flow: sync
a base release, build per-target installers (Windows MSI/ZIP, Linux
deb/rpm/arch/portable, macOS Intel/Apple Silicon), publish a version and watch
the build toolchain status. Published updates are served to clients from this
server on the frozen `GET /api/software` surface, signed with the instance
update key.

Each package embeds the server-signed connection config (`incoming_only` by
default); the install helper relocates it into DPAPI (Windows), libsecret
(Linux) or the keychain (macOS) and deletes the plaintext copy. The read
contract for the client repository is documented in
`docs/features/betterdesk-client-config-store.md`; the full build contract is
in `docs/features/hybrid-client-builds.md`.

A leaked client token is revoked server-wide with the token epoch: banning a
peer or pressing *Refresh client tokens* bumps the epoch, every system-issued
device token stamped with an older epoch dies at its next admission check, and
enrolled clients re-enroll through the company download link. Operator-issued
tokens are unaffected.

---

## 6. Company account self-service

Account seats and device seats are separate pools: `account_seat_limit` limits active
company helpdesk memberships, while `seat_limit` continues to limit devices. Zero
means unlimited in either pool. Operators set account limits on company groups and
manage accounts in the **Company accounts** section of `/users` in either console.
`GET /api/panel/helpdesk-accounts` supplies the company directory; add `company_guid`
to list accounts. POST creates an account, PUT updates its identity/company/manager
membership, and POST `/{id}/reset-password` or `/{id}/disable` resets or disables it.
These routes require the corresponding `user.*` permissions and a console account.
The Node console requires `PANEL_TRUST_SECRET` shared with Go for these calls and for
account seat-limit changes; it signs the real operator identity and refuses to fall
back to the shared administrator API key.

Only an operator can appoint a company manager. A manager can use `/company/accounts`
on the customer panel to list, create, edit identity details, reset and disable accounts belonging to that
listener's company. Ordinary helpdesk accounts cannot access this directory. Managers
cannot assign roles, move accounts between companies, approve overages or disable
their own account. Foreign and missing account identifiers return the same 404.

Provisioning and seat reservation are one transaction. Exhausted seats return
`409` with `code: seat_limit_exceeded`, with no orphan account. Only an administrator
may explicitly send `allow_over_limit: true`; this requires an available audit logger
and records `helpdesk_account_over_seat_limit`, the actor, company, count and limit.
Passwords and hashes are never returned or included in audit details.

New customer-managed accounts require a password change before using protected
helpdesk routes. `/account/password` accepts the current and new password; changing
it clears the requirement and revokes all sessions, including the current session.
Disabling membership also revokes sessions but preserves tickets. Login and every
subsequent request verify the account's current helpdesk role, local provider and
company membership; a company cannot be selected in a request body.

## 7. Preferred help time and customer attachments

Ticket creation accepts optional `preferred_from` and `preferred_to` RFC3339 timestamps.
Supply both, with the end after the start; windows must be within 30 days in the past
and one year in the future. The customer panel converts local date/time inputs to UTC.
Ticket and public comment records retain immutable company scope for future chat.

Upload one file per `POST /api/helpdesk/tickets/{id}/attachments` request, using the
multipart field `files` and `X-CSRF-Token`. The browser sends multiple selections
sequentially; failed uploads can be retried without creating another ticket. List
files through `GET /api/helpdesk/tickets/{id}/attachments` and download through
`GET /api/helpdesk/attachments/{public_id}`. Files use random UUIDs, not sequential
attachment IDs. Only the ticket owner in the same company can list or download them;
foreign and nonexistent attachments return the same 404. Stored paths are never exposed.

Types are checked from content and extension: PNG, JPEG, WebP, PDF, plain text, CSV
and ZIP. SVG, executables and mismatches are rejected. Downloads force an attachment
content disposition and `nosniff`. The server independently enforces all limits and
uses a confined filesystem root, private directories and files (0700/0600 on Unix).

## 8. Operator ticket workflow

The operator consoles (port `5443` and the Node admin panel) share one Go-owned
workflow. Everything below is enforced server-side on every direct API call;
console buttons only reflect the returned capabilities.

- **Takeover and lead.** `POST /api/panel/tickets/{id}/start` makes the calling
  operator the lead, moves the ticket to `in_progress` and starts the work-time
  counter. The mutation is atomic and row-locked: exactly one concurrent
  takeover wins, the others receive `409 Ticket workflow conflict`. A lead
  cannot be changed by reassignment; only the lead (or an administrator moving
  the ticket back to `open`) ends the lead's ownership.
- **Helpers.** `POST /api/panel/tickets/{id}/helpers` adds or removes helpers
  (`{"username": "…", "remove": true}`). Only the current lead or an
  administrator may change the roster, and only while the ticket is
  `open`/`in_progress`. Changing `assigned_to` through `PATCH` converts the
  assignee into a helper without touching the lead. `GET /api/panel/tickets/operators`
  lists accounts that may be assigned: panel accounts holding helpdesk write
  access (Administrator, or `User` accounts with the *tickets* section at
  level 2). Helpdesk-role and Pro accounts never appear and are rejected on all
  ticket routes.
- **Work time.** Handling time accumulates across start/pause intervals and is
  persisted with the ticket, so counters survive restarts. Detail responses
  carry `time = {elapsed_ms, server_now}`; clients extrapolate the live
  interval against `server_now` instead of trusting wall clocks.
- **Verification.** `PATCH` accepts `verification`
  (`unverified`/`confirmed`/`not_reproduced`) independent of the ticket status
  and records who verified it and when.
- **Status.** `open → in_progress → resolved → closed` remains the model; only
  the lead or an administrator changes status, and closing the thread stops
  comments for everyone through the same workflow store the customer panel
  uses (a customer comment on a `resolved`/`closed` ticket is a `409`).
- **History.** Every field change is appended to an immutable `ticket_history`
  audit table and returned in the detail response as `history`.
- **Permissions.** Read-only operators (`helpdesk.read`, tickets section level 1
  or a viewer-role session) can list, read and download, never mutate.
  Org-bound accounts and Pro/helpdesk principals are blocked from the whole
  operator ticket surface, including direct API calls.

Operator attachment download: `GET /api/panel/ticket-attachments/{public_id}/download`.
The file path is reconstructed from the company slug, ticket id and the random
UUID with a whitelisted extension — the legacy stored path is never trusted —
inside a confined root, and the bytes must hash to the recorded SHA-256
checksum before the body is served. Every failure returns the same `404`;
responses force `attachment` disposition and `nosniff`.

## 9. Firewall and verification

| Variable | Default | Meaning |
|----------|---------|---------|
| `HELPDESK_ATTACHMENT_DIR` | `helpdesk-attachments` beside `KEY_FILE` | Customer attachment storage |
| `HELPDESK_ATTACHMENT_MAX_BYTES` | `10485760` | Bytes per file |
| `HELPDESK_ATTACHMENT_MAX_TOTAL_BYTES` | `26214400` | Total bytes per ticket |
| `HELPDESK_ATTACHMENT_MAX_COUNT` | `10` | Files per ticket |
| `HELPDESK_ACCOUNT_DEFAULT_SEATS` | `0` | Account seats for newly created company groups |

## 8. Firewall and verification

* Admin panel: `5000` and `5443` stay on loopback/LAN; never open them on the WAN.
* Customer panel: expose only the proxy on `443` for the dedicated helpdesk hostname;
  keep `5444` on loopback.
* If a customer panel is intentionally reachable directly on its own port, publish it
  only with TLS and rate limits already enforced by the panel middleware.

Checks:

```bash
curl -fsS http://127.0.0.1:5444/healthz
curl -sI https://helpdesk.example.com/login | head -5
sudo bash scripts/check-connection-ports.sh b
```

Expected isolation behavior:

* `GET /login` on the customer hostname renders the helpdesk client view with
  `bd_helpdesk_*` cookies only.
* `GET /api/panel/*`, `/api/users`, `/api/config`, `/api/tickets` and `/ws/rendezvous`
  on the customer hostname return `404`.
* A `helpdesk` account cannot sign in to the administrator panel (`401`), and an
  administrator cookie (`betterdesk.sid` / `bd.sid` / `bd_console_session`) does not
  authenticate the customer panel.
