package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/unitronix/betterdesk-server/auth"
	"github.com/unitronix/betterdesk-server/config"
	"github.com/unitronix/betterdesk-server/db"
)

func TestHandleOIDCSessionRedirectIssuesGoConsoleSession(t *testing.T) {
	database, err := db.OpenSQLite(t.TempDir() + "/oidc-session.sqlite")
	if err != nil {
		t.Fatalf("open database: %v", err)
	}
	defer database.Close()
	if err := database.Migrate(); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	if err := database.CreateUser(&db.User{
		Username:     "sso.user",
		PasswordHash: "hash",
		Role:         "viewer",
		AuthProvider: db.AuthProviderLocal,
	}); err != nil {
		t.Fatalf("create user: %v", err)
	}

	cfg := config.DefaultConfig()
	cfg.ConsoleUI = "go"
	provider := auth.NewOIDCProvider(&auth.OIDCConfig{Enabled: true, ClientID: "test-client"})
	defer provider.Close()

	srv := &Server{
		cfg:             cfg,
		db:              database,
		oidcProvider:    provider,
		browserSessions: newBrowserSessionStore(database),
	}

	code, err := provider.StoreAuthCode("jwt-token", "sso.user", "viewer", "/devices")
	if err != nil {
		t.Fatalf("store auth code: %v", err)
	}

	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/api/auth/oidc/session?code="+code, nil)
	request.RemoteAddr = "192.0.2.10:1234"
	srv.handleOIDCSessionRedirect(recorder, request)

	if recorder.Code != http.StatusFound {
		t.Fatalf("status = %d, want 302: %s", recorder.Code, recorder.Body.String())
	}
	if location := recorder.Header().Get("Location"); location != "/devices" {
		t.Fatalf("location = %q, want /devices", location)
	}
	found := false
	for _, cookie := range recorder.Result().Cookies() {
		if cookie.Name == browserSessionCookie && cookie.Value != "" {
			found = true
		}
	}
	if !found {
		t.Fatalf("console session cookie missing: %v", recorder.Result().Cookies())
	}

	// The one-time code must not work twice.
	replay := httptest.NewRecorder()
	replayRequest := httptest.NewRequest(http.MethodGet, "/api/auth/oidc/session?code="+code, nil)
	srv.handleOIDCSessionRedirect(replay, replayRequest)
	if replay.Code != http.StatusFound {
		t.Fatalf("replay status = %d, want 302", replay.Code)
	}
	if location := replay.Header().Get("Location"); !strings.Contains(location, "error=oidc_invalid") {
		t.Fatalf("replay location = %q, want oidc_invalid", location)
	}
}

// newOIDCTOTPConsoleServer builds a Go-console server with one TOTP-enabled
// operator, the shape the callback parks for the optional second factor.
func newOIDCTOTPConsoleServer(t *testing.T) *Server {
	t.Helper()
	database, err := db.OpenSQLite(t.TempDir() + "/oidc-totp.sqlite")
	if err != nil {
		t.Fatalf("open database: %v", err)
	}
	t.Cleanup(func() { database.Close() })
	if err := database.Migrate(); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	if err := database.CreateUser(&db.User{
		Username:     "sso.user",
		PasswordHash: "hash",
		Role:         auth.RoleOperator,
		AuthProvider: db.AuthProviderLocal,
		TOTPEnabled:  true,
		TOTPSecret:   "JBSWY3DPEHPK3PXP",
	}); err != nil {
		t.Fatalf("create user: %v", err)
	}

	cfg := config.DefaultConfig()
	cfg.ConsoleUI = "go"
	provider := auth.NewOIDCProvider(&auth.OIDCConfig{Enabled: true, ClientID: "test-client"})
	t.Cleanup(provider.Close)
	return &Server{
		cfg:             cfg,
		db:              database,
		oidcProvider:    provider,
		browserSessions: newBrowserSessionStore(database),
	}
}

// pendingFromLocation pulls the one-time pending token out of the /login redirect.
func pendingFromLocation(t *testing.T, location string) string {
	t.Helper()
	parsed, err := url.Parse(location)
	if err != nil {
		t.Fatalf("parse location %q: %v", location, err)
	}
	if parsed.Query().Get("oidc_2fa") != "1" {
		t.Fatalf("location %q missing oidc_2fa marker", location)
	}
	pending := parsed.Query().Get("pending")
	if pending == "" {
		t.Fatalf("location %q missing pending token", location)
	}
	return pending
}

// The owner-approved behaviour: an SSO login for a TOTP-enabled account parks
// the session and offers confirm-or-skip; skipping signs the operator in.
func TestHandleOIDCSessionRedirectParksOptional2FAAndSkips(t *testing.T) {
	srv := newOIDCTOTPConsoleServer(t)

	code, err := srv.oidcProvider.StorePartialAuthCode("partial-token", "sso.user", auth.RoleOperator, "/devices")
	if err != nil {
		t.Fatalf("store partial auth code: %v", err)
	}

	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/api/auth/oidc/session?code="+code, nil)
	request.RemoteAddr = "192.0.2.10:1234"
	srv.handleOIDCSessionRedirect(recorder, request)

	if recorder.Code != http.StatusFound {
		t.Fatalf("status = %d, want 302: %s", recorder.Code, recorder.Body.String())
	}
	location := recorder.Header().Get("Location")
	if !strings.HasPrefix(location, "/login?oidc_2fa=1&pending=") {
		t.Fatalf("location = %q, want the optional-2FA login redirect", location)
	}
	if parsed, _ := url.Parse(location); parsed.Query().Get("return_url") != "/devices" {
		t.Fatalf("location = %q, want return_url=/devices", location)
	}
	pending := pendingFromLocation(t, location)

	skipRecorder := httptest.NewRecorder()
	body := strings.NewReader(`{"pending_token":"` + pending + `"}`)
	skipRequest := httptest.NewRequest(http.MethodPost, "/api/panel/session/totp/skip", body)
	skipRequest.RemoteAddr = "192.0.2.10:1234"
	srv.handlePanelBrowserSessionTOTPSkip(skipRecorder, skipRequest)

	if skipRecorder.Code != http.StatusOK {
		t.Fatalf("skip status = %d, want 200: %s", skipRecorder.Code, skipRecorder.Body.String())
	}
	var response map[string]any
	if err := json.Unmarshal(skipRecorder.Body.Bytes(), &response); err != nil {
		t.Fatalf("parse skip response: %v", err)
	}
	if response["skipped_2fa"] != true || response["username"] != "sso.user" {
		t.Fatalf("skip response = %#v", response)
	}
	if response["return_url"] != "/devices" {
		t.Fatalf("skip return_url = %#v, want /devices", response["return_url"])
	}
	hasSession := false
	for _, cookie := range skipRecorder.Result().Cookies() {
		if cookie.Name == browserSessionCookie && cookie.Value != "" {
			hasSession = true
		}
	}
	if !hasSession {
		t.Fatalf("console session cookie missing: %v", skipRecorder.Result().Cookies())
	}

	// The pending token is one-shot.
	again := httptest.NewRecorder()
	againRequest := httptest.NewRequest(http.MethodPost, "/api/panel/session/totp/skip", strings.NewReader(`{"pending_token":"`+pending+`"}`))
	againRequest.RemoteAddr = "192.0.2.10:1234"
	srv.handlePanelBrowserSessionTOTPSkip(again, againRequest)
	if again.Code != http.StatusUnauthorized {
		t.Fatalf("second skip status = %d, want 401", again.Code)
	}
}

// A password-login pending must never skip the second factor; only OIDC login
// pendings set AllowSkip.
func TestPanelSessionTOTPSkipRejectsPasswordLogin(t *testing.T) {
	srv := newOIDCTOTPConsoleServer(t)

	srv.browserSessions.putPendingTOTP("password-pending", "sso.user")

	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "/api/panel/session/totp/skip", strings.NewReader(`{"pending_token":"password-pending"}`))
	request.RemoteAddr = "192.0.2.10:1234"
	srv.handlePanelBrowserSessionTOTPSkip(recorder, request)

	if recorder.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401: %s", recorder.Code, recorder.Body.String())
	}
	for _, cookie := range recorder.Result().Cookies() {
		if cookie.Name == browserSessionCookie && cookie.Value != "" {
			t.Fatalf("password login obtained a session by skipping 2FA")
		}
	}
}
