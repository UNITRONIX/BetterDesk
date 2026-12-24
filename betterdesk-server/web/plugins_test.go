package web

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/unitronix/betterdesk-server/plugins"
)

const demoPluginManifest = `{
  "api_version": 1,
  "id": "demo-plugin",
  "name": "Demo Plugin",
  "version": "1.0.0",
  "description": "Test plugin",
  "pages": [{
    "slug": "index",
    "title": "Demo Page",
    "icon": "extension",
    "nav_section": "tools",
    "permission": "server.config",
    "body": "page.html",
    "styles": ["page.css"],
    "scripts": ["page.js"]
  }]
}`

func writeDemoPlugin(t *testing.T, manifest string) string {
	t.Helper()
	root := t.TempDir()
	dir := filepath.Join(root, "demo-plugin")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		"plugin.json": manifest,
		"page.html":   `<div class="demo-body">demo plugin body</div>`,
		"page.css":    ".demo-body{}",
		"page.js":     "console.log('demo')",
		"secret.html": "<p>not servable</p>",
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func pluginTestViewer(perms map[string]bool, sections map[string]int) *Viewer {
	return &Viewer{
		Username:      "operator",
		Role:          "admin",
		Permissions:   perms,
		SectionAccess: sections,
		SectionRead:   map[string]string{},
	}
}

func newPluginTestHandler(t *testing.T, dir string, viewer *Viewer, authenticated bool) http.Handler {
	t.Helper()
	renderer, err := New(Options{ProductVersion: "9.9.9", AppName: "BetterDesk"})
	if err != nil {
		t.Fatalf("New renderer: %v", err)
	}
	reg := plugins.Load(dir)
	identity := func(*http.Request) (*Viewer, bool) { return viewer, authenticated }
	return NewHandler(http.NotFoundHandler(), nil, renderer, HandlerOptions{
		Identity: identity,
		Plugins:  reg,
	})
}

func TestPluginPageRendersInShellWithNavAndAssets(t *testing.T) {
	dir := writeDemoPlugin(t, demoPluginManifest)
	handler := newPluginTestHandler(t, dir, pluginTestViewer(map[string]bool{"server.config": true}, nil), true)

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/plugins/demo-plugin", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	for _, want := range []string{
		`id="plugin-demo-plugin-index"`,
		`data-plugin-id="demo-plugin"`,
		`<div class="demo-body">demo plugin body</div>`,
		`<link rel="stylesheet" href="/plugins/demo-plugin/assets/page.css?v=1.0.0">`,
		`<script defer src="/plugins/demo-plugin/assets/page.js?v=1.0.0"></script>`,
		`window.BetterDeskPlugin = {`,
		`href="/plugins/demo-plugin"`,
		`Demo Page`,
		`data-console-page="plugin:demo-plugin:index"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("plugin page is missing %q", want)
		}
	}
}

func TestPluginPageGatedByPermission(t *testing.T) {
	dir := writeDemoPlugin(t, demoPluginManifest)

	denied := newPluginTestHandler(t, dir, pluginTestViewer(map[string]bool{}, map[string]int{"devices": 2}), true)
	rec := httptest.NewRecorder()
	denied.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/plugins/demo-plugin", nil))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403", rec.Code)
	}
	shell := httptest.NewRecorder()
	denied.ServeHTTP(shell, httptest.NewRequest(http.MethodGet, "/account", nil))
	if shell.Code != http.StatusOK {
		t.Fatalf("shell status = %d", shell.Code)
	}
	if strings.Contains(shell.Body.String(), "/plugins/demo-plugin") {
		t.Error("denied viewer still sees the plugin nav entry")
	}

	rec = httptest.NewRecorder()
	denied.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/plugins/demo-plugin/assets/page.js", nil))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("asset status = %d, want 403", rec.Code)
	}
}

func TestPluginPageRequiresAuthentication(t *testing.T) {
	dir := writeDemoPlugin(t, demoPluginManifest)
	handler := newPluginTestHandler(t, dir, nil, false)

	for _, target := range []string{"/plugins/demo-plugin", "/plugins/demo-plugin/assets/page.js"} {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, target, nil))
		if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/login" {
			t.Fatalf("%s: status = %d location = %q, want 303 /login", target, rec.Code, rec.Header().Get("Location"))
		}
	}
}

func TestPluginAssetServing(t *testing.T) {
	dir := writeDemoPlugin(t, demoPluginManifest)
	handler := newPluginTestHandler(t, dir, pluginTestViewer(map[string]bool{"server.config": true}, nil), true)

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/plugins/demo-plugin/assets/page.js", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("asset status = %d", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/javascript") {
		t.Fatalf("asset content-type = %q", ct)
	}
	if rec.Body.String() != "console.log('demo')" {
		t.Fatalf("asset body = %q", rec.Body.String())
	}

	for _, target := range []string{
		"/plugins/demo-plugin/assets/../plugin.json",
		"/plugins/demo-plugin/assets/%2e%2e/plugin.json",
		"/plugins/demo-plugin/assets/secret.html",
		"/plugins/demo-plugin/assets/missing.js",
	} {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, target, nil))
		if rec.Code != http.StatusNotFound {
			t.Errorf("%s: status = %d, want 404", target, rec.Code)
		}
	}
}

func TestPluginUnknownRoutesAndDisabledPlugin(t *testing.T) {
	dir := writeDemoPlugin(t, demoPluginManifest)
	handler := newPluginTestHandler(t, dir, pluginTestViewer(map[string]bool{"server.config": true}, nil), true)
	for _, target := range []string{
		"/plugins/demo-plugin/unknown",
		"/plugins/missing-plugin",
		"/plugins/demo-plugin/assets",
	} {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, target, nil))
		if rec.Code != http.StatusNotFound {
			t.Errorf("%s: status = %d, want 404", target, rec.Code)
		}
	}

	disabledManifest := strings.Replace(demoPluginManifest, `"api_version": 1,`, `"api_version": 1, "enabled": false,`, 1)
	disabledDir := writeDemoPlugin(t, disabledManifest)
	handled := newPluginTestHandler(t, disabledDir, pluginTestViewer(map[string]bool{"server.config": true}, nil), true)
	rec := httptest.NewRecorder()
	handled.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/plugins/demo-plugin", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("disabled plugin status = %d, want 404", rec.Code)
	}
}

func TestPluginPageHonoursSectionGate(t *testing.T) {
	manifest := strings.Replace(demoPluginManifest, `"permission": "server.config",`, `"section": "devices",`, 1)
	dir := writeDemoPlugin(t, manifest)
	viewer := pluginTestViewer(map[string]bool{}, map[string]int{"devices": 2})
	handler := newPluginTestHandler(t, dir, viewer, true)

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/plugins/demo-plugin", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("section-authorized status = %d, body = %s", rec.Code, rec.Body.String())
	}
}
