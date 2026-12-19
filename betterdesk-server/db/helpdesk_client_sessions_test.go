package db

import (
	"path/filepath"
	"testing"
	"time"
)

func TestHelpdeskClientSessionSQLiteLifecycle(t *testing.T) {
	database, err := OpenSQLite(filepath.Join(t.TempDir(), "sessions.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer database.Close()
	if err := database.Migrate(); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	now := time.Now()
	session := &HelpdeskClientSession{
		ID: "session-1", Username: "customer", Company: "acme", CSRF: "csrf-1",
		CreatedAt: now, LastSeen: now, ExpiresAt: now.Add(time.Hour),
		IP: "203.0.113.10", UserAgent: "test-agent",
	}
	if err := database.CreateHelpdeskClientSession(session); err != nil {
		t.Fatalf("create: %v", err)
	}
	loaded, err := database.GetHelpdeskClientSession("session-1")
	if err != nil || loaded == nil {
		t.Fatalf("get: %v %+v", err, loaded)
	}
	if loaded.Username != "customer" || loaded.Company != "acme" || loaded.CSRF != "csrf-1" {
		t.Fatalf("loaded session = %+v", loaded)
	}

	if err := database.TouchHelpdeskClientSession("session-1", now.Add(2*time.Hour)); err != nil {
		t.Fatalf("touch: %v", err)
	}
	if err := database.DeleteHelpdeskClientSession("session-1"); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if got, _ := database.GetHelpdeskClientSession("session-1"); got != nil {
		t.Fatalf("deleted session still returned: %+v", got)
	}
}
