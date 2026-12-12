package api

import (
	"net/http"
	"net/http/httptest"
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
