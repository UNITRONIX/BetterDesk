package config

// catalogDefinitions is the settings registry catalog. One entry per key,
// grouped by storage layer. Sorting happens in loadRegistry; entries below are
// grouped for readability.
//
// Rules for edits:
//   - Adding a database-backed key requires an entry here, a row in
//     docs/important/settings-catalog.md (verified by TestSettingsCatalogDoc),
//     and (for schema changes) updates to both SQLite and PostgreSQL.
//   - Environment-only keys are inventoried for status and documentation; the
//     registry never reads or writes them through /api/settings.
//   - Never record secret defaults; Default stays empty for sensitive keys.

import (
	"fmt"
	"strings"

	"github.com/unitronix/betterdesk-server/auth"
)

func goSetting(name string, store Store, kind Kind, description string) Definition {
	return Definition{Name: name, Kind: kind, Owner: OwnerGo, Store: store, Description: description}
}

func nodeSetting(name string, kind Kind, description string) Definition {
	return Definition{Name: name, Kind: kind, Owner: OwnerNode, Store: StoreNodeSettings, ReadOnly: true, Description: description}
}

func envSetting(name string, kind Kind, def string, description string) Definition {
	return Definition{Name: name, Kind: kind, Default: def, Owner: OwnerGo, Store: StoreEnv, EnvVar: name, Description: description}
}

func sensitive(def Definition) Definition { def.Sensitive = true; return def }
func restart(def Definition) Definition   { def.RestartRequired = true; return def }
func readOnly(def Definition) Definition  { def.ReadOnly = true; return def }
func hideValue(def Definition) Definition { def.HideValue = true; return def }

func withDefault(def Definition, value string) Definition { def.Default = value; return def }

func withEnum(def Definition, values ...string) Definition {
	def.Kind = KindEnum
	def.Enum = values
	return def
}

func withValidate(def Definition, validate func(string) error) Definition {
	def.validate = validate
	return def
}

func withEnvVar(def Definition, envVar string) Definition { def.EnvVar = envVar; return def }

func patternSetting(name string, kind Kind, description string) Definition {
	return Definition{Name: name, Kind: kind, Owner: OwnerGo, Store: StoreServerConfig, Pattern: true, ReadOnly: true, Description: description}
}

func validCron5(value string) error {
	fields := strings.Fields(strings.TrimSpace(value))
	if len(fields) != 5 {
		return fmt.Errorf("must be a five-field cron expression")
	}
	for _, field := range fields {
		for _, r := range field {
			if (r >= '0' && r <= '9') || r == '*' || r == '/' || r == ',' || r == '-' || r == '?' {
				continue
			}
			return fmt.Errorf("must be a five-field cron expression")
		}
	}
	return nil
}

func validRoleValue(value string) error {
	// Stored settings may still hold legacy roles until they are rewritten; the
	// migration mapping decides whether they name an assignable account type.
	if !auth.ValidRole(auth.NextAccountRole(strings.TrimSpace(value))) {
		return fmt.Errorf("unknown role %q", value)
	}
	return nil
}

var catalogDefinitions = []Definition{
	// ---------------------------------------------------------------------
	// Go server — server_config (shared key-value table in the main DB)
	// ---------------------------------------------------------------------

	restart(sensitive(goSetting("jwt_secret", StoreServerConfig, KindString,
		"JWT signing secret; generated and stored on first start when empty. Rotating it signs every operator out."))),
	restart(sensitive(goSetting("api_key", StoreServerConfig, KindString,
		"Legacy server API key used by panel integrations; generated on first start when empty."))),
	restart(withEnum(goSetting("enrollment_mode", StoreServerConfig, KindString,
		"Device enrollment mode: open, managed or locked. The installer and panel write this key."),
		EnrollmentModeOpen, EnrollmentModeManaged, EnrollmentModeLocked)),
	restart(goSetting("connection_strategy", StoreServerConfig, KindJSON,
		"Persisted P2P/relay connection policy (mode, p2p_fallback_ms, NAT and outbound flags). Use PUT /api/connection/config to apply without a restart.")),
	restart(goSetting("timesync_config", StoreServerConfig, KindJSON,
		"NTP time-sync policy persisted by the timesync service (servers, interval, skew limits).")),
	readOnly(goSetting("timesync_last_status", StoreServerConfig, KindJSON,
		"Last NTP sync result written by the timesync service.")),

	goSetting("branding_company_name", StoreServerConfig, KindString,
		"Client branding: company name shown in BetterDesk clients."),
	goSetting("branding_phone", StoreServerConfig, KindString,
		"Client branding: support phone number."),
	goSetting("branding_email", StoreServerConfig, KindString,
		"Client branding: support email address."),
	goSetting("branding_website", StoreServerConfig, KindString,
		"Client branding: website URL."),
	goSetting("branding_accent_color", StoreServerConfig, KindString,
		"Client branding: accent colour."),
	goSetting("branding_support_contact", StoreServerConfig, KindString,
		"Client branding: free-form support contact line."),
	goSetting("branding_colors", StoreServerConfig, KindJSON,
		"Client branding: colour overrides as a JSON object."),
	hideValue(goSetting("branding_logo", StoreServerConfig, KindString,
		"Client branding: logo as a base64 data URL.")),
	readOnly(goSetting("branding_revision", StoreServerConfig, KindInt,
		"Client branding revision counter maintained by the server.")),

	goSetting("oidc.enabled", StoreServerConfig, KindBool,
		"Enable OpenID Connect single sign-on."),
	goSetting("oidc.prefer_sso", StoreServerConfig, KindBool,
		"Show SSO first on the login page."),
	goSetting("oidc.display_name", StoreServerConfig, KindString,
		"Label shown on the SSO button."),
	goSetting("oidc.issuer_url", StoreServerConfig, KindString,
		"IdP issuer URL."),
	goSetting("oidc.client_id", StoreServerConfig, KindString,
		"OIDC client identifier."),
	sensitive(goSetting("oidc.client_secret", StoreServerConfig, KindString,
		"OIDC client secret.")),
	goSetting("oidc.redirect_url", StoreServerConfig, KindString,
		"Redirect URL registered with the IdP."),
	goSetting("oidc.panel_url", StoreServerConfig, KindString,
		"Panel URL used to build the OIDC redirect."),
	withDefault(goSetting("oidc.scopes", StoreServerConfig, KindString,
		"Space-separated OIDC scopes."), "openid profile email"),
	goSetting("oidc.use_pkce", StoreServerConfig, KindBool,
		"Use PKCE for the authorization-code flow."),
	withDefault(goSetting("oidc.auto_discovery", StoreServerConfig, KindBool,
		"Discover endpoints from the issuer metadata."), "true"),
	goSetting("oidc.authorization_url", StoreServerConfig, KindString,
		"Explicit authorization endpoint (when discovery is off)."),
	goSetting("oidc.token_url", StoreServerConfig, KindString,
		"Explicit token endpoint (when discovery is off)."),
	goSetting("oidc.userinfo_url", StoreServerConfig, KindString,
		"Explicit userinfo endpoint (when discovery is off)."),
	withDefault(goSetting("oidc.claim_username", StoreServerConfig, KindString,
		"Claim mapped to the BetterDesk username."), "preferred_username"),
	withDefault(goSetting("oidc.claim_email", StoreServerConfig, KindString,
		"Claim mapped to the user email."), "email"),
	withDefault(goSetting("oidc.claim_name", StoreServerConfig, KindString,
		"Claim mapped to the display name."), "name"),
	withDefault(goSetting("oidc.claim_groups", StoreServerConfig, KindString,
		"Claim mapped to group membership."), "groups"),
	withDefault(withValidate(goSetting("oidc.default_role", StoreServerConfig, KindString,
		"Role assigned to new SSO users."), validRoleValue), "viewer"),
	goSetting("oidc.group_role_map", StoreServerConfig, KindJSON,
		"JSON map from IdP groups to BetterDesk roles."), goSetting("oidc.allow_signup", StoreServerConfig, KindBool,
		"Create BetterDesk accounts on first SSO login."),
	goSetting("oidc.allowed_private_cidrs", StoreServerConfig, KindString,
		"Comma-separated private CIDRs allowed to reach the IdP."),

	goSetting("ldap.enabled", StoreServerConfig, KindBool,
		"Enable LDAP/Active Directory authentication."),
	goSetting("ldap.host", StoreServerConfig, KindString,
		"LDAP server host."),
	withDefault(withValidate(goSetting("ldap.port", StoreServerConfig, KindInt,
		"LDAP server port (389 plain, 636 LDAPS)."), intRange(1, 65535)), "389"),
	goSetting("ldap.use_tls", StoreServerConfig, KindBool,
		"Connect over LDAPS."),
	goSetting("ldap.start_tls", StoreServerConfig, KindBool,
		"Upgrade the plain connection with StartTLS."),
	goSetting("ldap.skip_tls_verify", StoreServerConfig, KindBool,
		"Skip LDAP server certificate verification (lab use only)."),
	goSetting("ldap.bind_dn", StoreServerConfig, KindString,
		"Service account bind DN (bind+search mode)."),
	sensitive(goSetting("ldap.bind_password", StoreServerConfig, KindString,
		"Service account password.")),
	goSetting("ldap.base_dn", StoreServerConfig, KindString,
		"User search base DN."),
	withDefault(goSetting("ldap.user_filter", StoreServerConfig, KindString,
		"User search filter; {{username}} is substituted."), "(sAMAccountName={{username}})"),
	withDefault(goSetting("ldap.user_attr_id", StoreServerConfig, KindString,
		"Attribute holding the username."), "sAMAccountName"),
	withDefault(goSetting("ldap.user_attr_email", StoreServerConfig, KindString,
		"Attribute holding the email address."), "mail"),
	withDefault(goSetting("ldap.user_attr_name", StoreServerConfig, KindString,
		"Attribute holding the display name."), "displayName"),
	goSetting("ldap.group_base_dn", StoreServerConfig, KindString,
		"Group search base DN."),
	withDefault(goSetting("ldap.group_filter", StoreServerConfig, KindString,
		"Group membership filter; {{dn}} is substituted."), "(member={{dn}})"),
	withDefault(goSetting("ldap.group_attr_name", StoreServerConfig, KindString,
		"Attribute holding the group name."), "cn"),
	withDefault(withValidate(goSetting("ldap.default_role", StoreServerConfig, KindString,
		"Role assigned to new LDAP users."), validRoleValue), "viewer"),
	goSetting("ldap.group_role_map", StoreServerConfig, KindJSON,
		"JSON map from LDAP groups to BetterDesk roles."),
	goSetting("ldap.direct_bind", StoreServerConfig, KindBool,
		"Authenticate by binding as the user instead of bind+search."),
	goSetting("ldap.direct_bind_dn", StoreServerConfig, KindString,
		"DN template for direct bind; {{username}} is substituted."),
	withDefault(withValidate(goSetting("ldap.conn_timeout_sec", StoreServerConfig, KindInt,
		"LDAP connection timeout in seconds."), intRange(1, 600)), "10"),

	restart(sensitive(readOnly(goSetting("telemetry_x25519_private", StoreServerConfig, KindString,
		"X25519 private key for encrypted device telemetry; generated on first start.")))),
	readOnly(sensitive(goSetting("browser_agent_vapid_private", StoreServerConfig, KindString,
		"VAPID private key for Web Push; generated internally on first start; never readable or writable through the API."))),

	goSetting("availability_history_enabled", StoreServerConfig, KindBool,
		"Persist peer availability status transitions for the availability history view."),
	withDefault(withValidate(goSetting("availability_history_retention_days", StoreServerConfig, KindInt,
		"Retention window in days for the peer availability history."), intRange(1, 3650)), "30"),
	goSetting("cdap_enabled", StoreServerConfig, KindString,
		"CDAP gateway enable flag ('Y' or 'N'); read when the gateway starts."),

	withDefault(goSetting("enrollment_rich_approve", StoreServerConfig, KindBool,
		"Show the full approval form (name, folder, groups, tags) when approving enrollment or LAN registration requests."), "true"),
	withDefault(goSetting("enrollment_tag_picker", StoreServerConfig, KindBool,
		"Let approvers pick tags from existing device tags instead of typing them."), "true"),
	withDefault(withValidate(goSetting("client_session_expiry_days", StoreServerConfig, KindInt,
		"RustDesk client session lifetime in days."), intRange(1, 365)), "7"),
	withDefault(goSetting("client_session_sliding", StoreServerConfig, KindBool,
		"Extend client sessions on activity."), "true"),
	withDefault(withValidate(goSetting("client_session_max_days", StoreServerConfig, KindInt,
		"Maximum sliding lifetime of a client session in days."), intRange(1, 365)), "30"),

	withEnum(goSetting("update_channel", StoreServerConfig, KindString,
		"Update channel followed by the panel updater: stable (main) or development (dev). Overrides UPDATE_GITHUB_BRANCH when set."),
		"stable", "development"),
	withDefault(goSetting("backup_schedule_enabled", StoreServerConfig, KindBool,
		"Enable the scheduled backup policy saved by the updates and backup wizard."), "false"),
	withDefault(withValidate(goSetting("backup_schedule_cron", StoreServerConfig, KindString,
		"Backup schedule as a five-field cron expression."), validCron5), "0 2 * * *"),
	withDefault(withValidate(goSetting("backup_retention_days", StoreServerConfig, KindInt,
		"Number of days to keep database backups."), intRange(1, 3650)), "14"),
	withDefault(goSetting("backup_before_update", StoreServerConfig, KindBool,
		"Create a database backup before applying an update."), "true"),

	goSetting("mesh_groups", StoreServerConfig, KindJSON,
		"MeshCentral compatibility layer: additional device groups as JSON."),

	withDefault(goSetting("webhooks_allow_private_targets", StoreServerConfig, KindBool,
		"Allow outbound webhook targets to resolve to loopback/private/link-local addresses (plain http included). Default off: webhook sinks must be public HTTPS endpoints."), "false"),

	// ---------------------------------------------------------------------
	// Go server — server_settings (typed console settings)
	// ---------------------------------------------------------------------

	sensitive(goSetting("mail.smtp", StoreServerSettings, KindJSON,
		"SMTP delivery configuration for console email (host, port, credentials, TLS).")),
	goSetting("panel.security", StoreServerSettings, KindJSON,
		"Console security policy (for example require_totp_admins)."),
	hideValue(goSetting("console.branding", StoreServerSettings, KindJSON,
		"Go console branding: colours, micro-texts and logo (base64 omitted from listings).")),

	// ---------------------------------------------------------------------
	// Node console — settings table (same database; Go reports metadata only)
	// ---------------------------------------------------------------------

	sensitive(nodeSetting("smtp_config", KindJSON,
		"Node console SMTP settings; delivery moves to server_settings.mail.smtp in the centralization plan.")),
	nodeSetting("device_scope_default", KindString,
		"Node console default device scope for new users."),
	nodeSetting("backup_retention_count", KindInt,
		"Node console scheduled-backup retention count."),
	sensitive(nodeSetting("scheduled_backup_smb", KindJSON,
		"Node console SMB backup target, including share credentials.")),

	// ---------------------------------------------------------------------
	// Dynamic key families (operational state; prefix-matched)
	// ---------------------------------------------------------------------

	patternSetting("pending_device_*", KindString,
		"Enrollment queue entry for a device waiting for approval."),
	patternSetting("rejected_device_*", KindString,
		"Rejected enrollment marker for a device."),
	patternSetting("device_sync_mode_*", KindString,
		"Per-device branding sync mode."),
	patternSetting("device_display_name_*", KindString,
		"Per-device display name override."),
	patternSetting("cdap_manifest_*", KindJSON,
		"Per-device CDAP manifest assigned at registration."),
	patternSetting("pairing_code_*", KindJSON,
		"Pairing-code record keyed by code hash."),
	patternSetting("mesh_node_id_*", KindString,
		"MeshCentral node id per peer."),
	patternSetting("mesh_group_id_*", KindString,
		"MeshCentral group id per peer."),
	patternSetting("mesh_last_msg_*", KindString,
		"Last MeshCentral protocol message per peer."),
	patternSetting("mesh_coreinfo_*", KindJSON,
		"MeshCentral core info snapshot per peer."),
	patternSetting("telemetry_seq_*", KindString,
		"Last accepted telemetry sequence number per device."),

	// ---------------------------------------------------------------------
	// Environment-only inventory (read at startup / SIGHUP; never in the DB)
	// ---------------------------------------------------------------------

	envSetting("SIGNAL_PORT", KindInt, "21116", "Signal server UDP+TCP port (wins over PORT)."),
	envSetting("PORT", KindInt, "21116", "Legacy alias for SIGNAL_PORT."),
	envSetting("RELAY_PORT", KindInt, "21117", "Relay server TCP port."),
	envSetting("GO_API_PORT", KindInt, fmt.Sprint(DefaultAPIPort), "HTTP API port (wins over API_PORT)."),
	envSetting("API_PORT", KindInt, fmt.Sprint(DefaultAPIPort), "Legacy alias for GO_API_PORT."),
	withEnum(envSetting("MODE", KindString, "all", "Server mode: all, signal or relay."), "all", "signal", "relay"),
	withEnum(envSetting("CONSOLE_UI", KindString, "node", "Console rollout: node (Node panel) or go (Go console)."), "node", "go"),
	envSetting("CONSOLE_UI_PORT", KindInt, "5001", "Go console listener port (Node keeps 5000)."),
	withEnum(envSetting("PANEL_UI", KindString, "node", "Page layer behind the Go console: node proxy or go SSR."), "node", "go"),
	envSetting("PANEL_NODE_URL", KindString, "", "Upstream Node console URL when PANEL_UI=node."),
	envSetting("HELPDESK_ATTACHMENT_DIR", KindString, "", "Customer attachment directory; defaults beside KEY_FILE."),
	envSetting("HELPDESK_ATTACHMENT_MAX_BYTES", KindInt, "10485760", "Maximum bytes per customer attachment."),
	envSetting("HELPDESK_ATTACHMENT_MAX_TOTAL_BYTES", KindInt, "26214400", "Maximum attachment bytes per ticket."),
	envSetting("HELPDESK_ATTACHMENT_MAX_COUNT", KindInt, "10", "Maximum attachments per ticket."),
	envSetting("HELPDESK_ACCOUNT_DEFAULT_SEATS", KindInt, "0", "Default account seats for new company groups (0 = unlimited)."),
	envSetting("PPROF_PORT", KindInt, "0", "Loopback-only Go profiler port (0 = disabled)."),
	envSetting("DB_URL", KindString, "./db_v2.sqlite3", "Main database DSN (SQLite path or postgres:// URI).").withSensitive(),
	envSetting("AUTH_DB_PATH", KindString, "", "Legacy console auth.db path (empty = beside the main DB)."),
	envSetting("KEY_FILE", KindString, "id_ed25519", "Ed25519 key file path without extension."),
	envSetting("RELAY_SERVERS", KindString, "", "Comma-separated relay addresses advertised to clients."),
	envSetting("RENDEZVOUS_SERVERS", KindString, "", "Comma-separated rendezvous addresses advertised to clients."),
	envSetting("MASK", KindString, "", "LAN mask (for example 192.168.0.0/24)."),
	envSetting("ALWAYS_USE_RELAY", KindBool, "false", "Force relay for all connections."),
	envSetting("BLOCKLIST_FILE", KindString, "", "Path to the IP/ID/CIDR blocklist file."),
	envSetting("AUDIT_LOG_FILE", KindString, "", "Path to the audit log (JSON lines)."),
	envSetting("TLS_CERT", KindString, "", "TLS certificate file."),
	envSetting("TLS_KEY", KindString, "", "TLS key file."),
	withEnum(envSetting("LOG_FORMAT", KindString, "", "Log format: text or json."), "text", "json"),
	withEnum(envSetting("LOG_LEVEL", KindString, "info", "Log level."), "error", "warn", "info", "debug"),
	envSetting("ADMIN_PORT", KindInt, "0", "TCP admin interface port (0 = disabled)."),
	envSetting("JWT_SECRET", KindString, "", "JWT signing secret; overrides the database value.").withSensitive(),
	envSetting("ORG_PEER_VAULT_KEY", KindString, "", "Key for recoverable org peer passwords; falls back to the JWT secret.").withSensitive(),
	envSetting("REMOTE_TARGET_VAULT_KEY", KindString, "", "Dedicated key for RDP/VNC credential encryption.").withSensitive(),
	envSetting("GUACD_ADDRESS", KindString, "127.0.0.1:4822", "Managed Guacamole daemon address."),
	envSetting("JWT_EXPIRY_HOURS", KindInt, "24", "JWT token lifetime in hours."),
	envSetting("CLIENT_SESSION_EXPIRY_DAYS", KindInt, "7", "Client session fallback lifetime; the database key wins."),
	envSetting("CLIENT_SESSION_SLIDING", KindBool, "true", "Client session sliding fallback; the database key wins."),
	envSetting("CLIENT_SESSION_MAX_DAYS", KindInt, "30", "Client session maximum fallback; the database key wins."),
	envSetting("ADMIN_PASSWORD", KindString, "", "Password for the TCP admin interface.").withSensitive(),
	envSetting("FORCE_HTTPS", KindBool, "false", "Reject non-TLS API requests (Y/N style)."),
	envSetting("TRUST_PROXY", KindBool, "false", "Trust X-Forwarded-For / X-Real-IP from listed proxies."),
	envSetting("TRUSTED_PROXIES", KindString, "", "Comma-separated reverse-proxy CIDR allowlist."),
	envSetting("PANEL_SIGNAL_PROXY_CIDRS", KindString, DefaultPanelSignalProxyCIDRs,
		"Source CIDRs allowed to use the panel WebSocket signal proxy."),
	envSetting("RELAY_MAX_CONNS_PER_IP", KindInt, "20", "Maximum relay connections per IP (0 = unlimited)."),
	envSetting("SIGNAL_RATE_LIMIT_PER_IP", KindInt, fmt.Sprint(IPRateLimitRegistrations),
		"Signal registrations per IP per minute (0 = unlimited)."),
	envSetting("ALLOW_LEGACY_OUTBOUND", KindBool, "false", "Allow legacy outbound punch-hole for unauthenticated initiators."),
	envSetting("SAME_NAT_RELAY", KindBool, "true", "Fall back to relay when both peers share the same public IP."),
	envSetting("LAN_RELAY", KindBool, "false", "Advertise the LAN IP inside RequestRelay (pre-1.5 clients)."),
	envSetting("ALLOW_SHARED_NAT_INITIATOR", KindBool, "false", "Allow shared-NAT initiators without token/udp_port."),
	envSetting("LOGGED_IN_ONLY_INITIATOR", KindBool, "false", "Require a client login token for stock initiators."),
	envSetting("OPERATOR_ONLY_OUTBOUND", KindBool, "false", "Restrict outbound initiation to connected operators."),
	envSetting("P2P_FIRST", KindBool, "true", "Wait for the target hole punch before answering the initiator."),
	envSetting("P2P_FALLBACK_MS", KindInt, "2000", "Grace period for the target hole punch, in milliseconds."),
	envSetting("INIT_ADMIN_USER", KindString, "admin", "Initial admin username created on first start."),
	envSetting("INIT_ADMIN_PASS", KindString, "", "Initial admin password; generated when empty.").withSensitive(),
	envSetting("WS_ALLOWED_ORIGINS", KindString, "", "WebSocket origin allowlist for the signal listener."),
	envSetting("API_WS_ALLOWED_ORIGINS", KindString, "", "WebSocket origin allowlist for the API listener."),
	envSetting("METRICS_IP_ALLOWLIST", KindString, "", "IPs/CIDRs allowed to scrape /metrics."),
	envSetting("METRICS_PUBLIC", KindBool, "false", "Expose /metrics without the IP allowlist."),
	envSetting("TLS_SIGNAL", KindBool, "false", "Enable TLS on the signal TCP/WS ports."),
	envSetting("TLS_RELAY", KindBool, "false", "Enable TLS on the relay TCP/WS ports."),
	envSetting("TLS_API", KindBool, "false", "Enable TLS on the HTTP API port."),
	withEnum(envSetting("ENROLLMENT_MODE", KindString, "open",
		"Enrollment mode override; applied only with ENROLLMENT_MODE_ENV_OVERRIDE, otherwise the database key wins."),
		EnrollmentModeOpen, EnrollmentModeManaged, EnrollmentModeLocked),
	envSetting("ENROLLMENT_MODE_ENV_OVERRIDE", KindBool, "false",
		"Let ENROLLMENT_MODE override the database enrollment mode."),
	envSetting("CDAP_PORT", KindInt, "21122", "CDAP WebSocket gateway port."),
	envSetting("CDAP_ENABLED", KindBool, "true", "Enable the CDAP gateway (N disables)."),
	envSetting("CDAP_TLS", KindBool, "false", "Enable TLS on the CDAP port."),
	envSetting("CDAP_TLS_REQUIRED", KindBool, "false", "Reject plaintext CDAP connections."),
	envSetting("CDAP_RATE_LIMIT", KindInt, "30", "CDAP requests per minute per IP."),
	envSetting("MESH_ENABLED", KindBool, "true", "Enable the MeshCentral compatibility layer (N disables)."),
	envSetting("MESH_CORE_VERSION", KindString, "1.2.0", "MeshCentral core version pin."),
	envSetting("MESH_AGENT_CERT_FILE", KindString, "mesh_agent_server.pem", "RSA-3072 agent-server certificate for mesh agents."),
	envSetting("MESH_WEB_CERT_FILE", KindString, "", "Public TLS certificate mesh agents see (overrides TLS_CERT for webHash)."),
	envSetting("MESH_ASSETS_DIR", KindString, "", "Override for meshcore assets."),
	envSetting("MESH_RATE_LIMIT", KindInt, "30", "Mesh WebSocket upgrades per IP per minute."),
	envSetting("BETTERRDP_ENABLED", KindBool, "false", "Enable BetterRDP host pairing and remote session relay."),
	envSetting("NTP_SERVERS", KindString, "", "Comma-separated NTP servers."),
	envSetting("BILLING_MAX_CLOCK_SKEW_MS", KindInt, "2000", "Maximum allowed clock offset versus NTP, in milliseconds."),
	envSetting("BILLING_REQUIRE_SYNCED_CLOCK", KindBool, "true", "Block billable sessions when the clock is unsynced."),
	envSetting("BILLING_TRUST_OS_NTP", KindBool, "true", "Trust OS NTP when direct queries fail (Linux default)."),
	envSetting("BILLING_ROUNDING_MINUTES", KindInt, "1", "Billable minute rounding."),
	envSetting("BILLING_REQUIRE_WORK_REPORT", KindBool, "false", "Require a technician report before closing a billable session."),
	envSetting("BILLING_TIMEZONE", KindString, "", "IANA timezone for billing month boundaries."),
}

// withSensitive keeps the long env literal table readable.
func (def Definition) withSensitive() Definition {
	def.Sensitive = true
	return def
}
