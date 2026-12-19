package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/unitronix/betterdesk-server/auth"
	"github.com/unitronix/betterdesk-server/config"
)

var protectedSecretKeys = []string{
	"browser_agent_vapid_private",
	"telemetry_x25519_private",
}

func TestProtectedSecretsRefusedByLegacyConfigRoute(t *testing.T) {
	srv := newSettingsRegistryTestServer(t)

	for _, key := range protectedSecretKeys {
		if err := srv.db.SetConfig(key, "super-secret-material"); err != nil {
			t.Fatalf("%s: seed: %v", key, err)
		}

		getReq := httptest.NewRequest(http.MethodGet, "/api/config/"+key, nil)
		getReq.SetPathValue("key", key)
		getReq = getReq.WithContext(withRoleAndUsername(getReq.Context(), auth.RoleSuperAdmin, "root"))
		getRec := httptest.NewRecorder()
		srv.handleGetConfig(getRec, getReq)
		if getRec.Code != http.StatusForbidden {
			t.Fatalf("%s: GET status = %d, want 403; body = %s", key, getRec.Code, getRec.Body.String())
		}
		if strings.Contains(getRec.Body.String(), "super-secret-material") {
			t.Fatalf("%s: GET leaked the secret value", key)
		}
		if strings.Contains(getRec.Body.String(), config.SensitiveMask) {
			t.Fatalf("%s: GET must not return the key even masked", key)
		}

		putReq := httptest.NewRequest(http.MethodPut, "/api/config/"+key,
			strings.NewReader(`{"value":"attacker-value"}`))
		putReq.SetPathValue("key", key)
		putReq = putReq.WithContext(withRoleAndUsername(putReq.Context(), auth.RoleSuperAdmin, "root"))
		putRec := httptest.NewRecorder()
		srv.handleSetConfig(putRec, putReq)
		if putRec.Code != http.StatusForbidden {
			t.Fatalf("%s: PUT status = %d, want 403; body = %s", key, putRec.Code, putRec.Body.String())
		}
		stored, err := srv.db.GetConfig(key)
		if err != nil || stored != "super-secret-material" {
			t.Fatalf("%s: stored secret = %q err = %v, want original", key, stored, err)
		}
	}
}

func TestProtectedSecretsRefusedBySettingsRoutes(t *testing.T) {
	srv := newSettingsRegistryTestServer(t)

	for _, key := range protectedSecretKeys {
		getReq := httptest.NewRequest(http.MethodGet, "/api/settings/"+key, nil)
		getReq.SetPathValue("key", key)
		getRec := httptest.NewRecorder()
		srv.handleSettingGet(getRec, getReq)
		if getRec.Code != http.StatusForbidden {
			t.Fatalf("%s: GET /api/settings status = %d, want 403", key, getRec.Code)
		}

		putReq := httptest.NewRequest(http.MethodPut, "/api/settings/"+key,
			strings.NewReader(`{"value":"attacker-value"}`))
		putReq.SetPathValue("key", key)
		putRec := httptest.NewRecorder()
		srv.handleSettingPut(putRec, putReq)
		if putRec.Code != http.StatusForbidden {
			t.Fatalf("%s: PUT /api/settings status = %d, want 403", key, putRec.Code)
		}
	}

	rec := httptest.NewRecorder()
	srv.handleSettingsRegistry(rec, httptest.NewRequest(http.MethodGet, "/api/settings/registry", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("registry status = %d", rec.Code)
	}
	var payload struct {
		Settings []registrySettingView `json:"settings"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode: %v", err)
	}
	for _, view := range payload.Settings {
		if config.IsProtectedSecret(view.Name) {
			t.Fatalf("registry listing must not include protected secret %q", view.Name)
		}
	}
}

func TestLegacyConfigPutRequiresCatalogKey(t *testing.T) {
	srv := newSettingsRegistryTestServer(t)

	put := func(key, value string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPut, "/api/config/"+key,
			strings.NewReader(`{"value":"`+value+`"}`))
		req.SetPathValue("key", key)
		req = req.WithContext(withRoleAndUsername(req.Context(), auth.RoleAdmin, "admin"))
		rec := httptest.NewRecorder()
		srv.handleSetConfig(rec, req)
		return rec
	}

	if rec := put("custom_unlisted_key", "visible-value"); rec.Code != http.StatusBadRequest {
		t.Fatalf("unlisted PUT status = %d, want 400; body = %s", rec.Code, rec.Body.String())
	}
	if stored, err := srv.db.GetConfig("custom_unlisted_key"); err != nil || stored != "" {
		t.Fatalf("unlisted key was persisted: %q err = %v", stored, err)
	}

	// Console-written keys must stay writable through the legacy route.
	for _, tc := range []struct{ key, value string }{
		{"cdap_enabled", "Y"},
		{"availability_history_enabled", "true"},
		{"availability_history_retention_days", "14"},
		{"branding_company_name", "Acme"},
	} {
		if rec := put(tc.key, tc.value); rec.Code != http.StatusOK {
			t.Fatalf("%s PUT status = %d, want 200; body = %s", tc.key, rec.Code, rec.Body.String())
		}
		stored, err := srv.db.GetConfig(tc.key)
		if err != nil || stored != tc.value {
			t.Fatalf("%s stored = %q err = %v", tc.key, stored, err)
		}
	}
}

func TestLegacyConfigPutRefusesReadOnlyCatalogKey(t *testing.T) {
	srv := newSettingsRegistryTestServer(t)

	req := httptest.NewRequest(http.MethodPut, "/api/config/branding_revision",
		strings.NewReader(`{"value":"42"}`))
	req.SetPathValue("key", "branding_revision")
	rec := httptest.NewRecorder()
	srv.handleSetConfig(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("read-only PUT status = %d, want 403; body = %s", rec.Code, rec.Body.String())
	}
}
