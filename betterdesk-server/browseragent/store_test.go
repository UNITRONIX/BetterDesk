package browseragent

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/unitronix/betterdesk-server/db"
)

func openStoreDB(t *testing.T) db.Database {
	t.Helper()
	database, err := db.OpenSQLite(filepath.Join(t.TempDir(), "browseragent.db"))
	if err != nil {
		t.Fatal(err)
	}
	if err := database.Migrate(); err != nil {
		database.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	return database
}

func TestEnrollmentTokenIsOneTimeAndHashOnly(t *testing.T) {
	database := openStoreDB(t)
	store := &Store{DB: database}

	token, link, err := store.Create("Front desk", "alice", 30)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if token == "" || link.ID == "" {
		t.Fatal("Create returned empty token or id")
	}
	entries, err := database.ListConfigByPrefix(configPrefix)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("expected 1 stored enrollment, got %d", len(entries))
	}
	if strings.Contains(entries[0].Key, token) || strings.Contains(entries[0].Value, token) {
		t.Fatal("raw enrollment token must never be persisted")
	}
	if len(entries[0].Key) != len(configPrefix)+48 {
		t.Fatalf("unexpected hash key length: %d", len(entries[0].Key))
	}

	active, err := store.ListActive("alice", false)
	if err != nil {
		t.Fatal(err)
	}
	if len(active) != 1 || active[0].ID != link.ID {
		t.Fatalf("ListActive = %+v, want link %s", active, link.ID)
	}

	consumed, err := store.Consume(token)
	if err != nil {
		t.Fatalf("first Consume: %v", err)
	}
	if consumed.ID != link.ID || consumed.UseCount != 1 || consumed.UsedAt == nil {
		t.Fatalf("unexpected consumed enrollment: %+v", consumed)
	}
	if _, err := store.Consume(token); err == nil || !strings.Contains(err.Error(), "already used") {
		t.Fatalf("second Consume error = %v, want already used", err)
	}
	active, err = store.ListActive("alice", false)
	if err != nil {
		t.Fatal(err)
	}
	if len(active) != 0 {
		t.Fatalf("used link still listed active: %+v", active)
	}
}

func TestRevokeAndOwnershipScope(t *testing.T) {
	database := openStoreDB(t)
	store := &Store{DB: database}

	token, link, err := store.Create("Support", "alice", 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.RevokeByID(link.ID, "bob", false); err == nil {
		t.Fatal("non-owner revoke must be rejected")
	}
	found, err := store.RevokeByID(link.ID, "bob", true)
	if err != nil || !found {
		t.Fatalf("admin revoke = %v, %v", found, err)
	}
	if _, err := store.Consume(token); err == nil || !strings.Contains(err.Error(), "revoked") {
		t.Fatalf("Consume of revoked link error = %v, want revoked", err)
	}
	if found, err := store.RevokeByID("missing", "alice", true); err != nil || found {
		t.Fatalf("missing revoke = %v, %v", found, err)
	}
}

func TestCreateRejectsOverlongLabel(t *testing.T) {
	database := openStoreDB(t)
	store := &Store{DB: database}
	if _, _, err := store.Create(strings.Repeat("a", 129), "alice", 0); err == nil {
		t.Fatal("expected label length error")
	}
}
