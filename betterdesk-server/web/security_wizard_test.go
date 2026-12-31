package web

// P6 — Access security wizard page contract tests.
//
// The wizard assets are embedded and served, both entry pages (/deployment and
// /settings?tab=auth) load the script, the Settings security card exposes the
// shared "Configure with wizard" trigger, the stylesheet stays on console-kit
// controls and every key the script references resolves in every locale.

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

func TestSecurityWizardAssetsAreEmbeddedAndServed(t *testing.T) {
	assets := Assets()
	for _, name := range []string{"js/security_wizard.js", "css/security_wizard.css"} {
		info, err := fs.Stat(assets, name)
		if err != nil || info.IsDir() {
			t.Fatalf("embedded asset missing %s: %v", name, err)
		}
	}
	handler := deploymentTestHandler(t, selectorViewer(true), true)

	jsRec := httptest.NewRecorder()
	handler.ServeHTTP(jsRec, httptest.NewRequest(http.MethodGet, "/js/security_wizard.js?v=9.9.9", nil))
	if jsRec.Code != http.StatusOK {
		t.Fatalf("GET /js/security_wizard.js status = %d", jsRec.Code)
	}
	js := jsRec.Body.String()
	for _, marker := range []string{
		"window.BetterDeskSecurityWizard",
		"registerWizard('security'",
		"data-open-deployment-wizard",
		"buildApplyPlan",
		"isCriticalChange",
		"validateTotpState",
		"secretFields: ['totp_code', 'totp_secret', 'admin_password']",
		"complete: false",
		"totp_code",
		"/api/panel/deployment/wizards/security/complete",
		"/api/panel/session/reauth",
		"/api/panel/account/totp/enable",
		"/api/settings/enrollment_rich_approve",
		"/api/settings/client_session_expiry_days",
	} {
		if !strings.Contains(js, marker) {
			t.Errorf("security_wizard.js missing %q", marker)
		}
	}
	if strings.Contains(js, "modal-overlay") {
		t.Error("security_wizard.js must open through the shared wizard shell, not its own overlay")
	}
	if strings.Contains(js, "/api/settings/enrollment'") || strings.Contains(js, "/api/settings/client-sessions'") {
		t.Error("security_wizard.js must not call Node-only grouped settings endpoints")
	}

	cssRec := httptest.NewRecorder()
	handler.ServeHTTP(cssRec, httptest.NewRequest(http.MethodGet, "/css/security_wizard.css?v=9.9.9", nil))
	if cssRec.Code != http.StatusOK {
		t.Fatalf("GET /css/security_wizard.css status = %d", cssRec.Code)
	}
	css := cssRec.Body.String()
	banned := regexp.MustCompile(`(?m)(^|\})\s*\.(btn|btn-primary|btn-secondary|btn-ghost|btn-danger|form-input|form-select|form-textarea|form-error|form-hint|form-check|search-field|badge|modal)\b`)
	if match := banned.FindString(css); match != "" {
		t.Errorf("security_wizard.css must not redefine console-kit controls, found %q", strings.TrimSpace(match))
	}
	if strings.Contains(css, "gradient(") || strings.Contains(css, "backdrop-filter") {
		t.Error("security_wizard.css must stay flat (no gradients/backdrop-filter)")
	}
	for _, marker := range []string{".security-secret-code", ".security-recovery-list", ".security-options"} {
		if !strings.Contains(css, marker) {
			t.Errorf("security_wizard.css missing %q", marker)
		}
	}
}

func TestSecurityWizardLoadedOnDeploymentAndSettings(t *testing.T) {
	handler := deploymentTestHandler(t, selectorViewer(true), true)

	deploymentRec := httptest.NewRecorder()
	handler.ServeHTTP(deploymentRec, httptest.NewRequest(http.MethodGet, "/deployment", nil))
	if deploymentRec.Code != http.StatusOK {
		t.Fatalf("GET /deployment status = %d", deploymentRec.Code)
	}
	deploymentBody := deploymentRec.Body.String()
	for _, want := range []string{
		`/js/security_wizard.js?v=9.9.9.`,
		`/css/security_wizard.css?v=9.9.9.`,
	} {
		if !strings.Contains(deploymentBody, want) {
			t.Errorf("deployment page missing %q", want)
		}
	}
	deploymentAt := strings.Index(deploymentBody, `/js/deployment.js`)
	firstStartAt := strings.Index(deploymentBody, `/js/first_start.js`)
	securityAt := strings.Index(deploymentBody, `/js/security_wizard.js`)
	if deploymentAt < 0 || firstStartAt < 0 || securityAt < 0 || deploymentAt > firstStartAt || firstStartAt > securityAt {
		t.Fatalf("deployment script order wrong: deployment=%d first_start=%d security=%d",
			deploymentAt, firstStartAt, securityAt)
	}

	settingsRec := httptest.NewRecorder()
	handler.ServeHTTP(settingsRec, httptest.NewRequest(http.MethodGet, "/settings?tab=auth", nil))
	if settingsRec.Code != http.StatusOK {
		t.Fatalf("GET /settings?tab=auth status = %d", settingsRec.Code)
	}
	settingsBody := settingsRec.Body.String()
	for _, want := range []string{
		`/js/security_wizard.js?v=9.9.9.`,
		`/css/security_wizard.css?v=9.9.9.`,
		`id="settings-security-card"`,
		`data-open-deployment-wizard="security"`,
		`/js/settings.js`,
	} {
		if !strings.Contains(settingsBody, want) {
			t.Errorf("settings page missing %q", want)
		}
	}
	settingsAt := strings.Index(settingsBody, `/js/settings.js`)
	securityAt = strings.Index(settingsBody, `/js/security_wizard.js`)
	if settingsAt < 0 || securityAt < 0 || settingsAt > securityAt {
		t.Fatalf("settings script order wrong: settings=%d security=%d", settingsAt, securityAt)
	}
	// The trigger lives on the Security card, not on other auth cards.
	cardAt := strings.Index(settingsBody, `id="settings-security-card"`)
	triggerAt := strings.Index(settingsBody, `data-open-deployment-wizard="security"`)
	if cardAt < 0 || triggerAt < cardAt {
		t.Fatal("wizard trigger is not rendered inside the Security card")
	}
	// Without server.config the form is read-only but the button remains harmless.
	restricted := deploymentTestHandler(t, selectorViewer(false), true)
	rec := httptest.NewRecorder()
	restricted.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/settings?tab=auth", nil))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("restricted settings status = %d, want 403", rec.Code)
	}
}

func TestSecurityWizardI18nKeysAcrossLocales(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("i18n", "en.json"))
	if err != nil {
		t.Fatal(err)
	}
	var en map[string]any
	if err := json.Unmarshal(raw, &en); err != nil {
		t.Fatal(err)
	}
	deployment, _ := en["deployment"].(map[string]any)
	security, _ := deployment["security"].(map[string]any)
	if security == nil {
		t.Fatal("en.json has no deployment.security group")
	}
	for key, want := range map[string]string{
		"open_wizard":          "Configure with wizard",
		"approval_options":     "Approval options",
		"session_days_invalid": "Enter a whole number of days between 1 and 365.",
	} {
		if security[key] != want {
			t.Errorf("en deployment.security.%s = %#v, want %q", key, security[key], want)
		}
	}
	wizard, _ := en["wizard"].(map[string]any)
	wizardSecurity, _ := wizard["security"].(map[string]any)
	if wizardSecurity == nil {
		t.Fatal("en.json has no wizard.security group")
	}
	for _, key := range []string{"title", "step1_title", "rich_approve", "tag_picker", "step2_title", "step3_title", "days_short", "done_title", "done_text"} {
		if value, _ := wizardSecurity[key].(string); value == "" {
			t.Errorf("en wizard.security.%s is missing", key)
		}
	}

	jsRaw, err := os.ReadFile(filepath.Join("assets", "js", "security_wizard.js"))
	if err != nil {
		t.Fatal(err)
	}
	keyRe := regexp.MustCompile(`'((?:deployment|wizard|settings|nav|common)\.[a-z0-9_.]+)'`)
	keys := map[string]bool{"deployment.security.open_wizard": true}
	for _, match := range keyRe.FindAllStringSubmatch(string(jsRaw), -1) {
		keys[match[1]] = true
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
	if len(keys) < 40 {
		t.Fatalf("only %d security wizard keys discovered; the key scan is broken", len(keys))
	}

	// The client tree must carry the settings labels the wizard renders at runtime.
	plTree := renderer.clientI18n("pl")
	plSettings, _ := plTree["settings"].(map[string]any)
	for _, key := range clientI18nSettingsKeys {
		if value, _ := plSettings[key].(string); value == "" {
			t.Errorf("pl clientI18n missing settings.%s", key)
		}
	}
	enTree := renderer.clientI18n("en")
	enSettings, _ := enTree["settings"].(map[string]any)
	if plSettings["enrollment_rich_approve"] == enSettings["enrollment_rich_approve"] {
		t.Fatal("pl clientI18n settings.enrollment_rich_approve was not translated")
	}
}
