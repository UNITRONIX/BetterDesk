package web

// Helpdesk overview page tests (Gate A closure): the /helpdesk page renders the
// real overview surface for a tickets-section viewer, the i18n island parses,
// the tickets board links back to it, and a viewer without tickets-section
// access is rejected (parity D1 style).

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestHelpdeskPageRendersOverview(t *testing.T) {
	handler, _ := newTestHandler(t)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/helpdesk", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{
		`id="helpdesk-page"`,
		`id="hd-kpi-open"`,
		`id="hd-kpi-resolved-week"`,
		`id="hd-sla-meter"`,
		`id="hd-attention-list"`,
		`id="hd-team-body"`,
		`id="hd-org-list"`,
		`id="helpdesk-i18n"`,
		`/js/helpdesk.js`,
		`/css/helpdesk.css`,
		// The tickets board tab link (module cross-link) is unconditional.
		`href="/tickets"`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("helpdesk page is missing %q", want)
		}
	}
	if strings.Contains(body, "migration-page") {
		t.Fatal("helpdesk renders the migration placeholder")
	}

	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/tickets", nil))
	if !strings.Contains(rec.Body.String(), `href="/helpdesk"`) {
		t.Fatal("tickets board lost the overview tab link")
	}
}

func TestHelpdeskI18nIslandParses(t *testing.T) {
	handler, _ := newTestHandler(t)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/helpdesk", nil))
	body := rec.Body.String()
	start := strings.Index(body, `id="helpdesk-i18n"`)
	if start < 0 {
		t.Fatal("helpdesk i18n island missing")
	}
	open := strings.Index(body[start:], ">")
	close := strings.Index(body[start:], "</script>")
	if open < 0 || close < 0 || close < open {
		t.Fatal("helpdesk i18n island is malformed")
	}
	var island map[string]string
	if err := json.Unmarshal([]byte(strings.TrimSpace(body[start+open+1:start+close])), &island); err != nil {
		t.Fatalf("helpdesk i18n island is not a JSON string map: %v", err)
	}
	for _, key := range []string{"loadError", "slaNoData", "slaDetail", "unassignedLabel", "overdueSuffix", "orgsCount"} {
		if island[key] == "" {
			t.Fatalf("helpdesk i18n island is missing %q", key)
		}
	}
}

func TestHelpdeskDeniedWithoutSection(t *testing.T) {
	renderer, err := New(Options{ProductVersion: "9.9.9", AppName: "BetterDesk"})
	if err != nil {
		t.Fatalf("New renderer: %v", err)
	}
	handler := NewHandler(http.NotFoundHandler(), nil, renderer, HandlerOptions{
		Identity: func(*http.Request) (*Viewer, bool) {
			return &Viewer{Username: "locked", Role: "viewer", Permissions: map[string]bool{}, SectionRead: map[string]string{"helpdesk": "helpdesk.read"}}, true
		},
	})
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/helpdesk", nil))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403", rec.Code)
	}
}
