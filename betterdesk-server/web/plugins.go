package web

// Console plugin surface: pages contributed by manifests in the plugins
// directory are rendered inside the Go console shell with the same session,
// permission gates and CSP as built-in pages. The plugin supplies an HTML
// fragment and static assets; no plugin code runs in the server process.

import (
	"html/template"
	"net/http"
	"net/url"
	"os"
	"path"
	"strings"

	"github.com/unitronix/betterdesk-server/plugins"
)

// PluginPageData is the template payload for a plugin-contributed page.
type PluginPageData struct {
	ID      string
	Name    string
	Version string
	Slug    string
	Title   string
	Body    template.HTML
}

// Info is the identity island exposed to plugin scripts as window.BetterDeskPlugin.
func (p *PluginPageData) Info() map[string]string {
	return map[string]string{
		"id":      p.ID,
		"name":    p.Name,
		"version": p.Version,
		"slug":    p.Slug,
		"title":   p.Title,
	}
}

// pluginAssetTypes is the allowlist of static files the asset route will
// serve. HTML and other executable document types are deliberately absent:
// everything is served same-origin as the console.
var pluginAssetTypes = map[string]string{
	".css":   "text/css; charset=utf-8",
	".js":    "text/javascript; charset=utf-8",
	".json":  "application/json; charset=utf-8",
	".txt":   "text/plain; charset=utf-8",
	".png":   "image/png",
	".jpg":   "image/jpeg",
	".jpeg":  "image/jpeg",
	".gif":   "image/gif",
	".svg":   "image/svg+xml",
	".webp":  "image/webp",
	".ico":   "image/x-icon",
	".woff2": "font/woff2",
}

// SettingsTabView is one plugin-contributed tab on the /settings page.
type SettingsTabView struct {
	ID    string
	Title string
	Icon  string
	Body  template.HTML
}

// injectionGateAllowed evaluates a section/permission gate for UI injections.
// A nil viewer (public pages such as /login) only passes an empty gate.
func injectionGateAllowed(v *Viewer, section, permission string) bool {
	if section == "" && permission == "" {
		return true
	}
	if v == nil {
		return false
	}
	if section != "" && !v.HasSection(section) {
		return false
	}
	if permission != "" && !v.Has(permission) {
		return false
	}
	return true
}

func effectiveInjectionGate(baseSection, basePermission, section, permission string) (string, string) {
	if section == "" {
		section = baseSection
	}
	if permission == "" {
		permission = basePermission
	}
	return section, permission
}

// applyPluginInjections adds plugin global assets, slot fragments and settings
// tabs visible to viewer to the page payload.
func (h *Handler) applyPluginInjections(data *PageData, viewer *Viewer) {
	if h.pluginReg == nil || viewer == nil {
		return
	}
	for _, inj := range h.pluginReg.Injections() {
		if !injectionGateAllowed(viewer, inj.Section, inj.Permission) {
			continue
		}
		base := "/plugins/" + inj.PluginID + "/assets/"
		version := url.QueryEscape(inj.PluginVersion)
		for _, ref := range inj.Styles {
			data.PluginStyles = append(data.PluginStyles, base+ref+"?v="+version)
		}
		for _, ref := range inj.Scripts {
			data.PluginScripts = append(data.PluginScripts, base+ref+"?v="+version)
		}
		for _, slot := range inj.Slots {
			section, permission := effectiveInjectionGate(inj.Section, inj.Permission, slot.Section, slot.Permission)
			if !injectionGateAllowed(viewer, section, permission) {
				continue
			}
			if data.PluginSlots == nil {
				data.PluginSlots = make(map[string][]template.HTML)
			}
			data.PluginSlots[slot.Name] = append(data.PluginSlots[slot.Name], template.HTML(slot.Body))
		}
		for _, tab := range inj.SettingsTabs {
			section, permission := effectiveInjectionGate(inj.Section, inj.Permission, tab.Section, tab.Permission)
			if !injectionGateAllowed(viewer, section, permission) {
				continue
			}
			data.SettingsTabs = append(data.SettingsTabs, SettingsTabView{
				ID:    tab.ID,
				Title: tab.Title,
				Icon:  tab.Icon,
				Body:  template.HTML(tab.Body),
			})
		}
	}
}

// applyLoginInjections mounts public (gate-free) login.after fragments.
func (h *Handler) applyLoginInjections(data *PageData) {
	if h.pluginReg == nil {
		return
	}
	for _, inj := range h.pluginReg.Injections() {
		if inj.Section != "" || inj.Permission != "" {
			continue
		}
		for _, slot := range inj.Slots {
			if slot.Name != "login.after" || slot.Section != "" || slot.Permission != "" {
				continue
			}
			if data.PluginSlots == nil {
				data.PluginSlots = make(map[string][]template.HTML)
			}
			data.PluginSlots["login.after"] = append(data.PluginSlots["login.after"], template.HTML(slot.Body))
		}
	}
}

// pluginPageAllowed applies the page's section and permission gates. Both
// default to open for any signed-in operator; an unknown section or permission
// fails closed because the viewer never carries it.
func pluginPageAllowed(v *Viewer, page plugins.Page) bool {
	if page.Section != "" && !v.HasSection(page.Section) {
		return false
	}
	if page.Permission != "" && !v.Has(page.Permission) {
		return false
	}
	return true
}

func pluginAssetAllowed(v *Viewer, p plugins.Plugin) bool {
	if len(p.Pages) == 0 {
		return true
	}
	for _, page := range p.Pages {
		if pluginPageAllowed(v, page) {
			return true
		}
	}
	return false
}

// appendPluginNav adds plugin sidebar entries to the sections BuildNav
// produced. Pages without nav_section stay reachable by URL only.
func appendPluginNav(sections []NavSection, pages []plugins.Page, v *Viewer) []NavSection {
	for _, p := range pages {
		if !pluginPageAllowed(v, p) {
			continue
		}
		idx := -1
		for i := range sections {
			if sections[i].Key == p.NavSection {
				idx = i
				break
			}
		}
		if idx < 0 {
			if p.NavSection != "plugins" {
				continue
			}
			sections = append(sections, NavSection{
				Key:      "plugins",
				LabelKey: "nav.plugins",
				Fallback: "Plugins",
				Icon:     "extension",
				Items:    nil,
			})
			idx = len(sections) - 1
		}
		icon := p.Icon
		if icon == "" {
			icon = "extension"
		}
		sections[idx].Items = append(sections[idx].Items, NavItem{
			Href:     p.Path,
			LabelKey: "plugin." + p.PluginID + "." + p.Slug,
			Fallback: p.Title,
			Icon:     icon,
			Page:     p.ActivePage,
		})
	}
	return sections
}

// handlePluginPath serves /plugins/{id}[/{slug}] pages and
// /plugins/{id}/assets/{file} static files. It returns true when the request
// belonged to the plugin namespace, even if the answer was a 404.
func (h *Handler) handlePluginPath(w http.ResponseWriter, r *http.Request, nonce string, viewer *Viewer, authenticated bool) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		h.methodNotAllowed(w)
		return
	}
	if h.pluginReg == nil {
		h.renderError(w, r, nonce, http.StatusNotFound)
		return
	}
	rest := strings.TrimPrefix(r.URL.Path, "/plugins/")
	parts := strings.SplitN(rest, "/", 2)
	pluginID := parts[0]
	sub := ""
	if len(parts) == 2 {
		sub = parts[1]
	}
	if pluginID == "" {
		h.renderError(w, r, nonce, http.StatusNotFound)
		return
	}

	if strings.HasPrefix(sub, "assets/") {
		pl, ok := h.pluginReg.Plugin(pluginID)
		if !ok {
			h.renderError(w, r, nonce, http.StatusNotFound)
			return
		}
		if !authenticated {
			http.Redirect(w, r, "/login", http.StatusSeeOther)
			return
		}
		if !pluginAssetAllowed(viewer, pl) {
			h.renderError(w, r, nonce, http.StatusForbidden)
			return
		}
		h.servePluginAsset(w, r, pl, strings.TrimPrefix(sub, "assets/"))
		return
	}

	slug := sub
	if slug == "" {
		slug = "index"
	}
	if strings.Contains(slug, "/") || slug == "assets" {
		h.renderError(w, r, nonce, http.StatusNotFound)
		return
	}
	page, ok := h.pluginReg.Page(plugins.PagePath(pluginID, slug))
	if !ok {
		h.renderError(w, r, nonce, http.StatusNotFound)
		return
	}
	if !authenticated {
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return
	}
	if !pluginPageAllowed(viewer, page) {
		h.renderError(w, r, nonce, http.StatusForbidden)
		return
	}
	h.renderPluginPage(w, r, nonce, viewer, page)
}

func (h *Handler) renderPluginPage(w http.ResponseWriter, r *http.Request, nonce string, viewer *Viewer, page plugins.Page) {
	data := h.shellData(r, nonce, viewer, page.ActivePage)
	data.Title = page.Title
	data.BodyClass = "section-page"
	data.Plugin = &PluginPageData{
		ID:      page.PluginID,
		Name:    page.PluginName,
		Version: page.PluginVersion,
		Slug:    page.Slug,
		Title:   page.Title,
		Body:    template.HTML(page.Body),
	}
	version := url.QueryEscape(page.PluginVersion)
	for _, ref := range page.Styles {
		data.PluginStyles = append(data.PluginStyles,
			"/plugins/"+page.PluginID+"/assets/"+ref+"?v="+version)
	}
	for _, ref := range page.Scripts {
		data.PluginScripts = append(data.PluginScripts,
			"/plugins/"+page.PluginID+"/assets/"+ref+"?v="+version)
	}
	h.renderer.renderPage(w, http.StatusOK, "plugin_page", data)
}

func (h *Handler) servePluginAsset(w http.ResponseWriter, r *http.Request, pl plugins.Plugin, rel string) {
	contentType, ok := pluginAssetTypes[strings.ToLower(path.Ext(rel))]
	if !ok {
		http.NotFound(w, r)
		return
	}
	full, err := plugins.SafeJoin(pl.Dir, rel)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	info, err := os.Stat(full)
	if err != nil || !info.Mode().IsRegular() {
		http.NotFound(w, r)
		return
	}
	file, err := os.Open(full)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer file.Close()
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Cache-Control", "public, max-age=300")
	http.ServeContent(w, r, info.Name(), info.ModTime(), file)
}
