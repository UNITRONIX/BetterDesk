package web

// P5 — first-start onboarding dashboard card and wizard assets.
//
// The dashboard card is server-rendered from Viewer.FirstStart, the auto-open
// flag is injected through window.BetterDesk.firstStart, the wizard registers
// with the shared Deployment Center shell, and every first_start key resolves
// in every shipped locale.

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

func TestFirstStartAssetsAreEmbeddedAndServed(t *testing.T) {
	assets := Assets()
	for _, name := range []string{"js/first_start.js", "css/first_start.css"} {
		info, err := fs.Stat(assets, name)
		if err != nil || info.IsDir() {
			t.Fatalf("embedded asset missing %s: %v", name, err)
		}
	}
	handler := deploymentTestHandler(t, selectorViewer(true), true)

	jsRec := httptest.NewRecorder()
	handler.ServeHTTP(jsRec, httptest.NewRequest(http.MethodGet, "/js/first_start.js?v=9.9.9", nil))
	if jsRec.Code != http.StatusOK {
		t.Fatalf("GET /js/first_start.js status = %d", jsRec.Code)
	}
	js := jsRec.Body.String()
	for _, marker := range []string{
		"window.BetterDeskFirstStart",
		"registerWizard('first-start'",
		"data-first-start-open",
		"maybeAutoOpen",
		"shouldAutoOpen",
		"first_start_snooze",
		"buildApplyPlan",
		"isCriticalChange",
		"complete: false",
		"secretFields: ['admin_password', 'admin_current_password']",
		"/api/panel/deployment/wizards/first-start/complete",
		"/api/panel/account/password",
		"/api/panel/session/reauth",
		"deployment.first_start.skip_hint",
		"deployment.first_start.password_section",
		"deployment.first_start.summary_edit",
		"deployment.first_start.summary_section_empty",
		"summary_section_empty",
	} {
		if !strings.Contains(js, marker) {
			t.Errorf("first_start.js missing %q", marker)
		}
	}
	if strings.Contains(js, "modal-overlay") {
		t.Error("first_start.js must open through the shared wizard shell, not its own overlay")
	}
	wizardRaw, err := os.ReadFile(filepath.Join("assets", "js", "wizard.js"))
	if err != nil {
		t.Fatal(err)
	}
	wizardJS := string(wizardRaw)
	for _, marker := range []string{"data-wizard-jump", "wizard-summary-section", "wizard-summary-section-head"} {
		if !strings.Contains(wizardJS, marker) {
			t.Errorf("wizard.js missing summary section marker %q", marker)
		}
	}
	if strings.Contains(wizardJS, "wizard-aside") {
		t.Error("wizard shell must not render the persistent summary aside")
	}

	cssRec := httptest.NewRecorder()
	handler.ServeHTTP(cssRec, httptest.NewRequest(http.MethodGet, "/css/first_start.css?v=9.9.9", nil))
	if cssRec.Code != http.StatusOK {
		t.Fatalf("GET /css/first_start.css status = %d", cssRec.Code)
	}
	css := cssRec.Body.String()
	for _, marker := range []string{
		".first-start-card",
		".first-start-card-actions",
		".first-start-color-grid",
		".first-start-status",
		".first-start-totp",
		".first-start-qr",
		".first-start-summary-grid",
		".first-start-recovery",
		".deployment-box-snoozed",
	} {
		if !strings.Contains(css, marker) {
			t.Errorf("first_start.css missing %q", marker)
		}
	}
	if strings.Contains(css, "backdrop-filter") {
		t.Error("first_start.css must stay on flat surfaces")
	}
}

func TestDashboardFirstStartCardVisibility(t *testing.T) {
	render := func(t *testing.T, state *FirstStartState, path string) string {
		t.Helper()
		viewer := testViewer()
		viewer.FirstStart = state
		handler := deploymentTestHandler(t, viewer, true)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s status = %d", path, rec.Code)
		}
		return rec.Body.String()
	}

	// Fresh super admin: card visible and auto-open allowed for the page script.
	body := htmlUnescape(render(t, &FirstStartState{Visible: true, Fresh: true, AutoOpen: true}, "/"))
	for _, want := range []string{
		`id="first-start-card"`,
		`data-first-start-card`,
		`data-first-start-snoozed="false"`,
		`href="/deployment?wizard=first-start&auto=1"`,
		`data-first-start-open`,
		"Finish setting up your server",
		"Start setup",
		"Open Deployment Center",
		`/css/first_start.css?v=9.9.9.`,
		`/js/first_start.js?v=9.9.9.`,
		`firstStart: {`,
		`"visible":true`,
		`"fresh":true`,
		`"auto_open":true`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("dashboard fresh card missing %q", want)
		}
	}
	if strings.Contains(body, "first-start-card-hint") {
		t.Error("fresh dashboard card rendered the snoozed hint")
	}
	// The wizard shell loads before page islands, and first_start follows the page script.
	wizardAt := strings.Index(body, `/js/wizard.js`)
	dashboardAt := strings.Index(body, `/js/dashboard.js`)
	firstStartAt := strings.Index(body, `/js/first_start.js`)
	if !(wizardAt >= 0 && wizardAt < dashboardAt && dashboardAt < firstStartAt) {
		t.Fatalf("script order wrong: wizard=%d dashboard=%d first_start=%d", wizardAt, dashboardAt, firstStartAt)
	}

	// Snoozed account: card stays visible with the snooze hint, auto-open off.
	body = htmlUnescape(render(t, &FirstStartState{Visible: true, Fresh: true, Snoozed: true}, "/"))
	for _, want := range []string{
		`data-first-start-snoozed="true"`,
		`class="first-start-card-hint"`,
		"Skipped for now",
		"The automatic prompt is off for this account until you finish the wizard.",
		`"snoozed":true`,
		`"auto_open":false`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("snoozed dashboard card missing %q", want)
		}
	}

	// Completed instance: no card and no auto-open state.
	body = render(t, &FirstStartState{Completed: true}, "/")
	if strings.Contains(body, `id="first-start-card"`) {
		t.Error("completed instance still renders the first-start card")
	}
	if !strings.Contains(body, `"completed":true`) || !strings.Contains(body, `"auto_open":false`) {
		t.Error("completed dashboard did not expose completed=true auto_open=false")
	}

	// Viewer without the settings section: no FirstStart state, no card.
	viewer := selectorViewer(false)
	handler := deploymentTestHandler(t, viewer, true)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if strings.Contains(rec.Body.String(), `id="first-start-card"`) {
		t.Error("dashboard card rendered for an account without settings access")
	}

	// The card belongs to the dashboard only.
	body = render(t, &FirstStartState{Visible: true, Fresh: true, AutoOpen: true}, "/devices")
	if strings.Contains(body, `id="first-start-card"`) {
		t.Error("first-start card rendered outside the dashboard")
	}
}

func TestDeploymentPageLoadsFirstStartWizardScript(t *testing.T) {
	handler := deploymentTestHandler(t, selectorViewer(true), true)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/deployment", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /deployment status = %d", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{
		`/css/first_start.css?v=9.9.9.`,
		`/js/deployment.js?v=9.9.9.`,
		`/js/first_start.js?v=9.9.9.`,
		`data-state-url="/api/panel/deployment/state"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("deployment page missing %q", want)
		}
	}
	deploymentAt := strings.Index(body, `/js/deployment.js`)
	firstStartAt := strings.Index(body, `/js/first_start.js`)
	if deploymentAt < 0 || firstStartAt < 0 || deploymentAt > firstStartAt {
		t.Fatalf("first_start.js must load after deployment.js: deployment=%d first_start=%d", deploymentAt, firstStartAt)
	}
}

func TestFirstStartTemplateAndHubMarkers(t *testing.T) {
	dashboardRaw, err := os.ReadFile(filepath.Join("templates", "pages", "dashboard.html"))
	if err != nil {
		t.Fatal(err)
	}
	dashboard := string(dashboardRaw)
	for _, want := range []string{
		`{{if and .Viewer .Viewer.FirstStart .Viewer.FirstStart.Visible}}`,
		`id="first-start-card"`,
		`data-first-start-card`,
		`data-first-start-snoozed="{{if .Viewer.FirstStart.Snoozed}}true{{else}}false{{end}}"`,
		`href="/deployment?wizard=first-start&auto=1"`,
		`data-first-start-open`,
		`{{.T "deployment.first_start.card_title"}}`,
		`{{.T "deployment.first_start.card_desc"}}`,
		`{{.T "deployment.first_start.card_action"}}`,
		`{{.T "deployment.first_start.card_center"}}`,
		`{{.T "deployment.first_start.snoozed_hint"}}`,
	} {
		if !strings.Contains(dashboard, want) {
			t.Errorf("dashboard.html missing %q", want)
		}
	}

	appRaw, err := os.ReadFile(filepath.Join("templates", "layouts", "app.html"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(appRaw), `firstStart: {{if .Viewer}}{{.ScriptJSON .Viewer.FirstStart}}{{else}}null{{end}}`) {
		t.Error("app.html does not inject window.BetterDesk.firstStart")
	}

	hubRaw, err := os.ReadFile(filepath.Join("assets", "js", "deployment.js"))
	if err != nil {
		t.Fatal(err)
	}
	hub := string(hubRaw)
	for _, want := range []string{
		"deployment-box-snoozed",
		"wizard.snoozed",
		"deployment.first_start.snoozed",
	} {
		if !strings.Contains(hub, want) {
			t.Errorf("deployment.js hub missing snoozed marker %q", want)
		}
	}
}

func TestFirstStartI18nKeysAcrossLocales(t *testing.T) {
	enRaw, err := os.ReadFile(filepath.Join("i18n", "en.json"))
	if err != nil {
		t.Fatal(err)
	}
	var en map[string]any
	if err := json.Unmarshal(enRaw, &en); err != nil {
		t.Fatal(err)
	}
	firstStart, _ := en["deployment"].(map[string]any)["first_start"].(map[string]any)
	if firstStart == nil {
		t.Fatal("en.json has no deployment.first_start group")
	}
	for key, want := range map[string]string{
		"card_title":         "Finish setting up your server",
		"card_action":        "Start setup",
		"card_center":        "Open Deployment Center",
		"skip":               "Skip for now",
		"snoozed":            "Skipped for now",
		"password_section":   "Change password",
		"server_qr_alt":      "Server configuration QR code",
		"server_qr_download": "Download PNG",
	} {
		if firstStart[key] != want {
			t.Errorf("en deployment.first_start.%s = %#v, want %q", key, firstStart[key], want)
		}
	}

	// Keys referenced by the wizard script and the dashboard template.
	jsRaw, err := os.ReadFile(filepath.Join("assets", "js", "first_start.js"))
	if err != nil {
		t.Fatal(err)
	}
	keyRe := regexp.MustCompile(`deployment\.first_start\.[a-z0-9_.]+`)
	keys := map[string]bool{
		"deployment.first_start.card_title":   true,
		"deployment.first_start.card_desc":    true,
		"deployment.first_start.card_action":  true,
		"deployment.first_start.card_center":  true,
		"deployment.first_start.snoozed_hint": true,
	}
	for _, match := range keyRe.FindAllString(string(jsRaw), -1) {
		keys[strings.TrimRight(match, ".")] = true
	}
	renderer, err := New(Options{ProductVersion: "9.9.9", AppName: "BetterDesk"})
	if err != nil {
		t.Fatal(err)
	}
	for key := range keys {
		if got := renderer.reg.Translate("en", key); got == "" || got == key {
			t.Errorf("en: %s did not resolve", key)
		}
		for _, lang := range renderer.Languages() {
			if lang.Code == "en" {
				continue
			}
			got := renderer.reg.Translate(lang.Code, key)
			if got == "" || got == key {
				t.Errorf("%s: %s did not resolve", lang.Code, key)
			}
		}
	}
	if len(keys) < 60 {
		t.Fatalf("only %d first_start keys discovered; the key scan is broken", len(keys))
	}
}
