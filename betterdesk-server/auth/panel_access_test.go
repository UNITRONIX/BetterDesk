package auth

import "testing"

func TestNextAccountRoleMapping(t *testing.T) {
	tests := []struct{ from, want string }{
		{RoleSuperAdmin, RoleAdmin},
		{RoleServerAdmin, RoleAdmin},
		{RoleGlobalAdmin, RoleAdmin},
		{RoleAdmin, RoleAdmin},
		{RoleOperator, RoleUser},
		{RoleViewer, RoleUser},
		{RoleGuestIssuer, RoleUser},
		// The new types are fixed points; unknown values pass through untouched.
		{RoleUser, RoleUser},
		{RolePro, RolePro},
		{RoleHelpdesk, RoleHelpdesk},
		{"something-else", "something-else"},
	}
	for _, tt := range tests {
		if got := NextAccountRole(tt.from); got != tt.want {
			t.Errorf("NextAccountRole(%q) = %q, want %q", tt.from, got, tt.want)
		}
	}
}

func TestIsPanelAccountRole(t *testing.T) {
	for _, role := range []string{RoleAdmin, RoleUser, RoleSuperAdmin, RoleServerAdmin,
		RoleGlobalAdmin, RoleOperator, RoleViewer, RoleGuestIssuer} {
		if !IsPanelAccountRole(role) {
			t.Errorf("IsPanelAccountRole(%q) = false, want true", role)
		}
	}
	// Pro is API-only, helpdesk is a separate account type, device is a transport
	// credential: none of them may act in the operator console.
	for _, role := range []string{RolePro, RoleHelpdesk, RoleDevice, "", "not-a-role"} {
		if IsPanelAccountRole(role) {
			t.Errorf("IsPanelAccountRole(%q) = true, want false", role)
		}
	}
}

func TestSectionForRequest(t *testing.T) {
	tests := []struct{ path, permission, want string }{
		{"/api/panel/access/users/7", PermUserView, "users"},
		{"/api/access/effective", PermUserView, "users"},
		{"/api/users/12", PermUserEdit, "users"},
		{"/api/panel/tickets/3/comments", PermHelpdeskWrite, "tickets"},
		{"/api/ticket-attachments/9", PermHelpdeskRead, "tickets"},
		{"/api/peers", PermDeviceView, "devices"},
		{"/api/panel/strategies/assign", PermDeviceEdit, "strategies"},
		{"/api/settings/system", PermServerConfig, "settings"},
		// Unknown path: the permission family decides. PermServerConfig first
		// appears as the automation area's write permission.
		{"/api/somewhere/else", PermHelpdeskWrite, "tickets"},
		{"/api/somewhere/else", PermServerConfig, "automation"},
		{"", PermDeviceView, "dashboard"},
	}
	for _, tt := range tests {
		if got := SectionForRequest(tt.path, tt.permission); got != tt.want {
			t.Errorf("SectionForRequest(%q, %q) = %q, want %q", tt.path, tt.permission, got, tt.want)
		}
	}
}

func TestSectionAllowsPermissionLevels(t *testing.T) {
	// Level 0 grants nothing, not even a read of the area's own permission.
	if SectionAllowsPermission("devices", PermDeviceView, 0, false) {
		t.Error("level none must deny device.view")
	}
	if SectionAllowsPermission("tickets", PermHelpdeskRead, 0, false) {
		t.Error("level none must deny helpdesk.read")
	}
	// Read level: only the area's read permission on a read request.
	if !SectionAllowsPermission("devices", PermDeviceView, 1, false) {
		t.Error("level read must allow device.view")
	}
	if SectionAllowsPermission("devices", PermDeviceEdit, 1, false) {
		t.Error("level read must not allow device.edit")
	}
	if SectionAllowsPermission("devices", PermDeviceView, 1, true) {
		t.Error("a write request must never be satisfied below write level")
	}
	// Write level: reads and writes of the area's own permissions.
	if !SectionAllowsPermission("devices", PermDeviceEdit, 2, false) {
		t.Error("level write must allow device.edit")
	}
	if !SectionAllowsPermission("tickets", PermHelpdeskWrite, 2, true) {
		t.Error("level write must allow helpdesk.write on a write request")
	}
	// A permission from another area never leaks through, whatever the level.
	if SectionAllowsPermission("devices", PermHelpdeskRead, 2, false) {
		t.Error("device write level must not grant helpdesk.read")
	}
	if SectionAllowsPermission("tickets", PermDeviceView, 2, false) {
		t.Error("ticket write level must not grant device.view")
	}
	// Invalid permissions and unknown sections deny.
	if SectionAllowsPermission("devices", "not.a.permission", 2, false) {
		t.Error("an invalid permission must be denied")
	}
	if SectionAllowsPermission("nonexistent-area", PermDeviceView, 2, false) {
		t.Error("an unknown section must be denied")
	}
}