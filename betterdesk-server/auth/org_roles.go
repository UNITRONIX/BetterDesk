package auth

// Organization roles are scoped to a single organization. They intentionally
// share names with some server roles (admin, operator, user) in the database,
// but are evaluated only through this file and never through server-role
// helpers such as IsSuperAdminRole or HasPermission.
const (
	OrgRoleOwner    = "owner"
	OrgRoleAdmin    = "admin"
	OrgRoleOperator = "operator"
	OrgRoleUser     = "user"
)

// ValidOrgRole reports whether role is a known organization role.
func ValidOrgRole(role string) bool {
	switch role {
	case OrgRoleOwner, OrgRoleAdmin, OrgRoleOperator, OrgRoleUser:
		return true
	default:
		return false
	}
}

// OrgRoleLevel ranks organization roles. Higher is more authority within the
// organization only.
func OrgRoleLevel(role string) int {
	switch role {
	case OrgRoleOwner:
		return 4
	case OrgRoleAdmin:
		return 3
	case OrgRoleOperator:
		return 2
	case OrgRoleUser:
		return 1
	default:
		return 0
	}
}

var orgRolePermissions = map[string]map[string]bool{
	OrgRoleUser: buildPermMap([]string{
		PermDeviceView, PermCDAPView, PermRemoteTargetView,
		PermChatAccess, PermHelpdeskRead, PermMetricsView,
	}),
	OrgRoleOperator: buildPermMap([]string{
		PermDeviceView, PermDeviceConnect, PermDeviceEdit, PermDeviceConnectionMode,
		PermCDAPView, PermCDAPCommand, PermMeshPower,
		PermRemoteTargetView, PermRemoteTargetConnect, PermRemoteTargetTest,
		PermOrgManageDevices, PermChatAccess,
		PermHelpdeskRead, PermHelpdeskWrite, PermAuditView, PermMetricsView,
	}),
	OrgRoleAdmin: buildPermMap([]string{
		PermDeviceView, PermDeviceConnect, PermDeviceEdit, PermDeviceDelete, PermDeviceBan,
		PermDeviceChangeID, PermDeviceConnectionMode,
		PermCDAPView, PermCDAPCommand, PermCDAPTerminal, PermCDAPFiles,
		PermMeshTerminal, PermMeshFiles, PermMeshPower,
		PermRemoteTargetView, PermRemoteTargetConnect, PermRemoteTargetTest,
		PermOrgEdit, PermOrgManageUsers, PermOrgManageDevices,
		PermChatAccess, PermHelpdeskRead, PermHelpdeskWrite,
		PermAuditView, PermMetricsView,
	}),
	OrgRoleOwner: buildPermMap([]string{
		PermDeviceView, PermDeviceConnect, PermDeviceEdit, PermDeviceDelete, PermDeviceBan,
		PermDeviceChangeID, PermDeviceConnectionMode,
		PermCDAPView, PermCDAPCommand, PermCDAPTerminal, PermCDAPFiles,
		PermMeshTerminal, PermMeshFiles, PermMeshPower,
		PermRemoteTargetView, PermRemoteTargetConnect, PermRemoteTargetTest,
		PermOrgEdit, PermOrgManageUsers, PermOrgManageDevices,
		PermChatAccess, PermHelpdeskRead, PermHelpdeskWrite,
		PermAuditView, PermMetricsView,
	}),
}

// OrgRoleHasPermission reports whether the organization role grants perm.
// Server-only permissions (server.*, user.*, org.create/delete, cluster.*,
// billing.*) are intentionally absent from every organization role.
func OrgRoleHasPermission(role, perm string) bool {
	if perms := orgRolePermissions[role]; perms != nil {
		return perms[perm]
	}
	return false
}

// OrgRoleSatisfiesServerRole maps the legacy route-level role gates that were
// used on device endpoints (viewer/operator). It never grants admin-level or
// server-level requirements.
func OrgRoleSatisfiesServerRole(orgRole, requiredRole string) bool {
	switch requiredRole {
	case RoleViewer:
		return OrgRoleLevel(orgRole) >= OrgRoleLevel(OrgRoleUser)
	case RoleOperator:
		return OrgRoleLevel(orgRole) >= OrgRoleLevel(OrgRoleOperator)
	default:
		return false
	}
}
