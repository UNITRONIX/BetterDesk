package db

import (
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func testDeploymentCenterStore(t *testing.T, store DeploymentStore) {
	t.Helper()

	if got, err := store.GetDeploymentWizardCompletion("security"); err != nil || got != nil {
		t.Fatalf("initial completion = %+v, err=%v", got, err)
	}
	completedAt := time.Now().UTC().Truncate(time.Second)
	if err := store.CompleteDeploymentWizard(&DeploymentWizardCompletion{
		WizardID: "security", Version: "1", CompletedBy: "admin", CompletedAt: completedAt,
	}); err != nil {
		t.Fatalf("complete wizard: %v", err)
	}
	got, err := store.GetDeploymentWizardCompletion("security")
	if err != nil || got == nil {
		t.Fatalf("get completion: %+v, %v", got, err)
	}
	if got.Version != "1" || got.CompletedBy != "admin" || !got.CompletedAt.Equal(completedAt) {
		t.Fatalf("completion = %+v", got)
	}
	if err := store.CompleteDeploymentWizard(&DeploymentWizardCompletion{
		WizardID: "email", Version: "1", CompletedBy: "operator", CompletedAt: completedAt.Add(time.Minute),
	}); err != nil {
		t.Fatalf("complete second wizard: %v", err)
	}
	completions, err := store.ListDeploymentWizardCompletions()
	if err != nil || len(completions) != 2 {
		t.Fatalf("list completions = %d, %v", len(completions), err)
	}

	updatedAt := time.Now().UTC().Truncate(time.Second)
	if err := store.SaveDeploymentWizardDraft(&DeploymentWizardDraft{
		UserID: 7, WizardID: "email", Payload: `{"smtp_host":"mail.example.test"}`, UpdatedAt: updatedAt,
	}); err != nil {
		t.Fatalf("save draft: %v", err)
	}
	draft, err := store.GetDeploymentWizardDraft(7, "email")
	if err != nil || draft == nil {
		t.Fatalf("get draft: %+v, %v", draft, err)
	}
	if draft.Payload != `{"smtp_host":"mail.example.test"}` || !draft.UpdatedAt.Equal(updatedAt) {
		t.Fatalf("draft = %+v", draft)
	}
	if err := store.SaveDeploymentWizardDraft(&DeploymentWizardDraft{
		UserID: 7, WizardID: "email", Payload: `{"smtp_host":"smtp.example.test"}`, UpdatedAt: updatedAt.Add(time.Minute),
	}); err != nil {
		t.Fatalf("upsert draft: %v", err)
	}
	draft, err = store.GetDeploymentWizardDraft(7, "email")
	if err != nil || draft == nil || draft.Payload != `{"smtp_host":"smtp.example.test"}` {
		t.Fatalf("updated draft = %+v, %v", draft, err)
	}
	if other, err := store.GetDeploymentWizardDraft(8, "email"); err != nil || other != nil {
		t.Fatalf("other user's draft = %+v, %v", other, err)
	}
	if err := store.DeleteDeploymentWizardDraft(7, "email"); err != nil {
		t.Fatalf("delete draft: %v", err)
	}
	if draft, err := store.GetDeploymentWizardDraft(7, "email"); err != nil || draft != nil {
		t.Fatalf("deleted draft = %+v, %v", draft, err)
	}

	if err := store.SetPanelNavPrefs(7, []string{"/settings", "/devices", "/devices"}); err != nil {
		t.Fatalf("set nav prefs: %v", err)
	}
	pages, err := store.ListPanelNavPrefs(7)
	if err != nil || len(pages) != 2 || pages[0] != "/devices" || pages[1] != "/settings" {
		t.Fatalf("nav prefs = %v, %v", pages, err)
	}
	if err := store.SetPanelNavPrefs(7, []string{"/chat"}); err != nil {
		t.Fatalf("replace nav prefs: %v", err)
	}
	pages, err = store.ListPanelNavPrefs(7)
	if err != nil || len(pages) != 1 || pages[0] != "/chat" {
		t.Fatalf("replaced nav prefs = %v, %v", pages, err)
	}
	if other, err := store.ListPanelNavPrefs(8); err != nil || len(other) != 0 {
		t.Fatalf("other user's nav prefs = %v, %v", other, err)
	}
	if err := store.SetPanelNavPrefs(7, nil); err != nil {
		t.Fatalf("clear nav prefs: %v", err)
	}
	if pages, err = store.ListPanelNavPrefs(7); err != nil || len(pages) != 0 {
		t.Fatalf("cleared nav prefs = %v, %v", pages, err)
	}

	if err := store.AcknowledgePanelNotice("deployment_center_v1", 7, time.Now().UTC()); err != nil {
		t.Fatalf("ack notice: %v", err)
	}
	if err := store.AcknowledgePanelNotice("deployment_center_v1", 7, time.Now().UTC()); err != nil {
		t.Fatalf("repeat ack notice: %v", err)
	}
	acks, err := store.ListPanelNoticeAcks(7)
	if err != nil || len(acks) != 1 || acks[0] != "deployment_center_v1" {
		t.Fatalf("notice acks = %v, %v", acks, err)
	}
	if other, err := store.ListPanelNoticeAcks(8); err != nil || len(other) != 0 {
		t.Fatalf("other user's notice acks = %v, %v", other, err)
	}
}

func TestDeploymentCenterSQLiteNewDatabase(t *testing.T) {
	database, err := OpenSQLite(filepath.Join(t.TempDir(), "deployment.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	if err := database.Migrate(); err != nil {
		t.Fatal(err)
	}
	testDeploymentCenterStore(t, database)
	if err := database.Migrate(); err != nil {
		t.Fatalf("repeat migration: %v", err)
	}
	completion, err := database.GetDeploymentWizardCompletion("security")
	if err != nil || completion == nil || completion.CompletedBy != "admin" {
		t.Fatalf("completion lost after repeat migration: %+v, %v", completion, err)
	}
}

func TestDeploymentCenterSQLiteUpgradePath(t *testing.T) {
	database, err := OpenSQLite(filepath.Join(t.TempDir(), "upgrade.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })

	// Simulate a pre-P1 database: old go_console_sessions table without the
	// elevation column and none of the Deployment Center tables.
	if _, err := database.db.Exec(`CREATE TABLE go_console_sessions (
		id TEXT PRIMARY KEY,
		username TEXT NOT NULL,
		role TEXT NOT NULL DEFAULT '',
		csrf TEXT NOT NULL,
		created_at TEXT NOT NULL,
		last_seen TEXT NOT NULL,
		expires_at TEXT NOT NULL,
		ip TEXT DEFAULT '',
		user_agent TEXT DEFAULT ''
	)`); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	if _, err := database.db.Exec(`
		INSERT INTO go_console_sessions (id, username, role, csrf, created_at, last_seen, expires_at, ip, user_agent)
		VALUES ('legacy-session', 'admin', 'admin', 'csrf', ?, ?, ?, '127.0.0.1', 'legacy')`,
		formatPanelSessionTime(now), formatPanelSessionTime(now), formatPanelSessionTime(now.Add(time.Hour))); err != nil {
		t.Fatal(err)
	}

	if err := database.Migrate(); err != nil {
		t.Fatalf("upgrade migration failed: %v", err)
	}
	if !database.hasColumn("go_console_sessions", "elevated_until") {
		t.Fatal("upgrade did not add go_console_sessions.elevated_until")
	}
	for _, table := range []string{"deployment_wizard_state", "deployment_wizard_drafts", "panel_nav_prefs", "panel_notice_acks"} {
		var count int
		if err := database.db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = ?`, table).Scan(&count); err != nil || count != 1 {
			t.Fatalf("upgrade did not create table %s: count=%d err=%v", table, count, err)
		}
	}
	session, err := database.GetPanelSession("legacy-session")
	if err != nil || session == nil {
		t.Fatalf("legacy session lost after upgrade: %+v, %v", session, err)
	}
	if !session.ElevatedUntil.IsZero() {
		t.Fatalf("legacy session unexpectedly elevated: %v", session.ElevatedUntil)
	}
	elevatedUntil := now.Add(5 * time.Minute).Truncate(time.Second)
	if err := database.SetPanelSessionElevation("legacy-session", elevatedUntil); err != nil {
		t.Fatal(err)
	}
	session, err = database.GetPanelSession("legacy-session")
	if err != nil || session == nil || !session.ElevatedUntil.Equal(elevatedUntil) {
		t.Fatalf("elevated session = %+v, %v", session, err)
	}
	testDeploymentCenterStore(t, database)
}

func testPostgresIsolatedSchema(t *testing.T, name string) (*PostgresDB, func()) {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("BETTERDESK_TEST_POSTGRES_DSN"))
	if dsn == "" {
		t.Skip("BETTERDESK_TEST_POSTGRES_DSN is not set")
	}
	admin, err := OpenPostgres(dsn)
	if err != nil {
		t.Fatal(err)
	}
	schema := "deployment_test_" + strings.ToLower(name)
	if _, err := admin.pool.Exec(admin.ctx, `DROP SCHEMA IF EXISTS "`+schema+`" CASCADE`); err != nil {
		admin.Close()
		t.Fatal(err)
	}
	if _, err := admin.pool.Exec(admin.ctx, `CREATE SCHEMA "`+schema+`"`); err != nil {
		admin.Close()
		t.Fatal(err)
	}
	isolatedDSN := dsn
	if parsed, err := url.Parse(dsn); err == nil {
		query := parsed.Query()
		query.Set("search_path", schema)
		parsed.RawQuery = query.Encode()
		isolatedDSN = parsed.String()
	} else if strings.Contains(dsn, "?") {
		isolatedDSN = dsn + "&search_path=" + schema
	} else {
		isolatedDSN = dsn + "?search_path=" + schema
	}
	isolated, err := OpenPostgres(isolatedDSN)
	if err != nil {
		_, _ = admin.pool.Exec(admin.ctx, `DROP SCHEMA IF EXISTS "`+schema+`" CASCADE`)
		admin.Close()
		t.Fatalf("open isolated schema %s: %v", schema, err)
	}
	cleanup := func() {
		_ = isolated.Close()
		_, _ = admin.pool.Exec(admin.ctx, `DROP SCHEMA IF EXISTS "`+schema+`" CASCADE`)
		_ = admin.Close()
	}
	return isolated, cleanup
}

func TestDeploymentCenterPostgresNewDatabase(t *testing.T) {
	database, cleanup := testPostgresIsolatedSchema(t, "new_db")
	t.Cleanup(cleanup)
	if err := database.Migrate(); err != nil {
		t.Fatal(err)
	}
	testDeploymentCenterStore(t, database)
	if err := database.Migrate(); err != nil {
		t.Fatalf("repeat migration: %v", err)
	}
	completion, err := database.GetDeploymentWizardCompletion("security")
	if err != nil || completion == nil || completion.CompletedBy != "admin" {
		t.Fatalf("completion lost after repeat migration: %+v, %v", completion, err)
	}
}

func TestDeploymentCenterPostgresUpgradePath(t *testing.T) {
	database, cleanup := testPostgresIsolatedSchema(t, "upgrade")
	t.Cleanup(cleanup)

	var exists bool
	if err := database.pool.QueryRow(database.ctx,
		`SELECT EXISTS (SELECT 1 FROM information_schema.tables WHERE table_schema = current_schema() AND table_name = 'deployment_wizard_state')`).Scan(&exists); err != nil {
		t.Fatal(err)
	}
	if exists {
		t.Fatal("isolated schema is not empty")
	}
	if _, err := database.pool.Exec(database.ctx, `CREATE TABLE go_console_sessions (
		id TEXT PRIMARY KEY,
		username TEXT NOT NULL,
		role TEXT NOT NULL DEFAULT '',
		csrf TEXT NOT NULL,
		created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
		last_seen TIMESTAMPTZ NOT NULL DEFAULT NOW(),
		expires_at TIMESTAMPTZ NOT NULL,
		ip TEXT NOT NULL DEFAULT '',
		user_agent TEXT NOT NULL DEFAULT ''
	)`); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	if _, err := database.pool.Exec(database.ctx, `
		INSERT INTO go_console_sessions (id, username, role, csrf, created_at, last_seen, expires_at, ip, user_agent)
		VALUES ('legacy-session', 'admin', 'admin', 'csrf', $1, $1, $2, '127.0.0.1', 'legacy')`,
		now, now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := database.Migrate(); err != nil {
		t.Fatalf("upgrade migration failed: %v", err)
	}
	if err := database.pool.QueryRow(database.ctx, `
		SELECT EXISTS (
			SELECT 1 FROM information_schema.columns
			WHERE table_schema = current_schema() AND table_name = 'go_console_sessions' AND column_name = 'elevated_until'
		)`).Scan(&exists); err != nil || !exists {
		t.Fatalf("upgrade did not add elevated_until: exists=%v err=%v", exists, err)
	}
	for _, table := range []string{"deployment_wizard_state", "deployment_wizard_drafts", "panel_nav_prefs", "panel_notice_acks"} {
		if err := database.pool.QueryRow(database.ctx, `
			SELECT EXISTS (
				SELECT 1 FROM information_schema.tables
				WHERE table_schema = current_schema() AND table_name = $1
			)`, table).Scan(&exists); err != nil || !exists {
			t.Fatalf("upgrade did not create table %s: exists=%v err=%v", table, exists, err)
		}
	}
	session, err := database.GetPanelSession("legacy-session")
	if err != nil || session == nil {
		t.Fatalf("legacy session lost after upgrade: %+v, %v", session, err)
	}
	if !session.ElevatedUntil.IsZero() {
		t.Fatalf("legacy session unexpectedly elevated: %v", session.ElevatedUntil)
	}
	elevatedUntil := now.Add(5 * time.Minute).Truncate(time.Second)
	if err := database.SetPanelSessionElevation("legacy-session", elevatedUntil); err != nil {
		t.Fatal(err)
	}
	session, err = database.GetPanelSession("legacy-session")
	if err != nil || session == nil || !session.ElevatedUntil.Equal(elevatedUntil) {
		t.Fatalf("elevated session = %+v, %v", session, err)
	}
	testDeploymentCenterStore(t, database)
}
