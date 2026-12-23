package web

// Webhooks-tab render tests: the settings page carries a 'webhooks' tab with
// the endpoint CRUD surface, the deliveries table, and the i18n island that
// settings.js bindWebhooks() consumes. Gating mirrors the API: without
// server.config the page renders but data-can-write is false, which is what
// hides the write actions client-side.

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func webhooksIsland(t *testing.T, body string) map[string]string {
	t.Helper()
	start := strings.Index(body, `id="settings-webhooks-i18n"`)
	if start < 0 {
		t.Fatal("webhooks i18n island missing")
	}
	open := strings.Index(body[start:], ">")
	close := strings.Index(body[start:], "</script>")
	if open < 0 || close < 0 || close < open {
		t.Fatal("webhooks i18n island is malformed")
	}
	var island map[string]string
	if err := json.Unmarshal([]byte(strings.TrimSpace(body[start+open+1:start+close])), &island); err != nil {
		t.Fatalf("webhooks i18n island is not a JSON string map: %v", err)
	}
	return island
}

func TestSettingsWebhooksTabRenders(t *testing.T) {
	handler, _ := newTestHandler(t)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/settings?tab=webhooks", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{
		`id="settings-webhooks"`,
		`id="settings-wh-table"`,
		`id="settings-webhooks-form-card"`,
		`id="settings-webhooks-deliveries"`,
		`id="settings-webhooks-i18n"`,
		`href="/settings?tab=webhooks"`,
		"/js/settings.js",
		`data-can-write="true"`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("webhooks tab is missing %q", want)
		}
	}
	if strings.Contains(body, "settings-deferred") {
		t.Fatal("webhooks tab still renders the deferred placeholder")
	}
	// The tab list is validated server-side; an unknown tab falls back to general,
	// so 'webhooks' must be one of the accepted values (the marker above proves it).
}

func TestSettingsWebhooksI18nIslandParses(t *testing.T) {
	handler, _ := newTestHandler(t)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/settings?tab=webhooks", nil))
	island := webhooksIsland(t, rec.Body.String())
	for _, key := range []string{
		"testing", "testOk", "testFailed", "created", "updated", "deleted",
		"rotated", "copied", "eventsRequired", "nameRequired", "urlRequired",
		"confirmDelete", "stateEnabled", "stateDisabled", "stateAutoDisabled",
		"failures", "lastSuccess", "lastFailure", "pendingCount", "deliveredCount",
		"failedCount", "testAction", "rotateAction", "historyAction",
		"editAction", "deleteAction", "deliveryTargetAll", "saveEdit",
		// settings.js resetForm() reads these when the form returns to its
		// create state; without them the pl console fell back to English.
		"createTitle", "create",
	} {
		if island[key] == "" {
			t.Fatalf("webhooks i18n island is missing %q", key)
		}
	}
	if !strings.Contains(island["failures"], "%n") {
		t.Fatalf("failures label lost its %%n placeholder: %q", island["failures"])
	}
	// Event labels stay the literal API identifiers in every locale.
	for key, want := range map[string]string{
		"ev.device.online":         "device.online",
		"ev.ticket.created":        "ticket.created",
		"ev.ticket.status_changed": "ticket.status_changed",
		"ev.organization.updated":  "organization.updated",
	} {
		if island[key] != want {
			t.Fatalf("island[%q] = %q, want %q", key, island[key], want)
		}
	}
}

// Without server.config the tab still renders (readers see the endpoint list)
// but the page is flagged read-only so settings.js hides create/edit/delete.
func TestSettingsWebhooksGatingWithoutPermission(t *testing.T) {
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
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/settings?tab=webhooks", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, `data-can-write="false"`) {
		t.Fatal("webhooks tab rendered as writable without server.config")
	}
	if !strings.Contains(body, `id="settings-webhooks"`) {
		t.Fatal("webhooks card missing for a settings-section reader")
	}
}
