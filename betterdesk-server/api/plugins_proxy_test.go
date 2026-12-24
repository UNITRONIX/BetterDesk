package api

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/unitronix/betterdesk-server/auth"
	"github.com/unitronix/betterdesk-server/config"
	"github.com/unitronix/betterdesk-server/peer"
	"github.com/unitronix/betterdesk-server/plugins"
)

type proxyCapture struct {
	method, path, rawQuery, body string
	user, role, plugin, prefix   string
	cookie, authz                string
}

func writeTestPlugin(t *testing.T, manifest plugins.Manifest, files map[string]string) *plugins.Registry {
	t.Helper()
	root := t.TempDir()
	dir := filepath.Join(root, manifest.ID)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "plugin.json"), raw, 0o644); err != nil {
		t.Fatal(err)
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	reg := plugins.Load(root)
	if len(manifest.Pages) > 0 && reg.Count() == 0 {
		t.Fatalf("plugin failed to load: %#v", reg.Plugins())
	}
	return reg
}

func newProxyBackend(t *testing.T) (*httptest.Server, <-chan proxyCapture) {
	t.Helper()
	ch := make(chan proxyCapture, 4)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		ch <- proxyCapture{
			method:   r.Method,
			path:     r.URL.Path,
			rawQuery: r.URL.RawQuery,
			body:     string(body),
			user:     r.Header.Get("X-BetterDesk-User"),
			role:     r.Header.Get("X-BetterDesk-Role"),
			plugin:   r.Header.Get("X-BetterDesk-Plugin"),
			prefix:   r.Header.Get("X-BetterDesk-Forwarded-Prefix"),
			cookie:   r.Header.Get("Cookie"),
			authz:    r.Header.Get("Authorization"),
		}
		w.Header().Set("X-Plugin-Reply", "yes")
		w.Header().Set("Set-Cookie", "plugin=1; Path=/")
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	t.Cleanup(srv.Close)
	return srv, ch
}

func callPluginProxy(t *testing.T, srv *Server, role, method, rest, query, body string, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	target := "/api/plugins/" + rest
	if query != "" {
		target += "?" + query
	}
	req := httptest.NewRequest(method, target, reader)
	req.SetPathValue("rest", rest)
	ctx := context.WithValue(req.Context(), ctxKeyRole, role)
	ctx = context.WithValue(ctx, ctxKeyUsername, "proxy-admin")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	srv.handlePluginProxy(rec, req.WithContext(ctx))
	return rec
}

func TestPluginProxyForwardsRequestAndStripsSession(t *testing.T) {
	backend, captures := newProxyBackend(t)
	manifest := plugins.Manifest{
		APIVersion: plugins.APIVersion, ID: "proxy-plugin", Name: "Proxy Plugin", Version: "1.0.0",
		Service: &plugins.ServiceManifest{URL: backend.URL},
	}
	reg := writeTestPlugin(t, manifest, nil)
	mgr := reg.StartServices(t.Context())
	if mgr == nil {
		t.Fatal("StartServices returned nil for an external service")
	}
	defer mgr.Stop()
	srv := &Server{}
	srv.SetPluginRegistry(reg)

	rec := callPluginProxy(t, srv, auth.RoleAdmin, http.MethodPost, "proxy-plugin/echo", "x=1", "hello", map[string]string{
		"Cookie":        "bd_session=secret",
		"Authorization": "Bearer secret-token",
		"Content-Type":  "text/plain",
		"X-Custom":      "kept",
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("X-Plugin-Reply") != "yes" || rec.Body.String() != `{"ok":true}` {
		t.Fatalf("response not forwarded: headers=%v body=%s", rec.Header(), rec.Body.String())
	}
	if rec.Header().Get("Set-Cookie") != "" {
		t.Fatal("plugin Set-Cookie leaked to the console response")
	}

	select {
	case got := <-captures:
		if got.method != http.MethodPost || got.path != "/echo" || got.rawQuery != "x=1" || got.body != "hello" {
			t.Fatalf("request = %#v", got)
		}
		if got.user != "proxy-admin" || got.role != auth.RoleAdmin || got.plugin != "proxy-plugin" ||
			got.prefix != "/api/plugins/proxy-plugin" {
			t.Fatalf("identity headers = %#v", got)
		}
		if got.cookie != "" || got.authz != "" {
			t.Fatalf("console credentials reached the plugin: cookie=%q authz=%q", got.cookie, got.authz)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("backend never received the proxied request")
	}
}

func TestPluginProxyPermissionGate(t *testing.T) {
	backend, captures := newProxyBackend(t)

	// Default permission is server.config: operator lacks it.
	regDefault := writeTestPlugin(t, plugins.Manifest{
		APIVersion: plugins.APIVersion, ID: "gated-plugin", Name: "Gated", Version: "1.0.0",
		Service: &plugins.ServiceManifest{URL: backend.URL},
	}, nil)
	mgr := regDefault.StartServices(t.Context())
	if mgr == nil {
		t.Fatal("StartServices returned nil")
	}
	defer mgr.Stop()
	srvDefault := &Server{}
	srvDefault.SetPluginRegistry(regDefault)

	rec := callPluginProxy(t, srvDefault, auth.RoleOperator, http.MethodGet, "gated-plugin/echo", "", "", nil)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("operator with default permission status = %d, want 403", rec.Code)
	}
	select {
	case got := <-captures:
		t.Fatalf("denied request reached the plugin: %#v", got)
	default:
	}
	if rec := callPluginProxy(t, srvDefault, auth.RoleAdmin, http.MethodGet, "gated-plugin/echo", "", "", nil); rec.Code != http.StatusCreated {
		t.Fatalf("admin status = %d, want 201", rec.Code)
	}
	<-captures

	// A service may lower its gate to a permission operators hold.
	regLow := writeTestPlugin(t, plugins.Manifest{
		APIVersion: plugins.APIVersion, ID: "lowgate-plugin", Name: "Low Gate", Version: "1.0.0",
		Service: &plugins.ServiceManifest{URL: backend.URL, Permission: auth.PermDeviceView},
	}, nil)
	mgrLow := regLow.StartServices(t.Context())
	if mgrLow == nil {
		t.Fatal("StartServices returned nil")
	}
	defer mgrLow.Stop()
	srvLow := &Server{}
	srvLow.SetPluginRegistry(regLow)
	if rec := callPluginProxy(t, srvLow, auth.RoleOperator, http.MethodGet, "lowgate-plugin/echo", "", "", nil); rec.Code != http.StatusCreated {
		t.Fatalf("operator with device.view status = %d, want 201", rec.Code)
	}
	<-captures
}

func TestPluginProxyErrors(t *testing.T) {
	// No registry at all.
	srv := &Server{}
	if rec := callPluginProxy(t, srv, auth.RoleAdmin, http.MethodGet, "any-plugin/x", "", "", nil); rec.Code != http.StatusNotFound {
		t.Fatalf("nil registry status = %d, want 404", rec.Code)
	}

	// Registry with a plugin that has no service.
	regNoService := writeTestPlugin(t, plugins.Manifest{
		APIVersion: plugins.APIVersion, ID: "page-only", Name: "Page Only", Version: "1.0.0",
		Pages: []plugins.PageManifest{{Title: "Page", Body: "page.html"}},
	}, map[string]string{"page.html": "<p>page</p>"})
	srv.SetPluginRegistry(regNoService)
	if rec := callPluginProxy(t, srv, auth.RoleAdmin, http.MethodGet, "missing-plugin/x", "", "", nil); rec.Code != http.StatusNotFound {
		t.Fatalf("unknown plugin status = %d, want 404", rec.Code)
	}
	if rec := callPluginProxy(t, srv, auth.RoleAdmin, http.MethodGet, "page-only/x", "", "", nil); rec.Code != http.StatusNotFound {
		t.Fatalf("plugin without service status = %d, want 404", rec.Code)
	}

	// Service declared but not started: unavailable.
	regNotStarted := writeTestPlugin(t, plugins.Manifest{
		APIVersion: plugins.APIVersion, ID: "stopped-plugin", Name: "Stopped", Version: "1.0.0",
		Service: &plugins.ServiceManifest{URL: "http://127.0.0.1:9"},
	}, nil)
	srvStopped := &Server{}
	srvStopped.SetPluginRegistry(regNotStarted)
	if rec := callPluginProxy(t, srvStopped, auth.RoleAdmin, http.MethodGet, "stopped-plugin/x", "", "", nil); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("unstarted service status = %d, want 503", rec.Code)
	}
}

func TestPluginInventoryShowsInjectAndService(t *testing.T) {
	backend, _ := newProxyBackend(t)
	reg := writeTestPlugin(t, plugins.Manifest{
		APIVersion: plugins.APIVersion, ID: "rich-plugin", Name: "Rich Plugin", Version: "2.0.0",
		Inject: &plugins.InjectManifest{
			Slots:        []plugins.SlotManifest{{Name: "dashboard.widgets", Body: "widget.html"}},
			SettingsTabs: []plugins.SettingsTabManifest{{ID: "rich-tab", Title: "Rich", Body: "tab.html"}},
		},
		Service: &plugins.ServiceManifest{
			URL:        backend.URL,
			Env:        map[string]string{"API_TOKEN": "super-secret-token-value"},
			Permission: auth.PermDeviceView,
		},
	}, map[string]string{
		"widget.html": "<div>w</div>",
		"tab.html":    "<div>t</div>",
	})

	database := testSetupDB(t)
	t.Cleanup(func() { database.Close() })
	srv := New(config.DefaultConfig(), database, peer.NewMap(), nil, "test")
	srv.SetPluginRegistry(reg)

	rec := httptest.NewRecorder()
	pluginInventoryHandler(srv, "plugin-admin", auth.RoleAdmin).
		ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/panel/plugins", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "super-secret-token-value") {
		t.Fatal("plugin inventory leaked service env values")
	}
	var body struct {
		Plugins []pluginView `json:"plugins"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(body.Plugins) != 1 {
		t.Fatalf("plugins = %#v", body.Plugins)
	}
	view := body.Plugins[0]
	if view.Inject == nil || len(view.Inject.Slots) != 1 || view.Inject.Slots[0] != "dashboard.widgets" ||
		len(view.Inject.SettingsTabs) != 1 || view.Inject.SettingsTabs[0] != "rich-tab" {
		t.Fatalf("inject view = %#v", view.Inject)
	}
	if view.Service == nil || view.Service.Mode != "external" || view.Service.Permission != auth.PermDeviceView ||
		view.Service.URL != backend.URL || view.Service.Running {
		t.Fatalf("service view before start = %#v", view.Service)
	}

	mgr := reg.StartServices(t.Context())
	if mgr == nil {
		t.Fatal("StartServices returned nil")
	}
	defer mgr.Stop()
	rec = httptest.NewRecorder()
	pluginInventoryHandler(srv, "plugin-admin", auth.RoleAdmin).
		ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/panel/plugins", nil))
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if body.Plugins[0].Service == nil || !body.Plugins[0].Service.Running {
		t.Fatalf("service view after start = %#v", body.Plugins[0].Service)
	}
}
