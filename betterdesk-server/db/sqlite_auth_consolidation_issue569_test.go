package db

// Regression coverage for issue #569: -migrate-sqlite-auth aborted on a role
// conflict for a shared account even with -migrate-sqlite-auth-prefer-target-credentials,
// and the error did not say which field differed. The flag now also reconciles
// role and TOTP differences by keeping the target (Go server) values.

import (
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
	"time"

	_ "modernc.org/sqlite"
)

func TestConsolidateSQLiteAuthRoleConflictNeedsExplicitOptIn(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "db_v2.sqlite3")
	legacy := filepath.Join(dir, "auth.db")
	seedTargetDB(t, target)

	targetDB, err := OpenSQLite(target)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := targetDB.db.Exec(
		`INSERT INTO users (id, username, password_hash, role, totp_secret, totp_enabled)
		 VALUES (2, 'tech', 'pbkdf2-sha256$600000$serverhash', 'owner', '', 0)`); err != nil {
		t.Fatal(err)
	}
	targetDB.Close()

	writeLegacyDB(t, legacy, `
		CREATE TABLE users (
			id INTEGER PRIMARY KEY, username TEXT UNIQUE NOT NULL, password_hash TEXT NOT NULL,
			role TEXT NOT NULL, totp_secret TEXT DEFAULT '', totp_enabled INTEGER DEFAULT 0
		);
		INSERT INTO users (id, username, password_hash, role, totp_secret, totp_enabled)
			VALUES (2, 'tech', 'pbkdf2-sha256$600000$serverhash', 'user', '', 0);
	`)

	// Without the flag the migration must fail and name the differing field.
	_, err = ConsolidateSQLiteAuth(SQLiteAuthConsolidationOptions{
		DBPath: target, AuthDBPath: legacy, BackupDir: filepath.Join(dir, "backups"),
	})
	if err == nil {
		t.Fatal("expected a role conflict to abort without the opt-in flag")
	}
	if !strings.Contains(err.Error(), `role (target "owner" vs legacy "user")`) {
		t.Fatalf("error should name the differing role values, got: %v", err)
	}
	if !strings.Contains(err.Error(), "prefer-target-credentials") {
		t.Fatalf("error should name the opt-in flag, got: %v", err)
	}

	// With the flag the target role is kept and the account is reported.
	report, err := ConsolidateSQLiteAuth(SQLiteAuthConsolidationOptions{
		DBPath: target, AuthDBPath: legacy, BackupDir: filepath.Join(dir, "backups"),
		PreferTargetCredentials: true,
		Now:                     func() time.Time { return time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC) },
	})
	if err != nil {
		t.Fatalf("opt-in migration failed: %v", err)
	}
	if !strings.Contains(strings.Join(report.Warnings, " "), "tech") {
		t.Fatalf("warning should name the account: %v", report.Warnings)
	}

	check, err := sql.Open("sqlite", target)
	if err != nil {
		t.Fatal(err)
	}
	defer check.Close()
	var role string
	if err := check.QueryRow(`SELECT role FROM users WHERE username='tech'`).Scan(&role); err != nil {
		t.Fatal(err)
	}
	if role != "owner" {
		t.Fatalf("target role should win, got %q", role)
	}
}

// A dry run must accept exactly what the flagged real run accepts.
func TestConsolidateSQLiteAuthDryRunAcceptsRoleConflictWithFlag(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "db_v2.sqlite3")
	legacy := filepath.Join(dir, "auth.db")
	seedTargetDB(t, target)

	targetDB, err := OpenSQLite(target)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := targetDB.db.Exec(
		`INSERT INTO users (id, username, password_hash, role) VALUES (2, 'tech', 'serverhash', 'owner')`); err != nil {
		t.Fatal(err)
	}
	targetDB.Close()

	writeLegacyDB(t, legacy, `
		CREATE TABLE users (
			id INTEGER PRIMARY KEY, username TEXT UNIQUE NOT NULL, password_hash TEXT NOT NULL,
			role TEXT NOT NULL, totp_secret TEXT DEFAULT '', totp_enabled INTEGER DEFAULT 0
		);
		INSERT INTO users (id, username, password_hash, role) VALUES (2, 'tech', 'legacyhash', 'user');
	`)

	report, err := ConsolidateSQLiteAuth(SQLiteAuthConsolidationOptions{
		DBPath: target, AuthDBPath: legacy, DryRun: true,
		PreferTargetCredentials: true,
	})
	if err != nil {
		t.Fatalf("dry run with the opt-in flag must succeed where the real run succeeds: %v", err)
	}
	if !strings.Contains(strings.Join(report.Warnings, " "), "tech") {
		t.Fatalf("dry run should report the reconciled account: %v", report.Warnings)
	}

	check, err := sql.Open("sqlite", target)
	if err != nil {
		t.Fatal(err)
	}
	defer check.Close()
	var hash string
	if err := check.QueryRow(`SELECT password_hash FROM users WHERE username='tech'`).Scan(&hash); err != nil {
		t.Fatal(err)
	}
	if hash != "serverhash" {
		t.Fatalf("dry run modified the target: %q", hash)
	}
}