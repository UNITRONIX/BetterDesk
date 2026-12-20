package db

// Regression coverage for issue #569: -migrate-sqlite-auth aborted with
// "copy legacy table device_folder_assignments: conflicting row with the same
// primary key" because the same device existed in both databases with a
// different folder_id after being moved in the panel.

import (
	"database/sql"
	"path/filepath"
	"testing"
)

func TestConsolidateSQLiteAuthMergesDeviceFolderAssignments(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "db_v2.sqlite3")
	legacy := filepath.Join(dir, "auth.db")
	seedTargetDB(t, target)

	targetDB, err := OpenSQLite(target)
	if err != nil {
		t.Fatal(err)
	}
	// Target has device A in folder 2 and device B in folder 1.
	if _, err := targetDB.db.Exec(`
		PRAGMA foreign_keys=OFF;
		CREATE TABLE IF NOT EXISTS folders (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			name TEXT NOT NULL,
			color TEXT DEFAULT '#6366f1',
			icon TEXT DEFAULT 'folder',
			sort_order INTEGER DEFAULT 0,
			created_at TEXT DEFAULT (datetime('now'))
		);
		CREATE TABLE IF NOT EXISTS device_folder_assignments (
			device_id TEXT PRIMARY KEY NOT NULL,
			folder_id INTEGER NOT NULL,
			assigned_at TEXT DEFAULT (datetime('now')),
			FOREIGN KEY (folder_id) REFERENCES folders(id) ON DELETE CASCADE
		);
		INSERT INTO folders (id, name) VALUES (1, 'Folder A'), (2, 'Folder B');
		INSERT INTO users (id, username, password_hash, role)
			VALUES (1, 'admin', 'shared-hash', 'admin');
		INSERT INTO device_folder_assignments (device_id, folder_id) VALUES ('dev-A', 2);
		INSERT INTO device_folder_assignments (device_id, folder_id) VALUES ('dev-B', 1);
	`); err != nil {
		t.Fatal(err)
	}
	targetDB.Close()

	writeLegacyDB(t, legacy, `
		CREATE TABLE users (
			id INTEGER PRIMARY KEY, username TEXT UNIQUE NOT NULL, password_hash TEXT NOT NULL,
			role TEXT NOT NULL, totp_secret TEXT DEFAULT '', totp_enabled INTEGER DEFAULT 0,
			preferred_language TEXT DEFAULT '', email TEXT DEFAULT ''
		);
		INSERT INTO users (id, username, password_hash, role)
			VALUES (1, 'admin', 'shared-hash', 'admin');
		CREATE TABLE device_folder_assignments (
			device_id TEXT PRIMARY KEY NOT NULL,
			folder_id INTEGER NOT NULL,
			assigned_at TEXT DEFAULT (datetime('now')),
			FOREIGN KEY (folder_id) REFERENCES folders(id) ON DELETE CASCADE
		);
		-- No folders table in legacy: device_folder_assignments is handled
		-- separately and does not need folder rows to be copied.
		-- dev-A is in folder 1 in legacy but folder 2 in target (moved in panel)
		INSERT INTO device_folder_assignments (device_id, folder_id) VALUES ('dev-A', 1);
		-- dev-C is console-only
		INSERT INTO device_folder_assignments (device_id, folder_id) VALUES ('dev-C', 1);
	`)

	_, err = ConsolidateSQLiteAuth(SQLiteAuthConsolidationOptions{
		DBPath: target, AuthDBPath: legacy, BackupDir: filepath.Join(dir, "backups"),
	})
	if err != nil {
		t.Fatalf("device_folder_assignments conflict must not abort consolidation: %v", err)
	}

	check, err := sql.Open("sqlite", target)
	if err != nil {
		t.Fatal(err)
	}
	defer check.Close()

	// dev-A must keep the target's folder_id (2), not the legacy one (1).
	var folderA int
	if err := check.QueryRow(`SELECT folder_id FROM device_folder_assignments WHERE device_id = 'dev-A'`).Scan(&folderA); err != nil {
		t.Fatal(err)
	}
	if folderA != 2 {
		t.Fatalf("dev-A folder_id = %d, want 2 (target wins)", folderA)
	}

	// dev-B must still be in folder 1 from the target.
	var folderB int
	if err := check.QueryRow(`SELECT folder_id FROM device_folder_assignments WHERE device_id = 'dev-B'`).Scan(&folderB); err != nil {
		t.Fatal(err)
	}
	if folderB != 1 {
		t.Fatalf("dev-B folder_id = %d, want 1 (target preserved)", folderB)
	}

	// dev-C must be inserted from legacy.
	var folderC int
	if err := check.QueryRow(`SELECT folder_id FROM device_folder_assignments WHERE device_id = 'dev-C'`).Scan(&folderC); err != nil {
		t.Fatal(err)
	}
	if folderC != 1 {
		t.Fatalf("dev-C folder_id = %d, want 1 (legacy appended)", folderC)
	}

	// Total should be 3 (dev-A, dev-B, dev-C).
	var total int
	if err := check.QueryRow(`SELECT COUNT(*) FROM device_folder_assignments`).Scan(&total); err != nil {
		t.Fatal(err)
	}
	if total != 3 {
		t.Fatalf("device_folder_assignments rows = %d, want 3", total)
	}
}