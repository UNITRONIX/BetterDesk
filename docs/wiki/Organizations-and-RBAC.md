# Organizations and RBAC

BetterDesk supports **multi-tenant organizations** with org-scoped devices and users, combined with a **6–7 role server hierarchy** and **28 granular permissions**.

---

## Server roles

| Role | Scope | Summary |
|------|-------|---------|
| **super_admin** | Global | Full access; manages other super admins |
| **admin** | Global | Legacy alias for `super_admin` |
| **server_admin** | Infrastructure | Server config, keys, metrics — read-only user list |
| **global_admin** | All orgs | User/org/device management — no server settings |
| **operator** | Assigned | Connect, edit devices, chat, CDAP commands |
| **viewer** | Assigned | Read-only dashboards |
| **pro** | API only | Client API (21121) — no panel login |

```
super_admin / admin
├── server_admin     (parallel — infrastructure)
├── global_admin     (parallel — cross-org users/devices)
└── operator / viewer / pro
```

`server_admin` and `global_admin` are **parallel** branches with different permission sets — not strict parent/child.

---

## Organization model

Organizations isolate devices and members for MSPs, departments, or customers.

| Concept | Description |
|---------|-------------|
| **Organization** | Named tenant with slug and settings |
| **Org member** | User linked to an org with an org role |
| **Org-scoped device** | Peer assigned to one org — visible only to that org's users |
| **Org JWT** | Login embeds `org_id` in token for data filtering |

### Org roles

Organization roles are **tenant roles only**. They never grant server-level
roles or permissions, even when a role name (`admin`, `operator`) overlaps with
a server role.

| Org role | Device access | Organization management | Can assign |
|----------|---------------|-------------------------|------------|
| **owner** | Full within own org | Edit org, manage users/devices | `admin`, `operator`, `user` (not another owner) |
| **admin** | Full within own org | Edit org, manage users/devices | `operator`, `user` |
| **operator** | Connect/edit own org devices, CDAP, Mesh power, chat, helpdesk | Manage org devices | Cannot assign roles |
| **user** | Read-only devices/CDAP/remote targets, chat, helpdesk read | None | Cannot assign roles |

Organization tokens carry `org_id`, `org_role` and `purpose: org`, with
`role: org_scoped`. The server revalidates the membership and role against
`org_users` on every request, including legacy tokens that were issued before
the separation. Organization principals never inherit `server.*`, `user.*`,
`org.create`, `org.delete`, `cluster.*` or other server-only permissions.

---

## Granular permissions (28)

Permissions replace simple role gates. Examples:

| Category | Permissions |
|----------|-------------|
| Device | `device.view`, `device.connect`, `device.edit`, `device.delete`, `device.ban`, `device.change_id` |
| User | `user.view`, `user.create`, `user.edit`, `user.delete` |
| Server | `server.config`, `server.keys` |
| Organization | `org.create`, `org.edit`, `org.delete`, `org.manage_users`, `org.manage_devices` |
| CDAP | `cdap.view`, `cdap.command`, `cdap.terminal`, `cdap.files` |
| Other | `audit.view`, `chat.access`, `enrollment.manage`, … |

Default mappings per role are built in; overrides live in the `role_permissions` table.

---

## Data scoping

Scoping is **fail-closed**: a non-global principal without an active
organization membership cannot access devices, and an unassigned device is
visible only to global server roles.

| Endpoint / surface | Behavior |
|--------------------|----------|
| `GET /api/peers` | Org principals see only devices assigned to their org(s); no scope returns 403 |
| `GET /api/peers/{id}` | Central `requirePanelRoute` / `peerOrgScopeCheck()` — 403 for foreign or unassigned devices |
| Device routes (`/api/peers`, `/api/cdap`, `/api/mesh`, `/api/bd/mgmt`, `/api/browser-agents`, `/api/betterrdp`) | Every path-addressed device is checked by the central class guard before the handler runs |
| CDAP devices/alerts/status, chat contacts, BD-MGMT connected list | Filtered to the caller's organization scope |
| Remote targets and credentials/certificates/tunnels | Read/write/delete require target ownership or membership in the target's org; non-global callers cannot move a target to another org |
| Device groups, folders, user peer grants | Membership edits require access to every listed device |
| `POST /api/org/{id}/devices` | Org principals may update only devices already owned by their own org; claiming an unassigned or foreign device requires a global administrator |
| `GET /api/orgs` | Non-admins see only orgs they belong to |
| Org user list | Regular users see themselves; org admins see all members |
| Server routes (`/api/users`, `/api/keys`, `/api/settings`, `/api/system`, panel administration) | Rejected for organization principals before the handler runs |

---

## Panel usage

1. **Organizations** — create org, invite members, assign org role
2. **Devices** — assign device to org (edit device → organization)
3. **Users** — server role + optional org membership

Global admins manage all orgs; org admins manage within their org only.

---

## Security protections

- Cannot demote the last super admin
- Cannot assign roles above your authority (`CanAssignRole()`)
- Org users cannot modify users at or above their org level
- Organization roles are evaluated only through the org-role matrix; an org
  admin can never act as a server super admin, including through `/api/org/login`
  and legacy tokens
- Organization principals are restricted to an allowlist of organization and
  device paths; server-wide endpoints return 403
- Device endpoints, remote targets, groups/folders and list responses enforce the
  same organization scope; conflicts never transfer a device silently
- The Node console signs panel-originated Go API calls with the operator's own
  identity (`X-BetterDesk-Panel`) instead of the shared console administrator
  key; organization statements are always treated as org-scoped, and a missing
  bridge secret fails closed for non-super-admin users
- `GET /api/keys/api?show=true` and the server-info aliases require the
  `server.keys` permission and send `Cache-Control: no-store`
- The `.api_key` / `console-bridge` key rotates automatically once on upgrade
  when it is file-managed; see [[Security#Credential rotation|Security]] for
  environment-managed and cluster deployments

---

## See also

- [[User Management|User-Management]] — TOTP, Pro users, sessions
- [[API Reference|API-Reference]] — org-scoped API
- [RBAC Phase 52 doc](https://github.com/UNITRONIX/BetterDesk/blob/main/docs/features/RBAC_PHASE52.md)
