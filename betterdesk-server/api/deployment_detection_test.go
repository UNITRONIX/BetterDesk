package api

// P4 — navigation state detection and notice visibility tests.
//
// The rules here pin which signals may mark a page or wizard "not configured":
// only explicit configuration/usage evidence flips a detector, and every
// feature without a solid signal (managed-instance, /fleet, /tickets, ...)
// reports configured.

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/unitronix/betterdesk-server/config"
	"github.com/unitronix/betterdesk-server/db"
	internalmail "github.com/unitronix/betterdesk-server/internal/mail"
)

func detectionTestServer(t *testing.T) (*Server, db.Database) {
	t.Helper()
	database := testSetupDB(t)
	t.Cleanup(func() { _ = database.Close() })
	cfg := config.DefaultConfig()
	cfg.DBPath = filepath.Join(t.TempDir(), "test.db")
	return &Server{db: database, cfg: cfg}, database
}

func TestDeploymentDetectionDefaultsToConfigured(t *testing.T) {
	srv, _ := detectionTestServer(t)

	// Pages without a detector are never marked unconfigured.
	for _, path := range []string{"/fleet", "/tickets", "/chat", "/attestation", "/devices", "/settings", "/not-a-page"} {
		if !srv.deploymentNavPageConfigured(path) {
			t.Errorf("%s has no solid signal and must default to configured", path)
		}
	}
	unconfigured := srv.deploymentUnconfiguredPages()
	for _, path := range []string{"/fleet", "/tickets", "/chat", "/attestation"} {
		if unconfigured[path] {
			t.Errorf("%s must not appear in unconfigured suggestions", path)
		}
	}

	// managed-instance has no draft/hook signal: unknown reports configured.
	view := deploymentWizardStateForTest(t, srv, "managed-instance")
	if !view {
		t.Fatal("managed-instance wizard must report configured when no signal exists")
	}
}

// deploymentWizardStateForTest runs the configured hook the same way the state
// endpoint does, with the default-configured rule applied.
func deploymentWizardStateForTest(t *testing.T, srv *Server, id string) bool {
	t.Helper()
	wizard, ok := lookupDeploymentWizard(id)
	if !ok {
		t.Fatalf("unknown wizard %q", id)
	}
	configured := true
	if wizard.Configured != nil {
		configured = wizard.Configured(srv)
	}
	return configured
}

func TestDeploymentEmailDetection(t *testing.T) {
	srv, _ := detectionTestServer(t)
	if deploymentWizardConfiguredEmail(srv) {
		t.Fatal("fresh instance must report email as not configured")
	}
	if err := srv.saveMailConfig(internalmail.Config{Enabled: true, Host: "smtp.example.test", Port: 587, From: "ops@example.test"}); err != nil {
		t.Fatalf("save mail config: %v", err)
	}
	if !deploymentWizardConfiguredEmail(srv) {
		t.Fatal("stored SMTP host must report email as configured")
	}
	// Storage unavailable is unknown, never a false "not configured".
	if deploymentWizardConfiguredEmail(&Server{}) != true {
		t.Fatal("missing storage must default to configured")
	}
}

func TestDeploymentSecurityDetection(t *testing.T) {
	t.Run("enrollment mode", func(t *testing.T) {
		srv, database := detectionTestServer(t)
		if deploymentWizardConfiguredSecurity(srv) {
			t.Fatal("default open enrollment must report security as not configured")
		}
		if err := database.SetConfig("enrollment_mode", config.EnrollmentModeManaged); err != nil {
			t.Fatal(err)
		}
		if !deploymentWizardConfiguredSecurity(srv) {
			t.Fatal("customized enrollment mode must report security as configured")
		}
	})
	t.Run("totp policy", func(t *testing.T) {
		srv, database := detectionTestServer(t)
		store, ok := database.(db.ServerSettingsStore)
		if !ok {
			t.Skip("database has no server settings store")
		}
		if err := store.SetServerSetting(serverSettingPanelPolicy, `{"require_totp_admins":true}`); err != nil {
			t.Fatal(err)
		}
		if !deploymentWizardConfiguredSecurity(srv) {
			t.Fatal("required admin TOTP must report security as configured")
		}
	})
	t.Run("client session policy", func(t *testing.T) {
		srv, database := detectionTestServer(t)
		if err := database.SetConfig("client_session_expiry_days", "14"); err != nil {
			t.Fatal(err)
		}
		if !deploymentWizardConfiguredSecurity(srv) {
			t.Fatal("stored client session policy must report security as configured")
		}
	})
}

func TestDeploymentUpdatesBackupDetection(t *testing.T) {
	srv, database := detectionTestServer(t)
	if deploymentWizardConfiguredUpdatesBackup(srv) {
		t.Fatal("fresh instance without backups must report updates-backup as not configured")
	}
	if err := database.SetConfig("update_channel", "development"); err != nil {
		t.Fatal(err)
	}
	if !deploymentWizardConfiguredUpdatesBackup(srv) {
		t.Fatal("stored update channel must report updates-backup as configured")
	}

	backupSrv, _ := detectionTestServer(t)
	backupDir := filepath.Join(backupSrv.controlPlaneDataDir(), "backups")
	if err := os.MkdirAll(backupDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(backupDir, "betterdesk-20260101T000000Z.sqlite"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if !deploymentWizardConfiguredUpdatesBackup(backupSrv) {
		t.Fatal("existing backup file must report updates-backup as configured")
	}
}

func TestDeploymentNavPageDetectionSignals(t *testing.T) {
	srv, database := detectionTestServer(t)

	// Explicitly disabled CDAP is a solid unused signal; untouched defaults to
	// configured.
	if !srv.deploymentNavPageConfigured("/cdap") {
		t.Fatal("default CDAP configuration must report configured")
	}
	if err := database.SetConfig("cdap_enabled", "N"); err != nil {
		t.Fatal(err)
	}
	if srv.deploymentNavPageConfigured("/cdap") {
		t.Fatal("explicitly disabled CDAP must report not configured")
	}
	if err := database.SetConfig("cdap_enabled", "Y"); err != nil {
		t.Fatal(err)
	}
	if !srv.deploymentNavPageConfigured("/cdap") {
		t.Fatal("explicitly enabled CDAP must report configured")
	}

	network, ok := srv.getPanelNetworkStore()
	if !ok {
		t.Fatal("SQLite test DB lacks network store")
	}
	if srv.deploymentNavPageConfigured("/network") {
		t.Fatal("empty network target list must report not configured")
	}
	if err := network.CreatePanelNetworkTarget(&db.PanelNetworkTarget{
		Name: "gateway", Host: "10.0.0.1", CheckType: "tcp", TimeoutMs: 1000, IntervalMs: 60000, Enabled: true,
	}); err != nil {
		t.Fatal(err)
	}
	if !srv.deploymentNavPageConfigured("/network") {
		t.Fatal("configured network target must report configured")
	}

	dataguard, ok := srv.getPanelDataGuardStore()
	if !ok {
		t.Fatal("SQLite test DB lacks DataGuard store")
	}
	if srv.deploymentNavPageConfigured("/dataguard") {
		t.Fatal("empty DLP policy list must report not configured")
	}
	if err := dataguard.CreatePanelDlpPolicy(&db.PanelDlpPolicy{
		Name: "usb", Description: "block", PolicyType: "usb", Action: "block", Scope: "all", Enabled: true, Rules: "{}",
	}); err != nil {
		t.Fatal(err)
	}
	if !srv.deploymentNavPageConfigured("/dataguard") {
		t.Fatal("configured DLP policy must report configured")
	}

	automation, ok := srv.getPanelAutomationStore()
	if !ok {
		t.Fatal("SQLite test DB lacks automation store")
	}
	if srv.deploymentNavPageConfigured("/automation") {
		t.Fatal("empty alert rule list must report not configured")
	}
	if err := automation.CreatePanelAlertRule(&db.PanelAlertRule{
		Name: "cpu", Enabled: true, ConditionType: "cpu", ConditionOp: ">", ConditionValue: 90, Severity: "warning",
	}); err != nil {
		t.Fatal(err)
	}
	if !srv.deploymentNavPageConfigured("/automation") {
		t.Fatal("configured alert rule must report configured")
	}

	scaling, ok := srv.scalingStore()
	if !ok {
		t.Fatal("SQLite test DB lacks scaling store")
	}
	if srv.deploymentNavPageConfigured("/scaling") {
		t.Fatal("empty scaling inventory must report not configured")
	}
	if err := scaling.CreateScalingRelay(&db.ScalingRelayNode{
		ID: "relay-1", Name: "Relay 1", Address: "relay.example.test:21117", Status: "online",
	}); err != nil {
		t.Fatal(err)
	}
	if !srv.deploymentNavPageConfigured("/scaling") {
		t.Fatal("configured relay must report configured")
	}

	unconfigured := srv.deploymentUnconfiguredPages()
	if len(unconfigured) != 0 {
		t.Fatalf("configured features must leave no unconfigured suggestions: %v", unconfigured)
	}

	// Stores unavailable (nil database) default to configured.
	if !(*Server)(nil).deploymentNavPageConfigured("/network") || !(&Server{}).deploymentNavPageConfigured("/network") {
		t.Fatal("missing store must default to configured")
	}
}

func TestDeploymentFirstStartDetection(t *testing.T) {
	srv, database := detectionTestServer(t)
	createConsoleUser(t, database, "first-admin", "admin-pass-123", "")
	if deploymentWizardConfiguredFirstStart(srv) {
		t.Fatal("fresh first-start must report not configured")
	}
	store := database.(db.DeploymentStore)
	if err := store.CompleteDeploymentWizard(&db.DeploymentWizardCompletion{
		WizardID: "first-start", Version: "1", CompletedBy: "first-admin", CompletedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatal(err)
	}
	if !deploymentWizardConfiguredFirstStart(srv) {
		t.Fatal("completed first-start must report configured")
	}
}

func TestDeploymentInstanceHistoryAndNotice(t *testing.T) {
	// Fresh instance: no history, notice skipped.
	fresh, freshDB := detectionTestServer(t)
	createConsoleUser(t, freshDB, "fresh-admin", "admin-pass-123", "")
	if fresh.deploymentInstanceHasHistory() {
		t.Fatal("fresh instance must have no history")
	}
	if fresh.deploymentNoticeApplies() {
		t.Fatal("fresh instance must skip the upgrade notice")
	}
	if fresh.deploymentNoticeVisibleFor(1, nil) {
		t.Fatal("fresh instance notice must not be visible")
	}

	// Existing instance with device history: notice applies until acknowledged.
	existing, existingDB := detectionTestServer(t)
	createConsoleUser(t, existingDB, "existing-admin", "admin-pass-123", "")
	if err := existingDB.UpsertPeer(&db.Peer{ID: "notice-peer", Status: "ONLINE"}); err != nil {
		t.Fatal(err)
	}
	if !existing.deploymentInstanceHasHistory() {
		t.Fatal("instance with devices must have history")
	}
	if !existing.deploymentNoticeApplies() {
		t.Fatal("existing instance must show the upgrade notice")
	}
	if !existing.deploymentNoticeVisibleFor(1, nil) {
		t.Fatal("unacknowledged existing notice must be visible")
	}
	if existing.deploymentNoticeVisibleFor(1, []string{deploymentNoticeDeploymentCenterV1}) {
		t.Fatal("acknowledged notice must be hidden for the account")
	}

	// A fresh onboarding flow (first-start completed) suppresses the notice.
	if err := existingDB.(db.DeploymentStore).CompleteDeploymentWizard(&db.DeploymentWizardCompletion{
		WizardID: "first-start", Version: "1", CompletedBy: "existing-admin", CompletedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatal(err)
	}
	if existing.deploymentNoticeApplies() {
		t.Fatal("instance that completed first-start must skip the upgrade notice")
	}
}

func TestDeploymentStateNoticeAndNavPages(t *testing.T) {
	srv, database, base := deploymentTestServer(t, 19981)
	createConsoleUser(t, database, "p4-admin", "admin-pass-123", "")
	client, csrf := deploymentLogin(t, base, "p4-admin", "admin-pass-123")

	// Fresh instance: notice not visible, nav_pages carries solid detection.
	_, body := deploymentDo(t, client, http.MethodGet, base+"/api/panel/deployment/state", "", nil)
	data := deploymentData(t, body)
	notices, _ := data["notices"].([]any)
	notice, _ := notices[0].(map[string]any)
	if notice["visible"] != false || notice["acknowledged"] != false {
		t.Fatalf("fresh notice = %v, want visible=false acknowledged=false", notice)
	}
	for _, key := range []string{"body_key", "action_key"} {
		if value, _ := notice[key].(string); value == "" {
			t.Errorf("notice metadata missing %s: %v", key, notice)
		}
	}
	navPages, _ := data["nav_pages"].([]any)
	if len(navPages) == 0 {
		t.Fatal("state has no nav_pages catalog")
	}
	navByPath := map[string]map[string]any{}
	for _, raw := range navPages {
		entry, _ := raw.(map[string]any)
		if path, _ := entry["path"].(string); path != "" {
			navByPath[path] = entry
		}
	}
	if entry := navByPath["/network"]; entry == nil || entry["configured"] != false {
		t.Fatalf("/network nav page = %v, want configured=false on fresh DB", entry)
	}
	if entry := navByPath["/fleet"]; entry == nil || entry["configured"] != true {
		t.Fatalf("/fleet nav page = %v, want configured=true (unknown default)", entry)
	}
	if entry := navByPath["/automation"]; entry == nil || entry["configured"] != false {
		t.Fatalf("/automation nav page = %v, want configured=false", entry)
	}
	if entry := navByPath["/network"]; entry != nil && entry["label_key"] == "" {
		t.Fatal("nav page label_key missing")
	}

	// Existing instance: notice visible; per-account ack hides it only for the
	// acknowledging account.
	if err := database.UpsertPeer(&db.Peer{ID: "p4-peer", Status: "ONLINE"}); err != nil {
		t.Fatal(err)
	}
	_, body = deploymentDo(t, client, http.MethodGet, base+"/api/panel/deployment/state", "", nil)
	notices, _ = deploymentData(t, body)["notices"].([]any)
	notice, _ = notices[0].(map[string]any)
	if notice["visible"] != true {
		t.Fatalf("existing instance notice = %v, want visible=true", notice)
	}

	createConsoleUser(t, database, "p4-other", "other-pass-123", "")
	otherClient, otherCSRF := deploymentLogin(t, base, "p4-other", "other-pass-123")
	ackResp, ackBody := deploymentDo(t, client, http.MethodPost, base+"/api/panel/notices/deployment_center_v1/ack", csrf, nil)
	if ackResp.StatusCode != http.StatusOK || deploymentData(t, ackBody)["acknowledged"] != true {
		t.Fatalf("ack = %d %v", ackResp.StatusCode, ackBody)
	}
	_, body = deploymentDo(t, client, http.MethodGet, base+"/api/panel/deployment/state", "", nil)
	notices, _ = deploymentData(t, body)["notices"].([]any)
	notice, _ = notices[0].(map[string]any)
	if notice["visible"] != false || notice["acknowledged"] != true {
		t.Fatalf("acknowledged notice = %v", notice)
	}
	_, otherBody := deploymentDo(t, otherClient, http.MethodGet, base+"/api/panel/deployment/state", "", nil)
	otherNotices, _ := deploymentData(t, otherBody)["notices"].([]any)
	otherNotice, _ := otherNotices[0].(map[string]any)
	if otherNotice["visible"] != true || otherNotice["acknowledged"] != false {
		t.Fatalf("other account notice = %v, want visible=true acknowledged=false", otherNotice)
	}
	if otherResp, _ := deploymentDo(t, otherClient, http.MethodPut, base+"/api/panel/nav/prefs", otherCSRF, map[string]any{
		"hidden_pages": []string{"/automation"},
	}); otherResp.StatusCode != http.StatusOK {
		t.Fatalf("other account nav prefs = %d", otherResp.StatusCode)
	}
	_, body = deploymentDo(t, client, http.MethodGet, base+"/api/panel/deployment/state", "", nil)
	if hidden, _ := deploymentData(t, body)["hidden_pages"].([]any); len(hidden) != 0 {
		t.Fatalf("first account hidden_pages = %v, want empty", hidden)
	}
	_ = srv
}

func TestDeploymentPanelViewerNavState(t *testing.T) {
	srv, database, base := deploymentTestServer(t, 19982)
	admin := createConsoleUser(t, database, "p4-viewer-admin", "admin-pass-123", "")
	client, csrf := deploymentLogin(t, base, "p4-viewer-admin", "admin-pass-123")

	parsedBase, err := url.Parse(base)
	if err != nil {
		t.Fatal(err)
	}
	requestWithSession := func() *http.Request {
		req := httptest.NewRequest(http.MethodGet, "/devices", nil)
		for _, cookie := range client.Jar.Cookies(parsedBase) {
			req.AddCookie(cookie)
		}
		return req
	}

	// Fresh viewer: hidden map empty, network has a solid unconfigured signal,
	// an unknown page is absent, and the fresh instance has no notice.
	viewer, ok := srv.PanelViewer(requestWithSession())
	if !ok || viewer == nil {
		t.Fatal("PanelViewer did not resolve the session")
	}
	if len(viewer.HiddenPages) != 0 {
		t.Fatalf("fresh hidden pages = %v", viewer.HiddenPages)
	}
	if !viewer.UnconfiguredPages["/network"] {
		t.Fatalf("fresh viewer unconfigured pages = %v, want /network", viewer.UnconfiguredPages)
	}
	if viewer.UnconfiguredPages["/fleet"] {
		t.Fatal("/fleet must not be marked unconfigured")
	}
	if viewer.Notice != nil {
		t.Fatalf("fresh viewer notice = %+v, want nil", viewer.Notice)
	}

	// Hide a tab: only this account's viewer carries the hidden flag.
	put, _ := deploymentDo(t, client, http.MethodPut, base+"/api/panel/nav/prefs", csrf, map[string]any{
		"hidden_pages": []string{"/automation"},
	})
	if put.StatusCode != http.StatusOK {
		t.Fatalf("nav prefs put = %d", put.StatusCode)
	}
	viewer, ok = srv.PanelViewer(requestWithSession())
	if !ok || !viewer.HiddenPages["/automation"] {
		t.Fatalf("admin hidden pages = %v, want /automation", viewer.HiddenPages)
	}
	createConsoleUser(t, database, "p4-viewer-other", "other-pass-123", "")
	otherClient, _ := deploymentLogin(t, base, "p4-viewer-other", "other-pass-123")
	otherReq := httptest.NewRequest(http.MethodGet, "/devices", nil)
	for _, cookie := range otherClient.Jar.Cookies(parsedBase) {
		otherReq.AddCookie(cookie)
	}
	otherViewer, ok := srv.PanelViewer(otherReq)
	if !ok || otherViewer == nil {
		t.Fatal("other PanelViewer failed")
	}
	if len(otherViewer.HiddenPages) != 0 {
		t.Fatalf("other account inherited hidden pages: %v", otherViewer.HiddenPages)
	}

	// Existing instance: notice appears, then clears after acknowledgement.
	if err := database.UpsertPeer(&db.Peer{ID: "p4-viewer-peer", Status: "ONLINE"}); err != nil {
		t.Fatal(err)
	}
	viewer, _ = srv.PanelViewer(requestWithSession())
	if viewer.Notice == nil || viewer.Notice.Key != deploymentNoticeDeploymentCenterV1 || viewer.Notice.Href != "/deployment" {
		t.Fatalf("existing viewer notice = %+v", viewer.Notice)
	}
	if viewer.Notice.TitleKey == "" || viewer.Notice.BodyKey == "" || viewer.Notice.ActionKey == "" {
		t.Fatalf("notice metadata incomplete: %+v", viewer.Notice)
	}
	if ack, _ := deploymentDo(t, client, http.MethodPost, base+"/api/panel/notices/deployment_center_v1/ack", csrf, nil); ack.StatusCode != http.StatusOK {
		t.Fatalf("notice ack = %d", ack.StatusCode)
	}
	viewer, _ = srv.PanelViewer(requestWithSession())
	if viewer.Notice != nil {
		t.Fatalf("acknowledged viewer notice = %+v, want nil", viewer.Notice)
	}
	_ = admin
}

func TestDeploymentNavPrefsRestore(t *testing.T) {
	_, database, base := deploymentTestServer(t, 19983)
	createConsoleUser(t, database, "p4-restore-admin", "admin-pass-123", "")
	client, csrf := deploymentLogin(t, base, "p4-restore-admin", "admin-pass-123")

	hide := func(pages ...string) map[string]any {
		t.Helper()
		if pages == nil {
			pages = []string{}
		}
		resp, body := deploymentDo(t, client, http.MethodPut, base+"/api/panel/nav/prefs", csrf, map[string]any{"hidden_pages": pages})
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("nav prefs put = %d %v", resp.StatusCode, body)
		}
		return deploymentData(t, body)
	}
	data := hide("/automation", "/network")
	if hidden, _ := data["hidden_pages"].([]any); len(hidden) != 2 {
		t.Fatalf("hidden_pages = %v, want 2", hidden)
	}
	data = hide("/network")
	hidden, _ := data["hidden_pages"].([]any)
	if len(hidden) != 1 || hidden[0] != "/network" {
		t.Fatalf("restored hidden_pages = %v, want [/network]", hidden)
	}
	data = hide()
	if hidden, _ := data["hidden_pages"].([]any); len(hidden) != 0 {
		t.Fatalf("cleared hidden_pages = %v, want empty", hidden)
	}

	// Restoring marks the page visible again in the state catalog.
	hide("/automation")
	_, stateBody := deploymentDo(t, client, http.MethodGet, base+"/api/panel/deployment/state", "", nil)
	navPages, _ := deploymentData(t, stateBody)["nav_pages"].([]any)
	for _, raw := range navPages {
		entry, _ := raw.(map[string]any)
		if entry["path"] == "/automation" && entry["hidden"] != true {
			t.Fatalf("hidden state for /automation = %v", entry)
		}
	}
	hide()
}
