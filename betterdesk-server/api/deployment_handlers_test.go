package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/unitronix/betterdesk-server/audit"
	"github.com/unitronix/betterdesk-server/auth"
	"github.com/unitronix/betterdesk-server/config"
	"github.com/unitronix/betterdesk-server/db"
	"github.com/unitronix/betterdesk-server/peer"
	"github.com/unitronix/betterdesk-server/ratelimit"
)

func deploymentTestServer(t *testing.T, port int) (*Server, db.Database, string) {
	t.Helper()
	cfg := config.DefaultConfig()
	cfg.ConsoleUI = "go"
	cfg.APIPort = port
	database := testSetupDB(t)
	t.Cleanup(func() { _ = database.Close() })
	srv := New(cfg, database, peer.NewMap(), nil, "1.0.0-test")
	srv.SetLoginLimiter(ratelimit.NewIPLimiter(100000, time.Minute, 5*time.Minute))
	srv.SetAuditLogger(audit.NewLogger(""))
	if err := srv.Start(t.Context()); err != nil {
		t.Fatalf("start: %v", err)
	}
	t.Cleanup(func() { srv.Stop() })
	time.Sleep(120 * time.Millisecond)
	return srv, database, fmt.Sprintf("http://127.0.0.1:%d", port)
}

func deploymentDo(t *testing.T, client *http.Client, method, target, csrf string, body any) (*http.Response, map[string]any) {
	t.Helper()
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, target, reader)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if csrf != "" {
		req.Header.Set("X-CSRF-Token", csrf)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, target, err)
	}
	raw, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	var decoded map[string]any
	if len(bytes.TrimSpace(raw)) > 0 {
		if err := json.Unmarshal(raw, &decoded); err != nil {
			t.Fatalf("decode %s %s: %v (body %s)", method, target, err, raw)
		}
	}
	return resp, decoded
}

func deploymentLogin(t *testing.T, base, username, password string) (*http.Client, string) {
	t.Helper()
	client := newJarClient(t)
	resp, body := deploymentDo(t, client, http.MethodPost, base+"/api/panel/session", "", map[string]string{
		"username": username, "password": password,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("login status = %d body=%v", resp.StatusCode, body)
	}
	csrf, _ := body["csrf"].(string)
	if csrf == "" {
		t.Fatalf("login response has no csrf: %v", body)
	}
	return client, csrf
}

func deploymentData(t *testing.T, body map[string]any) map[string]any {
	t.Helper()
	data, ok := body["data"].(map[string]any)
	if !ok {
		t.Fatalf("response has no data object: %v", body)
	}
	return data
}

func deploymentWizardState(t *testing.T, data map[string]any, id string) map[string]any {
	t.Helper()
	wizards, ok := data["wizards"].([]any)
	if !ok {
		t.Fatalf("state has no wizards array: %v", data)
	}
	for _, entry := range wizards {
		wizard, _ := entry.(map[string]any)
		if wizard["id"] == id {
			return wizard
		}
	}
	t.Fatalf("wizard %q missing from state", id)
	return nil
}

func TestDeploymentStateRegistryAndPermissions(t *testing.T) {
	_, database, base := deploymentTestServer(t, 19971)
	createConsoleUser(t, database, "dep-admin", "admin-pass-123", "")

	// Unauthenticated is rejected by the global auth middleware.
	anon, _ := deploymentDo(t, newJarClient(t), http.MethodGet, base+"/api/panel/deployment/state", "", nil)
	if anon.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated state status = %d, want 401", anon.StatusCode)
	}

	// The hub state requires server.config; an operator account lacks it.
	createIdentityUser(t, &Server{db: database}, "dep-operator-low", "operator-pass-123", auth.RoleOperator)
	lowClient, _ := deploymentLogin(t, base, "dep-operator-low", "operator-pass-123")
	denied, _ := deploymentDo(t, lowClient, http.MethodGet, base+"/api/panel/deployment/state", "", nil)
	if denied.StatusCode != http.StatusForbidden {
		t.Fatalf("operator state status = %d, want 403", denied.StatusCode)
	}

	adminClient, _ := deploymentLogin(t, base, "dep-admin", "admin-pass-123")
	resp, body := deploymentDo(t, adminClient, http.MethodGet, base+"/api/panel/deployment/state", "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("admin state status = %d body=%v", resp.StatusCode, body)
	}
	data := deploymentData(t, body)
	wizards, _ := data["wizards"].([]any)
	if len(wizards) != 5 {
		t.Fatalf("wizard count = %d, want 5", len(wizards))
	}
	wantOrder := []string{"first-start", "security", "email", "updates-backup", "managed-instance"}
	for i, id := range wantOrder {
		entry, _ := wizards[i].(map[string]any)
		if entry["id"] != id {
			t.Fatalf("wizard[%d] = %v, want %s", i, entry["id"], id)
		}
	}
	for _, id := range wantOrder {
		wizard := deploymentWizardState(t, data, id)
		for _, key := range []string{"title_key", "description_key", "icon", "page_link", "version"} {
			if value, _ := wizard[key].(string); value == "" {
				t.Errorf("%s: %s is empty", id, key)
			}
		}
		if wizard["status"] != "not_started" || wizard["completed"] != false {
			t.Errorf("%s: unexpected initial state %v", id, wizard)
		}
		// Detection: email/security/updates-backup have nothing configured yet;
		// managed-instance has no solid signal (defaults to configured) and
		// first-start counts as configured once the instance has more than one
		// account (this test created an operator before logging in as admin).
		wantConfigured := id == "first-start" || id == "managed-instance"
		if wizard["configured"] != wantConfigured {
			t.Errorf("%s: configured = %v, want %v", id, wizard["configured"], wantConfigured)
		}
		if _, ok := wizard["draft"]; !ok {
			t.Errorf("%s: draft field missing", id)
		}
		if fields, _ := wizard["draft_fields"].([]any); len(fields) == 0 {
			t.Errorf("%s: draft_fields missing", id)
		}
	}
	if first := deploymentWizardState(t, data, "first-start"); first["critical"] != false {
		t.Errorf("first-start should not be critical: %v", first)
	}
	if security := deploymentWizardState(t, data, "security"); security["critical"] != true {
		t.Errorf("security should be critical: %v", security)
	}
	if managed := deploymentWizardState(t, data, "managed-instance"); managed["critical"] != true {
		t.Errorf("managed-instance should be critical: %v", managed)
	}
	emailWizard := deploymentWizardState(t, data, "email")
	foundSecretField := false
	fields, _ := emailWizard["draft_fields"].([]any)
	for _, raw := range fields {
		field, _ := raw.(map[string]any)
		if field["key"] == "smtp_password" {
			foundSecretField = true
			if field["secret"] != true {
				t.Errorf("smtp_password field must be marked secret: %v", field)
			}
		}
	}
	if !foundSecretField {
		t.Fatal("email registry is missing the smtp_password secret field")
	}
	hidden, _ := data["hidden_pages"].([]any)
	if len(hidden) != 0 {
		t.Errorf("hidden_pages = %v, want empty", hidden)
	}
	notices, _ := data["notices"].([]any)
	if len(notices) != 1 {
		t.Fatalf("notices = %v, want one known notice", notices)
	}
	notice, _ := notices[0].(map[string]any)
	if notice["key"] != "deployment_center_v1" || notice["acknowledged"] != false {
		t.Errorf("notice = %v", notice)
	}

	// The API key (role admin) also passes the permission gate.
	req, _ := http.NewRequest(http.MethodGet, base+"/api/panel/deployment/state", nil)
	req.Header.Set("X-API-Key", testAPIKey)
	keyResp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	keyResp.Body.Close()
	if keyResp.StatusCode != http.StatusOK {
		t.Fatalf("API key state status = %d, want 200", keyResp.StatusCode)
	}
}

func TestDeploymentDraftFilteringAndSecrets(t *testing.T) {
	_, database, base := deploymentTestServer(t, 19972)
	user := createConsoleUser(t, database, "dep-draft-admin", "admin-pass-123", "")
	client, csrf := deploymentLogin(t, base, "dep-draft-admin", "admin-pass-123")

	// Unknown wizard id is rejected.
	resp, _ := deploymentDo(t, client, http.MethodPut, base+"/api/panel/deployment/wizards/nope/draft", csrf, map[string]any{
		"data": map[string]any{"smtp_host": "smtp.example.test"},
	})
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("unknown wizard draft status = %d, want 404", resp.StatusCode)
	}

	// Cookie mutations require the CSRF header.
	noCSRF, _ := deploymentDo(t, client, http.MethodPut, base+"/api/panel/deployment/wizards/email/draft", "", map[string]any{
		"data": map[string]any{"smtp_host": "smtp.example.test"},
	})
	if noCSRF.StatusCode != http.StatusForbidden {
		t.Fatalf("missing CSRF status = %d, want 403", noCSRF.StatusCode)
	}

	const secretValue = "super-secret-smtp-password"
	resp, body := deploymentDo(t, client, http.MethodPut, base+"/api/panel/deployment/wizards/email/draft", csrf, map[string]any{
		"data": map[string]any{
			"smtp_host":           "smtp.example.test",
			"smtp_port":           587,
			"smtp_enabled":        true,
			"smtp_password":       secretValue,
			"backup_smb_password": "different-secret",
			"unknown_field":       "dropped",
		},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("save draft status = %d body=%v", resp.StatusCode, body)
	}
	if strings.Contains(fmt.Sprint(body), secretValue) {
		t.Fatalf("secret leaked in response: %v", body)
	}
	data := deploymentData(t, body)
	draft, _ := data["draft"].(map[string]any)
	if draft["smtp_host"] != "smtp.example.test" || draft["smtp_port"] != float64(587) || draft["smtp_enabled"] != true {
		t.Fatalf("filtered draft = %v", draft)
	}
	if _, leaked := draft["smtp_password"]; leaked {
		t.Fatalf("secret field stored in draft: %v", draft)
	}
	omitted, _ := data["omitted_secrets"].([]any)
	if len(omitted) != 1 || omitted[0] != "smtp_password" {
		t.Fatalf("omitted_secrets = %v", omitted)
	}
	dropped, _ := data["dropped_fields"].([]any)
	if len(dropped) != 2 {
		t.Fatalf("dropped_fields = %v", dropped)
	}

	// The stored payload must not contain secrets or unknown keys.
	store, ok := database.(db.DeploymentStore)
	if !ok {
		t.Fatal("database does not implement DeploymentStore")
	}
	stored, err := store.GetDeploymentWizardDraft(user.ID, "email")
	if err != nil || stored == nil {
		t.Fatalf("stored draft = %+v, %v", stored, err)
	}
	if strings.Contains(stored.Payload, secretValue) || strings.Contains(stored.Payload, "different-secret") ||
		strings.Contains(stored.Payload, "smtp_password") || strings.Contains(stored.Payload, "unknown_field") {
		t.Fatalf("stored draft payload leaked a secret or unknown key: %s", stored.Payload)
	}

	stateResp, stateBody := deploymentDo(t, client, http.MethodGet, base+"/api/panel/deployment/state", "", nil)
	if stateResp.StatusCode != http.StatusOK {
		t.Fatalf("state status = %d", stateResp.StatusCode)
	}
	stateData := deploymentData(t, stateBody)
	emailState := deploymentWizardState(t, stateData, "email")
	if emailState["status"] != "draft" {
		t.Fatalf("email status = %v, want draft", emailState["status"])
	}
	stateDraft, _ := emailState["draft"].(map[string]any)
	if _, leaked := stateDraft["smtp_password"]; leaked {
		t.Fatalf("state exposed secret field: %v", stateDraft)
	}

	// Schema type, range and enum violations are rejected.
	for name, value := range map[string]any{
		"string for int": "seven",
		"below min":      0,
		"above max":      999,
		"float":          1.5,
	} {
		bad, _ := deploymentDo(t, client, http.MethodPut, base+"/api/panel/deployment/wizards/security/draft", csrf, map[string]any{
			"data": map[string]any{"client_session_expiry_days": value},
		})
		if bad.StatusCode != http.StatusBadRequest {
			t.Errorf("%s: status = %d, want 400", name, bad.StatusCode)
		}
	}
	badEnum, _ := deploymentDo(t, client, http.MethodPut, base+"/api/panel/deployment/wizards/security/draft", csrf, map[string]any{
		"data": map[string]any{"enrollment_mode": "anything"},
	})
	if badEnum.StatusCode != http.StatusBadRequest {
		t.Fatalf("bad enum status = %d, want 400", badEnum.StatusCode)
	}

	// A password field in another wizard is never stored either.
	firstStart, firstBody := deploymentDo(t, client, http.MethodPut, base+"/api/panel/deployment/wizards/first-start/draft", csrf, map[string]any{
		"data": map[string]any{
			"enrollment_mode": "managed",
			"admin_password":  "another-secret-password",
		},
	})
	if firstStart.StatusCode != http.StatusOK {
		t.Fatalf("first-start draft status = %d body=%v", firstStart.StatusCode, firstBody)
	}
	if strings.Contains(fmt.Sprint(firstBody), "another-secret-password") {
		t.Fatalf("admin_password leaked in response: %v", firstBody)
	}
	firstStored, err := store.GetDeploymentWizardDraft(user.ID, "first-start")
	if err != nil || firstStored == nil {
		t.Fatalf("first-start stored draft = %+v, %v", firstStored, err)
	}
	if strings.Contains(firstStored.Payload, "another-secret-password") || strings.Contains(firstStored.Payload, "admin_password") {
		t.Fatalf("first-start draft leaked password: %s", firstStored.Payload)
	}

	// Size caps: over-long field and oversized request body.
	tooLong, _ := deploymentDo(t, client, http.MethodPut, base+"/api/panel/deployment/wizards/first-start/draft", csrf, map[string]any{
		"data": map[string]any{"public_server_id": strings.Repeat("a", 300)},
	})
	if tooLong.StatusCode != http.StatusBadRequest {
		t.Fatalf("over-long field status = %d, want 400", tooLong.StatusCode)
	}
	oversized, _ := deploymentDo(t, client, http.MethodPut, base+"/api/panel/deployment/wizards/first-start/draft", csrf, map[string]any{
		"data": map[string]any{"public_api_url": strings.Repeat("b", maxDeploymentDraftRequestBytes+10)},
	})
	if oversized.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized body status = %d, want 413", oversized.StatusCode)
	}

	// Deleting the draft is idempotent and clears the state.
	delResp, _ := deploymentDo(t, client, http.MethodDelete, base+"/api/panel/deployment/wizards/email/draft", csrf, nil)
	if delResp.StatusCode != http.StatusOK {
		t.Fatalf("delete draft status = %d, want 200", delResp.StatusCode)
	}
	delAgain, _ := deploymentDo(t, client, http.MethodDelete, base+"/api/panel/deployment/wizards/email/draft", csrf, nil)
	if delAgain.StatusCode != http.StatusOK {
		t.Fatalf("repeat delete draft status = %d, want 200", delAgain.StatusCode)
	}
	_, stateBody = deploymentDo(t, client, http.MethodGet, base+"/api/panel/deployment/state", "", nil)
	emailState = deploymentWizardState(t, deploymentData(t, stateBody), "email")
	if emailState["status"] != "not_started" || emailState["draft"] != nil {
		t.Fatalf("email state after delete = %v", emailState)
	}
}

func TestDeploymentWizardCompletionAndElevation(t *testing.T) {
	srv, database, base := deploymentTestServer(t, 19973)
	admin := createConsoleUser(t, database, "dep-complete-admin", "admin-pass-123", "")
	client, csrf := deploymentLogin(t, base, "dep-complete-admin", "admin-pass-123")

	unknown, _ := deploymentDo(t, client, http.MethodPost, base+"/api/panel/deployment/wizards/nope/complete", csrf, nil)
	if unknown.StatusCode != http.StatusNotFound {
		t.Fatalf("unknown complete status = %d, want 404", unknown.StatusCode)
	}

	// First-start is not critical and completes without elevation.
	first, firstBody := deploymentDo(t, client, http.MethodPost, base+"/api/panel/deployment/wizards/first-start/complete", csrf, nil)
	if first.StatusCode != http.StatusOK {
		t.Fatalf("first-start complete status = %d body=%v", first.StatusCode, firstBody)
	}
	firstData := deploymentData(t, firstBody)
	if firstData["completed"] != true || firstData["completed_by"] != "dep-complete-admin" {
		t.Fatalf("first-start completion = %v", firstData)
	}

	// Critical wizards require elevation from reauth.
	denied, deniedBody := deploymentDo(t, client, http.MethodPost, base+"/api/panel/deployment/wizards/security/complete", csrf, nil)
	if denied.StatusCode != http.StatusForbidden || deniedBody["code"] != "reauth_required" || deniedBody["reauth_required"] != true {
		t.Fatalf("security complete without elevation = %d %v", denied.StatusCode, deniedBody)
	}

	// Re-auth is a cookie mutation and requires the CSRF header.
	reauthNoCSRF, _ := deploymentDo(t, client, http.MethodPost, base+"/api/panel/session/reauth", "", map[string]string{"password": "admin-pass-123"})
	if reauthNoCSRF.StatusCode != http.StatusForbidden {
		t.Fatalf("reauth without CSRF status = %d, want 403", reauthNoCSRF.StatusCode)
	}

	// Wrong password is rejected and audit-logged.
	wrong, _ := deploymentDo(t, client, http.MethodPost, base+"/api/panel/session/reauth", csrf, map[string]string{"password": "wrong-password"})
	if wrong.StatusCode != http.StatusForbidden {
		t.Fatalf("wrong password reauth status = %d, want 403", wrong.StatusCode)
	}
	if failed := srv.auditLog.RecentByAction(audit.ActionPanelSessionReauthFailed, 5); len(failed) == 0 {
		t.Fatal("failed reauth was not audited")
	}

	// Re-auth with the current password elevates the session for ~5 minutes.
	reauth, reauthBody := deploymentDo(t, client, http.MethodPost, base+"/api/panel/session/reauth", csrf, map[string]string{"password": "admin-pass-123"})
	if reauth.StatusCode != http.StatusOK {
		t.Fatalf("reauth status = %d body=%v", reauth.StatusCode, reauthBody)
	}
	reauthData := deploymentData(t, reauthBody)
	if reauthData["elevated"] != true || reauthData["ttl_seconds"] != float64(300) {
		t.Fatalf("reauth payload = %v", reauthData)
	}
	untilRaw, _ := reauthData["elevated_until"].(string)
	until, err := time.Parse(time.RFC3339, untilRaw)
	if err != nil {
		t.Fatalf("elevated_until %q: %v", untilRaw, err)
	}
	if delta := time.Until(until); delta < 4*time.Minute || delta > 6*time.Minute {
		t.Fatalf("elevated_until delta = %v, want ~5m", delta)
	}
	if events := srv.auditLog.RecentByAction(audit.ActionPanelSessionReauth, 5); len(events) == 0 || events[0].Details["method"] != "password" {
		t.Fatalf("reauth audit events = %+v", events)
	}

	// Session row carries the elevation deadline.
	sessionID := ""
	sessionURL, err := url.Parse(base)
	if err != nil {
		t.Fatal(err)
	}
	for _, cookie := range client.Jar.Cookies(sessionURL) {
		if cookie.Name == browserSessionCookie {
			sessionID = cookie.Value
		}
	}
	if sessionID == "" {
		t.Fatal("no browser session cookie")
	}
	sessionStore := database.(db.PanelSessionStore)
	session, err := sessionStore.GetPanelSession(sessionID)
	if err != nil || session == nil || session.ElevatedUntil.IsZero() {
		t.Fatalf("stored session elevation missing: %+v, %v", session, err)
	}

	// Save a draft and confirm completion clears it for the caller.
	save, _ := deploymentDo(t, client, http.MethodPut, base+"/api/panel/deployment/wizards/security/draft", csrf, map[string]any{
		"data": map[string]any{"enrollment_mode": "managed"},
	})
	if save.StatusCode != http.StatusOK {
		t.Fatalf("security draft save status = %d", save.StatusCode)
	}
	complete, completeBody := deploymentDo(t, client, http.MethodPost, base+"/api/panel/deployment/wizards/security/complete", csrf, nil)
	if complete.StatusCode != http.StatusOK {
		t.Fatalf("security complete after reauth status = %d body=%v", complete.StatusCode, completeBody)
	}
	store := database.(db.DeploymentStore)
	if draft, err := store.GetDeploymentWizardDraft(admin.ID, "security"); err != nil || draft != nil {
		t.Fatalf("draft not cleared by completion: %+v, %v", draft, err)
	}

	// Expired elevation is rejected again.
	if err := sessionStore.SetPanelSessionElevation(sessionID, time.Now().Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	expired, expiredBody := deploymentDo(t, client, http.MethodPost, base+"/api/panel/deployment/wizards/email/complete", csrf, nil)
	if expired.StatusCode != http.StatusForbidden || expiredBody["code"] != "reauth_required" {
		t.Fatalf("expired elevation status = %d body=%v", expired.StatusCode, expiredBody)
	}
	again, _ := deploymentDo(t, client, http.MethodPost, base+"/api/panel/session/reauth", csrf, map[string]string{"password": "admin-pass-123"})
	if again.StatusCode != http.StatusOK {
		t.Fatalf("second reauth status = %d", again.StatusCode)
	}
	emailComplete, _ := deploymentDo(t, client, http.MethodPost, base+"/api/panel/deployment/wizards/email/complete", csrf, nil)
	if emailComplete.StatusCode != http.StatusOK {
		t.Fatalf("email complete after second reauth status = %d", emailComplete.StatusCode)
	}

	// Completion is per instance: another account sees it without a draft.
	createConsoleUser(t, database, "dep-complete-other", "other-pass-123", "")
	otherClient, otherCSRF := deploymentLogin(t, base, "dep-complete-other", "other-pass-123")
	_, otherState := deploymentDo(t, otherClient, http.MethodGet, base+"/api/panel/deployment/state", "", nil)
	otherData := deploymentData(t, otherState)
	securityState := deploymentWizardState(t, otherData, "security")
	if securityState["completed"] != true || securityState["status"] != "completed" || securityState["completed_by"] != "dep-complete-admin" {
		t.Fatalf("other account completion view = %v", securityState)
	}
	if securityState["draft"] != nil {
		t.Fatalf("other account must not see the first account's draft: %v", securityState["draft"])
	}

	// Drafts are per account.
	firstSave, _ := deploymentDo(t, client, http.MethodPut, base+"/api/panel/deployment/wizards/updates-backup/draft", csrf, map[string]any{
		"data": map[string]any{"update_channel": "stable"},
	})
	if firstSave.StatusCode != http.StatusOK {
		t.Fatalf("first account draft status = %d", firstSave.StatusCode)
	}
	_, otherState = deploymentDo(t, otherClient, http.MethodGet, base+"/api/panel/deployment/state", "", nil)
	if draft := deploymentWizardState(t, deploymentData(t, otherState), "updates-backup")["draft"]; draft != nil {
		t.Fatalf("other account sees first account's draft: %v", draft)
	}
	otherSave, _ := deploymentDo(t, otherClient, http.MethodPut, base+"/api/panel/deployment/wizards/updates-backup/draft", otherCSRF, map[string]any{
		"data": map[string]any{"update_channel": "development"},
	})
	if otherSave.StatusCode != http.StatusOK {
		t.Fatalf("other account draft status = %d", otherSave.StatusCode)
	}
	firstDraft, err := store.GetDeploymentWizardDraft(admin.ID, "updates-backup")
	if err != nil || firstDraft == nil || !strings.Contains(firstDraft.Payload, "stable") {
		t.Fatalf("first account draft overwritten: %+v, %v", firstDraft, err)
	}

	events := srv.auditLog.RecentByAction(audit.ActionDeploymentWizardCompleted, 20)
	if len(events) < 3 {
		t.Fatalf("expected 3 completion audit events, got %d", len(events))
	}
	for _, event := range events {
		if _, leaked := event.Details["password"]; leaked {
			t.Fatalf("audit event leaked a password: %+v", event)
		}
	}
}

func TestPanelSessionReauthTOTPAndRateLimit(t *testing.T) {
	srv, database, base := deploymentTestServer(t, 19974)
	secret := auth.GenerateTOTPSecret()
	createConsoleUser(t, database, "dep-totp", "totp-pass-123", secret)
	createConsoleUser(t, database, "dep-pass-only", "pass-only-123", "")

	// API key callers have no browser session to elevate.
	req, _ := http.NewRequest(http.MethodPost, base+"/api/panel/session/reauth", strings.NewReader(`{"password":"x"}`))
	req.Header.Set("X-API-Key", testAPIKey)
	req.Header.Set("Content-Type", "application/json")
	keyResp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	keyResp.Body.Close()
	if keyResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("API key reauth status = %d, want 400 session_required", keyResp.StatusCode)
	}

	client := newJarClient(t)
	login, loginBody := deploymentDo(t, client, http.MethodPost, base+"/api/panel/session", "", map[string]string{
		"username": "dep-totp", "password": "totp-pass-123",
	})
	if login.StatusCode != http.StatusOK || loginBody["requires_2fa"] != true {
		t.Fatalf("TOTP login step 1 = %d %v", login.StatusCode, loginBody)
	}
	pending, _ := loginBody["pending_token"].(string)
	code, err := auth.ComputeTOTP(secret, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	otp, otpBody := deploymentDo(t, client, http.MethodPost, base+"/api/panel/session/totp", "", map[string]string{
		"pending_token": pending, "code": code,
	})
	if otp.StatusCode != http.StatusOK {
		t.Fatalf("TOTP login step 2 = %d %v", otp.StatusCode, otpBody)
	}
	csrf, _ := otpBody["csrf"].(string)
	if csrf == "" {
		t.Fatal("missing csrf after TOTP login")
	}

	wrongCode := "000000"
	if code == wrongCode {
		wrongCode = "111111"
	}
	bad, badBody := deploymentDo(t, client, http.MethodPost, base+"/api/panel/session/reauth", csrf, map[string]string{"code": wrongCode})
	if bad.StatusCode != http.StatusForbidden {
		t.Fatalf("wrong TOTP status = %d body=%v", bad.StatusCode, badBody)
	}
	good, goodBody := deploymentDo(t, client, http.MethodPost, base+"/api/panel/session/reauth", csrf, map[string]string{"code": code})
	if good.StatusCode != http.StatusOK {
		t.Fatalf("TOTP reauth status = %d body=%v", good.StatusCode, goodBody)
	}
	if deploymentData(t, goodBody)["elevated"] != true {
		t.Fatalf("TOTP reauth payload = %v", goodBody)
	}
	events := srv.auditLog.RecentByAction(audit.ActionPanelSessionReauth, 5)
	if len(events) == 0 || events[0].Details["method"] != "totp" {
		t.Fatalf("TOTP reauth audit = %+v", events)
	}

	// Wrong password/TOTP attempts share the login rate limiter.
	passClient, passCSRF := deploymentLogin(t, base, "dep-pass-only", "pass-only-123")
	srv.SetLoginLimiter(ratelimit.NewIPLimiter(2, time.Minute, time.Minute))
	for i := 0; i < 2; i++ {
		resp, _ := deploymentDo(t, passClient, http.MethodPost, base+"/api/panel/session/reauth", passCSRF, map[string]string{"password": "bad"})
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("attempt %d status = %d, want 403", i, resp.StatusCode)
		}
	}
	limited, _ := deploymentDo(t, passClient, http.MethodPost, base+"/api/panel/session/reauth", passCSRF, map[string]string{"password": "bad"})
	if limited.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("rate limited reauth status = %d, want 429", limited.StatusCode)
	}
}

func TestPanelNavPrefsAndNotices(t *testing.T) {
	srv, database, base := deploymentTestServer(t, 19975)
	createConsoleUser(t, database, "dep-prefs-admin", "admin-pass-123", "")
	createConsoleUser(t, database, "dep-prefs-other", "other-pass-123", "")
	createIdentityUser(t, &Server{db: database}, "dep-prefs-operator", "operator-pass-123", auth.RoleOperator)

	client, csrf := deploymentLogin(t, base, "dep-prefs-admin", "admin-pass-123")
	otherClient, _ := deploymentLogin(t, base, "dep-prefs-other", "other-pass-123")

	// CSRF is required for cookie mutations.
	noCSRF, _ := deploymentDo(t, client, http.MethodPut, base+"/api/panel/nav/prefs", "", map[string]any{
		"hidden_pages": []string{"/devices"},
	})
	if noCSRF.StatusCode != http.StatusForbidden {
		t.Fatalf("nav prefs without CSRF status = %d, want 403", noCSRF.StatusCode)
	}
	missing, _ := deploymentDo(t, client, http.MethodPut, base+"/api/panel/nav/prefs", csrf, map[string]any{})
	if missing.StatusCode != http.StatusBadRequest {
		t.Fatalf("nav prefs without hidden_pages status = %d, want 400", missing.StatusCode)
	}
	unknown, _ := deploymentDo(t, client, http.MethodPut, base+"/api/panel/nav/prefs", csrf, map[string]any{
		"hidden_pages": []string{"/not-a-page"},
	})
	if unknown.StatusCode != http.StatusBadRequest {
		t.Fatalf("unknown hidden page status = %d, want 400", unknown.StatusCode)
	}
	put, putBody := deploymentDo(t, client, http.MethodPut, base+"/api/panel/nav/prefs", csrf, map[string]any{
		"hidden_pages": []string{"/settings", "/devices", "/devices"},
	})
	if put.StatusCode != http.StatusOK {
		t.Fatalf("nav prefs put status = %d body=%v", put.StatusCode, putBody)
	}
	hidden, _ := deploymentData(t, putBody)["hidden_pages"].([]any)
	if len(hidden) != 2 || hidden[0] != "/devices" || hidden[1] != "/settings" {
		t.Fatalf("hidden_pages = %v", hidden)
	}
	_, stateBody := deploymentDo(t, client, http.MethodGet, base+"/api/panel/deployment/state", "", nil)
	stateHidden, _ := deploymentData(t, stateBody)["hidden_pages"].([]any)
	if len(stateHidden) != 2 {
		t.Fatalf("state hidden_pages = %v", stateHidden)
	}
	_, otherState := deploymentDo(t, otherClient, http.MethodGet, base+"/api/panel/deployment/state", "", nil)
	if otherHidden, _ := deploymentData(t, otherState)["hidden_pages"].([]any); len(otherHidden) != 0 {
		t.Fatalf("other account hidden_pages = %v", otherHidden)
	}
	clear, _ := deploymentDo(t, client, http.MethodPut, base+"/api/panel/nav/prefs", csrf, map[string]any{"hidden_pages": []string{}})
	if clear.StatusCode != http.StatusOK {
		t.Fatalf("clear nav prefs status = %d", clear.StatusCode)
	}

	// Nav prefs and notices are available to any signed-in console account,
	// not only roles with server.config.
	operatorClient, operatorCSRF := deploymentLogin(t, base, "dep-prefs-operator", "operator-pass-123")
	opPut, _ := deploymentDo(t, operatorClient, http.MethodPut, base+"/api/panel/nav/prefs", operatorCSRF, map[string]any{
		"hidden_pages": []string{"/chat"},
	})
	if opPut.StatusCode != http.StatusOK {
		t.Fatalf("operator nav prefs status = %d, want 200", opPut.StatusCode)
	}

	// Notices.
	unknownNotice, _ := deploymentDo(t, client, http.MethodPost, base+"/api/panel/notices/nope/ack", csrf, nil)
	if unknownNotice.StatusCode != http.StatusNotFound {
		t.Fatalf("unknown notice status = %d, want 404", unknownNotice.StatusCode)
	}
	noticeNoCSRF, _ := deploymentDo(t, client, http.MethodPost, base+"/api/panel/notices/deployment_center_v1/ack", "", nil)
	if noticeNoCSRF.StatusCode != http.StatusForbidden {
		t.Fatalf("notice ack without CSRF status = %d, want 403", noticeNoCSRF.StatusCode)
	}
	ack, ackBody := deploymentDo(t, client, http.MethodPost, base+"/api/panel/notices/deployment_center_v1/ack", csrf, nil)
	if ack.StatusCode != http.StatusOK || deploymentData(t, ackBody)["acknowledged"] != true {
		t.Fatalf("notice ack = %d %v", ack.StatusCode, ackBody)
	}
	ackAgain, _ := deploymentDo(t, client, http.MethodPost, base+"/api/panel/notices/deployment_center_v1/ack", csrf, nil)
	if ackAgain.StatusCode != http.StatusOK {
		t.Fatalf("repeat notice ack status = %d", ackAgain.StatusCode)
	}
	_, stateBody = deploymentDo(t, client, http.MethodGet, base+"/api/panel/deployment/state", "", nil)
	notices, _ := deploymentData(t, stateBody)["notices"].([]any)
	if len(notices) != 1 {
		t.Fatalf("notices = %v", notices)
	}
	notice, _ := notices[0].(map[string]any)
	if notice["acknowledged"] != true {
		t.Fatalf("notice not acknowledged: %v", notice)
	}
	_, otherState = deploymentDo(t, otherClient, http.MethodGet, base+"/api/panel/deployment/state", "", nil)
	otherNotices, _ := deploymentData(t, otherState)["notices"].([]any)
	otherNotice, _ := otherNotices[0].(map[string]any)
	if otherNotice["acknowledged"] != false {
		t.Fatalf("other account notice ack leaked: %v", otherNotice)
	}

	if events := srv.auditLog.RecentByAction(audit.ActionPanelNavPrefsChanged, 10); len(events) == 0 {
		t.Fatal("nav pref change was not audited")
	}
	if events := srv.auditLog.RecentByAction(audit.ActionPanelNoticeAcknowledged, 10); len(events) == 0 {
		t.Fatal("notice acknowledgement was not audited")
	}
}
