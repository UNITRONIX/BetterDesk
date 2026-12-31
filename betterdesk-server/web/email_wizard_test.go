package web

// P7 — Email & notifications wizard page contract tests.
//
// The wizard assets are embedded and served, both entry pages (/deployment and
// /settings?tab=email) load the script, the Settings email card exposes the
// shared "Configure with wizard" trigger, the stylesheet stays on console-kit
// controls and every key the script references resolves in every locale,
// including the settings.email labels shipped to client islands.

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

func TestEmailWizardAssetsAreEmbeddedAndServed(t *testing.T) {
	assets := Assets()
	for _, name := range []string{"js/email_wizard.js", "css/email_wizard.css"} {
		info, err := fs.Stat(assets, name)
		if err != nil || info.IsDir() {
			t.Fatalf("embedded asset missing %s: %v", name, err)
		}
	}
	handler := deploymentTestHandler(t, selectorViewer(true), true)

	jsRec := httptest.NewRecorder()
	handler.ServeHTTP(jsRec, httptest.NewRequest(http.MethodGet, "/js/email_wizard.js?v=9.9.9", nil))
	if jsRec.Code != http.StatusOK {
		t.Fatalf("GET /js/email_wizard.js status = %d", jsRec.Code)
	}
	js := jsRec.Body.String()
	for _, marker := range []string{
		"window.BetterDeskEmailWizard",
		"registerWizard('email'",
		"data-open-deployment-wizard",
		"buildApplyPlan",
		"buildTestPlan",
		"isCriticalChange",
		"validateForTest",
		"secretFields: ['smtp_password']",
		"complete: false",
		"/api/panel/deployment/wizards/email/complete",
		"/api/panel/session/reauth",
		"/api/panel/settings/mail",
		"/api/panel/settings/mail/test",
		"isSessionElevated",
		"promptReauth",
	} {
		if !strings.Contains(js, marker) {
			t.Errorf("email_wizard.js missing %q", marker)
		}
	}
	if strings.Contains(js, "modal-overlay") {
		t.Error("email_wizard.js must open through the shared wizard shell, not its own overlay")
	}
	for _, forbidden := range []string{"/api/settings/email", "/api/settings/smtp"} {
		if strings.Contains(js, forbidden) {
			t.Errorf("email_wizard.js must not call Node-only endpoint %s", forbidden)
		}
	}

	cssRec := httptest.NewRecorder()
	handler.ServeHTTP(cssRec, httptest.NewRequest(http.MethodGet, "/css/email_wizard.css?v=9.9.9", nil))
	if cssRec.Code != http.StatusOK {
		t.Fatalf("GET /css/email_wizard.css status = %d", cssRec.Code)
	}
	css := cssRec.Body.String()
	banned := regexp.MustCompile(`(?m)(^|\})\s*\.(btn|btn-primary|btn-secondary|btn-ghost|btn-danger|form-input|form-select|form-textarea|form-error|form-hint|form-check|search-field|badge|modal)\b`)
	if match := banned.FindString(css); match != "" {
		t.Errorf("email_wizard.css must not redefine console-kit controls, found %q", strings.TrimSpace(match))
	}
	if strings.Contains(css, "gradient(") || strings.Contains(css, "backdrop-filter") {
		t.Error("email_wizard.css must stay flat (no gradients/backdrop-filter)")
	}
	for _, marker := range []string{".email-fields", ".email-grid", ".email-test", ".email-test-row"} {
		if !strings.Contains(css, marker) {
			t.Errorf("email_wizard.css missing %q", marker)
		}
	}
}

func TestEmailWizardLoadedOnDeploymentAndSettings(t *testing.T) {
	handler := deploymentTestHandler(t, selectorViewer(true), true)

	deploymentRec := httptest.NewRecorder()
	handler.ServeHTTP(deploymentRec, httptest.NewRequest(http.MethodGet, "/deployment", nil))
	if deploymentRec.Code != http.StatusOK {
		t.Fatalf("GET /deployment status = %d", deploymentRec.Code)
	}
	deploymentBody := deploymentRec.Body.String()
	for _, want := range []string{
		`/js/email_wizard.js?v=9.9.9.`,
		`/css/email_wizard.css?v=9.9.9.`,
	} {
		if !strings.Contains(deploymentBody, want) {
			t.Errorf("deployment page missing %q", want)
		}
	}
	deploymentAt := strings.Index(deploymentBody, `/js/deployment.js`)
	firstStartAt := strings.Index(deploymentBody, `/js/first_start.js`)
	securityAt := strings.Index(deploymentBody, `/js/security_wizard.js`)
	emailAt := strings.Index(deploymentBody, `/js/email_wizard.js`)
	if deploymentAt < 0 || firstStartAt < 0 || securityAt < 0 || emailAt < 0 ||
		deploymentAt > firstStartAt || firstStartAt > securityAt || securityAt > emailAt {
		t.Fatalf("deployment script order wrong: deployment=%d first_start=%d security=%d email=%d",
			deploymentAt, firstStartAt, securityAt, emailAt)
	}

	settingsRec := httptest.NewRecorder()
	handler.ServeHTTP(settingsRec, httptest.NewRequest(http.MethodGet, "/settings?tab=email", nil))
	if settingsRec.Code != http.StatusOK {
		t.Fatalf("GET /settings?tab=email status = %d", settingsRec.Code)
	}
	settingsBody := settingsRec.Body.String()
	for _, want := range []string{
		`/js/email_wizard.js?v=9.9.9.`,
		`/css/email_wizard.css?v=9.9.9.`,
		`id="settings-email-card"`,
		`data-open-deployment-wizard="email"`,
		`/js/settings.js`,
	} {
		if !strings.Contains(settingsBody, want) {
			t.Errorf("settings page missing %q", want)
		}
	}
	settingsAt := strings.Index(settingsBody, `/js/settings.js`)
	securityAt = strings.Index(settingsBody, `/js/security_wizard.js`)
	emailAt = strings.Index(settingsBody, `/js/email_wizard.js`)
	if settingsAt < 0 || securityAt < 0 || emailAt < 0 || settingsAt > securityAt || securityAt > emailAt {
		t.Fatalf("settings script order wrong: settings=%d security=%d email=%d", settingsAt, securityAt, emailAt)
	}
	// The trigger lives on the Email card, not on other email-tab cards.
	cardAt := strings.Index(settingsBody, `id="settings-email-card"`)
	triggerAt := strings.Index(settingsBody, `data-open-deployment-wizard="email"`)
	if cardAt < 0 || triggerAt < cardAt {
		t.Fatal("wizard trigger is not rendered inside the Email card")
	}
	// Without server.config the settings page remains forbidden.
	restricted := deploymentTestHandler(t, selectorViewer(false), true)
	rec := httptest.NewRecorder()
	restricted.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/settings?tab=email", nil))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("restricted settings status = %d, want 403", rec.Code)
	}
}

func TestEmailWizardI18nKeysAcrossLocales(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("i18n", "en.json"))
	if err != nil {
		t.Fatal(err)
	}
	var en map[string]any
	if err := json.Unmarshal(raw, &en); err != nil {
		t.Fatal(err)
	}
	deployment, _ := en["deployment"].(map[string]any)
	emailDeployment, _ := deployment["email"].(map[string]any)
	if emailDeployment == nil {
		t.Fatal("en.json has no deployment.email group")
	}
	if emailDeployment["open_wizard"] != "Configure with wizard" {
		t.Errorf("en deployment.email.open_wizard = %#v", emailDeployment["open_wizard"])
	}
	wizard, _ := en["wizard"].(map[string]any)
	wizardEmail, _ := wizard["email"].(map[string]any)
	if wizardEmail == nil {
		t.Fatal("en.json has no wizard.email group")
	}
	for key, want := range map[string]string{
		"step1_title": "Notifications",
		"step2_title": "SMTP server",
		"security":    "Connection security",
		"error_host":  "Enter the SMTP server address.",
		"test_title":  "Send test email",
		"done_title":  "Email settings saved",
	} {
		if wizardEmail[key] != want {
			t.Errorf("en wizard.email.%s = %#v, want %q", key, wizardEmail[key], want)
		}
	}

	jsRaw, err := os.ReadFile(filepath.Join("assets", "js", "email_wizard.js"))
	if err != nil {
		t.Fatal(err)
	}
	keyRe := regexp.MustCompile(`'((?:deployment|wizard|settings|nav|common)\.[a-z0-9_.]+)'`)
	keys := map[string]bool{"deployment.email.open_wizard": true}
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
	if len(keys) < 30 {
		t.Fatalf("only %d email wizard keys discovered; the key scan is broken", len(keys))
	}

	// The client tree must carry the settings.email labels the wizard renders
	// at runtime, translated per locale.
	plTree := renderer.clientI18n("pl")
	enTree := renderer.clientI18n("en")
	plSettings, _ := plTree["settings"].(map[string]any)
	plEmail, _ := plSettings["email"].(map[string]any)
	enSettings, _ := enTree["settings"].(map[string]any)
	enEmail, _ := enSettings["email"].(map[string]any)
	if plEmail == nil || enEmail == nil {
		t.Fatal("clientI18n is missing the settings.email subtree")
	}
	for _, key := range []string{"smtp_host", "smtp_port", "smtp_user", "smtp_pass", "smtp_from", "alert_email", "alert_email_hint"} {
		value, _ := plEmail[key].(string)
		if value == "" {
			t.Errorf("pl clientI18n missing settings.email.%s", key)
		}
	}
	if plEmail["smtp_host"] == enEmail["smtp_host"] {
		t.Fatal("pl clientI18n settings.email.smtp_host was not translated")
	}
	plWizard, _ := plTree["wizard"].(map[string]any)
	plWizardEmail, _ := plWizard["email"].(map[string]any)
	enWizard, _ := enTree["wizard"].(map[string]any)
	enWizardEmail, _ := enWizard["email"].(map[string]any)
	if plWizardEmail["done_title"] == enWizardEmail["done_title"] {
		t.Fatal("pl clientI18n wizard.email.done_title was not translated")
	}
}
