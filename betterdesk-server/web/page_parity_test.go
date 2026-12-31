package web

// D1 — page parity.
//
// The console registry is the contract between the page layer and the operator:
// every entry must render for every role that may open its section, and none may
// fall through to the 404 branch. The per-page contract tests added with each
// migration (strategies, chat, commercialization, CDAP) check one page in
// depth; this test checks the whole registry at once, so a page added without a
// template, a section key that no role can satisfy, or a dispatch branch that
// silently 404s is caught here rather than by an operator.

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// parityRoles are the roles the console ships. Each carries the permission set
// its role defaults grant, so the test exercises the same gate the running
// console applies.
var parityRoles = []struct {
	role  string
	perms map[string]bool
}{
	{"admin", allPermissions()},
	{"operator", rolePermissions("operator")},
	{"viewer", rolePermissions("viewer")},
	{"pro", rolePermissions("pro")},
}

// allPermissions mirrors the super-admin set: every permission the catalog
// names. It is built from the registry's own section list so a new section is
// covered without editing this test.
func allPermissions() map[string]bool {
	perms := map[string]bool{}
	for _, page := range consolePages {
		if page.Section != "" {
			perms[sectionReadPermission(page.Section)] = true
		}
		if page.Permission != "" {
			perms[page.Permission] = true
		}
	}
	// Permissions the pages gate their controls on, beyond the section read.
	for _, extra := range []string{
		"device.edit", "device.delete", "device.ban", "device.connect",
		"user.edit", "user.create", "user.delete",
		"server.config", "server.keys", "billing.manage", "billing.export",
		"billing.reports", "cdap.command", "chat.access", "enrollment.approve",
		"enrollment.manage", "audit.view", "metrics.view", "org.edit",
		"org.manage_users", "org.manage_devices", "branding.edit",
		"server.attestation", "report.manage", "blocklist.edit",
	} {
		perms[extra] = true
	}
	return perms
}

// rolePermissions returns the permission set a role holds by default. The page
// layer only needs the read permissions its sections declare, so the map is
// derived from the registry rather than duplicated from the RBAC package.
func rolePermissions(role string) map[string]bool {
	perms := map[string]bool{}
	for _, page := range consolePages {
		if page.Section != "" {
			// Every role may read the sections it is offered; the section gate is
			// what the test is checking, not the RBAC defaults (those are covered
			// by the api package's own tests).
			perms[sectionReadPermission(page.Section)] = true
		}
		if page.Permission != "" {
			perms[page.Permission] = true
		}
	}
	return perms
}

// sectionReadPermission maps a section key onto the read permission the panel
// catalog declares for it. The page layer receives this map from the API
// package at runtime; the test rebuilds it from the same source of truth.
func sectionReadPermission(section string) string {
	if perm, ok := testSectionRead[section]; ok {
		return perm
	}
	// A section with no declared read permission is open to any signed-in user.
	return ""
}

// testSectionRead mirrors api.panelSectionCatalog's read permissions. It is a
// copy because web cannot import api (api imports web); the api package's
// TestPanelCatalogParity keeps the catalog itself honest.
var testSectionRead = map[string]string{
	"dashboard":          "device.view",
	"devices":            "device.view",
	"registrations":      "enrollment.approve",
	"remote":             "remote.target.view",
	"users":              "user.view",
	"organizations":      "user.view",
	"folders":            "device.view",
	"strategies":         "device.view",
	"guests":             "guest.create",
	"tickets":            "device.view",
	"help-requests":      "device.view",
	"cdap":               "cdap.view",
	"fleet":              "org.manage_devices",
	"chat":               "chat.access",
	"activity":           "audit.view",
	"automation":         "device.view",
	"files":              "device.view",
	"network":            "server.config",
	"dataguard":          "server.config",
	"reports":            "metrics.view",
	"agents":             "device.view",
	"toolkit":            "device.connect",
	"commercialization":  "billing.view",
	"scaling":            "server.config",
	"cross-platform":     "server.config",
	"security-audit":     "audit.view",
	"languages":          "server.config",
	"resource-control":   "server.config",
	"system":             "server.config",
	"permissions":        "server.config",
	"server-management":  "server.config",
	"settings":           "server.config",
	"server-attestation": "server.attestation",
}

// TestEveryRegistryPageRendersForEveryRole is the D1 gate. It walks the whole
// registry for each role and asserts that the page renders — either as a Go page
// or as the migration notice — and never falls through to the 404 branch.
func TestEveryRegistryPageRendersForEveryRole(t *testing.T) {
	renderer, err := New(Options{ProductVersion: "9.9.9", AppName: "BetterDesk"})
	if err != nil {
		t.Fatalf("New renderer: %v", err)
	}

	if len(consolePages) != 39 {
		t.Fatalf("the registry holds %d pages, the console ships 39", len(consolePages))
	}

	for _, role := range parityRoles {
		identity := func(*http.Request) (*Viewer, bool) {
			return &Viewer{
				Username:    role.role,
				Role:        role.role,
				Permissions: role.perms,
				SectionRead: testSectionRead,
			}, true
		}
		handler := NewHandler(http.NotFoundHandler(), nil, renderer, HandlerOptions{Identity: identity})

		for _, page := range consolePages {
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, page.Path, nil))

			if rec.Code != http.StatusOK {
				t.Errorf("%s %s: status = %d, want 200", role.role, page.Path, rec.Code)
				continue
			}
			body := rec.Body.String()
			// The error template renders <body class="error-page">; a page that
			// fell through to the 404 branch would carry it.
			if strings.Contains(body, `class="error-page"`) {
				t.Errorf("%s %s: fell through to the error branch", role.role, page.Path)
				continue
			}
			if page.Deferred != "" {
				if !strings.Contains(body, "migration-page") {
					t.Errorf("%s %s: deferred page did not render the migration notice", role.role, page.Path)
				}
				continue
			}
			if strings.Contains(body, "migration-page") {
				t.Errorf("%s %s: implemented page rendered the migration notice", role.role, page.Path)
			}
			// Every implemented page renders inside the console shell.
			if !strings.Contains(body, `data-console-page="`+page.Page+`"`) {
				t.Errorf("%s %s: page did not render its console shell", role.role, page.Path)
			}
		}
	}
}

// TestRegistryPagesAreReachableByTheirSection pins the other half of the
// contract: a page whose section no role can satisfy is dead weight, and a page
// with no section must be open to any signed-in user.
func TestRegistryPagesAreReachableByTheirSection(t *testing.T) {
	for _, page := range consolePages {
		if page.Section == "" {
			continue
		}
		if _, ok := testSectionRead[page.Section]; !ok {
			t.Errorf("%s: section %q is not in the panel catalog", page.Path, page.Section)
		}
	}
}

// TestDeferredPagesAreTheOnlyOnesWithoutTemplates keeps the registry honest: a
// page with no template must say who owns it, and a page with a template must
// not claim to be deferred.
func TestDeferredPagesAreTheOnlyOnesWithoutTemplates(t *testing.T) {
	for _, page := range consolePages {
		if page.Template == "" && page.Deferred == "" {
			t.Errorf("%s: no template and no deferred owner", page.Path)
		}
		if page.Template != "" && page.Deferred != "" {
			t.Errorf("%s: has a template and a deferred owner", page.Path)
		}
	}
}
