package web

import (
	"bytes"
	"encoding/json"
	"fmt"
	"html/template"
	"log"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/unitronix/betterdesk-server/web/i18n"
)

// Options configures the renderer. ProductVersion and AppName surface in the
// page chrome; DefaultLanguage is the fallback when the browser requests a
// locale the console does not ship.
type Options struct {
	ProductVersion  string
	AppName         string
	DefaultLanguage string
}

// Renderer owns the parsed template set, the locale registry and the asset
// cache-busting version. It is safe for concurrent use.
type Renderer struct {
	opts   Options
	reg    *i18n.Registry
	tmpl   *template.Template
	assetV string
}

// New parses the embedded templates and locale catalogue.
func New(opts Options) (*Renderer, error) {
	if opts.AppName == "" {
		opts.AppName = "BetterDesk"
	}
	if opts.DefaultLanguage == "" {
		opts.DefaultLanguage = "en"
	}
	reg, err := i18n.New(opts.DefaultLanguage)
	if err != nil {
		return nil, err
	}
	// A per-process suffix mirrors the Node console's cacheVersion: assets are
	// immutable per deployment, so an update can never serve a stale stylesheet.
	assetV := fmt.Sprintf("%s.%d", opts.ProductVersion, time.Now().UnixNano())

	tmpl, err := template.New("root").Option("missingkey=error").ParseFS(templateSources(),
		"layouts/*.html", "partials/*.html", "pages/*.html", "errors/*.html")
	if err != nil {
		return nil, fmt.Errorf("web: parse templates: %w", err)
	}
	return &Renderer{opts: opts, reg: reg, tmpl: tmpl, assetV: assetV}, nil
}

// Languages exposes the shipped locale list (for the language picker).
func (r *Renderer) Languages() []i18n.Language { return r.reg.Languages() }

// PageData is the template payload. T and Tf are bound to the request locale.
type PageData struct {
	Lang      string
	Dir       string
	RTL       bool
	Title     string
	AppName   string
	Version   string
	AssetV    string
	Nonce     string
	BodyClass string
	CSRF      string
	Langs     []i18n.Language
	Status    int
	Message   string

	// DeferredOwner is "node" or "hostd" on migration pages; empty elsewhere.
	DeferredOwner string

	// Browser client login state (/remote/login).
	ReturnURL      string
	SessionExpired bool

	// Browser client dashboard state (/remote). The embedded islands read the
	// same window.BetterDesk shape the Node console produces.
	Translations map[string]any
	User         map[string]any

	// Browser client viewer state (/remote/{deviceId}).
	DeviceID     string
	DeviceName   string
	ServerPubKey string
	Capabilities map[string]any
	Connection   map[string]any
	GuestToken   string

	// Guest Access Link dashboard state (/remote/guest).
	GuestAccess map[string]any

	// BetterRDP pairing guidance on the pairing page.
	BetterRdpState  string
	BetterRdpAPIURL string

	// Console shell state (authenticated pages only).
	Viewer       *Viewer
	Nav          []NavSection
	ActivePage   string
	ActiveTab    string
	ActiveOrg    string
	ActiveDevice string
	NodeURL      string
	Styles       []string
	Scripts      []string
	Content      template.HTML
	Branding     ConsoleBranding

	// Plugin-contributed page state (see plugins.go). PluginStyles and
	// PluginScripts hold absolute URLs under /plugins/{id}/assets/.
	Plugin        *PluginPageData
	PluginStyles  []string
	PluginScripts []string
	PluginSlots   map[string][]template.HTML
	SettingsTabs  []SettingsTabView

	// ClientI18n carries the merged wizard/deployment/nav translation subtrees
	// for client-side islands (wizard.js, deployment.js) so they translate
	// without an extra fetch.
	ClientI18n map[string]any

	reg *i18n.Registry
}

// HasPermission exposes the viewer's effective permission set to templates.
func (d *PageData) HasPermission(perm string) bool { return d.Viewer.Has(perm) }

// Slots returns the plugin HTML fragments injected at a named mount point.
func (d *PageData) Slots(name string) []template.HTML {
	if d.PluginSlots == nil {
		return nil
	}
	return d.PluginSlots[name]
}

// HasSettingsTab reports whether a plugin-contributed settings tab exists.
func (d *PageData) HasSettingsTab(id string) bool {
	for _, tab := range d.SettingsTabs {
		if tab.ID == id {
			return true
		}
	}
	return false
}

// ScriptJSON marshals data for an inline script block. html/template already
// escapes JS string literals, but maps and slices must be emitted as raw JSON,
// so this helper keeps the "<" escaping the Node safeJsonScript helper uses.
func (d *PageData) ScriptJSON(v any) template.JS {
	if v == nil {
		return "null"
	}
	raw, err := json.Marshal(v)
	if err != nil {
		log.Printf("[console-web] script json: %v", err)
		return "null"
	}
	escaped := strings.NewReplacer(
		"<", `\u003c`,
		">", `\u003e`,
		"&", `\u0026`,
		"\u2028", `\u2028`,
		"\u2029", `\u2029`,
	).Replace(string(raw))
	return template.JS(escaped)
}

// T resolves a translation key for the page locale.
func (d *PageData) T(key string) string {
	return d.reg.Translate(d.Lang, key)
}

// Tf resolves a translation key and substitutes {name} placeholders from
// alternating name/value pairs.
func (d *PageData) Tf(key string, vars ...string) string {
	return d.reg.Translate(d.Lang, key, vars...)
}

// TGroup returns the merged translation subtree for one namespace, for pages
// that hand a whole key group to a client-side island as JSON.
func (d *PageData) TGroup(group string) map[string]any {
	merged := d.reg.MergedTranslations(d.Lang)
	if value, ok := merged[group].(map[string]any); ok {
		return value
	}
	return map[string]any{}
}

// TOr resolves a key and falls back to a literal when the locale does not ship
// it (the Node templates use the same pattern for newer labels).
func (d *PageData) TOr(key, fallback string) string {
	if value := d.reg.Translate(d.Lang, key); value != "" && value != key {
		return value
	}
	return fallback
}

// ResolveLanguage picks the request locale using the Node console's priority:
// ?lang=, then the betterdesk_lang cookie, then Accept-Language, then the
// default. It reports whether the query parameter should be persisted.
func (r *Renderer) ResolveLanguage(req *http.Request) (lang string, persist bool) {
	if query := strings.TrimSpace(req.URL.Query().Get("lang")); query != "" && i18n.Has(canonicalLocale(query)) {
		return canonicalLocale(query), true
	}
	if cookie, err := req.Cookie("betterdesk_lang"); err == nil {
		if code := canonicalLocale(cookie.Value); i18n.Has(code) {
			return code, false
		}
	}
	if header := req.Header.Get("Accept-Language"); header != "" {
		if code := r.matchAcceptLanguage(header); code != "" {
			return code, false
		}
	}
	return r.reg.DefaultCode(), false
}

func (r *Renderer) matchAcceptLanguage(header string) string {
	type candidate struct {
		code string
		q    float64
	}
	var candidates []candidate
	for _, part := range strings.Split(header, ",") {
		fields := strings.Split(part, ";")
		raw := strings.TrimSpace(fields[0])
		if raw == "" || raw == "*" {
			continue
		}
		q := 1.0
		for _, param := range fields[1:] {
			param = strings.TrimSpace(param)
			if strings.HasPrefix(param, "q=") {
				if parsed, err := strconv.ParseFloat(strings.TrimPrefix(param, "q="), 64); err == nil {
					q = parsed
				}
			}
		}
		candidates = append(candidates, candidate{code: raw, q: q})
	}
	sort.SliceStable(candidates, func(i, j int) bool { return candidates[i].q > candidates[j].q })
	for _, cand := range candidates {
		if code := canonicalLocale(cand.code); i18n.Has(code) {
			return code
		}
		if base := strings.SplitN(cand.code, "-", 2)[0]; i18n.Has(base) {
			return base
		}
	}
	return ""
}

// canonicalLocale maps a case-insensitive tag (e.g. "zh-tw") onto the shipped
// spelling ("zh-TW").
func canonicalLocale(raw string) string {
	raw = strings.TrimSpace(raw)
	lower := strings.ToLower(raw)
	for _, lang := range shippedLocaleCodes() {
		if strings.ToLower(lang) == lower {
			return lang
		}
	}
	return lower
}

var localeCodes = func() []string {
	out := make([]string, 0, 32)
	for _, lang := range i18n.MetaList() {
		out = append(out, lang.Code)
	}
	return out
}()

func shippedLocaleCodes() []string { return localeCodes }

// newPageData builds the template payload for one request.
func (r *Renderer) newPageData(req *http.Request, nonce, title string) *PageData {
	lang, _ := r.ResolveLanguage(req)
	meta, _ := i18n.Meta(lang)
	dir := "ltr"
	if meta.RTL {
		dir = "rtl"
	}
	csrf := ""
	if cookie, err := req.Cookie("bd_console_csrf"); err == nil {
		csrf = cookie.Value
	}
	return &PageData{
		Lang:       lang,
		Dir:        dir,
		RTL:        meta.RTL,
		Title:      title,
		AppName:    r.opts.AppName,
		Version:    r.opts.ProductVersion,
		AssetV:     r.assetV,
		Nonce:      nonce,
		CSRF:       csrf,
		Langs:      r.reg.Languages(),
		ClientI18n: r.clientI18n(lang),
		reg:        r.reg,
	}
}

// clientI18nSettingsKeys are the settings labels used by client-side wizard
// islands. Keeping the list explicit avoids shipping the whole settings tree
// in every app shell response.
var clientI18nSettingsKeys = []string{
	"client_sessions_expiry_days",
	"client_sessions_expiry_hint",
	"client_sessions_max_days",
	"client_sessions_max_days_hint",
	"client_sessions_sliding",
	"client_sessions_sliding_hint",
	"enrollment_rich_approve",
	"enrollment_rich_approve_hint",
	"enrollment_tag_picker",
	"enrollment_tag_picker_hint",
}

// clientI18n returns the wizard/deployment/nav translation groups for
// client-side islands. The shell renders every other string server-side, so
// only the wizard shell and hub dynamic labels need the tree in the browser.
func (r *Renderer) clientI18n(lang string) map[string]any {
	merged := r.reg.MergedTranslations(lang)
	out := map[string]any{}
	for _, group := range []string{"wizard", "deployment", "nav"} {
		if value, ok := merged[group]; ok {
			out[group] = value
		}
	}
	if settings, ok := merged["settings"].(map[string]any); ok {
		subset := map[string]any{}
		for _, key := range clientI18nSettingsKeys {
			if value, ok := settings[key]; ok {
				subset[key] = value
			}
		}
		if email, ok := settings["email"].(map[string]any); ok {
			subset["email"] = email
		}
		if len(subset) > 0 {
			out["settings"] = subset
		}
	}
	return out
}

// render executes a page template into a buffer so a template error never
// produces a half-written response.
// renderPage executes a page fragment and then the shared console shell. Go
// templates have no inheritance, so the shell receives the rendered fragment as
// trusted HTML produced by the same process.
func (r *Renderer) renderPage(w http.ResponseWriter, status int, pageTemplate string, data *PageData) {
	var fragment bytes.Buffer
	if err := r.tmpl.ExecuteTemplate(&fragment, pageTemplate, data); err != nil {
		log.Printf("[console-web] render %s: %v", pageTemplate, err)
		http.Error(w, "console template error", http.StatusInternalServerError)
		return
	}
	data.Content = template.HTML(fragment.String())
	r.render(w, status, "app", data)
}

func (r *Renderer) render(w http.ResponseWriter, status int, name string, data *PageData) {
	var buf bytes.Buffer
	if err := r.tmpl.ExecuteTemplate(&buf, name, data); err != nil {
		log.Printf("[console-web] render %s: %v", name, err)
		http.Error(w, "console template error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	if _, err := buf.WriteTo(w); err != nil {
		log.Printf("[console-web] write %s: %v", name, err)
	}
}
