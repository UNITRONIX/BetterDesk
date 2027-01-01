package web

import (
	"encoding/json"
	"html"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
)

func testViewer() *Viewer {
	sections := map[string]int{}
	for _, page := range consolePages {
		if page.Section != "" {
			sections[page.Section] = 2
		}
	}
	return &Viewer{
		SectionAccess: sections,
		Username:      "operator",
		Role:          "admin",
		Permissions: map[string]bool{
			"enrollment.approve": true,
			"server.config":      true,
			"server.attestation": true,
		},
		SectionRead: map[string]string{},
	}
}

func newTestHandler(t *testing.T) (http.Handler, *Renderer) {
	t.Helper()
	renderer, err := New(Options{ProductVersion: "9.9.9", AppName: "BetterDesk"})
	if err != nil {
		t.Fatalf("New renderer: %v", err)
	}
	api := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/health":
			_, _ = w.Write([]byte(`{"status":"ok","version":"9.9.9"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":"not found"}`))
		}
	})
	identity := func(*http.Request) (*Viewer, bool) { return testViewer(), true }
	return NewHandler(api, nil, renderer, HandlerOptions{
		Identity: identity,
		NodeURL:  "http://node.test:5000",
	}), renderer
}

func newLoginTestHandler(t *testing.T) http.Handler {
	t.Helper()
	renderer, err := New(Options{ProductVersion: "9.9.9", AppName: "BetterDesk"})
	if err != nil {
		t.Fatalf("New renderer: %v", err)
	}
	return NewHandler(http.NotFoundHandler(), nil, renderer, HandlerOptions{})
}

var noncePattern = regexp.MustCompile(`'nonce-([^']+)'`)

func TestLoginRendersWithNonceAndLanguage(t *testing.T) {
	handler := newLoginTestHandler(t)

	req := httptest.NewRequest(http.MethodGet, "/login?lang=pl", nil)
	req.Header.Set("Accept-Language", "en-US,en;q=0.9")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	csp := rec.Header().Get("Content-Security-Policy")
	match := noncePattern.FindStringSubmatch(csp)
	if len(match) != 2 {
		t.Fatalf("CSP has no nonce: %q", csp)
	}
	body := rec.Body.String()
	// html/template escapes some base64 characters (+ becomes &#43;) inside
	// attribute values; the browser decodes them, so compare decoded text.
	if !strings.Contains(html.UnescapeString(body), `nonce="`+match[1]+`"`) {
		t.Fatal("inline script nonce does not match the CSP nonce")
	}
	if !strings.Contains(body, "login-page") {
		t.Fatal("login page did not render its shell")
	}
	if !strings.Contains(body, `href="/forgot-password"`) {
		t.Fatal("login page has no password-reset link")
	}
	if !strings.Contains(body, "?v=9.9.9.") {
		t.Fatal("assets are not cache-busted with the product version")
	}
	cookie := rec.Header().Get("Set-Cookie")
	if !strings.Contains(cookie, "betterdesk_lang=pl") {
		t.Fatalf("?lang=pl did not persist the language cookie: %q", cookie)
	}
	if !strings.Contains(body, `lang="pl"`) {
		t.Fatal("page did not render in the requested locale")
	}
}

func TestDashboardRenders(t *testing.T) {
	handler, _ := newTestHandler(t)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{"dashboard-page", "dashboard-shell", `id="welcome-greeting-text"`, "/js/dashboard.js"} {
		if !strings.Contains(body, want) {
			t.Fatalf("dashboard shell is missing %q", want)
		}
	}
}

func TestUnauthenticatedPagesRedirectToLogin(t *testing.T) {
	renderer, err := New(Options{ProductVersion: "9.9.9", AppName: "BetterDesk"})
	if err != nil {
		t.Fatalf("New renderer: %v", err)
	}
	handler := NewHandler(http.NotFoundHandler(), nil, renderer, HandlerOptions{})

	for _, path := range []string{"/", "/devices", "/users"} {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/login" {
			t.Fatalf("%s: status = %d, location = %q", path, rec.Code, rec.Header().Get("Location"))
		}
	}
}

func TestSectionPagesRender(t *testing.T) {
	handler, _ := newTestHandler(t)
	cases := map[string]string{
		"/devices":           "devices-page",
		"/users":             "users-page",
		"/registrations":     "registrations-page",
		"/server-management": "server-management-page",
		"/keys":              "keys-page",
		"/automation":        "automation-page",
		"/activity":          "activity-console-page",
		"/tickets":           "tickets-page",
		"/helpdesk":          "helpdesk-page",
		"/tokens":            "tokens-page",
		"/reports":           "reports-page",
		"/settings":          "settings-page",
		"/security-audit":    "security-audit-page",
		"/network":           "network-page",
		"/dataguard":         "dataguard-page",
		"/permissions":       "permissions-page",
		"/account":           "account-page",
		"/client-branding":   "client-branding-page",
		"/pairing":           "pairing-page",
		"/organizations":     "organizations-page",
		"/policies":          "policies-page",
		"/fleet":             "fleet-page",
		"/agents":            "agents-page",
		"/deployment":        "deployment-page",
	}
	for path, marker := range cases {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: status = %d", path, rec.Code)
		}
		if !strings.Contains(rec.Body.String(), marker) {
			t.Fatalf("%s did not render %q", path, marker)
		}
	}
}

func TestPublicIdentityPagesRender(t *testing.T) {
	handler := newLoginTestHandler(t)
	// /forgot-password and /reset-password now render the login modal (with
	// .recovery-mode toggled by the inline script), so they must expose the
	// embedded form ids and the login shell rather than the standalone
	// identity.js bundle. /accept-invite still uses its own template.
	cases := map[string][2]string{
		"/forgot-password": {"forgot-form", "login-container"},
		"/reset-password":  {"reset-form", "login-container"},
		"/accept-invite":   {"invite-form", "/js/identity.js"},
	}
	for path, markers := range cases {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: status = %d", path, rec.Code)
		}
		body := rec.Body.String()
		for _, marker := range markers {
			if !strings.Contains(body, marker) {
				t.Fatalf("%s did not render %q", path, marker)
			}
		}
	}
}

func TestSectionPermissionDenied(t *testing.T) {
	renderer, err := New(Options{ProductVersion: "9.9.9", AppName: "BetterDesk"})
	if err != nil {
		t.Fatalf("New renderer: %v", err)
	}
	identity := func(*http.Request) (*Viewer, bool) {
		return &Viewer{
			Username:    "viewer",
			Role:        "viewer",
			Permissions: map[string]bool{},
			SectionRead: map[string]string{"devices": "device.view"},
		}, true
	}
	handler := NewHandler(http.NotFoundHandler(), nil, renderer, HandlerOptions{Identity: identity})

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/devices", nil))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403", rec.Code)
	}
}

func TestMigrationPageLinksToNodeConsole(t *testing.T) {
	handler, _ := newTestHandler(t)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/attestation", nil))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "migration-page") {
		t.Fatal("migration placeholder did not render")
	}
	if !strings.Contains(body, "http://node.test:5000") {
		t.Fatal("migration placeholder does not link to the Node console")
	}
}

// TestStrategiesPageRendersForEveryRole is the contract test for the first page
// moved off the Node console: the Go page must render for every role that may
// open the section, and must not fall through to the 404 branch.
func TestStrategiesPageRendersForEveryRole(t *testing.T) {
	renderer, err := New(Options{ProductVersion: "9.9.9", AppName: "BetterDesk"})
	if err != nil {
		t.Fatalf("New renderer: %v", err)
	}

	cases := []struct {
		role    string
		perms   map[string]bool
		section map[string]string
	}{
		{"admin", map[string]bool{"device.view": true, "device.edit": true}, map[string]string{"strategies": "device.view"}},
		{"operator", map[string]bool{"device.view": true, "device.edit": true}, map[string]string{"strategies": "device.view"}},
		{"viewer", map[string]bool{"device.view": true}, map[string]string{"strategies": "device.view"}},
		{"pro", map[string]bool{"device.view": true}, map[string]string{"strategies": "device.view"}},
	}

	for _, tc := range cases {
		identity := func(*http.Request) (*Viewer, bool) {
			return &Viewer{Username: tc.role, Role: tc.role, Permissions: tc.perms, SectionRead: tc.section}, true
		}
		handler := NewHandler(http.NotFoundHandler(), nil, renderer, HandlerOptions{Identity: identity})

		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/strategies", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: status = %d, want 200", tc.role, rec.Code)
		}
		body := rec.Body.String()
		if !strings.Contains(body, "strategies-page") {
			t.Fatalf("%s: strategies page did not render", tc.role)
		}
		if strings.Contains(body, "migration-page") {
			t.Fatalf("%s: strategies page still renders the Node migration notice", tc.role)
		}
		if !strings.Contains(body, "/js/strategies.js") {
			t.Fatalf("%s: strategies page did not load its island", tc.role)
		}
		// The edit affordance is permission-gated, not role-gated.
		wantAdd := tc.perms["device.edit"]
		if gotAdd := strings.Contains(body, `id="add-strategy-btn"`); gotAdd != wantAdd {
			t.Fatalf("%s: add button present = %v, want %v", tc.role, gotAdd, wantAdd)
		}
	}
}

// TestStrategiesPageDeniedWithoutSection proves the section permission still
// gates the page after the move.
func TestStrategiesPageDeniedWithoutSection(t *testing.T) {
	renderer, err := New(Options{ProductVersion: "9.9.9", AppName: "BetterDesk"})
	if err != nil {
		t.Fatalf("New renderer: %v", err)
	}
	identity := func(*http.Request) (*Viewer, bool) {
		return &Viewer{
			Username:    "viewer",
			Role:        "viewer",
			Permissions: map[string]bool{},
			SectionRead: map[string]string{"strategies": "device.view"},
		}, true
	}
	handler := NewHandler(http.NotFoundHandler(), nil, renderer, HandlerOptions{Identity: identity})

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/strategies", nil))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403", rec.Code)
	}
}

// TestChatPageRendersForEveryRole is the contract test for the second page moved
// off the Node console. The chat relay stays on Node; only the page and its REST
// calls are Go's, so the page must render for every role that may open the
// section and must load the crypto island the client needs.
func TestChatPageRendersForEveryRole(t *testing.T) {
	renderer, err := New(Options{ProductVersion: "9.9.9", AppName: "BetterDesk"})
	if err != nil {
		t.Fatalf("New renderer: %v", err)
	}

	for _, role := range []string{"admin", "operator", "viewer", "pro"} {
		identity := func(*http.Request) (*Viewer, bool) {
			return &Viewer{
				Username:    role,
				Role:        role,
				Permissions: map[string]bool{"chat.access": true},
				SectionRead: map[string]string{"chat": "chat.access"},
			}, true
		}
		handler := NewHandler(http.NotFoundHandler(), nil, renderer, HandlerOptions{Identity: identity})

		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/chat", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: status = %d, want 200", role, rec.Code)
		}
		body := rec.Body.String()
		if !strings.Contains(body, `id="chat-page"`) {
			t.Fatalf("%s: chat page did not render", role)
		}
		if strings.Contains(body, "migration-page") {
			t.Fatalf("%s: chat page still renders the Node migration notice", role)
		}
		for _, asset := range []string{"/js/chatCrypto.js", "/js/chat.js", "/css/chat.css"} {
			if !strings.Contains(body, asset) {
				t.Fatalf("%s: chat page did not load %s", role, asset)
			}
		}
		// The operator name comes from the Go session, not a Node template local.
		if !strings.Contains(body, role) {
			t.Fatalf("%s: chat page did not render the signed-in operator", role)
		}
	}
}

// TestChatPageDeniedWithoutSection proves the section permission still gates the
// page after the move.
func TestChatPageDeniedWithoutSection(t *testing.T) {
	renderer, err := New(Options{ProductVersion: "9.9.9", AppName: "BetterDesk"})
	if err != nil {
		t.Fatalf("New renderer: %v", err)
	}
	identity := func(*http.Request) (*Viewer, bool) {
		return &Viewer{
			Username:    "viewer",
			Role:        "viewer",
			Permissions: map[string]bool{},
			SectionRead: map[string]string{"chat": "chat.access"},
		}, true
	}
	handler := NewHandler(http.NotFoundHandler(), nil, renderer, HandlerOptions{Identity: identity})

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/chat", nil))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403", rec.Code)
	}
}

// TestChatFileEndpointsStayOnNode pins the carve-out: the chat page is Go's, but
// the multipart upload, the file download and the message search are Node's, so
// they must reach the Node proxy whatever PANEL_UI says.
func TestChatFileEndpointsStayOnNode(t *testing.T) {
	renderer, err := New(Options{ProductVersion: "9.9.9", AppName: "BetterDesk"})
	if err != nil {
		t.Fatalf("New renderer: %v", err)
	}
	node := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("node-chat"))
	})
	handler := NewHandler(http.NotFoundHandler(), node, renderer, HandlerOptions{})

	for _, path := range []string{"/api/chat/upload", "/api/chat/search", "/api/chat/files/abc123"} {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if !strings.Contains(rec.Body.String(), "node-chat") {
			t.Fatalf("%s did not reach the Node console: %q", path, rec.Body.String())
		}
	}
}

// TestCommercializationPageRendersForEveryRole is the contract test for the
// third page moved off the Node console. The billing API is Go's already; the
// page must render for every role that may open the section and must gate the
// write affordances on billing.manage.
func TestCommercializationPageRendersForEveryRole(t *testing.T) {
	renderer, err := New(Options{ProductVersion: "9.9.9", AppName: "BetterDesk"})
	if err != nil {
		t.Fatalf("New renderer: %v", err)
	}

	cases := []struct {
		role   string
		perms  map[string]bool
		manage bool
	}{
		{"admin", map[string]bool{"billing.view": true, "billing.manage": true}, true},
		{"operator", map[string]bool{"billing.view": true, "billing.manage": true}, true},
		{"viewer", map[string]bool{"billing.view": true}, false},
		{"pro", map[string]bool{"billing.view": true}, false},
	}

	for _, tc := range cases {
		identity := func(*http.Request) (*Viewer, bool) {
			return &Viewer{
				Username:    tc.role,
				Role:        tc.role,
				Permissions: tc.perms,
				SectionRead: map[string]string{"commercialization": "billing.view"},
			}, true
		}
		handler := NewHandler(http.NotFoundHandler(), nil, renderer, HandlerOptions{Identity: identity})

		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/commercialization", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: status = %d, want 200", tc.role, rec.Code)
		}
		body := rec.Body.String()
		if !strings.Contains(body, `id="commercialization-page"`) {
			t.Fatalf("%s: commercialization page did not render", tc.role)
		}
		if strings.Contains(body, "migration-page") {
			t.Fatalf("%s: commercialization page still renders the Node migration notice", tc.role)
		}
		for _, asset := range []string{"/js/commercialization.js", "/css/commercialization.css"} {
			if !strings.Contains(body, asset) {
				t.Fatalf("%s: commercialization page did not load %s", tc.role, asset)
			}
		}
		if gotManage := strings.Contains(body, `id="btn-new-package"`); gotManage != tc.manage {
			t.Fatalf("%s: new-package button present = %v, want %v", tc.role, gotManage, tc.manage)
		}
	}
}

// TestCommercializationPageDeniedWithoutSection proves the section permission
// still gates the page after the move.
func TestCommercializationPageDeniedWithoutSection(t *testing.T) {
	renderer, err := New(Options{ProductVersion: "9.9.9", AppName: "BetterDesk"})
	if err != nil {
		t.Fatalf("New renderer: %v", err)
	}
	identity := func(*http.Request) (*Viewer, bool) {
		return &Viewer{
			Username:    "viewer",
			Role:        "viewer",
			Permissions: map[string]bool{},
			SectionRead: map[string]string{"commercialization": "billing.view"},
		}, true
	}
	handler := NewHandler(http.NotFoundHandler(), nil, renderer, HandlerOptions{Identity: identity})

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/commercialization", nil))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403", rec.Code)
	}
}

// TestCommercializationEmailEndpointsStayOnNode pins the carve-out: the billing
// API is Go's, but the email notification config and the SMTP status are Node's.
func TestCommercializationEmailEndpointsStayOnNode(t *testing.T) {
	renderer, err := New(Options{ProductVersion: "9.9.9", AppName: "BetterDesk"})
	if err != nil {
		t.Fatalf("New renderer: %v", err)
	}
	node := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("node-email"))
	})
	handler := NewHandler(http.NotFoundHandler(), node, renderer, HandlerOptions{})

	for _, path := range []string{
		"/api/panel/commercialization/email-config",
		"/api/panel/commercialization/smtp-status",
	} {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if !strings.Contains(rec.Body.String(), "node-email") {
			t.Fatalf("%s did not reach the Node console: %q", path, rec.Body.String())
		}
	}
}

// TestCDAPPageRendersForEveryRole is the contract test for the fourth page moved
// off the Node console. The CDAP API is Go's already; the page must render for
// every role that may open the section and must gate the gateway toggle on
// server.config.
func TestCDAPPageRendersForEveryRole(t *testing.T) {
	renderer, err := New(Options{ProductVersion: "9.9.9", AppName: "BetterDesk"})
	if err != nil {
		t.Fatalf("New renderer: %v", err)
	}

	cases := []struct {
		role   string
		perms  map[string]bool
		config bool
	}{
		{"admin", map[string]bool{"cdap.view": true, "server.config": true}, true},
		{"operator", map[string]bool{"cdap.view": true, "cdap.command": true}, false},
		{"viewer", map[string]bool{"cdap.view": true}, false},
		{"pro", map[string]bool{"cdap.view": true}, false},
	}

	for _, tc := range cases {
		identity := func(*http.Request) (*Viewer, bool) {
			return &Viewer{
				Username:    tc.role,
				Role:        tc.role,
				Permissions: tc.perms,
				SectionRead: map[string]string{"cdap": "cdap.view"},
			}, true
		}
		handler := NewHandler(http.NotFoundHandler(), nil, renderer, HandlerOptions{Identity: identity})

		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/cdap", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: status = %d, want 200", tc.role, rec.Code)
		}
		body := rec.Body.String()
		if !strings.Contains(body, `id="cdap-page"`) {
			t.Fatalf("%s: CDAP page did not render", tc.role)
		}
		if strings.Contains(body, "migration-page") {
			t.Fatalf("%s: CDAP page still renders the Node migration notice", tc.role)
		}
		for _, asset := range []string{"/js/cdap-devices.js", "/css/cdap.css"} {
			if !strings.Contains(body, asset) {
				t.Fatalf("%s: CDAP page did not load %s", tc.role, asset)
			}
		}
		if gotToggle := strings.Contains(body, `id="cdap-toggle-btn"`); gotToggle != tc.config {
			t.Fatalf("%s: gateway toggle present = %v, want %v", tc.role, gotToggle, tc.config)
		}
	}
}

// TestCDAPPageDeniedWithoutSection proves the section permission still gates the
// page after the move.
func TestCDAPPageDeniedWithoutSection(t *testing.T) {
	renderer, err := New(Options{ProductVersion: "9.9.9", AppName: "BetterDesk"})
	if err != nil {
		t.Fatalf("New renderer: %v", err)
	}
	identity := func(*http.Request) (*Viewer, bool) {
		return &Viewer{
			Username:    "viewer",
			Role:        "viewer",
			Permissions: map[string]bool{},
			SectionRead: map[string]string{"cdap": "cdap.view"},
		}, true
	}
	handler := NewHandler(http.NotFoundHandler(), nil, renderer, HandlerOptions{Identity: identity})

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/cdap", nil))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403", rec.Code)
	}
}

func TestAPIProxyAndNodeProxy(t *testing.T) {
	renderer, err := New(Options{ProductVersion: "9.9.9"})
	if err != nil {
		t.Fatalf("New renderer: %v", err)
	}
	api := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("go-api"))
	})
	node := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("node-page"))
	})

	// PANEL_UI=node: the Go API still answers /api/*, every other page goes to
	// the Node console.
	proxyHandler := NewHandler(api, node, renderer, HandlerOptions{ProxyPages: true})

	apiRec := httptest.NewRecorder()
	proxyHandler.ServeHTTP(apiRec, httptest.NewRequest(http.MethodGet, "/api/health", nil))
	if !strings.Contains(apiRec.Body.String(), "go-api") {
		t.Fatalf("API traffic did not reach the Go handler: %q", apiRec.Body.String())
	}

	pageRec := httptest.NewRecorder()
	proxyHandler.ServeHTTP(pageRec, httptest.NewRequest(http.MethodGet, "/login", nil))
	if !strings.Contains(pageRec.Body.String(), "node-page") {
		t.Fatalf("PANEL_UI=node did not proxy pages: %q", pageRec.Body.String())
	}

	// PANEL_UI=go: the Go console renders the page itself.
	goHandler := NewHandler(api, node, renderer, HandlerOptions{})
	goRec := httptest.NewRecorder()
	goHandler.ServeHTTP(goRec, httptest.NewRequest(http.MethodGet, "/login", nil))
	if goRec.Code != http.StatusOK || strings.Contains(goRec.Body.String(), "node-page") {
		t.Fatalf("PANEL_UI=go did not render the page locally: %d", goRec.Code)
	}
}

func TestAssetsAreCached(t *testing.T) {
	handler, _ := newTestHandler(t)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/css/main.css?v=abc", nil))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	if got := rec.Header().Get("Cache-Control"); !strings.Contains(got, "immutable") {
		t.Fatalf("asset cache = %q", got)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "text/css") {
		t.Fatalf("asset content-type = %q", ct)
	}
}

// Fonts must revalidate: the Go console serves a ?v= asset as immutable, and a
// stale cache-buster would pin a mismatched font for a year — the console then
// paints raw ligature text instead of icons (#583).
func TestFontsRevalidateInsteadOfImmutable(t *testing.T) {
	handler, _ := newTestHandler(t)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/fonts/MaterialSymbolsOutlined.woff2?v=c2c43a6f15ec", nil))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	cache := rec.Header().Get("Cache-Control")
	if strings.Contains(cache, "immutable") {
		t.Fatalf("font cache = %q, want a revalidating policy", cache)
	}
	if !strings.Contains(cache, "must-revalidate") {
		t.Fatalf("font cache = %q, want must-revalidate", cache)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "woff2") {
		t.Fatalf("font content-type = %q", ct)
	}
	if rec.Body.Len() == 0 {
		t.Fatal("font body is empty")
	}
}

func TestFontsServeNotModifiedForMatchingETag(t *testing.T) {
	handler, _ := newTestHandler(t)
	first := httptest.NewRecorder()
	handler.ServeHTTP(first, httptest.NewRequest(http.MethodGet, "/fonts/MaterialSymbolsOutlined.woff2", nil))
	etag := first.Header().Get("ETag")
	if etag == "" {
		t.Fatal("font response has no ETag")
	}

	req := httptest.NewRequest(http.MethodGet, "/fonts/MaterialSymbolsOutlined.woff2", nil)
	req.Header.Set("If-None-Match", etag)
	second := httptest.NewRecorder()
	handler.ServeHTTP(second, req)

	if second.Code != http.StatusNotModified {
		t.Fatalf("status = %d, want 304 for a matching ETag", second.Code)
	}
	if second.Body.Len() != 0 {
		t.Fatalf("304 carried %d body bytes", second.Body.Len())
	}
}

func TestLocalizedErrorPage(t *testing.T) {
	handler, _ := newTestHandler(t)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/no-such-page", nil))

	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "404") {
		t.Fatal("error page does not show the status code")
	}
}

func TestI18nCatalogueEndpoint(t *testing.T) {
	handler, _ := newTestHandler(t)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/panel/i18n/pl", nil))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	var payload struct {
		Lang         string         `json:"lang"`
		Translations map[string]any `json:"translations"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("bad JSON: %v", err)
	}
	if payload.Lang != "pl" || len(payload.Translations) == 0 {
		t.Fatalf("payload = %#v", payload)
	}

	missing := httptest.NewRecorder()
	handler.ServeHTTP(missing, httptest.NewRequest(http.MethodGet, "/api/panel/i18n/../secret", nil))
	if missing.Code != http.StatusNotFound {
		t.Fatalf("invalid locale status = %d", missing.Code)
	}
}

func TestSecurityHeaders(t *testing.T) {
	handler := newLoginTestHandler(t)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/login", nil))

	for header, want := range map[string]string{
		"X-Content-Type-Options": "nosniff",
		"X-Frame-Options":        "SAMEORIGIN",
		"Referrer-Policy":        "strict-origin-when-cross-origin",
		"Cache-Control":          "no-store",
	} {
		if got := rec.Header().Get(header); got != want {
			t.Errorf("%s = %q, want %q", header, got, want)
		}
	}
	if !strings.Contains(rec.Header().Get("Content-Security-Policy"), "frame-ancestors 'self'") {
		t.Error("CSP is missing frame-ancestors")
	}
}
