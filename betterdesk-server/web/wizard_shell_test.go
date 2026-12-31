package web

// P2 — wizard shell contract tests.
//
// The wizard shell is a global Go console component: wizard.js/wizard.css are
// embedded and served, the app shell loads them on every authenticated page,
// the modal follows the default-hidden `.modal-overlay` contract, and the
// injected wizardI18n tree carries the wizard/deployment keys in every locale.

import (
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestWizardAssetsAreEmbeddedAndServed(t *testing.T) {
	assets := Assets()
	for _, name := range []string{"js/wizard.js", "css/wizard.css"} {
		info, err := fs.Stat(assets, name)
		if err != nil || info.IsDir() {
			t.Fatalf("embedded assets missing %s: %v", name, err)
		}
	}

	handler, _ := newTestHandler(t)

	jsRec := httptest.NewRecorder()
	handler.ServeHTTP(jsRec, httptest.NewRequest(http.MethodGet, "/js/wizard.js?v=9.9.9", nil))
	if jsRec.Code != http.StatusOK {
		t.Fatalf("GET /js/wizard.js status = %d", jsRec.Code)
	}
	if ct := jsRec.Header().Get("Content-Type"); !strings.Contains(ct, "javascript") {
		t.Fatalf("wizard.js content-type = %q", ct)
	}
	js := jsRec.Body.String()
	for _, marker := range []string{
		"window.BetterDeskWizard",
		"modal-overlay wizard-overlay",
		"evaluateBackdropClose",
		"createDraftAutosaver",
		"createSummaryStep",
		"/api/panel/deployment/state",
		"/api/panel/session/reauth",
		"postReauth",
		"aria-modal",
	} {
		if !strings.Contains(js, marker) {
			t.Errorf("wizard.js missing %q", marker)
		}
	}

	cssRec := httptest.NewRecorder()
	handler.ServeHTTP(cssRec, httptest.NewRequest(http.MethodGet, "/css/wizard.css?v=9.9.9", nil))
	if cssRec.Code != http.StatusOK {
		t.Fatalf("GET /css/wizard.css status = %d", cssRec.Code)
	}
	if ct := cssRec.Header().Get("Content-Type"); !strings.Contains(ct, "text/css") {
		t.Fatalf("wizard.css content-type = %q", ct)
	}
	css := cssRec.Body.String()
	for _, marker := range []string{
		".wizard-modal",
		".wizard-draft-status",
		".wizard-secret-hint",
		".wizard-reauth",
		".wizard-diff-values",
	} {
		if !strings.Contains(css, marker) {
			t.Errorf("wizard.css missing %q", marker)
		}
	}
}

func TestWizardShellWiredIntoGoAppLayout(t *testing.T) {
	handler, _ := newTestHandler(t)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/?lang=pl", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	body := rec.Body.String()

	for _, want := range []string{
		`/css/wizard.css?v=9.9.9.`,
		`/js/wizard.js?v=9.9.9.`,
		`wizardI18n:`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("app shell missing %q", want)
		}
	}
	// console-kit loads before wizard.css and wizard.js before page islands.
	kitAt := strings.Index(body, `/css/console-kit.css`)
	wizardCssAt := strings.Index(body, `/css/wizard.css`)
	if kitAt < 0 || wizardCssAt < 0 || wizardCssAt < kitAt {
		t.Fatal("wizard.css must be loaded after console-kit.css")
	}
	wizardJSAt := strings.Index(body, `/js/wizard.js`)
	pageJSAt := strings.Index(body, `/js/dashboard.js`)
	if wizardJSAt < 0 || pageJSAt < 0 || wizardJSAt > pageJSAt {
		t.Fatal("wizard.js must be loaded globally before page scripts")
	}
	// The shell injects translated wizard/deployment trees for the request locale.
	if !strings.Contains(body, "Krok {n} z {total}") {
		t.Fatal("app shell did not inject the Polish wizardI18n tree")
	}
	if !strings.Contains(body, `"deployment"`) || !strings.Contains(body, `"wizard"`) {
		t.Fatal("wizardI18n is missing the wizard/deployment groups")
	}
}

func TestWizardCssUsesKitControlsOnly(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("assets", "css", "wizard.css"))
	if err != nil {
		t.Fatal(err)
	}
	css := string(raw)
	banned := regexp.MustCompile(`(?m)(^|\})\s*\.(btn|btn-primary|btn-secondary|btn-ghost|btn-danger|form-input|form-select|form-textarea|search-field)\b`)
	if match := banned.FindString(css); match != "" {
		t.Errorf("wizard.css must not redefine console-kit controls, found %q", strings.TrimSpace(match))
	}
	if strings.Contains(css, "gradient(") || strings.Contains(css, "backdrop-filter") {
		t.Error("wizard.css must stay flat (no gradients/backdrop-filter)")
	}
	// The overlay itself is hidden by console-kit until `.open`; wizard.css
	// must not force `.modal-overlay` or `.wizard-overlay` visible.
	if regexp.MustCompile(`\.modal-overlay\s*\{[^}]*display:\s*flex`).MatchString(css) {
		t.Error("wizard.css must not override the kit's closed modal-overlay display rule")
	}
}

func TestWizardModalContractMarkers(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("assets", "js", "wizard.js"))
	if err != nil {
		t.Fatal(err)
	}
	js := string(raw)
	for _, want := range []string{
		"overlay.className = 'modal-overlay wizard-overlay'",
		"overlay.hidden = true",
		"overlay.hidden = false",
		"overlay.classList.add('open')",
		"overlay.classList.remove('open')",
		"overlay.setAttribute('role', 'dialog')",
		"overlay.setAttribute('aria-modal', 'true')",
		"pointerdown",
		"pointerup",
		"evaluateBackdropClose",
		"trapTab",
		"removeEventListener('keydown', onKeyDown, true)",
	} {
		if !strings.Contains(js, want) {
			t.Errorf("wizard.js missing modal contract marker %q", want)
		}
	}
	// Backdrop close must require both pointerdown and click on the backdrop.
	if !strings.Contains(js, "state.pointerDownOnBackdrop !== true") ||
		!strings.Contains(js, "state.clickOnBackdrop !== true") {
		t.Error("close guard must require pointerdown and click on the backdrop")
	}
}

func TestWizardI18nGroupsAndClientTree(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("i18n", "en.json"))
	if err != nil {
		t.Fatal(err)
	}
	en := string(raw)
	required := []string{
		`"wizard"`,
		`"apply": "Apply settings"`,
		`"step_of": "Step {n} of {total}"`,
		`"draft_saved": "Draft saved"`,
		`"secret_enter_again": "Enter again for security"`,
		`"reauth_title": "Confirm your identity"`,
		`"deployment"`,
		`"title": "Deployment Center"`,
		`"first_start"`,
		`"updates_backup"`,
		`"managed_instance"`,
		`"deployment_center_v1"`,
	}
	for _, want := range required {
		if !strings.Contains(en, want) {
			t.Errorf("en.json missing %q", want)
		}
	}

	renderer, err := New(Options{ProductVersion: "9.9.9", AppName: "BetterDesk"})
	if err != nil {
		t.Fatalf("New renderer: %v", err)
	}
	enTree := renderer.clientI18n("en")
	plTree := renderer.clientI18n("pl")
	wizardEN, ok := enTree["wizard"].(map[string]any)
	if !ok {
		t.Fatalf("en clientI18n missing wizard group: %#v", enTree)
	}
	if wizardEN["draft_saved"] != "Draft saved" {
		t.Fatalf("en wizard.draft_saved = %#v", wizardEN["draft_saved"])
	}
	wizardPL, ok := plTree["wizard"].(map[string]any)
	if !ok {
		t.Fatalf("pl clientI18n missing wizard group: %#v", plTree)
	}
	if wizardPL["draft_saved"] == wizardEN["draft_saved"] {
		t.Fatal("pl wizard.draft_saved was not translated")
	}
	depEN, ok := enTree["deployment"].(map[string]any)
	if !ok {
		t.Fatalf("en clientI18n missing deployment group: %#v", enTree)
	}
	wizards, ok := depEN["wizards"].(map[string]any)
	if !ok {
		t.Fatalf("en deployment.wizards = %#v", depEN["wizards"])
	}
	for _, id := range []string{"first_start", "security", "email", "updates_backup", "managed_instance"} {
		entry, ok := wizards[id].(map[string]any)
		if !ok || entry["title"] == "" || entry["description"] == "" {
			t.Errorf("deployment.wizards.%s incomplete: %#v", id, wizards[id])
		}
	}
}
