package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/unitronix/betterdesk-server/audit"
	"github.com/unitronix/betterdesk-server/auth"
	"github.com/unitronix/betterdesk-server/config"
	"github.com/unitronix/betterdesk-server/peer"
)

func newSettingsRegistryTestServer(t *testing.T) *Server {
	t.Helper()
	database := testSetupDB(t)
	t.Cleanup(func() { database.Close() })
	return New(config.DefaultConfig(), database, peer.NewMap(), nil, "test")
}

func findRegistryView(t *testing.T, views []registrySettingView, name string) registrySettingView {
	t.Helper()
	for _, view := range views {
		if view.Name == name {
			return view
		}
	}
	t.Fatalf("setting %q missing from registry listing", name)
	return registrySettingView{}
}

func TestSettingsRegistryListsAndMasks(t *testing.T) {
	t.Setenv("SIGNAL_PORT", "21199")
	t.Setenv("GUACD_ADDRESS", "")

	srv := newSettingsRegistryTestServer(t)
	if err := srv.db.SetConfig("jwt_secret", "super-secret"); err != nil {
		t.Fatal(err)
	}

	rec := httptest.NewRecorder()
	srv.handleSettingsRegistry(rec, httptest.NewRequest(http.MethodGet, "/api/settings/registry", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var payload struct {
		Settings        []registrySettingView `json:"settings"`
		SettingsStorage bool                  `json:"settings_storage"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if !payload.SettingsStorage {
		t.Fatal("settings storage must be available on SQLite")
	}
	wantVisible := 0
	for _, def := range config.Registry() {
		if !config.IsProtectedSecret(def.Name) {
			wantVisible++
		}
	}
	if len(payload.Settings) != wantVisible {
		t.Fatalf("listing has %d entries, %d visible catalog entries", len(payload.Settings), wantVisible)
	}

	jwt := findRegistryView(t, payload.Settings, "jwt_secret")
	if !jwt.Set || !jwt.Masked || jwt.Value != config.SensitiveMask || jwt.Source != "db" {
		t.Fatalf("jwt_secret view = %+v", jwt)
	}

	mail := findRegistryView(t, payload.Settings, "mail.smtp")
	if !mail.Settable || mail.Store != config.StoreServerSettings || !mail.Available {
		t.Fatalf("mail.smtp view = %+v", mail)
	}

	signal := findRegistryView(t, payload.Settings, "SIGNAL_PORT")
	if !signal.Set || signal.Source != "env" || signal.Value != "21199" || signal.Settable {
		t.Fatalf("SIGNAL_PORT view = %+v", signal)
	}
	guacd := findRegistryView(t, payload.Settings, "GUACD_ADDRESS")
	if guacd.Set || guacd.Source != "default" {
		t.Fatalf("GUACD_ADDRESS view = %+v", guacd)
	}

	pending := findRegistryView(t, payload.Settings, "pending_device_*")
	if pending.Available || pending.Source != "dynamic" || pending.Settable {
		t.Fatalf("pattern view = %+v", pending)
	}

	nodeSMTP := findRegistryView(t, payload.Settings, "smtp_config")
	if nodeSMTP.Available || nodeSMTP.Source != "node" || nodeSMTP.Settable {
		t.Fatalf("Node-owned view = %+v", nodeSMTP)
	}
}

func TestLegacyConfigRouteMasksSensitiveValues(t *testing.T) {
	srv := newSettingsRegistryTestServer(t)
	if err := srv.db.SetConfig("oidc.client_secret", "top-secret"); err != nil {
		t.Fatal(err)
	}
	if err := srv.db.SetConfig("custom_unlisted_key", "visible"); err != nil {
		t.Fatal(err)
	}

	get := func(key string) map[string]any {
		req := httptest.NewRequest(http.MethodGet, "/api/config/"+key, nil)
		req.SetPathValue("key", key)
		rec := httptest.NewRecorder()
		srv.handleGetConfig(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
		}
		var body map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("decode: %v", err)
		}
		return body
	}

	secret := get("oidc.client_secret")
	if secret["value"] != config.SensitiveMask || secret["masked"] != true {
		t.Fatalf("sensitive GET = %v", secret)
	}
	plain := get("custom_unlisted_key")
	if plain["value"] != "visible" {
		t.Fatalf("unlisted GET = %v", plain)
	}
	if _, masked := plain["masked"]; masked {
		t.Fatalf("unlisted key must not be masked: %v", plain)
	}
}

func TestLegacyConfigPutKeepsMaskedSecret(t *testing.T) {
	srv := newSettingsRegistryTestServer(t)
	if err := srv.db.SetConfig("oidc.client_secret", "top-secret"); err != nil {
		t.Fatal(err)
	}

	req := httptest.NewRequest(http.MethodPut, "/api/config/oidc.client_secret",
		strings.NewReader(`{"value":"••••••••"}`))
	req.SetPathValue("key", "oidc.client_secret")
	rec := httptest.NewRecorder()
	srv.handleSetConfig(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	stored, err := srv.db.GetConfig("oidc.client_secret")
	if err != nil || stored != "top-secret" {
		t.Fatalf("stored secret = %q err = %v", stored, err)
	}
}

func TestSetConfigAuditRedactsSensitiveValue(t *testing.T) {
	srv := newSettingsRegistryTestServer(t)
	srv.auditLog = audit.NewLogger("")
	t.Cleanup(func() { _ = srv.auditLog.Close() })

	put := func(key, value string) {
		req := httptest.NewRequest(http.MethodPut, "/api/config/"+key,
			strings.NewReader(`{"value":"`+value+`"}`))
		req.SetPathValue("key", key)
		req = req.WithContext(withRoleAndUsername(req.Context(), auth.RoleAdmin, "admin"))
		rec := httptest.NewRecorder()
		srv.handleSetConfig(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: status = %d, body = %s", key, rec.Code, rec.Body.String())
		}
	}

	put("oidc.client_secret", "leaked-secret")
	put("branding_company_name", "visible-value")

	var secretEvent, plainEvent *audit.Event
	recent := srv.auditLog.Recent(10)
	for i := range recent {
		switch recent[i].Target {
		case "oidc.client_secret":
			secretEvent = &recent[i]
		case "branding_company_name":
			plainEvent = &recent[i]
		}
	}
	if secretEvent == nil || secretEvent.Details["value"] != "[redacted]" {
		t.Fatalf("sensitive audit event = %+v", secretEvent)
	}
	if plainEvent == nil || plainEvent.Details["value"] != "visible-value" {
		t.Fatalf("plain audit event = %+v", plainEvent)
	}
}

func TestSettingPutValidatesAndPersists(t *testing.T) {
	srv := newSettingsRegistryTestServer(t)

	put := func(key, value string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPut, "/api/settings/"+key,
			strings.NewReader(`{"value":`+strconvQuote(value)+`}`))
		req.SetPathValue("key", key)
		req = req.WithContext(withRoleAndUsername(req.Context(), auth.RoleAdmin, "admin"))
		rec := httptest.NewRecorder()
		srv.handleSettingPut(rec, req)
		return rec
	}

	if rec := put("client_session_expiry_days", "0"); rec.Code != http.StatusBadRequest {
		t.Fatalf("out-of-range int accepted: %d %s", rec.Code, rec.Body.String())
	}
	if rec := put("enrollment_mode", "closed"); rec.Code != http.StatusBadRequest {
		t.Fatalf("bad enum accepted: %d %s", rec.Code, rec.Body.String())
	}
	if rec := put("pending_device_ABC", "x"); rec.Code != http.StatusBadRequest {
		t.Fatalf("pattern write accepted: %d %s", rec.Code, rec.Body.String())
	}
	if rec := put("timesync_last_status", "{}"); rec.Code != http.StatusBadRequest {
		t.Fatalf("read-only write accepted: %d %s", rec.Code, rec.Body.String())
	}
	if rec := put("no_such_setting", "x"); rec.Code != http.StatusNotFound {
		t.Fatalf("unknown setting status = %d", rec.Code)
	}

	rec := put("client_session_expiry_days", "14")
	if rec.Code != http.StatusOK {
		t.Fatalf("valid int rejected: %d %s", rec.Code, rec.Body.String())
	}
	if stored, _ := srv.db.GetConfig("client_session_expiry_days"); stored != "14" {
		t.Fatalf("stored value = %q", stored)
	}

	mailJSON := `{"enabled":true,"host":"smtp.example.com","port":587}`
	rec = put("mail.smtp", mailJSON)
	if rec.Code != http.StatusOK {
		t.Fatalf("mail.smtp rejected: %d %s", rec.Code, rec.Body.String())
	}
	store, ok := srv.getServerSettingsStore()
	if !ok {
		t.Fatal("server settings store missing")
	}
	if stored, _ := store.GetServerSetting("mail.smtp"); stored != mailJSON {
		t.Fatalf("stored mail.smtp = %q", stored)
	}

	// The mask preserves the stored SMTP credentials.
	if rec := put("mail.smtp", config.SensitiveMask); rec.Code != http.StatusOK {
		t.Fatalf("sentinel rejected: %d %s", rec.Code, rec.Body.String())
	}
	if stored, _ := store.GetServerSetting("mail.smtp"); stored != mailJSON {
		t.Fatalf("sentinel overwrote mail.smtp: %q", stored)
	}

	req := httptest.NewRequest(http.MethodGet, "/api/settings/mail.smtp", nil)
	req.SetPathValue("key", "mail.smtp")
	getRec := httptest.NewRecorder()
	srv.handleSettingGet(getRec, req)
	var view registrySettingView
	if err := json.Unmarshal(getRec.Body.Bytes(), &view); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if !view.Masked || view.Value != config.SensitiveMask || view.Source != "db" {
		t.Fatalf("mail.smtp view = %+v", view)
	}
}

func strconvQuote(value string) string {
	encoded, _ := json.Marshal(value)
	return string(encoded)
}
