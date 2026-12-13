package db

import (
	"path/filepath"
	"testing"
)

func TestMigrateCreatesBetterdeskMigrationsLedger(t *testing.T) {
	database, err := OpenSQLite(filepath.Join(t.TempDir(), "ledger.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	if err := database.Migrate(); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	var count int
	if err := database.db.QueryRow(
		`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='betterdesk_migrations'`,
	).Scan(&count); err != nil {
		t.Fatalf("query ledger: %v", err)
	}
	if count != 1 {
		t.Fatalf("betterdesk_migrations table missing after Migrate")
	}

	if _, err := database.db.Exec(
		`INSERT INTO betterdesk_migrations (name, status) VALUES ('test_marker', 'complete')`,
	); err != nil {
		t.Fatalf("insert marker: %v", err)
	}
}
