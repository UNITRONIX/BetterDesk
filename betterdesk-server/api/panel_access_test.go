package api

// HTTP matrix for the Next 4.0 account model (package 1, stage 2): who may read
// and write panel access policies, what a User account's 0/1/2 levels actually
// unlock, and which account mutations the role boundary refuses.

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/unitronix/betterdesk-server/auth"
)

func pathRequest(method, target, username, role, body, id string) *http.Request {
	var req *http.Request
	if body == "" {
		req = httptest.NewRequest(method, target, nil)
	} else {
		req = httptest.NewRequest(method, target, strings.NewReader(body))
	}
	ctx := context.WithValue(req.Context(), ctxKeyUsername, username)
	ctx = context.WithValue(ctx, ctxKeyRole, role)
	req = req.WithContext(ctx)
	if id != "" {
		req.SetPathValue("id", id)
	}
	return req
}

func TestAccountMigrationSummaryEndpoint(t *testing.T) {
	srv, _ := panelGroupTestServer(t, 19991)
	createIdentityUser(t, srv, "migration-plain", "pw-123456", auth.RoleAdmin)

	// The route is gated by perm:user.edit; call it through the same wrapper.
	handler := srv.requirePermission(auth.PermUserEdit, srv.handleAccountMigrationSummary)

	admin := httptest.NewRecorder()
	handler(admin, pathRequest(http.MethodGet, "/api/panel/access/migration", "migration-plain", auth.RoleAdmin, "", ""))
	if admin.Code != http.StatusOK {
		t.Fatalf("admin status = %d, body = %s", admin.Code, admin.Body.String())
	}
	summary := decodeBody(t, admin)
	data, _ := summary["data"].(map[string]any)
	if data == nil || data["version"] == nil {
		t.Fatalf("migration summary has no version: %#v", summary)
	}

	// A User account without the users area cannot read the summary.
	createIdentityUser(t, srv, "migration-user", "pw-123456", auth.RoleUser)
	user := httptest.NewRecorder()
	handler(user, pathRequest(http.MethodGet, "/api/panel/access/migration", "migration-user", auth.RoleUser, "", ""))
	if user.Code != http.StatusForbidden {
		t.Fatalf("user status = %d, want 403", user.Code)
	}
}

func TestPanelUserAccessPutIsAdminOnly(t *testing.T) {
	srv, _ := panelGroupTestServer(t, 19992)
	target := createIdentityUser(t, srv, "policy-target", "pw-123456", auth.RoleUser)
	createIdentityUser(t, srv, "policy-admin", "pw-123456", auth.RoleAdmin)
	createIdentityUser(t, srv, "policy-editor", "pw-123456", auth.RoleUser)

	handler := srv.requirePanelAdmin(srv.handlePanelUserAccessPut)
	body := `{"sections":[{"resource_key":"devices","access_level":"write"}]}`
	id := strconv.FormatInt(target.ID, 10)

	// A User with users-write may not rewrite policies: the route is admin-only,
	// independent of the account's own levels.
	editor := httptest.NewRecorder()
	handler(editor, pathRequest(http.MethodPut, "/api/panel/access/users/"+id, "policy-editor", auth.RoleUser, body, id))
	if editor.Code != http.StatusForbidden {
		t.Fatalf("user status = %d, want 403", editor.Code)
	}

	admin := httptest.NewRecorder()
	handler(admin, pathRequest(http.MethodPut, "/api/panel/access/users/"+id, "policy-admin", auth.RoleAdmin, body, id))
	if admin.Code != http.StatusOK {
		t.Fatalf("admin status = %d, body = %s", admin.Code, admin.Body.String())
	}
}

func TestPanelUserAccessPutRejectsNonUserTarget(t *testing.T) {
	srv, _ := panelGroupTestServer(t, 19993)
	adminTarget := createIdentityUser(t, srv, "put-admin-target", "pw-123456", auth.RoleAdmin)
	id := strconv.FormatInt(adminTarget.ID, 10)

	rec := httptest.NewRecorder()
	srv.handlePanelUserAccessPut(rec, pathRequest(http.MethodPut, "/api/panel/access/users/"+id,
		"put-caller", auth.RoleAdmin, `{"sections":[]}`, id))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "Only User accounts") {
		t.Fatalf("unexpected body: %s", rec.Body.String())
	}
}

func TestPanelUserAccessPutRejectsInvalidPolicies(t *testing.T) {
	srv, _ := panelGroupTestServer(t, 19994)
	target := createIdentityUser(t, srv, "invalid-target", "pw-123456", auth.RoleUser)
	id := strconv.FormatInt(target.ID, 10)

	cases := map[string]string{
		"unknown key": `{"sections":[{"resource_key":"nope","access_level":"read"}]}`,
		"duplicate":   `{"sections":[{"resource_key":"devices","access_level":"read"},{"resource_key":"devices","access_level":"write"}]}`,
		"bad level":   `{"sections":[{"resource_key":"devices","access_level":"full"}]}`,
	}
	for name, body := range cases {
		rec := httptest.NewRecorder()
		srv.handlePanelUserAccessPut(rec, pathRequest(http.MethodPut, "/api/panel/access/users/"+id,
			"invalid-caller", auth.RoleAdmin, body, id))
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s: status = %d, want 400 (body %s)", name, rec.Code, rec.Body.String())
		}
	}
}

func TestPanelUserAccessPolicyEnforcedPerLevel(t *testing.T) {
	srv, _ := panelGroupTestServer(t, 19995)
	target := createIdentityUser(t, srv, "level-user", "pw-123456", auth.RoleUser)
	id := strconv.FormatInt(target.ID, 10)

	// devices=write, tickets=read, everything else none.
	put := `{"sections":[{"resource_key":"devices","access_level":"write"},{"resource_key":"tickets","access_level":"read"}]}`
	rec := httptest.NewRecorder()
	srv.handlePanelUserAccessPut(rec, pathRequest(http.MethodPut, "/api/panel/access/users/"+id,
		"level-admin", auth.RoleAdmin, put, id))
	if rec.Code != http.StatusOK {
		t.Fatalf("put status = %d, body = %s", rec.Code, rec.Body.String())
	}

	okHandler := func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	}
	gate := func(perm string) http.HandlerFunc { return srv.requirePermission(perm, okHandler) }

	type check struct {
		perm, path, method string
		allowed            bool
	}
	for _, tc := range []check{
		{auth.PermDeviceView, "/api/peers", http.MethodGet, true},
		{auth.PermDeviceEdit, "/api/peers/1", http.MethodPut, true},
		{auth.PermHelpdeskRead, "/api/tickets/1", http.MethodGet, true},
		{auth.PermHelpdeskWrite, "/api/tickets/1/comments", http.MethodPost, false},
		{auth.PermServerConfig, "/api/settings/system", http.MethodGet, false},
		{auth.PermUserView, "/api/users", http.MethodGet, false},
	} {
		req := pathRequest(tc.method, tc.path, "level-user", auth.RoleUser, "", "")
		rec := httptest.NewRecorder()
		gate(tc.perm)(rec, req)
		want := http.StatusOK
		if !tc.allowed {
			want = http.StatusForbidden
		}
		if rec.Code != want {
			t.Errorf("%s %s as level-user: status = %d, want %d (body %s)",
				tc.method, tc.path, rec.Code, want, rec.Body.String())
		}
	}

	// The read-back reflects exactly what was stored.
	get := httptest.NewRecorder()
	srv.handlePanelUserAccessGet(get, pathRequest(http.MethodGet, "/api/panel/access/users/"+id,
		"level-admin", auth.RoleAdmin, "", id))
	if get.Code != http.StatusOK {
		t.Fatalf("get status = %d, body = %s", get.Code, get.Body.String())
	}
	data, _ := decodeBody(t, get)["data"].(map[string]any)
	sections, _ := data["sections"].([]any)
	levels := map[string]string{}
	for _, raw := range sections {
		p, _ := raw.(map[string]any)
		levels[p["resource_key"].(string)] = p["access_level"].(string)
	}
	if levels["devices"] != "write" || levels["tickets"] != "read" {
		t.Fatalf("stored levels = %#v", levels)
	}
}

func TestPanelAccessEffectiveIsSelfOrSuperAdminOnly(t *testing.T) {
	srv, _ := panelGroupTestServer(t, 19996)
	createIdentityUser(t, srv, "effective-other", "pw-123456", auth.RoleUser)
	createIdentityUser(t, srv, "effective-self", "pw-123456", auth.RoleUser)
	createIdentityUser(t, srv, "effective-admin", "pw-123456", auth.RoleSuperAdmin)

	self := httptest.NewRecorder()
	srv.handlePanelAccessEffective(self, pathRequest(http.MethodGet, "/api/panel/access/effective",
		"effective-self", auth.RoleUser, "", ""))
	if self.Code != http.StatusOK {
		t.Fatalf("self status = %d, body = %s", self.Code, self.Body.String())
	}

	otherAccount := httptest.NewRecorder()
	srv.handlePanelAccessEffective(otherAccount, pathRequest(http.MethodGet, "/api/panel/access/effective?username=effective-other",
		"effective-self", auth.RoleUser, "", ""))
	if otherAccount.Code != http.StatusForbidden {
		t.Fatalf("cross-account status = %d, want 403", otherAccount.Code)
	}

	adminReads := httptest.NewRecorder()
	srv.handlePanelAccessEffective(adminReads, pathRequest(http.MethodGet, "/api/panel/access/effective?username=effective-other",
		"effective-admin", auth.RoleSuperAdmin, "", ""))
	if adminReads.Code != http.StatusOK {
		t.Fatalf("super admin status = %d, want 200", adminReads.Code)
	}

	// Pro and helpdesk accounts are not console accounts at all.
	for _, role := range []string{auth.RolePro, auth.RoleHelpdesk} {
		rec := httptest.NewRecorder()
		srv.handlePanelAccessEffective(rec, pathRequest(http.MethodGet, "/api/panel/access/effective",
			"effective-self", role, "", ""))
		if rec.Code != http.StatusForbidden {
			t.Errorf("%s status = %d, want 403", role, rec.Code)
		}
	}
}

func TestUserCannotModifyNonHelpdeskAccounts(t *testing.T) {
	srv, _ := panelGroupTestServer(t, 19997)
	adminTarget := createIdentityUser(t, srv, "boundary-admin", "pw-123456", auth.RoleAdmin)
	userTarget := createIdentityUser(t, srv, "boundary-user", "pw-123456", auth.RoleUser)
	helpdeskTarget := createIdentityUser(t, srv, "boundary-helpdesk", "pw-123456", auth.RoleHelpdesk)
	createIdentityUser(t, srv, "boundary-editor", "pw-123456", auth.RoleUser)

	adminID := strconv.FormatInt(adminTarget.ID, 10)
	userID := strconv.FormatInt(userTarget.ID, 10)
	helpdeskID := strconv.FormatInt(helpdeskTarget.ID, 10)

	// Update, delete and password reset against an admin or plain User account
	// are refused before any body is read.
	update := httptest.NewRecorder()
	srv.handleUpdateUser(update, pathRequest(http.MethodPut, "/api/users/"+adminID,
		"boundary-editor", auth.RoleUser, `{"role":"admin"}`, adminID))
	if update.Code != http.StatusForbidden || !strings.Contains(update.Body.String(), "Cannot modify this account") {
		t.Errorf("update admin: status = %d, body = %s", update.Code, update.Body.String())
	}

	del := httptest.NewRecorder()
	srv.handleDeleteUser(del, pathRequest(http.MethodDelete, "/api/users/"+userID,
		"boundary-editor", auth.RoleUser, "", userID))
	if del.Code != http.StatusForbidden || !strings.Contains(del.Body.String(), "Cannot modify this account") {
		t.Errorf("delete user: status = %d, body = %s", del.Code, del.Body.String())
	}

	reset := httptest.NewRecorder()
	srv.handleResetUserPassword(reset, pathRequest(http.MethodPost, "/api/users/"+adminID+"/reset-password",
		"boundary-editor", auth.RoleUser, `{"newPassword":"new-password-123"}`, adminID))
	if reset.Code != http.StatusForbidden || !strings.Contains(reset.Body.String(), "Cannot modify this account") {
		t.Errorf("reset admin: status = %d, body = %s", reset.Code, reset.Body.String())
	}

	// The same caller may update a helpdesk account: the guard passes.
	helpdesk := httptest.NewRecorder()
	srv.handleUpdateUser(helpdesk, pathRequest(http.MethodPut, "/api/users/"+helpdeskID,
		"boundary-editor", auth.RoleUser, `{"role":"helpdesk"}`, helpdeskID))
	if helpdesk.Code != http.StatusOK {
		t.Fatalf("helpdesk update status = %d, body = %s", helpdesk.Code, helpdesk.Body.String())
	}
}

func TestCreateUserRoleBoundary(t *testing.T) {
	srv, _ := panelGroupTestServer(t, 19998)
	createIdentityUser(t, srv, "creator-user", "pw-123456", auth.RoleUser)
	createIdentityUser(t, srv, "creator-admin", "pw-123456", auth.RoleAdmin)

	// A User may create helpdesk accounts only.
	rec := httptest.NewRecorder()
	srv.handleCreateUser(rec, pathRequest(http.MethodPost, "/api/users",
		"creator-user", auth.RoleUser, `{"username":"new-helpdesk","password":"pw-123456","role":"helpdesk"}`, ""))
	if rec.Code != http.StatusCreated {
		t.Fatalf("helpdesk create status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if body := decodeBody(t, rec); body["role"] != auth.RoleHelpdesk {
		t.Fatalf("created role = %#v", body["role"])
	}

	for _, role := range []string{"user", "admin", "pro"} {
		rec := httptest.NewRecorder()
		srv.handleCreateUser(rec, pathRequest(http.MethodPost, "/api/users",
			"creator-user", auth.RoleUser, `{"username":"escalation-`+role+`","password":"pw-123456","role":"`+role+`"}`, ""))
		if rec.Code != http.StatusForbidden {
			t.Errorf("create %s as User: status = %d, want 403", role, rec.Code)
		}
	}

	// An omitted role defaults to User, which the same boundary then refuses.
	rec = httptest.NewRecorder()
	srv.handleCreateUser(rec, pathRequest(http.MethodPost, "/api/users",
		"creator-user", auth.RoleUser, `{"username":"default-role-user","password":"pw-123456"}`, ""))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("default-role create status = %d, want 403", rec.Code)
	}

	// An administrator is not restricted by this guard.
	rec = httptest.NewRecorder()
	srv.handleCreateUser(rec, pathRequest(http.MethodPost, "/api/users",
		"creator-admin", auth.RoleAdmin, `{"username":"admin-made-user","password":"pw-123456","role":"user"}`, ""))
	if rec.Code != http.StatusCreated {
		t.Fatalf("admin create status = %d, body = %s", rec.Code, rec.Body.String())
	}
}

func TestFreshUserStartsWithNoAccess(t *testing.T) {
	srv, _ := panelGroupTestServer(t, 19999)
	fresh := createIdentityUser(t, srv, "fresh-user", "pw-123456", auth.RoleUser)
	other := createIdentityUser(t, srv, "fresh-other", "pw-123456", auth.RoleUser)
	admin := createIdentityUser(t, srv, "fresh-admin", "pw-123456", auth.RoleSuperAdmin)

	// A brand-new User inherits nothing: every area starts at level none.
	levels, _, err := srv.userPanelAccess(fresh)
	if err != nil {
		t.Fatal(err)
	}
	for area, level := range levels {
		if level != 0 {
			t.Fatalf("fresh user holds %s level %d; a new User must start with no access", area, level)
		}
	}

	// Administrators see every area at write level.
	adminLevels, _, err := srv.userPanelAccess(admin)
	if err != nil {
		t.Fatal(err)
	}
	if len(adminLevels) != len(auth.PanelSections) {
		t.Fatalf("admin has %d levels, want %d", len(adminLevels), len(auth.PanelSections))
	}
	for area, level := range adminLevels {
		if level != 2 {
			t.Fatalf("admin %s level = %d, want 2", area, level)
		}
	}

	// Policies are keyed per account: writing one leaves the other untouched.
	freshID := strconv.FormatInt(fresh.ID, 10)
	rec := httptest.NewRecorder()
	srv.handlePanelUserAccessPut(rec, pathRequest(http.MethodPut, "/api/panel/access/users/"+freshID,
		"fresh-admin", auth.RoleAdmin, `{"sections":[{"resource_key":"devices","access_level":"read"}]}`, freshID))
	if rec.Code != http.StatusOK {
		t.Fatalf("put status = %d, body = %s", rec.Code, rec.Body.String())
	}
	freshLevels, _, err := srv.userPanelAccess(fresh)
	if err != nil {
		t.Fatal(err)
	}
	if freshLevels["devices"] != 1 {
		t.Fatalf("devices level = %d, want 1", freshLevels["devices"])
	}
	otherLevels, _, err := srv.userPanelAccess(other)
	if err != nil {
		t.Fatal(err)
	}
	if otherLevels["devices"] != 0 {
		t.Fatalf("other account leaked devices level %d", otherLevels["devices"])
	}
}
func TestPanelUserRolePermissionMatrixCapsSectionAccess(t *testing.T) {
	srv, _ := panelGroupTestServer(t, 19999)
	target := createIdentityUser(t, srv, "matrix-capped-user", "pw-123456", auth.RoleUser)
	id := strconv.FormatInt(target.ID, 10)
	rec := httptest.NewRecorder()
	srv.handlePanelUserAccessPut(rec, pathRequest(http.MethodPut, "/api/panel/access/users/"+id,
		"matrix-admin", auth.RoleAdmin, `{"sections":[{"resource_key":"devices","access_level":"write"}]}`, id))
	if rec.Code != http.StatusOK {
		t.Fatalf("put status = %d, body = %s", rec.Code, rec.Body.String())
	}
	okHandler := func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	}
	check := func(perm, method, path string) int {
		req := pathRequest(method, path, "matrix-capped-user", auth.RoleUser, "", "")
		rec := httptest.NewRecorder()
		srv.requirePermission(perm, okHandler)(rec, req)
		return rec.Code
	}
	if code := check(auth.PermDeviceEdit, http.MethodPut, "/api/peers/1"); code != http.StatusOK {
		t.Fatalf("device.edit before denial = %d", code)
	}
	if err := srv.db.SetRolePermission(auth.RoleUser, auth.PermDeviceEdit, false); err != nil {
		t.Fatal(err)
	}
	if code := check(auth.PermDeviceEdit, http.MethodPut, "/api/peers/1"); code != http.StatusForbidden {
		t.Fatalf("device.edit after matrix denial = %d, want 403", code)
	}
	if code := check(auth.PermDeviceView, http.MethodGet, "/api/peers"); code != http.StatusOK {
		t.Fatalf("device.view should remain available, got %d", code)
	}
	if err := srv.db.DeleteRolePermission(auth.RoleUser, auth.PermDeviceEdit); err != nil {
		t.Fatal(err)
	}
	if code := check(auth.PermDeviceEdit, http.MethodPut, "/api/peers/1"); code != http.StatusOK {
		t.Fatalf("device.edit after restoring matrix = %d", code)
	}
}
