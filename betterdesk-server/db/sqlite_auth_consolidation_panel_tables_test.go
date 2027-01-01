package db

// Regression coverage for issue #569: -migrate-sqlite-auth aborted with
// "copy legacy table device_groups: conflicting row with the same primary
// key" because the Node console (auth.db) and the Go console (db_v2.sqlite3)
// numbered their panel groups, folders, strategies and access state
// independently. Those tables are merged by natural key now.

import (
	"database/sql"
	"path/filepath"
	"testing"
)

func TestConsolidateSQLiteAuthMergesPanelGroups(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "db_v2.sqlite3")
	legacy := filepath.Join(dir, "auth.db")
	seedTargetDB(t, target)

	targetDB, err := OpenSQLite(target)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := targetDB.db.Exec(`
		INSERT INTO users (id, username, password_hash, role)
			VALUES (1, 'admin', 'shared-hash', 'admin');
		INSERT INTO user_groups (id, guid, name) VALUES
			(1, 'ug-target', 'Target Group'),
			(2, 'ug-shared', 'Shared Target');
		INSERT INTO device_groups (id, guid, name) VALUES
			(1, 'dg-target', 'Target Devices'),
			(2, 'dg-shared', 'Shared Target');
		INSERT INTO device_group_members (device_group_id, peer_id) VALUES
			(1, 'peer-target'),
			(2, 'peer-dup');
		INSERT INTO device_group_user_access (device_group_id, user_id) VALUES (1, 1);
		INSERT INTO device_group_user_group_access (device_group_id, user_group_id) VALUES (1, 1);
	`); err != nil {
		t.Fatal(err)
	}
	targetDB.Close()

	writeLegacyDB(t, legacy, `
		CREATE TABLE users (
			id INTEGER PRIMARY KEY, username TEXT UNIQUE NOT NULL, password_hash TEXT NOT NULL,
			role TEXT NOT NULL, totp_secret TEXT DEFAULT '', totp_enabled INTEGER DEFAULT 0
		);
		INSERT INTO users (id, username, password_hash, role)
			VALUES (1, 'admin', 'shared-hash', 'admin');
		CREATE TABLE user_groups (
			id INTEGER PRIMARY KEY AUTOINCREMENT, guid TEXT UNIQUE NOT NULL, name TEXT NOT NULL,
			note TEXT DEFAULT '', team_id TEXT DEFAULT '', created_at TEXT DEFAULT (datetime('now'))
		);
		CREATE TABLE user_group_members (
			user_group_id INTEGER NOT NULL, user_id INTEGER NOT NULL,
			created_at TEXT DEFAULT (datetime('now')), PRIMARY KEY (user_group_id, user_id)
		);
		CREATE TABLE device_groups (
			id INTEGER PRIMARY KEY AUTOINCREMENT, guid TEXT UNIQUE NOT NULL, name TEXT NOT NULL,
			note TEXT DEFAULT '', team_id TEXT DEFAULT '', source_type TEXT DEFAULT 'manual',
			tag_filter TEXT DEFAULT '', created_at TEXT DEFAULT (datetime('now'))
		);
		CREATE TABLE device_group_members (
			device_group_id INTEGER NOT NULL, peer_id TEXT NOT NULL,
			created_at TEXT DEFAULT (datetime('now')), PRIMARY KEY (device_group_id, peer_id)
		);
		CREATE TABLE device_group_user_access (
			device_group_id INTEGER NOT NULL, user_id INTEGER NOT NULL,
			created_at TEXT DEFAULT (datetime('now')), PRIMARY KEY (device_group_id, user_id)
		);
		CREATE TABLE device_group_user_group_access (
			device_group_id INTEGER NOT NULL, user_group_id INTEGER NOT NULL,
			created_at TEXT DEFAULT (datetime('now')), PRIMARY KEY (device_group_id, user_group_id)
		);
		INSERT INTO user_groups (id, guid, name) VALUES
			(1, 'ug-legacy', 'Ops'),
			(2, 'ug-shared', 'Shared Legacy');
		INSERT INTO user_group_members (user_group_id, user_id) VALUES (1, 1);
		INSERT INTO device_groups (id, guid, name) VALUES
			(1, 'dg-shared', 'Shared Legacy'),
			(2, 'dg-legacy', 'Legacy Devices');
		INSERT INTO device_group_members (device_group_id, peer_id) VALUES
			(1, 'peer-x'),
			(1, 'peer-dup'),
			(2, 'peer-legacy');
		INSERT INTO device_group_user_access (device_group_id, user_id) VALUES (1, 1);
		INSERT INTO device_group_user_group_access (device_group_id, user_group_id) VALUES
			(1, 1),
			(2, 2);
	`)

	if _, err := ConsolidateSQLiteAuth(SQLiteAuthConsolidationOptions{
		DBPath: target, AuthDBPath: legacy, DryRun: true,
	}); err != nil {
		t.Fatalf("dry run must succeed for a device_groups id collision: %v", err)
	}

	report, err := ConsolidateSQLiteAuth(SQLiteAuthConsolidationOptions{
		DBPath: target, AuthDBPath: legacy, BackupDir: filepath.Join(dir, "backups"),
	})
	if err != nil {
		t.Fatalf("device_groups id collision must not abort consolidation: %v", err)
	}
	if !containsString(report.TablesCopied, "device_groups") {
		t.Fatalf("device_groups should be reported as merged: %v", report.TablesCopied)
	}

	check, err := sql.Open("sqlite", target)
	if err != nil {
		t.Fatal(err)
	}
	defer check.Close()

	groupID := func(guid string) int64 {
		t.Helper()
		var id int64
		if err := check.QueryRow(`SELECT id FROM device_groups WHERE guid = ?`, guid).Scan(&id); err != nil {
			t.Fatalf("device group %q missing: %v", guid, err)
		}
		return id
	}
	sharedID := groupID("dg-shared")
	if sharedID != 2 {
		t.Fatalf("shared device group id = %d, want target id 2", sharedID)
	}
	legacyID := groupID("dg-legacy")
	if legacyID == 1 || legacyID == 2 {
		t.Fatalf("legacy device group should get a new id, got %d", legacyID)
	}
	var sharedName string
	if err := check.QueryRow(`SELECT name FROM device_groups WHERE guid = 'dg-shared'`).Scan(&sharedName); err != nil {
		t.Fatal(err)
	}
	if sharedName != "Shared Target" {
		t.Fatalf("shared device group name = %q, want target value", sharedName)
	}

	var sharedMembers int
	if err := check.QueryRow(
		`SELECT COUNT(*) FROM device_group_members WHERE device_group_id = ? AND peer_id IN ('peer-dup', 'peer-x')`, sharedID,
	).Scan(&sharedMembers); err != nil {
		t.Fatal(err)
	}
	if sharedMembers != 2 {
		t.Fatalf("shared device group members = %d, want target peer-dup plus legacy peer-x", sharedMembers)
	}
	var legacyMembers int
	if err := check.QueryRow(
		`SELECT COUNT(*) FROM device_group_members WHERE device_group_id = ? AND peer_id = 'peer-legacy'`, legacyID,
	).Scan(&legacyMembers); err != nil {
		t.Fatal(err)
	}
	if legacyMembers != 1 {
		t.Fatal("legacy device group member was not remapped to the new group id")
	}

	var access int
	if err := check.QueryRow(
		`SELECT COUNT(*) FROM device_group_user_access WHERE device_group_id = ? AND user_id = 1`, sharedID,
	).Scan(&access); err != nil {
		t.Fatal(err)
	}
	if access != 1 {
		t.Fatal("legacy ACL row was not remapped to the target device group id")
	}

	userGroupID := func(guid string) int64 {
		t.Helper()
		var id int64
		if err := check.QueryRow(`SELECT id FROM user_groups WHERE guid = ?`, guid).Scan(&id); err != nil {
			t.Fatalf("user group %q missing: %v", guid, err)
		}
		return id
	}
	legacyUserGroupID := userGroupID("ug-legacy")
	if legacyUserGroupID == 1 || legacyUserGroupID == 2 {
		t.Fatalf("legacy user group should get a new id, got %d", legacyUserGroupID)
	}
	var groupAccess int
	if err := check.QueryRow(
		`SELECT COUNT(*) FROM device_group_user_group_access WHERE device_group_id = ? AND user_group_id = ?`,
		sharedID, legacyUserGroupID,
	).Scan(&groupAccess); err != nil {
		t.Fatal(err)
	}
	if groupAccess != 1 {
		t.Fatal("legacy user-group ACL row was not remapped through both id maps")
	}
	var groupMembers int
	if err := check.QueryRow(
		`SELECT COUNT(*) FROM user_group_members WHERE user_group_id = ? AND user_id = 1`, legacyUserGroupID,
	).Scan(&groupMembers); err != nil {
		t.Fatal(err)
	}
	if groupMembers != 1 {
		t.Fatal("legacy user group member was not remapped to the new user group id")
	}
}

func TestConsolidateSQLiteAuthMergesFoldersStrategiesAndAccessState(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "db_v2.sqlite3")
	legacy := filepath.Join(dir, "auth.db")
	seedTargetDB(t, target)

	targetDB, err := OpenSQLite(target)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := targetDB.db.Exec(`
		INSERT INTO users (id, username, password_hash, role)
			VALUES (1, 'admin', 'shared-hash', 'admin');
		INSERT INTO folders (id, name) VALUES (1, 'Default'), (2, 'Clients');
		INSERT INTO device_folder_assignments (device_id, folder_id) VALUES ('dev-A', 1);
		INSERT INTO strategies (id, guid, name) VALUES (1, 's-target', 'Target Strategy');
		INSERT INTO strategy_assignments (id, target_type, target_key, strategy_guid)
			VALUES (1, 'device', 'dev-1', 's-target');
		INSERT INTO panel_access_policies (subject_type, subject_id, resource_key, access_level, updated_at)
			VALUES ('user', '1', 'devices', 'write', '2026-01-01 00:00:00');
		INSERT INTO migration_notice_acknowledgements (version, user_id, acknowledged_at)
			VALUES ('next_accounts_v2', 1, '2026-01-01 00:00:00');
		INSERT INTO role_permissions (id, role, permission, granted)
			VALUES (1, 'user', 'device.view', 0);
		INSERT INTO user_peer_grants (user_id, peer_id, granted_at)
			VALUES (1, 'peer-1', '2026-01-01 00:00:00');
	`); err != nil {
		t.Fatal(err)
	}
	targetDB.Close()

	writeLegacyDB(t, legacy, `
		CREATE TABLE users (
			id INTEGER PRIMARY KEY, username TEXT UNIQUE NOT NULL, password_hash TEXT NOT NULL,
			role TEXT NOT NULL, totp_secret TEXT DEFAULT '', totp_enabled INTEGER DEFAULT 0
		);
		INSERT INTO users (id, username, password_hash, role)
			VALUES (1, 'admin', 'shared-hash', 'admin');
		CREATE TABLE folders (
			id INTEGER PRIMARY KEY AUTOINCREMENT, name TEXT NOT NULL,
			color TEXT DEFAULT '#6366f1', icon TEXT DEFAULT 'folder',
			sort_order INTEGER DEFAULT 0, created_at TEXT DEFAULT (datetime('now'))
		);
		CREATE TABLE device_folder_assignments (
			device_id TEXT PRIMARY KEY NOT NULL, folder_id INTEGER NOT NULL,
			assigned_at TEXT DEFAULT (datetime('now'))
		);
		CREATE TABLE strategies (
			id INTEGER PRIMARY KEY AUTOINCREMENT, guid TEXT UNIQUE NOT NULL, name TEXT NOT NULL,
			user_group_guid TEXT DEFAULT '', device_group_guid TEXT DEFAULT '',
			enabled INTEGER DEFAULT 1, permissions TEXT DEFAULT '{}',
			created_at TEXT DEFAULT (datetime('now')), updated_at TEXT DEFAULT (datetime('now'))
		);
		CREATE TABLE strategy_assignments (
			id INTEGER PRIMARY KEY AUTOINCREMENT, target_type TEXT NOT NULL, target_key TEXT NOT NULL,
			strategy_guid TEXT NOT NULL DEFAULT '', updated_at TEXT DEFAULT (datetime('now')),
			UNIQUE(target_type, target_key)
		);
		CREATE TABLE panel_access_policies (
			subject_type TEXT NOT NULL, subject_id TEXT NOT NULL, resource_key TEXT NOT NULL,
			access_level TEXT NOT NULL DEFAULT 'none', updated_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
			PRIMARY KEY (subject_type, subject_id, resource_key)
		);
		CREATE TABLE migration_notice_acknowledgements (
			version TEXT NOT NULL, user_id INTEGER NOT NULL,
			acknowledged_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
			PRIMARY KEY (version, user_id)
		);
		CREATE TABLE role_permissions (
			id INTEGER PRIMARY KEY AUTOINCREMENT, role TEXT NOT NULL, permission TEXT NOT NULL,
			granted INTEGER NOT NULL DEFAULT 1, UNIQUE(role, permission)
		);
		CREATE TABLE user_peer_grants (
			user_id INTEGER NOT NULL, peer_id TEXT NOT NULL,
			granted_at TEXT DEFAULT (datetime('now')), PRIMARY KEY (user_id, peer_id)
		);
		INSERT INTO folders (id, name) VALUES (1, 'Clients'), (2, 'Support');
		INSERT INTO device_folder_assignments (device_id, folder_id) VALUES
			('dev-A', 1), ('dev-B', 2);
		INSERT INTO strategies (id, guid, name) VALUES
			(1, 's-legacy', 'Legacy Strategy'),
			(2, 's-target', 'Duplicate Strategy');
		INSERT INTO strategy_assignments (id, target_type, target_key, strategy_guid) VALUES
			(1, 'device', 'dev-1', 's-legacy'),
			(2, 'group', 'grp-1', 's-legacy');
		INSERT INTO panel_access_policies (subject_type, subject_id, resource_key, access_level, updated_at) VALUES
			('user', '1', 'devices', 'read', '2026-02-02 00:00:00'),
			('user', '2', 'devices', 'read', '2026-02-02 00:00:00');
		INSERT INTO migration_notice_acknowledgements (version, user_id, acknowledged_at) VALUES
			('next_accounts_v2', 1, '2026-02-02 00:00:00'),
			('next_accounts_v2', 2, '2026-02-02 00:00:00');
		INSERT INTO role_permissions (id, role, permission, granted) VALUES
			(1, 'user', 'device.view', 1),
			(2, 'user', 'device.delete', 1);
		INSERT INTO user_peer_grants (user_id, peer_id, granted_at) VALUES
			(1, 'peer-1', '2026-02-02 00:00:00'),
			(1, 'peer-2', '2026-02-02 00:00:00');
	`)

	if _, err := ConsolidateSQLiteAuth(SQLiteAuthConsolidationOptions{
		DBPath: target, AuthDBPath: legacy, BackupDir: filepath.Join(dir, "backups"),
	}); err != nil {
		t.Fatalf("panel table collisions must not abort consolidation: %v", err)
	}

	check, err := sql.Open("sqlite", target)
	if err != nil {
		t.Fatal(err)
	}
	defer check.Close()

	folderID := func(name string) int64 {
		t.Helper()
		var id int64
		if err := check.QueryRow(`SELECT id FROM folders WHERE name = ?`, name).Scan(&id); err != nil {
			t.Fatalf("folder %q missing: %v", name, err)
		}
		return id
	}
	if clientsID := folderID("Clients"); clientsID != 2 {
		t.Fatalf("shared folder id = %d, want target id 2", clientsID)
	}
	supportID := folderID("Support")
	if supportID == 1 || supportID == 2 {
		t.Fatalf("legacy Support folder should get a new id, got %d", supportID)
	}
	var folderA, folderB int64
	if err := check.QueryRow(`SELECT folder_id FROM device_folder_assignments WHERE device_id = 'dev-A'`).Scan(&folderA); err != nil {
		t.Fatal(err)
	}
	if folderA != 1 {
		t.Fatalf("dev-A folder_id = %d, want target value 1", folderA)
	}
	if err := check.QueryRow(`SELECT folder_id FROM device_folder_assignments WHERE device_id = 'dev-B'`).Scan(&folderB); err != nil {
		t.Fatal(err)
	}
	if folderB != supportID {
		t.Fatalf("dev-B folder_id = %d, want remapped Support folder %d", folderB, supportID)
	}

	var legacyStrategyID int64
	if err := check.QueryRow(`SELECT id FROM strategies WHERE guid = 's-legacy'`).Scan(&legacyStrategyID); err != nil {
		t.Fatal(err)
	}
	if legacyStrategyID == 1 {
		t.Fatal("legacy strategy must not take over the target strategy id 1")
	}
	var targetName string
	if err := check.QueryRow(`SELECT name FROM strategies WHERE guid = 's-target'`).Scan(&targetName); err != nil {
		t.Fatal(err)
	}
	if targetName != "Target Strategy" {
		t.Fatalf("shared strategy name = %q, want target value", targetName)
	}
	var assignmentStrategy string
	if err := check.QueryRow(
		`SELECT strategy_guid FROM strategy_assignments WHERE target_type = 'device' AND target_key = 'dev-1'`,
	).Scan(&assignmentStrategy); err != nil {
		t.Fatal(err)
	}
	if assignmentStrategy != "s-target" {
		t.Fatalf("shared strategy assignment = %q, want target value", assignmentStrategy)
	}
	var newAssignments int
	if err := check.QueryRow(
		`SELECT COUNT(*) FROM strategy_assignments WHERE target_type = 'group' AND target_key = 'grp-1'`,
	).Scan(&newAssignments); err != nil {
		t.Fatal(err)
	}
	if newAssignments != 1 {
		t.Fatal("legacy-only strategy assignment was not appended")
	}

	var policyLevel string
	if err := check.QueryRow(
		`SELECT access_level FROM panel_access_policies WHERE subject_id = '1' AND resource_key = 'devices'`,
	).Scan(&policyLevel); err != nil {
		t.Fatal(err)
	}
	if policyLevel != "write" {
		t.Fatalf("shared panel access policy = %q, want target value", policyLevel)
	}
	var policies int
	if err := check.QueryRow(
		`SELECT COUNT(*) FROM panel_access_policies WHERE subject_id = '2' AND resource_key = 'devices'`,
	).Scan(&policies); err != nil {
		t.Fatal(err)
	}
	if policies != 1 {
		t.Fatal("legacy-only panel access policy was not appended")
	}

	var grant int
	if err := check.QueryRow(
		`SELECT granted FROM role_permissions WHERE role = 'user' AND permission = 'device.view'`,
	).Scan(&grant); err != nil {
		t.Fatal(err)
	}
	if grant != 0 {
		t.Fatalf("shared role permission granted = %d, want target value 0", grant)
	}
	var rolePermissions int
	if err := check.QueryRow(`SELECT COUNT(*) FROM role_permissions`).Scan(&rolePermissions); err != nil {
		t.Fatal(err)
	}
	if rolePermissions != 2 {
		t.Fatalf("role_permissions rows = %d, want 2", rolePermissions)
	}
	var peerGrants int
	if err := check.QueryRow(`SELECT COUNT(*) FROM user_peer_grants`).Scan(&peerGrants); err != nil {
		t.Fatal(err)
	}
	if peerGrants != 2 {
		t.Fatalf("user_peer_grants rows = %d, want 2", peerGrants)
	}
	var notices int
	if err := check.QueryRow(`SELECT COUNT(*) FROM migration_notice_acknowledgements`).Scan(&notices); err != nil {
		t.Fatal(err)
	}
	if notices != 2 {
		t.Fatalf("migration_notice_acknowledgements rows = %d, want 2", notices)
	}
}
