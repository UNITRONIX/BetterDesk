package web

// Contract tests for the fleet and agents pages ported off the Node console.
// They render for every role that may open the section, never fall through to
// the migration notice, and gate the management affordances on permissions.

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func fleetAgentsIdentity(perms map[string]bool) func(*http.Request) (*Viewer, bool) {
	sections := map[string]int{}
	for _, section := range []string{"fleet", "agents", "devices", "registrations", "settings"} {
		sections[section] = 2
	}
	return func(*http.Request) (*Viewer, bool) {
		return &Viewer{
			Username:      "operator",
			Role:          "operator",
			Permissions:   perms,
			SectionAccess: sections,
			SectionRead:   map[string]string{},
		}, true
	}
}

func TestFleetPageRendersWithoutMigrationNotice(t *testing.T) {
	renderer, err := New(Options{ProductVersion: "9.9.9", AppName: "BetterDesk"})
	if err != nil {
		t.Fatalf("New renderer: %v", err)
	}
	perms := map[string]bool{"org.manage_devices": true, "device.view": true, "server.config": true, "device.connect": true}
	handler := NewHandler(http.NotFoundHandler(), nil, renderer, HandlerOptions{
		Identity: fleetAgentsIdentity(perms),
		NodeURL:  "http://node.test:5000",
	})

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/fleet", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	body := rec.Body.String()
	if strings.Contains(body, "migration-page") {
		t.Fatal("fleet page still renders the Node migration notice")
	}
	for _, want := range []string{`id="fleet-page"`, `/js/fleet.js`, `/css/fleet.css`, `/css/console-shared.css`, `id="fleet-nodes-body"`, `id="fleet-i18n"`} {
		if !strings.Contains(body, want) {
			t.Fatalf("fleet page is missing %q", want)
		}
	}

	// The groups tab is gated on server.config.
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/fleet?tab=groups", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("groups tab status = %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), `id="fleet-groups"`) {
		t.Fatal("fleet groups tab did not render for a server.config viewer")
	}
}

func TestFleetPageDeniedWithoutSection(t *testing.T) {
	renderer, err := New(Options{ProductVersion: "9.9.9", AppName: "BetterDesk"})
	if err != nil {
		t.Fatalf("New renderer: %v", err)
	}
	handler := NewHandler(http.NotFoundHandler(), nil, renderer, HandlerOptions{
		Identity: func(*http.Request) (*Viewer, bool) {
			return &Viewer{Username: "locked", Role: "viewer", Permissions: map[string]bool{}, SectionRead: map[string]string{"fleet": "org.manage_devices"}}, true
		},
	})
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/fleet", nil))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403", rec.Code)
	}
}

func TestAgentsPageRendersAndGatesWrites(t *testing.T) {
	renderer, err := New(Options{ProductVersion: "9.9.9", AppName: "BetterDesk"})
	if err != nil {
		t.Fatalf("New renderer: %v", err)
	}

	// A read-only viewer (no device.edit) must not see the enrollment form.
	handler := NewHandler(http.NotFoundHandler(), nil, renderer, HandlerOptions{
		Identity: fleetAgentsIdentity(map[string]bool{"device.view": true}),
	})
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/agents", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	body := rec.Body.String()
	if strings.Contains(body, "migration-page") {
		t.Fatal("agents page still renders the Node migration notice")
	}
	for _, want := range []string{`id="agents-page"`, `/js/agents.js`, `/css/console-shared.css`, `id="agents-browser-body"`, `id="agents-mesh-online"`} {
		if !strings.Contains(body, want) {
			t.Fatalf("agents page is missing %q", want)
		}
	}
	// The yes/no labels come from the i18n island (common.yes/common.no), not
	// from untranslated literals in agents.js.
	if !strings.Contains(body, `"yes":`) || !strings.Contains(body, `"no":`) {
		t.Fatal("agents i18n island is missing the yes/no labels")
	}
	if strings.Contains(body, `id="agents-enroll-form"`) {
		t.Fatal("agents page shows the enrollment form without device.edit")
	}

	// With device.edit the form appears.
	handler = NewHandler(http.NotFoundHandler(), nil, renderer, HandlerOptions{
		Identity: fleetAgentsIdentity(map[string]bool{"device.view": true, "device.edit": true}),
	})
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/agents", nil))
	if !strings.Contains(rec.Body.String(), `id="agents-enroll-form"`) {
		t.Fatal("agents page hides the enrollment form from device.edit")
	}
}
