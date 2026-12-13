package api

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"testing"

	"github.com/unitronix/betterdesk-server/db"
)

func TestHandleDatabaseStatusSQLite(t *testing.T) {
	t.Setenv("SQLITE_MAX_ACTIVE_DEVICES", "1")
	database := testSetupDB(t)
	defer database.Close()

	for _, id := range []string{"STATUS1", "STATUS2"} {
		if err := database.UpsertPeer(&db.Peer{ID: id}); err != nil {
			t.Fatalf("insert peer %s: %v", id, err)
		}
	}

	srv := &Server{db: database}
	rec := httptest.NewRecorder()
	srv.handleDatabaseStatus(rec, httptest.NewRequest("GET", "/api/system/database-status", nil))

	if rec.Code != 200 {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	var body databaseStatusResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if body.Engine != "sqlite" || body.ActiveDevices != 2 || body.Limit != 1 {
		t.Fatalf("unexpected database status: %+v", body)
	}
	if !body.MigrationRequired || !body.MigrationAvailable {
		t.Fatalf("migration flags = required:%v available:%v, want both true", body.MigrationRequired, body.MigrationAvailable)
	}

	t.Setenv("SQLITE_MAX_ACTIVE_DEVICES", "2")
	rec = httptest.NewRecorder()
	srv.handleDatabaseStatus(rec, httptest.NewRequest("GET", "/api/system/database-status", nil))
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode response at limit: %v", err)
	}
	// At the limit new enrolls are blocked — prompt migration immediately.
	if !body.MigrationRequired {
		t.Fatalf("migrationRequired = false at exactly the limit, want true")
	}
}

func TestWriteSQLiteDeviceLimitError(t *testing.T) {
	rec := httptest.NewRecorder()
	err := fmt.Errorf("enrollment: %w", db.ErrSQLiteDeviceLimit)
	if !writeSQLiteDeviceLimitError(rec, err) {
		t.Fatal("SQLite device limit error was not handled")
	}
	if rec.Code != 403 {
		t.Fatalf("status = %d, want 403", rec.Code)
	}
	var body map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if body["error"] != "sqlite_device_limit" || body["code"] != "sqlite_device_limit" {
		t.Fatalf("unexpected error response: %#v", body)
	}
}
