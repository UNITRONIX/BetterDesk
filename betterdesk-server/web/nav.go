package web

import "strings"

// Navigation mirrors the Node console's ux35 sidebar. Items carry the same
// label keys, icons and routes so the two consoles stay recognisable; access is
// decided by the Go permission set, never by a local copy of the role map.

type NavItem struct {
	Href      string
	LabelKey  string
	Fallback  string
	Icon      string
	Page      string
	Tab       string
	Badge     string
	Beta      bool
	External  bool
	HelpPanel bool
	// Unconfigured marks a page with a solid "nothing configured yet" signal.
	Unconfigured bool
	// Hidden marks a page hidden from this account's sidebar.
	Hidden bool
}

type NavSection struct {
	Key       string
	LabelKey  string
	Fallback  string
	Icon      string
	Collapsed bool
	Items     []NavItem
}

type navSpec struct {
	section NavSection
	items   []navItemSpec
}

type navItemSpec struct {
	item NavItem
	show func(*Viewer) bool
}

func always(*Viewer) bool { return true }

// navPathOf extracts the console page path from a sidebar href ("/devices",
// "/server-management?tab=overview", "#help").
func navPathOf(href string) string {
	href = strings.TrimSpace(href)
	if href == "" || strings.HasPrefix(href, "#") {
		return ""
	}
	if idx := strings.IndexAny(href, "?#"); idx >= 0 {
		href = href[:idx]
	}
	return href
}

// BuildNav returns the sections and items the viewer may open. Empty sections
// are dropped so a restricted role never sees an empty heading. Pages hidden by
// this account's panel_nav_prefs are excluded from the sidebar only.
func BuildNav(v *Viewer) []NavSection {
	return buildNav(v, false)
}

// buildNavAll keeps hidden items in the result with Hidden set. It exists for
// tests and diagnostics; rendering always goes through BuildNav.
func buildNavAll(v *Viewer) []NavSection {
	return buildNav(v, true)
}

func buildNav(v *Viewer, includeHidden bool) []NavSection {
	lab := navSpec{
		section: NavSection{Key: "lab", LabelKey: "nav.lab", Fallback: "Lab", Icon: "science", Collapsed: true},
		items: []navItemSpec{
			{NavItem{Href: "/inventory", LabelKey: "nav.inventory", Icon: "inventory_2", Page: "inventory"}, func(v *Viewer) bool { return v.Has("device.view") }},
			{NavItem{Href: "/toolkit", LabelKey: "nav.toolkit", Fallback: "Toolkit", Icon: "handyman", Page: "toolkit"}, func(v *Viewer) bool {
				return v.HasSection("toolkit") || v.HasSection("remote")
			}},
			{NavItem{Href: "/scaling", LabelKey: "nav.scaling", Fallback: "Scaling", Icon: "cell_tower", Page: "scaling"}, func(v *Viewer) bool { return v.HasSection("scaling") }},
			{NavItem{Href: "/network", LabelKey: "nav.network", Icon: "lan", Page: "network"}, func(v *Viewer) bool { return v.HasSection("network") }},
			{NavItem{Href: "/activity", LabelKey: "nav.activity", Icon: "timeline", Page: "activity"}, func(v *Viewer) bool { return v.HasSection("activity") }},
			{NavItem{Href: "/cdap", LabelKey: "nav.cdap", Icon: "developer_board", Page: "cdap"}, func(v *Viewer) bool { return v.HasSection("cdap") }},
			{NavItem{Href: "/fleet", LabelKey: "nav.fleet", Fallback: "Fleet", Icon: "hub", Page: "fleet"}, func(v *Viewer) bool { return v.HasSection("fleet") }},
			{NavItem{Href: "/chat", LabelKey: "nav.chat", Icon: "chat", Page: "chat"}, always},
			{NavItem{Href: "/cdap-studio", LabelKey: "nav.sdk_studio", Fallback: "SDK Studio", Icon: "account_tree", Page: "cdap-studio"}, func(v *Viewer) bool { return v.HasSection("cdap") }},
			{NavItem{Href: "/dataguard", LabelKey: "nav.dataguard", Icon: "shield", Page: "dataguard"}, func(v *Viewer) bool {
				return v.HasSection("settings") && v.HasSection("dataguard")
			}},
			{NavItem{Href: "/resource-control", LabelKey: "nav.resource_control", Icon: "tune", Page: "resource-control"}, func(v *Viewer) bool {
				return v.HasSection("languages") && v.HasSection("resource-control")
			}},
			{NavItem{Href: "/server-management?tab=overview", LabelKey: "server_mgmt.tab_overview", Fallback: "Overview", Icon: "monitoring", Page: "server-management", Tab: "overview"}, func(v *Viewer) bool { return v.HasSection("settings") }},
			{NavItem{Href: "/server-management?tab=terminal", LabelKey: "server_mgmt.tab_terminal", Fallback: "Terminal", Icon: "terminal", Page: "server-management", Tab: "terminal"}, func(v *Viewer) bool { return v.HasSection("settings") }},
			{NavItem{Href: "/server-management?tab=files", LabelKey: "server_mgmt.tab_files", Fallback: "Files", Icon: "folder_open", Page: "server-management", Tab: "files"}, func(v *Viewer) bool { return v.HasSection("settings") }},
			{NavItem{Href: "/server-management?tab=services", LabelKey: "server_mgmt.tab_services", Fallback: "Services", Icon: "home_repair_service", Page: "server-management", Tab: "services", Badge: "BETA"}, func(v *Viewer) bool { return v.HasSection("settings") }},
		},
	}

	specs := []navSpec{
		{
			section: NavSection{Key: "main", LabelKey: "nav.main", Icon: "dashboard"},
			items: []navItemSpec{
				{NavItem{Href: "/", LabelKey: "nav.dashboard", Icon: "dashboard", Page: "dashboard"}, always},
				{NavItem{Href: "/devices", LabelKey: "nav.devices", Icon: "devices", Page: "devices"}, func(v *Viewer) bool { return v.HasSection("devices") }},
				{NavItem{Href: "/pairing", LabelKey: "nav.pair_agent", Icon: "pin", Page: "pairing"}, func(v *Viewer) bool { return v.HasSection("registrations") }},
				{NavItem{Href: "/registrations", LabelKey: "nav.registrations", Icon: "how_to_reg", Page: "registrations"}, func(v *Viewer) bool { return v.HasSection("registrations") }},
				{NavItem{Href: "/client-branding", LabelKey: "nav.client_branding", Icon: "branding_watermark", Page: "client-branding"}, func(v *Viewer) bool { return v.HasSection("settings") }},
			},
		},
		{
			section: NavSection{Key: "management", LabelKey: "nav.management", Fallback: "Management", Icon: "build"},
			items: []navItemSpec{
				{NavItem{Href: "/tickets", LabelKey: "nav.tickets", Icon: "confirmation_number", Page: "tickets"}, func(v *Viewer) bool {
					return v.HasSection("tickets") || v.Has("device.view")
				}},
				{NavItem{Href: "/automation", LabelKey: "nav.automation", Icon: "smart_toy", Page: "automation"}, func(v *Viewer) bool { return v.HasSection("automation") }},
			},
		},
		{
			section: NavSection{Key: "tools", LabelKey: "nav.tools", Icon: "widgets"},
			items: []navItemSpec{
				{NavItem{Href: "/reports", LabelKey: "nav.reports", Icon: "assessment", Page: "reports"}, func(v *Viewer) bool { return v.HasSection("reports") }},
				{NavItem{Href: "/keys", LabelKey: "nav.keys", Icon: "vpn_key", Page: "keys"}, func(v *Viewer) bool { return v.Has("server.config") }},
				{NavItem{Href: "/agents", LabelKey: "nav.agents", Icon: "support_agent", Page: "agents"}, func(v *Viewer) bool { return v.Has("server.config") }},
				{NavItem{Href: "/remote", LabelKey: "nav.remote", Fallback: "Remote Desktop", Icon: "connected_tv", Page: "remote"}, func(v *Viewer) bool { return v.HasSection("remote") }},
			},
		},
		{
			section: NavSection{Key: "system", LabelKey: "nav.system", Icon: "settings_suggest"},
			items: []navItemSpec{
				{NavItem{Href: "/tokens", LabelKey: "nav.tokens", Icon: "token", Page: "tokens"}, func(v *Viewer) bool { return v.HasSection("settings") }},
				{NavItem{Href: "/organizations", LabelKey: "nav.organizations", Icon: "corporate_fare", Page: "organizations"}, func(v *Viewer) bool { return v.HasSection("organizations") }},
				{NavItem{Href: "/policies", LabelKey: "nav.policies", Fallback: "Policies", Icon: "policy", Page: "policies"}, func(v *Viewer) bool { return v.HasSection("settings") }},
				{NavItem{Href: "/strategies", LabelKey: "devices.strategies_title", Icon: "policy", Page: "strategies"}, func(v *Viewer) bool { return v.HasSection("strategies") }},
				{NavItem{Href: "/attestation", LabelKey: "nav.attestation", Fallback: "Attestation", Icon: "fingerprint", Page: "attestation"}, func(v *Viewer) bool {
					return v.HasSection("settings") && v.HasSection("server-attestation")
				}},
				{NavItem{Href: "/users", LabelKey: "nav.users", Icon: "group", Page: "users"}, func(v *Viewer) bool { return v.HasSection("users") }},
				{NavItem{Href: "/security-audit", LabelKey: "nav.security_audit", Icon: "security", Page: "security-audit"}, func(v *Viewer) bool { return v.HasSection("security-audit") }},
				{NavItem{Href: "/permissions", LabelKey: "nav.permissions", Icon: "admin_panel_settings", Page: "permissions"}, func(v *Viewer) bool { return false }},
				{NavItem{Href: "/languages", LabelKey: "nav.languages", Icon: "translate", Page: "languages"}, func(v *Viewer) bool { return v.HasSection("languages") }},
			},
		},
		lab,
		{
			section: NavSection{Key: "commercialization", LabelKey: "nav.commercialization", Fallback: "Commercialization", Icon: "sell"},
			items: []navItemSpec{
				{NavItem{Href: "/commercialization?tab=packages", LabelKey: "commercialization.tabs.packages", Icon: "inventory_2", Page: "commercialization", Tab: "packages"}, func(v *Viewer) bool { return v.HasSection("commercialization") }},
				{NavItem{Href: "/commercialization?tab=sessions", LabelKey: "commercialization.tabs.sessions", Icon: "schedule", Page: "commercialization", Tab: "sessions"}, func(v *Viewer) bool { return v.HasSection("commercialization") }},
			},
		},
		{
			section: NavSection{Key: "settings", LabelKey: "nav.settings", Icon: "settings"},
			items: []navItemSpec{
				{NavItem{Href: "/server-attestation", LabelKey: "nav.server_attestation", Fallback: "Server Attestation", Icon: "verified", Page: "server-attestation"}, func(v *Viewer) bool { return v.HasSection("server-attestation") }},
				{NavItem{Href: "/settings", LabelKey: "nav.settings", Icon: "settings", Page: "settings"}, func(v *Viewer) bool { return v.HasSection("settings") }},
				{NavItem{Href: "#help", LabelKey: "nav.help", Fallback: "Help", Icon: "help_outline", Page: "help", HelpPanel: true}, func(v *Viewer) bool { return v.HasSection("settings") }},
			},
		},
	}

	out := make([]NavSection, 0, len(specs))
	for _, spec := range specs {
		items := make([]NavItem, 0, len(spec.items))
		for _, item := range spec.items {
			if !item.show(v) {
				continue
			}
			navItem := item.item
			if v != nil && !navItem.External && !navItem.HelpPanel {
				path := navPathOf(navItem.Href)
				if path != "" {
					navItem.Hidden = v.HiddenPages[path]
					navItem.Unconfigured = v.UnconfiguredPages[path]
				}
			}
			if navItem.Hidden && !includeHidden {
				continue
			}
			items = append(items, navItem)
		}
		if len(items) == 0 {
			continue
		}
		section := spec.section
		section.Items = items
		out = append(out, section)
	}
	return out
}
