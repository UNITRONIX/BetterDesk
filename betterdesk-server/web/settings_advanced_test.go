package web

// Advanced-tab parity tests: the Go console renders the registry-driven
// settings editor for ?tab=advanced, while the updates tab keeps its
// hostd-deferred notice.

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

func TestSettingsUpdatesKeepsDeferredNotice(t *testing.T) {
	handler, _ := newTestHandler(t)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/settings?tab=updates", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "settings-deferred") {
		t.Fatal("updates tab lost its deferred notice")
	}
	if strings.Contains(body, `id="settings-advanced"`) {
		t.Fatal("updates tab renders the advanced editor")
	}
}
