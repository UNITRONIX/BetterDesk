package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/unitronix/betterdesk-server/auth"
	"github.com/unitronix/betterdesk-server/db"
)

func TestHandleClientLoginOptionsOIDC(t *testing.T) {
	s := &Server{
		oidcProvider: auth.NewOIDCProvider(&auth.OIDCConfig{
			Enabled:     true,
			ClientID:    "cid",
			DisplayName: "Keycloak",
		}),
	}

	req := httptest.NewRequest(http.MethodGet, "/api/login-options", nil)
	rec := httptest.NewRecorder()
	s.handleClientLoginOptions(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status %d", rec.Code)
	}
	var opts []string
	if err := json.Unmarshal(rec.Body.Bytes(), &opts); err != nil {
		t.Fatal(err)
	}
	if len(opts) != 2 || opts[0] != "" || opts[1] != "oidc/Keycloak" {
		t.Fatalf("opts = %#v", opts)
	}
}

func TestHandleClientLoginOptionsPasswordOnly(t *testing.T) {
	s := &Server{}
	req := httptest.NewRequest(http.MethodGet, "/api/login-options", nil)
	rec := httptest.NewRecorder()
	s.handleClientLoginOptions(rec, req)

	var opts []string
	_ = json.Unmarshal(rec.Body.Bytes(), &opts)
	if len(opts) != 1 || opts[0] != "" {
		t.Fatalf("opts = %#v", opts)
	}
}

func TestHandleClientOIDCAuthRequiresEnabled(t *testing.T) {
	s := &Server{oidcProvider: auth.NewOIDCProvider(&auth.OIDCConfig{Enabled: false})}
	req := httptest.NewRequest(http.MethodPost, "/api/oidc/auth", strings.NewReader(`{"id":"1","uuid":"u"}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	s.handleClientOIDCAuth(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status %d body %s", rec.Code, rec.Body.String())
	}
}

func TestHandleClientOIDCAuthQueryWaiting(t *testing.T) {
	p := auth.NewOIDCProvider(&auth.OIDCConfig{
		Enabled: true, ClientID: "c",
		AuthorizationURL: "https://idp.example.com/a",
		RedirectURL:      "http://localhost/cb",
	})
	_, code, err := p.BuildClientAuthURL("dev", "uuid", auth.ClientDeviceInfo{})
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{oidcProvider: p}

	req := httptest.NewRequest(http.MethodGet, "/api/oidc/auth-query?code="+code+"&id=dev&uuid=uuid", nil)
	rec := httptest.NewRecorder()
	s.handleClientOIDCAuthQuery(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d", rec.Code)
	}
	var body map[string]string
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	if body["error"] != "No authed oidc is found" {
		t.Fatalf("body = %#v", body)
	}
}

func TestHandleClientOIDCAuthQueryDeviceMismatch(t *testing.T) {
	p := auth.NewOIDCProvider(&auth.OIDCConfig{
		Enabled: true, ClientID: "c",
		AuthorizationURL: "https://idp.example.com/a",
		RedirectURL:      "http://localhost/cb",
	})
	_, code, err := p.BuildClientAuthURL("dev", "uuid", auth.ClientDeviceInfo{})
	if err != nil {
		t.Fatal(err)
	}
	if !p.CompleteClientPending(code, 1, "alice", "viewer") {
		t.Fatal("complete failed")
	}
	s := &Server{oidcProvider: p}

	req := httptest.NewRequest(http.MethodGet, "/api/oidc/auth-query?code="+code+"&id=other&uuid=uuid", nil)
	rec := httptest.NewRecorder()
	s.handleClientOIDCAuthQuery(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status %d body %s", rec.Code, rec.Body.String())
	}
}

func TestHandleClientOIDCAuthQueryOmittingDeviceRejected(t *testing.T) {
	p := auth.NewOIDCProvider(&auth.OIDCConfig{
		Enabled: true, ClientID: "c",
		AuthorizationURL: "https://idp.example.com/a",
		RedirectURL:      "http://localhost/cb",
	})
	_, code, err := p.BuildClientAuthURL("dev", "uuid", auth.ClientDeviceInfo{})
	if err != nil {
		t.Fatal(err)
	}
	if !p.CompleteClientPending(code, 1, "alice", "viewer") {
		t.Fatal("complete failed")
	}
	s := &Server{oidcProvider: p}

	req := httptest.NewRequest(http.MethodGet, "/api/oidc/auth-query?code="+code, nil)
	rec := httptest.NewRecorder()
	s.handleClientOIDCAuthQuery(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status %d body %s", rec.Code, rec.Body.String())
	}
}

func TestHandleClientOIDCAuthQuerySuccessIncludesUserInfo(t *testing.T) {
	database := testSetupDB(t)
	defer database.Close()
	createClientLoginTestUser(t, database, "alice", "unused-password", false)

	user, err := database.GetUser("alice")
	if err != nil || user == nil {
		t.Fatalf("GetUser: %v", err)
	}

	p := auth.NewOIDCProvider(&auth.OIDCConfig{
		Enabled: true, ClientID: "c",
		AuthorizationURL: "https://idp.example.com/a",
		RedirectURL:      "http://localhost/cb",
	})
	_, code, err := p.BuildClientAuthURL("dev1", "uuid1", auth.ClientDeviceInfo{})
	if err != nil {
		t.Fatal(err)
	}
	if !p.CompleteClientPending(code, user.ID, user.Username, user.Role) {
		t.Fatal("complete failed")
	}

	s := newClientLoginTestServer(database)
	s.oidcProvider = p

	req := httptest.NewRequest(http.MethodGet, "/api/oidc/auth-query?code="+code+"&id=dev1&uuid=uuid1", nil)
	rec := httptest.NewRecorder()
	s.handleClientOIDCAuthQuery(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d body %s", rec.Code, rec.Body.String())
	}

	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body["type"] != "access_token" {
		t.Fatalf("type = %#v", body["type"])
	}
	token, _ := body["access_token"].(string)
	if token == "" {
		t.Fatal("expected access_token")
	}
	userObj, ok := body["user"].(map[string]any)
	if !ok {
		t.Fatalf("user = %#v", body["user"])
	}
	if _, ok := userObj["info"].(map[string]any); !ok {
		t.Fatalf("user.info missing or wrong type: %#v", userObj["info"])
	}
	if userObj["name"] != "alice" {
		t.Fatalf("user.name = %#v", userObj["name"])
	}
}

func TestRustdeskUserPayloadHasInfo(t *testing.T) {
	payload := rustdeskUserPayload("bob", auth.RoleAdmin)
	info, ok := payload["info"].(map[string]any)
	if !ok || info == nil {
		t.Fatalf("info = %#v", payload["info"])
	}
	if payload["is_admin"] != true {
		t.Fatalf("is_admin = %#v", payload["is_admin"])
	}
}

func TestEnsureOIDCUserPreservesRoleWhenOnlyDefaultApplies(t *testing.T) {
	database := testSetupDB(t)
	defer database.Close()

	hash, err := auth.HashPassword("unused")
	if err != nil {
		t.Fatal(err)
	}
	user := &db.User{
		Username:     "oidc-admin",
		PasswordHash: hash,
		Role:         auth.RoleAdmin,
		AuthProvider: db.AuthProviderOIDC,
	}
	if err := database.CreateUser(user); err != nil {
		t.Fatal(err)
	}

	s := &Server{db: database}
	got, code := s.ensureOIDCUser(&auth.OIDCResult{
		Username:      "oidc-admin",
		Role:          auth.RoleViewer,
		RoleFromGroup: false,
	}, &auth.OIDCConfig{AllowSignup: true, DefaultRole: auth.RoleViewer})
	if code != "" {
		t.Fatalf("ensureOIDCUser code = %q", code)
	}
	if got.Role != auth.RoleAdmin {
		t.Fatalf("role = %q, want %q", got.Role, auth.RoleAdmin)
	}
}

func TestEnsureOIDCUserAppliesExplicitGroupRole(t *testing.T) {
	database := testSetupDB(t)
	defer database.Close()

	hash, err := auth.HashPassword("unused")
	if err != nil {
		t.Fatal(err)
	}
	user := &db.User{
		Username:     "oidc-group-admin",
		PasswordHash: hash,
		Role:         auth.RoleViewer,
		AuthProvider: db.AuthProviderOIDC,
	}
	if err := database.CreateUser(user); err != nil {
		t.Fatal(err)
	}

	s := &Server{db: database}
	got, code := s.ensureOIDCUser(&auth.OIDCResult{
		Username:      "oidc-group-admin",
		Role:          auth.RoleAdmin,
		RoleFromGroup: true,
	}, &auth.OIDCConfig{AllowSignup: true, DefaultRole: auth.RoleViewer})
	if code != "" {
		t.Fatalf("ensureOIDCUser code = %q", code)
	}
	if got.Role != auth.RoleAdmin {
		t.Fatalf("role = %q, want %q", got.Role, auth.RoleAdmin)
	}
}

func requireUserIdentity(t *testing.T, database db.Database, username string) (first, last, email string) {
	t.Helper()
	user, err := database.GetUser(username)
	if err != nil || user == nil {
		t.Fatalf("GetUser(%s): user=%v err=%v", username, user, err)
	}
	first, last, email, err = database.GetUserIdentity(user.ID)
	if err != nil {
		t.Fatalf("GetUserIdentity: %v", err)
	}
	return first, last, email
}

func TestEnsureOIDCUserStoresNameAndEmail(t *testing.T) {
	database := testSetupDB(t)
	defer database.Close()
	s := &Server{db: database}

	got, code := s.ensureOIDCUser(&auth.OIDCResult{
		Username:    "jdoe",
		DisplayName: "Jane Mary Doe",
		Email:       "  jane@example.com ",
		Role:        auth.RoleAdmin,
	}, &auth.OIDCConfig{AllowSignup: true})
	if code != "" || got == nil {
		t.Fatalf("ensureOIDCUser code=%q user=%v", code, got)
	}
	first, last, email := requireUserIdentity(t, database, "jdoe")
	if first != "Jane Mary" || last != "Doe" || email != "jane@example.com" {
		t.Fatalf("profile = %q %q %q", first, last, email)
	}
}

func TestEnsureOIDCUserPrefersGivenName(t *testing.T) {
	database := testSetupDB(t)
	defer database.Close()
	s := &Server{db: database}

	_, code := s.ensureOIDCUser(&auth.OIDCResult{
		Username:    "jdoe",
		GivenName:   "Jane",
		DisplayName: "Janet Doe",
		Email:       "jane@example.com",
		Role:        auth.RoleViewer,
	}, &auth.OIDCConfig{AllowSignup: true})
	if code != "" {
		t.Fatalf("code = %q", code)
	}
	first, last, email := requireUserIdentity(t, database, "jdoe")
	if first != "Jane" || last != "Doe" || email != "jane@example.com" {
		t.Fatalf("profile = %q %q %q", first, last, email)
	}
}

func TestEnsureOIDCUserFillsEmptyProfileOnLaterLogin(t *testing.T) {
	database := testSetupDB(t)
	defer database.Close()
	hash, err := auth.HashPassword("unused")
	if err != nil {
		t.Fatal(err)
	}
	if err := database.CreateUser(&db.User{
		Username:     "jdoe",
		PasswordHash: hash,
		Role:         auth.RoleAdmin,
		AuthProvider: db.AuthProviderOIDC,
	}); err != nil {
		t.Fatal(err)
	}

	s := &Server{db: database}
	_, code := s.ensureOIDCUser(&auth.OIDCResult{
		Username:    "jdoe",
		DisplayName: "Jane Doe",
		Email:       "jane@example.com",
		Role:        auth.RoleViewer,
	}, &auth.OIDCConfig{AllowSignup: true})
	if code != "" {
		t.Fatalf("code = %q", code)
	}
	first, last, email := requireUserIdentity(t, database, "jdoe")
	if first != "Jane" || last != "Doe" || email != "jane@example.com" {
		t.Fatalf("profile = %q %q %q", first, last, email)
	}
}

func TestEnsureOIDCUserDoesNotOverwriteManualProfile(t *testing.T) {
	database := testSetupDB(t)
	defer database.Close()
	hash, err := auth.HashPassword("unused")
	if err != nil {
		t.Fatal(err)
	}
	user := &db.User{
		Username:     "ada",
		PasswordHash: hash,
		Role:         auth.RoleAdmin,
		AuthProvider: db.AuthProviderOIDC,
	}
	if err := database.CreateUser(user); err != nil {
		t.Fatal(err)
	}
	created, err := database.GetUser("ada")
	if err != nil || created == nil {
		t.Fatalf("GetUser: %v", err)
	}
	if err := database.FillUserIdentityIfEmpty(created.ID, "Ada", "", "ada@example.com"); err != nil {
		t.Fatal(err)
	}

	s := &Server{db: database}
	_, code := s.ensureOIDCUser(&auth.OIDCResult{
		Username:    "ada",
		DisplayName: "Jane Doe",
		Email:       "jane@example.com",
		Role:        auth.RoleAdmin,
	}, &auth.OIDCConfig{AllowSignup: true})
	if code != "" {
		t.Fatalf("code = %q", code)
	}
	first, last, email := requireUserIdentity(t, database, "ada")
	if first != "Ada" || last != "Doe" || email != "ada@example.com" {
		t.Fatalf("profile = %q %q %q", first, last, email)
	}
}

func TestEnsureOIDCUserSkipsInvalidEmail(t *testing.T) {
	database := testSetupDB(t)
	defer database.Close()
	s := &Server{db: database}

	_, code := s.ensureOIDCUser(&auth.OIDCResult{
		Username:    "jdoe",
		DisplayName: "Jane Doe",
		Email:       "not-an-email",
		Role:        auth.RoleViewer,
	}, &auth.OIDCConfig{AllowSignup: true})
	if code != "" {
		t.Fatalf("code = %q", code)
	}
	first, last, email := requireUserIdentity(t, database, "jdoe")
	if first != "Jane" || last != "Doe" || email != "" {
		t.Fatalf("profile = %q %q %q", first, last, email)
	}
}

func TestEnsureOIDCUserSignupDisabledCreatesNothing(t *testing.T) {
	database := testSetupDB(t)
	defer database.Close()
	s := &Server{db: database}

	got, code := s.ensureOIDCUser(&auth.OIDCResult{
		Username:    "jdoe",
		DisplayName: "Jane Doe",
		Email:       "jane@example.com",
	}, &auth.OIDCConfig{AllowSignup: false})
	if code != "oidc_no_account" || got != nil {
		t.Fatalf("code=%q user=%v", code, got)
	}
	user, err := database.GetUser("jdoe")
	if err != nil {
		t.Fatal(err)
	}
	if user != nil {
		t.Fatalf("user created despite signup disabled: %+v", user)
	}
}
