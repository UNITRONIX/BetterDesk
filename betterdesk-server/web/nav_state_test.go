package web

// P4 — navigation state: hidden tabs, unconfigured markers and the one-time
// upgrade notice. Hiding is per-account presentation only: direct URLs and
// permission gates stay untouched.

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func findNavItem(sections []NavSection, href string) *NavItem {
	for si := range sections {
		for ii := range sections[si].Items {
			if sections[si].Items[ii].Href == href {
				return &sections[si].Items[ii]
			}
		}
	}
	return nil
}

func TestBuildNavHiddenAndUnconfiguredFlags(t *testing.T) {
	viewer := testViewer()
	viewer.UnconfiguredPages = map[string]bool{"/network": true, "/automation": true}
	viewer.HiddenPages = map[string]bool{"/automation": true}

	all := buildNavAll(viewer)
	network := findNavItem(all, "/network")
	if network == nil || !network.Unconfigured || network.Hidden {
		t.Fatalf("/network navigation flags = %+v, want Unconfigured=true Hidden=false", network)
	}
	automation := findNavItem(all, "/scaling")
	if automation == nil || automation.Hidden || automation.Unconfigured {
		// /scaling is neither hidden nor flagged unconfigured in this fixture.
		t.Fatalf("/scaling navigation flags = %+v", automation)
	}
	hidden := findNavItem(all, "/automation")
	if hidden == nil || !hidden.Hidden || !hidden.Unconfigured {
		t.Fatalf("/automation navigation flags = %+v, want Hidden=true Unconfigured=true", hidden)
	}

	// BuildNav drops hidden items from this account's sidebar only.
	visible := BuildNav(viewer)
	if findNavItem(visible, "/automation") != nil {
		t.Fatal("hidden /automation leaked into BuildNav output")
	}
	if item := findNavItem(visible, "/network"); item == nil || !item.Unconfigured {
		t.Fatalf("visible /network item = %+v, want Unconfigured=true", item)
	}

	// Another account without the preference still sees the page.
	other := testViewer()
	other.UnconfiguredPages = map[string]bool{"/network": true, "/automation": true}
	if item := findNavItem(BuildNav(other), "/automation"); item == nil || item.Hidden {
		t.Fatalf("other account /automation item = %+v, want visible", item)
	}

	// Items sharing a page path (server-management tabs) hide together.
	tabViewer := testViewer()
	tabViewer.HiddenPages = map[string]bool{"/server-management": true}
	for _, section := range BuildNav(tabViewer) {
		for _, item := range section.Items {
			if item.Page == "server-management" {
				t.Fatalf("hidden server-management tab leaked into sidebar: %+v", item)
			}
		}
	}

	// Empty sections disappear once all their items are hidden.
	labViewer := testViewer()
	for _, path := range []string{"/inventory", "/toolkit", "/scaling", "/network", "/activity", "/cdap", "/fleet", "/chat", "/cdap-studio", "/dataguard", "/resource-control", "/server-management"} {
		if labViewer.HiddenPages == nil {
			labViewer.HiddenPages = map[string]bool{}
		}
		labViewer.HiddenPages[path] = true
	}
	for _, section := range BuildNav(labViewer) {
		if section.Key == "lab" {
			t.Fatalf("lab section still rendered with every item hidden: %+v", section.Items)
		}
	}
}

func TestSidebarRendersUnconfiguredMarkerAndSkipsHiddenTab(t *testing.T) {
	viewer := testViewer()
	viewer.UnconfiguredPages = map[string]bool{"/network": true}
	viewer.HiddenPages = map[string]bool{"/activity": true}
	handler := deploymentTestHandler(t, viewer, true)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET / status = %d", rec.Code)
	}
	body := htmlUnescape(rec.Body.String())

	networkAt := strings.Index(body, `data-nav-page="network"`)
	if networkAt < 0 {
		t.Fatal("network sidebar item missing")
	}
	networkEnd := strings.Index(body[networkAt:], "</a>")
	if networkEnd < 0 {
		t.Fatal("network sidebar item is not closed")
	}
	networkBlock := body[networkAt : networkAt+networkEnd]
	for _, marker := range []string{`ux35-nav-unconfigured`, `title="Not configured"`} {
		if !strings.Contains(networkBlock, marker) {
			t.Errorf("unconfigured marker missing %q in %s", marker, networkBlock)
		}
	}
	if !strings.Contains(networkBlock, ">Not configured<") {
		t.Errorf("localized marker text missing in %s", networkBlock)
	}
	if !strings.Contains(networkBlock, `class="sr-only"`) {
		t.Error("marker has no screen-reader text")
	}

	// A configured page carries no marker.
	fleetAt := strings.Index(body, `data-nav-page="fleet"`)
	if fleetAt < 0 {
		t.Fatal("fleet sidebar item missing")
	}
	fleetEnd := strings.Index(body[fleetAt:], "</a>")
	if fleetBlock := body[fleetAt : fleetAt+fleetEnd]; strings.Contains(fleetBlock, "ux35-nav-unconfigured") {
		t.Errorf("configured page received unconfigured marker: %s", fleetBlock)
	}

	// Hidden page is absent from the sidebar.
	if strings.Contains(body, `data-nav-page="activity"`) {
		t.Fatal("hidden /activity item rendered in the sidebar")
	}
}

func TestHiddenPageDirectURLStillWorks(t *testing.T) {
	viewer := testViewer()
	viewer.HiddenPages = map[string]bool{"/devices": true}
	handler := deploymentTestHandler(t, viewer, true)

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/devices", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("direct GET /devices with hidden tab status = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, `data-console-page="devices"`) {
		t.Fatal("direct /devices rendered the wrong page")
	}
	if strings.Contains(body, `data-nav-page="devices"`) {
		t.Fatal("hidden /devices item rendered in the sidebar")
	}

	// Permissions are unchanged: a viewer without the section is still denied.
	restricted := testViewer()
	restricted.SectionAccess = map[string]int{}
	restricted.Permissions = map[string]bool{}
	restricted.HiddenPages = map[string]bool{"/devices": true}
	handler = deploymentTestHandler(t, restricted, true)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/devices", nil))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("restricted direct GET /devices status = %d, want 403", rec.Code)
	}
}

func TestUpgradeNoticeBannerRendering(t *testing.T) {
	viewer := testViewer()
	viewer.Notice = &ConsoleNotice{
		Key:       "deployment_center_v1",
		TitleKey:  "deployment.notices.deployment_center_v1.title",
		BodyKey:   "deployment.notices.deployment_center_v1.body",
		ActionKey: "deployment.notices.deployment_center_v1.action",
		Href:      "/deployment",
	}
	handler := deploymentTestHandler(t, viewer, true)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET / status = %d", rec.Code)
	}
	body := htmlUnescape(rec.Body.String())
	for _, want := range []string{
		`id="deployment-upgrade-notice"`,
		`data-notice-key="deployment_center_v1"`,
		`data-notice-ack="deployment_center_v1"`,
		`href="/deployment"`,
		"Deployment Center is now available",
		"Open Deployment Center",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("notice banner missing %q", want)
		}
	}

	// No notice: the banner is absent.
	fresh := deploymentTestHandler(t, testViewer(), true)
	rec = httptest.NewRecorder()
	fresh.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if strings.Contains(rec.Body.String(), "deployment-upgrade-notice") {
		t.Fatal("notice banner rendered without an active notice")
	}
}

func TestNoticeAcknowledgementClientWiring(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("assets", "js", "console.js"))
	if err != nil {
		t.Fatal(err)
	}
	js := string(raw)
	for _, marker := range []string{
		"initNoticeAck",
		"data-notice-ack",
		"/api/panel/notices/",
		"/ack",
		"X-CSRF-Token",
		"deployment-upgrade-notice",
	} {
		if !strings.Contains(js, marker) {
			t.Errorf("console.js missing notice acknowledgement marker %q", marker)
		}
	}
}

func TestNavPageCatalogMatchesPageRegistry(t *testing.T) {
	catalog := NavPageCatalog()
	if len(catalog) == 0 {
		t.Fatal("NavPageCatalog returned no entries")
	}
	known := map[string]bool{"/remote": true}
	for _, path := range PanelPagePaths() {
		known[path] = true
	}
	byPath := make(map[string]NavPageMeta, len(catalog))
	for _, meta := range catalog {
		if !known[meta.Path] {
			t.Errorf("NavPageCatalog path %q is not a console page", meta.Path)
		}
		if meta.LabelKey == "" || meta.Fallback == "" {
			t.Errorf("NavPageCatalog %q has incomplete metadata: %+v", meta.Path, meta)
		}
		if _, dup := byPath[meta.Path]; dup {
			t.Errorf("NavPageCatalog duplicates %q", meta.Path)
		}
		byPath[meta.Path] = meta
	}
	if meta, ok := byPath["/network"]; !ok || meta.LabelKey != "nav.network" {
		t.Fatalf("/network catalog entry = %+v", meta)
	}
	if meta, ok := byPath["/remote"]; !ok || meta.LabelKey != "nav.remote" {
		t.Fatalf("/remote catalog entry = %+v", meta)
	}
}

func TestDeploymentHubHiddenTabsAndSuggestionsWiring(t *testing.T) {
	rawJS, err := os.ReadFile(filepath.Join("assets", "js", "deployment.js"))
	if err != nil {
		t.Fatal(err)
	}
	js := string(rawJS)
	for _, marker := range []string{
		"/api/panel/nav/prefs",
		"data-deployment-action=\"show-tab\"",
		"data-deployment-action=\"hide-tab\"",
		"renderHiddenTabs",
		"nextHiddenPages",
		"unconfiguredSuggestions",
		"deployment.hidden_tabs_show",
		"deployment.hidden_tabs_hide",
		"deployment.suggestions_title",
		"deployment.nav_prefs_failed",
		"nav_pages",
	} {
		if !strings.Contains(js, marker) {
			t.Errorf("deployment.js missing navigation-state marker %q", marker)
		}
	}
	rawCSS, err := os.ReadFile(filepath.Join("assets", "css", "deployment.css"))
	if err != nil {
		t.Fatal(err)
	}
	css := string(rawCSS)
	for _, marker := range []string{".deployment-hidden-item", ".deployment-hidden-list", ".deployment-suggestions"} {
		if !strings.Contains(css, marker) {
			t.Errorf("deployment.css missing navigation-state rule %q", marker)
		}
	}
}

func TestClientI18nCarriesNavLabelsForHub(t *testing.T) {
	renderer, err := New(Options{ProductVersion: "9.9.9", AppName: "BetterDesk"})
	if err != nil {
		t.Fatal(err)
	}
	tree := renderer.clientI18n("pl")
	nav, ok := tree["nav"].(map[string]any)
	if !ok {
		t.Fatalf("clientI18n missing nav group: %#v", tree)
	}
	if got, _ := nav["automation"].(string); got == "" || got == "Automation" {
		t.Fatalf("pl nav.automation = %q", got)
	}
}
