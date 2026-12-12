package api

import (
	"net/http"
	"testing"
)

func TestPanelSettingsOverviewAndPolicy(t *testing.T) {
	_, base := panelGroupTestServer(t, 19983)

	response, body := doPanelJSON(t, http.MethodGet, base+"/api/panel/settings", nil)
	if response.StatusCode != http.StatusOK {
		t.Fatalf("overview status = %d, body = %#v", response.StatusCode, body)
	}
	server, ok := body["server"].(map[string]any)
	if !ok || server["database_engine"] != "sqlite" {
		t.Fatalf("server info = %#v", body["server"])
	}
	if devices, ok := body["devices"].(map[string]any); !ok || devices["limit"] == float64(0) {
		t.Fatalf("sqlite device limit missing: %#v", body["devices"])
	}
	if settingsOK, _ := body["settings_ok"].(bool); !settingsOK {
		t.Fatalf("settings store unavailable: %#v", body)
	}

	response, body = doPanelJSON(t, http.MethodPut, base+"/api/panel/settings/security", map[string]any{
		"require_totp_admins": true,
	})
	if response.StatusCode != http.StatusOK || body["require_totp_admins"] != true {
		t.Fatalf("policy update status = %d, body = %#v", response.StatusCode, body)
	}
	response, body = doPanelJSON(t, http.MethodGet, base+"/api/panel/settings/security", nil)
	if response.StatusCode != http.StatusOK || body["require_totp_admins"] != true {
		t.Fatalf("policy read status = %d, body = %#v", response.StatusCode, body)
	}
}

func TestPanelMailSettings(t *testing.T) {
	_, base := panelGroupTestServer(t, 19984)

	response, body := doPanelJSON(t, http.MethodGet, base+"/api/panel/settings/mail", nil)
	if response.StatusCode != http.StatusOK {
		t.Fatalf("mail get status = %d, body = %#v", response.StatusCode, body)
	}
	if body["port"] != float64(587) || body["tls_verify"] != true {
		t.Fatalf("mail defaults = %#v", body)
	}

	// Disabled settings may be stored incomplete; enabling validates them.
	response, body = doPanelJSON(t, http.MethodPut, base+"/api/panel/settings/mail", map[string]any{
		"enabled": false, "host": "smtp.example.com", "port": 587,
		"from": "BetterDesk <no-reply@example.com>", "password": "secret",
	})
	if response.StatusCode != http.StatusOK {
		t.Fatalf("mail put status = %d, body = %#v", response.StatusCode, body)
	}
	if body["has_password"] != true || body["configured"] != true {
		t.Fatalf("mail stored view = %#v", body)
	}
	if _, leaked := body["password"]; leaked {
		t.Fatalf("password leaked in response: %#v", body)
	}

	response, body = doPanelJSON(t, http.MethodPut, base+"/api/panel/settings/mail", map[string]any{
		"enabled": true, "host": "", "from": "", "port": 587,
	})
	if response.StatusCode != http.StatusBadRequest {
		t.Fatalf("enabled invalid config status = %d, body = %#v", response.StatusCode, body)
	}

	response, body = doPanelJSON(t, http.MethodPost, base+"/api/panel/settings/mail/test", map[string]any{
		"to": "admin@example.com",
	})
	if response.StatusCode != http.StatusBadRequest {
		t.Fatalf("test while disabled status = %d, body = %#v", response.StatusCode, body)
	}
}
