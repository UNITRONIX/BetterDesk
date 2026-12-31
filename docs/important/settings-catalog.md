# Settings catalog

This catalog is the human-readable view of the settings registry in
`betterdesk-server/config/registry.go`. `go test ./config` fails when an
entry here and a registry entry disagree, so editing one without the other is
not possible to merge silently.

## Storage layers

- **server_config / server_settings** — key-value tables in the main database
  (SQLite or PostgreSQL). Writable through `PUT /api/settings/{key}` and, for
  compatibility, `PUT /api/config/{key}`. Sensitive values are masked on read
  (`GET /api/config/{key}` and the registry listing); sending the mask back on
  write keeps the stored value.
- **settings** — the Node console's own table in the same database. The Go
  server reports metadata only; values are managed by the Node panel.
- **env** — read from the process environment in `LoadEnv` at startup and on
  SIGHUP. The `.env` file stays the operational source for these keys and is
  never migrated into the database.

## Precedence

- Environment values win over CLI flags for keys that exist in both
  (`LoadEnv` runs after flag parsing).
- `ENROLLMENT_MODE` from the environment is applied only when
  `ENROLLMENT_MODE_ENV_OVERRIDE` is set; otherwise the database value wins.
- Client session keys (`CLIENT_SESSION_*`) are fallbacks: the `client_session_*`
  database keys take precedence.
- Connection policy: `PUT /api/connection/config` applies immediately and
  persists `connection_strategy`; writing that key through the generic
  settings route requires a restart.

## Database-backed keys

| Key | Kind | Sensitive | Restart | Description |
| --- | --- | --- | --- | --- |
| `api_key` | string | yes | yes | Legacy server API key used by panel integrations; generated on first start when empty. |
| `availability_history_enabled` | bool | no | no | Persist peer availability status transitions for the availability history view. |
| `availability_history_retention_days` | int | no | no | Retention window in days for the peer availability history. |
| `backup_before_update` | bool | no | no | Create a database backup before applying an update. |
| `backup_retention_days` | int | no | no | Number of days to keep database backups. |
| `backup_schedule_cron` | string | no | no | Backup schedule as a five-field cron expression. |
| `backup_schedule_enabled` | bool | no | no | Enable the scheduled backup policy saved by the updates and backup wizard. |
| `branding_accent_color` | string | no | no | Client branding: accent colour. |
| `branding_colors` | json | no | no | Client branding: colour overrides as a JSON object. |
| `branding_company_name` | string | no | no | Client branding: company name shown in BetterDesk clients. |
| `branding_email` | string | no | no | Client branding: support email address. |
| `branding_logo` | string | no | no | Client branding: logo as a base64 data URL. |
| `branding_phone` | string | no | no | Client branding: support phone number. |
| `branding_revision` | int | no | no | Client branding revision counter maintained by the server. |
| `branding_support_contact` | string | no | no | Client branding: free-form support contact line. |
| `branding_website` | string | no | no | Client branding: website URL. |
| `browser_agent_vapid_private` | string | yes | no | VAPID private key for Web Push; generated internally on first start; never readable or writable through the API. |
| `cdap_enabled` | string | no | no | CDAP gateway enable flag ('Y' or 'N'); read when the gateway starts. |
| `client_session_expiry_days` | int | no | no | RustDesk client session lifetime in days. |
| `client_session_max_days` | int | no | no | Maximum sliding lifetime of a client session in days. |
| `client_session_sliding` | bool | no | no | Extend client sessions on activity. |
| `connection_strategy` | json | no | yes | Persisted P2P/relay connection policy (mode, p2p_fallback_ms, NAT and outbound flags). Use PUT /api/connection/config to apply without a restart. |
| `console.branding` | json | no | no | Go console branding: colours, micro-texts and logo (base64 omitted from listings). |
| `enrollment_mode` | enum | no | yes | Device enrollment mode: open, managed or locked. The installer and panel write this key. |
| `enrollment_rich_approve` | bool | no | no | Show the full approval form (name, folder, groups, tags) when approving enrollment or LAN registration requests. |
| `enrollment_tag_picker` | bool | no | no | Let approvers pick tags from existing device tags instead of typing them. |
| `jwt_secret` | string | yes | yes | JWT signing secret; generated and stored on first start when empty. Rotating it signs every operator out. |
| `ldap.base_dn` | string | no | no | User search base DN. |
| `ldap.bind_dn` | string | no | no | Service account bind DN (bind+search mode). |
| `ldap.bind_password` | string | yes | no | Service account password. |
| `ldap.conn_timeout_sec` | int | no | no | LDAP connection timeout in seconds. |
| `ldap.default_role` | string | no | no | Role assigned to new LDAP users. |
| `ldap.direct_bind` | bool | no | no | Authenticate by binding as the user instead of bind+search. |
| `ldap.direct_bind_dn` | string | no | no | DN template for direct bind; {{username}} is substituted. |
| `ldap.enabled` | bool | no | no | Enable LDAP/Active Directory authentication. |
| `ldap.group_attr_name` | string | no | no | Attribute holding the group name. |
| `ldap.group_base_dn` | string | no | no | Group search base DN. |
| `ldap.group_filter` | string | no | no | Group membership filter; {{dn}} is substituted. |
| `ldap.group_role_map` | json | no | no | JSON map from LDAP groups to BetterDesk roles. |
| `ldap.host` | string | no | no | LDAP server host. |
| `ldap.port` | int | no | no | LDAP server port (389 plain, 636 LDAPS). |
| `ldap.skip_tls_verify` | bool | no | no | Skip LDAP server certificate verification (lab use only). |
| `ldap.start_tls` | bool | no | no | Upgrade the plain connection with StartTLS. |
| `ldap.use_tls` | bool | no | no | Connect over LDAPS. |
| `ldap.user_attr_email` | string | no | no | Attribute holding the email address. |
| `ldap.user_attr_id` | string | no | no | Attribute holding the username. |
| `ldap.user_attr_name` | string | no | no | Attribute holding the display name. |
| `ldap.user_filter` | string | no | no | User search filter; {{username}} is substituted. |
| `mail.smtp` | json | yes | no | SMTP delivery configuration for console email (host, port, credentials, TLS). |
| `mesh_groups` | json | no | no | MeshCentral compatibility layer: additional device groups as JSON. |
| `oidc.allow_signup` | bool | no | no | Create BetterDesk accounts on first SSO login. |
| `oidc.allowed_private_cidrs` | string | no | no | Comma-separated private CIDRs allowed to reach the IdP. |
| `oidc.authorization_url` | string | no | no | Explicit authorization endpoint (when discovery is off). |
| `oidc.auto_discovery` | bool | no | no | Discover endpoints from the issuer metadata. |
| `oidc.claim_email` | string | no | no | Claim mapped to the user email. |
| `oidc.claim_groups` | string | no | no | Claim mapped to group membership. |
| `oidc.claim_name` | string | no | no | Claim mapped to the display name. |
| `oidc.claim_username` | string | no | no | Claim mapped to the BetterDesk username. |
| `oidc.client_id` | string | no | no | OIDC client identifier. |
| `oidc.client_secret` | string | yes | no | OIDC client secret. |
| `oidc.default_role` | string | no | no | Role assigned to new SSO users. |
| `oidc.display_name` | string | no | no | Label shown on the SSO button. |
| `oidc.enabled` | bool | no | no | Enable OpenID Connect single sign-on. |
| `oidc.group_role_map` | json | no | no | JSON map from IdP groups to BetterDesk roles. |
| `oidc.issuer_url` | string | no | no | IdP issuer URL. |
| `oidc.panel_url` | string | no | no | Panel URL used to build the OIDC redirect. |
| `oidc.prefer_sso` | bool | no | no | Show SSO first on the login page. |
| `oidc.redirect_url` | string | no | no | Redirect URL registered with the IdP. |
| `oidc.scopes` | string | no | no | Space-separated OIDC scopes. |
| `oidc.token_url` | string | no | no | Explicit token endpoint (when discovery is off). |
| `oidc.use_pkce` | bool | no | no | Use PKCE for the authorization-code flow. |
| `oidc.userinfo_url` | string | no | no | Explicit userinfo endpoint (when discovery is off). |
| `panel.security` | json | no | no | Console security policy (for example require_totp_admins). |
| `telemetry_x25519_private` | string | yes | yes | X25519 private key for encrypted device telemetry; generated on first start. |
| `timesync_config` | json | no | yes | NTP time-sync policy persisted by the timesync service (servers, interval, skew limits). |
| `timesync_last_status` | json | no | no | Last NTP sync result written by the timesync service. |
| `update_channel` | enum | no | no | Update channel followed by the panel updater: stable (main) or development (dev). Overrides UPDATE_GITHUB_BRANCH when set. |
| `webhooks_allow_private_targets` | bool | no | no | Allow outbound webhook targets to resolve to loopback/private/link-local addresses (plain http included). Default off: webhook sinks must be public HTTPS endpoints. |

## Dynamic key families

Operational state stored under per-device prefixes. These keys are listed for
completeness, are read-only for the settings API, and are managed by the
feature that owns them.

| Key | Kind | Description |
| --- | --- | --- |
| `cdap_manifest_*` | json | Per-device CDAP manifest assigned at registration. |
| `device_display_name_*` | string | Per-device display name override. |
| `device_sync_mode_*` | string | Per-device branding sync mode. |
| `mesh_coreinfo_*` | json | MeshCentral core info snapshot per peer. |
| `mesh_group_id_*` | string | MeshCentral group id per peer. |
| `mesh_last_msg_*` | string | Last MeshCentral protocol message per peer. |
| `mesh_node_id_*` | string | MeshCentral node id per peer. |
| `pairing_code_*` | json | Pairing-code record keyed by code hash. |
| `pending_device_*` | string | Enrollment queue entry for a device waiting for approval. |
| `rejected_device_*` | string | Rejected enrollment marker for a device. |
| `telemetry_seq_*` | string | Last accepted telemetry sequence number per device. |

## Node console settings

Stored in the Node console `settings` table. Moving SMTP delivery to
`mail.smtp` is part of the configuration centralization plan; until then the
Node panel owns this value.

| Key | Kind | Sensitive | Description |
| --- | --- | --- | --- |
| `backup_retention_count` | int | no | Node console scheduled-backup retention count. |
| `device_scope_default` | string | no | Node console default device scope for new users. |
| `scheduled_backup_smb` | json | yes | Node console SMB backup target, including share credentials. |
| `smtp_config` | json | yes | Node console SMTP settings; delivery moves to server_settings.mail.smtp in the centralization plan. |

## Environment inventory

Documentation and status only. Values are never written to the database from
these keys.

| Key | Kind | Sensitive | Default | Description |
| --- | --- | --- | --- | --- |
| `HELPDESK_ATTACHMENT_DIR` | string | no | — | Customer attachment directory; defaults to `helpdesk-attachments` beside `KEY_FILE`. |
| `HELPDESK_ATTACHMENT_MAX_BYTES` | int | no | `10485760` | Maximum bytes per customer attachment. |
| `HELPDESK_ATTACHMENT_MAX_TOTAL_BYTES` | int | no | `26214400` | Maximum attachment bytes per ticket. |
| `HELPDESK_ATTACHMENT_MAX_COUNT` | int | no | `10` | Maximum attachments per ticket. |
| `HELPDESK_ACCOUNT_DEFAULT_SEATS` | int | no | `0` | Default account seats for new company groups; 0 means unlimited. |
| `ADMIN_PASSWORD` | string | yes | — | Password for the TCP admin interface. |
| `ADMIN_PORT` | int | no | `0` | TCP admin interface port (0 = disabled). |
| `ALLOW_LEGACY_OUTBOUND` | bool | no | `false` | Allow legacy outbound punch-hole for unauthenticated initiators. |
| `ALLOW_SHARED_NAT_INITIATOR` | bool | no | `false` | Allow shared-NAT initiators without token/udp_port. |
| `ALWAYS_USE_RELAY` | bool | no | `false` | Force relay for all connections. |
| `API_PORT` | int | no | `21114` | Legacy alias for GO_API_PORT. |
| `API_WS_ALLOWED_ORIGINS` | string | no | — | WebSocket origin allowlist for the API listener. |
| `AUDIT_LOG_FILE` | string | no | — | Path to the audit log (JSON lines). |
| `AUTH_DB_PATH` | string | no | — | Legacy console auth.db path (empty = beside the main DB). |
| `BETTERRDP_ENABLED` | bool | no | `false` | Enable BetterRDP host pairing and remote session relay. |
| `BILLING_MAX_CLOCK_SKEW_MS` | int | no | `2000` | Maximum allowed clock offset versus NTP, in milliseconds. |
| `BILLING_REQUIRE_SYNCED_CLOCK` | bool | no | `true` | Block billable sessions when the clock is unsynced. |
| `BILLING_REQUIRE_WORK_REPORT` | bool | no | `false` | Require a technician report before closing a billable session. |
| `BILLING_ROUNDING_MINUTES` | int | no | `1` | Billable minute rounding. |
| `BILLING_TIMEZONE` | string | no | — | IANA timezone for billing month boundaries. |
| `BILLING_TRUST_OS_NTP` | bool | no | `true` | Trust OS NTP when direct queries fail (Linux default). |
| `BLOCKLIST_FILE` | string | no | — | Path to the IP/ID/CIDR blocklist file. |
| `CDAP_ENABLED` | bool | no | `true` | Enable the CDAP gateway (N disables). |
| `CDAP_PORT` | int | no | `21122` | CDAP WebSocket gateway port. |
| `CDAP_RATE_LIMIT` | int | no | `30` | CDAP requests per minute per IP. |
| `CDAP_TLS` | bool | no | `false` | Enable TLS on the CDAP port. |
| `CDAP_TLS_REQUIRED` | bool | no | `false` | Reject plaintext CDAP connections. |
| `CLIENT_SESSION_EXPIRY_DAYS` | int | no | `7` | Client session fallback lifetime; the database key wins. |
| `CLIENT_SESSION_MAX_DAYS` | int | no | `30` | Client session maximum fallback; the database key wins. |
| `CLIENT_SESSION_SLIDING` | bool | no | `true` | Client session sliding fallback; the database key wins. |
| `CONSOLE_UI` | enum | no | `node` | Console rollout: node (Node panel) or go (Go console). |
| `CONSOLE_UI_PORT` | int | no | `5000` | Go console listener port. |
| `DB_URL` | string | yes | `./db_v2.sqlite3` | Main database DSN (SQLite path or postgres:// URI). |
| `ENROLLMENT_MODE` | enum | no | `open` | Enrollment mode override; applied only with ENROLLMENT_MODE_ENV_OVERRIDE, otherwise the database key wins. |
| `ENROLLMENT_MODE_ENV_OVERRIDE` | bool | no | `false` | Let ENROLLMENT_MODE override the database enrollment mode. |
| `FORCE_HTTPS` | bool | no | `false` | Reject non-TLS API requests (Y/N style). |
| `GO_API_PORT` | int | no | `21114` | HTTP API port (wins over API_PORT). |
| `GUACD_ADDRESS` | string | no | `127.0.0.1:4822` | Managed Guacamole daemon address. |
| `INIT_ADMIN_PASS` | string | yes | — | Initial admin password; generated when empty. |
| `INIT_ADMIN_USER` | string | no | `admin` | Initial admin username created on first start. |
| `JWT_EXPIRY_HOURS` | int | no | `24` | JWT token lifetime in hours. |
| `JWT_SECRET` | string | yes | — | JWT signing secret; overrides the database value. |
| `KEY_FILE` | string | no | `id_ed25519` | Ed25519 key file path without extension. |
| `LAN_RELAY` | bool | no | `false` | Advertise the LAN IP inside RequestRelay (pre-1.5 clients). |
| `LOGGED_IN_ONLY_INITIATOR` | bool | no | `false` | Require a client login token for stock initiators. |
| `LOG_FORMAT` | enum | no | — | Log format: text or json. |
| `LOG_LEVEL` | enum | no | `info` | Log level. |
| `MASK` | string | no | — | LAN mask (for example 192.168.0.0/24). |
| `MESH_AGENT_CERT_FILE` | string | no | `mesh_agent_server.pem` | RSA-3072 agent-server certificate for mesh agents. |
| `MESH_ASSETS_DIR` | string | no | — | Override for meshcore assets. |
| `MESH_CORE_VERSION` | string | no | `1.2.0` | MeshCentral core version pin. |
| `MESH_ENABLED` | bool | no | `true` | Enable the MeshCentral compatibility layer (N disables). |
| `MESH_RATE_LIMIT` | int | no | `30` | Mesh WebSocket upgrades per IP per minute. |
| `MESH_WEB_CERT_FILE` | string | no | — | Public TLS certificate mesh agents see (overrides TLS_CERT for webHash). |
| `METRICS_IP_ALLOWLIST` | string | no | — | IPs/CIDRs allowed to scrape /metrics. |
| `METRICS_PUBLIC` | bool | no | `false` | Expose /metrics without the IP allowlist. |
| `MODE` | enum | no | `all` | Server mode: all, signal or relay. |
| `NTP_SERVERS` | string | no | — | Comma-separated NTP servers. |
| `OPERATOR_ONLY_OUTBOUND` | bool | no | `false` | Restrict outbound initiation to connected operators. |
| `ORG_PEER_VAULT_KEY` | string | yes | — | Key for recoverable org peer passwords; falls back to the JWT secret. |
| `P2P_FALLBACK_MS` | int | no | `2000` | Grace period for the target hole punch, in milliseconds. |
| `P2P_FIRST` | bool | no | `true` | Wait for the target hole punch before answering the initiator. |
| `PANEL_NODE_URL` | string | no | — | Upstream Node console URL when PANEL_UI=node. |
| `PANEL_SIGNAL_PROXY_CIDRS` | string | no | `127.0.0.0/8,::1/128` | Source CIDRs allowed to use the panel WebSocket signal proxy. |
| `PANEL_UI` | enum | no | `node` | Page layer behind the Go console: node proxy or go SSR. |
| `PORT` | int | no | `21116` | Legacy alias for SIGNAL_PORT. |
| `PPROF_PORT` | int | no | `0` | Loopback-only Go profiler port (0 = disabled). |
| `RELAY_MAX_CONNS_PER_IP` | int | no | `20` | Maximum relay connections per IP (0 = unlimited). |
| `RELAY_PORT` | int | no | `21117` | Relay server TCP port. |
| `RELAY_SERVERS` | string | no | — | Comma-separated relay addresses advertised to clients. |
| `REMOTE_TARGET_VAULT_KEY` | string | yes | — | Dedicated key for RDP/VNC credential encryption. |
| `RENDEZVOUS_SERVERS` | string | no | — | Comma-separated rendezvous addresses advertised to clients. |
| `SAME_NAT_RELAY` | bool | no | `true` | Fall back to relay when both peers share the same public IP. |
| `SIGNAL_PORT` | int | no | `21116` | Signal server UDP+TCP port (wins over PORT). |
| `SIGNAL_RATE_LIMIT_PER_IP` | int | no | `20` | Signal registrations per IP per minute (0 = unlimited). |
| `TLS_API` | bool | no | `false` | Enable TLS on the HTTP API port. |
| `TLS_CERT` | string | no | — | TLS certificate file. |
| `TLS_KEY` | string | no | — | TLS key file. |
| `TLS_RELAY` | bool | no | `false` | Enable TLS on the relay TCP/WS ports. |
| `TLS_SIGNAL` | bool | no | `false` | Enable TLS on the signal TCP/WS ports. |
| `TRUSTED_PROXIES` | string | no | — | Comma-separated reverse-proxy CIDR allowlist. |
| `TRUST_PROXY` | bool | no | `false` | Trust X-Forwarded-For / X-Real-IP from listed proxies. |
| `WS_ALLOWED_ORIGINS` | string | no | — | WebSocket origin allowlist for the signal listener. |

## Not in this catalog (v1)

The configuration encryption work is documented in
`docs/important/config-encryption.md`. The following remain outside the
registry for now and are called out so they are not forgotten:

- `panel_sessions.session_json`, `users.totp_secret`, `org_invitations.token` —
  per-row secrets in operational tables.
- Secrets that stay in `.env` (protected by file permissions): the master key
  for configuration encryption and the installer-managed credentials.
