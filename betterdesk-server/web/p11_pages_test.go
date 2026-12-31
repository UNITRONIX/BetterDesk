package web

// P11 — small Node-only screens, public pages and legacy deep links.
//
// The contract tests below pin the ported Go pages (template + asset + pageDef +
// permission gate), the public standalone allowlist (/browser-agent, /portal),
// the retired Node routes (redirects and deep-link aliases), the public
// downloads endpoints and the new i18n groups across every locale.

import (
	"encoding/json"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func p11Viewer(perms map[string]bool, sections map[string]int) *Viewer {
	if perms == nil {
		perms = map[string]bool{}
	}
	if sections == nil {
		sections = map[string]int{}
	}
	return &Viewer{
		Username:      "p11",
		Role:          "operator",
		Permissions:   perms,
		SectionAccess: sections,
		SectionRead:   testSectionRead,
	}
}

func p11Handler(t *testing.T, identity IdentityFunc) http.Handler {
	t.Helper()
	renderer, err := New(Options{ProductVersion: "9.9.9", AppName: "BetterDesk"})
	if err != nil {
		t.Fatalf("New renderer: %v", err)
	}
	return NewHandler(http.NotFoundHandler(), nil, renderer, HandlerOptions{Identity: identity})
}

func p11StaticIdentity(v *Viewer, ok bool) IdentityFunc {
	return func(*http.Request) (*Viewer, bool) { return v, ok }
}

func TestP11PortedPagesRenderAndGatePermissions(t *testing.T) {
	allowed := &Viewer{
		Username:      "operator",
		Role:          "operator",
		Permissions:   map[string]bool{"device.view": true, "device.connect": true},
		SectionAccess: map[string]int{"settings": 2, "organizations": 2},
		SectionRead:   testSectionRead,
	}
	handler := p11Handler(t, p11StaticIdentity(allowed, true))

	cases := []struct {
		path    string
		markers []string
	}{
		{"/account/passwords", []string{
			"account-passwords-page", `id="password-add-form"`, `name="peer_id"`, `name="password"`,
			`id="password-list"`, `/js/account-passwords.js`, `/css/account-passwords.css`,
			`id="account-passwords-i18n"`, "Saved passwords",
		}},
		{"/cross-platform", []string{
			"cross-platform-page", `data-active-tab="matrix"`, `data-tab="distribution"`,
			`data-tab="protocols"`, `data-tab="limitations"`, `id="matrix-body"`, `id="limitations-grid"`,
			`id="cross-platform-i18n"`, `/js/cross-platform.js`, `/css/cross-platform.css`,
		}},
	}
	for _, tc := range cases {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, tc.path, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("%s status = %d, want 200: %s", tc.path, rec.Code, rec.Body.String())
		}
		body := rec.Body.String()
		for _, marker := range tc.markers {
			if !strings.Contains(body, marker) {
				t.Errorf("%s missing %q", tc.path, marker)
			}
		}
		if !strings.Contains(body, `data-console-page="`) || !strings.Contains(body, "ux35-shell") {
			t.Errorf("%s did not render inside the console shell", tc.path)
		}
	}

	// cross-platform honors ?tab=.
	tabRec := httptest.NewRecorder()
	handler.ServeHTTP(tabRec, httptest.NewRequest(http.MethodGet, "/cross-platform?tab=protocols", nil))
	if tabRec.Code != http.StatusOK || !strings.Contains(tabRec.Body.String(), `data-active-tab="protocols"`) {
		t.Fatalf("/cross-platform?tab=protocols did not activate the tab: status=%d", tabRec.Code)
	}

	// Permission gates: device.connect for passwords, device.view for cross-platform.
	noConnect := p11Viewer(map[string]bool{"device.view": true}, nil)
	rec := httptest.NewRecorder()
	p11Handler(t, p11StaticIdentity(noConnect, true)).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/account/passwords", nil))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("/account/passwords without device.connect status = %d, want 403", rec.Code)
	}
	noView := p11Viewer(map[string]bool{"device.connect": true}, nil)
	rec = httptest.NewRecorder()
	p11Handler(t, p11StaticIdentity(noView, true)).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/cross-platform", nil))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("/cross-platform without device.view status = %d, want 403", rec.Code)
	}

	// Unauthenticated visitors are redirected to /login; writes are 405.
	anon := p11Handler(t, nil)
	for _, path := range []string{"/account/passwords", "/cross-platform"} {
		rec := httptest.NewRecorder()
		anon.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/login" {
			t.Errorf("%s unauthenticated status = %d location = %q, want 303 /login", path, rec.Code, rec.Header().Get("Location"))
		}
		rec = httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, path, nil))
		if rec.Code != http.StatusMethodNotAllowed {
			t.Errorf("%s POST status = %d, want 405", path, rec.Code)
		}
	}
}

func TestP11PortedPagesRenderForRoles(t *testing.T) {
	for _, role := range parityRoles {
		perms := map[string]bool{}
		for key, value := range role.perms {
			perms[key] = value
		}
		perms["device.view"] = true
		perms["device.connect"] = true
		viewer := &Viewer{
			Username:      role.role,
			Role:          role.role,
			Permissions:   perms,
			SectionAccess: map[string]int{"settings": 2, "organizations": 2},
			SectionRead:   testSectionRead,
		}
		handler := p11Handler(t, p11StaticIdentity(viewer, true))
		for _, path := range []string{"/account/passwords", "/cross-platform", "/policies?org=acme"} {
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
			if rec.Code != http.StatusOK {
				t.Errorf("%s %s status = %d, want 200", role.role, path, rec.Code)
			}
		}
	}
}

func TestP11PoliciesDeepLinkPreselectsOrganization(t *testing.T) {
	viewer := p11Viewer(map[string]bool{"device.view": true}, map[string]int{"settings": 2})
	handler := p11Handler(t, p11StaticIdentity(viewer, true))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/policies?org=org-42", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("/policies?org=org-42 status = %d", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, `data-org-id="org-42"`) {
		t.Fatal("/policies?org=org-42 did not expose the requested org on the page root")
	}
	jsRec := httptest.NewRecorder()
	handler.ServeHTTP(jsRec, httptest.NewRequest(http.MethodGet, "/js/policies.js", nil))
	if jsRec.Code != http.StatusOK {
		t.Fatalf("GET /js/policies.js status = %d", jsRec.Code)
	}
	if !strings.Contains(jsRec.Body.String(), "requestedOrgId") || !strings.Contains(jsRec.Body.String(), "selectRequestedOrg") {
		t.Fatal("policies.js is missing the org preselect helper")
	}
}

func TestP11PortedAssetsAreEmbeddedAndServed(t *testing.T) {
	assets := Assets()
	for _, name := range []string{
		"js/account-passwords.js", "css/account-passwords.css",
		"js/cross-platform.js", "css/cross-platform.css",
		"js/browser-agent.js", "css/browser-agent.css", "js/browser-agent-sw.js",
		"js/portal.js", "css/portal.css",
	} {
		info, err := fs.Stat(assets, name)
		if err != nil || info.IsDir() {
			t.Fatalf("embedded asset missing %s: %v", name, err)
		}
	}
	handler := p11Handler(t, nil)
	for path, marker := range map[string]string{
		"/js/account-passwords.js":   "/api/account/peer-passwords",
		"/js/cross-platform.js":      "/api/panel/cross-platform/distribution",
		"/js/browser-agent.js":       "/ws/browser-agent",
		"/browser-agent-sw.js":       "notificationclick",
		"/js/portal.js":              "/api/portal/installers",
		"/css/cross-platform.css":    ".crossplatform-tabs",
		"/css/browser-agent.css":     ".ba-page",
		"/css/portal.css":            ".portal-grid",
		"/css/account-passwords.css": ".account-passwords-form",
	} {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusOK {
			t.Errorf("GET %s status = %d, want 200", path, rec.Code)
			continue
		}
		if !strings.Contains(rec.Body.String(), marker) {
			t.Errorf("GET %s missing marker %q", path, marker)
		}
	}
}

func TestP11PublicPagesRenderWithoutSession(t *testing.T) {
	handler := p11Handler(t, p11StaticIdentity(nil, false))

	// /browser-agent
	browserRec := httptest.NewRecorder()
	handler.ServeHTTP(browserRec, httptest.NewRequest(http.MethodGet, "/browser-agent?enroll=abc", nil))
	if browserRec.Code != http.StatusOK {
		t.Fatalf("/browser-agent status = %d, want 200", browserRec.Code)
	}
	if got := browserRec.Header().Get("X-Robots-Tag"); got != "noindex, nofollow, noarchive" {
		t.Fatalf("X-Robots-Tag = %q", got)
	}
	browserBody := browserRec.Body.String()
	for _, marker := range []string{
		"browser-agent-page", `/css/browser-agent.css`, `/js/browser-agent.js`,
		`id="browser-agent-i18n"`, `id="ba-consent"`, `id="ba-no-credential"`,
		`<meta name="robots" content="noindex, nofollow, noarchive">`,
	} {
		if !strings.Contains(browserBody, marker) {
			t.Errorf("/browser-agent missing %q", marker)
		}
	}
	for _, forbidden := range []string{"ux35-shell", "data-console-page=", `/js/console.js`} {
		if strings.Contains(browserBody, forbidden) {
			t.Errorf("/browser-agent must be standalone, found console shell marker %q", forbidden)
		}
	}

	// /portal
	portalRec := httptest.NewRecorder()
	handler.ServeHTTP(portalRec, httptest.NewRequest(http.MethodGet, "/portal", nil))
	if portalRec.Code != http.StatusOK {
		t.Fatalf("/portal status = %d, want 200", portalRec.Code)
	}
	portalBody := portalRec.Body.String()
	for _, marker := range []string{
		"portal-page", `/css/portal.css`, `/js/portal.js`,
		`id="portal-i18n"`, `id="installer-grid"`, `id="package-switch"`,
	} {
		if !strings.Contains(portalBody, marker) {
			t.Errorf("/portal missing %q", marker)
		}
	}
	for _, forbidden := range []string{"ux35-shell", "data-console-page=", `/js/console.js`} {
		if strings.Contains(portalBody, forbidden) {
			t.Errorf("/portal must be standalone, found console shell marker %q", forbidden)
		}
	}

	// Public pages only answer reads.
	for _, path := range []string{"/browser-agent", "/portal"} {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, path, nil))
		if rec.Code != http.StatusMethodNotAllowed {
			t.Errorf("POST %s status = %d, want 405", path, rec.Code)
		}
	}
}

func TestP11PublicPageAllowlistAndLoginRedirect(t *testing.T) {
	if len(publicPages) != 2 {
		t.Fatalf("publicPages holds %d entries, want 2 (/browser-agent, /portal)", len(publicPages))
	}
	for _, path := range []string{"/browser-agent", "/portal"} {
		page, ok := publicPages[path]
		if !ok {
			t.Fatalf("publicPages missing %s", path)
		}
		if page.Template == "" || page.TitleKey == "" || page.Page == "" {
			t.Errorf("%s public pageDef is incomplete: %+v", path, page)
		}
	}
	if len(publicIdentityPages) != 3 {
		t.Fatalf("publicIdentityPages holds %d entries, want 3", len(publicIdentityPages))
	}

	// Every authenticated console page stays behind /login without a session.
	handler := p11Handler(t, p11StaticIdentity(nil, false))
	for _, page := range consolePages {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, page.Path, nil))
		if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/login" {
			t.Errorf("%s without a session status = %d location = %q, want 303 /login", page.Path, rec.Code, rec.Header().Get("Location"))
		}
	}
}

func TestP11BrowserAgentSharesPageRateLimit(t *testing.T) {
	t.Setenv("RDCLIENT_PAGE_RATE_LIMIT_MAX", "2")
	handler := p11Handler(t, p11StaticIdentity(nil, false))
	for i := 0; i < 2; i++ {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/browser-agent", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("request %d status = %d, want 200", i+1, rec.Code)
		}
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/browser-agent", nil))
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("third /browser-agent status = %d, want 429", rec.Code)
	}

	// The downloads portal has its own file download limiter, not the page budget.
	t.Setenv("FILE_ACCESS_RATE_LIMIT_MAX", "2")
	portalHandler := p11Handler(t, p11StaticIdentity(nil, false))
	for i := 0; i < 3; i++ {
		rec := httptest.NewRecorder()
		portalHandler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/portal", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("/portal request %d status = %d, want 200 (own budget)", i+1, rec.Code)
		}
	}
	for i := 0; i < 2; i++ {
		rec := httptest.NewRecorder()
		portalHandler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/downloads/generic-agent/tag/missing.exe", nil))
		if rec.Code != http.StatusNotFound {
			t.Fatalf("download request %d status = %d, want 404 before limit", i+1, rec.Code)
		}
	}
	rec = httptest.NewRecorder()
	portalHandler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/downloads/generic-agent/tag/missing.exe", nil))
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("third download status = %d, want 429", rec.Code)
	}
}

func TestP11LegacyRedirectsAndDeepLinks(t *testing.T) {
	anon := p11Handler(t, p11StaticIdentity(nil, false))
	viewer := p11Viewer(map[string]bool{"device.view": true}, map[string]int{"settings": 2, "organizations": 2})
	auth := p11Handler(t, p11StaticIdentity(viewer, true))

	redirectCase := func(handler http.Handler, method, path string, wantStatus int, wantLocation string) {
		t.Helper()
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(method, path, nil))
		if rec.Code != wantStatus || rec.Header().Get("Location") != wantLocation {
			t.Errorf("%s %s: status=%d location=%q, want %d %q", method, path, rec.Code, rec.Header().Get("Location"), wantStatus, wantLocation)
		}
	}

	redirectCase(anon, http.MethodGet, "/logout", http.StatusFound, "/login")
	redirectCase(auth, http.MethodGet, "/logout", http.StatusFound, "/login")
	redirectCase(anon, http.MethodGet, "/desktop-login", http.StatusFound, "/login?desktop=1")
	redirectCase(anon, http.MethodGet, "/downloads-portal", http.StatusFound, "/portal")

	redirectCase(anon, http.MethodGet, "/login/reset?token=abc&kind=invite", http.StatusFound, "/accept-invite?token=abc")
	redirectCase(anon, http.MethodGet, "/login/reset?token=abc", http.StatusFound, "/reset-password?token=abc")
	redirectCase(anon, http.MethodGet, "/login-reset?token=abc&kind=invite", http.StatusFound, "/accept-invite?token=abc")
	redirectCase(auth, http.MethodGet, "/login/reset?token=abc&kind=invite", http.StatusSeeOther, "/")

	redirectCase(anon, http.MethodGet, "/lab", http.StatusSeeOther, "/login")
	redirectCase(auth, http.MethodGet, "/lab", http.StatusFound, "/")
	redirectCase(anon, http.MethodGet, "/generator", http.StatusSeeOther, "/login")
	redirectCase(auth, http.MethodGet, "/generator", http.StatusFound, "/client-builds")

	adminViewer := p11Viewer(map[string]bool{"device.view": true}, map[string]int{"settings": 2, "organizations": 2})
	adminViewer.Role = "admin"
	admin := p11Handler(t, p11StaticIdentity(adminViewer, true))
	redirectCase(anon, http.MethodGet, "/tenants", http.StatusSeeOther, "/login")
	redirectCase(admin, http.MethodGet, "/tenants", http.StatusFound, "/organizations")
	redirectCase(auth, http.MethodGet, "/tenants", http.StatusForbidden, "")

	redirectCase(anon, http.MethodGet, "/organizations/org-1", http.StatusSeeOther, "/login")
	redirectCase(auth, http.MethodGet, "/organizations/org-1", http.StatusFound, "/organizations?org=org-1")
	redirectCase(anon, http.MethodGet, "/policies/org-1", http.StatusSeeOther, "/login")
	redirectCase(auth, http.MethodGet, "/policies/org-1", http.StatusFound, "/policies?org=org-1")

	// Non-readers get 403; non-admin tenants gets 403; extra path segments are not deep links.
	noSettings := p11Viewer(map[string]bool{"device.view": true}, map[string]int{"organizations": 2})
	noSettingsHandler := p11Handler(t, p11StaticIdentity(noSettings, true))
	rec := httptest.NewRecorder()
	noSettingsHandler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/policies/org-1", nil))
	if rec.Code != http.StatusForbidden {
		t.Errorf("/policies/org-1 without settings status = %d, want 403", rec.Code)
	}
	noOrgs := p11Viewer(map[string]bool{"device.view": true}, map[string]int{"settings": 2})
	rec = httptest.NewRecorder()
	p11Handler(t, p11StaticIdentity(noOrgs, true)).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/organizations/org-1", nil))
	if rec.Code != http.StatusForbidden {
		t.Errorf("/organizations/org-1 without organizations status = %d, want 403", rec.Code)
	}
	rec = httptest.NewRecorder()
	noSettingsHandler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/tenants", nil))
	if rec.Code != http.StatusForbidden {
		t.Errorf("/tenants for non-admin status = %d, want 403", rec.Code)
	}
	rec = httptest.NewRecorder()
	auth.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/organizations/org-1/extra", nil))
	if rec.Code != http.StatusNotFound {
		t.Errorf("/organizations/org-1/extra status = %d, want 404", rec.Code)
	}
	for _, path := range []string{"/logout", "/desktop-login", "/lab", "/tenants", "/login/reset", "/generator"} {
		rec := httptest.NewRecorder()
		auth.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, path, nil))
		if rec.Code != http.StatusMethodNotAllowed {
			t.Errorf("POST %s status = %d, want 405", path, rec.Code)
		}
	}
}

func TestP11PortalDownloadsServeCacheAndConfiguredAssets(t *testing.T) {
	root := t.TempDir()
	releaseDir := filepath.Join(root, "support-v0.2.0")
	if err := os.MkdirAll(releaseDir, 0o755); err != nil {
		t.Fatal(err)
	}
	assetPath := filepath.Join(releaseDir, "betterdesk-agent-windows-x86_64.exe")
	if err := os.WriteFile(assetPath, []byte("generic-agent-bytes"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("BETTERDESK_SUPPORT_RELEASES_DIR", root)
	t.Setenv("BETTERDESK_SUPPORT_RELEASE_KIND", "")

	configuredDir := t.TempDir()
	configuredName := "betterdesk-support-configured-windows-x86_64.exe"
	if err := os.WriteFile(filepath.Join(configuredDir, configuredName), []byte("configured-agent-bytes"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("BETTERDESK_PORTAL_WINDOWS_QS_DIR", configuredDir)

	handler := p11Handler(t, p11StaticIdentity(nil, false))

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/downloads/generic-agent/support-v0.2.0/betterdesk-agent-windows-x86_64.exe", nil))
	if rec.Code != http.StatusOK || rec.Body.String() != "generic-agent-bytes" {
		t.Fatalf("generic download status=%d body=%q", rec.Code, rec.Body.String())
	}
	if disposition := rec.Header().Get("Content-Disposition"); !strings.Contains(disposition, "attachment") ||
		!strings.Contains(disposition, "betterdesk-agent-windows-x86_64.exe") {
		t.Fatalf("generic Content-Disposition = %q", disposition)
	}

	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/downloads/configured-agent/"+configuredName, nil))
	if rec.Code != http.StatusOK || rec.Body.String() != "configured-agent-bytes" {
		t.Fatalf("configured download status=%d body=%q", rec.Code, rec.Body.String())
	}

	for _, path := range []string{
		"/downloads/generic-agent/support-v0.2.0/missing.exe",
		"/downloads/generic-agent/../secret.exe",
		"/downloads/generic-agent/support-v0.2.0/sub/file.exe",
		"/downloads/configured-agent/../secret.exe",
		"/downloads/configured-agent/not-an-agent.exe",
		"/downloads/other/x",
	} {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusNotFound {
			t.Errorf("GET %s status = %d, want 404", path, rec.Code)
		}
	}

	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/downloads/generic-agent/support-v0.2.0/betterdesk-agent-windows-x86_64.exe", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST download status = %d, want 405", rec.Code)
	}

	// A relative configured directory is rejected.
	t.Setenv("BETTERDESK_PORTAL_WINDOWS_QS_DIR", "relative/dir")
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/downloads/configured-agent/"+configuredName, nil))
	if rec.Code != http.StatusNotFound {
		t.Errorf("configured download with relative dir status = %d, want 404", rec.Code)
	}
}

func TestP11I18nGroupsCoverLocalesAndAssets(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("i18n", "en.json"))
	if err != nil {
		t.Fatal(err)
	}
	var en map[string]any
	if err := json.Unmarshal(raw, &en); err != nil {
		t.Fatal(err)
	}
	groups := map[string][]string{
		"portal":             {"title", "subtitle", "empty_no_release", "download", "load_failed"},
		"browser_agent_page": {"title", "view_only_info", "consent_accept", "stream_connected", "revoked_hint"},
	}
	enKeys := map[string]map[string]bool{}
	for group, required := range groups {
		tree, _ := en[group].(map[string]any)
		if tree == nil {
			t.Fatalf("en.json missing %s group", group)
		}
		enKeys[group] = map[string]bool{}
		for key := range tree {
			enKeys[group][key] = true
		}
		for _, key := range required {
			if _, ok := tree[key]; !ok {
				t.Errorf("en.json %s.%s missing", group, key)
			}
		}
	}

	// Every asset key used by the JS islands must exist in the English group.
	for group, files := range map[string][]string{
		"portal":             {"assets/js/portal.js"},
		"browser_agent_page": {"assets/js/browser-agent.js"},
	} {
		keyPattern := regexp.MustCompile(`\bm\('([a-z_]+)'`)
		if group == "portal" {
			keyPattern = regexp.MustCompile(`\bt\('([a-z_]+)'`)
		}
		for _, file := range files {
			source, err := os.ReadFile(filepath.FromSlash(file))
			if err != nil {
				t.Fatal(err)
			}
			for _, match := range keyPattern.FindAllStringSubmatch(string(source), -1) {
				if !enKeys[group][match[1]] {
					t.Errorf("%s uses %s.%s missing from en.json", file, group, match[1])
				}
			}
		}
	}

	// Locale mirrors carry the same keys as English.
	entries, err := os.ReadDir(filepath.Join("i18n"))
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		data, err := os.ReadFile(filepath.Join("i18n", entry.Name()))
		if err != nil {
			t.Fatal(err)
		}
		var tree map[string]any
		if err := json.Unmarshal(data, &tree); err != nil {
			t.Fatalf("%s: %v", entry.Name(), err)
		}
		for group, wantKeys := range enKeys {
			translated, _ := tree[group].(map[string]any)
			if translated == nil {
				t.Errorf("%s missing %s group", entry.Name(), group)
				continue
			}
			for key := range wantKeys {
				value, ok := translated[key].(string)
				if !ok || strings.TrimSpace(value) == "" {
					t.Errorf("%s %s.%s missing or empty", entry.Name(), group, key)
				}
			}
		}
	}

	// Polish is translated, not copied English.
	var pl map[string]any
	plRaw, err := os.ReadFile(filepath.Join("i18n", "pl.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(plRaw, &pl); err != nil {
		t.Fatal(err)
	}
	plPortal, _ := pl["portal"].(map[string]any)
	if plPortal["title"] == "Download BetterDesk Agent" || !strings.Contains(plPortal["title"].(string), "Pobierz") {
		t.Errorf("pl portal.title is not translated: %v", plPortal["title"])
	}
	plBrowser, _ := pl["browser_agent_page"].(map[string]any)
	if plBrowser["consent_accept"] == "Share screen" {
		t.Errorf("pl browser_agent_page.consent_accept is not translated: %v", plBrowser["consent_accept"])
	}
}
