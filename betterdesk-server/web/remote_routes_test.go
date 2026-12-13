package web

import (
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"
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

// newRemoteClientHandler builds a handler with the caller's remote seams and a
// fixed identity, for the guest / legacy / limiter flows.
func newRemoteClientHandler(t *testing.T, viewer *Viewer, opts HandlerOptions) http.Handler {
	t.Helper()
	renderer, err := New(Options{ProductVersion: "9.9.9", AppName: "BetterDesk"})
	if err != nil {
		t.Fatalf("New renderer: %v", err)
	}
	opts.Identity = func(*http.Request) (*Viewer, bool) {
		if viewer == nil {
			return nil, false
		}
		return viewer, true
	}
	return NewHandler(http.NotFoundHandler(), nil, renderer, opts)
}

func guestCookieValue(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	for _, cookie := range rec.Header().Values("Set-Cookie") {
		if strings.HasPrefix(cookie, "bd.guest=") || strings.HasPrefix(cookie, "betterdesk.guest=") {
			parts := strings.SplitN(cookie, ";", 2)
			return strings.TrimPrefix(parts[0], "bd.guest=")
		}
	}
	return ""
}

func fakeGuestMeta() map[string]any {
	return map[string]any{
		"valid":      true,
		"view_only":  true,
		"expires_at": "2099-01-01T00:00:00Z",
		"label":      "Nightly maintenance",
		"devices": []map[string]any{{
			"id":       "abc123",
			"hostname": "desk-1",
			"online":   true,
		}},
	}
}

func TestRemoteGuestRequiresToken(t *testing.T) {
	handler := newRemoteClientHandler(t, nil, HandlerOptions{})
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/remote/guest", nil))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "Invalid guest link") {
		t.Fatal("missing-token page lost the guest copy")
	}
}

func TestRemoteGuestRendersAllowlist(t *testing.T) {
	handler := newRemoteClientHandler(t, nil, HandlerOptions{
		GuestPeers: func(token string) (map[string]any, bool) {
			if token != "gtok" {
				return nil, false
			}
			return fakeGuestMeta(), true
		},
	})
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/remote/guest?t=gtok&lang=pl", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{
		`id="rd-guest-app"`,
		`id="rd-guest-grid"`,
		`id="rd-guest-expiry"`,
		"/css/remote-dashboard.css",
		"/js/i18n-client.js",
		"/js/remote-address-book.js",
		"/js/remote-guest.js",
		"window.__guestAccess",
		"Nightly maintenance",
		`"gtok"`,
		`lang="pl"`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("guest page is missing %q", want)
		}
	}
	if got := guestCookieValue(t, rec); got != "gtok" {
		t.Fatalf("guest cookie = %q, want the token", got)
	}
}

func TestRemoteGuestInvalidTokenIs403(t *testing.T) {
	handler := newRemoteClientHandler(t, nil, HandlerOptions{
		GuestPeers: func(string) (map[string]any, bool) { return nil, false },
	})
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/remote/guest?guest=expired", nil))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "invalid or expired") {
		t.Fatal("invalid-token page lost the guest copy")
	}
}

func TestRemoteGuestRejectsWrites(t *testing.T) {
	handler := newRemoteClientHandler(t, nil, HandlerOptions{
		GuestPeers: func(string) (map[string]any, bool) { return fakeGuestMeta(), true },
	})
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/remote/guest", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("status = %d, want 405", rec.Code)
	}
}

func TestLegacyRemoteAliasesRedirect(t *testing.T) {
	operator := &Viewer{Username: "operator", Role: "admin", Permissions: map[string]bool{"device.connect": true}}
	handler := newRemoteClientHandler(t, operator, HandlerOptions{})

	cases := []struct {
		path string
		want string
	}{
		{"/remote-cdap/abc123", "/remote/abc123?transport=cdap"},
		{"/remote-desktop/abc123", "/remote/abc123"},
		{"/remote-cdap/abc123/", "/remote/abc123?transport=cdap"},
	}
	for _, tc := range cases {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, tc.path, nil))
		if rec.Code != http.StatusFound || rec.Header().Get("Location") != tc.want {
			t.Fatalf("%s: status = %d, location = %q, want %q", tc.path, rec.Code, rec.Header().Get("Location"), tc.want)
		}
	}

	// The device id guard matches the unified viewer.
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/remote-cdap/ab", nil))
	if rec.Code != http.StatusFound || rec.Header().Get("Location") != "/devices" {
		t.Fatalf("short id: status = %d, location = %q", rec.Code, rec.Header().Get("Location"))
	}

	// Anonymous visitors are sent through the client login first.
	rec = httptest.NewRecorder()
	newRemoteClientHandler(t, nil, HandlerOptions{}).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/remote-cdap/abc123", nil))
	if rec.Code != http.StatusFound || rec.Header().Get("Location") != "/remote/login?return=%2Fremote" {
		t.Fatalf("anonymous: status = %d, location = %q", rec.Code, rec.Header().Get("Location"))
	}

	// Operators without device.connect are refused, not redirected.
	rec = httptest.NewRecorder()
	noConnect := &Viewer{Username: "viewer", Role: "viewer", Permissions: map[string]bool{}}
	newRemoteClientHandler(t, noConnect, HandlerOptions{}).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/remote-desktop/abc123", nil))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("no permission: status = %d, want 403", rec.Code)
	}
}

func TestRemotePageRateLimit(t *testing.T) {
	t.Setenv("RDCLIENT_PAGE_RATE_LIMIT_MAX", "2")
	handler := newLoginTestHandler(t)

	for i := 0; i < 2; i++ {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/remote/login", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("request %d: status = %d", i+1, rec.Code)
		}
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/remote/login", nil))
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("third request: status = %d, want 429", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "Too many remote page requests") {
		t.Fatalf("429 body = %q", rec.Body.String())
	}

	// The permanent redirect is deliberately outside the budget.
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/remote-dashboard", nil))
	if rec.Code != http.StatusMovedPermanently {
		t.Fatalf("/remote-dashboard: status = %d, want 301", rec.Code)
	}
}

func guestRemoteView(token string) *RemoteView {
	return &RemoteView{
		DeviceID:       "abc123",
		DeviceName:     "desk-1",
		ServerPubKey:   "TESTPUBKEY==",
		Capabilities:   map[string]any{"transport": "rd", "guest_access": true, "guest_view_only": true, "guest_peer_ids": []string{"abc123"}},
		Connection:     map[string]any{"p2p_first": true},
		GuestToken:     token,
		GuestExpiresAt: time.Date(2099, 1, 1, 0, 0, 0, 0, time.UTC),
	}
}

func TestRemoteViewerGuestGrantRenders(t *testing.T) {
	handler := newRemoteClientHandler(t, nil, HandlerOptions{
		GuestView: func(_ *http.Request, deviceID, token string) (*RemoteView, bool) {
			if deviceID != "abc123" || token != "gtok" {
				return nil, false
			}
			return guestRemoteView(token), true
		},
	})
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/remote/abc123?guest=gtok", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{
		`id="rd-viewer-shell"`,
		`"guest_access":true`,
		`"guest_view_only":true`,
		`"guest_peer_ids":["abc123"]`,
		"window.__guestToken",
		`"gtok"`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("guest viewer is missing %q", want)
		}
	}
	if got := guestCookieValue(t, rec); got != "gtok" {
		t.Fatalf("guest cookie = %q, want a refresh", got)
	}
}

func TestRemoteViewerGuestCookieAloneRenders(t *testing.T) {
	handler := newRemoteClientHandler(t, nil, HandlerOptions{
		GuestView: func(_ *http.Request, _, token string) (*RemoteView, bool) {
			return guestRemoteView(token), true
		},
	})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/remote/abc123", nil)
	req.AddCookie(&http.Cookie{Name: "bd.guest", Value: "cookietok"})
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), `"guest_access":true`) {
		t.Fatal("cookie-backed guest view lost the guest capabilities")
	}
}

func TestRemoteViewerExplicitBadGuestTokenIs403(t *testing.T) {
	handler := newRemoteClientHandler(t, nil, HandlerOptions{
		GuestView: func(*http.Request, string, string) (*RemoteView, bool) { return nil, false },
	})
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/remote/abc123?t=expired", nil))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "does not allow this device") {
		t.Fatal("explicit guest refusal lost the guest copy")
	}
}

func TestRemoteViewerStaleGuestCookieFallsBackToLogin(t *testing.T) {
	handler := newRemoteClientHandler(t, nil, HandlerOptions{
		GuestView: func(*http.Request, string, string) (*RemoteView, bool) { return nil, false },
	})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/remote/abc123", nil)
	req.AddCookie(&http.Cookie{Name: "bd.guest", Value: "stale"})
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusFound || rec.Header().Get("Location") != "/remote/login?return=%2Fremote%2Fabc123" {
		t.Fatalf("status = %d, location = %q", rec.Code, rec.Header().Get("Location"))
	}
}

func TestRemoteViewerGuestSkippedForRemoteTargets(t *testing.T) {
	called := false
	handler := newRemoteClientHandler(t, nil, HandlerOptions{
		GuestView: func(*http.Request, string, string) (*RemoteView, bool) {
			called = true
			return guestRemoteView("gtok"), true
		},
	})
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/remote/rt_1?guest=gtok", nil))
	if rec.Code != http.StatusFound || rec.Header().Get("Location") != "/remote/login?return=%2Fremote%2Frt_1%3Fguest%3Dgtok" {
		t.Fatalf("status = %d, location = %q", rec.Code, rec.Header().Get("Location"))
	}
	if called {
		t.Fatal("rt_ targets must never consult the guest grant")
	}
}

func TestRemoteViewerMeshShareRenders(t *testing.T) {
	handler := newRemoteClientHandler(t, nil, HandlerOptions{
		MeshShare: func(_ *http.Request, deviceID, token string) (*RemoteView, bool) {
			if deviceID != "abc123" || token != "share1" {
				return nil, false
			}
			return &RemoteView{
				DeviceID:     "abc123",
				DeviceName:   "desk-1",
				ServerPubKey: "TESTPUBKEY==",
				Capabilities: map[string]any{"transport": "mesh", "mesh_share": true, "mesh_view_only": true},
				Connection:   map[string]any{},
			}, true
		},
	})
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/remote/abc123?mesh_share=share1", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{`"mesh_share":true`, `"mesh_view_only":true`, `"transport":"mesh"`} {
		if !strings.Contains(body, want) {
			t.Fatalf("mesh viewer is missing %q", want)
		}
	}
	if got := guestCookieValue(t, rec); got != "" {
		t.Fatalf("mesh share must not mint a guest cookie, got %q", got)
	}
}
