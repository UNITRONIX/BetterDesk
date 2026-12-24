package plugins

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func baseManifest(id string) Manifest {
	return Manifest{
		APIVersion: APIVersion,
		ID:         id,
		Name:       "Demo Plugin",
		Version:    "1.0.0",
		Pages: []PageManifest{{
			Title: "Demo",
			Body:  "page.html",
		}},
	}
}

// writePluginDir creates root/dir with the marshalled manifest and files.
func writePluginDir(t *testing.T, root, dir string, m any, files map[string]string) {
	t.Helper()
	full := filepath.Join(root, dir)
	if err := os.MkdirAll(full, 0o755); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(full, ManifestFileName), raw, 0o644); err != nil {
		t.Fatal(err)
	}
	for name, body := range files {
		path := filepath.Join(full, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestLoadValidPlugin(t *testing.T) {
	root := t.TempDir()
	m := baseManifest("demo-plugin")
	m.Pages[0].Slug = "index"
	m.Pages[0].NavSection = "tools"
	m.Pages[0].Permission = "device.view"
	m.Pages[0].Styles = []string{"page.css"}
	m.Pages[0].Scripts = []string{"page.js"}
	m.Pages[0].Icon = "extension"
	writePluginDir(t, root, "demo", m, map[string]string{
		"page.html": "<div>demo body</div>",
		"page.css":  ".demo{}",
		"page.js":   "console.log('demo')",
	})

	reg := Load(root)
	if reg.Count() != 1 {
		t.Fatalf("Count = %d, want 1", reg.Count())
	}
	pl, ok := reg.Plugin("demo-plugin")
	if !ok {
		t.Fatal("loaded plugin not found by id")
	}
	if pl.Status != StatusLoaded || len(pl.Pages) != 1 {
		t.Fatalf("plugin = %#v", pl)
	}
	page, ok := reg.Page("/plugins/demo-plugin")
	if !ok {
		t.Fatal("page not found at /plugins/demo-plugin")
	}
	if page.Title != "Demo" || page.ActivePage != "plugin:demo-plugin:index" {
		t.Fatalf("page = %#v", page)
	}
	if page.Body != "<div>demo body</div>" {
		t.Fatalf("body = %q", page.Body)
	}
	if len(page.Styles) != 1 || len(page.Scripts) != 1 {
		t.Fatalf("asset refs = %v %v", page.Styles, page.Scripts)
	}
	nav := reg.NavPages()
	if len(nav) != 1 || nav[0].NavSection != "tools" {
		t.Fatalf("nav pages = %#v", nav)
	}
	if _, ok := reg.Page("/plugins/demo-plugin/other"); ok {
		t.Fatal("unexpected page for unknown slug")
	}
}

func TestLoadSecondPageAndNavless(t *testing.T) {
	root := t.TempDir()
	m := baseManifest("multi")
	m.Pages = []PageManifest{
		{Slug: "index", Title: "Root", NavSection: "plugins", Body: "index.html"},
		{Slug: "details", Title: "Details", Body: "details.html"},
	}
	writePluginDir(t, root, "multi", m, map[string]string{
		"index.html":   "<p>root</p>",
		"details.html": "<p>details</p>",
	})

	reg := Load(root)
	if _, ok := reg.Page("/plugins/multi"); !ok {
		t.Fatal("index page missing")
	}
	page, ok := reg.Page("/plugins/multi/details")
	if !ok || page.Title != "Details" {
		t.Fatalf("details page = %#v ok=%v", page, ok)
	}
	if nav := reg.NavPages(); len(nav) != 1 || nav[0].Slug != "index" {
		t.Fatalf("nav pages = %#v, want only the index page", nav)
	}
}

func TestLoadRejectsInvalidManifests(t *testing.T) {
	cases := []struct {
		name    string
		mutate  func(*Manifest)
		noBody  bool
		wantErr string
	}{
		{"api version", func(m *Manifest) { m.APIVersion = 2 }, false, "unsupported api_version"},
		{"bad id", func(m *Manifest) { m.ID = "Bad_ID" }, false, "invalid id"},
		{"missing name", func(m *Manifest) { m.Name = "" }, false, "name is required"},
		{"missing body file", func(*Manifest) {}, true, "file not found"},
		{"body traversal", func(m *Manifest) { m.Pages[0].Body = "../escape.html" }, false, "must be a relative path"},
		{"unknown nav section", func(m *Manifest) { m.Pages[0].NavSection = "nowhere" }, false, "unknown nav_section"},
		{"reserved slug", func(m *Manifest) { m.Pages[0].Slug = "assets" }, false, "reserved"},
		{"duplicate slug", func(m *Manifest) { m.Pages = append(m.Pages, m.Pages[0]) }, false, "duplicate slug"},
		{"bad style extension", func(m *Manifest) { m.Pages[0].Styles = []string{"page.js"} }, false, "style"},
		{"short hook secret", func(m *Manifest) {
			m.Hooks = &HookManifest{Events: []string{"peer_online"}, URL: "http://127.0.0.1:1/hook", Secret: "short"}
		}, false, "hooks.secret"},
		{"bad hook url", func(m *Manifest) {
			m.Hooks = &HookManifest{Events: []string{"peer_online"}, URL: "ftp://127.0.0.1/hook", Secret: "0123456789abcdef0123"}
		}, false, "only http and https"},
		{"empty hook events", func(m *Manifest) {
			m.Hooks = &HookManifest{Events: nil, URL: "http://127.0.0.1:1/hook", Secret: "0123456789abcdef0123"}
		}, false, "hooks.events"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			m := baseManifest("case-plugin")
			tc.mutate(&m)
			files := map[string]string{"page.html": "<p>ok</p>"}
			if tc.noBody {
				files = nil
			}
			writePluginDir(t, root, "case-plugin", m, files)

			reg := Load(root)
			if reg.Count() != 0 {
				t.Fatalf("Count = %d, want 0", reg.Count())
			}
			listed := reg.Plugins()
			if len(listed) != 1 {
				t.Fatalf("Plugins() = %#v, want one invalid entry", listed)
			}
			if listed[0].Status != StatusInvalid {
				t.Fatalf("Status = %q, want invalid", listed[0].Status)
			}
			if !strings.Contains(listed[0].Error, tc.wantErr) {
				t.Fatalf("Error = %q, want substring %q", listed[0].Error, tc.wantErr)
			}
			if _, ok := reg.Page("/plugins/case-plugin"); ok {
				t.Fatal("invalid plugin is still routable")
			}
		})
	}
}

func TestLoadRejectsUnknownManifestField(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "typo")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	raw := `{"api_version":1,"id":"typo","name":"Typo","version":"1.0.0","pagse":[]}`
	if err := os.WriteFile(filepath.Join(dir, ManifestFileName), []byte(raw), 0o644); err != nil {
		t.Fatal(err)
	}
	reg := Load(root)
	if reg.Count() != 0 {
		t.Fatalf("Count = %d, want 0", reg.Count())
	}
	listed := reg.Plugins()
	if len(listed) != 1 || listed[0].Status != StatusInvalid || !strings.Contains(listed[0].Error, "pagse") {
		t.Fatalf("Plugins() = %#v", listed)
	}
}

func TestLoadDuplicateIDKeepsFirst(t *testing.T) {
	root := t.TempDir()
	m := baseManifest("dup-plugin")
	writePluginDir(t, root, "a-first", m, map[string]string{"page.html": "<p>first</p>"})
	writePluginDir(t, root, "b-second", m, map[string]string{"page.html": "<p>second</p>"})

	reg := Load(root)
	if reg.Count() != 1 {
		t.Fatalf("Count = %d, want 1", reg.Count())
	}
	pl, ok := reg.Plugin("dup-plugin")
	if !ok || !strings.Contains(pl.Pages[0].Body, "first") {
		t.Fatalf("first directory did not win: %#v ok=%v", pl, ok)
	}
	listed := reg.Plugins()
	if len(listed) != 2 || listed[1].Status != StatusInvalid || !strings.Contains(listed[1].Error, "duplicate id") {
		t.Fatalf("second directory = %#v", listed)
	}
}

func TestDisabledPluginNotMounted(t *testing.T) {
	root := t.TempDir()
	m := baseManifest("off-plugin")
	disabled := false
	m.Enabled = &disabled
	m.Pages[0].NavSection = "tools"
	writePluginDir(t, root, "off", m, map[string]string{"page.html": "<p>off</p>"})

	reg := Load(root)
	if reg.Count() != 0 {
		t.Fatalf("Count = %d, want 0", reg.Count())
	}
	if _, ok := reg.Plugin("off-plugin"); ok {
		t.Fatal("disabled plugin lookup succeeded")
	}
	if _, ok := reg.Page("/plugins/off-plugin"); ok {
		t.Fatal("disabled plugin page is routable")
	}
	if len(reg.NavPages()) != 0 {
		t.Fatal("disabled plugin added nav entries")
	}
	listed := reg.Plugins()
	if len(listed) != 1 || listed[0].Status != StatusDisabled {
		t.Fatalf("Plugins() = %#v", listed)
	}
	if runner := reg.StartHooks(t.Context(), nil); runner != nil {
		t.Fatal("StartHooks without a bus should return nil")
	}
}

func TestLoadMissingDirectory(t *testing.T) {
	reg := Load(filepath.Join(t.TempDir(), "does-not-exist"))
	if reg.Count() != 0 || len(reg.Plugins()) != 0 {
		t.Fatalf("registry not empty: %#v", reg.Plugins())
	}
	if reg := Load(""); reg.Count() != 0 {
		t.Fatal("empty dir should load nothing")
	}
}

func TestSafeRelPath(t *testing.T) {
	valid := []string{"page.html", "assets/page.css", "a/b/c.js"}
	for _, ref := range valid {
		if !SafeRelPath(ref) {
			t.Errorf("SafeRelPath(%q) = false, want true", ref)
		}
	}
	invalid := []string{"", ".", "..", "../page.html", "a/../../b", "/abs/page.html", `a\b.css`, "C:/page.html", "a//b.css", "./page.html", "a/./b.css"}
	for _, ref := range invalid {
		if SafeRelPath(ref) {
			t.Errorf("SafeRelPath(%q) = true, want false", ref)
		}
	}
}

func TestSafeJoinStaysInsideDir(t *testing.T) {
	dir := t.TempDir()
	full, err := SafeJoin(dir, "assets/page.css")
	if err != nil {
		t.Fatalf("SafeJoin valid: %v", err)
	}
	if !strings.HasPrefix(full, dir) {
		t.Fatalf("joined path %q escaped %q", full, dir)
	}
	for _, ref := range []string{"../x.css", "/etc/passwd", "a/../../x.css"} {
		if _, err := SafeJoin(dir, ref); err == nil {
			t.Errorf("SafeJoin(%q) accepted an escaping path", ref)
		}
	}
}

// TestExamplePluginLoads keeps the shipped reference plugin valid against the
// loader. It skips in deployed layouts that do not carry the repository root.
func TestExamplePluginLoads(t *testing.T) {
	root := filepath.Join("..", "..", "plugins")
	if info, err := os.Stat(filepath.Join(root, "example-hello", ManifestFileName)); err != nil || info.IsDir() {
		t.Skip("repository example plugin not present in this layout")
	}
	reg := Load(root)
	pl, ok := reg.Plugin("example-hello")
	if !ok {
		t.Fatalf("example-hello failed to load: %#v", reg.Plugins())
	}
	if len(pl.Pages) != 1 || pl.Pages[0].Path != "/plugins/example-hello" {
		t.Fatalf("example pages = %#v", pl.Pages)
	}
	if pl.Manifest.Hooks == nil || len(pl.Manifest.Hooks.Events) == 0 {
		t.Fatal("example plugin lost its hook example")
	}
	if pl.Manifest.Inject == nil || pl.Injection == nil || len(pl.Injection.Slots) == 0 ||
		len(pl.Injection.SettingsTabs) == 0 {
		t.Fatalf("example plugin lost its UI injection example: %#v", pl.Manifest.Inject)
	}
	if pl.Manifest.Service == nil || len(pl.Manifest.Service.Command) == 0 || pl.Manifest.Service.HealthPath == "" {
		t.Fatalf("example plugin lost its service example: %#v", pl.Manifest.Service)
	}
	if _, ok := reg.Page("/plugins/example-hello"); !ok {
		t.Fatal("example page not routable")
	}
}
