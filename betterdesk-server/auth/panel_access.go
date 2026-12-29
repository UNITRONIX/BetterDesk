package auth

import "strings"

type PanelSection struct {
	Key             string `json:"key"`
	Label           string `json:"label"`
	Group           string `json:"group"`
	ReadPermission  string `json:"read_permission,omitempty"`
	WritePermission string `json:"write_permission,omitempty"`
}

var PanelSections = []PanelSection{
	{Key: "dashboard", Label: "Dashboard", Group: "core", ReadPermission: PermDeviceView},
	{Key: "devices", Label: "Devices", Group: "core", ReadPermission: PermDeviceView, WritePermission: PermDeviceEdit},
	{Key: "registrations", Label: "Registrations", Group: "core", ReadPermission: PermEnrollmentApprove, WritePermission: PermEnrollmentManage},
	{Key: "remote", Label: "Remote access", Group: "core", ReadPermission: PermRemoteTargetView, WritePermission: PermRemoteTargetConnect},
	{Key: "users", Label: "Users", Group: "administration", ReadPermission: PermUserView, WritePermission: PermUserEdit},
	{Key: "organizations", Label: "Organizations", Group: "administration", ReadPermission: PermUserView, WritePermission: PermOrgEdit},
	{Key: "folders", Label: "Folders", Group: "administration", ReadPermission: PermDeviceView, WritePermission: PermDeviceEdit},
	{Key: "strategies", Label: "Strategies", Group: "administration", ReadPermission: PermDeviceView, WritePermission: PermDeviceEdit},
	{Key: "guests", Label: "Guest access", Group: "administration", ReadPermission: PermGuestCreate, WritePermission: PermGuestCreate},
	{Key: "tickets", Label: "Tickets", Group: "operations", ReadPermission: PermHelpdeskRead, WritePermission: PermHelpdeskWrite},
	{Key: "help-requests", Label: "Help requests", Group: "operations", ReadPermission: PermHelpdeskRead, WritePermission: PermHelpdeskWrite},
	{Key: "cdap", Label: "CDAP", Group: "operations", ReadPermission: PermCDAPView, WritePermission: PermCDAPCommand},
	{Key: "fleet", Label: "Fleet", Group: "operations", ReadPermission: PermOrgManageDevices, WritePermission: PermOrgManageDevices},
	{Key: "chat", Label: "Chat", Group: "operations", ReadPermission: PermChatAccess, WritePermission: PermChatAccess},
	{Key: "activity", Label: "Activity", Group: "operations", ReadPermission: PermAuditView},
	{Key: "automation", Label: "Automation", Group: "operations", ReadPermission: PermDeviceView, WritePermission: PermServerConfig},
	{Key: "files", Label: "File transfer", Group: "operations", ReadPermission: PermDeviceView, WritePermission: PermDeviceEdit},
	{Key: "network", Label: "Network", Group: "operations", ReadPermission: PermServerConfig, WritePermission: PermServerConfig},
	{Key: "dataguard", Label: "Data guard", Group: "operations", ReadPermission: PermServerConfig, WritePermission: PermServerConfig},
	{Key: "reports", Label: "Reports", Group: "operations", ReadPermission: PermMetricsView, WritePermission: PermReportManage},
	{Key: "agents", Label: "Agents", Group: "operations", ReadPermission: PermDeviceView, WritePermission: PermDeviceEdit},
	{Key: "toolkit", Label: "Toolkit", Group: "operations", ReadPermission: PermDeviceConnect, WritePermission: PermDeviceEdit},
	{Key: "commercialization", Label: "Commercialization", Group: "commercialization", ReadPermission: PermBillingView, WritePermission: PermBillingManage},
	{Key: "scaling", Label: "Scaling", Group: "commercialization", ReadPermission: PermServerConfig, WritePermission: PermServerConfig},
	{Key: "cross-platform", Label: "Cross-platform", Group: "commercialization", ReadPermission: PermServerConfig, WritePermission: PermServerConfig},
	{Key: "security-audit", Label: "Security audit", Group: "security", ReadPermission: PermAuditView, WritePermission: PermServerConfig},
	{Key: "languages", Label: "Languages", Group: "system", ReadPermission: PermServerConfig, WritePermission: PermServerConfig},
	{Key: "resource-control", Label: "Resource control", Group: "system", ReadPermission: PermServerConfig, WritePermission: PermServerConfig},
	{Key: "system", Label: "System", Group: "system", ReadPermission: PermServerConfig, WritePermission: PermServerConfig},
	{Key: "permissions", Label: "Permissions", Group: "system", ReadPermission: PermServerConfig, WritePermission: PermServerConfig},
	{Key: "server-management", Label: "Server management", Group: "system", ReadPermission: PermServerConfig, WritePermission: PermServerConfig},
	{Key: "settings", Label: "Settings", Group: "system", ReadPermission: PermServerConfig, WritePermission: PermServerConfig},
	{Key: "server-attestation", Label: "Server attestation", Group: "system", ReadPermission: PermServerAttestation, WritePermission: PermBrandingEdit},
}

func NextAccountRole(role string) string {
	switch role {
	case RoleSuperAdmin, RoleAdmin:
		return RoleAdmin
	case RoleServerAdmin, RoleGlobalAdmin, RoleOperator, RoleViewer, RoleGuestIssuer:
		return RoleUser
	default:
		return role
	}
}

// PanelLevelsForPermissions converts a role's permission set into the highest
// panel level each section can offer. readOnly keeps shared read/write
// permissions (for example chat.access) at read so legacy viewer accounts do
// not gain write access during migration.
func PanelLevelsForPermissions(allowed map[string]bool, readOnly bool) map[string]int {
	levels := make(map[string]int, len(PanelSections))
	for _, area := range PanelSections {
		if area.ReadPermission == "" || !allowed[area.ReadPermission] {
			continue
		}
		level := 1
		if area.WritePermission != "" && allowed[area.WritePermission] &&
			(!readOnly || area.WritePermission != area.ReadPermission) {
			level = 2
		}
		levels[area.Key] = level
	}
	return levels
}

func IsPanelAccountRole(role string) bool {
	switch role {
	case RoleAdmin, RoleUser, RoleSuperAdmin, RoleServerAdmin, RoleGlobalAdmin, RoleOperator, RoleViewer, RoleGuestIssuer:
		return true
	default:
		return false
	}
}

func AccessRank(level string) int {
	switch level {
	case "write":
		return 2
	case "read":
		return 1
	default:
		return 0
	}
}

func SectionForRequest(path, permission string) string {
	path = strings.Replace(path, "/api/panel/", "/api/", 1)
	prefixes := map[string]string{
		"/api/access": "users", "/api/user-groups": "users", "/api/users": "users", "/api/helpdesk-accounts": "users", "/api/roles": "users",
		"/api/organizations": "organizations", "/api/org": "organizations", "/api/orgs": "organizations",
		"/api/peers": "devices", "/api/devices": "devices", "/api/device-groups": "devices", "/api/company-groups": "devices", "/api/tags": "devices",
		"/api/remote": "remote", "/api/folders": "folders", "/api/panel/strategies": "strategies", "/api/strategies": "strategies",
		"/api/guest": "guests", "/api/tickets": "tickets", "/api/ticket-attachments": "tickets", "/api/help-requests": "help-requests",
		"/api/cdap": "cdap", "/api/fleet": "fleet", "/api/chat": "chat", "/api/activity": "activity", "/api/audit": "activity",
		"/api/automation": "automation", "/api/files": "files", "/api/network": "network", "/api/dataguard": "dataguard",
		"/api/reports": "reports", "/api/quick-support": "agents", "/api/agents": "agents", "/api/browser-agents": "agents",
		"/api/toolkit": "toolkit", "/api/panel/billing": "commercialization", "/api/billing": "commercialization",
		"/api/scaling": "scaling", "/api/cross-platform": "cross-platform", "/api/security-audit": "security-audit",
		"/api/languages": "languages", "/api/resource-control": "resource-control", "/api/server-management": "server-management",
		"/api/server-attestation": "server-attestation", "/api/registrations": "registrations", "/api/enrollment": "registrations",
		"/api/settings": "settings", "/api/config": "settings", "/api/system": "system", "/api/keys": "settings",
	}
	section, longest := "", 0
	for prefix, key := range prefixes {
		if (path == prefix || strings.HasPrefix(path, prefix+"/")) && len(prefix) > longest {
			section, longest = key, len(prefix)
		}
	}
	if section != "" {
		return section
	}
	for _, area := range PanelSections {
		if permission == area.ReadPermission || permission == area.WritePermission {
			return area.Key
		}
	}
	for prefix, key := range map[string]string{"device.": "devices", "remote_target.": "remote", "user.": "users", "org.": "organizations", "guest.": "guests", "helpdesk.": "tickets", "cdap.": "cdap", "mesh.": "cdap", "enrollment.": "registrations", "billing.": "commercialization", "report.": "reports"} {
		if strings.HasPrefix(permission, prefix) {
			return key
		}
	}
	return ""
}

func SectionAllowsPermission(section, permission string, level int, writeRequest bool) bool {
	if level < 1 || !ValidPermission(permission) {
		return false
	}
	for _, area := range PanelSections {
		if area.Key != section {
			continue
		}
		belongs := permission == area.ReadPermission || permission == area.WritePermission
		prefixes := map[string][]string{
			"devices": {"device."}, "remote": {"remote_target."}, "users": {"user."}, "organizations": {"org."},
			"folders": {"device."}, "strategies": {"device."}, "tickets": {"helpdesk."}, "help-requests": {"helpdesk."},
			"cdap": {"cdap.", "mesh."}, "registrations": {"enrollment."}, "commercialization": {"billing."}, "reports": {"report."},
		}
		for _, prefix := range prefixes[section] {
			belongs = belongs || strings.HasPrefix(permission, prefix)
		}
		if !belongs {
			return false
		}
		if writeRequest || permission != area.ReadPermission {
			return level >= 2
		}
		return true
	}
	return false
}
