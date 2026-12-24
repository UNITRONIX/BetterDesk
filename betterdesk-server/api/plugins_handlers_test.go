package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/unitronix/betterdesk-server/auth"
	"github.com/unitronix/betterdesk-server/config"
	"github.com/unitronix/betterdesk-server/peer"
	"github.com/unitronix/betterdesk-server/plugins"
)

const apiTestPluginManifest = `{
  "api_version": 1,
  "id": "demo-plugin",
  "name": "Demo Plugin",
  "version": "1.0.0",
  "description": "Inventory test plugin",
  "pages": [{
    "slug": "index",
    "title": "Demo Page",
    "icon": "extension",
    "nav_section": "tools",
    "permission": "server.config",
    "body": "page.html"
  }],
  "hooks": {
    "events": ["peer_online", "peer_offline"],
    "url": "http://127.0.0.1:8787/hooks/demo",
    "secret": "inventory-test-secret-value-00012345"
  }
}`

func writeAPITestPlugins(t *testing.T) *plugins.Registry {
	t.Helper()
	root := t.TempDir()
	dir := filepath.Join(root, "demo-plugin")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "plugin.json"), []byte(apiTestPluginManifest), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "page.html"), []byte("<p>demo</p>"), 0o644); err != nil {
		t.Fatal(err)
	}
	// A second directory that fails validation must be listed with its error.
	broken := filepath.Join(root, "broken-plugin")
	if err := os.MkdirAll(broken, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(broken, "plugin.json"), []byte(`{"api_version": 9}`), 0o644); err != nil {
		t.Fatal(err)
	}
	return plugins.Load(root)
}

// pluginInventoryHandler mounts the list handler behind the real permission
// wrapper with a role injected the same way the panel middleware does.
func pluginInventoryHandler(srv *Server, username, role string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := context.WithValue(r.Context(), ctxKeyRole, role)
		ctx = context.WithValue(ctx, ctxKeyUsername, username)
		srv.requirePermission(auth.PermServerConfig, srv.handleListPlugins)(w, r.WithContext(ctx))
	})
}

func TestListPluginsInventory(t *testing.T) {
	database := testSetupDB(t)
	t.Cleanup(func() { database.Close() })
	srv := New(config.DefaultConfig(), database, peer.NewMap(), nil, "test")
	srv.SetPluginRegistry(writeAPITestPlugins(t))

	rec := httptest.NewRecorder()
	pluginInventoryHandler(srv, "plugin-admin", auth.RoleAdmin).
		ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/panel/plugins", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "inventory-test-secret-value") {
		t.Fatal("plugin inventory leaked the hook secret")
	}
	var body struct {
		Plugins []pluginView `json:"plugins"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v (%s)", err, rec.Body.String())
	}
	if len(body.Plugins) != 2 {
		t.Fatalf("plugins = %#v, want loaded + broken", body.Plugins)
	}
	var loaded, broken *pluginView
	for i := range body.Plugins {
		switch body.Plugins[i].Status {
		case string(plugins.StatusLoaded):
			loaded = &body.Plugins[i]
		case string(plugins.StatusInvalid):
			broken = &body.Plugins[i]
		}
	}
	if loaded == nil || loaded.ID != "demo-plugin" || len(loaded.Pages) != 1 || loaded.Pages[0].Path != "/plugins/demo-plugin" {
		t.Fatalf("loaded plugin = %#v", loaded)
	}
	if loaded.Hooks == nil || len(loaded.Hooks.Events) != 2 || loaded.Hooks.URL == "" {
		t.Fatalf("loaded hooks = %#v", loaded.Hooks)
	}
	if broken == nil || broken.Error == "" {
		t.Fatalf("broken plugin = %#v", broken)
	}
}

func TestListPluginsRoleGatingAndEmptyRegistry(t *testing.T) {
	database := testSetupDB(t)
	t.Cleanup(func() { database.Close() })
	srv := New(config.DefaultConfig(), database, peer.NewMap(), nil, "test")

	rec := httptest.NewRecorder()
	pluginInventoryHandler(srv, "plugin-user", auth.RoleUser).
		ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/panel/plugins", nil))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("role=user status = %d, want 403", rec.Code)
	}

	rec = httptest.NewRecorder()
	pluginInventoryHandler(srv, "plugin-admin", auth.RoleAdmin).
		ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/panel/plugins", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("nil registry status = %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), `"plugins":[]`) {
		t.Fatalf("nil registry body = %s, want an empty plugins array", rec.Body.String())
	}
}
