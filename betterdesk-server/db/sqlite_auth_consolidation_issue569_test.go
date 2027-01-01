package db

// Regression coverage for issue #569 (final reported failure, build 3.6.125):
// -migrate-sqlite-auth aborted with "copy legacy table settings: conflicting
// row with the same primary key". Both consoles write the key/value settings
// store once SQLITE_AUTH_DB_MODE=consolidated points the Node console at
// db_v2.sqlite3, so a shared key with a different value is normal panel drift.
// settings is merged now (target value wins, console-only keys are appended),
// and the generic conflict error names the exact colliding primary key.

import (
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
)

func TestConsolidateSQLiteAuthMergesSettingsTable(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "db_v2.sqlite3")
	legacy := filepath.Join(dir, "auth.db")
	seedTargetDB(t, target)

	// The Node console created its legacy settings table inside db_v2 while
	// running in consolidated mode, so the table exists on both sides and the
	// same keys carry different values.
	targetDB, err := sql.Open("sqlite", target)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := targetDB.Exec(`
		INSERT INTO users (id, username, password_hash, role)
			VALUES (1, 'admin', 'shared-hash', 'admin');
		CREATE TABLE settings (
			key TEXT PRIMARY KEY, value TEXT NOT NULL,
			updated_at TEXT DEFAULT (datetime('now'))
		);
		INSERT INTO settings (key, value) VALUES
			('device_scope_default', 'restricted'),
			('theme', 'light');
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
		CREATE TABLE settings (
			key TEXT PRIMARY KEY, value TEXT NOT NULL,
			updated_at TEXT DEFAULT (datetime('now'))
		);
		INSERT INTO settings (key, value) VALUES
			('device_scope_default', 'open'),
			('theme', 'dark'),
			('panel_brand_name', 'Ops Console');
	`)

	if _, err := ConsolidateSQLiteAuth(SQLiteAuthConsolidationOptions{
		DBPath: target, AuthDBPath: legacy, DryRun: true,
	}); err != nil {
		t.Fatalf("dry run must succeed for a settings key collision: %v", err)
	}

	report, err := ConsolidateSQLiteAuth(SQLiteAuthConsolidationOptions{
		DBPath: target, AuthDBPath: legacy, BackupDir: filepath.Join(dir, "backups"),
	})
	if err != nil {
		t.Fatalf("settings key collision must not abort consolidation: %v", err)
	}
	if !containsString(report.TablesCopied, "settings") {
		t.Fatalf("settings should be reported as merged: %v", report.TablesCopied)
	}

	check, err := sql.Open("sqlite", target)
	if err != nil {
		t.Fatal(err)
	}
	defer check.Close()

	// Target (Go server) value wins for shared keys.
	for key, want := range map[string]string{
		"device_scope_default": "restricted",
		"theme":                "light",
	} {
		var value string
		if err := check.QueryRow(`SELECT value FROM settings WHERE key = ?`, key).Scan(&value); err != nil {
			t.Fatalf("shared setting %q missing: %v", key, err)
		}
		if value != want {
			t.Fatalf("setting %q = %q, want target value %q", key, value, want)
		}
	}
	// Console-only keys are appended.
	var brand string
	if err := check.QueryRow(`SELECT value FROM settings WHERE key = 'panel_brand_name'`).Scan(&brand); err != nil {
		t.Fatal("legacy-only settings key was not appended")
	}
	if brand != "Ops Console" {
		t.Fatalf("appended setting = %q", brand)
	}
	var total int
	if err := check.QueryRow(`SELECT COUNT(*) FROM settings`).Scan(&total); err != nil {
		t.Fatal(err)
	}
	if total != 3 {
		t.Fatalf("settings rows = %d, want 3", total)
	}
}

// A legacy install whose primary database never grew a settings table must
// still consolidate: the table is created from the legacy schema and copied.
func TestConsolidateSQLiteAuthCreatesMissingSettingsTable(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "db_v2.sqlite3")
	legacy := filepath.Join(dir, "auth.db")
	seedTargetDB(t, target)

	targetDB, err := sql.Open("sqlite", target)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := targetDB.Exec(`
		INSERT INTO users (id, username, password_hash, role)
			VALUES (1, 'admin', 'shared-hash', 'admin');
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
		CREATE TABLE settings (
			key TEXT PRIMARY KEY, value TEXT NOT NULL,
			updated_at TEXT DEFAULT (datetime('now'))
		);
		INSERT INTO settings (key, value) VALUES ('theme', 'dark');
	`)

	if _, err := ConsolidateSQLiteAuth(SQLiteAuthConsolidationOptions{
		DBPath: target, AuthDBPath: legacy, BackupDir: filepath.Join(dir, "backups"),
	}); err != nil {
		t.Fatalf("consolidation without a target settings table failed: %v", err)
	}

	check, err := sql.Open("sqlite", target)
	if err != nil {
		t.Fatal(err)
	}
	defer check.Close()
	var value string
	if err := check.QueryRow(`SELECT value FROM settings WHERE key = 'theme'`).Scan(&value); err != nil {
		t.Fatal("legacy settings were not carried over")
	}
	if value != "dark" {
		t.Fatalf("setting = %q, want dark", value)
	}
}

// The generic conflict path must name the colliding primary key so an
// operator without SQL skills can locate the row (issue #569 feedback).
func TestConsolidateSQLiteAuthConflictErrorNamesPrimaryKey(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "db_v2.sqlite3")
	legacy := filepath.Join(dir, "auth.db")
	seedTargetDB(t, target)

	// login_attempts is not part of the Go schema and not special-cased, so it
	// exercises the generic copyCompatibleTable conflict path.
	targetDB, err := sql.Open("sqlite", target)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := targetDB.Exec(`
		INSERT INTO users (id, username, password_hash, role)
			VALUES (1, 'admin', 'shared-hash', 'admin');
		CREATE TABLE login_attempts (
			id INTEGER PRIMARY KEY, username TEXT NOT NULL,
			attempted_at TEXT DEFAULT (datetime('now'))
		);
		INSERT INTO login_attempts (id, username) VALUES (1, 'admin');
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
		CREATE TABLE login_attempts (
			id INTEGER PRIMARY KEY, username TEXT NOT NULL,
			attempted_at TEXT DEFAULT (datetime('now'))
		);
		INSERT INTO login_attempts (id, username) VALUES (1, 'intruder');
	`)

	_, err = ConsolidateSQLiteAuth(SQLiteAuthConsolidationOptions{
		DBPath: target, AuthDBPath: legacy, DryRun: true,
	})
	if err == nil {
		t.Fatal("a genuine row conflict must still abort the migration")
	}
	if !strings.Contains(err.Error(), "login_attempts") {
		t.Fatalf("error must name the table: %v", err)
	}
	if !strings.Contains(err.Error(), "id=1") {
		t.Fatalf("error must name the colliding primary key value: %v", err)
	}
}
