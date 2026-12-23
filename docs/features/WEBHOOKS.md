# Webhooks v1 — outbound event push

Webhooks let a BetterDesk server push signed HTTP POST events to external
systems (n8n, GLPI ticket mirroring, chat ops, dashboards) whenever something
happens on the bus: device state changes, sessions, registrations, ticket
workflow and organization updates.

Everything is panel-class API surface (no client-facing route changes) and is
owned by the Go server. The management UI lives in **Settings → Webhooks**.

---

## 1. API routes

All routes require the `server.config` permission (operator/admin class) and
are company-scoped for organization accounts; cross-scope reads answer `404`.

| Route | Purpose |
|---|---|
| `GET /api/panel/webhooks` | List endpoints + delivery counters (secrets never leave the create/rotate responses) |
| `POST /api/panel/webhooks` | Create endpoint; response carries the `whsec_…` signing secret **once** |
| `PUT /api/panel/webhooks/{id}` | Update name / URL / events / enabled |
| `DELETE /api/panel/webhooks/{id}` | Delete endpoint and its delivery history |
| `POST /api/panel/webhooks/{id}/rotate` | Issue a new secret (old secret stops verifying immediately) |
| `POST /api/panel/webhooks/{id}/test` | Deliver a signed `webhook.test` ping right now |
| `GET /api/panel/webhooks/deliveries` | Recent delivery log (`endpoint_id`, `limit` up to 200) |

Related: `GET /api/panel/tickets/activity` exposes the aggregated ticket feed
(workflow changes + public comments) that the same event catalog covers.

## 2. Event catalog (v1)

`device.online`, `device.offline`, `session.started`, `session.closed`,
`registration.pending`, `registration.approved`, `ticket.created`,
`ticket.assigned`, `ticket.status_changed`, `ticket.commented`,
`organization.updated`.

Each endpoint subscribes to a subset; one bus event queues exactly one
delivery per subscribed endpoint (no double-emit, and rejected/conflicting
mutations emit nothing).

### Delivery scoping

An endpoint bound to a company receives **only events tagged with that
company** (`company_guid` on the event payload — ticket and organization
events carry it); platform endpoints (no company binding) receive everything,
including untagged events (device/session traffic). A company-scoped endpoint
never receives another company's events, and untagged events never reach
company endpoints.

## 3. Delivery payload

Fixed envelope, JSON body:

```json
{
  "id": "evt_3f9c…",
  "event": "ticket.created",
  "occurredAt": "2026-12-23T12:00:00Z",
  "data": { "ticket_id": "17", "company_guid": "…", "title": "…", "status": "open", "priority": "low", "created_by": "cust" }
}
```

`data` is the bus event payload as published (string-keyed object); its shape
depends on the event type.

## 4. Signing

Header: `X-BetterDesk-Signature: t=<unix-seconds>,v1=<hex>`

- Signing string: `"<unix-seconds>.<raw JSON body>"` (the exact bytes posted).
- `v1` = lowercase hex **HMAC-SHA256(secret, signing string)**.
- Secret format: `whsec_` + 48 hex chars, shown once at create/rotate.
- Verify with a timestamp tolerance (5 minutes recommended) to bound replay.

### n8n (Function/Execute node, JS)

```js
const crypto = require('crypto');
const header = $json.headers['x-betterdesk-signature'] || '';
const [tPart, vPart] = header.split(',').map(p => p.split('=')[1] || '');
const ts = Number(tPart);
if (!ts || Math.abs(Date.now() / 1000 - ts) > 300) throw new Error('stale webhook timestamp');
const mac = crypto.createHmac('sha256', 'whsec_YOUR_SECRET')
  .update(`${tPart}.${$json.rawBody}`).digest('hex');
if (mac !== vPart) throw new Error('bad signature');
return $json.body; // verified payload
```

### GLPI / PHP

```php
$secret = 'whsec_YOUR_SECRET';
$header = $_SERVER['HTTP_X_BETTERDESK_SIGNATURE'] ?? '';
[$t, $v] = array_map(fn($p) => explode('=', $p, 2)[1] ?? '', explode(',', $header));
$body = file_get_contents('php://input');
if (!$t || abs(time() - (int)$t) > 300) { http_response_code(401); exit; }
$want = hash_hmac('sha256', $t . '.' . $body, $secret);
if (!hash_equals($want, $v)) { http_response_code(401); exit; }
$event = json_decode($body, true);
// …handle $event['event'] / $event['data']…
http_response_code(200);
```

Any consumer that answers **2xx** counts the delivery as delivered.

## 5. Retry, backoff, auto-disable

| Attempt | Delay before retry |
|---|---|
| 1 → 2 | 1 minute |
| 2 → 3 | 5 minutes |
| 3 → 4 | 15 minutes |
| 4 → 5 | 1 hour |
| 5 → 6 | 6 hours |

- 6 total attempts; a delivery that exhausts them is marked `exhausted`.
- 20 consecutive failed attempts disable the endpoint
  (`auto_disabled_failures`); re-enabling it in the UI resets the counter.
- A successful delivery resets the consecutive-failure counter.
- Worker cadence: 5 s poll, batch 25, per-request timeout 15 s.
- Retention: every worker pass sweeps `webhook_deliveries`, keeping the newest
  **500 rows per endpoint** (default cap, `webhooks.DefaultRetainDeliveries`);
  older rows are deleted.

## 6. SSRF posture

By default targets must be **public HTTPS URLs** (no credentials, no bare
hostnames). Loopback, private, link-local, CGNAT and other reserved ranges are
refused at create/update time *and* revalidated per delivery attempt. Each
attempt pins the validated IP addresses at dial time (closing the DNS-rebinding
window), and every redirect hop is re-validated before the signed request is
sent to it — a refused hop aborts the delivery.

To deliver to a LAN or loopback sink (testing, on-prem GLPI), set
`webhooks_allow_private_targets = true` in the settings registry (Advanced
tab). Plain `http` is then permitted for those private targets only.

## 7. Configuration key

| Key | Type | Default | Notes |
|---|---|---|---|
| `webhooks_allow_private_targets` | bool | off | See §6; tracked in `docs/important/settings-catalog.md` |

## 8. Code map

- `betterdesk-server/webhooks/` — payload/signing (`webhooks.go`), target
  validation (`target.go`), delivery worker (`worker.go`), bus bridge
  (`bridge.go`).
- `betterdesk-server/db/webhooks_sqlite.go` / `webhooks_postgres.go` — store.
- `betterdesk-server/api/webhooks_handlers.go` — panel routes.
- Console UI: Settings → Webhooks tab (`web/templates/pages/settings.html`,
  `web/assets/js/settings.js` `bindWebhooks`).
- Contract in English: this file; tests pin the signing vectors, SSRF refusal,
  backoff schedule, auto-disable and the no-emit-on-conflict rule.