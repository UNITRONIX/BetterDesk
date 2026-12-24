package plugins

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestInjectManifestResolves(t *testing.T) {
	root := t.TempDir()
	m := baseManifest("inject-plugin")
	m.Pages = nil
	m.Inject = &InjectManifest{
		Permission: "device.view",
		Styles:     []string{"theme.css"},
		Scripts:    []string{"init.js"},
		Slots: []SlotManifest{
			{Name: "dashboard.widgets", Body: "widget.html"},
			{Name: "login.after", Body: "login.html"},
		},
		SettingsTabs: []SettingsTabManifest{
			{ID: "example-tab", Title: "Example Tab", Body: "tab.html"},
		},
	}
	writePluginDir(t, root, "inject-plugin", m, map[string]string{
		"theme.css":   "body{}",
		"init.js":     "console.log(1)",
		"widget.html": "<div>widget</div>",
		"login.html":  "<p>login note</p>",
		"tab.html":    "<div>tab body</div>",
	})

	reg := Load(root)
	if reg.Count() != 1 {
		t.Fatalf("Count = %d, failures = %#v", reg.Count(), reg.Plugins())
	}
	injections := reg.Injections()
	if len(injections) != 1 {
		t.Fatalf("Injections() = %#v", injections)
	}
	inj := injections[0]
	if inj.PluginID != "inject-plugin" || inj.PluginVersion != "1.0.0" || inj.Permission != "device.view" {
		t.Fatalf("injection identity = %#v", inj)
	}
	if len(inj.Styles) != 1 || len(inj.Scripts) != 1 {
		t.Fatalf("injection assets = %v %v", inj.Styles, inj.Scripts)
	}
	if len(inj.Slots) != 2 || inj.Slots[0].Name != "dashboard.widgets" || inj.Slots[0].Body != "<div>widget</div>" {
		t.Fatalf("injection slots = %#v", inj.Slots)
	}
	if len(inj.SettingsTabs) != 1 || inj.SettingsTabs[0].ID != "example-tab" ||
		inj.SettingsTabs[0].Icon != "extension" || inj.SettingsTabs[0].Body != "<div>tab body</div>" {
		t.Fatalf("injection tabs = %#v", inj.SettingsTabs)
	}
}

func TestInjectManifestValidation(t *testing.T) {
	baseFiles := map[string]string{"page.html": "<p>ok</p>", "a.html": "<p>a</p>"}
	cases := []struct {
		name   string
		mutate func(*Manifest)
		want   string
	}{
		{"unknown slot", func(m *Manifest) {
			m.Inject = &InjectManifest{Slots: []SlotManifest{{Name: "topbar.nope", Body: "a.html"}}}
		}, "unknown slot name"},
		{"slot traversal", func(m *Manifest) {
			m.Inject = &InjectManifest{Slots: []SlotManifest{{Name: "login.after", Body: "../x.html"}}}
		}, "must be a relative path"},
		{"missing slot file", func(m *Manifest) {
			m.Inject = &InjectManifest{Slots: []SlotManifest{{Name: "login.after", Body: "missing.html"}}}
		}, "file not found"},
		{"reserved tab", func(m *Manifest) {
			m.Inject = &InjectManifest{SettingsTabs: []SettingsTabManifest{{ID: "general", Title: "X", Body: "a.html"}}}
		}, "reserved"},
		{"duplicate tab", func(m *Manifest) {
			m.Inject = &InjectManifest{SettingsTabs: []SettingsTabManifest{
				{ID: "x", Title: "X", Body: "a.html"},
				{ID: "x", Title: "X", Body: "a.html"},
			}}
		}, "duplicate id"},
		{"bad injection gate", func(m *Manifest) {
			m.Inject = &InjectManifest{Permission: "Bad Perm"}
		}, "invalid permission"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			m := baseManifest("inject-case")
			tc.mutate(&m)
			writePluginDir(t, root, "inject-case", m, baseFiles)
			reg := Load(root)
			if reg.Count() != 0 {
				t.Fatalf("plugin loaded despite expected rejection")
			}
			listed := reg.Plugins()
			if len(listed) != 1 || listed[0].Status != StatusInvalid || !strings.Contains(listed[0].Error, tc.want) {
				t.Fatalf("Plugins() = %#v, want error containing %q", listed, tc.want)
			}
		})
	}
}

func TestServiceManifestValidation(t *testing.T) {
	baseFiles := map[string]string{"page.html": "<p>ok</p>"}
	cases := []struct {
		name   string
		mutate func(*Manifest)
		files  map[string]string
		want   string
	}{
		{"neither url nor command", func(m *Manifest) {
			m.Service = &ServiceManifest{}
		}, baseFiles, "exactly one"},
		{"both url and command", func(m *Manifest) {
			m.Service = &ServiceManifest{URL: "http://127.0.0.1:9", Command: []string{"x"}}
		}, baseFiles, "exactly one"},
		{"bad url scheme", func(m *Manifest) {
			m.Service = &ServiceManifest{URL: "ftp://127.0.0.1/x"}
		}, baseFiles, "only http and https"},
		{"empty command argument", func(m *Manifest) {
			m.Service = &ServiceManifest{Command: []string{"python", " "}}
		}, baseFiles, "empty or invalid argument"},
		{"reserved env key", func(m *Manifest) {
			m.Service = &ServiceManifest{Command: []string{"x"}, Env: map[string]string{"BD_PLUGIN_ID": "spoof"}}
		}, baseFiles, "reserved"},
		{"invalid env key", func(m *Manifest) {
			m.Service = &ServiceManifest{Command: []string{"x"}, Env: map[string]string{"1BAD": "v"}}
		}, baseFiles, "invalid variable name"},
		{"workdir traversal", func(m *Manifest) {
			m.Service = &ServiceManifest{Command: []string{"x"}, Workdir: "../other"}
		}, baseFiles, "must be a relative path"},
		{"missing workdir", func(m *Manifest) {
			m.Service = &ServiceManifest{Command: []string{"x"}, Workdir: "bin"}
		}, baseFiles, "not a directory"},
		{"relative health path", func(m *Manifest) {
			m.Service = &ServiceManifest{Command: []string{"x"}, HealthPath: "health"}
		}, baseFiles, "absolute path"},
		{"startup timeout out of range", func(m *Manifest) {
			m.Service = &ServiceManifest{Command: []string{"x"}, StartupTimeoutSeconds: 999}
		}, baseFiles, "between 1 and 120"},
		{"invalid service permission", func(m *Manifest) {
			m.Service = &ServiceManifest{Command: []string{"x"}, Permission: "Bad Perm"}
		}, baseFiles, "invalid permission"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			m := baseManifest("service-case")
			tc.mutate(&m)
			writePluginDir(t, root, "service-case", m, tc.files)
			reg := Load(root)
			if reg.Count() != 0 {
				t.Fatalf("plugin loaded despite expected rejection")
			}
			listed := reg.Plugins()
			if len(listed) != 1 || listed[0].Status != StatusInvalid || !strings.Contains(listed[0].Error, tc.want) {
				t.Fatalf("Plugins() = %#v, want error containing %q", listed, tc.want)
			}
		})
	}
}

// TestHelperPluginService is re-executed as a child process by
// TestManagedServiceLifecycle; it emulates a plugin backend. Outside that test
// (GO_WANT_PLUGIN_SERVICE unset) it returns immediately.
func TestHelperPluginService(t *testing.T) {
	if os.Getenv("GO_WANT_PLUGIN_SERVICE") != "1" {
		return
	}
	addr := os.Getenv("BD_PLUGIN_LISTEN")
	mux := http.NewServeMux()
	mux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	mux.HandleFunc("/info", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{
			"id":       os.Getenv("BD_PLUGIN_ID"),
			"name":     os.Getenv("BD_PLUGIN_NAME"),
			"version":  os.Getenv("BD_PLUGIN_VERSION"),
			"data_dir": os.Getenv("BD_PLUGIN_DATA_DIR"),
			"api_base": os.Getenv("BD_PLUGIN_API_BASE"),
			"listen":   addr,
		})
	})
	if err := http.ListenAndServe(addr, mux); err != nil {
		os.Exit(1)
	}
	os.Exit(0)
}

func TestManagedServiceLifecycle(t *testing.T) {
	root := t.TempDir()
	m := baseManifest("svc-plugin")
	m.Pages = nil
	m.Service = &ServiceManifest{
		Command:               []string{os.Args[0], "-test.run=^TestHelperPluginService$"},
		Env:                   map[string]string{"GO_WANT_PLUGIN_SERVICE": "1"},
		HealthPath:            "/health",
		StartupTimeoutSeconds: 10,
	}
	writePluginDir(t, root, "svc", m, nil)

	reg := Load(root)
	if reg.Count() != 1 {
		t.Fatalf("service plugin failed to load: %#v", reg.Plugins())
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	mgr := reg.StartServices(ctx)
	if mgr == nil {
		t.Fatal("StartServices returned nil for a plugin with a service")
	}
	defer mgr.Stop()

	var endpoint string
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if endpoint = reg.ServiceEndpoint("svc-plugin"); endpoint != "" {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if endpoint == "" {
		t.Fatalf("managed service never became ready; status = %#v", mustStatus(t, reg, "svc-plugin"))
	}

	resp, err := http.Get(endpoint + "/info")
	if err != nil {
		t.Fatalf("GET /info: %v", err)
	}
	defer resp.Body.Close()
	var info map[string]string
	if err := json.NewDecoder(resp.Body).Decode(&info); err != nil {
		t.Fatalf("decode /info: %v", err)
	}
	if info["id"] != "svc-plugin" || info["version"] != "1.0.0" ||
		info["api_base"] != "/api/plugins/svc-plugin" || info["listen"] == "" || info["data_dir"] == "" {
		t.Fatalf("service env = %#v", info)
	}
	if _, err := os.Stat(filepath.Join(root, ".data", "svc-plugin")); err != nil {
		t.Fatalf("plugin data dir was not created: %v", err)
	}
	status := mustStatus(t, reg, "svc-plugin")
	if status.Mode != "managed" || !status.Running || status.PID == 0 || status.Permission != DefaultServicePermission {
		t.Fatalf("status = %#v", status)
	}

	cancel()
	mgr.Stop()
	if got := reg.ServiceEndpoint("svc-plugin"); got != "" {
		t.Fatalf("endpoint still reported after Stop: %q", got)
	}
	if after := mustStatus(t, reg, "svc-plugin"); after.Running {
		t.Fatalf("status still running after Stop: %#v", after)
	}
}

func TestExternalServiceEndpoint(t *testing.T) {
	root := t.TempDir()
	m := baseManifest("ext-plugin")
	m.Pages = nil
	m.Service = &ServiceManifest{URL: "http://127.0.0.1:9", Permission: "device.view"}
	writePluginDir(t, root, "ext", m, nil)

	reg := Load(root)
	if reg.Count() != 1 {
		t.Fatalf("external service plugin failed to load: %#v", reg.Plugins())
	}
	mgr := reg.StartServices(t.Context())
	if mgr == nil {
		t.Fatal("StartServices returned nil for an external service")
	}
	defer mgr.Stop()

	if got := reg.ServiceEndpoint("ext-plugin"); got != "http://127.0.0.1:9" {
		t.Fatalf("Endpoint = %q", got)
	}
	status := mustStatus(t, reg, "ext-plugin")
	if status.Mode != "external" || !status.Running || status.URL != "http://127.0.0.1:9" || status.Permission != "device.view" {
		t.Fatalf("status = %#v", status)
	}
}

func TestStartServicesWithoutServices(t *testing.T) {
	root := t.TempDir()
	writePluginDir(t, root, "plain", baseManifest("plain-plugin"), map[string]string{"page.html": "<p>plain</p>"})
	if mgr := Load(root).StartServices(t.Context()); mgr != nil {
		t.Fatal("StartServices returned a manager for a registry without services")
	}
}

func mustStatus(t *testing.T, reg *Registry, id string) ServiceStatus {
	t.Helper()
	status, ok := reg.ServiceStatus(id)
	if !ok {
		t.Fatalf("ServiceStatus(%q) missing", id)
	}
	return status
}
