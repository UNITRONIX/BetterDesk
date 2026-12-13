package ui

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestHandlerServesEmbeddedShellAndSPAPaths(t *testing.T) {
	handler := Handler(nil)
	for _, path := range []string{"/", "/devices"} {
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, path, nil))
		if recorder.Code != http.StatusOK {
			t.Fatalf("GET %s status = %d, want 200", path, recorder.Code)
		}
		if !strings.Contains(recorder.Body.String(), "BetterDesk Console (Go)") {
			t.Fatalf("GET %s did not return the embedded shell", path)
		}
	}
}

func TestHandlerServesAssetsAndDelegatesAPI(t *testing.T) {
	apiHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/system/database-status" {
			t.Errorf("API path = %q", r.URL.Path)
		}
		w.WriteHeader(http.StatusNoContent)
	})
	handler := Handler(apiHandler)

	asset := httptest.NewRecorder()
	handler.ServeHTTP(asset, httptest.NewRequest(http.MethodGet, "/assets/app.js", nil))
	if asset.Code != http.StatusOK || !strings.Contains(asset.Body.String(), "database-status") {
		t.Fatalf("asset response status = %d, body = %q", asset.Code, asset.Body.String())
	}

	api := httptest.NewRecorder()
	handler.ServeHTTP(api, httptest.NewRequest(http.MethodGet, "/api/system/database-status", nil))
	if api.Code != http.StatusNoContent {
		t.Fatalf("API response status = %d, want 204", api.Code)
	}
}

func TestHandlerDoesNotFallbackForMissingAssets(t *testing.T) {
	recorder := httptest.NewRecorder()
	Handler(nil).ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/assets/missing.js", nil))
	if recorder.Code != http.StatusNotFound {
		t.Fatalf("missing asset status = %d, want 404", recorder.Code)
	}
}
