package clientpanel

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/unitronix/betterdesk-server/db"
)

func makeManager(t *testing.T, database *db.SQLiteDB) *db.CompanyAccount {
	t.Helper()
	user, err := database.GetUser("customer")
	if err != nil {
		t.Fatal(err)
	}
	a, err := database.GetCompanyAccount(user.ID)
	if err != nil {
		t.Fatal(err)
	}
	a.FirstName, a.LastName, a.Email, a.CompanyRole = "Company", "Manager", "manager@example.test", "manager"
	if err := database.UpdateCompanyAccount(&db.CompanyAccountInput{CompanyAccount: *a}); err != nil {
		t.Fatal(err)
	}
	return a
}
func TestCompanyAccountSelfServiceAndIDOR(t *testing.T) {
	database := newTestDatabase(t)
	manager := makeManager(t, database)
	server := newTestServer(t, database, "acme")
	csrf, cookies := login(t, server, "customer", "pw-123456")
	_, otherCookies := login(t, server, "customer2", "pw-123456")
	if res := doRequest(t, server, "GET", "/api/helpdesk/company/accounts", "", otherCookies, "", nil); res.Code != 403 {
		t.Fatalf("non-manager: %d", res.Code)
	}
	body := `{"first_name":"A","last_name":"B","email":"new@example.test","password":"initial-123"}`
	created := doRequest(t, server, "POST", "/api/helpdesk/company/accounts", body, cookies, csrf, nil)
	if created.Code != 201 {
		t.Fatalf("create: %d %s", created.Code, created.Body.String())
	}
	var createdPayload struct {
		Account db.CompanyAccount `json:"account"`
	}
	if err := json.Unmarshal(created.Body.Bytes(), &createdPayload); err != nil {
		t.Fatal(err)
	}
	updated := doRequest(t, server, "PUT", "/api/helpdesk/company/accounts/"+strconv.FormatInt(createdPayload.Account.UserID, 10), `{"first_name":"Updated","last_name":"Customer","email":"updated@example.test"}`, cookies, csrf, nil)
	if updated.Code != 200 {
		t.Fatalf("update: %d %s", updated.Code, updated.Body.String())
	}
	if strings.Contains(created.Body.String(), "initial-123") || strings.Contains(created.Body.String(), "password_hash") {
		t.Fatal("password leak")
	}
	for _, field := range []string{`"role":"admin"`, `"company_role":"manager"`, `"allow_over_limit":true`} {
		res := doRequest(t, server, "POST", "/api/helpdesk/company/accounts", strings.TrimSuffix(body, "}")+","+field+"}", cookies, csrf, nil)
		if res.Code != 400 {
			t.Fatalf("role injection: %d", res.Code)
		}
	}
	group, _ := database.GetCompanyGroup(manager.CompanyGUID)
	group.AccountSeatLimit = 3
	if err := database.UpdateCompanyGroup(group); err != nil {
		t.Fatal(err)
	}
	if res := doRequest(t, server, "POST", "/api/helpdesk/company/accounts", strings.ReplaceAll(body, "new@example.test", "over@example.test"), cookies, csrf, nil); res.Code != 409 {
		t.Fatalf("seat rejection: %d %s", res.Code, res.Body.String())
	}
	foreignGroup := &db.CompanyGroup{Slug: "globex", Name: "Globex"}
	if err := database.CreateCompanyGroup(foreignGroup, ""); err != nil {
		t.Fatal(err)
	}
	foreign := &db.CompanyAccountInput{CompanyAccount: db.CompanyAccount{CompanyGUID: foreignGroup.GUID, Username: "foreign", CompanyRole: "user"}, PasswordHash: testPasswordHash(t)}
	if err := database.CreateCompanyAccount(foreign); err != nil {
		t.Fatal(err)
	}
	for _, suffix := range []string{"disable", "reset-password"} {
		payload := `{}`
		if suffix == "reset-password" {
			payload = `{"password":"reset-1234"}`
		}
		res := doRequest(t, server, "POST", "/api/helpdesk/company/accounts/"+strconv.FormatInt(foreign.UserID, 10)+"/"+suffix, payload, cookies, csrf, nil)
		missing := doRequest(t, server, "POST", "/api/helpdesk/company/accounts/99999/"+suffix, payload, cookies, csrf, nil)
		if res.Code != 404 || res.Body.String() != missing.Body.String() {
			t.Fatalf("IDOR %s: %d %s", suffix, res.Code, res.Body.String())
		}
	}
	self := doRequest(t, server, "POST", "/api/helpdesk/company/accounts/"+strconv.FormatInt(manager.UserID, 10)+"/disable", `{}`, cookies, csrf, nil)
	if self.Code != 403 {
		t.Fatalf("self disable: %d", self.Code)
	}
	foreignLogin := doRequest(t, server, "POST", "/api/helpdesk/session", `{"username":"foreign","password":"pw-123456"}`, nil, "", nil)
	missingLogin := doRequest(t, server, "POST", "/api/helpdesk/session", `{"username":"missing","password":"pw-123456"}`, nil, "", nil)
	if foreignLogin.Code != 401 || foreignLogin.Body.String() != missingLogin.Body.String() {
		t.Fatal("foreign login enumerates membership")
	}
}
func TestMandatoryPasswordChangeRevokesSessions(t *testing.T) {
	database := newTestDatabase(t)
	user, _ := database.GetUser("customer")
	account, _ := database.GetCompanyAccount(user.ID)
	if err := database.ResetCompanyAccountPassword(user.ID, account.CompanyGUID, testPasswordHash(t), true); err != nil {
		t.Fatal(err)
	}
	server := newTestServer(t, database, "acme")
	csrf, cookies := login(t, server, "customer", "pw-123456")
	_, second := login(t, server, "customer", "pw-123456")
	res := doRequest(t, server, "GET", "/api/helpdesk/tickets", "", cookies, "", nil)
	if res.Code != 403 || !strings.Contains(res.Body.String(), "password_change_required") {
		t.Fatalf("forced gate: %d %s", res.Code, res.Body.String())
	}
	page := doRequest(t, server, "GET", "/tickets", "", cookies, "", nil)
	if page.Code != 303 || page.Header().Get("Location") != "/account/password" {
		t.Fatal("missing page redirect")
	}
	change := doRequest(t, server, "POST", "/api/helpdesk/password", `{"current_password":"pw-123456","password":"updated-12345"}`, cookies, csrf, nil)
	if change.Code != 200 {
		t.Fatalf("change: %d %s", change.Code, change.Body.String())
	}
	if res := doRequest(t, server, "GET", "/api/helpdesk/tickets", "", second, "", nil); res.Code != 401 {
		t.Fatalf("old session: %d", res.Code)
	}
	_, newCookies := login(t, server, "customer", "updated-12345")
	if res := doRequest(t, server, "GET", "/api/helpdesk/tickets", "", newCookies, "", nil); res.Code != 200 {
		t.Fatalf("new session: %d", res.Code)
	}
}
func TestPreferredHelpTime(t *testing.T) {
	database := newTestDatabase(t)
	server := newTestServer(t, database, "acme")
	csrf, cookies := login(t, server, "customer", "pw-123456")
	for _, values := range [][2]string{{"bad", "bad"}, {"2026-01-01T00:00:00Z", "2026-01-01T01:00:00Z"}, {"2027-01-01T01:00:00Z", "2027-01-01T00:00:00Z"}} {
		body, _ := json.Marshal(map[string]string{"title": "Time", "preferred_from": values[0], "preferred_to": values[1]})
		res := doRequest(t, server, "POST", "/api/helpdesk/tickets", string(body), cookies, csrf, nil)
		if res.Code != http.StatusBadRequest {
			t.Fatalf("invalid window: %d %s", res.Code, res.Body.String())
		}
	}
	start := server.now().AddDate(0, 0, 1).Format("2006-01-02T15:04:05Z07:00")
	end := server.now().AddDate(0, 0, 2).Format("2006-01-02T15:04:05Z07:00")
	body, _ := json.Marshal(map[string]string{"title": "Time", "preferred_from": start, "preferred_to": end})
	res := doRequest(t, server, "POST", "/api/helpdesk/tickets", string(body), cookies, csrf, nil)
	if res.Code != 201 || !strings.Contains(res.Body.String(), start) {
		t.Fatalf("valid window: %d %s", res.Code, res.Body.String())
	}
}
