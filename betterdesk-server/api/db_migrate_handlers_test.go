package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/unitronix/betterdesk-server/db"
)

func TestHandleDatabaseMigratePostgresRequiresDatabase(t *testing.T) {
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "/api/system/database/migrate-postgres", nil)
	(&Server{}).handleDatabaseMigratePostgres(recorder, request)

	if recorder.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", recorder.Code)
	}
	var body map[string]string
	if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if body["code"] != "database_unavailable" {
		t.Fatalf("unexpected response: %#v", body)
	}
}

func TestHandleDatabaseMigratePostgresRejectsPostgresSource(t *testing.T) {
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "/api/system/database/migrate-postgres", nil)
	(&Server{db: &db.PostgresDB{}}).handleDatabaseMigratePostgres(recorder, request)

	if recorder.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409", recorder.Code)
	}
	var body map[string]string
	if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if body["code"] != "already_postgresql" {
		t.Fatalf("unexpected response: %#v", body)
	}
}

func TestHandleDatabaseMigratePostgresValidatesTarget(t *testing.T) {
	sqlite, err := db.OpenSQLite(t.TempDir() + "/migrate.sqlite")
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	defer sqlite.Close()

	cases := []struct {
		name string
		body string
	}{
		{"missing target", `{}`},
		{"sqlite target", `{"target_dsn":"/tmp/other.sqlite"}`},
		{"invalid json", `{`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			request := httptest.NewRequest(http.MethodPost, "/api/system/database/migrate-postgres", bytes.NewBufferString(tc.body))
			(&Server{db: sqlite}).handleDatabaseMigratePostgres(recorder, request)
			if recorder.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400: %s", recorder.Code, recorder.Body.String())
			}
		})
	}
}

func TestHandleDatabaseMigratePostgresStatusUnknownJob(t *testing.T) {
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/api/system/database/migrate-postgres/missing", nil)
	request.SetPathValue("job_id", "missing")
	(&Server{}).handleDatabaseMigratePostgresStatus(recorder, request)
	if recorder.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", recorder.Code)
	}
}
