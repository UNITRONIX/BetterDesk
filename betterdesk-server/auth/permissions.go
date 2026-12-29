// Package auth — granular permission system for RBAC (Phase 52).
//
// Each permission is a dot-separated action string: "resource.action".
// Roles map to a set of granted permissions via DefaultRolePermissions.
// Custom overrides are stored in the role_permissions DB table.
package auth

import "strings"

// Permission constants define every discrete action in the system.
const (
	// Device permissions
	PermDeviceView           = "device.view"
	PermDeviceConnect        = "device.connect"
	PermGuestCreate          = "guest.create"
	PermDeviceEdit           = "device.edit"   // notes, tags, display name
	PermDeviceDelete         = "device.delete" // soft-delete + revoke
	PermDeviceBan            = "device.ban"    // ban/unban
	PermDeviceChangeID       = "device.change_id"
	PermDeviceConnectionMode = "device.connection_mode" // normal <-> incoming-only
	PermRemoteTargetView     = "remote_target.view"
	PermRemoteTargetConnect  = "remote_target.connect"
	PermRemoteTargetEdit     = "remote_target.edit"
	PermRemoteTargetDelete   = "remote_target.delete"
	PermRemoteTargetTest     = "remote_target.test"

	// User management permissions
	PermUserView   = "user.view"
	PermUserCreate = "user.create"
	PermUserEdit   = "user.edit"
	PermUserDelete = "user.delete"

	// Server configuration
	PermServerConfig      = "server.config"      // read/write server_config
	PermServerKeys        = "server.keys"        // manage API keys
	PermServerAttestation = "server.attestation" // run/view server performance attestation
	PermClusterManage     = "cluster.manage"     // approve, promote, revoke and configure cluster instances

	// Organization permissions
	PermOrgCreate        = "org.create"
	PermOrgEdit          = "org.edit"
	PermOrgDelete        = "org.delete"
	PermOrgManageUsers   = "org.manage_users"
	PermOrgManageDevices = "org.manage_devices"

	// Audit + monitoring
	PermAuditView     = "audit.view"
	PermMetricsView   = "metrics.view"
	PermBlocklistEdit = "blocklist.edit"

	// CDAP
	PermCDAPView     = "cdap.view"
	PermCDAPCommand  = "cdap.command"
	PermCDAPTerminal = "cdap.terminal"
	PermCDAPFiles    = "cdap.files"

	// MeshCentral compatibility (BetterCore / MeshAgent)
	PermMeshTerminal = "mesh.terminal"
	PermMeshFiles    = "mesh.files"
	PermMeshPower    = "mesh.power"

	// Enrollment
	PermEnrollmentManage  = "enrollment.manage"
	PermEnrollmentApprove = "enrollment.approve"

	// Chat
	PermChatAccess    = "chat.access"
	PermHelpdeskRead  = "helpdesk.read"
	PermHelpdeskWrite = "helpdesk.write"

	// Branding
	PermBrandingEdit = "branding.edit"

	// Billing / commercialization
	PermBillingView    = "billing.view"
	PermBillingManage  = "billing.manage"
	PermBillingReports = "billing.reports"
	PermBillingExport  = "billing.export"
	PermReportManage   = "report.manage"
)

// AllPermissions is the complete list of permission strings for validation.
var AllPermissions = []string{
	PermDeviceView, PermDeviceConnect, PermGuestCreate, PermDeviceEdit, PermDeviceDelete,
	PermDeviceBan, PermDeviceChangeID, PermDeviceConnectionMode,
	PermRemoteTargetView, PermRemoteTargetConnect, PermRemoteTargetEdit,
	PermRemoteTargetDelete, PermRemoteTargetTest,
	PermUserView, PermUserCreate, PermUserEdit, PermUserDelete,
	PermServerConfig, PermServerKeys, PermServerAttestation, PermClusterManage,
	PermOrgCreate, PermOrgEdit, PermOrgDelete, PermOrgManageUsers, PermOrgManageDevices,
	PermAuditView, PermMetricsView, PermBlocklistEdit,
	PermCDAPView, PermCDAPCommand, PermCDAPTerminal, PermCDAPFiles,
	PermMeshTerminal, PermMeshFiles, PermMeshPower,
	PermEnrollmentManage, PermEnrollmentApprove,
	PermChatAccess, PermHelpdeskRead, PermHelpdeskWrite,
	PermBrandingEdit,
	PermBillingView, PermBillingManage, PermBillingReports, PermBillingExport, PermReportManage,
}

// DefaultRolePermissions maps each built-in role to its default set of permissions.
// Custom overrides from the DB take precedence.
//
// Role scoping (Discussion #99):
//
//	super_admin  — all permissions, manages other super admins
//	server_admin — server infrastructure only, read-only user list
//	global_admin — all-org user/device/org management, NO server access
//	admin        — legacy alias, equivalent to super_admin
//	operator     — day-to-day device ops + chat
//	viewer       — read-only dashboards
//	pro          — API-only RustDesk PRO activation; no device or org device access
var DefaultRolePermissions = map[string]map[string]bool{
	RoleSuperAdmin: buildPermMap(AllPermissions),
	RoleAdmin:      buildPermMap(AllPermissions), // legacy admin = super_admin

	// Server Admin: infrastructure + monitoring, read-only user visibility.
	// Cannot create/edit/delete users, cannot manage orgs.
	RoleServerAdmin: buildPermMap([]string{
		PermServerConfig, PermServerKeys, PermServerAttestation, PermClusterManage,
		PermBlocklistEdit,
		PermUserView,   // read-only
		PermDeviceView, // read-only
		PermRemoteTargetView,
		PermAuditView,
		PermMetricsView,
		PermEnrollmentManage,
	}),

	// Global Admin: all user/org management, NO server config/keys.
	RoleGlobalAdmin: buildPermMap([]string{
		PermUserView, PermUserCreate, PermUserEdit, PermUserDelete,
		PermOrgCreate, PermOrgEdit, PermOrgDelete, PermOrgManageUsers, PermOrgManageDevices,
		PermDeviceView, PermDeviceConnect, PermDeviceEdit, PermDeviceDelete,
		PermGuestCreate,
		PermDeviceBan, PermDeviceChangeID, PermDeviceConnectionMode,
		PermRemoteTargetView, PermRemoteTargetConnect, PermRemoteTargetEdit,
		PermRemoteTargetDelete, PermRemoteTargetTest,
		PermAuditView, PermMetricsView,
		PermCDAPView, PermCDAPCommand, PermCDAPTerminal, PermCDAPFiles,
		PermMeshTerminal, PermMeshFiles, PermMeshPower,
		PermChatAccess,
		PermEnrollmentManage, PermEnrollmentApprove,
		PermBrandingEdit,
		PermBillingView, PermBillingManage, PermBillingReports, PermBillingExport, PermReportManage,
	}),

	RoleOperator: buildPermMap([]string{
		PermDeviceView, PermDeviceConnect, PermDeviceEdit, PermDeviceConnectionMode,
		PermRemoteTargetView, PermRemoteTargetConnect, PermRemoteTargetTest,
		PermGuestCreate,
		PermUserView,
		PermAuditView, PermMetricsView,
		PermCDAPView, PermCDAPCommand,
		PermMeshPower,
		PermChatAccess, PermHelpdeskRead, PermHelpdeskWrite,
		PermOrgManageDevices,
		PermBillingView, PermBillingReports,
	}),
	RoleViewer: buildPermMap([]string{
		PermDeviceView,
		PermRemoteTargetView,
		PermAuditView, PermMetricsView,
		PermCDAPView,
		PermChatAccess, PermHelpdeskRead,
	}),
	RoleUser:        buildPermMap([]string{}),
	RoleHelpdesk:    buildPermMap([]string{}),
	RolePro:         buildPermMap([]string{}),
	RoleGuestIssuer: buildPermMap([]string{PermDeviceView, PermGuestCreate}),
	// Device credentials authenticate an agent to its own transport only.
	// They never confer panel/API permissions.
	RoleDevice: buildPermMap([]string{}),
}

// buildPermMap converts a slice of permission strings into a lookup map.
func buildPermMap(perms []string) map[string]bool {
	m := make(map[string]bool, len(perms))
	for _, p := range perms {
		m[p] = true
	}
	return m
}

// IsProRole returns true for the API-only RustDesk PRO activation role.
func IsProRole(role string) bool {
	return role == RolePro
}

// ProRoleBlocksPermission reports permissions the pro role must never hold,
// even via DB overrides (device inventory and org device assignment).
func ProRoleBlocksPermission(permission string) bool {
	return strings.HasPrefix(permission, "device.") ||
		strings.HasPrefix(permission, "remote_target.") ||
		permission == PermOrgManageDevices
}

// RoleHasPermission checks whether a role (by name) has a specific permission
// according to default role mappings. Returns true for super_admin and legacy admin.
// For DB-overridden permissions, use the Database.HasRolePermission method instead.
func RoleHasPermission(role, permission string) bool {
	if IsDeviceRole(role) || role == RoleHelpdesk {
		return false
	}
	if IsProRole(role) && ProRoleBlocksPermission(permission) {
		return false
	}
	if IsSuperAdminRole(role) {
		return true
	}
	perms, ok := DefaultRolePermissions[role]
	if !ok {
		return false
	}
	return perms[permission]
}

// PanelRoleAllowsPermission reports the default role-side capability inside
// the operator console. User accounts are configurable per panel section, so
// their role ceiling starts open and is narrowed by role_permissions denials;
// the section policy still has to grant the action.
func PanelRoleAllowsPermission(role, permission string) bool {
	if !ValidPermission(permission) {
		return false
	}
	switch role {
	case RoleUser:
		return true
	case RolePro, RoleHelpdesk, RoleDevice:
		return false
	default:
		return RoleHasPermission(role, permission)
	}
}

// ValidPermission returns true if the given string is a recognized permission.
func ValidPermission(p string) bool {
	for _, v := range AllPermissions {
		if v == p {
			return true
		}
	}
	return false
}
