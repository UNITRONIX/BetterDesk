package web

// P12 — /inventory port.
//
// The contract tests below pin the Go inventory page (template + JS + CSS +
// pageDef with the devices section gate), its deep link (?device=), the
// collect-now button gating on device.edit, the embedded assets and the new
// i18n keys across every locale.

import (
	"encoding/json"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func p12InventoryViewer(perms map[string]bool, sections map[string]int) *Viewer {
	return p11Viewer(perms, sections)
}

func TestP12InventoryPageRegistryAndRender(t *testing.T) {
	page, ok := consolePageIndex["/inventory"]
	if !ok {
		t.Fatal("/inventory is not registered in consolePages")
	}
	if page.Template != "inventory_page" || page.Page != "inventory" || page.Section != "devices" || page.Deferred != "" {
		t.Fatalf("/inventory pageDef = %+v, want an implemented devices-section Go page", page)
	}

	viewer := p12InventoryViewer(map[string]bool{"device.view": true, "device.edit": true}, map[string]int{"devices": 2})
	handler := p11Handler(t, p11StaticIdentity(viewer, true))

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/inventory", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("/inventory status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	for _, marker := range []string{
		`data-console-page="inventory"`, "ux35-shell",
		`class="console-page inventory-page"`, `id="inventory-page"`,
		`data-can-collect="true"`, `data-active-device=""`,
		`id="stat-devices"`, `id="stat-cpu"`, `id="stat-memory"`, `id="stat-disks"`,
		`id="refresh-btn"`, `id="search-input"`, `id="inventory-table"`, `id="inventory-body"`,
		`id="inventory-source-note"`, `id="detail-modal"`, `id="detail-modal-body"`,
		`id="detail-collect-btn"`, `id="inventory-i18n"`, `id="inventory-common-i18n"`,
		`/js/inventory.js`, `/css/inventory.css`,
	} {
		if !strings.Contains(body, marker) {
			t.Errorf("/inventory missing %q", marker)
		}
	}
	if strings.Contains(body, "migration-page") {
		t.Fatal("/inventory still renders the migration placeholder")
	}

	// Without device.edit the collect action is not offered at all.
	readOnly := p12InventoryViewer(map[string]bool{"device.view": true}, map[string]int{"devices": 2})
	rec = httptest.NewRecorder()
	p11Handler(t, p11StaticIdentity(readOnly, true)).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/inventory", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("read-only /inventory status = %d, want 200", rec.Code)
	}
	readOnlyBody := rec.Body.String()
	if !strings.Contains(readOnlyBody, `data-can-collect="false"`) {
		t.Error("read-only /inventory did not mark data-can-collect=false")
	}
	if strings.Contains(readOnlyBody, `id="detail-collect-btn"`) {
		t.Error("read-only /inventory renders the collect button without device.edit")
	}
}

func TestP12InventoryPageGatesAndDeepLink(t *testing.T) {
	// The devices section gate without a precomputed section map resolves via
	// the catalog read permission (device.view).
	noSection := &Viewer{
		Username:    "p12",
		Role:        "operator",
		Permissions: map[string]bool{"device.edit": true},
		SectionRead: testSectionRead,
	}
	rec := httptest.NewRecorder()
	p11Handler(t, p11StaticIdentity(noSection, true)).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/inventory", nil))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("/inventory without device.view status = %d, want 403", rec.Code)
	}

	noDevices := p12InventoryViewer(map[string]bool{"device.view": true}, map[string]int{"settings": 2})
	rec = httptest.NewRecorder()
	p11Handler(t, p11StaticIdentity(noDevices, true)).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/inventory", nil))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("/inventory without the devices section status = %d, want 403", rec.Code)
	}

	anon := p11Handler(t, nil)
	rec = httptest.NewRecorder()
	anon.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/inventory", nil))
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/login" {
		t.Fatalf("anonymous /inventory status = %d location = %q, want 303 /login", rec.Code, rec.Header().Get("Location"))
	}

	viewer := p12InventoryViewer(map[string]bool{"device.view": true}, map[string]int{"devices": 2})
	handler := p11Handler(t, p11StaticIdentity(viewer, true))
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/inventory", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST /inventory status = %d, want 405", rec.Code)
	}

	// Deep link: ?device= is exposed on the page root for the JS island.
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/inventory?device=DEV-42", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("/inventory?device=DEV-42 status = %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), `data-active-device="DEV-42"`) {
		t.Fatal("/inventory?device=DEV-42 did not expose the requested device on the page root")
	}
}

func TestP12InventoryPageRendersForRoles(t *testing.T) {
	for _, role := range parityRoles {
		perms := map[string]bool{}
		for key, value := range role.perms {
			perms[key] = value
		}
		perms["device.view"] = true
		viewer := &Viewer{
			Username:      role.role,
			Role:          role.role,
			Permissions:   perms,
			SectionAccess: map[string]int{"devices": 2},
			SectionRead:   testSectionRead,
		}
		handler := p11Handler(t, p11StaticIdentity(viewer, true))
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/inventory", nil))
		if rec.Code != http.StatusOK {
			t.Errorf("%s /inventory status = %d, want 200", role.role, rec.Code)
		}
	}
}

func TestP12InventoryAssetsAreEmbeddedAndServed(t *testing.T) {
	assets := Assets()
	for _, name := range []string{"js/inventory.js", "css/inventory.css"} {
		info, err := fs.Stat(assets, name)
		if err != nil || info.IsDir() {
			t.Fatalf("embedded asset missing %s: %v", name, err)
		}
	}

	handler := p11Handler(t, nil)
	jsRec := httptest.NewRecorder()
	handler.ServeHTTP(jsRec, httptest.NewRequest(http.MethodGet, "/js/inventory.js", nil))
	if jsRec.Code != http.StatusOK {
		t.Fatalf("GET /js/inventory.js status = %d, want 200", jsRec.Code)
	}
	js := jsRec.Body.String()
	for _, marker := range []string{
		"/api/panel/inventory",
		"/collect",
		"hidden = false",
		"classList.add('open')",
		"classList.remove('open')",
		"X-CSRF-Token",
	} {
		if !strings.Contains(js, marker) {
			t.Errorf("/js/inventory.js missing %q", marker)
		}
	}

	cssRec := httptest.NewRecorder()
	handler.ServeHTTP(cssRec, httptest.NewRequest(http.MethodGet, "/css/inventory.css", nil))
	if cssRec.Code != http.StatusOK {
		t.Fatalf("GET /css/inventory.css status = %d, want 200", cssRec.Code)
	}
	css := cssRec.Body.String()
	for _, marker := range []string{".inventory-page", ".inventory-detail-modal", ".inventory-usage-bar"} {
		if !strings.Contains(css, marker) {
			t.Errorf("/css/inventory.css missing %q", marker)
		}
	}
	if strings.Contains(css, "gradient(") || strings.Contains(css, "backdrop-filter") {
		t.Error("/css/inventory.css must stay flat (no gradients/backdrop-filter)")
	}
}

func TestP12InventoryI18nCoversLocalesAndAssets(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("i18n", "en.json"))
	if err != nil {
		t.Fatal(err)
	}
	var en map[string]any
	if err := json.Unmarshal(raw, &en); err != nil {
		t.Fatal(err)
	}
	tree, _ := en["inventory"].(map[string]any)
	if tree == nil {
		t.Fatal("en.json missing inventory group")
	}
	enKeys := map[string]bool{}
	for key := range tree {
		enKeys[key] = true
	}
	required := []string{"source_peer_list", "collect_queued", "collect_failed", "no_inventory"}
	for _, key := range required {
		if value, ok := tree[key].(string); !ok || strings.TrimSpace(value) == "" {
			t.Errorf("en.json inventory.%s missing or empty", key)
		}
	}

	// Every inventory key used by the JS island via t('...') must exist in the
	// English group.
	source, err := os.ReadFile(filepath.Join("assets", "js", "inventory.js"))
	if err != nil {
		t.Fatal(err)
	}
	keyPattern := regexp.MustCompile(`\bt\('([a-z_]+)'`)
	for _, match := range keyPattern.FindAllStringSubmatch(string(source), -1) {
		if !enKeys[match[1]] {
			t.Errorf("assets/js/inventory.js uses inventory.%s missing from en.json", match[1])
		}
	}

	// Locale mirrors carry the same new keys as English.
	entries, err := os.ReadDir(filepath.Join("i18n"))
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		data, err := os.ReadFile(filepath.Join("i18n", entry.Name()))
		if err != nil {
			t.Fatal(err)
		}
		var locale map[string]any
		if err := json.Unmarshal(data, &locale); err != nil {
			t.Fatalf("%s: %v", entry.Name(), err)
		}
		translated, _ := locale["inventory"].(map[string]any)
		if translated == nil {
			t.Errorf("%s missing inventory group", entry.Name())
			continue
		}
		for _, key := range required {
			value, ok := translated[key].(string)
			if !ok || strings.TrimSpace(value) == "" {
				t.Errorf("%s inventory.%s missing or empty", entry.Name(), key)
			}
		}
	}

	// Polish is translated, not copied English.
	var pl map[string]any
	plRaw, err := os.ReadFile(filepath.Join("i18n", "pl.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(plRaw, &pl); err != nil {
		t.Fatal(err)
	}
	plInventory, _ := pl["inventory"].(map[string]any)
	if plInventory == nil {
		t.Fatal("pl.json missing inventory group")
	}
	for _, key := range required {
		if plInventory[key] == tree[key] {
			t.Errorf("pl inventory.%s is not translated: %v", key, plInventory[key])
		}
	}
	if text, _ := plInventory["no_inventory"].(string); !strings.Contains(text, "urządzenie") {
		t.Errorf("pl inventory.no_inventory is not translated: %q", text)
	}
	if text, _ := plInventory["collect_failed"].(string); !strings.Contains(text, "Nie udało") {
		t.Errorf("pl inventory.collect_failed is not translated: %q", text)
	}
}
