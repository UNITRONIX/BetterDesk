package clientpanel

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/unitronix/betterdesk-server/auth"
	"github.com/unitronix/betterdesk-server/db"
)

var (
	testHashOnce sync.Once
	testHash     string
)

func testPasswordHash(t *testing.T) string {
	t.Helper()
	testHashOnce.Do(func() {
		hash, err := auth.HashPassword("pw-123456")
		if err != nil {
			t.Fatalf("hash password: %v", err)
		}
		testHash = hash
	})
	return testHash
}

func newTestDatabase(t *testing.T) *db.SQLiteDB {
	t.Helper()
	database, err := db.OpenSQLite(filepath.Join(t.TempDir(), "clientpanel.db"))
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })
	if err := database.Migrate(); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	group := &db.CompanyGroup{Slug: "acme", Name: "Acme"}
	if err := database.CreateCompanyGroup(group, ""); err != nil {
		t.Fatal(err)
	}
	hash := testPasswordHash(t)
	for _, account := range []struct{ username, role string }{
		{"customer", auth.RoleHelpdesk},
		{"customer2", auth.RoleHelpdesk},
		{"admin", auth.RoleAdmin},
		{"operator", auth.RoleUser},
		{"api-pro", auth.RolePro},
	} {
		if account.role == auth.RoleHelpdesk {
			if err := database.CreateCompanyAccount(&db.CompanyAccountInput{CompanyAccount: db.CompanyAccount{CompanyGUID: group.GUID, Username: account.username, CompanyRole: "user"}, PasswordHash: hash}); err != nil {
				t.Fatal(err)
			}
			continue
		}
		if err := database.CreateUser(&db.User{
			Username: account.username, PasswordHash: hash, Role: account.role, AuthProvider: db.AuthProviderLocal,
		}); err != nil {
			t.Fatalf("create user %s: %v", account.username, err)
		}
	}
	return database
}

func newTestServer(t *testing.T, database *db.SQLiteDB, company string, opts ...func(*Options)) *Server {
	t.Helper()
	options := Options{
		Company:      company,
		Users:        database,
		Sessions:     database,
		Tickets:      database,
		LoginLimit:   100,
		RequestLimit: 1000,
		PageLimit:    1000,
	}
	for _, apply := range opts {
		apply(&options)
	}
	server, err := New(options)
	if err != nil {
		t.Fatalf("new clientpanel server: %v", err)
	}
	return server
}

type testResponse struct {
	*httptest.ResponseRecorder
	cookies []*http.Cookie
}

func doRequest(t *testing.T, handler http.Handler, method, target, body string, cookies []*http.Cookie, csrf string, extra map[string]string) testResponse {
	t.Helper()
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	req.RemoteAddr = "192.0.2.10:4321"
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	for _, cookie := range cookies {
		req.AddCookie(cookie)
	}
	if csrf != "" {
		req.Header.Set("X-CSRF-Token", csrf)
	}
	for key, value := range extra {
		req.Header.Set(key, value)
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return testResponse{ResponseRecorder: rec, cookies: rec.Result().Cookies()}
}

func findCookie(cookies []*http.Cookie, name string) *http.Cookie {
	for _, cookie := range cookies {
		if cookie.Name == name {
			return cookie
		}
	}
	return nil
}

func login(t *testing.T, handler http.Handler, username, password string) (string, []*http.Cookie) {
	t.Helper()
	res := doRequest(t, handler, http.MethodPost, "/api/helpdesk/session",
		`{"username":"`+username+`","password":"`+password+`"}`, nil, "", nil)
	if res.Code != http.StatusOK {
		t.Fatalf("login status = %d, body = %s", res.Code, res.Body.String())
	}
	var body struct {
		Success bool   `json:"success"`
		CSRF    string `json:"csrf"`
		User    struct {
			Username string `json:"username"`
			Company  string `json:"company"`
		} `json:"user"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode login response: %v", err)
	}
	if !body.Success || body.CSRF == "" || body.User.Username != username {
		t.Fatalf("unexpected login response: %+v", body)
	}
	sid := findCookie(res.cookies, SessionCookieName)
	if sid == nil || sid.Value == "" || !sid.HttpOnly {
		t.Fatalf("session cookie missing or not HttpOnly: %+v", sid)
	}
	if sid.SameSite != http.SameSiteLaxMode {
		t.Fatalf("session cookie SameSite = %v", sid.SameSite)
	}
	return body.CSRF, res.cookies
}

func TestLoginIssuesIsolatedCookiesAndSession(t *testing.T) {
	database := newTestDatabase(t)
	server := newTestServer(t, database, "acme")

	csrf, cookies := login(t, server, "customer", "pw-123456")
	if sid := findCookie(cookies, SessionCookieName); sid == nil {
		t.Fatal("missing helpdesk session cookie")
	}
	if csrfCookie := findCookie(cookies, CSRFCookieName); csrfCookie == nil || csrfCookie.Value != csrf {
		t.Fatalf("csrf cookie = %+v, want value %q", csrfCookie, csrf)
	}
	for _, cookie := range cookies {
		if strings.Contains(cookie.Name, "console") || strings.Contains(cookie.Name, "betterdesk.sid") || cookie.Name == "bd.sid" {
			t.Fatalf("client panel leaked an admin cookie name: %s", cookie.Name)
		}
	}

	res := doRequest(t, server, http.MethodGet, "/api/helpdesk/session", "", cookies, "", nil)
	if res.Code != http.StatusOK {
		t.Fatalf("session status = %d, body = %s", res.Code, res.Body.String())
	}
	var session struct {
		Authenticated bool   `json:"authenticated"`
		CSRF          string `json:"csrf"`
		User          struct {
			Username string `json:"username"`
			Company  string `json:"company"`
		} `json:"user"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &session); err != nil {
		t.Fatalf("decode session: %v", err)
	}
	if !session.Authenticated || session.CSRF != csrf || session.User.Company != "acme" {
		t.Fatalf("session payload = %+v", session)
	}
}

func TestLoginRejectsNonHelpdeskAccounts(t *testing.T) {
	database := newTestDatabase(t)
	server := newTestServer(t, database, "acme")

	cases := []struct{ username, password string }{
		{"admin", "pw-123456"},
		{"operator", "pw-123456"},
		{"api-pro", "pw-123456"},
		{"customer", "wrong-password"},
		{"missing-account", "pw-123456"},
	}
	var firstBody string
	for i, tc := range cases {
		res := doRequest(t, server, http.MethodPost, "/api/helpdesk/session",
			`{"username":"`+tc.username+`","password":"`+tc.password+`"}`, nil, "", nil)
		if res.Code != http.StatusUnauthorized {
			t.Fatalf("%s: status = %d, body = %s", tc.username, res.Code, res.Body.String())
		}
		if firstBody == "" {
			firstBody = res.Body.String()
		} else if res.Body.String() != firstBody {
			t.Fatalf("%s: response body differs (enumeration risk): %q vs %q", tc.username, res.Body.String(), firstBody)
		}
		if findCookie(res.cookies, SessionCookieName) != nil {
			t.Fatalf("%s: rejected login set a session cookie", tc.username)
		}
		_ = i
	}
}

func TestClientPanelDoesNotServeAdminRoutes(t *testing.T) {
	database := newTestDatabase(t)
	server := newTestServer(t, database, "acme")

	paths := []struct{ method, path string }{
		{http.MethodGet, "/api/panel/tickets"},
		{http.MethodGet, "/api/panel/session"},
		{http.MethodPost, "/api/panel/session"},
		{http.MethodGet, "/api/panel/access/effective"},
		{http.MethodGet, "/api/tickets"},
		{http.MethodGet, "/api/users"},
		{http.MethodGet, "/api/config"},
		{http.MethodGet, "/api/server-key"},
		{http.MethodPost, "/api/auth/login"},
		{http.MethodGet, "/devices"},
		{http.MethodGet, "/settings"},
		{http.MethodGet, "/users"},
		{http.MethodGet, "/keys"},
		{http.MethodGet, "/remote"},
		{http.MethodGet, "/ws/rendezvous"},
	}
	for _, tc := range paths {
		res := doRequest(t, server, tc.method, tc.path, "", nil, "", nil)
		if res.Code != http.StatusNotFound && res.Code != http.StatusMethodNotAllowed {
			t.Fatalf("%s %s: status = %d, body = %s", tc.method, tc.path, res.Code, res.Body.String())
		}
		if strings.Contains(strings.ToLower(res.Body.String()), "betterdesk.sid") {
			t.Fatalf("%s %s: admin session leak", tc.method, tc.path)
		}
	}
}

func TestTicketsSkeletonScopedAndNoEnumeration(t *testing.T) {
	database := newTestDatabase(t)
	server := newTestServer(t, database, "acme")

	res := doRequest(t, server, http.MethodGet, "/api/helpdesk/tickets", "", nil, "", nil)
	if res.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated tickets status = %d", res.Code)
	}

	_, cookies := login(t, server, "customer", "pw-123456")
	res = doRequest(t, server, http.MethodGet, "/api/helpdesk/tickets", "", cookies, "", nil)
	if res.Code != http.StatusOK {
		t.Fatalf("tickets status = %d, body = %s", res.Code, res.Body.String())
	}
	var payload struct {
		Company string `json:"company"`
		Tickets []any  `json:"tickets"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode tickets: %v", err)
	}
	if payload.Company != "acme" || len(payload.Tickets) != 0 {
		t.Fatalf("tickets payload = %+v", payload)
	}

	var detailBody string
	for _, id := range []string{"1", "42", "999999"} {
		detail := doRequest(t, server, http.MethodGet, "/api/helpdesk/tickets/"+id, "", cookies, "", nil)
		if detail.Code != http.StatusNotFound {
			t.Fatalf("ticket %s status = %d", id, detail.Code)
		}
		if detailBody == "" {
			detailBody = detail.Body.String()
		} else if detail.Body.String() != detailBody {
			t.Fatalf("ticket %s body differs: %q vs %q", id, detail.Body.String(), detailBody)
		}
	}
}

func TestAdminCookieDoesNotAuthenticateClientPanel(t *testing.T) {
	database := newTestDatabase(t)
	server := newTestServer(t, database, "acme")

	adminCookies := []*http.Cookie{{Name: "bd_console_session", Value: "admin-session-id"}}
	if res := doRequest(t, server, http.MethodGet, "/api/helpdesk/session", "", adminCookies, "", nil); res.Code != http.StatusUnauthorized {
		t.Fatalf("admin console cookie authenticated client panel: %d", res.Code)
	}
	adminCookies = []*http.Cookie{{Name: "betterdesk.sid", Value: "node-admin-session"}}
	if res := doRequest(t, server, http.MethodGet, "/api/helpdesk/tickets", "", adminCookies, "", nil); res.Code != http.StatusUnauthorized {
		t.Fatalf("node admin cookie authenticated client panel: %d", res.Code)
	}
	res := doRequest(t, server, http.MethodGet, "/tickets", "", adminCookies, "", nil)
	if res.Code != http.StatusSeeOther || res.Header().Get("Location") != "/login" {
		t.Fatalf("tickets page with admin cookie: status=%d location=%q", res.Code, res.Header().Get("Location"))
	}
}

func TestCompanyIsolationAcrossListeners(t *testing.T) {
	database := newTestDatabase(t)
	acme := newTestServer(t, database, "acme")
	globex := newTestServer(t, database, "globex")

	_, acmeCookies := login(t, acme, "customer", "pw-123456")
	if res := doRequest(t, acme, http.MethodGet, "/api/helpdesk/tickets", "", acmeCookies, "", nil); res.Code != http.StatusOK {
		t.Fatalf("acme session status = %d", res.Code)
	}
	if res := doRequest(t, globex, http.MethodGet, "/api/helpdesk/tickets", "", acmeCookies, "", nil); res.Code != http.StatusUnauthorized {
		t.Fatalf("acme session was accepted by globex listener: %d", res.Code)
	}
	if res := doRequest(t, globex, http.MethodGet, "/api/helpdesk/session", "", acmeCookies, "", nil); res.Code != http.StatusUnauthorized {
		t.Fatalf("acme session session-endpoint on globex: %d", res.Code)
	}
}

func TestCSRFAndOriginProtection(t *testing.T) {
	database := newTestDatabase(t)
	server := newTestServer(t, database, "acme")

	evil := doRequest(t, server, http.MethodPost, "/api/helpdesk/session",
		`{"username":"customer","password":"pw-123456"}`, nil, "",
		map[string]string{"Origin": "https://evil.example"})
	if evil.Code != http.StatusForbidden {
		t.Fatalf("cross-origin login status = %d", evil.Code)
	}

	csrf, cookies := login(t, server, "customer", "pw-123456")
	missing := doRequest(t, server, http.MethodPost, "/api/helpdesk/session/logout", "", cookies, "", nil)
	if missing.Code != http.StatusForbidden {
		t.Fatalf("logout without CSRF status = %d", missing.Code)
	}
	wrong := doRequest(t, server, http.MethodPost, "/api/helpdesk/session/logout", "", cookies, "wrong-token", nil)
	if wrong.Code != http.StatusForbidden {
		t.Fatalf("logout with wrong CSRF status = %d", wrong.Code)
	}
	// Session must still be valid after rejected logout attempts.
	if res := doRequest(t, server, http.MethodGet, "/api/helpdesk/tickets", "", cookies, "", nil); res.Code != http.StatusOK {
		t.Fatalf("session invalid after rejected logout: %d", res.Code)
	}

	ok := doRequest(t, server, http.MethodPost, "/api/helpdesk/session/logout", "", cookies, csrf,
		map[string]string{"Origin": "http://example.com"})
	if ok.Code != http.StatusOK {
		// httptest requests use example.com as host, so this origin is same-origin.
		t.Fatalf("logout status = %d, body = %s", ok.Code, ok.Body.String())
	}
	cleared := findCookie(ok.cookies, SessionCookieName)
	if cleared == nil || cleared.MaxAge >= 0 {
		t.Fatalf("logout did not clear session cookie: %+v", cleared)
	}
	if res := doRequest(t, server, http.MethodGet, "/api/helpdesk/tickets", "", cookies, "", nil); res.Code != http.StatusUnauthorized {
		t.Fatalf("session still accepted after logout: %d", res.Code)
	}
}

func TestRoleRevocationInvalidatesSession(t *testing.T) {
	database := newTestDatabase(t)
	server := newTestServer(t, database, "acme")

	_, cookies := login(t, server, "customer", "pw-123456")
	user, err := database.GetUser("customer")
	if err != nil || user == nil {
		t.Fatalf("get user: %v", err)
	}
	user.Role = auth.RoleUser
	if err := database.UpdateUser(user); err != nil {
		t.Fatalf("update role: %v", err)
	}
	if res := doRequest(t, server, http.MethodGet, "/api/helpdesk/tickets", "", cookies, "", nil); res.Code != http.StatusUnauthorized {
		t.Fatalf("session of demoted account still valid: %d", res.Code)
	}
	// The session row was removed, so even restoring the role does not revive it.
	user.Role = auth.RoleHelpdesk
	if err := database.UpdateUser(user); err != nil {
		t.Fatalf("restore role: %v", err)
	}
	if res := doRequest(t, server, http.MethodGet, "/api/helpdesk/tickets", "", cookies, "", nil); res.Code != http.StatusUnauthorized {
		t.Fatalf("revoked session came back to life: %d", res.Code)
	}
}

func TestLoginRateLimit(t *testing.T) {
	database := newTestDatabase(t)
	server := newTestServer(t, database, "acme", func(opts *Options) {
		opts.LoginLimit = 2
		opts.LoginWindow = time.Minute
	})
	for i := 0; i < 2; i++ {
		res := doRequest(t, server, http.MethodPost, "/api/helpdesk/session",
			`{"username":"customer","password":"wrong"}`, nil, "", nil)
		if res.Code != http.StatusUnauthorized {
			t.Fatalf("attempt %d status = %d", i+1, res.Code)
		}
	}
	blocked := doRequest(t, server, http.MethodPost, "/api/helpdesk/session",
		`{"username":"customer","password":"pw-123456"}`, nil, "", nil)
	if blocked.Code != http.StatusTooManyRequests {
		t.Fatalf("rate-limited attempt status = %d, body = %s", blocked.Code, blocked.Body.String())
	}
}

func TestPagesRenderOwnViewsAndSecurityHeaders(t *testing.T) {
	database := newTestDatabase(t)
	server := newTestServer(t, database, "acme")

	loginPage := doRequest(t, server, http.MethodGet, "/login", "", nil, "",
		map[string]string{"X-Forwarded-Proto": "https"})
	if loginPage.Code != http.StatusOK {
		t.Fatalf("login page status = %d", loginPage.Code)
	}
	body := loginPage.Body.String()
	if !strings.Contains(body, `id="hc-login-form"`) || !strings.Contains(body, `/assets/helpdesk-client.css`) {
		t.Fatalf("login page does not render its own view: %s", body)
	}
	if strings.Contains(body, "console-shell") || strings.Contains(body, "betterdesk.sid") {
		t.Fatal("login page references the admin console")
	}
	csp := loginPage.Header().Get("Content-Security-Policy")
	if !strings.Contains(csp, "default-src 'self'") || !strings.Contains(csp, "frame-ancestors 'none'") {
		t.Fatalf("CSP = %q", csp)
	}
	if loginPage.Header().Get("X-Frame-Options") != "DENY" ||
		loginPage.Header().Get("X-Content-Type-Options") != "nosniff" ||
		loginPage.Header().Get("Cache-Control") != "no-store" ||
		loginPage.Header().Get("Strict-Transport-Security") == "" {
		t.Fatalf("security headers = %v", loginPage.Header())
	}

	// Login over HTTPS marks cookies Secure.
	res := doRequest(t, server, http.MethodPost, "/api/helpdesk/session",
		`{"username":"customer","password":"pw-123456"}`, nil, "",
		map[string]string{"X-Forwarded-Proto": "https"})
	if res.Code != http.StatusOK {
		t.Fatalf("https login status = %d", res.Code)
	}
	sid := findCookie(res.cookies, SessionCookieName)
	if sid == nil || !sid.Secure || !sid.HttpOnly {
		t.Fatalf("secure session cookie = %+v", sid)
	}

	unauth := doRequest(t, server, http.MethodGet, "/", "", nil, "", nil)
	if unauth.Code != http.StatusSeeOther || unauth.Header().Get("Location") != "/login" {
		t.Fatalf("unauthenticated home status=%d location=%q", unauth.Code, unauth.Header().Get("Location"))
	}

	_, cookies := login(t, server, "customer", "pw-123456")
	tickets := doRequest(t, server, http.MethodGet, "/tickets", "", cookies, "", nil)
	if tickets.Code != http.StatusOK {
		t.Fatalf("tickets page status = %d", tickets.Code)
	}
	page := tickets.Body.String()
	if !strings.Contains(page, "customer") || !strings.Contains(page, "acme") || !strings.Contains(page, `name="csrf-token"`) {
		t.Fatalf("tickets page missing identity/csrf: %s", page)
	}
	if strings.Contains(page, "console-shell") {
		t.Fatal("tickets page references the admin console")
	}

	asset := doRequest(t, server, http.MethodGet, "/assets/helpdesk-client.js", "", nil, "", nil)
	if asset.Code != http.StatusOK || !strings.Contains(asset.Header().Get("Content-Type"), "javascript") {
		t.Fatalf("asset status=%d type=%q", asset.Code, asset.Header().Get("Content-Type"))
	}
	asset = doRequest(t, server, http.MethodGet, "/assets/../templates/login.html", "", nil, "", nil)
	if asset.Code != http.StatusNotFound && asset.Code != http.StatusMovedPermanently && asset.Code != http.StatusTemporaryRedirect {
		t.Fatalf("template asset path status = %d", asset.Code)
	}
	if asset.Code == http.StatusTemporaryRedirect {
		followed := doRequest(t, server, http.MethodGet, asset.Header().Get("Location"), "", nil, "", nil)
		if followed.Code != http.StatusNotFound {
			t.Fatalf("cleaned template asset path status = %d", followed.Code)
		}
	}
	if tampered := doRequest(t, server, http.MethodGet, "/assets/login.html", "", nil, "", nil); tampered.Code != http.StatusNotFound {
		t.Fatalf("non-whitelisted asset status = %d", tampered.Code)
	}
}

func TestExpiredSessionRejected(t *testing.T) {
	database := newTestDatabase(t)
	fixedNow := time.Now().UTC().Add(24 * time.Hour)
	server := newTestServer(t, database, "acme", func(opts *Options) {
		opts.Now = func() time.Time { return fixedNow }
	})

	_, cookies := login(t, server, "customer", "pw-123456")
	sessionCookie := findCookie(cookies, SessionCookieName)
	stored, err := database.GetHelpdeskClientSession(sessionCookie.Value)
	if err != nil || stored == nil {
		t.Fatalf("stored session: %v %+v", err, stored)
	}
	stored.ExpiresAt = fixedNow.Add(-time.Minute)
	if err := database.CreateHelpdeskClientSession(&db.HelpdeskClientSession{
		ID: "expired", Username: "customer", Company: "acme", CSRF: "x",
		CreatedAt: fixedNow.Add(-2 * time.Hour), LastSeen: fixedNow.Add(-2 * time.Hour),
		ExpiresAt: fixedNow.Add(-time.Hour),
	}); err != nil {
		t.Fatalf("create expired: %v", err)
	}
	res := doRequest(t, server, http.MethodGet, "/api/helpdesk/tickets", "",
		[]*http.Cookie{{Name: SessionCookieName, Value: "expired"}}, "", nil)
	if res.Code != http.StatusUnauthorized {
		t.Fatalf("expired session status = %d", res.Code)
	}
}
