package api

import (
	"net/http"
	"net/http/httptest"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/unitronix/betterdesk-server/audit"
	"github.com/unitronix/betterdesk-server/auth"
	"github.com/unitronix/betterdesk-server/db"
	"github.com/unitronix/betterdesk-server/routereg"
)

func TestHelpdeskAccountsPermissionMatrix(t *testing.T) {
	srv, _ := panelGroupTestServer(t, 0)
	groups := srv.db.(db.CompanyGroupStore)
	accounts := srv.db.(db.CompanyAccountStore)
	g := &db.CompanyGroup{Slug: "accounts", Name: "Company", AccountSeatLimit: 1}
	if err := groups.CreateCompanyGroup(g, ""); err != nil {
		t.Fatal(err)
	}
	srv.SetAuditLogger(audit.NewLogger(""))
	for _, role := range []string{auth.RoleAdmin, auth.RoleUser, auth.RoleHelpdesk, auth.RolePro} {
		createIdentityUser(t, srv, "matrix-"+role, "pw-123456", role)
	}
	user, _ := srv.db.GetUser("matrix-user")
	policies := srv.db.(db.PanelAccessStore)
	for _, level := range []string{"none", "read", "write"} {
		if err := policies.SetPanelAccessPolicies("user", db.UserPolicyID(user), []db.PanelAccessPolicy{{ResourceKey: "users", AccessLevel: level}}); err != nil {
			t.Fatal(err)
		}
		for _, method := range []string{"GET", "POST"} {
			handler := srv.requirePermission(auth.PermUserView, srv.handleHelpdeskAccounts)
			body := ""
			want := 200
			if method == "POST" {
				handler = srv.requirePermission(auth.PermUserCreate, srv.handleHelpdeskAccountCreate)
				body = `{"company_guid":"` + g.GUID + `","first_name":"A","last_name":"B","email":"` + level + `@example.test","password":"initial-123"}`
				want = 201
			}
			if level == "none" || (method == "POST" && level == "read") {
				want = 403
			}
			res := httptest.NewRecorder()
			handler(res, pathRequest(method, "/api/panel/helpdesk-accounts?company_guid="+g.GUID, "matrix-user", auth.RoleUser, body, ""))
			if res.Code != want {
				t.Fatalf("%s %s: %d %s", level, method, res.Code, res.Body.String())
			}
		}
	}
	body := `{"company_guid":"` + g.GUID + `","first_name":"A","last_name":"B","email":"over@example.test","password":"initial-123","allow_over_limit":true,"company_role":"manager"}`
	res := httptest.NewRecorder()
	srv.requirePermission(auth.PermUserCreate, srv.handleHelpdeskAccountCreate)(res, pathRequest("POST", "/api/panel/helpdesk-accounts", "matrix-user", auth.RoleUser, body, ""))
	if res.Code != 403 {
		t.Fatalf("user override: %d", res.Code)
	}
	res = httptest.NewRecorder()
	srv.requirePermission(auth.PermUserCreate, srv.handleHelpdeskAccountCreate)(res, pathRequest("POST", "/api/panel/helpdesk-accounts", "matrix-admin", auth.RoleAdmin, body, ""))
	if res.Code != 201 || strings.Contains(res.Body.String(), "initial-123") {
		t.Fatalf("admin override: %d %s", res.Code, res.Body.String())
	}
	events := srv.auditLog.RecentByAction(audit.ActionHelpdeskAccountOverSeatLimit, 10)
	if len(events) != 1 || events[0].Actor != "matrix-admin" || events[0].Details["count"] != "2" || events[0].Details["limit"] != "1" {
		t.Fatalf("override audit: %+v", events)
	}
	for _, event := range srv.auditLog.Recent(10) {
		for key, value := range event.Details {
			if strings.Contains(key, "password") || strings.Contains(value, "initial-123") || strings.Contains(value, "@example.test") {
				t.Fatal("secret in account audit")
			}
		}
	}
	list, _ := accounts.ListCompanyAccounts(g.GUID)
	if len(list) != 2 {
		t.Fatalf("accounts count: %d", len(list))
	}
	id := strconv.FormatInt(list[0].UserID, 10)
	res = httptest.NewRecorder()
	srv.requirePermission(auth.PermUserEdit, srv.handleHelpdeskAccountReset)(res, pathRequest("POST", "/api/panel/helpdesk-accounts/"+id+"/reset-password", "matrix-admin", auth.RoleAdmin, `{"password":"reset-12345"}`, id))
	if res.Code != 200 {
		t.Fatalf("reset: %d %s", res.Code, res.Body.String())
	}
}
func TestPanelRouteClassesRejectHelpdeskAndPro(t *testing.T) {
	srv, _ := panelGroupTestServer(t, 0)
	rs := routereg.New(http.NewServeMux())
	srv.registerAPIRoutes(rs)
	params := regexp.MustCompile(`\{[^}]+\}`)
	for _, entry := range rs.Entries() {
		if entry.Class != routereg.ClassPanel && entry.Class != routereg.ClassAdmin {
			continue
		}
		for _, role := range []string{auth.RoleHelpdesk, auth.RolePro, "unknown"} {
			t.Run(role+" "+entry.Pattern, func(t *testing.T) {
				method := entry.Method
				if method == "" {
					method = "GET"
				}
				path := params.ReplaceAllString(entry.Path, "1")
				res := httptest.NewRecorder()
				rs.Mux().ServeHTTP(res, pathRequest(method, path, "restricted", role, `{}`, ""))
				if res.Code != 403 && res.Code != 404 {
					t.Fatalf("restricted route: %d %s", res.Code, res.Body.String())
				}
			})
		}
	}
}
