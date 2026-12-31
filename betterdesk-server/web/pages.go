package web

import "sort"

// Console page registry.
//
// Adding a console page means adding one pageDef entry plus its template and,
// optionally, a CSS file and a JS island. The dispatch in handler.go performs
// the shared work: method guard, login redirect, section permission check, and
// either the page template or the migration notice.

// pageDef describes one GET page served by the Go console.
type pageDef struct {
	Path      string
	Section   string // panel catalog section; empty means "any signed-in user"
	Template  string // empty for pages still owned elsewhere
	Page      string
	TitleKey  string
	BodyClass string
	Styles    []string
	Scripts   []string
	Deferred  string // "node" or "hostd" when Template is empty
	DeferKey  string // optional i18n key explaining the deferral
}

// consolePages is ordered for readability; lookup uses consolePageIndex.
var consolePages = []pageDef{
	{Path: "/", Template: "dashboard_page", Page: "dashboard", TitleKey: "dashboard.title",
		BodyClass: "dashboard-page", Styles: []string{"dashboard"}, Scripts: []string{"dashboard"}},
	{Path: "/account", Template: "account_page", Page: "account", TitleKey: "account.title",
		BodyClass: "section-page", Styles: []string{"console-pages", "account"}, Scripts: []string{"account"}},

	// Implemented sections.
	{Path: "/devices", Section: "devices", Template: "devices_page", Page: "devices", TitleKey: "nav.devices",
		BodyClass: "section-page", Styles: []string{"devices", "device-detail"}, Scripts: []string{"device_detail", "devices"}},
	{Path: "/users", Section: "users", Template: "users_page", Page: "users", TitleKey: "nav.users",
		BodyClass: "section-page", Styles: []string{"users"}, Scripts: []string{"users"}},
	{Path: "/registrations", Section: "registrations", Template: "registrations_page", Page: "registrations", TitleKey: "nav.registrations",
		BodyClass: "section-page", Styles: []string{"registrations"}, Scripts: []string{"registrations"}},
	{Path: "/server-management", Section: "server-management", Template: "server_management_page", Page: "server-management", TitleKey: "nav.server_management",
		BodyClass: "section-page", Styles: []string{"dashboard", "ui-polish"}, Scripts: []string{"server_management"}},
	{Path: "/keys", Section: "server-management", Template: "keys_page", Page: "keys", TitleKey: "nav.keys",
		BodyClass: "section-page", Styles: []string{"console-pages"}, Scripts: []string{"keys"}},
	{Path: "/automation", Section: "automation", Template: "automation_page", Page: "automation", TitleKey: "nav.automation",
		BodyClass: "section-page", Styles: []string{"console-pages"}, Scripts: []string{"automation"}},
	{Path: "/activity", Section: "activity", Template: "activity_page", Page: "activity", TitleKey: "nav.activity",
		BodyClass: "section-page", Styles: []string{"console-pages"}, Scripts: []string{"activity_console"}},
	{Path: "/security-audit", Section: "security-audit", Template: "security_audit_page", Page: "security-audit", TitleKey: "nav.security_audit",
		BodyClass: "section-page", Styles: []string{"console-pages", "security-audit"}, Scripts: []string{"security_audit"}},
	{Path: "/client-branding", Section: "settings", Template: "client_branding_page", Page: "client-branding", TitleKey: "nav.client_branding",
		BodyClass: "section-page", Styles: []string{"console-pages", "client-branding"}, Scripts: []string{"client_branding"}},
	{Path: "/pairing", Section: "registrations", Template: "pairing_page", Page: "pairing", TitleKey: "nav.pair_agent",
		BodyClass: "section-page", Styles: []string{"console-pages", "pairing"}, Scripts: []string{"pairing"}},

	// Pages still served by the Node console. The Go shell, session and
	// navigation stay in charge; the body names the owner instead of pretending
	// the page is finished.
	{Path: "/tickets", Section: "tickets", Template: "tickets_page", Page: "tickets", TitleKey: "nav.tickets",
		BodyClass: "section-page", Styles: []string{"tickets"}, Scripts: []string{"tickets"}},
	// The helpdesk overview (Node helpdesk-overview.ejs port): the overview tab
	// of the same tickets module, so it shares the section gate, the sidebar
	// highlight (Page "tickets") and the tickets styles; only the extra
	// overview stylesheet and script are new.
	{Path: "/helpdesk", Section: "tickets", Template: "helpdesk_page", Page: "tickets", TitleKey: "nav.tickets",
		BodyClass: "section-page", Styles: []string{"console-shared", "tickets", "helpdesk"}, Scripts: []string{"helpdesk"}},
	{Path: "/reports", Section: "reports", Template: "reports_page", Page: "reports", TitleKey: "nav.reports",
		BodyClass: "section-page", Styles: []string{"reports"}, Scripts: []string{"reports"}},
	{Path: "/agents", Section: "agents", Template: "agents_page", Page: "agents", TitleKey: "nav.agents",
		BodyClass: "section-page", Styles: []string{"console-shared", "console-pages", "fleet"}, Scripts: []string{"agents"}},
	{Path: "/tokens", Section: "settings", Template: "tokens_page", Page: "tokens", TitleKey: "nav.tokens",
		BodyClass: "section-page", Styles: []string{"tokens"}, Scripts: []string{"tokens"}},
	{Path: "/organizations", Section: "organizations", Template: "organizations_page", Page: "organizations", TitleKey: "nav.organizations",
		BodyClass: "section-page", Styles: []string{"console-pages", "organizations"}, Scripts: []string{"organizations"}},
	{Path: "/policies", Section: "settings", Template: "policies_page", Page: "policies", TitleKey: "nav.policies",
		BodyClass: "section-page", Styles: []string{"console-pages", "policies"}, Scripts: []string{"policies"}},
	{Path: "/strategies", Section: "strategies", Template: "strategies_page", Page: "strategies", TitleKey: "devices.strategies_title",
		BodyClass: "section-page", Styles: []string{"devices", "strategies"}, Scripts: []string{"strategies"}},
	{Path: "/attestation", Section: "server-attestation", Page: "attestation", TitleKey: "nav.attestation", Deferred: "node"},
	{Path: "/permissions", Section: "permissions", Template: "permissions_page", Page: "permissions", TitleKey: "nav.permissions",
		BodyClass: "section-page", Styles: []string{"permissions"}, Scripts: []string{"permissions"}},
	{Path: "/languages", Section: "languages", Page: "languages", TitleKey: "nav.languages", Deferred: "node"},
	{Path: "/inventory", Section: "devices", Page: "inventory", TitleKey: "nav.inventory", Deferred: "node"},
	{Path: "/toolkit", Section: "toolkit", Page: "toolkit", TitleKey: "nav.toolkit", Deferred: "node"},
	{Path: "/scaling", Section: "scaling", Template: "scaling_page", Page: "scaling", TitleKey: "nav.scaling",
		BodyClass: "section-page", Styles: []string{"console-pages", "scaling"}, Scripts: []string{"scaling"}},
	{Path: "/network", Section: "network", Template: "network_page", Page: "network", TitleKey: "nav.network",
		BodyClass: "section-page", Styles: []string{"network"}, Scripts: []string{"network"}},
	{Path: "/cdap", Section: "cdap", Template: "cdap_page", Page: "cdap", TitleKey: "nav.cdap",
		BodyClass: "section-page", Styles: []string{"cdap"}, Scripts: []string{"cdap-devices"}},
	{Path: "/fleet", Section: "fleet", Template: "fleet_page", Page: "fleet", TitleKey: "nav.fleet",
		BodyClass: "section-page", Styles: []string{"console-shared", "console-pages", "fleet"}, Scripts: []string{"fleet"}},
	{Path: "/chat", Section: "chat", Template: "chat_page", Page: "chat", TitleKey: "nav.chat",
		BodyClass: "section-page", Styles: []string{"chat"}, Scripts: []string{"chatCrypto", "chat"}},
	{Path: "/cdap-studio", Section: "cdap", Page: "cdap-studio", TitleKey: "nav.sdk_studio", Deferred: "node"},
	{Path: "/dataguard", Section: "dataguard", Template: "dataguard_page", Page: "dataguard", TitleKey: "nav.dataguard",
		BodyClass: "section-page", Styles: []string{"dataguard"}, Scripts: []string{"dataguard"}},
	{Path: "/resource-control", Section: "resource-control", Page: "resource-control", TitleKey: "nav.resource_control", Deferred: "node"},
	{Path: "/commercialization", Section: "commercialization", Template: "commercialization_page", Page: "commercialization", TitleKey: "nav.commercialization",
		BodyClass: "section-page", Styles: []string{"commercialization"}, Scripts: []string{"commercialization"}},
	{Path: "/settings", Section: "settings", Template: "settings_page", Page: "settings", TitleKey: "nav.settings",
		BodyClass: "section-page", Styles: []string{"console-shared", "settings"}, Scripts: []string{"settings"}},
	{Path: "/server-attestation", Section: "server-attestation", Page: "server-attestation", TitleKey: "nav.server_attestation", Deferred: "node"},
}

var consolePageIndex = func() map[string]pageDef {
	index := make(map[string]pageDef, len(consolePages))
	for _, page := range consolePages {
		index[page.Path] = page
	}
	return index
}()

// PanelPagePaths returns the sorted list of console page paths. Panel
// preferences such as hidden navigation tabs validate against this list so a
// preference can never name a page the console does not serve.
func PanelPagePaths() []string {
	paths := make([]string, 0, len(consolePages))
	for _, page := range consolePages {
		paths = append(paths, page.Path)
	}
	sort.Strings(paths)
	return paths
}

// helpRequestsRedirect preserves the Node console's route shape: the section
// lives as a tab of /tickets.
const helpRequestsRedirect = "/tickets?tab=help-requests"
