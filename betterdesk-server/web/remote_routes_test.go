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

func newRemoteDashboardHandler(t *testing.T, viewer *Viewer) http.Handler {
	t.Helper()
	renderer, err := New(Options{ProductVersion: "9.9.9", AppName: "BetterDesk"})
	if err != nil {
		t.Fatalf("New renderer: %v", err)
	}
	identity := func(*http.Request) (*Viewer, bool) {
		if viewer == nil {
			return nil, false
		}
		return viewer, true
	}
	return NewHandler(http.NotFoundHandler(), nil, renderer, HandlerOptions{Identity: identity})
}

func TestRemoteDashboardRenders(t *testing.T) {
	handler := newRemoteDashboardHandler(t, &Viewer{
		Username:    "operator",
		Role:        "admin",
		Permissions: map[string]bool{"device.connect": true},
	})
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/remote?lang=pl", nil))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{
		`class="rd-desk-app remote-dashboard-layout"`,
		`id="rd-desk-quick-id"`,
		`id="rd-desk-grid"`,
		"/css/remote-dashboard.css",
		"/css/mobile-shell.css",
		"/js/i18n-client.js",
		"/js/utils.js",
		"/js/bdclient_dashboard_api.js",
		"/js/remote-address-book.js",
		"/js/remote-dashboard.js",
		`"username":"operator"`,
		"window.BetterDesk",
		"translations:",
		"availableLanguages:",
		`lang="pl"`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("dashboard is missing %q", want)
		}
	}
}

func TestRemoteDashboardRedirectsAnonymousVisitors(t *testing.T) {
	handler := newRemoteDashboardHandler(t, nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/remote", nil))
	if rec.Code != http.StatusFound || rec.Header().Get("Location") != "/remote/login?return=%2Fremote" {
		t.Fatalf("status = %d, location = %q", rec.Code, rec.Header().Get("Location"))
	}
}

func TestRemoteDashboardRejectsOperatorsWithoutConnect(t *testing.T) {
	handler := newRemoteDashboardHandler(t, &Viewer{
		Username:    "viewer",
		Role:        "viewer",
		Permissions: map[string]bool{"device.view": true},
	})
	for _, path := range []string{"/remote", "/remote/"} {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusForbidden {
			t.Fatalf("%s status = %d, want 403", path, rec.Code)
		}
	}
}

func TestRemoteDashboardSignsOutDesktopAccounts(t *testing.T) {
	handler := newRemoteDashboardHandler(t, &Viewer{
		Username:    "desktop",
		Role:        "pro",
		Permissions: map[string]bool{"device.connect": true},
	})
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/remote", nil))
	if rec.Code != http.StatusFound || rec.Header().Get("Location") != "/remote/login?return=%2Fremote" {
		t.Fatalf("status = %d, location = %q", rec.Code, rec.Header().Get("Location"))
	}
	cookies := rec.Header().Values("Set-Cookie")
	cleared := 0
	for _, cookie := range cookies {
		if strings.HasPrefix(cookie, "bd_console_session=") || strings.HasPrefix(cookie, "bd_console_csrf=") {
			cleared++
		}
	}
	if cleared != 2 {
		t.Fatalf("session cookies were not cleared: %v", cookies)
	}
}

func TestRemoteDashboardRejectsWrites(t *testing.T) {
	handler := newRemoteDashboardHandler(t, &Viewer{
		Username:    "operator",
		Role:        "admin",
		Permissions: map[string]bool{"device.connect": true},
	})
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/remote", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("status = %d, want 405", rec.Code)
	}
}

func TestRemoteDashboardLegacyRedirect(t *testing.T) {
	handler := newRemoteDashboardHandler(t, nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/remote-dashboard", nil))
	if rec.Code != http.StatusMovedPermanently || rec.Header().Get("Location") != "/remote" {
		t.Fatalf("status = %d, location = %q", rec.Code, rec.Header().Get("Location"))
	}
}

func TestSetLanguagePersistsCookie(t *testing.T) {
	handler := newLoginTestHandler(t)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/i18n/set/pl", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	if cookie := rec.Header().Get("Set-Cookie"); !strings.Contains(cookie, "betterdesk_lang=pl") {
		t.Fatalf("language cookie missing: %q", cookie)
	}

	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/i18n/set/xx-unknown", nil))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("unknown language status = %d, want 400", rec.Code)
	}
}

func TestScriptJSONCannotCloseScriptBlock(t *testing.T) {
	data := &PageData{}
	got := string(data.ScriptJSON(map[string]string{"value": "</script><script>alert(1)</script>&"}))
	for _, forbidden := range []string{"</script>", "<script>", "&"} {
		if strings.Contains(got, forbidden) {
			t.Fatalf("ScriptJSON left %q unescaped: %s", forbidden, got)
		}
	}
}

func newRemoteViewerHandler(t *testing.T, viewer *Viewer, view *RemoteView) http.Handler {
	t.Helper()
	renderer, err := New(Options{ProductVersion: "9.9.9", AppName: "BetterDesk"})
	if err != nil {
		t.Fatalf("New renderer: %v", err)
	}
	identity := func(*http.Request) (*Viewer, bool) {
		if viewer == nil {
			return nil, false
		}
		return viewer, true
	}
	remoteView := func(*http.Request, string) (*RemoteView, bool) {
		if view == nil {
			return nil, false
		}
		return view, true
	}
	return NewHandler(http.NotFoundHandler(), nil, renderer, HandlerOptions{Identity: identity, RemoteView: remoteView})
}

func TestRemoteViewerRenders(t *testing.T) {
	handler := newRemoteViewerHandler(t,
		&Viewer{Username: "operator", Role: "admin", Permissions: map[string]bool{"device.connect": true}},
		&RemoteView{
			DeviceID:     "abc123",
			DeviceName:   `Desk </script><img src=x onerror=alert(1)>`,
			ServerPubKey: "TESTPUBKEY==",
			Capabilities: map[string]any{"transport": "cdap", "os_agent": true},
			Connection:   map[string]any{"p2p_first": true},
		})
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/remote/abc123?lang=pl", nil))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{
		`class="viewer-body"`,
		`id="rd-viewer-shell"`,
		`id="session-panel-template"`,
		`id="rd-mobile-toolbar"`,
		"/css/remote.css",
		"/js/bdclient/client.js",
		"/js/bdclient/remote-target.js",
		"/js/bdclient/mesh-adapter.js",
		"/js/remote.js",
		"window.BetterDesk",
		"window.__initialDeviceId",
		`"transport":"cdap"`,
		"TESTPUBKEY==",
		`lang="pl"`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("viewer is missing %q", want)
		}
	}
	// The device name reaches the inline script; ScriptJSON must keep it from
	// closing the block or introducing markup.
	if strings.Contains(body, "<img src=x onerror") {
		t.Fatal("device name escaped its script context")
	}
	if !strings.Contains(body, `\u003c/script\u003e`) {
		t.Fatal("device name was not JSON-escaped into the initial session block")
	}
}

func TestRemoteViewerRedirectsAnonymousVisitors(t *testing.T) {
	handler := newRemoteViewerHandler(t, nil, nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/remote/abc123", nil))
	if rec.Code != http.StatusFound || rec.Header().Get("Location") != "/remote/login?return=%2Fremote%2Fabc123" {
		t.Fatalf("status = %d, location = %q", rec.Code, rec.Header().Get("Location"))
	}
}

func TestRemoteViewerSignsOutDesktopAccounts(t *testing.T) {
	handler := newRemoteViewerHandler(t,
		&Viewer{Username: "desktop", Role: "pro", Permissions: map[string]bool{"device.connect": true}}, nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/remote/abc123", nil))
	if rec.Code != http.StatusFound || rec.Header().Get("Location") != "/remote/login?return=%2Fremote%2Fabc123" {
		t.Fatalf("status = %d, location = %q", rec.Code, rec.Header().Get("Location"))
	}
	cookies := rec.Header().Values("Set-Cookie")
	cleared := 0
	for _, cookie := range cookies {
		if strings.HasPrefix(cookie, "bd_console_session=") || strings.HasPrefix(cookie, "bd_console_csrf=") {
			cleared++
		}
	}
	if cleared != 2 {
		t.Fatalf("session cookies were not cleared: %v", cookies)
	}
}

func TestRemoteViewerRequiresConnectPermission(t *testing.T) {
	handler := newRemoteViewerHandler(t,
		&Viewer{Username: "viewer", Role: "viewer", Permissions: map[string]bool{"device.view": true}}, nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/remote/abc123", nil))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403", rec.Code)
	}
}

func TestRemoteViewerTargetsNeedTargetPermission(t *testing.T) {
	handler := newRemoteViewerHandler(t,
		&Viewer{Username: "operator", Role: "admin", Permissions: map[string]bool{"device.connect": true}},
		&RemoteView{DeviceID: "rt_1", DeviceName: "RDP host", Capabilities: map[string]any{"transport": "rdp"}})
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/remote/rt_1", nil))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403 without remote_target.connect", rec.Code)
	}

	handler = newRemoteViewerHandler(t,
		&Viewer{Username: "operator", Role: "admin", Permissions: map[string]bool{"remote_target.connect": true}},
		&RemoteView{DeviceID: "rt_1", DeviceName: "RDP host", Capabilities: map[string]any{"transport": "rdp"}})
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/remote/rt_1", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 with remote_target.connect", rec.Code)
	}
}

func TestRemoteViewerMissingDeviceIs404(t *testing.T) {
	handler := newRemoteViewerHandler(t,
		&Viewer{Username: "operator", Role: "admin", Permissions: map[string]bool{"device.connect": true}}, nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/remote/abc123", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
}

func TestRemoteViewerInvalidDeviceIDRedirectsToDevices(t *testing.T) {
	handler := newRemoteViewerHandler(t,
		&Viewer{Username: "operator", Role: "admin", Permissions: map[string]bool{"device.connect": true}}, nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/remote/ab", nil))
	if rec.Code != http.StatusFound || rec.Header().Get("Location") != "/devices" {
		t.Fatalf("status = %d, location = %q", rec.Code, rec.Header().Get("Location"))
	}
}

func TestRemoteViewerRejectsWrites(t *testing.T) {
	handler := newRemoteViewerHandler(t,
		&Viewer{Username: "operator", Role: "admin", Permissions: map[string]bool{"device.connect": true}}, nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/remote/abc123", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("status = %d, want 405", rec.Code)
	}
}
