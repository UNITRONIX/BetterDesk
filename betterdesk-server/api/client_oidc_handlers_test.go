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
	if err := database.BindUserOIDC(user.ID, "https://idp.example", "sub-oidc-admin"); err != nil {
		t.Fatal(err)
	}

	s := &Server{db: database}
	got, code := s.ensureOIDCUser(&auth.OIDCResult{
		Username:      "oidc-admin",
		Issuer:        "https://idp.example",
		Subject:       "sub-oidc-admin",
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
	if err := database.BindUserOIDC(user.ID, "https://idp.example", "sub-oidc-group-admin"); err != nil {
		t.Fatal(err)
	}

	s := &Server{db: database}
	got, code := s.ensureOIDCUser(&auth.OIDCResult{
		Username:      "oidc-group-admin",
		Issuer:        "https://idp.example",
		Subject:       "sub-oidc-group-admin",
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
		Username:      "jdoe",
		Issuer:        "https://idp.example",
		Subject:       "sub-jdoe",
		DisplayName:   "Jane Mary Doe",
		Email:         "  jane@example.com ",
		EmailVerified: true,
		Role:          auth.RoleAdmin,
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
		Username:      "jdoe",
		Issuer:        "https://idp.example",
		Subject:       "sub-jdoe",
		GivenName:     "Jane",
		DisplayName:   "Janet Doe",
		Email:         "jane@example.com",
		EmailVerified: true,
		Role:          auth.RoleViewer,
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
	existing, err := database.GetUser("jdoe")
	if err != nil || existing == nil {
		t.Fatalf("GetUser: %v", err)
	}
	if err := database.BindUserOIDC(existing.ID, "https://idp.example", "sub-jdoe"); err != nil {
		t.Fatal(err)
	}

	s := &Server{db: database}
	_, code := s.ensureOIDCUser(&auth.OIDCResult{
		Username:      "jdoe",
		Issuer:        "https://idp.example",
		Subject:       "sub-jdoe",
		DisplayName:   "Jane Doe",
		Email:         "jane@example.com",
		EmailVerified: true,
		Role:          auth.RoleViewer,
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
	if err := database.BindUserOIDC(created.ID, "https://idp.example", "sub-ada"); err != nil {
		t.Fatal(err)
	}

	s := &Server{db: database}
	_, code := s.ensureOIDCUser(&auth.OIDCResult{
		Username:      "ada",
		Issuer:        "https://idp.example",
		Subject:       "sub-ada",
		DisplayName:   "Jane Doe",
		Email:         "jane@example.com",
		EmailVerified: true,
		Role:          auth.RoleAdmin,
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
		Username:      "jdoe",
		Issuer:        "https://idp.example",
		Subject:       "sub-jdoe",
		DisplayName:   "Jane Doe",
		Email:         "not-an-email",
		EmailVerified: true,
		Role:          auth.RoleViewer,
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
		Username:      "jdoe",
		Issuer:        "https://idp.example",
		Subject:       "sub-jdoe",
		DisplayName:   "Jane Doe",
		Email:         "jane@example.com",
		EmailVerified: true,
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

// GHSA-c72v-gcpw-jq86: an SSO login must never be accepted without a stable
// (issuer, subject) identity.
func TestEnsureOIDCUserRejectsMissingIdentityClaims(t *testing.T) {
	database := testSetupDB(t)
	defer database.Close()
	s := &Server{db: database}

	cases := []*auth.OIDCResult{
		{Username: "jdoe", Issuer: "https://idp.example"},    // no subject
		{Username: "jdoe", Subject: "sub-jdoe"},              // no issuer
		{Issuer: "https://idp.example", Subject: "sub-jdoe"}, // no username
	}
	for i, result := range cases {
		got, code := s.ensureOIDCUser(result, &auth.OIDCConfig{AllowSignup: true})
		if code != "oidc_error" || got != nil {
			t.Fatalf("case %d: code=%q user=%v", i, code, got)
		}
	}
}

// GHSA-c72v-gcpw-jq86: a local account that happens to share the IdP username
// must not be adopted, whatever the e-mail claims say.
func TestEnsureOIDCUserRefusesToAdoptLocalAccount(t *testing.T) {
	database := testSetupDB(t)
	defer database.Close()
	hash, err := auth.HashPassword("local-password")
	if err != nil {
		t.Fatal(err)
	}
	if err := database.CreateUser(&db.User{
		Username:     "victim",
		PasswordHash: hash,
		Role:         auth.RoleAdmin,
		AuthProvider: db.AuthProviderLocal,
	}); err != nil {
		t.Fatal(err)
	}

	s := &Server{db: database}
	got, code := s.ensureOIDCUser(&auth.OIDCResult{
		Username:      "victim",
		Issuer:        "https://idp.example",
		Subject:       "attacker-sub",
		Email:         "victim@example.com",
		EmailVerified: true,
	}, &auth.OIDCConfig{AllowSignup: true})
	if code != "oidc_collision" || got != nil {
		t.Fatalf("code=%q user=%v", code, got)
	}

	user, err := database.GetUser("victim")
	if err != nil || user == nil {
		t.Fatalf("GetUser: %v", err)
	}
	if user.AuthProvider != db.AuthProviderLocal || user.OIDCSubject != "" || user.Role != auth.RoleAdmin {
		t.Fatalf("local account was modified: provider=%q subject=%q role=%q", user.AuthProvider, user.OIDCSubject, user.Role)
	}
	if bound, err := database.GetUserByOIDCSubject("https://idp.example", "attacker-sub"); err != nil || bound != nil {
		t.Fatalf("identity unexpectedly bound: user=%v err=%v", bound, err)
	}
}

// GHSA-c72v-gcpw-jq86: an OIDC account already bound to another subject is a
// collision, not a rebind target.
func TestEnsureOIDCUserRefusesRebindToDifferentSubject(t *testing.T) {
	database := testSetupDB(t)
	defer database.Close()
	hash, err := auth.HashPassword("unused")
	if err != nil {
		t.Fatal(err)
	}
	user := &db.User{
		Username:     "alice",
		PasswordHash: hash,
		Role:         auth.RoleViewer,
		AuthProvider: db.AuthProviderOIDC,
	}
	if err := database.CreateUser(user); err != nil {
		t.Fatal(err)
	}
	if err := database.BindUserOIDC(user.ID, "https://idp.example", "sub-alice"); err != nil {
		t.Fatal(err)
	}

	s := &Server{db: database}
	got, code := s.ensureOIDCUser(&auth.OIDCResult{
		Username: "alice",
		Issuer:   "https://idp.example",
		Subject:  "sub-someone-else",
	}, &auth.OIDCConfig{AllowSignup: true})
	if code != "oidc_collision" || got != nil {
		t.Fatalf("code=%q user=%v", code, got)
	}

	bound, err := database.GetUserByOIDCSubject("https://idp.example", "sub-alice")
	if err != nil || bound == nil || bound.ID != user.ID {
		t.Fatalf("original binding lost: user=%v err=%v", bound, err)
	}
}

// The stable subject, not the username, identifies the account: an IdP rename
// signs the operator into the bound account instead of creating a duplicate.
func TestEnsureOIDCUserSubjectMatchIgnoresUsernameRename(t *testing.T) {
	database := testSetupDB(t)
	defer database.Close()
	hash, err := auth.HashPassword("unused")
	if err != nil {
		t.Fatal(err)
	}
	user := &db.User{
		Username:     "jdoe",
		PasswordHash: hash,
		Role:         auth.RoleAdmin,
		AuthProvider: db.AuthProviderOIDC,
	}
	if err := database.CreateUser(user); err != nil {
		t.Fatal(err)
	}
	if err := database.BindUserOIDC(user.ID, "https://idp.example", "sub-jdoe"); err != nil {
		t.Fatal(err)
	}

	s := &Server{db: database}
	got, code := s.ensureOIDCUser(&auth.OIDCResult{
		Username:      "jane.doe",
		Issuer:        "https://idp.example",
		Subject:       "sub-jdoe",
		Email:         "jane@example.com",
		EmailVerified: true,
		Role:          auth.RoleViewer,
	}, &auth.OIDCConfig{AllowSignup: true})
	if code != "" || got == nil {
		t.Fatalf("code=%q user=%v", code, got)
	}
	if got.ID != user.ID || got.Username != "jdoe" {
		t.Fatalf("logged into wrong account: id=%d username=%q", got.ID, got.Username)
	}
	if dup, err := database.GetUser("jane.doe"); err != nil || dup != nil {
		t.Fatalf("duplicate account created: %v err=%v", dup, err)
	}
}

// Legacy accounts (provider=oidc, no subject) may be bound exactly once, and
// only when the IdP vouches for the e-mail address.
func TestEnsureOIDCUserLegacyBindRequiresVerifiedEmail(t *testing.T) {
	database := testSetupDB(t)
	defer database.Close()
	hash, err := auth.HashPassword("unused")
	if err != nil {
		t.Fatal(err)
	}
	user := &db.User{
		Username:     "legacy",
		PasswordHash: hash,
		Role:         auth.RoleViewer,
		AuthProvider: db.AuthProviderOIDC,
	}
	if err := database.CreateUser(user); err != nil {
		t.Fatal(err)
	}

	s := &Server{db: database}
	got, code := s.ensureOIDCUser(&auth.OIDCResult{
		Username: "legacy",
		Issuer:   "https://idp.example",
		Subject:  "sub-legacy",
		Email:    "legacy@example.com",
		// EmailVerified deliberately false.
	}, &auth.OIDCConfig{AllowSignup: true})
	if code != "oidc_unverified_email" || got != nil {
		t.Fatalf("code=%q user=%v", code, got)
	}
	if bound, err := database.GetUserByOIDCSubject("https://idp.example", "sub-legacy"); err != nil || bound != nil {
		t.Fatalf("unverified legacy bind happened: user=%v err=%v", bound, err)
	}
}

func TestEnsureOIDCUserLegacyBindRequiresMatchingStoredEmail(t *testing.T) {
	database := testSetupDB(t)
	defer database.Close()
	hash, err := auth.HashPassword("unused")
	if err != nil {
		t.Fatal(err)
	}
	user := &db.User{
		Username:     "legacy",
		PasswordHash: hash,
		Role:         auth.RoleViewer,
		AuthProvider: db.AuthProviderOIDC,
	}
	if err := database.CreateUser(user); err != nil {
		t.Fatal(err)
	}
	if err := database.FillUserIdentityIfEmpty(user.ID, "", "", "legacy@example.com"); err != nil {
		t.Fatal(err)
	}

	s := &Server{db: database}
	mismatched := &auth.OIDCResult{
		Username:      "legacy",
		Issuer:        "https://idp.example",
		Subject:       "sub-legacy",
		Email:         "attacker@example.com",
		EmailVerified: true,
	}
	if got, code := s.ensureOIDCUser(mismatched, &auth.OIDCConfig{AllowSignup: true}); code != "oidc_no_account" || got != nil {
		t.Fatalf("mismatched email: code=%q user=%v", code, got)
	}

	matching := *mismatched
	matching.Email = "LEGACY@example.com"
	got, code := s.ensureOIDCUser(&matching, &auth.OIDCConfig{AllowSignup: true})
	if code != "" || got == nil {
		t.Fatalf("matching email: code=%q user=%v", code, got)
	}
	if got.ID != user.ID {
		t.Fatalf("bound wrong account: id=%d want %d", got.ID, user.ID)
	}
	bound, err := database.GetUserByOIDCSubject("https://idp.example", "sub-legacy")
	if err != nil || bound == nil || bound.ID != user.ID {
		t.Fatalf("subject not bound: user=%v err=%v", bound, err)
	}
}

// New accounts need a verified e-mail when the IdP sends one at all.
func TestEnsureOIDCUserSignupRequiresVerifiedEmail(t *testing.T) {
	database := testSetupDB(t)
	defer database.Close()
	s := &Server{db: database}

	got, code := s.ensureOIDCUser(&auth.OIDCResult{
		Username: "jdoe",
		Issuer:   "https://idp.example",
		Subject:  "sub-jdoe",
		Email:    "jane@example.com",
	}, &auth.OIDCConfig{AllowSignup: true})
	if code != "oidc_unverified_email" || got != nil {
		t.Fatalf("code=%q user=%v", code, got)
	}
	if user, err := database.GetUser("jdoe"); err != nil || user != nil {
		t.Fatalf("account created without verified email: %v err=%v", user, err)
	}

	// Subject-based IdPs without an e-mail claim are still allowed.
	got, code = s.ensureOIDCUser(&auth.OIDCResult{
		Username: "jdoe",
		Issuer:   "https://idp.example",
		Subject:  "sub-jdoe",
	}, &auth.OIDCConfig{AllowSignup: true})
	if code != "" || got == nil {
		t.Fatalf("no-email signup: code=%q user=%v", code, got)
	}
}
