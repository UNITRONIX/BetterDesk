package api

import (
	"encoding/base64"
	"net/http"
	"strings"
	"testing"
)

// TestConsoleBrandingLifecycle exercises the slim console branding: stored
// colours, clipped micro-texts, logo round-trip through the provider cache and
// the logo's own public URL.
func TestConsoleBrandingLifecycle(t *testing.T) {
	srv, base := panelGroupTestServer(t, 19903)

	// Shipped defaults: revision 0, no logo, no overrides.
	resp, body := doPanelJSON(t, http.MethodGet, base+"/api/panel/settings/branding", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("get default status %d (%v)", resp.StatusCode, body)
	}
	branding, _ := body["branding"].(map[string]any)
	if branding["revision"] != "0" {
		t.Errorf("default revision = %v, want 0", branding["revision"])
	}
	if _, hasLogo := branding["logo"]; hasLogo {
		t.Error("default branding reports a logo")
	}

	logoBytes := []byte("\x89PNG\r\n\x1a\nfake-logo-bytes")
	resp, body = doPanelJSON(t, http.MethodPut, base+"/api/panel/settings/branding", map[string]any{
		"colors": map[string]any{
			"accent": "#123456", "sidebar": "", "topbar": "#abc", "background": "",
		},
		"texts": map[string]any{
			"powered_by":    "Powered by <b>ACME</b>",
			"login_tagline": "Welcome home",
			"login_footer":  "",
		},
		"logo": map[string]any{
			"mime":        "image/png",
			"data_base64": base64.StdEncoding.EncodeToString(logoBytes),
		},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("save status %d (%v)", resp.StatusCode, body)
	}
	if revision, _ := body["revision"].(string); revision == "" || revision == "0" {
		t.Errorf("save revision = %v, want a fresh timestamp", body["revision"])
	}

	resp, body = doPanelJSON(t, http.MethodGet, base+"/api/panel/settings/branding", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("get saved status %d", resp.StatusCode)
	}
	branding = body["branding"].(map[string]any)
	colors := branding["colors"].(map[string]any)
	if colors["accent"] != "#123456" || colors["topbar"] != "#abc" {
		t.Errorf("colors = %v", colors)
	}
	texts := branding["texts"].(map[string]any)
	if texts["powered_by"] != "Powered by bACME/b" || texts["login_tagline"] != "Welcome home" {
		t.Errorf("texts = %v", texts)
	}
	logoView, _ := branding["logo"].(map[string]any)
	if logoView["mime"] != "image/png" {
		t.Errorf("logo view = %v", logoView)
	}
	if url, _ := logoView["url"].(string); !strings.HasPrefix(url, "/branding/console-logo") {
		t.Errorf("logo url = %v", logoView["url"])
	}

	// The provider (used by the SSR shell) decodes the logo once per revision.
	view := srv.ConsoleBranding()
	if view.Accent != "#123456" || view.Topbar != "#abc" || view.PoweredBy != "Powered by bACME/b" {
		t.Errorf("provider view = %+v", view)
	}
	if !view.HasLogo() || string(view.LogoBytes) != string(logoBytes) || view.LogoMime != "image/png" {
		t.Errorf("provider logo = mime %q bytes %d", view.LogoMime, len(view.LogoBytes))
	}

	// Omitting the logo keeps it; clear_logo removes it.
	resp, _ = doPanelJSON(t, http.MethodPut, base+"/api/panel/settings/branding", map[string]any{
		"texts": map[string]any{"powered_by": "Kept"},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("save texts-only status %d", resp.StatusCode)
	}
	if !srv.ConsoleBranding().HasLogo() {
		t.Error("logo was lost by a save that omitted it")
	}
	resp, _ = doPanelJSON(t, http.MethodPut, base+"/api/panel/settings/branding", map[string]any{
		"clear_logo": true,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("clear logo status %d", resp.StatusCode)
	}
	view = srv.ConsoleBranding()
	if view.HasLogo() {
		t.Error("logo survived clear_logo")
	}
	if view.Accent != "#123456" || view.PoweredBy != "Kept" {
		t.Errorf("clear_logo reset other fields: %+v", view)
	}
}

func TestConsoleBrandingValidation(t *testing.T) {
	_, base := panelGroupTestServer(t, 19904)
	url := base + "/api/panel/settings/branding"
	validLogo := base64.StdEncoding.EncodeToString([]byte("small"))

	cases := []struct {
		name string
		body map[string]any
	}{
		{"bad colour", map[string]any{"colors": map[string]any{"accent": "red"}}},
		{"bad mime", map[string]any{"logo": map[string]any{"mime": "image/gif", "data_base64": validLogo}}},
		{"bad base64", map[string]any{"logo": map[string]any{"mime": "image/png", "data_base64": "!!!"}}},
		{"oversized logo", map[string]any{"logo": map[string]any{
			"mime":        "image/png",
			"data_base64": base64.StdEncoding.EncodeToString(make([]byte, consoleBrandingMaxLogoBytes+1)),
		}}},
	}
	for _, tc := range cases {
		resp, body := doPanelJSON(t, http.MethodPut, url, tc.body)
		if resp.StatusCode != http.StatusBadRequest {
			t.Errorf("%s: status %d (%v), want 400", tc.name, resp.StatusCode, body)
		}
	}
}

// TestPanelBrandingRoutesReuseClientHandlers proves the console-facing branding
// pair answers with the client branding payload the client-branding page edits.
func TestPanelBrandingRoutesReuseClientHandlers(t *testing.T) {
	_, base := panelGroupTestServer(t, 19905)

	resp, body := doPanelJSON(t, http.MethodGet, base+"/api/panel/branding", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("get panel branding status %d (%v)", resp.StatusCode, body)
	}
	if body["company_name"] != "BetterDesk" {
		t.Errorf("company_name = %v, want the shipped default", body["company_name"])
	}

	resp, body = doPanelJSON(t, http.MethodPost, base+"/api/panel/branding", map[string]any{
		"company_name": "ACME Corp",
		"accent_color": "#0f0",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("save panel branding status %d (%v)", resp.StatusCode, body)
	}
	if success, _ := body["success"].(bool); !success {
		t.Errorf("save response = %v", body)
	}
	resp, body = doPanelJSON(t, http.MethodGet, base+"/api/panel/branding", nil)
	if resp.StatusCode != http.StatusOK || body["company_name"] != "ACME Corp" {
		t.Fatalf("saved branding = %v", body["company_name"])
	}
}
