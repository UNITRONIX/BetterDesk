package db

// Regression coverage for issue #569: -migrate-sqlite-auth aborted with
// "copy legacy table betterdesk_migrations: conflicting row with the same
// primary key" when both databases recorded a migration under the same name.

import (
	"database/sql"
	"path/filepath"
	"testing"
)

func TestConsolidateSQLiteAuthMergesBetterdeskMigrations(t *testing.T) {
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
		INSERT INTO betterdesk_migrations (name, status, source_sha256, completed_at, details)
			VALUES ('shared_ledger_entry', 'complete', 'target-sha', '2026-12-01 00:00:00', '{"source":"target"}');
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
		CREATE TABLE betterdesk_migrations (
			name TEXT PRIMARY KEY, status TEXT NOT NULL, source_sha256 TEXT NOT NULL DEFAULT '',
			completed_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP, details TEXT NOT NULL DEFAULT ''
		);
		INSERT INTO betterdesk_migrations (name, status, source_sha256, completed_at, details)
			VALUES ('shared_ledger_entry', 'complete', 'legacy-sha', '2026-12-02 00:00:00', '{"source":"legacy"}'),
			       ('console_only_entry', 'complete', '', '2026-12-03 00:00:00', '{"source":"console"}');
	`)

	report, err := ConsolidateSQLiteAuth(SQLiteAuthConsolidationOptions{
		DBPath: target, AuthDBPath: legacy, BackupDir: filepath.Join(dir, "backups"),
	})
	if err != nil {
		t.Fatalf("betterdesk_migrations primary key collision must not abort consolidation: %v", err)
	}
	if !containsString(report.TablesCopied, "betterdesk_migrations") {
		t.Fatalf("betterdesk_migrations should be reported as merged: %v", report.TablesCopied)
	}

	check, err := sql.Open("sqlite", target)
	if err != nil {
		t.Fatal(err)
	}
	defer check.Close()

	var sourceSHA, details string
	if err := check.QueryRow(
		`SELECT source_sha256, details FROM betterdesk_migrations WHERE name = 'shared_ledger_entry'`,
	).Scan(&sourceSHA, &details); err != nil {
		t.Fatal(err)
	}
	if sourceSHA != "target-sha" || details != `{"source":"target"}` {
		t.Fatalf("target ledger row should win, got source=%q details=%q", sourceSHA, details)
	}

	var consoleDetails string
	if err := check.QueryRow(
		`SELECT details FROM betterdesk_migrations WHERE name = 'console_only_entry'`,
	).Scan(&consoleDetails); err != nil {
		t.Fatal(err)
	}
	if consoleDetails != `{"source":"console"}` {
		t.Fatalf("console-only ledger row = %q, want legacy entry", consoleDetails)
	}

	var status string
	if err := check.QueryRow(
		`SELECT status FROM betterdesk_migrations WHERE name = ?`, sqliteAuthConsolidationName,
	).Scan(&status); err != nil {
		t.Fatal(err)
	}
	if status != "complete" {
		t.Fatalf("consolidation marker status = %q, want complete", status)
	}
}
