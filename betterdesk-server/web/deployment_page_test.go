package web

// P3 — Deployment Center hub contract tests.
//
// /deployment is the visible Deployment Center: a registered Go console page
// gated like the settings section (server.config), a pinned sidebar button in
// the footer above the user box, a grid rendered from the P1 state API, a P2
// modal opener with ?wizard= deep links, and the retired /setup redirect.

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

func deploymentTestHandler(t *testing.T, viewer *Viewer, authenticated bool) http.Handler {
	t.Helper()
	renderer, err := New(Options{ProductVersion: "9.9.9", AppName: "BetterDesk"})
	if err != nil {
		t.Fatalf("New renderer: %v", err)
	}
	identity := func(*http.Request) (*Viewer, bool) { return viewer, authenticated }
	return NewHandler(http.NotFoundHandler(), nil, renderer, HandlerOptions{Identity: identity})
}

func selectorViewer(hasSettings bool) *Viewer {
	v := testViewer()
	if !hasSettings {
		v.SectionAccess = map[string]int{}
		v.Permissions = map[string]bool{}
	}
	return v
}

func TestDeploymentPageRendersForAdmin(t *testing.T) {
	handler := deploymentTestHandler(t, selectorViewer(true), true)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/deployment", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /deployment status = %d", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{
		`id="deployment-page"`,
		`data-state-url="/api/panel/deployment/state"`,
		`id="deployment-state"`,
		`id="deployment-notice"`,
		`/css/deployment.css?v=9.9.9.`,
		`/js/deployment.js?v=9.9.9.`,
		`data-console-page="deployment"`,
		"Deployment Center",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("deployment page missing %q", want)
		}
	}
	if strings.Contains(body, "error-page") || strings.Contains(body, "migration-page") {
		t.Fatal("deployment page fell through to the error or migration branch")
	}
}

func TestDeploymentPageGating(t *testing.T) {
	// Unauthenticated visitors are sent to login.
	handler := deploymentTestHandler(t, nil, false)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/deployment", nil))
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/login" {
		t.Fatalf("unauthenticated /deployment status = %d location = %q", rec.Code, rec.Header().Get("Location"))
	}

	// Signed-in accounts without the settings section (server.config) get 403.
	handler = deploymentTestHandler(t, selectorViewer(false), true)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/deployment", nil))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("restricted /deployment status = %d, want 403", rec.Code)
	}

	// Non-GET methods are rejected like every other console page.
	handler = deploymentTestHandler(t, selectorViewer(true), true)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/deployment", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST /deployment status = %d, want 405", rec.Code)
	}
}

func TestDeploymentAssetsAreEmbeddedAndServed(t *testing.T) {
	assets := Assets()
	for _, name := range []string{"js/deployment.js", "css/deployment.css"} {
		if _, err := fs.Stat(assets, name); err != nil {
			t.Fatalf("embedded asset missing %s: %v", name, err)
		}
	}
	if _, err := os.Stat(filepath.Join("templates", "pages", "deployment.html")); err != nil {
		t.Fatalf("deployment template missing: %v", err)
	}
	handler := deploymentTestHandler(t, selectorViewer(true), true)

	jsRec := httptest.NewRecorder()
	handler.ServeHTTP(jsRec, httptest.NewRequest(http.MethodGet, "/js/deployment.js?v=9.9.9", nil))
	if jsRec.Code != http.StatusOK {
		t.Fatalf("GET /js/deployment.js status = %d", jsRec.Code)
	}
	js := jsRec.Body.String()
	for _, marker := range []string{
		"/api/panel/deployment/state",
		"BetterDeskWizard",
		"openModal",
		"parseWizardQuery",
		"wizard=",
		"deployment-box",
		"deployment-badge",
		"deployment.continue_draft",
		"deployment.wizard_not_found",
		"deployment.load_failed",
		"deployment.retry",
		"data-deployment-action",
		"registerWizard",
		"BetterDeskDeployment",
	} {
		if !strings.Contains(js, marker) {
			t.Errorf("deployment.js missing %q", marker)
		}
	}

	cssRec := httptest.NewRecorder()
	handler.ServeHTTP(cssRec, httptest.NewRequest(http.MethodGet, "/css/deployment.css?v=9.9.9", nil))
	if cssRec.Code != http.StatusOK {
		t.Fatalf("GET /css/deployment.css status = %d", cssRec.Code)
	}
	css := cssRec.Body.String()
	for _, marker := range []string{
		".deployment-grid",
		".deployment-box",
		".deployment-badge",
		".deployment-section",
		".deployment-box-draft",
	} {
		if !strings.Contains(css, marker) {
			t.Errorf("deployment.css missing %q", marker)
		}
	}
}

func TestDeploymentSidebarButtonAboveUserBox(t *testing.T) {
	handler := deploymentTestHandler(t, selectorViewer(true), true)

	// Active state on /deployment.
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/deployment", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /deployment status = %d", rec.Code)
	}
	body := htmlUnescape(rec.Body.String())
	footerAt := strings.Index(body, `class="ux35-sidebar-footer"`)
	navEndAt := strings.Index(body, "</nav>")
	deployAt := strings.Index(body, `href="/deployment"`)
	userAt := strings.Index(body, `class="ux35-sidebar-user"`)
	if footerAt < 0 || userAt < 0 || deployAt < 0 {
		t.Fatalf("sidebar markup incomplete: footer=%d deploy=%d user=%d", footerAt, deployAt, userAt)
	}
	if !(navEndAt < footerAt && footerAt < deployAt && deployAt < userAt) {
		t.Fatalf("deployment button must sit inside the footer above the user box and outside nav: navEnd=%d footer=%d deploy=%d user=%d",
			navEndAt, footerAt, deployAt, userAt)
	}
	if !strings.Contains(body, `class="ux35-sidebar-item ux35-sidebar-deploy active"`) {
		t.Fatal("deployment sidebar button is not active on /deployment")
	}
	if !strings.Contains(body, `aria-current="page"`) {
		t.Fatal("active deployment sidebar button lacks aria-current")
	}
	if !strings.Contains(body, `rocket_launch`) {
		t.Fatal("deployment sidebar button icon missing")
	}

	// Inactive on other pages.
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	body = htmlUnescape(rec.Body.String())
	if !strings.Contains(body, `href="/deployment"`) {
		t.Fatal("deployment sidebar button missing on dashboard")
	}
	if strings.Contains(body, `ux35-sidebar-deploy active`) {
		t.Fatal("deployment sidebar button is active on the dashboard")
	}

	// Hidden from accounts that cannot open the settings section.
	handler = deploymentTestHandler(t, selectorViewer(false), true)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if strings.Contains(rec.Body.String(), `href="/deployment"`) {
		t.Fatal("deployment sidebar button rendered for an account without server.config")
	}
}

func TestSetupRedirectsToDeploymentFirstStart(t *testing.T) {
	handler := deploymentTestHandler(t, selectorViewer(true), true)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/setup", nil))
	if rec.Code != http.StatusFound {
		t.Fatalf("GET /setup status = %d, want 302", rec.Code)
	}
	if loc := rec.Header().Get("Location"); loc != "/deployment?wizard=first-start" {
		t.Fatalf("GET /setup location = %q", loc)
	}

	// Unauthenticated /setup goes through login first.
	handler = deploymentTestHandler(t, nil, false)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/setup", nil))
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/login" {
		t.Fatalf("unauthenticated /setup status = %d location = %q", rec.Code, rec.Header().Get("Location"))
	}

	// Same gate as the hub page.
	handler = deploymentTestHandler(t, selectorViewer(false), true)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/setup", nil))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("restricted /setup status = %d, want 403", rec.Code)
	}

	handler = deploymentTestHandler(t, selectorViewer(true), true)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/setup", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST /setup status = %d, want 405", rec.Code)
	}
}

func TestDeploymentDeepLinkAndModalMarkers(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("assets", "js", "deployment.js"))
	if err != nil {
		t.Fatal(err)
	}
	js := string(raw)
	// Deep link: parse ?wizard=<id>, open after state loads, unknown id shows a message.
	for _, marker := range []string{
		"function parseWizardQuery",
		"new URLSearchParams",
		"rootWindow.location.search",
		"applyDeepLink",
		"options.deepLink !== false",
		"findWizard(state.wizards, id)",
		"translate('deployment.wizard_not_found'",
		"api.openModal(",
		"autosave: false",
		"complete: false",
		"critical: false",
		"applyLabel: translate('deployment.go_to_tab'",
	} {
		if !strings.Contains(js, marker) {
			t.Errorf("deployment.js deep-link/modal marker missing: %q", marker)
		}
	}
	// The modal is opened only through the shared P2 shell; the hub defines no
	// second overlay implementation.
	if strings.Contains(js, "createElement('div')") || strings.Contains(js, "modal-overlay") {
		t.Error("deployment.js must open wizards through window.BetterDeskWizard.openModal, not a second modal")
	}
	// Boxes expose status badges, a future-tab link, and the draft resume flag.
	for _, marker := range []string{
		"deployment.status_done",
		"deployment.status_draft",
		"deployment.status_not_configured",
		`data-deployment-action="open-wizard"`,
		`data-deployment-action="go-to-tab"`,
		"wizard.page_link",
		"deployment-box-draft",
	} {
		if !strings.Contains(js, marker) {
			t.Errorf("deployment.js box marker missing: %q", marker)
		}
	}
}

func TestDeploymentTemplateSupportsDeepLinkNotice(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("templates", "pages", "deployment.html"))
	if err != nil {
		t.Fatal(err)
	}
	tmpl := string(raw)
	for _, want := range []string{
		`{{define "deployment_page"}}`,
		`id="deployment-page"`,
		`id="deployment-notice"`,
		`id="deployment-state"`,
		`{{.TOr "deployment.title"`,
		`{{.TOr "deployment.loading"`,
	} {
		if !strings.Contains(tmpl, want) {
			t.Errorf("deployment.html missing %q", want)
		}
	}
}

func TestDeploymentI18nKeysAcrossLocales(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("i18n", "en.json"))
	if err != nil {
		t.Fatal(err)
	}
	var en map[string]any
	if err := json.Unmarshal(raw, &en); err != nil {
		t.Fatal(err)
	}
	nav, _ := en["nav"].(map[string]any)
	if nav["deployment"] != "Deployment Center" {
		t.Fatalf("en nav.deployment = %#v", nav["deployment"])
	}
	dep, _ := en["deployment"].(map[string]any)
	for key, want := range map[string]string{
		"loading":           "Loading deployment state…",
		"load_failed":       "Could not load the Deployment Center state.",
		"retry":             "Retry",
		"empty_section":     "No wizards available.",
		"hidden_tabs_empty": "No hidden tabs.",
		"overview_step":     "Overview",
		"opening_tab":       "Opening settings tab…",
	} {
		if dep[key] != want {
			t.Errorf("en deployment.%s = %#v, want %q", key, dep[key], want)
		}
	}

	// Every shipped locale carries the keys with a translated value.
	renderer, err := New(Options{ProductVersion: "9.9.9", AppName: "BetterDesk"})
	if err != nil {
		t.Fatal(err)
	}
	for _, lang := range renderer.Languages() {
		if lang.Code == "en" {
			continue
		}
		for _, key := range []string{
			"nav.deployment", "deployment.loading", "deployment.load_failed",
			"deployment.retry", "deployment.empty_section", "deployment.hidden_tabs_empty",
			"deployment.overview_step", "deployment.opening_tab",
		} {
			got := renderer.reg.Translate(lang.Code, key)
			if got == "" || got == key {
				t.Errorf("%s: %s did not resolve", lang.Code, key)
			}
		}
	}
}

func TestNodeConsoleDeploymentCenterLinkIsOptional(t *testing.T) {
	sidebarRaw, err := os.ReadFile(filepath.Join("..", "..", "web-nodejs", "views", "partials", "ux35-sidebar.ejs"))
	if err != nil {
		t.Fatal(err)
	}
	sidebar := string(sidebarRaw)
	if !strings.Contains(sidebar, "goConsoleUrl") || !strings.Contains(sidebar, "/deployment") {
		t.Fatal("Node sidebar does not render the optional Go console Deployment Center link")
	}
	footerAt := strings.Index(sidebar, `class="ux35-sidebar-footer"`)
	linkAt := strings.Index(sidebar, `goConsoleUrl %>/deployment`)
	userAt := strings.Index(sidebar, `class="ux35-sidebar-user"`)
	if !(footerAt >= 0 && footerAt < linkAt && linkAt < userAt) {
		t.Fatalf("Node Deployment Center link must sit in the footer above the user box: footer=%d link=%d user=%d", footerAt, linkAt, userAt)
	}
	if !strings.Contains(sidebar, "hasPermission('server.config')") {
		t.Fatal("Node Deployment Center link is not permission-gated")
	}

	configRaw, err := os.ReadFile(filepath.Join("..", "..", "web-nodejs", "config", "config.js"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(configRaw), "GO_CONSOLE_URL") {
		t.Fatal("Node config does not read GO_CONSOLE_URL")
	}
	serverRaw, err := os.ReadFile(filepath.Join("..", "..", "web-nodejs", "server.js"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(serverRaw), "res.locals.goConsoleUrl = config.goConsoleUrl") {
		t.Fatal("Node server does not expose goConsoleUrl to templates")
	}

	// The Node console must not serve a second hub at /deployment.
	routesDir := filepath.Join("..", "..", "web-nodejs", "routes")
	entries, err := os.ReadDir(routesDir)
	if err != nil {
		t.Fatal(err)
	}
	routeRe := regexp.MustCompile(`router\.get\(\s*['"]/deployment`)
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".routes.js") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(routesDir, entry.Name()))
		if err != nil {
			t.Fatal(err)
		}
		if routeRe.Match(data) {
			t.Fatalf("Node route %s serves /deployment; the hub belongs to the Go console only", entry.Name())
		}
	}

	// Node locale baseline carries the label for the optional link.
	langRaw, err := os.ReadFile(filepath.Join("..", "..", "web-nodejs", "lang", "en.json"))
	if err != nil {
		t.Fatal(err)
	}
	var nodeEN map[string]any
	if err := json.Unmarshal(langRaw, &nodeEN); err != nil {
		t.Fatal(err)
	}
	nodeNav, _ := nodeEN["nav"].(map[string]any)
	if nodeNav["deployment"] != "Deployment Center" {
		t.Fatalf("web-nodejs nav.deployment = %#v", nodeNav["deployment"])
	}
}

func htmlUnescape(s string) string {
	replacer := strings.NewReplacer("&#34;", `"`, "&#39;", "'", "&amp;", "&", "&lt;", "<", "&gt;", ">")
	return replacer.Replace(s)
}
