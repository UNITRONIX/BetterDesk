package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/unitronix/betterdesk-server/auth"
	"github.com/unitronix/betterdesk-server/db"
)

func createIdentityUser(t *testing.T, srv *Server, username, password, role string) *db.User {
	t.Helper()
	hash, err := auth.HashPassword(password)
	if err != nil {
		t.Fatalf("hash password: %v", err)
	}
	user := &db.User{
		Username:     username,
		PasswordHash: hash,
		Role:         role,
		AuthProvider: db.AuthProviderLocal,
	}
	if err := srv.db.CreateUser(user); err != nil {
		t.Fatalf("create user: %v", err)
	}
	return user
}

func storeIdentityToken(t *testing.T, srv *Server, plain, purpose, username, role string, ttl time.Duration) {
	t.Helper()
	store, ok := srv.db.(db.AuthTokenStore)
	if !ok {
		t.Fatal("database does not implement AuthTokenStore")
	}
	now := time.Now()
	err := store.CreateAuthToken(&db.AuthToken{
		TokenHash: hashPanelToken(plain),
		Purpose:   purpose,
		Username:  username,
		Role:      role,
		CreatedAt: now,
		ExpiresAt: now.Add(ttl),
	})
	if err != nil {
		t.Fatalf("store token: %v", err)
	}
}

func TestPanelPasswordReset(t *testing.T) {
	srv, base := panelGroupTestServer(t, 19986)
	createIdentityUser(t, srv, "reset-target", "old-password", auth.RoleViewer)
	storeIdentityToken(t, srv, "known-reset-token", db.AuthTokenPurposePasswordReset, "reset-target", "", time.Hour)

	response, body := doPanelJSON(t, http.MethodPost, base+"/api/panel/auth/reset", map[string]any{
		"token": "known-reset-token", "password": "brand-new-password",
	})
	if response.StatusCode != http.StatusOK {
		t.Fatalf("reset status = %d, body = %#v", response.StatusCode, body)
	}
	user, err := srv.db.GetUser("reset-target")
	if err != nil || user == nil {
		t.Fatalf("reset target missing: %v", err)
	}
	if !auth.VerifyPassword(user.PasswordHash, "brand-new-password") {
		t.Fatal("new password was not stored")
	}

	response, _ = doPanelJSON(t, http.MethodPost, base+"/api/panel/auth/reset", map[string]any{
		"token": "known-reset-token", "password": "another-password",
	})
	if response.StatusCode != http.StatusBadRequest {
		t.Fatalf("reused token status = %d, want 400", response.StatusCode)
	}

	response, _ = doPanelJSON(t, http.MethodPost, base+"/api/panel/auth/reset", map[string]any{
		"token": "unknown-token", "password": "short",
	})
	if response.StatusCode != http.StatusBadRequest {
		t.Fatalf("short password status = %d, want 400", response.StatusCode)
	}
}

func TestPanelInviteAccept(t *testing.T) {
	srv, base := panelGroupTestServer(t, 19987)
	store, _ := srv.db.(db.AuthTokenStore)
	now := time.Now()
	if err := store.CreateAuthToken(&db.AuthToken{
		TokenHash: hashPanelToken("invite-token-abc"),
		Purpose:   db.AuthTokenPurposeInvite,
		Username:  "invited-operator",
		Email:     "invitee@example.com",
		Role:      auth.RoleOperator,
		CreatedAt: now,
		ExpiresAt: now.Add(time.Hour),
	}); err != nil {
		t.Fatalf("store invite: %v", err)
	}

	resp, err := http.Get(base + "/api/panel/auth/invite-preview?token=invite-token-abc")
	if err != nil {
		t.Fatal(err)
	}
	var preview map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&preview)
	resp.Body.Close()
	if preview["valid"] != true || preview["username"] != "invited-operator" {
		t.Fatalf("preview = %#v", preview)
	}

	response, body := doPanelJSON(t, http.MethodPost, base+"/api/panel/auth/accept-invite", map[string]any{
		"token": "invite-token-abc", "password": "chosen-password",
	})
	if response.StatusCode != http.StatusCreated {
		t.Fatalf("accept status = %d, body = %#v", response.StatusCode, body)
	}
	user, err := srv.db.GetUser("invited-operator")
	if err != nil || user == nil || user.Role != auth.RoleOperator {
		t.Fatalf("invited user = %#v, err = %v", user, err)
	}
	if !auth.VerifyPassword(user.PasswordHash, "chosen-password") {
		t.Fatal("invite password was not stored")
	}
	if _, _, email, _ := srv.db.GetUserIdentity(user.ID); email != "invitee@example.com" {
		t.Fatalf("invite email = %q", email)
	}

	response, _ = doPanelJSON(t, http.MethodPost, base+"/api/panel/auth/accept-invite", map[string]any{
		"token": "invite-token-abc", "password": "second-attempt",
	})
	if response.StatusCode != http.StatusBadRequest && response.StatusCode != http.StatusConflict {
		t.Fatalf("reused invite status = %d", response.StatusCode)
	}
}

func accountRequest(method, target, username, role, body string) *http.Request {
	var req *http.Request
	if body == "" {
		req = httptest.NewRequest(method, target, nil)
	} else {
		req = httptest.NewRequest(method, target, strings.NewReader(body))
	}
	ctx := context.WithValue(req.Context(), ctxKeyUsername, username)
	ctx = context.WithValue(ctx, ctxKeyRole, role)
	return req.WithContext(ctx)
}

func TestPanelAccountPassword(t *testing.T) {
	srv, _ := panelGroupTestServer(t, 19988)
	createIdentityUser(t, srv, "account-user", "current-secret", auth.RoleAdmin)

	wrong := httptest.NewRecorder()
	srv.handlePanelAccountPassword(wrong, accountRequest(http.MethodPost, "/api/panel/account/password",
		"account-user", auth.RoleAdmin,
		`{"current_password":"nope","new_password":"a-new-password"}`))
	if wrong.Code != http.StatusForbidden {
		t.Fatalf("wrong password status = %d, body = %s", wrong.Code, wrong.Body.String())
	}

	ok := httptest.NewRecorder()
	srv.handlePanelAccountPassword(ok, accountRequest(http.MethodPost, "/api/panel/account/password",
		"account-user", auth.RoleAdmin,
		`{"current_password":"current-secret","new_password":"a-new-password"}`))
	if ok.Code != http.StatusOK {
		t.Fatalf("change status = %d, body = %s", ok.Code, ok.Body.String())
	}
	user, _ := srv.db.GetUser("account-user")
	if !auth.VerifyPassword(user.PasswordHash, "a-new-password") {
		t.Fatal("new password not stored")
	}

	profile := httptest.NewRecorder()
	srv.handlePanelAccountGet(profile, accountRequest(http.MethodGet, "/api/panel/account", "account-user", auth.RoleAdmin, ""))
	if profile.Code != http.StatusOK {
		t.Fatalf("profile status = %d", profile.Code)
	}
	var payload map[string]any
	_ = json.Unmarshal(profile.Body.Bytes(), &payload)
	if payload["username"] != "account-user" || payload["can_change_password"] != true {
		t.Fatalf("profile = %#v", payload)
	}
}

func TestPanelAccountTOTP(t *testing.T) {
	srv, _ := panelGroupTestServer(t, 19989)
	createIdentityUser(t, srv, "totp-user", "password-123", auth.RoleAdmin)

	setup := httptest.NewRecorder()
	srv.handlePanelAccountTOTPSetup(setup, accountRequest(http.MethodPost, "/api/panel/account/totp/setup",
		"totp-user", auth.RoleAdmin, "{}"))
	if setup.Code != http.StatusOK {
		t.Fatalf("setup status = %d, body = %s", setup.Code, setup.Body.String())
	}
	var setupBody struct {
		Secret string `json:"secret"`
	}
	_ = json.Unmarshal(setup.Body.Bytes(), &setupBody)
	if setupBody.Secret == "" {
		t.Fatal("setup did not return a secret")
	}

	code, err := auth.ComputeTOTP(setupBody.Secret, time.Now())
	if err != nil {
		t.Fatalf("compute totp: %v", err)
	}
	enable := httptest.NewRecorder()
	srv.handlePanelAccountTOTPEnable(enable, accountRequest(http.MethodPost, "/api/panel/account/totp/enable",
		"totp-user", auth.RoleAdmin, `{"code":"`+code+`"}`))
	if enable.Code != http.StatusOK {
		t.Fatalf("enable status = %d, body = %s", enable.Code, enable.Body.String())
	}
	var enableBody struct {
		RecoveryCodes []string `json:"recovery_codes"`
	}
	_ = json.Unmarshal(enable.Body.Bytes(), &enableBody)
	if len(enableBody.RecoveryCodes) == 0 {
		t.Fatal("enable did not return recovery codes")
	}

	user, _ := srv.db.GetUser("totp-user")
	if !user.TOTPEnabled || user.TOTPRecoveryCodes == "" {
		t.Fatal("totp state was not persisted")
	}

	disable := httptest.NewRecorder()
	srv.handlePanelAccountTOTPDisable(disable, accountRequest(http.MethodPost, "/api/panel/account/totp/disable",
		"totp-user", auth.RoleAdmin, `{"password":"password-123"}`))
	if disable.Code != http.StatusOK {
		t.Fatalf("disable status = %d, body = %s", disable.Code, disable.Body.String())
	}
	user, _ = srv.db.GetUser("totp-user")
	if user.TOTPEnabled || user.TOTPRecoveryCodes != "" {
		t.Fatal("totp state was not cleared")
	}
}

func TestConsoleBaseURLPrefersConfiguredPublicURL(t *testing.T) {
	srv, _ := panelGroupTestServer(t, 19990)
	if err := srv.db.SetConfig("oidc.panel_url", "https://panel.example.com"); err != nil {
		t.Fatalf("set panel url: %v", err)
	}
	req := httptest.NewRequest(http.MethodPost, "http://evil.example/api/panel/auth/forgot", nil)
	req.Host = "evil.example"
	if got := srv.consoleBaseURL(req); got != "https://panel.example.com" {
		t.Fatalf("consoleBaseURL = %q, want configured public URL", got)
	}
}
