package web

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const injectPluginManifest = `{
  "api_version": 1,
  "id": "inject-plugin",
  "name": "Inject Plugin",
  "version": "1.2.3",
  "inject": {
    "permission": "server.config",
    "styles": ["theme.css"],
    "scripts": ["init.js"],
    "slots": [
      {"name": "console.shell.before", "body": "shell.html"},
      {"name": "dashboard.widgets", "body": "widget.html", "permission": "device.view"},
      {"name": "dashboard.sidebar", "body": "sidebar.html"},
      {"name": "devices.toolbar", "body": "toolbar.html"},
      {"name": "login.after", "body": "gated-login.html"}
    ],
    "settings_tabs": [
      {"id": "example-tab", "title": "Example Tab", "icon": "science", "body": "tab.html"}
    ]
  }
}`

const loginPluginManifest = `{
  "api_version": 1,
  "id": "login-plugin",
  "name": "Login Plugin",
  "version": "1.0.0",
  "inject": {
    "slots": [{"name": "login.after", "body": "login.html"}]
  }
}`

func writeInjectionPlugins(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	write := func(dir, manifest string, files map[string]string) {
		full := filepath.Join(root, dir)
		if err := os.MkdirAll(full, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(full, "plugin.json"), []byte(manifest), 0o644); err != nil {
			t.Fatal(err)
		}
		for name, body := range files {
			if err := os.WriteFile(filepath.Join(full, name), []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	write("inject-plugin", injectPluginManifest, map[string]string{
		"theme.css":        ".plug{}",
		"init.js":          "window.__plug = 1;",
		"shell.html":       `<div class="plug-shell">shell-before</div>`,
		"widget.html":      `<div class="plug-widget">widget</div>`,
		"sidebar.html":     `<div class="plug-side">side</div>`,
		"toolbar.html":     `<div class="plug-toolbar">toolbar</div>`,
		"tab.html":         `<div class="plug-tab">tab body</div>`,
		"gated-login.html": `<p class="plug-gated-login">gated</p>`,
	})
	write("login-plugin", loginPluginManifest, map[string]string{
		"login.html": `<p class="plug-login-note">welcome note</p>`,
	})
	return root
}

func TestPluginInjectionsRenderOnConsolePages(t *testing.T) {
	dir := writeInjectionPlugins(t)
	viewer := pluginTestViewer(
		map[string]bool{"server.config": true, "device.view": true},
		map[string]int{"devices": 2, "settings": 2},
	)
	handler := newPluginTestHandler(t, dir, viewer, true)

	get := func(target string) string {
		t.Helper()
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, target, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: status = %d, body = %s", target, rec.Code, rec.Body.String())
		}
		return rec.Body.String()
	}

	dashboard := get("/")
	for _, want := range []string{
		`/plugins/inject-plugin/assets/theme.css?v=1.2.3`,
		`/plugins/inject-plugin/assets/init.js?v=1.2.3`,
		`<div class="plug-shell">shell-before</div>`,
		`<div class="plug-widget">widget</div>`,
		`<div class="plug-side">side</div>`,
	} {
		if !strings.Contains(dashboard, want) {
			t.Errorf("dashboard is missing %q", want)
		}
	}
	if strings.Contains(dashboard, "plug-login-note") || strings.Contains(dashboard, "plug-gated-login") {
		t.Error("login-only slots leaked into the authenticated shell")
	}

	devices := get("/devices")
	if !strings.Contains(devices, `<div class="plug-toolbar">toolbar</div>`) {
		t.Error("devices toolbar injection missing")
	}

	settings := get("/settings")
	if !strings.Contains(settings, `href="/settings?tab=example-tab"`) || !strings.Contains(settings, "Example Tab") {
		t.Error("plugin settings tab button missing")
	}
	if strings.Contains(settings, "plug-tab") {
		t.Error("plugin settings tab body rendered before the tab is selected")
	}

	pluginTab := get("/settings?tab=example-tab")
	if !strings.Contains(pluginTab, `data-plugin-tab="example-tab"`) || !strings.Contains(pluginTab, `<div class="plug-tab">tab body</div>`) {
		t.Error("plugin settings tab body missing when selected")
	}

	fallback := get("/settings?tab=does-not-exist")
	if !strings.Contains(fallback, `data-tab="general"`) {
		t.Error("unknown settings tab did not fall back to general")
	}
}

func TestPluginInjectionGates(t *testing.T) {
	dir := writeInjectionPlugins(t)
	// server.config passes the injection gate; device.view does not, so the
	// dashboard widget (slot-level override) stays hidden.
	viewer := pluginTestViewer(map[string]bool{"server.config": true}, map[string]int{"devices": 2, "settings": 2})
	handler := newPluginTestHandler(t, dir, viewer, true)

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "plug-shell") {
		t.Error("injection allowed by the plugin gate was not rendered")
	}
	if strings.Contains(body, "plug-widget") {
		t.Error("slot gated by device.view rendered for a viewer without the permission")
	}

	// Without server.config nothing from the plugin may render.
	denied := newPluginTestHandler(t, dir, pluginTestViewer(map[string]bool{}, map[string]int{"devices": 2, "settings": 2}), true)
	rec = httptest.NewRecorder()
	denied.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("denied status = %d", rec.Code)
	}
	if body := rec.Body.String(); strings.Contains(body, "/plugins/inject-plugin/assets/") || strings.Contains(body, "plug-shell") {
		t.Error("gated injection leaked to an unauthorized viewer")
	}
	rec = httptest.NewRecorder()
	denied.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/settings?tab=example-tab", nil))
	if strings.Contains(rec.Body.String(), "example-tab") && strings.Contains(rec.Body.String(), "plug-tab") {
		t.Error("gated settings tab rendered for an unauthorized viewer")
	}
}

func TestPluginLoginInjectionIsPublicAndGateFreeOnly(t *testing.T) {
	dir := writeInjectionPlugins(t)
	handler := newPluginTestHandler(t, dir, nil, false)

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/login", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("login status = %d", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, `<p class="plug-login-note">welcome note</p>`) {
		t.Error("gate-free login.after slot was not rendered on the login page")
	}
	if strings.Contains(body, "plug-gated-login") {
		t.Error("permission-gated login slot rendered to an anonymous visitor")
	}
}
