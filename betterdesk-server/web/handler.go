package web

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"io"
	"io/fs"
	"log"
	"net/http"
	"path"
	"strings"

	"github.com/unitronix/betterdesk-server/web/i18n"
)

// Handler serves the SSR console pages and embedded assets. API traffic is
// always delegated to the Go API handler; when node is non-nil (PANEL_UI=node)
// every non-API request is proxied to the Node console instead, giving the
// operator a single URL during the migration.
type Handler struct {
	api      http.Handler
	node     http.Handler
	renderer *Renderer
	assets   fs.FS
	reg      *i18n.Registry
	identity IdentityFunc
	nodeURL  string
}

// HandlerOptions carries the console-shell dependencies that live outside the
// renderer: session resolution and the address of the Node console used by the
// migration placeholder.
type HandlerOptions struct {
	Identity IdentityFunc
	NodeURL  string
}

// NewHandler builds the console web handler. api, renderer and identity are
// required; node may be nil.
func NewHandler(api http.Handler, node http.Handler, renderer *Renderer, opts HandlerOptions) http.Handler {
	if renderer == nil {
		panic("web: NewHandler requires a renderer")
	}
	return &Handler{
		api:      api,
		node:     node,
		renderer: renderer,
		assets:   Assets(),
		reg:      renderer.reg,
		identity: opts.Identity,
		nodeURL:  strings.TrimRight(strings.TrimSpace(opts.NodeURL), "/"),
	}
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	nonce := randomNonce()
	setSecurityHeaders(w, r, nonce)

	requestPath := r.URL.Path

	if r.Method == http.MethodGet && requestPath == "/healthz" {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = io.WriteString(w, "ok\n")
		return
	}

	// Locale catalogue for client-side islands. Intercepted ahead of the API
	// proxy because the route lives under /api/panel/ for parity with Node.
	if r.Method == http.MethodGet && strings.HasPrefix(requestPath, "/api/panel/i18n/") {
		h.handleI18nCatalogue(w, r)
		return
	}

	if requestPath == "/api" || strings.HasPrefix(requestPath, "/api/") {
		if h.api == nil {
			http.Error(w, "api unavailable", http.StatusBadGateway)
			return
		}
		h.api.ServeHTTP(w, r)
		return
	}

	if h.node != nil {
		h.node.ServeHTTP(w, r)
		return
	}

	isRead := r.Method == http.MethodGet || r.Method == http.MethodHead
	viewer, authenticated := h.viewer(r)

	switch {
	case isRead && requestPath == "/login":
		if authenticated {
			http.Redirect(w, r, "/", http.StatusSeeOther)
			return
		}
		h.handleLogin(w, r, nonce)
	case isRead && requestPath == "/":
		if !authenticated {
			http.Redirect(w, r, "/login", http.StatusSeeOther)
			return
		}
		h.handleDashboard(w, r, nonce, viewer)
	case isRead && authenticated && requestPath == "/devices":
		h.handleSectionPage(w, r, nonce, viewer, sectionPageSpec{
			Section: "devices", Template: "devices_page",
			Page: "devices", TitleKey: "nav.devices", BodyClass: "section-page",
			Styles: []string{"devices"}, Scripts: []string{"devices"},
		})
	case isRead && authenticated && requestPath == "/users":
		h.handleSectionPage(w, r, nonce, viewer, sectionPageSpec{
			Section: "users", Template: "users_page",
			Page: "users", TitleKey: "nav.users", BodyClass: "section-page",
			Styles: []string{"users"}, Scripts: []string{"users"},
		})
	case isRead && authenticated && requestPath == "/registrations":
		h.handleSectionPage(w, r, nonce, viewer, sectionPageSpec{
			Section: "registrations", Template: "registrations_page",
			Page: "registrations", TitleKey: "nav.registrations", BodyClass: "section-page",
			Styles: []string{"registrations"}, Scripts: []string{"registrations"},
		})
	case isRead && authenticated && requestPath == "/server-management":
		h.handleSectionPage(w, r, nonce, viewer, sectionPageSpec{
			Section: "server-management", Template: "server_management_page",
			Page: "server-management", TitleKey: "nav.server_management", BodyClass: "section-page",
			Styles: []string{"dashboard", "ui-polish"}, Scripts: []string{"server_management"},
		})
	case isRead && authenticated && requestPath == "/keys":
		h.handleSectionPage(w, r, nonce, viewer, sectionPageSpec{
			Section: "server-management", Template: "keys_page",
			Page: "keys", TitleKey: "nav.keys", BodyClass: "section-page",
			Styles: []string{"console-pages"}, Scripts: []string{"keys"},
		})
	case isRead && authenticated && requestPath == "/automation":
		h.handleSectionPage(w, r, nonce, viewer, sectionPageSpec{
			Section: "automation", Template: "automation_page",
			Page: "automation", TitleKey: "nav.automation", BodyClass: "section-page",
			Styles: []string{"console-pages"}, Scripts: []string{"automation"},
		})
	case isRead && authenticated && requestPath == "/activity":
		h.handleSectionPage(w, r, nonce, viewer, sectionPageSpec{
			Section: "activity", Template: "activity_page",
			Page: "activity", TitleKey: "nav.activity", BodyClass: "section-page",
			Styles: []string{"console-pages"}, Scripts: []string{"activity_console"},
		})
	case isRead && authenticated && requestPath == "/security-audit":
		h.handleSectionPage(w, r, nonce, viewer, sectionPageSpec{
			Section: "security-audit", Template: "security_audit_page",
			Page: "security-audit", TitleKey: "nav.security_audit", BodyClass: "section-page",
			Styles: []string{"console-pages"}, Scripts: []string{"security_audit"},
		})
	case isRead && pageSpecs[requestPath].TitleKey != "":
		if !authenticated {
			http.Redirect(w, r, "/login", http.StatusSeeOther)
			return
		}
		h.handleMigrationPage(w, r, nonce, viewer, requestPath)
	case isRead && (requestPath == "/favicon.svg" || requestPath == "/branding/favicon.svg"):
		h.serveAsset(w, r, "favicon.svg")
	case isRead && (strings.HasPrefix(requestPath, "/css/") || strings.HasPrefix(requestPath, "/fonts/") || strings.HasPrefix(requestPath, "/js/")):
		h.serveAsset(w, r, strings.TrimPrefix(requestPath, "/"))
	case requestPath == "/login" || requestPath == "/" || pageSpecs[requestPath].TitleKey != "":
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	default:
		h.renderError(w, r, nonce, http.StatusNotFound)
	}
}

// viewer resolves the browser session when an identity source is configured.
func (h *Handler) viewer(r *http.Request) (*Viewer, bool) {
	if h.identity == nil {
		return nil, false
	}
	return h.identity(r)
}

// pageSpec describes a console page the shell knows about. Implemented pages
// branch before the placeholder is rendered.
type pageSpec struct {
	TitleKey string
}

var pageSpecs = map[string]pageSpec{
	"/devices":            {TitleKey: "nav.devices"},
	"/pairing":            {TitleKey: "nav.pair_agent"},
	"/registrations":      {TitleKey: "nav.registrations"},
	"/client-branding":    {TitleKey: "nav.client_branding"},
	"/tickets":            {TitleKey: "nav.tickets"},
	"/automation":         {TitleKey: "nav.automation"},
	"/reports":            {TitleKey: "nav.reports"},
	"/keys":               {TitleKey: "nav.keys"},
	"/agents":             {TitleKey: "nav.agents"},
	"/remote":             {TitleKey: "nav.remote"},
	"/tokens":             {TitleKey: "nav.tokens"},
	"/organizations":      {TitleKey: "nav.organizations"},
	"/policies":           {TitleKey: "nav.policies"},
	"/strategies":         {TitleKey: "devices.strategies_title"},
	"/attestation":        {TitleKey: "nav.attestation"},
	"/users":              {TitleKey: "nav.users"},
	"/security-audit":     {TitleKey: "nav.security_audit"},
	"/permissions":        {TitleKey: "nav.permissions"},
	"/languages":          {TitleKey: "nav.languages"},
	"/inventory":          {TitleKey: "nav.inventory"},
	"/toolkit":            {TitleKey: "nav.toolkit"},
	"/scaling":            {TitleKey: "nav.scaling"},
	"/network":            {TitleKey: "nav.network"},
	"/activity":           {TitleKey: "nav.activity"},
	"/cdap":               {TitleKey: "nav.cdap"},
	"/fleet":              {TitleKey: "nav.fleet"},
	"/chat":               {TitleKey: "nav.chat"},
	"/cdap-studio":        {TitleKey: "nav.sdk_studio"},
	"/dataguard":          {TitleKey: "nav.dataguard"},
	"/resource-control":   {TitleKey: "nav.resource_control"},
	"/server-management":  {TitleKey: "nav.server_management"},
	"/commercialization":  {TitleKey: "nav.commercialization"},
	"/settings":           {TitleKey: "nav.settings"},
	"/server-attestation": {TitleKey: "nav.server_attestation"},
}

func (h *Handler) handleLogin(w http.ResponseWriter, r *http.Request, nonce string) {
	lang, persist := h.renderer.ResolveLanguage(r)
	if persist {
		http.SetCookie(w, &http.Cookie{
			Name:     "betterdesk_lang",
			Value:    lang,
			Path:     "/",
			MaxAge:   365 * 24 * 60 * 60,
			SameSite: http.SameSiteLaxMode,
			Secure:   isHTTPS(r),
		})
	}
	data := h.renderer.newPageData(r, nonce, "")
	data.Title = data.T("auth.login")
	data.BodyClass = "login-page"
	h.renderer.render(w, http.StatusOK, "login", data)
}

func (h *Handler) handleDashboard(w http.ResponseWriter, r *http.Request, nonce string, viewer *Viewer) {
	data := h.shellData(r, nonce, viewer, "dashboard")
	data.Title = data.T("dashboard.title")
	data.BodyClass = "dashboard-page"
	data.Styles = []string{"dashboard"}
	data.Scripts = []string{"dashboard"}
	h.renderer.renderPage(w, http.StatusOK, "dashboard_page", data)
}

// sectionPageSpec describes a page that is fully served by the Go console.
type sectionPageSpec struct {
	Section   string
	Template  string
	Page      string
	TitleKey  string
	BodyClass string
	Styles    []string
	Scripts   []string
}

func (h *Handler) handleSectionPage(w http.ResponseWriter, r *http.Request, nonce string, viewer *Viewer, spec sectionPageSpec) {
	if !viewer.HasSection(spec.Section) {
		h.renderError(w, r, nonce, http.StatusForbidden)
		return
	}
	data := h.shellData(r, nonce, viewer, spec.Page)
	data.Title = data.TOr(spec.TitleKey, humanizePage(spec.Page))
	data.BodyClass = spec.BodyClass
	data.Styles = spec.Styles
	data.Scripts = spec.Scripts
	h.renderer.renderPage(w, http.StatusOK, spec.Template, data)
}

// handleMigrationPage renders a section that still lives in the Node console.
// The shell, navigation and permissions are Go's; the page body names the
// remaining owner and links to it instead of pretending to be finished.
func (h *Handler) handleMigrationPage(w http.ResponseWriter, r *http.Request, nonce string, viewer *Viewer, requestPath string) {
	spec := pageSpecs[requestPath]
	page := strings.TrimPrefix(requestPath, "/")
	data := h.shellData(r, nonce, viewer, page)
	data.Title = data.TOr(spec.TitleKey, humanizePage(page))
	data.BodyClass = "migration-page"
	data.Styles = []string{"ui-polish"}
	data.Message = data.TOr("console.migration_notice", "Ta sekcja jest jeszcze obsługiwana przez konsolę Node.")
	h.renderer.renderPage(w, http.StatusOK, "migration_page", data)
}

func (h *Handler) shellData(r *http.Request, nonce string, viewer *Viewer, activePage string) *PageData {
	data := h.renderer.newPageData(r, nonce, "")
	data.Viewer = viewer
	data.Nav = BuildNav(viewer)
	data.ActivePage = activePage
	data.ActiveTab = r.URL.Query().Get("tab")
	data.NodeURL = h.nodeURL
	return data
}

func humanizePage(page string) string {
	page = strings.ReplaceAll(page, "-", " ")
	if page == "" {
		return "BetterDesk"
	}
	return strings.ToUpper(page[:1]) + page[1:]
}

func (h *Handler) renderError(w http.ResponseWriter, r *http.Request, nonce string, status int) {
	data := h.renderer.newPageData(r, nonce, "")
	data.Status = status
	switch status {
	case http.StatusForbidden:
		data.Title = data.T("errors.forbidden_title")
		data.Message = data.T("errors.forbidden_message")
	case http.StatusInternalServerError:
		data.Title = data.T("errors.server_error_title")
		data.Message = data.T("errors.server_error_message")
	default:
		data.Title = data.T("errors.not_found_title")
		data.Message = data.T("errors.not_found_message")
	}
	h.renderer.render(w, status, "error", data)
}

// handleI18nCatalogue serves the merged translation tree for one locale.
// Route: GET /api/panel/i18n/{lang}
func (h *Handler) handleI18nCatalogue(w http.ResponseWriter, r *http.Request) {
	code := canonicalLocale(strings.TrimPrefix(r.URL.Path, "/api/panel/i18n/"))
	if code == "" || !i18n.Has(code) {
		writeJSONError(w, http.StatusNotFound, "unknown language")
		return
	}
	meta, _ := i18n.Meta(code)
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "public, max-age=300")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"lang":         code,
		"rtl":          meta.RTL,
		"translations": h.reg.MergedTranslations(code),
	})
}

func (h *Handler) serveAsset(w http.ResponseWriter, r *http.Request, name string) {
	clean := strings.TrimPrefix(path.Clean("/"+name), "/")
	if clean == "" || clean == "." {
		http.NotFound(w, r)
		return
	}
	info, err := fs.Stat(h.assets, clean)
	if err != nil || info.IsDir() {
		http.NotFound(w, r)
		return
	}
	file, err := h.assets.Open(clean)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer file.Close()

	if r.URL.Query().Get("v") != "" {
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	} else {
		w.Header().Set("Cache-Control", "public, max-age=3600")
	}
	seeker, ok := file.(io.ReadSeeker)
	if !ok {
		http.Error(w, "asset is not seekable", http.StatusInternalServerError)
		return
	}
	http.ServeContent(w, r, clean, info.ModTime(), seeker)
}

func setSecurityHeaders(w http.ResponseWriter, r *http.Request, nonce string) {
	h := w.Header()
	h.Set("Content-Security-Policy", strings.Join([]string{
		"default-src 'self'",
		"script-src 'self' 'nonce-" + nonce + "'",
		"script-src-attr 'none'",
		"style-src 'self' 'unsafe-inline'",
		"font-src 'self'",
		"img-src 'self' data: blob:",
		"media-src 'self' blob:",
		"connect-src 'self' ws: wss:",
		"object-src 'none'",
		"base-uri 'self'",
		"form-action 'self'",
		"frame-ancestors 'self'",
		"frame-src 'self'",
	}, "; "))
	h.Set("X-Frame-Options", "SAMEORIGIN")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("X-XSS-Protection", "0")
	h.Set("Referrer-Policy", "strict-origin-when-cross-origin")
	h.Set("Permissions-Policy", "geolocation=(), microphone=(self), camera=(), payment=(), usb=()")
	h.Set("Cache-Control", "no-store")
	if isHTTPS(r) {
		h.Set("Strict-Transport-Security", "max-age=31536000; includeSubDomains")
	}
}

func isHTTPS(r *http.Request) bool {
	return r.TLS != nil || strings.EqualFold(strings.TrimSpace(r.Header.Get("X-Forwarded-Proto")), "https")
}

func randomNonce() string {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		// A weak nonce is still a per-request CSP value; log and continue so
		// the console never becomes unavailable because entropy failed.
		log.Printf("[console-web] nonce entropy: %v", err)
	}
	return base64.StdEncoding.EncodeToString(buf)
}

func writeJSONError(w http.ResponseWriter, status int, message string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": message})
}
