// Package plugins loads administrator-installed console extensions from a
// directory of JSON manifests. A plugin is declarative: it contributes console
// pages and UI injections, static assets, event hooks and an optional backend
// service process, but no Go code runs inside the server process. The contract
// is documented in docs/features/PLUGINS.md.

package plugins

import (
	"fmt"
	"net/url"
	"regexp"
	"strings"
)

const (
	// APIVersion is the manifest schema version this server understands.
	APIVersion = 1
	// ManifestFileName is the file every plugin directory must contain.
	ManifestFileName = "plugin.json"

	// MaxPagesPerPlugin bounds the pages one plugin may contribute.
	MaxPagesPerPlugin = 8
	// MaxBodyBytes bounds one page body or injected HTML fragment file.
	MaxBodyBytes = 1 << 20
	// MaxAssetBytes bounds one manifest-referenced style or script file.
	MaxAssetBytes = 1 << 20

	defaultStartupTimeoutSeconds = 10
)

// Manifest is the plugin.json document.
type Manifest struct {
	APIVersion  int              `json:"api_version"`
	ID          string           `json:"id"`
	Name        string           `json:"name"`
	Version     string           `json:"version"`
	Description string           `json:"description,omitempty"`
	Author      string           `json:"author,omitempty"`
	Homepage    string           `json:"homepage,omitempty"`
	Enabled     *bool            `json:"enabled,omitempty"`
	Pages       []PageManifest   `json:"pages,omitempty"`
	Inject      *InjectManifest  `json:"inject,omitempty"`
	Hooks       *HookManifest    `json:"hooks,omitempty"`
	Service     *ServiceManifest `json:"service,omitempty"`
}

// PageManifest is one console page contributed by a plugin.
type PageManifest struct {
	Slug       string   `json:"slug,omitempty"` // default "index"
	Title      string   `json:"title"`
	Icon       string   `json:"icon,omitempty"`
	NavSection string   `json:"nav_section,omitempty"`
	Section    string   `json:"section,omitempty"`
	Permission string   `json:"permission,omitempty"`
	Body       string   `json:"body"`
	Styles     []string `json:"styles,omitempty"`
	Scripts    []string `json:"scripts,omitempty"`
}

// InjectManifest injects markup and assets into built-in console surfaces.
// Section and Permission gate the whole injection; slots and settings tabs
// inherit them when they carry no gate of their own.
type InjectManifest struct {
	Section      string                `json:"section,omitempty"`
	Permission   string                `json:"permission,omitempty"`
	Styles       []string              `json:"styles,omitempty"`
	Scripts      []string              `json:"scripts,omitempty"`
	Slots        []SlotManifest        `json:"slots,omitempty"`
	SettingsTabs []SettingsTabManifest `json:"settings_tabs,omitempty"`
}

// SlotManifest injects one HTML fragment into a named console mount point.
type SlotManifest struct {
	Name       string `json:"name"`
	Body       string `json:"body"`
	Section    string `json:"section,omitempty"`
	Permission string `json:"permission,omitempty"`
}

// SettingsTabManifest adds a tab to the /settings page. The body is rendered
// inside the shell when the tab is selected via /settings?tab={id}.
type SettingsTabManifest struct {
	ID         string `json:"id"`
	Title      string `json:"title"`
	Icon       string `json:"icon,omitempty"`
	Body       string `json:"body"`
	Section    string `json:"section,omitempty"`
	Permission string `json:"permission,omitempty"`
}

// HookManifest subscribes the plugin to server events. Deliveries are signed
// with Secret using the Webhooks v1 header format.
type HookManifest struct {
	Events []string `json:"events"`
	URL    string   `json:"url"`
	Secret string   `json:"secret"`
}

// ServiceManifest declares the plugin's optional backend. Either URL names an
// externally managed HTTP service, or Command starts a process the server
// supervises on an assigned loopback port (passed as BD_PLUGIN_LISTEN). The
// service is reachable from the console through /api/plugins/{id}/...
type ServiceManifest struct {
	URL                   string            `json:"url,omitempty"`
	Command               []string          `json:"command,omitempty"`
	Workdir               string            `json:"workdir,omitempty"`
	Env                   map[string]string `json:"env,omitempty"`
	HealthPath            string            `json:"health_path,omitempty"`
	StartupTimeoutSeconds int               `json:"startup_timeout_seconds,omitempty"`
	Permission            string            `json:"permission,omitempty"`
}

var (
	pluginIDPattern   = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,47}$`)
	pageSlugPattern   = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)
	versionPattern    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+-]{0,31}$`)
	iconPattern       = regexp.MustCompile(`^[a-z0-9_]{1,48}$`)
	capabilityPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_.-]{0,63}$`)
	eventPattern      = regexp.MustCompile(`^(\*|[a-z0-9][a-z0-9_.-]{0,63})$`)
	assetRefPattern   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]*$`)
	envKeyPattern     = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,63}$`)
)

// navSectionKeys are the sidebar sections a plugin page may attach to.
// "plugins" creates its own section; the rest match web.BuildNav's keys.
var navSectionKeys = map[string]bool{
	"main":              true,
	"management":        true,
	"tools":             true,
	"system":            true,
	"lab":               true,
	"commercialization": true,
	"settings":          true,
	"plugins":           true,
}

// slotNames are the mount points the console templates render. Declaring any
// other name is a validation error so an injection cannot silently do nothing.
var slotNames = map[string]bool{
	"console.shell.before": true,
	"console.shell.after":  true,
	"dashboard.widgets":    true,
	"dashboard.sidebar":    true,
	"devices.toolbar":      true,
	"login.after":          true,
}

// builtinSettingsTabs are the tab ids the settings page owns; a plugin cannot
// shadow them.
var builtinSettingsTabs = map[string]bool{
	"general": true, "auth": true, "email": true, "time": true, "backup": true,
	"branding": true, "updates": true, "webhooks": true, "advanced": true,
}

// isEnabled reports whether the manifest opts in (default true).
func (m *Manifest) isEnabled() bool { return m.Enabled == nil || *m.Enabled }

// PagePath is the console URL of a plugin page. Slug "index" maps to the
// plugin root so the common single-page plugin needs no path suffix.
func PagePath(pluginID, slug string) string {
	if slug == "" || slug == "index" {
		return "/plugins/" + pluginID
	}
	return "/plugins/" + pluginID + "/" + slug
}

// ActivePage is the sidebar highlight token matching the page's nav entry.
func ActivePage(pluginID, slug string) string {
	return "plugin:" + pluginID + ":" + slug
}

// validateManifest checks syntax and scalar fields. File existence and sizes
// are checked by the registry when the plugin is resolved.
func validateManifest(m *Manifest) error {
	if m.APIVersion != APIVersion {
		return fmt.Errorf("unsupported api_version %d (this server supports %d)", m.APIVersion, APIVersion)
	}
	if !pluginIDPattern.MatchString(m.ID) {
		return fmt.Errorf("invalid id %q: lowercase letters, digits and hyphens, 2-48 characters", m.ID)
	}
	if s := strings.TrimSpace(m.Name); s == "" || len(s) > 80 {
		return fmt.Errorf("name is required (1-80 characters)")
	}
	if !versionPattern.MatchString(m.Version) {
		return fmt.Errorf("invalid version %q", m.Version)
	}
	if len(m.Description) > 280 {
		return fmt.Errorf("description exceeds 280 characters")
	}
	if len(m.Author) > 80 {
		return fmt.Errorf("author exceeds 80 characters")
	}
	if len(m.Homepage) > 200 {
		return fmt.Errorf("homepage exceeds 200 characters")
	}
	if err := validatePages(m); err != nil {
		return err
	}
	if m.Inject != nil {
		if err := validateInject(m.Inject); err != nil {
			return err
		}
	}
	if m.Hooks != nil {
		if err := validateHooks(m.Hooks); err != nil {
			return err
		}
	}
	if m.Service != nil {
		if err := validateService(m.Service); err != nil {
			return err
		}
	}
	return nil
}

func validatePages(m *Manifest) error {
	if len(m.Pages) > MaxPagesPerPlugin {
		return fmt.Errorf("too many pages: %d (limit %d)", len(m.Pages), MaxPagesPerPlugin)
	}
	slugs := make(map[string]bool, len(m.Pages))
	for i := range m.Pages {
		p := &m.Pages[i]
		if p.Slug == "" {
			p.Slug = "index"
		}
		if !pageSlugPattern.MatchString(p.Slug) {
			return fmt.Errorf("page %d: invalid slug %q", i, p.Slug)
		}
		if p.Slug == "assets" {
			return fmt.Errorf("page %d: slug \"assets\" is reserved", i)
		}
		if slugs[p.Slug] {
			return fmt.Errorf("page %d: duplicate slug %q", i, p.Slug)
		}
		slugs[p.Slug] = true
		if s := strings.TrimSpace(p.Title); s == "" || len(s) > 120 {
			return fmt.Errorf("page %s: title is required (1-120 characters)", p.Slug)
		}
		if p.Icon != "" && !iconPattern.MatchString(p.Icon) {
			return fmt.Errorf("page %s: invalid icon %q", p.Slug, p.Icon)
		}
		if p.NavSection != "" && !navSectionKeys[p.NavSection] {
			return fmt.Errorf("page %s: unknown nav_section %q", p.Slug, p.NavSection)
		}
		if err := validateGate(p.Section, p.Permission); err != nil {
			return fmt.Errorf("page %s: %w", p.Slug, err)
		}
		if err := validateFragment(p.Body); err != nil {
			return fmt.Errorf("page %s: body: %w", p.Slug, err)
		}
		if err := validateAssetList(p.Styles, ".css", "style"); err != nil {
			return fmt.Errorf("page %s: %w", p.Slug, err)
		}
		if err := validateAssetList(p.Scripts, ".js", "script"); err != nil {
			return fmt.Errorf("page %s: %w", p.Slug, err)
		}
	}
	return nil
}

func validateInject(inj *InjectManifest) error {
	if err := validateGate(inj.Section, inj.Permission); err != nil {
		return fmt.Errorf("inject: %w", err)
	}
	if err := validateAssetList(inj.Styles, ".css", "style"); err != nil {
		return fmt.Errorf("inject: %w", err)
	}
	if err := validateAssetList(inj.Scripts, ".js", "script"); err != nil {
		return fmt.Errorf("inject: %w", err)
	}
	if len(inj.Slots) > 16 {
		return fmt.Errorf("inject.slots: too many slots (%d, limit 16)", len(inj.Slots))
	}
	for i, slot := range inj.Slots {
		if !slotNames[slot.Name] {
			return fmt.Errorf("inject.slots[%d]: unknown slot name %q", i, slot.Name)
		}
		if err := validateGate(slot.Section, slot.Permission); err != nil {
			return fmt.Errorf("inject.slots[%d]: %w", i, err)
		}
		if err := validateFragment(slot.Body); err != nil {
			return fmt.Errorf("inject.slots[%d]: body: %w", i, err)
		}
	}
	if len(inj.SettingsTabs) > 8 {
		return fmt.Errorf("inject.settings_tabs: too many tabs (%d, limit 8)", len(inj.SettingsTabs))
	}
	seen := make(map[string]bool, len(inj.SettingsTabs))
	for i := range inj.SettingsTabs {
		tab := &inj.SettingsTabs[i]
		if !pageSlugPattern.MatchString(tab.ID) {
			return fmt.Errorf("inject.settings_tabs[%d]: invalid id %q", i, tab.ID)
		}
		if builtinSettingsTabs[tab.ID] {
			return fmt.Errorf("inject.settings_tabs[%d]: id %q is reserved by a built-in settings tab", i, tab.ID)
		}
		if seen[tab.ID] {
			return fmt.Errorf("inject.settings_tabs[%d]: duplicate id %q", i, tab.ID)
		}
		seen[tab.ID] = true
		if s := strings.TrimSpace(tab.Title); s == "" || len(s) > 60 {
			return fmt.Errorf("inject.settings_tabs[%s]: title is required (1-60 characters)", tab.ID)
		}
		if tab.Icon == "" {
			tab.Icon = "extension"
		}
		if !iconPattern.MatchString(tab.Icon) {
			return fmt.Errorf("inject.settings_tabs[%s]: invalid icon %q", tab.ID, tab.Icon)
		}
		if err := validateGate(tab.Section, tab.Permission); err != nil {
			return fmt.Errorf("inject.settings_tabs[%s]: %w", tab.ID, err)
		}
		if err := validateFragment(tab.Body); err != nil {
			return fmt.Errorf("inject.settings_tabs[%s]: body: %w", tab.ID, err)
		}
	}
	return nil
}

func validateHooks(h *HookManifest) error {
	if len(h.Events) == 0 {
		return fmt.Errorf("hooks.events must list at least one event type (or \"*\")")
	}
	seen := make(map[string]bool, len(h.Events))
	for i := range h.Events {
		ev := strings.TrimSpace(h.Events[i])
		if !eventPattern.MatchString(ev) {
			return fmt.Errorf("hooks.events[%d]: invalid event type %q", i, h.Events[i])
		}
		h.Events[i] = ev
		if seen[ev] {
			return fmt.Errorf("hooks.events: duplicate event type %q", ev)
		}
		seen[ev] = true
	}
	if err := validateHTTPURL(h.URL); err != nil {
		return fmt.Errorf("hooks.url: %w", err)
	}
	if len(h.Secret) < 16 || len(h.Secret) > 256 {
		return fmt.Errorf("hooks.secret must be 16-256 characters")
	}
	return nil
}

func validateService(svc *ServiceManifest) error {
	if (len(svc.Command) == 0) == (svc.URL == "") {
		return fmt.Errorf("service needs exactly one of url (external backend) or command (managed process)")
	}
	if svc.URL != "" {
		if err := validateHTTPURL(svc.URL); err != nil {
			return fmt.Errorf("service.url: %w", err)
		}
	}
	if len(svc.Command) > 0 {
		if len(svc.Command) > 32 {
			return fmt.Errorf("service.command: too many arguments (%d, limit 32)", len(svc.Command))
		}
		for i, arg := range svc.Command {
			if strings.TrimSpace(arg) == "" || len(arg) > 1024 || strings.ContainsRune(arg, '\x00') {
				return fmt.Errorf("service.command[%d]: empty or invalid argument", i)
			}
		}
		if svc.Workdir != "" && svc.Workdir != "." {
			if !assetRefPattern.MatchString(svc.Workdir) || !SafeRelPath(svc.Workdir) {
				return fmt.Errorf("service.workdir: %q must be a relative path inside the plugin directory", svc.Workdir)
			}
		}
		if svc.HealthPath != "" {
			if !strings.HasPrefix(svc.HealthPath, "/") || len(svc.HealthPath) > 200 ||
				strings.Contains(svc.HealthPath, "..") || strings.ContainsAny(svc.HealthPath, " \t\r\n?#") {
				return fmt.Errorf("service.health_path: %q must be an absolute path without query or fragments", svc.HealthPath)
			}
		}
		if svc.StartupTimeoutSeconds != 0 && (svc.StartupTimeoutSeconds < 1 || svc.StartupTimeoutSeconds > 120) {
			return fmt.Errorf("service.startup_timeout_seconds must be between 1 and 120")
		}
		if len(svc.Env) > 32 {
			return fmt.Errorf("service.env: too many variables (%d, limit 32)", len(svc.Env))
		}
		for key, value := range svc.Env {
			if !envKeyPattern.MatchString(key) {
				return fmt.Errorf("service.env: invalid variable name %q", key)
			}
			if strings.HasPrefix(key, "BD_PLUGIN_") {
				return fmt.Errorf("service.env: %q is reserved", key)
			}
			if len(value) > 4096 || strings.ContainsRune(value, '\x00') {
				return fmt.Errorf("service.env[%s]: invalid value", key)
			}
		}
	}
	if svc.Permission != "" && !capabilityPattern.MatchString(svc.Permission) {
		return fmt.Errorf("service.permission: invalid permission %q", svc.Permission)
	}
	return nil
}

func validateGate(section, permission string) error {
	if section != "" && !capabilityPattern.MatchString(section) {
		return fmt.Errorf("invalid section %q", section)
	}
	if permission != "" && !capabilityPattern.MatchString(permission) {
		return fmt.Errorf("invalid permission %q", permission)
	}
	return nil
}

func validateFragment(ref string) error {
	if !assetRefPattern.MatchString(ref) || !SafeRelPath(ref) {
		return fmt.Errorf("%q must be a relative path inside the plugin directory", ref)
	}
	if !strings.HasSuffix(ref, ".html") {
		return fmt.Errorf("%q must have the .html extension", ref)
	}
	return nil
}

func validateAssetList(refs []string, ext, kind string) error {
	for _, ref := range refs {
		if !assetRefPattern.MatchString(ref) || !SafeRelPath(ref) || !strings.HasSuffix(ref, ext) {
			return fmt.Errorf("%s %q must be a relative %s path", kind, ref, ext)
		}
	}
	return nil
}

func validateHTTPURL(raw string) error {
	if strings.TrimSpace(raw) != raw || raw == "" || len(raw) > 2048 {
		return fmt.Errorf("invalid URL")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("invalid URL: %w", err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return fmt.Errorf("only http and https are allowed")
	}
	if u.Host == "" {
		return fmt.Errorf("missing host")
	}
	if u.User != nil {
		return fmt.Errorf("URL credentials are not allowed")
	}
	return nil
}
