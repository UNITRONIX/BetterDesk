package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/unitronix/betterdesk-server/auth"
	"github.com/unitronix/betterdesk-server/config"
	"github.com/unitronix/betterdesk-server/db"
	"github.com/unitronix/betterdesk-server/peer"
)

func TestAssignUserToOrgAcceptsNumericOrgID(t *testing.T) {
	cfg := config.DefaultConfig()
	database := testSetupDB(t)
	defer database.Close()

	if err := database.CreateOrganization(&db.Organization{
		ID:        "42",
		Name:      "Acme",
		Slug:      "acme",
		CreatedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatal(err)
	}
	user := &db.User{Username: "alice", PasswordHash: "hash", Role: "operator"}
	if err := database.CreateUser(user); err != nil {
		t.Fatal(err)
	}

	cfg.APIPort = 19887
	srv := New(cfg, database, peer.NewMap(), nil, "test")
	if err := srv.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	defer srv.Stop()
	time.Sleep(100 * time.Millisecond)

	body := bytes.NewBufferString(`{"org_id":42,"role":"operator"}`)
	req, err := http.NewRequest("POST", fmt.Sprintf("http://127.0.0.1:%d/api/users/%d/organizations", cfg.APIPort, user.ID), body)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	testAuthReq(req)

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("expected 201 Created, got %d", resp.StatusCode)
	}

	var orgUser db.OrgUser
	if err := json.NewDecoder(resp.Body).Decode(&orgUser); err != nil {
		t.Fatal(err)
	}
	if orgUser.OrgID != "42" || orgUser.ServerUserID != user.ID || orgUser.Role != "operator" {
		t.Fatalf("unexpected org user: %+v", orgUser)
	}
}

func TestListUserOrganizationsIncludesMembershipShape(t *testing.T) {
	cfg := config.DefaultConfig()
	database := testSetupDB(t)
	defer database.Close()

	orgs := []db.Organization{
		{ID: "org-a", Name: "Acme", Slug: "acme", CreatedAt: time.Now().UTC()},
		{ID: "org-b", Name: "Beta", Slug: "beta", CreatedAt: time.Now().UTC()},
	}
	for i := range orgs {
		if err := database.CreateOrganization(&orgs[i]); err != nil {
			t.Fatal(err)
		}
	}

	user := &db.User{Username: "alice", PasswordHash: "hash", Role: "operator"}
	if err := database.CreateUser(user); err != nil {
		t.Fatal(err)
	}
	if _, err := database.LinkUserToOrg("org-a", user.ID, "operator"); err != nil {
		t.Fatal(err)
	}
	if _, err := database.LinkUserToOrg("org-b", user.ID, "admin"); err != nil {
		t.Fatal(err)
	}

	cfg.APIPort = 19888
	srv := New(cfg, database, peer.NewMap(), nil, "test")
	if err := srv.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	defer srv.Stop()
	time.Sleep(100 * time.Millisecond)

	req, err := http.NewRequest("GET", fmt.Sprintf("http://127.0.0.1:%d/api/users/%d/organizations", cfg.APIPort, user.ID), nil)
	if err != nil {
		t.Fatal(err)
	}
	testAuthReq(req)

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d", resp.StatusCode)
	}

	var body struct {
		Organizations []struct {
			ID      string `json:"id"`
			OrgID   string `json:"org_id"`
			Name    string `json:"name"`
			OrgName string `json:"org_name"`
			Role    string `json:"role"`
		} `json:"organizations"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}

	if len(body.Organizations) != 2 {
		t.Fatalf("expected 2 organizations, got %d", len(body.Organizations))
	}
	rolesByOrg := map[string]string{}
	for _, org := range body.Organizations {
		if org.ID == "" || org.OrgID == "" || org.Name == "" || org.OrgName == "" {
			t.Fatalf("missing compatibility fields in org response: %+v", org)
		}
		rolesByOrg[org.OrgID] = org.Role
	}
	if rolesByOrg["org-a"] != "operator" || rolesByOrg["org-b"] != "admin" {
		t.Fatalf("unexpected org roles: %+v", rolesByOrg)
	}
}

func orgListIDs(t *testing.T, resp *http.Response) []string {
	t.Helper()
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list orgs status %d, want 200", resp.StatusCode)
	}
	var body struct {
		Organizations []struct {
			ID string `json:"id"`
		} `json:"organizations"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	ids := make([]string, 0, len(body.Organizations))
	for _, org := range body.Organizations {
		ids = append(ids, org.ID)
	}
	return ids
}

func hasID(ids []string, want string) bool {
	for _, id := range ids {
		if id == want {
			return true
		}
	}
	return false
}

// TestPanelTrustOrgEndpointsEnforceMembership covers the panel-originated
// organization API (GHSA-jg66-x5j7-2m53): the console sends its shared admin
// API key together with a signed panel statement, so Go must authorize the
// operator's own role and organization membership instead of the key's role.
func TestPanelTrustOrgEndpointsEnforceMembership(t *testing.T) {
	cfg := config.DefaultConfig()
	database := testSetupDB(t)
	t.Cleanup(func() { database.Close() })

	for _, org := range []*db.Organization{
		{ID: "org-a", Name: "Acme", Slug: "acme", CreatedAt: time.Now().UTC()},
		{ID: "org-b", Name: "Beta", Slug: "beta", CreatedAt: time.Now().UTC()},
	} {
		if err := database.CreateOrganization(org); err != nil {
			t.Fatal(err)
		}
	}

	operator := &db.User{Username: "operator-org", PasswordHash: "hash", Role: auth.RoleOperator}
	superAdmin := &db.User{Username: "super-org", PasswordHash: "hash", Role: auth.RoleSuperAdmin}
	globalAdmin := &db.User{Username: "global-org", PasswordHash: "hash", Role: auth.RoleGlobalAdmin}
	for _, user := range []*db.User{operator, superAdmin, globalAdmin} {
		if err := database.CreateUser(user); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := database.LinkUserToOrg("org-a", operator.ID, "operator"); err != nil {
		t.Fatal(err)
	}

	cfg.APIPort = 20901
	srv := New(cfg, database, peer.NewMap(), nil, "1.0.0-test")
	srv.SetPanelTrustSecret(testPanelSecret)
	if err := srv.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { srv.Stop() })
	time.Sleep(120 * time.Millisecond)
	base := fmt.Sprintf("http://127.0.0.1:%d", cfg.APIPort)

	do := func(method, path, subject, role, nonce string, body []byte) *http.Response {
		req := panelTrustRequest(t, method, base+path, path, subject, role, nonce, body)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}

	// Operator (member of org-a only) lists only their organization.
	ids := orgListIDs(t, do(http.MethodGet, "/api/org", "operator-org", auth.RoleOperator, "org-list-op-1", nil))
	if len(ids) != 1 || ids[0] != "org-a" {
		t.Fatalf("operator list = %v, want [org-a]", ids)
	}

	// Super admin and global admin see every organization.
	for _, tc := range []struct{ subject, role, nonce string }{
		{"super-org", auth.RoleSuperAdmin, "org-list-sa-1"},
		{"global-org", auth.RoleGlobalAdmin, "org-list-ga-1"},
	} {
		resp := do(http.MethodGet, "/api/org", tc.subject, tc.role, tc.nonce, nil)
		ids := orgListIDs(t, resp)
		if !hasID(ids, "org-a") || !hasID(ids, "org-b") {
			t.Fatalf("%s list = %v, want both orgs", tc.subject, ids)
		}
	}

	// Operator may read their own organization ...
	if resp := do(http.MethodGet, "/api/org/org-a", "operator-org", auth.RoleOperator, "org-get-op-own", nil); resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		t.Fatalf("operator own org status %d, want 200", resp.StatusCode)
	} else {
		resp.Body.Close()
	}

	// ... but not another organization's details, settings, or device roster.
	for _, path := range []string{"/api/org/org-b", "/api/org/org-b/settings", "/api/org/org-b/devices", "/api/org/org-b/address-book", "/api/org/org-b/peer-credentials"} {
		resp := do(http.MethodGet, path, "operator-org", auth.RoleOperator, "org-get-denied-"+path, nil)
		resp.Body.Close()
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("operator GET %s status %d, want 403", path, resp.StatusCode)
		}
	}

	// Operator cannot assign or remove devices in an organization they do not belong to.
	resp := do(http.MethodPost, "/api/org/org-b/devices", "operator-org", auth.RoleOperator, "org-assign-denied", []byte(`{"device_id":"100000001"}`))
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("operator assign foreign org status %d, want 403", resp.StatusCode)
	}
	resp = do(http.MethodDelete, "/api/org/org-b/devices/100000001", "operator-org", auth.RoleOperator, "org-unassign-denied", nil)
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("operator unassign foreign org status %d, want 403", resp.StatusCode)
	}

	// Global admin keeps full access.
	if resp := do(http.MethodGet, "/api/org/org-b/settings", "global-org", auth.RoleGlobalAdmin, "org-get-ga", nil); resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		t.Fatalf("global admin foreign settings status %d, want 200", resp.StatusCode)
	} else {
		resp.Body.Close()
	}
}
