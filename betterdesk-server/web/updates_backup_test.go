package web

// P8 — Updates & backup wizard page contract tests.
//
// The wizard assets are embedded and served, both entry pages (/deployment and
// /settings?tab=updates) load the script, the Settings updates card exposes the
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

func TestUpdatesBackupWizardAssetsAreEmbeddedAndServed(t *testing.T) {
	assets := Assets()
	for _, name := range []string{"js/updates_backup.js", "css/updates_backup.css"} {
		info, err := fs.Stat(assets, name)
		if err != nil || info.IsDir() {
			t.Fatalf("embedded asset missing %s: %v", name, err)
		}
	}
	handler := deploymentTestHandler(t, selectorViewer(true), true)

	jsRec := httptest.NewRecorder()
	handler.ServeHTTP(jsRec, httptest.NewRequest(http.MethodGet, "/js/updates_backup.js?v=9.9.9", nil))
	if jsRec.Code != http.StatusOK {
		t.Fatalf("GET /js/updates_backup.js status = %d", jsRec.Code)
	}
	js := jsRec.Body.String()
	for _, marker := range []string{
		"window.BetterDeskUpdatesBackupWizard",
		"registerWizard('updates-backup'",
		"data-open-deployment-wizard",
		"buildApplyPlan",
		"buildBackupNowPlan",
		"isCriticalChange",
		"validateScheduleState",
		"secretFields: ['backup_smb_password']",
		"complete: false",
		"data-updates-docker-note",
		"_image_based",
		"updates-docker-note",
		"/api/panel/deployment/wizards/updates-backup/complete",
		"/api/panel/session/reauth",
		"/api/system/updater/status",
		"/api/settings/update_channel",
		"/api/settings/backup_schedule_enabled",
		"/api/settings/backup_schedule_cron",
		"/api/settings/backup_retention_days",
		"/api/settings/backup_before_update",
		"/api/system/backup/create",
		"critical: function",
	} {
		if !strings.Contains(js, marker) {
			t.Errorf("updates_backup.js missing %q", marker)
		}
	}
	if strings.Contains(js, "modal-overlay") {
		t.Error("updates_backup.js must open through the shared wizard shell, not its own overlay")
	}
	for _, forbidden := range []string{
		"/api/settings/updates/channel", "/api/settings/backup/schedule",
		"/api/settings/backup/retention", "/api/settings/updates/backup-before",
	} {
		if strings.Contains(js, forbidden) {
			t.Errorf("updates_backup.js must not call Node-only endpoint %s", forbidden)
		}
	}

	cssRec := httptest.NewRecorder()
	handler.ServeHTTP(cssRec, httptest.NewRequest(http.MethodGet, "/css/updates_backup.css?v=9.9.9", nil))
	if cssRec.Code != http.StatusOK {
		t.Fatalf("GET /css/updates_backup.css status = %d", cssRec.Code)
	}
	css := cssRec.Body.String()
	banned := regexp.MustCompile(`(?m)(^|\})\s*\.(btn|btn-primary|btn-secondary|btn-ghost|btn-danger|form-input|form-select|form-textarea|form-error|form-hint|form-check|search-field|badge|modal)\b`)
	if match := banned.FindString(css); match != "" {
		t.Errorf("updates_backup.css must not redefine console-kit controls, found %q", strings.TrimSpace(match))
	}
	if strings.Contains(css, "gradient(") || strings.Contains(css, "backdrop-filter") {
		t.Error("updates_backup.css must stay flat (no gradients/backdrop-filter)")
	}
	for _, marker := range []string{".updates-fields", ".updates-grid", ".updates-backup", ".updates-docker-note"} {
		if !strings.Contains(css, marker) {
			t.Errorf("updates_backup.css missing %q", marker)
		}
	}
}

func TestUpdatesBackupWizardLoadedOnDeploymentAndSettings(t *testing.T) {
	handler := deploymentTestHandler(t, selectorViewer(true), true)

	deploymentRec := httptest.NewRecorder()
	handler.ServeHTTP(deploymentRec, httptest.NewRequest(http.MethodGet, "/deployment", nil))
	if deploymentRec.Code != http.StatusOK {
		t.Fatalf("GET /deployment status = %d", deploymentRec.Code)
	}
	deploymentBody := deploymentRec.Body.String()
	for _, want := range []string{
		`/js/updates_backup.js?v=9.9.9.`,
		`/css/updates_backup.css?v=9.9.9.`,
	} {
		if !strings.Contains(deploymentBody, want) {
			t.Errorf("deployment page missing %q", want)
		}
	}
	deploymentAt := strings.Index(deploymentBody, `/js/deployment.js`)
	firstStartAt := strings.Index(deploymentBody, `/js/first_start.js`)
	securityAt := strings.Index(deploymentBody, `/js/security_wizard.js`)
	emailAt := strings.Index(deploymentBody, `/js/email_wizard.js`)
	updatesAt := strings.Index(deploymentBody, `/js/updates_backup.js`)
	if deploymentAt < 0 || firstStartAt < 0 || securityAt < 0 || emailAt < 0 || updatesAt < 0 ||
		deploymentAt > firstStartAt || firstStartAt > securityAt || securityAt > emailAt || emailAt > updatesAt {
		t.Fatalf("deployment script order wrong: deployment=%d first_start=%d security=%d email=%d updates=%d",
			deploymentAt, firstStartAt, securityAt, emailAt, updatesAt)
	}

	settingsRec := httptest.NewRecorder()
	handler.ServeHTTP(settingsRec, httptest.NewRequest(http.MethodGet, "/settings?tab=updates", nil))
	if settingsRec.Code != http.StatusOK {
		t.Fatalf("GET /settings?tab=updates status = %d", settingsRec.Code)
	}
	settingsBody := settingsRec.Body.String()
	for _, want := range []string{
		`/js/updates_backup.js?v=9.9.9.`,
		`/css/updates_backup.css?v=9.9.9.`,
		`id="settings-updates-backup-card"`,
		`data-open-deployment-wizard="updates-backup"`,
		`Configure with wizard`,
		`/js/settings.js`,
	} {
		if !strings.Contains(settingsBody, want) {
			t.Errorf("settings page missing %q", want)
		}
	}
	settingsAt := strings.Index(settingsBody, `/js/settings.js`)
	securityAt = strings.Index(settingsBody, `/js/security_wizard.js`)
	emailAt = strings.Index(settingsBody, `/js/email_wizard.js`)
	updatesAt = strings.Index(settingsBody, `/js/updates_backup.js`)
	if settingsAt < 0 || securityAt < 0 || emailAt < 0 || updatesAt < 0 ||
		settingsAt > securityAt || securityAt > emailAt || emailAt > updatesAt {
		t.Fatalf("settings script order wrong: settings=%d security=%d email=%d updates=%d",
			settingsAt, securityAt, emailAt, updatesAt)
	}
	cardAt := strings.Index(settingsBody, `id="settings-updates-backup-card"`)
	triggerAt := strings.Index(settingsBody, `data-open-deployment-wizard="updates-backup"`)
	if cardAt < 0 || triggerAt < cardAt {
		t.Fatal("wizard trigger is not rendered inside the Updates wizard card")
	}
	restricted := deploymentTestHandler(t, selectorViewer(false), true)
	rec := httptest.NewRecorder()
	restricted.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/settings?tab=updates", nil))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("restricted settings status = %d, want 403", rec.Code)
	}
}

func TestUpdatesBackupWizardI18nKeysAcrossLocales(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("i18n", "en.json"))
	if err != nil {
		t.Fatal(err)
	}
	var en map[string]any
	if err := json.Unmarshal(raw, &en); err != nil {
		t.Fatal(err)
	}
	deployment, _ := en["deployment"].(map[string]any)
	updatesDeployment, _ := deployment["updates_backup"].(map[string]any)
	if updatesDeployment == nil {
		t.Fatal("en.json has no deployment.updates_backup group")
	}
	if updatesDeployment["open_wizard"] != "Configure with wizard" {
		t.Errorf("en deployment.updates_backup.open_wizard = %#v", updatesDeployment["open_wizard"])
	}
	wizard, _ := en["wizard"].(map[string]any)
	wizardUpdates, _ := wizard["updates"].(map[string]any)
	if wizardUpdates == nil {
		t.Fatal("en.json has no wizard.updates group")
	}
	for key, want := range map[string]string{
		"step1_title":        "Update channel",
		"step2_title":        "Backups",
		"docker_title":       "Docker image deployment",
		"schedule_enabled":   "Enable scheduled backups",
		"retention":          "Retention (days)",
		"backup_now":         "Create backup",
		"done_title":         "Update settings saved",
		"schedule_cron_hint": "Five-field cron expression, for example 0 2 * * * for a daily backup at 02:00.",
	} {
		if wizardUpdates[key] != want {
			t.Errorf("en wizard.updates.%s = %#v, want %q", key, wizardUpdates[key], want)
		}
	}

	jsRaw, err := os.ReadFile(filepath.Join("assets", "js", "updates_backup.js"))
	if err != nil {
		t.Fatal(err)
	}
	keyRe := regexp.MustCompile(`'((?:deployment|wizard|settings|nav|common)\.[a-z0-9_.]+)'`)
	keys := map[string]bool{"deployment.updates_backup.open_wizard": true}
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
		t.Fatalf("only %d updates wizard keys discovered; the key scan is broken", len(keys))
	}

	plTree := renderer.clientI18n("pl")
	enTree := renderer.clientI18n("en")
	plWizard, _ := plTree["wizard"].(map[string]any)
	plWizardUpdates, _ := plWizard["updates"].(map[string]any)
	enWizard, _ := enTree["wizard"].(map[string]any)
	enWizardUpdates, _ := enWizard["updates"].(map[string]any)
	if plWizardUpdates == nil || enWizardUpdates == nil {
		t.Fatal("clientI18n is missing the wizard.updates subtree")
	}
	for _, key := range []string{"done_title", "docker_note", "backup_now", "retention"} {
		value, _ := plWizardUpdates[key].(string)
		if value == "" {
			t.Errorf("pl clientI18n missing wizard.updates.%s", key)
		}
	}
	if plWizardUpdates["done_title"] == enWizardUpdates["done_title"] {
		t.Fatal("pl clientI18n wizard.updates.done_title was not translated")
	}
	plDeployment, _ := plTree["deployment"].(map[string]any)
	plUpdates, _ := plDeployment["updates_backup"].(map[string]any)
	if plUpdates == nil || plUpdates["open_wizard"] != "Skonfiguruj kreatorem" {
		t.Errorf("pl clientI18n deployment.updates_backup.open_wizard = %v", plUpdates)
	}
}
