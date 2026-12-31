package web

// P10 — Managed-instance wizard page contract tests.
//
// The wizard assets are embedded and served, the hub page and the Server
// management page load the script (with the wizard trigger button), the
// stylesheet stays on console-kit controls and every key the script references
// resolves in every locale with a Polish translation.

import (
	"encoding/json"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

func TestManagedInstanceWizardAssetsAreEmbeddedAndServed(t *testing.T) {
	assets := Assets()
	for _, name := range []string{"js/managed_instance.js", "css/managed_instance.css"} {
		info, err := fs.Stat(assets, name)
		if err != nil || info.IsDir() {
			t.Fatalf("embedded asset missing %s: %v", name, err)
		}
	}
	handler := deploymentTestHandler(t, selectorViewer(true), true)

	jsRec := httptest.NewRecorder()
	handler.ServeHTTP(jsRec, httptest.NewRequest(http.MethodGet, "/js/managed_instance.js?v=9.9.9", nil))
	if jsRec.Code != http.StatusOK {
		t.Fatalf("GET /js/managed_instance.js status = %d", jsRec.Code)
	}
	js := jsRec.Body.String()
	for _, marker := range []string{
		"window.BetterDeskManagedInstanceWizard",
		"registerWizard('managed-instance'",
		"data-open-deployment-wizard",
		"/api/panel/instance/capabilities",
		"/api/panel/instance/plan",
		"/api/panel/instance/apply",
		"/api/panel/deployment/wizards/managed-instance/complete",
		"/api/panel/session/reauth",
		"secretFields: SECRET_FIELDS",
		"tls_cert_pem",
		"tls_key_pem",
		"capabilityFlags",
		"buildStepPlan",
		"buildApplyFlow",
		"buildInstancePayload",
		"docker_channel_missing",
		"compose_command",
		"restart_required",
		"critical: function",
		"complete: false",
	} {
		if !strings.Contains(js, marker) {
			t.Errorf("managed_instance.js missing %q", marker)
		}
	}
	if strings.Contains(js, "modal-overlay") {
		t.Error("managed_instance.js must open through the shared wizard shell, not its own overlay")
	}
	for _, forbidden := range []string{"docker.sock:/var/run", "/var/run/docker.sock"} {
		if strings.Contains(js, forbidden) {
			t.Errorf("managed_instance.js must not depend on %s", forbidden)
		}
	}
	literalRe := regexp.MustCompile(`/api/[A-Za-z0-9_./-]+`)
	found := map[string]bool{}
	for _, literal := range literalRe.FindAllString(js, -1) {
		found[literal] = true
	}
	var foundList []string
	for literal := range found {
		foundList = append(foundList, literal)
	}
	sort.Strings(foundList)
	expected := []string{
		"/api/panel/deployment/state",
		"/api/panel/deployment/wizards/managed-instance/complete",
		"/api/panel/deployment/wizards/managed-instance/draft",
		"/api/panel/instance/apply",
		"/api/panel/instance/capabilities",
		"/api/panel/instance/plan",
		"/api/panel/session/reauth",
	}
	if strings.Join(foundList, "\n") != strings.Join(expected, "\n") {
		t.Fatalf("managed_instance.js endpoint literals drifted\nfound:    %v\nexpected: %v", foundList, expected)
	}

	cssRec := httptest.NewRecorder()
	handler.ServeHTTP(cssRec, httptest.NewRequest(http.MethodGet, "/css/managed_instance.css?v=9.9.9", nil))
	if cssRec.Code != http.StatusOK {
		t.Fatalf("GET /css/managed_instance.css status = %d", cssRec.Code)
	}
	css := cssRec.Body.String()
	banned := regexp.MustCompile(`(?m)(^|\})\s*\.(btn|btn-primary|btn-secondary|btn-ghost|btn-danger|form-input|form-select|form-textarea|form-error|form-hint|form-check|search-field|badge|modal)\b`)
	if match := banned.FindString(css); match != "" {
		t.Errorf("managed_instance.css must not redefine console-kit controls, found %q", strings.TrimSpace(match))
	}
	if strings.Contains(css, "gradient(") || strings.Contains(css, "backdrop-filter") {
		t.Error("managed_instance.css must stay flat (no gradients/backdrop-filter)")
	}
	for _, marker := range []string{".mi-env", ".mi-diff-row", ".mi-command", ".mi-warning", ".mi-restart-required", ".mi-docker-note"} {
		if !strings.Contains(css, marker) {
			t.Errorf("managed_instance.css missing %q", marker)
		}
	}
}

func TestManagedInstanceWizardLoadedOnDeploymentAndServerManagement(t *testing.T) {
	handler := deploymentTestHandler(t, selectorViewer(true), true)

	deploymentRec := httptest.NewRecorder()
	handler.ServeHTTP(deploymentRec, httptest.NewRequest(http.MethodGet, "/deployment", nil))
	if deploymentRec.Code != http.StatusOK {
		t.Fatalf("GET /deployment status = %d", deploymentRec.Code)
	}
	deploymentBody := deploymentRec.Body.String()
	for _, want := range []string{
		`/js/managed_instance.js?v=9.9.9.`,
		`/css/managed_instance.css?v=9.9.9.`,
	} {
		if !strings.Contains(deploymentBody, want) {
			t.Errorf("deployment page missing %q", want)
		}
	}
	deploymentAt := strings.Index(deploymentBody, `/js/deployment.js`)
	updatesAt := strings.Index(deploymentBody, `/js/updates_backup.js`)
	managedAt := strings.Index(deploymentBody, `/js/managed_instance.js`)
	if deploymentAt < 0 || updatesAt < 0 || managedAt < 0 || deploymentAt > updatesAt || updatesAt > managedAt {
		t.Fatalf("deployment script order wrong: deployment=%d updates=%d managed=%d", deploymentAt, updatesAt, managedAt)
	}

	smRec := httptest.NewRecorder()
	handler.ServeHTTP(smRec, httptest.NewRequest(http.MethodGet, "/server-management", nil))
	if smRec.Code != http.StatusOK {
		t.Fatalf("GET /server-management status = %d", smRec.Code)
	}
	smBody := smRec.Body.String()
	for _, want := range []string{
		`/js/managed_instance.js?v=9.9.9.`,
		`/css/managed_instance.css?v=9.9.9.`,
		`data-open-deployment-wizard="managed-instance"`,
		`id="sm-managed-instance-wizard"`,
		`Open managed-instance wizard`,
		`/js/server_management.js`,
	} {
		if !strings.Contains(smBody, want) {
			t.Errorf("server management page missing %q", want)
		}
	}
	smScriptAt := strings.Index(smBody, `/js/server_management.js`)
	managedAt = strings.Index(smBody, `/js/managed_instance.js`)
	if smScriptAt < 0 || managedAt < 0 || smScriptAt > managedAt {
		t.Fatalf("server management script order wrong: server_management=%d managed=%d", smScriptAt, managedAt)
	}
	wizardBtnAt := strings.Index(smBody, `data-open-deployment-wizard="managed-instance"`)
	if wizardBtnAt < 0 || strings.Index(smBody, `dashboard-hero`) > wizardBtnAt {
		t.Fatal("managed-instance wizard trigger must be rendered inside the page hero")
	}

	restricted := deploymentTestHandler(t, selectorViewer(false), true)
	rec := httptest.NewRecorder()
	restricted.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/server-management", nil))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("restricted server management status = %d, want 403", rec.Code)
	}
}

func TestManagedInstanceWizardI18nKeysAcrossLocales(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("i18n", "en.json"))
	if err != nil {
		t.Fatal(err)
	}
	var en map[string]any
	if err := json.Unmarshal(raw, &en); err != nil {
		t.Fatal(err)
	}
	deployment, _ := en["deployment"].(map[string]any)
	managedDeployment, _ := deployment["managed_instance"].(map[string]any)
	if managedDeployment == nil || managedDeployment["open_wizard"] != "Open managed-instance wizard" {
		t.Fatalf("en deployment.managed_instance = %#v", deployment["managed_instance"])
	}
	wizard, _ := en["wizard"].(map[string]any)
	wizardManaged, _ := wizard["managed"].(map[string]any)
	if wizardManaged == nil {
		t.Fatal("en.json has no wizard.managed group")
	}
	for key, want := range map[string]string{
		"step_address":           "Public address",
		"step_ports":             "Ports",
		"step_tls":               "TLS",
		"step_config":            "Managed settings",
		"step_services":          "Service actions",
		"step_preview":           "Preview and apply",
		"restart_required":       "Restart required after apply",
		"docker_channel_missing": "No host-side control channel is configured and docker.sock is not used. After apply, run these commands on the Docker host:",
		"done_title":             "Instance configuration applied",
		"apply":                  "Apply configuration",
	} {
		if wizardManaged[key] != want {
			t.Errorf("en wizard.managed.%s = %#v, want %q", key, wizardManaged[key], want)
		}
	}

	jsRaw, err := os.ReadFile(filepath.Join("assets", "js", "managed_instance.js"))
	if err != nil {
		t.Fatal(err)
	}
	keyRe := regexp.MustCompile(`'((?:deployment|wizard|settings|nav|common)\.[a-z0-9_.]+)'`)
	keys := map[string]bool{
		"deployment.wizards.managed_instance.title": true,
		"deployment.managed_instance.open_wizard":   true,
	}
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
	if len(keys) < 70 {
		t.Fatalf("only %d managed-instance keys discovered; the key scan is broken", len(keys))
	}

	plTree := renderer.clientI18n("pl")
	enTree := renderer.clientI18n("en")
	plWizard, _ := plTree["wizard"].(map[string]any)
	plWizardManaged, _ := plWizard["managed"].(map[string]any)
	enWizard, _ := enTree["wizard"].(map[string]any)
	enWizardManaged, _ := enWizard["managed"].(map[string]any)
	if plWizardManaged == nil || enWizardManaged == nil {
		t.Fatal("clientI18n is missing the wizard.managed subtree")
	}
	for _, key := range []string{"done_title", "restart_required", "docker_channel_missing", "apply", "step_services"} {
		value, _ := plWizardManaged[key].(string)
		if value == "" {
			t.Errorf("pl clientI18n missing wizard.managed.%s", key)
		}
		if value == enWizardManaged[key] {
			t.Errorf("pl clientI18n wizard.managed.%s was not translated", key)
		}
	}
	plDeployment, _ := plTree["deployment"].(map[string]any)
	plManaged, _ := plDeployment["managed_instance"].(map[string]any)
	if plManaged == nil || plManaged["open_wizard"] != "Otwórz kreator zarządzanej instancji" {
		t.Errorf("pl clientI18n deployment.managed_instance = %v", plManaged)
	}
}
