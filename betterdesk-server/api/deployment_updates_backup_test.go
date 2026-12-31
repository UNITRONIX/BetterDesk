package api

// P8 — Updates & backup wizard contract tests.
//
// The wizard reuses existing endpoints only: the settings registry keys for the
// update channel, backup schedule, retention and pre-update backup, the updater
// status/check endpoints and the existing backup create/list endpoints. Docker
// image deployments lock the update channel server-side and in the client,
// critical completion requires session elevation, and every applied change is
// audited without secrets.

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/unitronix/betterdesk-server/audit"
	"github.com/unitronix/betterdesk-server/db"
)

func TestDeploymentUpdatesBackupWizardUsesExistingEndpoints(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "web", "assets", "js", "updates_backup.js"))
	if err != nil {
		t.Fatalf("read updates_backup.js: %v", err)
	}
	source := string(raw)
	literalRe := regexp.MustCompile(`/api/[A-Za-z0-9_./-]+`)
	found := map[string]bool{}
	for _, literal := range literalRe.FindAllString(source, -1) {
		found[literal] = true
	}
	expected := map[string][]string{
		"/api/panel/deployment/state":                           {"GET"},
		"/api/panel/deployment/wizards/updates-backup/draft":    {"PUT", "DELETE"},
		"/api/panel/deployment/wizards/updates-backup/complete": {"POST"},
		"/api/panel/session/reauth":                             {"POST"},
		"/api/system/updater/status":                            {"GET"},
		"/api/settings/update_channel":                          {"GET", "PUT"},
		"/api/settings/backup_schedule_enabled":                 {"GET", "PUT"},
		"/api/settings/backup_schedule_cron":                    {"GET", "PUT"},
		"/api/settings/backup_retention_days":                   {"GET", "PUT"},
		"/api/settings/backup_before_update":                    {"GET", "PUT"},
		"/api/system/backup/create":                             {"POST"},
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
		t.Fatalf("updates_backup.js endpoint literals drifted\nfound:    %v\nexpected: %v", foundList, expectedList)
	}
	// Node-only grouped endpoints must never be called by the Go wizard.
	for _, forbidden := range []string{
		"/api/settings/updates/channel", "/api/settings/backup/schedule",
		"/api/settings/backup/retention", "/api/settings/updates/backup-before",
	} {
		if strings.Contains(source, forbidden) {
			t.Errorf("updates_backup.js must not call Node-only endpoint %s", forbidden)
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

func TestDeploymentUpdatesBackupDraftAndDefaults(t *testing.T) {
	_, database, base := deploymentTestServer(t, 20011)
	user := createConsoleUser(t, database, "updates-draft-admin", "admin-pass-123", "")
	client, csrf := deploymentLogin(t, base, "updates-draft-admin", "admin-pass-123")

	resp, body := deploymentDo(t, client, http.MethodGet, base+"/api/panel/deployment/state", "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("state status = %d body=%v", resp.StatusCode, body)
	}
	wizard := deploymentWizardState(t, deploymentData(t, body), "updates-backup")
	fields, _ := wizard["draft_fields"].([]any)
	found := map[string]map[string]any{}
	for _, raw := range fields {
		field, _ := raw.(map[string]any)
		key, _ := field["key"].(string)
		found[key] = field
	}
	for _, key := range []string{
		"update_channel", "backup_schedule_enabled", "backup_schedule_cron",
		"backup_retention_days", "backup_before_update",
	} {
		if _, ok := found[key]; !ok {
			t.Errorf("updates-backup draft schema missing %s", key)
		}
	}
	if found["backup_smb_password"] == nil || found["backup_smb_password"]["secret"] != true {
		t.Fatalf("backup_smb_password must stay a secret draft field: %v", found["backup_smb_password"])
	}

	// Defaults come from the settings registry.
	for key, want := range map[string]string{
		"backup_schedule_enabled": "false",
		"backup_schedule_cron":    "0 2 * * *",
		"backup_retention_days":   "14",
		"backup_before_update":    "true",
	} {
		settingResp, settingBody := deploymentDo(t, client, http.MethodGet, base+"/api/settings/"+key, "", nil)
		if settingResp.StatusCode != http.StatusOK || settingBody["default"] != want {
			t.Fatalf("%s default = %v (%d), want %q", key, settingBody["default"], settingResp.StatusCode, want)
		}
	}
	_, channelBody := deploymentDo(t, client, http.MethodGet, base+"/api/settings/update_channel", "", nil)
	enumValues, _ := channelBody["enum"].([]any)
	enumSet := map[string]bool{}
	for _, value := range enumValues {
		enumSet[value.(string)] = true
	}
	if !enumSet["stable"] || !enumSet["development"] || len(enumSet) != 2 {
		t.Fatalf("update_channel enum = %v", enumValues)
	}

	const secretValue = "smb-secret-never-in-draft"
	saveResp, saveBody := deploymentDo(t, client, http.MethodPut, base+"/api/panel/deployment/wizards/updates-backup/draft", csrf, map[string]any{
		"data": map[string]any{
			"update_channel":          "development",
			"backup_schedule_enabled": true,
			"backup_schedule_cron":    "0 */12 * * *",
			"backup_retention_days":   30,
			"backup_before_update":    false,
			"backup_smb_password":     secretValue,
			"unknown_field":           "drop-me",
		},
	})
	if saveResp.StatusCode != http.StatusOK {
		t.Fatalf("draft save status = %d body=%v", saveResp.StatusCode, saveBody)
	}
	if strings.Contains(fmt.Sprint(saveBody), secretValue) {
		t.Fatalf("secret leaked in response: %v", saveBody)
	}
	data := deploymentData(t, saveBody)
	draft, _ := data["draft"].(map[string]any)
	if draft["update_channel"] != "development" || draft["backup_schedule_enabled"] != true ||
		draft["backup_schedule_cron"] != "0 */12 * * *" || draft["backup_retention_days"] != float64(30) ||
		draft["backup_before_update"] != false || draft["backup_smb_password"] != nil {
		t.Fatalf("filtered updates-backup draft = %v", draft)
	}
	omitted, _ := data["omitted_secrets"].([]any)
	if len(omitted) != 1 || omitted[0] != "backup_smb_password" {
		t.Fatalf("omitted_secrets = %v", omitted)
	}
	dropped, _ := data["dropped_fields"].([]any)
	if len(dropped) != 1 || dropped[0] != "unknown_field" {
		t.Fatalf("dropped_fields = %v", dropped)
	}

	store, ok := database.(db.DeploymentStore)
	if !ok {
		t.Fatal("database does not implement DeploymentStore")
	}
	stored, err := store.GetDeploymentWizardDraft(user.ID, "updates-backup")
	if err != nil || stored == nil {
		t.Fatalf("stored draft = %+v, %v", stored, err)
	}
	for _, forbidden := range []string{secretValue, `"backup_smb_password"`, `"unknown_field"`} {
		if strings.Contains(stored.Payload, forbidden) {
			t.Fatalf("stored draft leaked %q: %s", forbidden, stored.Payload)
		}
	}

	// Schema validation still rejects bad enum/range values.
	badChannel, _ := deploymentDo(t, client, http.MethodPut, base+"/api/panel/deployment/wizards/updates-backup/draft", csrf, map[string]any{
		"data": map[string]any{"update_channel": "beta"},
	})
	if badChannel.StatusCode != http.StatusBadRequest {
		t.Fatalf("bad update_channel status = %d, want 400", badChannel.StatusCode)
	}
	badRetention, _ := deploymentDo(t, client, http.MethodPut, base+"/api/panel/deployment/wizards/updates-backup/draft", csrf, map[string]any{
		"data": map[string]any{"backup_retention_days": 0},
	})
	if badRetention.StatusCode != http.StatusBadRequest {
		t.Fatalf("bad backup_retention_days status = %d, want 400", badRetention.StatusCode)
	}
}

func TestDeploymentUpdatesBackupApplyReauthBackupAndAudit(t *testing.T) {
	dataDir := t.TempDir()
	t.Setenv("DATA_DIR", dataDir)
	t.Setenv("BETTERDESK_RUNNING_IN_CONTAINER", "")
	t.Setenv("UPDATE_GITHUB_BRANCH", "main")
	srv, database, base := deploymentTestServer(t, 20012)
	srv.cfg.DBPath = filepath.Join(dataDir, "live.sqlite3")
	createConsoleUser(t, database, "updates-apply-admin", "admin-pass-123", "")
	client, csrf := deploymentLogin(t, base, "updates-apply-admin", "admin-pass-123")

	// Critical wizard completion is refused before elevation.
	denied, deniedBody := deploymentDo(t, client, http.MethodPost, base+"/api/panel/deployment/wizards/updates-backup/complete", csrf, nil)
	if denied.StatusCode != http.StatusForbidden || deniedBody["code"] != "reauth_required" {
		t.Fatalf("complete without elevation = %d %v", denied.StatusCode, deniedBody)
	}
	wrong, _ := deploymentDo(t, client, http.MethodPost, base+"/api/panel/session/reauth", csrf, map[string]string{"password": "wrong-password"})
	if wrong.StatusCode == http.StatusOK {
		t.Fatal("reauth accepted a wrong password")
	}
	reauth, reauthBody := deploymentDo(t, client, http.MethodPost, base+"/api/panel/session/reauth", csrf, map[string]string{"password": "admin-pass-123"})
	if reauth.StatusCode != http.StatusOK || deploymentData(t, reauthBody)["elevated"] != true {
		t.Fatalf("reauth = %d %v", reauth.StatusCode, reauthBody)
	}

	steps := []struct {
		key, value string
	}{
		{"update_channel", "development"},
		{"backup_schedule_enabled", "true"},
		{"backup_schedule_cron", "0 */12 * * *"},
		{"backup_retention_days", "30"},
		{"backup_before_update", "false"},
	}
	for _, step := range steps {
		resp, body := deploymentDo(t, client, http.MethodPut, base+"/api/settings/"+step.key, csrf, map[string]any{"value": step.value})
		if resp.StatusCode != http.StatusOK || body["status"] != "ok" {
			t.Fatalf("PUT %s = %d %v", step.key, resp.StatusCode, body)
		}
		_, readBody := deploymentDo(t, client, http.MethodGet, base+"/api/settings/"+step.key, "", nil)
		if readBody["value"] != step.value {
			t.Fatalf("%s readback = %v, want %q", step.key, readBody["value"], step.value)
		}
		if raw, err := database.GetConfig(step.key); err != nil || strings.TrimSpace(raw) != step.value {
			t.Fatalf("%s stored config = %q (%v), want %q", step.key, raw, err, step.value)
		}
	}

	// The stored channel drives the updater status and check branch.
	statusResp, statusBody := deploymentDo(t, client, http.MethodGet, base+"/api/system/updater/status", "", nil)
	if statusResp.StatusCode != http.StatusOK {
		t.Fatalf("updater status = %d %v", statusResp.StatusCode, statusBody)
	}
	if statusBody["channel"] != "development" || statusBody["branch"] != "dev" ||
		statusBody["imageBased"] != false || statusBody["canChangeChannel"] != true {
		t.Fatalf("updater status = %v", statusBody)
	}
	if branch, channel := srv.updaterBranchAndChannel(); branch != "dev" || channel != "development" {
		t.Fatalf("updaterBranchAndChannel = %q/%q, want dev/development", branch, channel)
	}

	// Detection flips once the update/backup settings are stored.
	if !deploymentWizardConfiguredUpdatesBackup(srv) {
		t.Fatal("stored update/backup settings must report configured")
	}

	// "Create backup now" uses the existing backup endpoint and is audited.
	createResp, createBody := deploymentDo(t, client, http.MethodPost, base+"/api/system/backup/create", csrf, map[string]any{})
	if createResp.StatusCode != http.StatusCreated {
		t.Fatalf("backup create = %d %v", createResp.StatusCode, createBody)
	}
	backupName, _ := createBody["name"].(string)
	if backupName == "" {
		t.Fatalf("backup create returned no name: %v", createBody)
	}
	if info, err := os.Stat(filepath.Join(dataDir, "backups", backupName)); err != nil || info.Size() == 0 {
		t.Fatalf("backup file missing: %v", err)
	}
	listResp, listBody := deploymentDo(t, client, http.MethodGet, base+"/api/system/backup/list", "", nil)
	if listResp.StatusCode != http.StatusOK {
		t.Fatalf("backup list = %d %v", listResp.StatusCode, listBody)
	}
	backups, _ := listBody["backups"].([]any)
	if len(backups) != 1 || backups[0].(map[string]any)["name"] != backupName {
		t.Fatalf("backup list = %v", backups)
	}
	backupAudits := srv.auditLog.RecentByAction(audit.ActionBackupCreated, 5)
	if len(backupAudits) == 0 || backupAudits[0].Details["name"] != backupName {
		t.Fatalf("backup create audit = %+v", backupAudits)
	}

	// Complete the wizard after the apply.
	completeResp, completeBody := deploymentDo(t, client, http.MethodPost, base+"/api/panel/deployment/wizards/updates-backup/complete", csrf, map[string]any{})
	if completeResp.StatusCode != http.StatusOK || deploymentData(t, completeBody)["completed"] != true {
		t.Fatalf("complete = %d %v", completeResp.StatusCode, completeBody)
	}

	// Audit trail: reauth, every setting change, backup creation, completion.
	if events := srv.auditLog.RecentByAction(audit.ActionPanelSessionReauth, 5); len(events) == 0 {
		t.Fatal("session reauth was not audited")
	}
	configTargets := map[string]bool{}
	for _, event := range srv.auditLog.RecentByAction(audit.ActionConfigChanged, 40) {
		if key := event.Details["key"]; key != "" {
			configTargets[key] = true
		}
	}
	for _, step := range steps {
		if !configTargets[step.key] {
			t.Errorf("audit trail missing config_changed for %s", step.key)
		}
	}
	completed := srv.auditLog.RecentByAction(audit.ActionDeploymentWizardCompleted, 5)
	if len(completed) == 0 || completed[0].Target != "updates-backup" {
		t.Fatalf("updates-backup wizard completion audit = %+v", completed)
	}

	// Invalid values are rejected without overwriting the stored settings.
	for key, value := range map[string]string{
		"update_channel":          "beta",
		"backup_schedule_enabled": "maybe",
		"backup_schedule_cron":    "not a cron",
		"backup_retention_days":   "0",
	} {
		bad, _ := deploymentDo(t, client, http.MethodPut, base+"/api/settings/"+key, csrf, map[string]any{"value": value})
		if bad.StatusCode != http.StatusBadRequest {
			t.Errorf("PUT %s=%q status = %d, want 400", key, value, bad.StatusCode)
		}
	}
	badRange, _ := deploymentDo(t, client, http.MethodPut, base+"/api/settings/backup_retention_days", csrf, map[string]any{"value": "4000"})
	if badRange.StatusCode != http.StatusBadRequest {
		t.Fatalf("backup_retention_days 4000 status = %d, want 400", badRange.StatusCode)
	}
}

func TestDeploymentUpdatesBackupDockerRestrictions(t *testing.T) {
	t.Setenv("BETTERDESK_RUNNING_IN_CONTAINER", "true")
	_, database, base := deploymentTestServer(t, 20013)
	createConsoleUser(t, database, "updates-docker-admin", "admin-pass-123", "")
	client, csrf := deploymentLogin(t, base, "updates-docker-admin", "admin-pass-123")

	statusResp, statusBody := deploymentDo(t, client, http.MethodGet, base+"/api/system/updater/status", "", nil)
	if statusResp.StatusCode != http.StatusOK {
		t.Fatalf("updater status = %d %v", statusResp.StatusCode, statusBody)
	}
	if statusBody["imageBased"] != true || statusBody["canChangeChannel"] != false {
		t.Fatalf("docker updater status = %v", statusBody)
	}

	// The server refuses update channel writes in a Docker image deployment.
	denied, deniedBody := deploymentDo(t, client, http.MethodPut, base+"/api/settings/update_channel", csrf, map[string]any{"value": "development"})
	if denied.StatusCode != http.StatusBadRequest || deniedBody["code"] != "docker_image_channel" {
		t.Fatalf("docker channel write = %d %v", denied.StatusCode, deniedBody)
	}
	if raw, err := database.GetConfig("update_channel"); err != nil || strings.TrimSpace(raw) != "" {
		t.Fatalf("docker channel write stored %q (%v)", raw, err)
	}

	// Backup settings remain writable in Docker image deployments.
	for key, value := range map[string]string{
		"backup_schedule_enabled": "true",
		"backup_schedule_cron":    "0 2 * * 0",
		"backup_retention_days":   "21",
		"backup_before_update":    "false",
	} {
		resp, body := deploymentDo(t, client, http.MethodPut, base+"/api/settings/"+key, csrf, map[string]any{"value": value})
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("docker backup setting %s = %d %v", key, resp.StatusCode, body)
		}
	}
	_, retainBody := deploymentDo(t, client, http.MethodGet, base+"/api/settings/backup_retention_days", "", nil)
	if retainBody["value"] != "21" {
		t.Fatalf("docker retention readback = %v", retainBody)
	}
}
