package api

// P5 — first-start onboarding trigger tests.
//
// The fresh-instance rule is pinned by a marker matrix, skip/complete semantics
// are exercised over the HTTP API for two accounts, and the wizard's endpoint
// list is checked against the live route manifest so the onboarding flow can
// never introduce a configuration path of its own.

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/unitronix/betterdesk-server/config"
	"github.com/unitronix/betterdesk-server/db"
	internalmail "github.com/unitronix/betterdesk-server/internal/mail"
	"github.com/unitronix/betterdesk-server/web"
)

func TestDeploymentInstanceIsFreshMatrix(t *testing.T) {
	t.Run("fresh instance", func(t *testing.T) {
		srv, database := detectionTestServer(t)
		createConsoleUser(t, database, "fresh-matrix-admin", "admin-pass-123", "")
		if !srv.deploymentInstanceIsFresh() {
			t.Fatal("instance with only a bootstrap account must be fresh")
		}
		// Presentation / work-in-progress state never makes an instance non-fresh.
		store := database.(db.DeploymentStore)
		user, err := database.GetUser("fresh-matrix-admin")
		if err != nil || user == nil {
			t.Fatalf("get user: %v", err)
		}
		if err := store.SaveDeploymentWizardDraft(&db.DeploymentWizardDraft{
			UserID: user.ID, WizardID: "first-start", Payload: `{"enrollment_mode":"managed"}`, UpdatedAt: time.Now().UTC(),
		}); err != nil {
			t.Fatal(err)
		}
		if err := store.SetPanelNavPrefs(user.ID, []string{"/automation"}); err != nil {
			t.Fatal(err)
		}
		if err := store.AcknowledgePanelNotice(deploymentFirstStartSnoozeKey, user.ID, time.Now().UTC()); err != nil {
			t.Fatal(err)
		}
		if err := store.AcknowledgePanelNotice(deploymentNoticeDeploymentCenterV1, user.ID, time.Now().UTC()); err != nil {
			t.Fatal(err)
		}
		if !srv.deploymentInstanceIsFresh() {
			t.Fatal("drafts, nav prefs and notice acks must not flip the fresh rule")
		}
		// A changed admin password is not a configuration marker either.
		user.PasswordHash = "changed-hash"
		if err := database.UpdateUser(user); err != nil {
			t.Fatal(err)
		}
		if !srv.deploymentInstanceIsFresh() {
			t.Fatal("changed admin password must not flip the fresh rule")
		}
	})

	markers := []struct {
		name string
		mark func(t *testing.T, srv *Server, database db.Database)
	}{
		{"peer registered", func(t *testing.T, _ *Server, database db.Database) {
			if err := database.UpsertPeer(&db.Peer{ID: "fresh-peer", Status: "ONLINE"}); err != nil {
				t.Fatal(err)
			}
		}},
		{"more than one account", func(t *testing.T, _ *Server, database db.Database) {
			createConsoleUser(t, database, "fresh-matrix-second", "other-pass-123", "")
		}},
		{"smtp configured", func(t *testing.T, srv *Server, _ db.Database) {
			if err := srv.saveMailConfig(internalmail.Config{
				Enabled: true, Host: "smtp.example.test", Port: 587, From: "ops@example.test",
			}); err != nil {
				t.Fatal(err)
			}
		}},
		{"backup file", func(t *testing.T, srv *Server, _ db.Database) {
			backupDir := filepath.Join(srv.controlPlaneDataDir(), "backups")
			if err := os.MkdirAll(backupDir, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(backupDir, "betterdesk-20260101T000000Z.sqlite"), []byte("x"), 0o600); err != nil {
				t.Fatal(err)
			}
		}},
		{"console branding", func(t *testing.T, srv *Server, database db.Database) {
			store, ok := database.(db.ServerSettingsStore)
			if !ok {
				t.Fatal("database lacks server settings store")
			}
			if err := store.SetServerSetting(consoleBrandingKey, `{"revision":"1"}`); err != nil {
				t.Fatal(err)
			}
		}},
		{"client branding config", func(t *testing.T, _ *Server, database db.Database) {
			if err := database.SetConfig("branding_company_name", "Acme"); err != nil {
				t.Fatal(err)
			}
		}},
		{"other wizard completed", func(t *testing.T, _ *Server, database db.Database) {
			store := database.(db.DeploymentStore)
			if err := store.CompleteDeploymentWizard(&db.DeploymentWizardCompletion{
				WizardID: "security", Version: "1", CompletedBy: "fresh-matrix-admin", CompletedAt: time.Now().UTC(),
			}); err != nil {
				t.Fatal(err)
			}
		}},
		{"enrollment mode customized", func(t *testing.T, _ *Server, database db.Database) {
			if err := database.SetConfig("enrollment_mode", config.EnrollmentModeManaged); err != nil {
				t.Fatal(err)
			}
		}},
		{"admin totp policy customized", func(t *testing.T, _ *Server, database db.Database) {
			store, ok := database.(db.ServerSettingsStore)
			if !ok {
				t.Fatal("database lacks server settings store")
			}
			if err := store.SetServerSetting(serverSettingPanelPolicy, `{"require_totp_admins":true}`); err != nil {
				t.Fatal(err)
			}
		}},
		{"client session policy customized", func(t *testing.T, _ *Server, database db.Database) {
			if err := database.SetConfig("client_session_expiry_days", "14"); err != nil {
				t.Fatal(err)
			}
		}},
		{"update channel customized", func(t *testing.T, _ *Server, database db.Database) {
			if err := database.SetConfig("update_channel", "development"); err != nil {
				t.Fatal(err)
			}
		}},
		{"first-start completed", func(t *testing.T, _ *Server, database db.Database) {
			store := database.(db.DeploymentStore)
			if err := store.CompleteDeploymentWizard(&db.DeploymentWizardCompletion{
				WizardID: "first-start", Version: "1", CompletedBy: "fresh-matrix-admin", CompletedAt: time.Now().UTC(),
			}); err != nil {
				t.Fatal(err)
			}
		}},
	}
	for _, marker := range markers {
		t.Run(marker.name, func(t *testing.T) {
			srv, database := detectionTestServer(t)
			createConsoleUser(t, database, "fresh-matrix-admin", "admin-pass-123", "")
			if !srv.deploymentInstanceIsFresh() {
				t.Fatal("baseline instance must be fresh")
			}
			marker.mark(t, srv, database)
			if srv.deploymentInstanceIsFresh() {
				t.Fatalf("%s must make the instance non-fresh", marker.name)
			}
		})
	}

	t.Run("missing storage is not fresh", func(t *testing.T) {
		if (&Server{}).deploymentInstanceIsFresh() {
			t.Fatal("server without storage must not report fresh")
		}
		if (*Server)(nil).deploymentInstanceIsFresh() {
			t.Fatal("nil server must not report fresh")
		}
	})
}

func firstStartStateOf(t *testing.T, data map[string]any) map[string]any {
	t.Helper()
	state, ok := data["first_start"].(map[string]any)
	if !ok {
		t.Fatalf("state has no first_start object: %v", data)
	}
	return state
}

func TestDeploymentFirstStartSkipCompleteAndCrossAccount(t *testing.T) {
	srv, database, base := deploymentTestServer(t, 19984)
	createConsoleUser(t, database, "fs-admin", "admin-pass-123", "")
	client, csrf := deploymentLogin(t, base, "fs-admin", "admin-pass-123")

	viewerState := func(client *http.Client) *web.FirstStartState {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		for _, cookie := range client.Jar.Cookies(mustParseURL(t, base)) {
			req.AddCookie(cookie)
		}
		viewer, ok := srv.PanelViewer(req)
		if !ok || viewer == nil {
			t.Fatal("PanelViewer did not resolve the session")
		}
		if viewer.FirstStart == nil {
			t.Fatal("super admin viewer has no FirstStart state")
		}
		return viewer.FirstStart
	}

	// Fresh instance: auto-open for the first super admin, card visible, and the
	// internal snooze notice is never rendered as a notice banner.
	resp, body := deploymentDo(t, client, http.MethodGet, base+"/api/panel/deployment/state", "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("state status = %d body=%v", resp.StatusCode, body)
	}
	data := deploymentData(t, body)
	fsState := firstStartStateOf(t, data)
	if fsState["fresh"] != true || fsState["completed"] != false || fsState["snoozed"] != false || fsState["auto_open"] != true {
		t.Fatalf("fresh first_start = %v", fsState)
	}
	wizard := deploymentWizardState(t, data, "first-start")
	if wizard["completed"] != false || wizard["configured"] != false || wizard["status"] != "not_started" {
		t.Fatalf("fresh first-start wizard = %v", wizard)
	}
	if _, snoozed := wizard["snoozed"]; snoozed {
		t.Fatalf("fresh first-start wizard must not be snoozed: %v", wizard)
	}
	notices, _ := data["notices"].([]any)
	if len(notices) != 1 {
		t.Fatalf("notices = %v, want only the public deployment notice", notices)
	}
	if note, _ := notices[0].(map[string]any); note["key"] != deploymentNoticeDeploymentCenterV1 {
		t.Fatalf("internal snooze notice leaked into state: %v", notices)
	}
	viewerFS := viewerState(client)
	if !viewerFS.Visible || !viewerFS.Fresh || viewerFS.Completed || viewerFS.Snoozed || !viewerFS.AutoOpen {
		t.Fatalf("fresh viewer FirstStart = %+v", viewerFS)
	}

	// Skip requires CSRF and records a per-account snooze.
	noCSRF, _ := deploymentDo(t, client, http.MethodPost, base+"/api/panel/notices/first_start_snooze/ack", "", nil)
	if noCSRF.StatusCode != http.StatusForbidden {
		t.Fatalf("snooze without CSRF status = %d, want 403", noCSRF.StatusCode)
	}
	ack, ackBody := deploymentDo(t, client, http.MethodPost, base+"/api/panel/notices/first_start_snooze/ack", csrf, nil)
	if ack.StatusCode != http.StatusOK || deploymentData(t, ackBody)["acknowledged"] != true {
		t.Fatalf("snooze ack = %d %v", ack.StatusCode, ackBody)
	}
	_, body = deploymentDo(t, client, http.MethodGet, base+"/api/panel/deployment/state", "", nil)
	data = deploymentData(t, body)
	fsState = firstStartStateOf(t, data)
	if fsState["fresh"] != true || fsState["completed"] != false || fsState["snoozed"] != true || fsState["auto_open"] != false {
		t.Fatalf("snoozed first_start = %v", fsState)
	}
	wizard = deploymentWizardState(t, data, "first-start")
	if wizard["snoozed"] != true || wizard["completed"] != false {
		t.Fatalf("snoozed first-start wizard = %v", wizard)
	}
	notices, _ = data["notices"].([]any)
	if len(notices) != 1 {
		t.Fatalf("notices after snooze = %v, want only the public deployment notice", notices)
	}
	viewerFS = viewerState(client)
	if !viewerFS.Visible || !viewerFS.Fresh || viewerFS.Completed || !viewerFS.Snoozed || viewerFS.AutoOpen {
		t.Fatalf("snoozed viewer FirstStart = %+v", viewerFS)
	}

	// Skip is per account: a second admin does not inherit the snooze. Adding a
	// second account ends freshness, so that account gets no auto-open either.
	createConsoleUser(t, database, "fs-second", "second-pass-123", "")
	secondClient, secondCSRF := deploymentLogin(t, base, "fs-second", "second-pass-123")
	_, secondBody := deploymentDo(t, secondClient, http.MethodGet, base+"/api/panel/deployment/state", "", nil)
	secondData := deploymentData(t, secondBody)
	secondFS := firstStartStateOf(t, secondData)
	if secondFS["fresh"] != false || secondFS["completed"] != false || secondFS["snoozed"] != false || secondFS["auto_open"] != false {
		t.Fatalf("second account first_start = %v", secondFS)
	}
	secondWizard := deploymentWizardState(t, secondData, "first-start")
	if _, snoozed := secondWizard["snoozed"]; snoozed || secondWizard["completed"] != false {
		t.Fatalf("second account wizard inherited snooze: %v", secondWizard)
	}
	secondViewer := viewerState(secondClient)
	if secondViewer.Visible || secondViewer.Fresh || secondViewer.Completed || secondViewer.Snoozed || secondViewer.AutoOpen {
		t.Fatalf("second account viewer FirstStart = %+v", secondViewer)
	}

	// Completion is per instance: account one completes, both accounts see it.
	complete, completeBody := deploymentDo(t, client, http.MethodPost, base+"/api/panel/deployment/wizards/first-start/complete", csrf, nil)
	if complete.StatusCode != http.StatusOK {
		t.Fatalf("complete status = %d body=%v", complete.StatusCode, completeBody)
	}
	completeData := deploymentData(t, completeBody)
	if completeData["completed"] != true || completeData["completed_by"] != "fs-admin" {
		t.Fatalf("complete response = %v", completeData)
	}
	_, body = deploymentDo(t, client, http.MethodGet, base+"/api/panel/deployment/state", "", nil)
	fsState = firstStartStateOf(t, deploymentData(t, body))
	if fsState["completed"] != true || fsState["fresh"] != false || fsState["auto_open"] != false {
		t.Fatalf("completed first_start = %v", fsState)
	}
	viewerFS = viewerState(client)
	if !viewerFS.Completed || viewerFS.Visible || viewerFS.AutoOpen || viewerFS.Fresh {
		t.Fatalf("completed viewer FirstStart = %+v", viewerFS)
	}
	_, secondBody = deploymentDo(t, secondClient, http.MethodGet, base+"/api/panel/deployment/state", "", nil)
	secondData = deploymentData(t, secondBody)
	secondFS = firstStartStateOf(t, secondData)
	if secondFS["completed"] != true || secondFS["fresh"] != false || secondFS["auto_open"] != false {
		t.Fatalf("second account completed first_start = %v", secondFS)
	}
	secondWizard = deploymentWizardState(t, secondData, "first-start")
	if secondWizard["completed"] != true || secondWizard["status"] != "completed" || secondWizard["completed_by"] != "fs-admin" {
		t.Fatalf("second account completed wizard = %v", secondWizard)
	}
	secondViewer = viewerState(secondClient)
	if !secondViewer.Completed || secondViewer.Visible || secondViewer.AutoOpen {
		t.Fatalf("second account completed viewer FirstStart = %+v", secondViewer)
	}
	// Completing account two is a no-op update and still succeeds.
	again, _ := deploymentDo(t, secondClient, http.MethodPost, base+"/api/panel/deployment/wizards/first-start/complete", secondCSRF, nil)
	if again.StatusCode != http.StatusOK {
		t.Fatalf("second complete status = %d", again.StatusCode)
	}
}

func TestDeploymentFirstStartAutoOpenOnlyForSuperAdmins(t *testing.T) {
	srv, database, base := deploymentTestServer(t, 19985)
	createIdentityUser(t, &Server{db: database}, "fs-server-admin", "server-admin-pass-123", "server_admin")
	client, csrf := deploymentLogin(t, base, "fs-server-admin", "server-admin-pass-123")

	resp, body := deploymentDo(t, client, http.MethodGet, base+"/api/panel/deployment/state", "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("server_admin state status = %d body=%v", resp.StatusCode, body)
	}
	data := deploymentData(t, body)
	fsState := firstStartStateOf(t, data)
	if fsState["fresh"] != true || fsState["completed"] != false || fsState["auto_open"] != false {
		t.Fatalf("server_admin first_start = %v, want fresh without auto_open", fsState)
	}
	if wizard := deploymentWizardState(t, data, "first-start"); wizard["configured"] != false || wizard["completed"] != false {
		t.Fatalf("server_admin first-start wizard = %v", wizard)
	}

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	for _, cookie := range client.Jar.Cookies(mustParseURL(t, base)) {
		req.AddCookie(cookie)
	}
	viewer, ok := srv.PanelViewer(req)
	if !ok || viewer == nil || viewer.FirstStart == nil {
		t.Fatal("server_admin PanelViewer has no FirstStart state")
	}
	// The card stays visible (fresh instance), but auto-open is reserved for a
	// super admin role.
	if !viewer.FirstStart.Visible || !viewer.FirstStart.Fresh || viewer.FirstStart.AutoOpen {
		t.Fatalf("server_admin viewer FirstStart = %+v", viewer.FirstStart)
	}

	// Skipping is still allowed for any signed-in account.
	ack, ackBody := deploymentDo(t, client, http.MethodPost, base+"/api/panel/notices/first_start_snooze/ack", csrf, nil)
	if ack.StatusCode != http.StatusOK || deploymentData(t, ackBody)["acknowledged"] != true {
		t.Fatalf("server_admin snooze ack = %d %v", ack.StatusCode, ackBody)
	}
}

func mustParseURL(t *testing.T, raw string) *url.URL {
	t.Helper()
	parsed, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return parsed
}

// TestDeploymentFirstStartUsesExistingEndpoints asserts that every URL literal
// in first_start.js resolves to a route already mounted by the API listener,
// with the HTTP methods the endpoint table expects. The set of literals is
// pinned so a new call site cannot slip in without review.
func TestDeploymentFirstStartUsesExistingEndpoints(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "web", "assets", "js", "first_start.js"))
	if err != nil {
		t.Fatalf("read first_start.js: %v", err)
	}
	literalRe := regexp.MustCompile(`/api/[A-Za-z0-9_./-]+`)
	found := map[string]bool{}
	for _, literal := range literalRe.FindAllString(string(raw), -1) {
		found[literal] = true
	}
	expected := map[string][]string{
		"/api/panel/deployment/state":                        {"GET"},
		"/api/panel/deployment/wizards/first-start/draft":    {"PUT", "DELETE"},
		"/api/panel/deployment/wizards/first-start/complete": {"POST"},
		"/api/panel/session/reauth":                          {"POST"},
		"/api/panel/settings/branding":                       {"GET", "PUT"},
		"/api/panel/branding":                                {"GET", "POST"},
		"/api/panel/account":                                 {"GET"},
		"/api/panel/account/password":                        {"POST"},
		"/api/panel/account/totp/setup":                      {"POST"},
		"/api/panel/account/totp/enable":                     {"POST"},
		"/api/panel/keys":                                    {"GET"},
		"/api/panel/keys/qr.png":                             {"GET"},
		"/api/connection/config":                             {"GET", "PUT"},
		"/api/enrollment/mode":                               {"GET", "PUT"},
		"/api/settings/enrollment_mode":                      {"GET", "PUT"},
		"/api/panel/settings/security":                       {"GET", "PUT"},
		"/api/panel/notices/first_start_snooze/ack":          {"POST"},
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
		t.Fatalf("first_start.js endpoint literals drifted\nfound:    %v\nexpected: %v", foundList, expectedList)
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
	// The wizard reuses the generic Deployment Center routes; no route may be
	// dedicated to first-start.
	for _, entry := range entries {
		if strings.Contains(entry.Path, "first-start") {
			t.Errorf("first-start must not add dedicated routes: %s", entry.Pattern)
		}
	}
}

func firstStartPatternMatches(pattern, path string) bool {
	patternSegments := strings.Split(strings.Trim(pattern, "/"), "/")
	pathSegments := strings.Split(strings.Trim(path, "/"), "/")
	for i, segment := range patternSegments {
		if strings.HasPrefix(segment, "{") && strings.HasSuffix(segment, "}") {
			if strings.HasSuffix(segment, "...}") {
				return true
			}
			if i >= len(pathSegments) {
				return false
			}
			continue
		}
		if i >= len(pathSegments) || segment != pathSegments[i] {
			return false
		}
	}
	return len(patternSegments) == len(pathSegments)
}
