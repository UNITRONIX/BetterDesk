package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestHandleDatabaseMigratePostgresReturnsStub(t *testing.T) {
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, "/api/system/database/migrate-postgres", nil)
	(&Server{}).handleDatabaseMigratePostgres(recorder, request)

	if recorder.Code != http.StatusNotImplemented {
		t.Fatalf("status = %d, want 501", recorder.Code)
	}
	var body map[string]string
	if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if body["code"] != "migrate_not_native_yet" || body["message"] != "use panel orchestrator" {
		t.Fatalf("unexpected migration stub response: %#v", body)
	}
}
