package api

// P6 — Access security wizard contract tests.
//
// The wizard reuses existing endpoints only, keeps TOTP credentials out of the
// draft table, and every critical write (enrollment, rich approval options,
// client session policy, admin TOTP policy and TOTP enablement) is applied
// after session re-authentication and leaves an audit trail.

import (
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/unitronix/betterdesk-server/audit"
	"github.com/unitronix/betterdesk-server/auth"
	"github.com/unitronix/betterdesk-server/db"
)

func TestDeploymentSecurityWizardUsesExistingEndpoints(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "web", "assets", "js", "security_wizard.js"))
	if err != nil {
		t.Fatalf("read security_wizard.js: %v", err)
	}
	source := string(raw)
	literalRe := regexp.MustCompile(`/api/[A-Za-z0-9_./-]+`)
	found := map[string]bool{}
	for _, literal := range literalRe.FindAllString(source, -1) {
		found[literal] = true
	}
	expected := map[string][]string{
		"/api/panel/deployment/state":                     {"GET"},
		"/api/panel/deployment/wizards/security/draft":    {"PUT", "DELETE"},
		"/api/panel/deployment/wizards/security/complete": {"POST"},
		"/api/panel/session/reauth":                       {"POST"},
		"/api/enrollment/mode":                            {"GET", "PUT"},
		"/api/settings/enrollment_mode":                   {"GET", "PUT"},
		"/api/settings/enrollment_rich_approve":           {"GET", "PUT"},
		"/api/settings/enrollment_tag_picker":             {"GET", "PUT"},
		"/api/settings/client_session_expiry_days":        {"GET", "PUT"},
		"/api/settings/client_session_sliding":            {"GET", "PUT"},
		"/api/settings/client_session_max_days":           {"GET", "PUT"},
		"/api/panel/account":                              {"GET"},
		"/api/panel/account/totp/setup":                   {"POST"},
		"/api/panel/account/totp/enable":                  {"POST"},
		"/api/panel/settings/security":                    {"GET", "PUT"},
	}
	var foundList []string
	for literal := range found {
		foundList = append(foundList, literal)
	}
	sort.Strings(foundList)
	var expectedList []string
	for literal := range expected {
		expectedList = append(expectedList, literal)
	}
	sort.Strings(expectedList)
	if strings.Join(foundList, "\n") != strings.Join(expectedList, "\n") {
		t.Fatalf("security_wizard.js endpoint literals drifted\nfound:    %v\nexpected: %v", foundList, expectedList)
	}
	// Node-only grouped endpoints must never be called by the Go wizard.
	for _, forbidden := range []string{"/api/settings/enrollment'", "/api/settings/client-sessions'"} {
		if strings.Contains(source, forbidden) {
			t.Errorf("security_wizard.js must not call Node-only endpoint %s", forbidden)
		}
	}

	entries := buildManifest(t)
	for literal, methods := range expected {
		for _, method := range methods {
			mounted := false
			for _, entry := range entries {
				if entry.Method == method && firstStartPatternMatches(entry.Path, literal) {
					mounted = true
					break
				}
			}
			if !mounted {
				t.Errorf("%s %s is not mounted by the API listener", method, literal)
			}
		}
	}
}

func TestDeploymentSecurityDraftNeverStoresTotpSecrets(t *testing.T) {
	_, database, base := deploymentTestServer(t, 19991)
	user := createConsoleUser(t, database, "sec-draft-admin", "admin-pass-123", "")
	client, csrf := deploymentLogin(t, base, "sec-draft-admin", "admin-pass-123")

	resp, body := deploymentDo(t, client, http.MethodGet, base+"/api/panel/deployment/state", "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("state status = %d body=%v", resp.StatusCode, body)
	}
	wizard := deploymentWizardState(t, deploymentData(t, body), "security")
	fields, _ := wizard["draft_fields"].([]any)
	found := map[string]map[string]any{}
	for _, raw := range fields {
		field, _ := raw.(map[string]any)
		key, _ := field["key"].(string)
		found[key] = field
	}
	for _, key := range []string{
		"enrollment_mode", "enrollment_rich_approve", "enrollment_tag_picker",
		"require_totp_admins", "client_session_expiry_days", "client_session_sliding", "client_session_max_days",
	} {
		if _, ok := found[key]; !ok {
			t.Errorf("security draft schema missing %s", key)
		}
	}
	for _, secretKey := range []string{"totp_code", "totp_secret", "admin_password"} {
		field, ok := found[secretKey]
		if !ok {
			t.Errorf("security draft schema missing secret field %s", secretKey)
			continue
		}
		if field["secret"] != true {
			t.Errorf("%s must be marked secret: %v", secretKey, field)
		}
	}

	const totpCode = "654321"
	const totpSecret = "JBSWY3DPEHPK3PXP"
	saveResp, saveBody := deploymentDo(t, client, http.MethodPut, base+"/api/panel/deployment/wizards/security/draft", csrf, map[string]any{
		"data": map[string]any{
			"enrollment_mode":            "managed",
			"enrollment_rich_approve":    false,
			"enrollment_tag_picker":      false,
			"require_totp_admins":        true,
			"client_session_expiry_days": 14,
			"client_session_sliding":     false,
			"client_session_max_days":    60,
			"totp_code":                  totpCode,
			"totp_secret":                totpSecret,
			"admin_password":             "draft-password-secret",
			"totp_secret_key":            "unlisted-secret",
		},
	})
	if saveResp.StatusCode != http.StatusOK {
		t.Fatalf("security draft save status = %d body=%v", saveResp.StatusCode, saveBody)
	}
	data := deploymentData(t, saveBody)
	draft, _ := data["draft"].(map[string]any)
	if draft["enrollment_mode"] != "managed" || draft["enrollment_rich_approve"] != false ||
		draft["enrollment_tag_picker"] != false || draft["require_totp_admins"] != true ||
		draft["client_session_expiry_days"] != float64(14) || draft["client_session_sliding"] != false ||
		draft["client_session_max_days"] != float64(60) {
		t.Fatalf("filtered security draft = %v", draft)
	}
	for _, secretKey := range []string{"totp_code", "totp_secret", "admin_password", "totp_secret_key"} {
		if _, leaked := draft[secretKey]; leaked {
			t.Fatalf("draft stored secret field %s: %v", secretKey, draft)
		}
	}
	omitted, _ := data["omitted_secrets"].([]any)
	omittedSet := map[string]bool{}
	for _, entry := range omitted {
		omittedSet[entry.(string)] = true
	}
	for _, key := range []string{"totp_code", "totp_secret", "admin_password"} {
		if !omittedSet[key] {
			t.Errorf("omitted_secrets missing %s: %v", key, omitted)
		}
	}
	dropped, _ := data["dropped_fields"].([]any)
	if len(dropped) != 1 || dropped[0] != "totp_secret_key" {
		t.Fatalf("dropped_fields = %v", dropped)
	}

	store := database.(db.DeploymentStore)
	stored, err := store.GetDeploymentWizardDraft(user.ID, "security")
	if err != nil || stored == nil {
		t.Fatalf("stored draft = %+v, %v", stored, err)
	}
	for _, forbidden := range []string{totpCode, totpSecret, "draft-password-secret", "unlisted-secret", `"totp_code"`, `"totp_secret"`} {
		if strings.Contains(stored.Payload, forbidden) {
			t.Fatalf("stored draft leaked %q: %s", forbidden, stored.Payload)
		}
	}

	_, stateBody := deploymentDo(t, client, http.MethodGet, base+"/api/panel/deployment/state", "", nil)
	stateWizard := deploymentWizardState(t, deploymentData(t, stateBody), "security")
	stateDraft, _ := stateWizard["draft"].(map[string]any)
	for _, secretKey := range []string{"totp_code", "totp_secret", "admin_password"} {
		if _, leaked := stateDraft[secretKey]; leaked {
			t.Fatalf("state draft exposed %s: %v", secretKey, stateDraft)
		}
	}
}

func TestDeploymentSecurityApplyReauthAndAudit(t *testing.T) {
	srv, database, base := deploymentTestServer(t, 19992)
	admin := createConsoleUser(t, database, "sec-apply-admin", "admin-pass-123", "")
	client, csrf := deploymentLogin(t, base, "sec-apply-admin", "admin-pass-123")

	// Defaults come from the settings registry definitions.
	_, expiryBody := deploymentDo(t, client, http.MethodGet, base+"/api/settings/client_session_expiry_days", "", nil)
	if expiryBody["default"] != "7" {
		t.Fatalf("client_session_expiry_days default = %v", expiryBody["default"])
	}
	_, richBody := deploymentDo(t, client, http.MethodGet, base+"/api/settings/enrollment_rich_approve", "", nil)
	if richBody["default"] != "true" {
		t.Fatalf("enrollment_rich_approve default = %v", richBody["default"])
	}

	// Critical wizard completion is refused before elevation.
	denied, deniedBody := deploymentDo(t, client, http.MethodPost, base+"/api/panel/deployment/wizards/security/complete", csrf, nil)
	if denied.StatusCode != http.StatusForbidden || deniedBody["code"] != "reauth_required" {
		t.Fatalf("complete without elevation = %d %v", denied.StatusCode, deniedBody)
	}

	reauth, reauthBody := deploymentDo(t, client, http.MethodPost, base+"/api/panel/session/reauth", csrf, map[string]string{"password": "admin-pass-123"})
	if reauth.StatusCode != http.StatusOK || deploymentData(t, reauthBody)["elevated"] != true {
		t.Fatalf("reauth = %d %v", reauth.StatusCode, reauthBody)
	}

	steps := []struct {
		method string
		path   string
		body   any
	}{
		{http.MethodPut, "/api/enrollment/mode", map[string]any{"mode": "managed"}},
		{http.MethodPut, "/api/settings/enrollment_rich_approve", map[string]any{"value": "false"}},
		{http.MethodPut, "/api/settings/enrollment_tag_picker", map[string]any{"value": "false"}},
		{http.MethodPut, "/api/settings/client_session_expiry_days", map[string]any{"value": "14"}},
		{http.MethodPut, "/api/settings/client_session_sliding", map[string]any{"value": "false"}},
		{http.MethodPut, "/api/settings/client_session_max_days", map[string]any{"value": "60"}},
		{http.MethodPut, "/api/panel/settings/security", map[string]any{"require_totp_admins": true}},
	}
	for _, step := range steps {
		resp, body := deploymentDo(t, client, step.method, base+step.path, csrf, step.body)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("%s %s = %d %v", step.method, step.path, resp.StatusCode, body)
		}
	}

	// TOTP setup + enable follows the existing account endpoints, like the wizard.
	setupResp, setupBody := deploymentDo(t, client, http.MethodPost, base+"/api/panel/account/totp/setup", csrf, map[string]any{})
	if setupResp.StatusCode != http.StatusOK {
		t.Fatalf("totp setup = %d %v", setupResp.StatusCode, setupBody)
	}
	secret, _ := setupBody["secret"].(string)
	if secret == "" {
		t.Fatalf("totp setup returned no secret: %v", setupBody)
	}
	code, err := auth.ComputeTOTP(secret, time.Now())
	if err != nil {
		t.Fatalf("compute totp: %v", err)
	}
	enableResp, enableBody := deploymentDo(t, client, http.MethodPost, base+"/api/panel/account/totp/enable", csrf, map[string]string{"code": code})
	if enableResp.StatusCode != http.StatusOK {
		t.Fatalf("totp enable = %d %v", enableResp.StatusCode, enableBody)
	}
	recovery, _ := enableBody["recovery_codes"].([]any)
	if len(recovery) == 0 {
		t.Fatalf("totp enable returned no recovery codes: %v", enableBody)
	}

	completeResp, completeBody := deploymentDo(t, client, http.MethodPost, base+"/api/panel/deployment/wizards/security/complete", csrf, map[string]any{})
	if completeResp.StatusCode != http.StatusOK || deploymentData(t, completeBody)["completed"] != true {
		t.Fatalf("complete = %d %v", completeResp.StatusCode, completeBody)
	}

	// Read back every critical setting through the same existing endpoints.
	_, modeBody := deploymentDo(t, client, http.MethodGet, base+"/api/enrollment/mode", "", nil)
	if modeBody["mode"] != "managed" {
		t.Fatalf("enrollment mode = %v", modeBody["mode"])
	}
	for key, want := range map[string]string{
		"enrollment_rich_approve":    "false",
		"enrollment_tag_picker":      "false",
		"client_session_expiry_days": "14",
		"client_session_sliding":     "false",
		"client_session_max_days":    "60",
	} {
		_, settingBody := deploymentDo(t, client, http.MethodGet, base+"/api/settings/"+key, "", nil)
		if settingBody["value"] != want {
			t.Errorf("%s value = %v, want %q", key, settingBody["value"], want)
		}
	}
	_, policyBody := deploymentDo(t, client, http.MethodGet, base+"/api/panel/settings/security", "", nil)
	if policyBody["require_totp_admins"] != true {
		t.Fatalf("security policy = %v", policyBody)
	}
	_, accountBody := deploymentDo(t, client, http.MethodGet, base+"/api/panel/account", "", nil)
	if accountBody["totp_enabled"] != true || accountBody["has_recovery_codes"] != true {
		t.Fatalf("account after totp enable = %v", accountBody)
	}

	// Audit trail: reauth, enrollment, session policy, admin TOTP policy, TOTP enable, completion.
	if events := srv.auditLog.RecentByAction(audit.ActionPanelSessionReauth, 5); len(events) == 0 {
		t.Fatal("session reauth was not audited")
	}
	if events := srv.auditLog.RecentByAction(audit.Action("enrollment_mode_changed"), 5); len(events) == 0 {
		t.Fatal("enrollment mode change was not audited")
	}
	if events := srv.auditLog.RecentByAction(audit.ActionConfigChanged, 20); len(events) == 0 {
		t.Fatal("setting changes were not audited")
	}
	configTargets := map[string]bool{}
	for _, event := range srv.auditLog.RecentByAction(audit.ActionConfigChanged, 20) {
		if key := event.Details["key"]; key != "" {
			configTargets[key] = true
		}
		configTargets[event.Target] = true
	}
	for _, target := range []string{
		"enrollment_rich_approve", "enrollment_tag_picker", "client_session_expiry_days",
		"client_session_sliding", "client_session_max_days", "panel.security",
	} {
		if !configTargets[target] {
			t.Errorf("audit trail missing config_changed for %s", target)
		}
	}
	foundTotpAudit := false
	for _, event := range srv.auditLog.RecentByAction(audit.ActionUserUpdated, 20) {
		if event.Target == "sec-apply-admin" && event.Details["field"] == "totp" && event.Details["state"] == "enabled" {
			foundTotpAudit = true
			break
		}
	}
	if !foundTotpAudit {
		t.Fatal("TOTP enablement was not audited")
	}
	if events := srv.auditLog.RecentByAction(audit.ActionDeploymentWizardCompleted, 5); len(events) == 0 || events[0].Target != "security" {
		t.Fatalf("security wizard completion audit = %+v", events)
	}
	// No audit event may carry the TOTP secret or the one-time code.
	for _, event := range srv.auditLog.Recent(200) {
		for _, value := range event.Details {
			if strings.Contains(value, secret) || strings.Contains(value, code) {
				t.Fatalf("audit event leaked TOTP material: %+v", event)
			}
		}
	}

	// Invalid values are still rejected by the existing settings validation.
	bad, _ := deploymentDo(t, client, http.MethodPut, base+"/api/settings/client_session_expiry_days", csrf, map[string]any{"value": "0"})
	if bad.StatusCode != http.StatusBadRequest {
		t.Fatalf("invalid session expiry status = %d, want 400", bad.StatusCode)
	}
	badBool, _ := deploymentDo(t, client, http.MethodPut, base+"/api/settings/enrollment_rich_approve", csrf, map[string]any{"value": "maybe"})
	if badBool.StatusCode != http.StatusBadRequest {
		t.Fatalf("invalid rich approve bool status = %d, want 400", badBool.StatusCode)
	}
	if admin == nil || admin.Username != "sec-apply-admin" {
		t.Fatal("admin fixture missing")
	}
}
