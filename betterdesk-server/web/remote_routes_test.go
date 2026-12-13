package web

import (
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
)

var expiredFlagPattern = regexp.MustCompile(`sessionExpired:\s+true\s*,`)

func TestNormalizeRemoteReturnURL(t *testing.T) {
	valid := []string{
		"/remote",
		"/remote/",
		"/remote/abc123",
		"/remote/abc123?transport=cdap",
		"/remote/abc123?guest=token#x",
	}
	for _, raw := range valid {
		if got := normalizeRemoteReturnURL(raw); got != raw {
			t.Errorf("normalizeRemoteReturnURL(%q) = %q, want it unchanged", raw, got)
		}
	}

	invalid := []string{
		"",
		"/",
		"/devices",
		"/remote/login",
		"/remote/login/",
		"https://evil.example/remote",
		"//evil.example/remote",
		"/remote\\evil",
		"/remote/%0aSet-Cookie:x",
		"/remote/%5c",
		"remote",
	}
	for _, raw := range invalid {
		if got := normalizeRemoteReturnURL(raw); got != "" {
			t.Errorf("normalizeRemoteReturnURL(%q) = %q, want empty", raw, got)
		}
	}
}

func TestRemoteLoginRenders(t *testing.T) {
	handler := newLoginTestHandler(t)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/remote/login?return=%2Fremote%2Fabc%3Ftransport%3Dcdap&expired=1&lang=pl", nil)
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{
		"rdclient-login-page",
		`id="rdclient-login-form"`,
		`id="rdclient-totp-form"`,
		"/js/bdclient_login.js",
		"/js/rdclientSecureStore.js",
		"/css/bdclient-login.css",
		"/css/ux36/tokens.css",
		"/remote/abc?transport=cdap",
		`lang="pl"`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("login page is missing %q", want)
		}
	}
	// html/template pads literals inside script blocks, so match the value, not
	// the exact spacing.
	if !expiredFlagPattern.MatchString(body) {
		t.Fatal("sessionExpired flag did not reach the page")
	}
	if cookie := rec.Header().Get("Set-Cookie"); !strings.Contains(cookie, "betterdesk_lang=pl") {
		t.Fatalf("?lang=pl did not persist the language cookie: %q", cookie)
	}
}

func TestRemoteLoginRedirectsAuthenticatedOperator(t *testing.T) {
	renderer, err := New(Options{ProductVersion: "9.9.9", AppName: "BetterDesk"})
	if err != nil {
		t.Fatalf("New renderer: %v", err)
	}
	identity := func(*http.Request) (*Viewer, bool) {
		return &Viewer{
			Username:    "operator",
			Role:        "admin",
			Permissions: map[string]bool{"device.connect": true},
		}, true
	}
	handler := NewHandler(http.NotFoundHandler(), nil, renderer, HandlerOptions{Identity: identity})

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/remote/login?return=%2Fremote%2Fabc", nil))
	if rec.Code != http.StatusFound || rec.Header().Get("Location") != "/remote/abc" {
		t.Fatalf("status = %d, location = %q", rec.Code, rec.Header().Get("Location"))
	}

	// An unsafe return target collapses to the remote dashboard, never off-site.
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/remote/login?return=https%3A%2F%2Fevil.example", nil))
	if rec.Code != http.StatusFound || rec.Header().Get("Location") != "/remote" {
		t.Fatalf("unsafe return: status = %d, location = %q", rec.Code, rec.Header().Get("Location"))
	}
}

func TestRemoteLoginStaysForOperatorWithoutConnect(t *testing.T) {
	renderer, err := New(Options{ProductVersion: "9.9.9", AppName: "BetterDesk"})
	if err != nil {
		t.Fatalf("New renderer: %v", err)
	}
	identity := func(*http.Request) (*Viewer, bool) {
		return &Viewer{Username: "viewer", Role: "viewer", Permissions: map[string]bool{}}, true
	}
	handler := NewHandler(http.NotFoundHandler(), nil, renderer, HandlerOptions{Identity: identity})

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/remote/login", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want the sign-in page", rec.Code)
	}
}

func TestRemoteLoginRejectsWrites(t *testing.T) {
	handler := newLoginTestHandler(t)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/remote/login", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("status = %d, want 405", rec.Code)
	}
}
