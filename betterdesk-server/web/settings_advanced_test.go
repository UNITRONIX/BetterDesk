package web

// Advanced-tab parity tests: the Go console renders the registry-driven
// settings editor for ?tab=advanced, and the updates tab renders the real
// H1 updater surface (branch-HEAD check, gated apply, service controls).

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSettingsAdvancedRendersRegistryEditor(t *testing.T) {
	handler, _ := newTestHandler(t)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/settings?tab=advanced", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{
		`id="settings-advanced"`,
		`id="settings-adv-list"`,
		`id="settings-adv-filter"`,
		`id="settings-advanced-i18n"`,
		"/js/settings.js",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("advanced tab is missing %q", want)
		}
	}
	// The editor replaced the placeholder notice for this tab only.
	if strings.Contains(body, "settings-deferred") {
		t.Fatal("advanced tab still renders the deferred placeholder")
	}
	if !strings.Contains(body, `data-group="db"`) || !strings.Contains(body, `data-group="env"`) {
		t.Fatal("advanced tab is missing the registry group filters")
	}
}

func TestSettingsAdvancedI18nIslandParses(t *testing.T) {
	handler, _ := newTestHandler(t)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/settings?tab=advanced", nil))
	body := rec.Body.String()
	start := strings.Index(body, `id="settings-advanced-i18n"`)
	if start < 0 {
		t.Fatal("advanced i18n island missing")
	}
	open := strings.Index(body[start:], ">")
	close := strings.Index(body[start:], "</script>")
	if open < 0 || close < 0 || close < open {
		t.Fatal("advanced i18n island is malformed")
	}
	raw := strings.TrimSpace(body[start+open+1 : start+close])
	var island map[string]string
	if err := json.Unmarshal([]byte(raw), &island); err != nil {
		t.Fatalf("advanced i18n island is not a JSON string map: %v", err)
	}
	for _, key := range []string{"save", "saved", "restartRequired", "nodeHint", "invalidInt", "loadFailed", "keepMasked"} {
		if island[key] == "" {
			t.Fatalf("advanced i18n island is missing %q", key)
		}
	}
	// The advanced tab also carries the shared page primitives, which the
	// registry editor's badges and hint rows style against.
	if !strings.Contains(body, "/css/console-shared.css") {
		t.Fatal("settings page does not load the shared style block")
	}
}

func TestSettingsUpdatesRendersRealUI(t *testing.T) {
	handler, _ := newTestHandler(t)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/settings?tab=updates", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{
		`id="settings-updates"`,
		`id="settings-upd-check"`,
		`id="settings-upd-install"`,
		// Stage H2 makes rollback real: the control ships from the start and is
		// revealed by JS on hostd hosts.
		`id="settings-upd-rollback"`,
		// Apply progress rides the same island.
		`id="settings-upd-progress"`,
		// The host service controls ride the same permission gate as the API.
		`id="settings-hostops"`,
		"/js/settings.js",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("updates tab is missing %q", want)
		}
	}
	if strings.Contains(body, "settings-deferred") {
		t.Fatal("updates tab still renders the deferred placeholder")
	}
}

func TestSettingsUpdatesI18nIslandParses(t *testing.T) {
	handler, _ := newTestHandler(t)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/settings?tab=updates", nil))
	body := rec.Body.String()
	start := strings.Index(body, `id="settings-updates-i18n"`)
	if start < 0 {
		t.Fatal("updates i18n island missing")
	}
	open := strings.Index(body[start:], ">")
	close := strings.Index(body[start:], "</script>")
	if open < 0 || close < 0 || close < open {
		t.Fatal("updates i18n island is malformed")
	}
	raw := strings.TrimSpace(body[start+open+1 : start+close])
	var island map[string]string
	if err := json.Unmarshal([]byte(raw), &island); err != nil {
		t.Fatalf("updates i18n island is not a JSON string map: %v", err)
	}
	for _, key := range []string{
		"checking", "upToDate", "behind", "baselineUnknown", "pending", "hostOff",
		"restartService", "hostUnavailable",
		// Stage H2 apply/rollback keys.
		"rollback", "rollbackConfirm", "busy", "applying", "restarting",
		"applyDone", "applyDoneRestarted", "stageStaging", "stageVerified",
		"stageDeploying", "stageSwapDone", "stageRollbackDone", "stageRestarting",
		"stageRestartFailed",
	} {
		if island[key] == "" {
			t.Fatalf("updates i18n island is missing %q", key)
		}
	}
}

// Without server.config the updates page stays readable but the privileged
// service-control card is not rendered (parity D1 gating).
func TestSettingsUpdatesHidesHostOpsWithoutPermission(t *testing.T) {
	renderer, err := New(Options{ProductVersion: "9.9.9", AppName: "BetterDesk"})
	if err != nil {
		t.Fatalf("New renderer: %v", err)
	}
	handler := NewHandler(http.NotFoundHandler(), nil, renderer, HandlerOptions{
		Identity: func(*http.Request) (*Viewer, bool) {
			return &Viewer{
				Username:      "reader",
				Role:          "viewer",
				Permissions:   map[string]bool{},
				SectionAccess: map[string]int{"settings": 2},
				SectionRead:   map[string]string{},
			}, true
		},
	})
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/settings?tab=updates", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	if strings.Contains(body, `id="settings-hostops"`) {
		t.Fatal("host service controls rendered without server.config")
	}
	if !strings.Contains(body, `id="settings-updates"`) {
		t.Fatal("updates card missing for a settings-section reader")
	}
}
