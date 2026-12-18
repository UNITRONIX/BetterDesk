package db

// Regression coverage for issue #569: -migrate-sqlite-auth aborted with
// "copy legacy table audit_log: conflicting row with the same primary key"
// because both auth.db and the target number their audit rows from 1.

import (
	"database/sql"
	"path/filepath"
	"testing"
)

func TestConsolidateSQLiteAuthMergesAuditLogPrimaryKeyCollisions(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "db_v2.sqlite3")
	legacy := filepath.Join(dir, "auth.db")
	seedTargetDB(t, target)

	// Target has its own audit trail: a Go event at id 1 and an event at id 2
	// that also exists in the console database. The console has a different
	// event at id 1 and a console-only event at id 5.
	targetDB, err := OpenSQLite(target)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := targetDB.db.Exec(`
		PRAGMA foreign_keys=OFF;
		CREATE TABLE IF NOT EXISTS audit_log (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			user_id INTEGER REFERENCES users(id),
			action TEXT NOT NULL DEFAULT '',
			details TEXT DEFAULT '',
			ip_address TEXT DEFAULT '',
			created_at TEXT DEFAULT (datetime('now'))
		);
		INSERT INTO users (id, username, password_hash, role)
			VALUES (1, 'admin', 'shared-hash', 'admin');
		INSERT INTO audit_log (id, user_id, action, details, ip_address, created_at)
			VALUES (1, 1, 'go-login', 'server', '', '2026-12-01 10:00:00');
		INSERT INTO audit_log (id, user_id, action, details, ip_address, created_at)
			VALUES (2, 1, 'shared-event', 'both', '', '2026-12-02 10:00:00');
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
		CREATE TABLE audit_log (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			user_id INTEGER,
			action TEXT NOT NULL,
			details TEXT,
			ip_address TEXT,
			created_at TEXT DEFAULT (datetime('now'))
		);
		INSERT INTO audit_log (id, user_id, action, details, ip_address, created_at)
			VALUES (1, 1, 'console-login', 'panel', '10.0.0.5', '2026-12-03 10:00:00');
		INSERT INTO audit_log (id, user_id, action, details, ip_address, created_at)
			VALUES (2, 1, 'shared-event', 'both', '', '2026-12-02 10:00:00');
		INSERT INTO audit_log (id, user_id, action, details, ip_address, created_at)
			VALUES (5, 1, 'console-only', 'panel', '10.0.0.5', '2026-12-04 10:00:00');
	`)

	report, err := ConsolidateSQLiteAuth(SQLiteAuthConsolidationOptions{
		DBPath: target, AuthDBPath: legacy, BackupDir: filepath.Join(dir, "backups"),
	})
	if err != nil {
		t.Fatalf("audit_log primary key collision must not abort consolidation: %v", err)
	}
	if !containsString(report.TablesCopied, "audit_log") {
		t.Fatalf("audit_log should be reported as merged: %v", report.TablesCopied)
	}

	check, err := sql.Open("sqlite", target)
	if err != nil {
		t.Fatal(err)
	}
	defer check.Close()

	var total int
	if err := check.QueryRow(`SELECT COUNT(*) FROM audit_log`).Scan(&total); err != nil {
		t.Fatal(err)
	}
	if total != 4 {
		t.Fatalf("audit_log rows = %d, want 4 (every event from both databases once)", total)
	}
	for action, want := range map[string]int{
		"go-login":      1,
		"shared-event":  1,
		"console-login": 1,
		"console-only":  1,
	} {
		var count int
		if err := check.QueryRow(`SELECT COUNT(*) FROM audit_log WHERE action = ?`, action).Scan(&count); err != nil {
			t.Fatal(err)
		}
		if count != want {
			t.Fatalf("audit_log action %q count = %d, want %d", action, count, want)
		}
	}

	// The target row at id 1 is untouched and the free legacy id 5 is preserved.
	var action string
	if err := check.QueryRow(`SELECT action FROM audit_log WHERE id = 1`).Scan(&action); err != nil {
		t.Fatal(err)
	}
	if action != "go-login" {
		t.Fatalf("audit_log id 1 = %q, want the target event", action)
	}
	if err := check.QueryRow(`SELECT action FROM audit_log WHERE id = 5`).Scan(&action); err != nil {
		t.Fatal(err)
	}
	if action != "console-only" {
		t.Fatalf("audit_log id 5 = %q, want the console event", action)
	}
}
