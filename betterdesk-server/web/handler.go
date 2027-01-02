package web

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net/http"
	"path"
	"strings"
	"time"

	eventsModule "github.com/unitronix/betterdesk-server/events"
	"github.com/unitronix/betterdesk-server/plugins"
	"github.com/unitronix/betterdesk-server/web/i18n"
)

// Handler serves the SSR console pages and embedded assets. API traffic is
// always delegated to the Go API handler. The Node console keeps the browser
// client (/remote), every WebSocket path and the assets those pages load; when
// PANEL_UI=node it also serves every other page, giving the operator a single
// URL during the migration.
type Handler struct {
	api         http.Handler
	node        http.Handler
	proxyPages  bool
	renderer    *Renderer
	assets      fs.FS
	reg         *i18n.Registry
	identity    IdentityFunc
	branding    BrandingFunc
	nodeURL     string
	rdLimiter   *rdPageLimiter
	fileLimiter *rdPageLimiter
	events      *eventsModule.Bus
	pluginReg   *plugins.Registry

	betterRdpEnabled bool
	publicAPIURL     string
	apiPort          int
}

// HandlerOptions carries the console-shell dependencies that live outside the
// renderer: session resolution, console branding and the address of the Node
// console used by the migration placeholder.
type HandlerOptions struct {
	Identity IdentityFunc
	NodeURL  string
	Branding BrandingFunc
	// ProxyPages is true under PANEL_UI=node: every non-API request that the
	// Node carve-out does not already own is proxied to the Node console.
	ProxyPages bool
	// Events powers the Go console's live ticket-chat channel. When nil the
	// socket falls through to the Node carve-out and the page falls back to
	// polling.
	Events *eventsModule.Bus
	// Plugins supplies the manifests loaded from the plugins directory. When
	// nil the /plugins/ namespace answers 404 and no sidebar entries are added.
	Plugins *plugins.Registry
	// BetterRdpEnabled mirrors BETTERRDP_ENABLED for the pairing page guidance.
	BetterRdpEnabled bool
	// PublicAPIURL and APIPort build the advertised BetterRDP host API address
	// when BetterRdpEnabled is true and the integration is reachable.
	PublicAPIURL string
	APIPort      int
}

// NewHandler builds the console web handler. api, renderer and identity are
// required; node and branding may be nil.
func NewHandler(api http.Handler, node http.Handler, renderer *Renderer, opts HandlerOptions) http.Handler {
	if renderer == nil {
		panic("web: NewHandler requires a renderer")
	}
	return &Handler{
		api:         api,
		node:        node,
		proxyPages:  opts.ProxyPages,
		renderer:    renderer,
		assets:      Assets(),
		reg:         renderer.reg,
		identity:    opts.Identity,
		branding:    opts.Branding,
		nodeURL:     strings.TrimRight(strings.TrimSpace(opts.NodeURL), "/"),
		rdLimiter:   newRDClientPageLimiter(),
		fileLimiter: newFileAccessLimiter(),
		events:      opts.Events,
		pluginReg:   opts.Plugins,

		betterRdpEnabled: opts.BetterRdpEnabled,
		publicAPIURL:     strings.TrimRight(strings.TrimSpace(opts.PublicAPIURL), "/"),
		apiPort:          opts.APIPort,
	}
}

// nodeOwnedPath reports whether the Node console owns this path whatever
// PANEL_UI says. The browser client (/remote), every WebSocket path and the
// MeshCentral .ashx endpoints stay on Node permanently: they are not a
// migration stage, and the Go console has no implementation for them.
func nodeOwnedPath(path string) bool {
	switch path {
	case "/meshrelay.ashx", "/agent.ashx", "/control.ashx":
		return true
	case "/remote-dashboard", "/remote-dashboard/":
		// Node owns the permanent redirect into /remote.
		return true
	}
	if strings.HasPrefix(path, "/ws/") {
		return true
	}
	// /api/remote/* is the browser client's session API. The Go API keeps
	// /api/remote-targets, which this prefix deliberately does not match.
	if strings.HasPrefix(path, "/api/remote/") {
		return true
	}
	// Chat file storage and message search stay on Node: the upload is a
	// multipart write to the Node data directory and the search is a thin
	// proxy over the Go API. The chat page itself is Go's, and the relay
	// (/ws/chat*) is Node's, so these three endpoints are the only part of the
	// page's REST surface Go does not implement.
	if path == "/api/chat/upload" || path == "/api/chat/search" ||
		strings.HasPrefix(path, "/api/chat/files/") {
		return true
	}
	// Commercialization email notifications are a Node setting: the config
	// lives in the Node settings store and the SMTP status comes from the Node
	// mailer. The billing API the page renders is Go's.
	if strings.HasPrefix(path, "/api/panel/commercialization/") {
		return true
	}
	return remotePagePath(path)
}

// proxyToNode forwards a request to the Node console, attaching the signed
// handoff statement so Node can mint a session from the Go one.
func (h *Handler) proxyToNode(w http.ResponseWriter, r *http.Request) {
	viewer, _ := h.viewer(r)
	attachPanelHandoff(r, viewer)
	h.node.ServeHTTP(w, r)
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	nonce := randomNonce()
	setSecurityHeaders(w, r, nonce)

	requestPath := r.URL.Path
	isRead := r.Method == http.MethodGet || r.Method == http.MethodHead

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

	// The console language switcher persists the choice through the same route
	// the Node console exposed; the cookie is read by ResolveLanguage.
	if requestPath == "/api/i18n/set" || strings.HasPrefix(requestPath, "/api/i18n/set/") {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		h.handleSetLanguage(w, r)
		return
	}

	// Supporter catalogue for the Help panel. Served from the embedded copy so
	// the panel works without the Node console.
	if r.Method == http.MethodGet && requestPath == "/api/panel/supporters" {
		h.handleSupporters(w, r)
		return
	}

	// The Go console owns ticket chat live updates when it is not proxying
	// pages to Node. Under PANEL_UI=node the browser connects to Node, so the
	// path keeps flowing through the Node carve-out below.
	if requestPath == "/ws/ticket-chat" && !h.proxyPages && h.events != nil {
		if r.Method != http.MethodGet {
			h.methodNotAllowed(w)
			return
		}
		h.handleTicketChat(w, r)
		return
	}

	// Node-owned carve-out. This runs before the Go API proxy so /api/remote/*
	// reaches Node, and before the page dispatch so /remote and /ws/* do too.
	if nodeOwnedPath(requestPath) {
		if h.node == nil {
			// The browser client and the WebSocket paths have no Go
			// implementation; without PANEL_NODE_URL there is nothing to serve
			// them. Say so instead of returning a confusing 404.
			log.Printf("[console-web] %s needs the Node console; set PANEL_NODE_URL", requestPath)
			http.Error(w, "browser client unavailable: PANEL_NODE_URL is not configured", http.StatusBadGateway)
			return
		}
		// Browser client pages share one per-IP budget, like the Node
		// rdClientPageLimiter mounted on every /remote route.
		if remotePagePath(requestPath) {
			if !isRead {
				h.methodNotAllowed(w)
				return
			}
			if h.rdLimiter != nil && !h.rdLimiter.allow(clientIP(r), time.Now()) {
				writeRateLimited(w)
				return
			}
		}
		h.proxyToNode(w, r)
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

	// PANEL_UI=node: the Node console still serves every remaining page.
	if h.proxyPages && h.node != nil {
		h.proxyToNode(w, r)
		return
	}

	viewer, authenticated := h.viewer(r)

	// Login is the only public page; the shell handles its locale and nonce.
	if requestPath == "/login" {
		if !isRead {
			h.methodNotAllowed(w)
			return
		}
		if authenticated {
			http.Redirect(w, r, "/", http.StatusSeeOther)
			return
		}
		h.handleLogin(w, r, nonce)
		return
	}

	// Public identity pages: a visitor following an email link has no session
	// yet, so these render without a viewer.
	if identityPage, ok := publicIdentityPages[requestPath]; ok {
		if !isRead {
			h.methodNotAllowed(w)
			return
		}
		h.handleIdentityPage(w, r, nonce, identityPage)
		return
	}

	// Standalone public pages (/browser-agent support page, /portal downloads).
	if publicPage, ok := publicPages[requestPath]; ok {
		if !isRead {
			h.methodNotAllowed(w)
			return
		}
		if publicPage.RateLimitPage && h.rdLimiter != nil && !h.rdLimiter.allow(clientIP(r), time.Now()) {
			writeRateLimited(w)
			return
		}
		h.handlePublicPage(w, r, nonce, publicPage)
		return
	}

	// Public downloads portal assets (reached from /portal without a session).
	if strings.HasPrefix(requestPath, "/downloads/") {
		if !isRead {
			h.methodNotAllowed(w)
			return
		}
		if !h.allowFileAccess(r) {
			writeRateLimitedMessage(w, "Too many file requests. Please try again later.")
			return
		}
		h.handlePortalDownload(w, r)
		return
	}

	// Legacy Node routes: redirects and deep links retired to the Go console.
	if h.handleLegacyRoutes(w, r, nonce, viewer, authenticated) {
		return
	}

	// The help-request inbox is a tab of /tickets, matching the Node routes.
	if requestPath == "/help-requests" {
		if !isRead {
			h.methodNotAllowed(w)
			return
		}
		http.Redirect(w, r, helpRequestsRedirect, http.StatusFound)
		return
	}

	// /setup is retired in the Go console: the Deployment Center hub owns the
	// first-start wizard, reached through the ?wizard= deep link.
	if requestPath == "/setup" {
		if !isRead {
			h.methodNotAllowed(w)
			return
		}
		if !authenticated {
			http.Redirect(w, r, "/login", http.StatusSeeOther)
			return
		}
		if !viewer.HasSection("settings") {
			h.renderError(w, r, nonce, http.StatusForbidden)
			return
		}
		http.Redirect(w, r, setupRedirect, http.StatusFound)
		return
	}

	if page, known := consolePageIndex[requestPath]; known {
		if !isRead {
			h.methodNotAllowed(w)
			return
		}
		if !authenticated {
			http.Redirect(w, r, "/login", http.StatusSeeOther)
			return
		}
		if page.Section != "" && !viewer.HasSection(page.Section) {
			h.renderError(w, r, nonce, http.StatusForbidden)
			return
		}
		if page.Permission != "" && !viewer.Has(page.Permission) {
			h.renderError(w, r, nonce, http.StatusForbidden)
			return
		}
		if page.Deferred != "" {
			h.handleMigrationPage(w, r, nonce, viewer, page)
			return
		}
		h.handlePage(w, r, nonce, viewer, page)
		return
	}

	if strings.HasPrefix(requestPath, "/plugins/") {
		h.handlePluginPath(w, r, nonce, viewer, authenticated)
		return
	}

	switch {
	case isRead && (requestPath == "/favicon.svg" || requestPath == "/branding/favicon.svg"):
		h.serveAsset(w, r, "favicon.svg")
	case isRead && requestPath == "/branding/betterdesk-logo":
		// Built-in BetterDesk Next lockup shown when the operator set no logo.
		h.serveAsset(w, r, "img/betterdesk-next.png")
	case isRead && requestPath == "/branding/login-bg":
		// Abstract glowing-circle backdrop painted behind the login modal.
		h.serveAsset(w, r, "img/login-bg.jpg")
	case isRead && requestPath == "/branding/console-logo":
		h.handleConsoleLogo(w, r)
	case isRead && requestPath == "/browser-agent-sw.js":
		h.serveAsset(w, r, "js/browser-agent-sw.js")
	case isRead && (strings.HasPrefix(requestPath, "/css/") || strings.HasPrefix(requestPath, "/fonts/") || strings.HasPrefix(requestPath, "/js/")):
		h.serveAssetOrProxy(w, r, strings.TrimPrefix(requestPath, "/"))
	default:
		h.renderError(w, r, nonce, http.StatusNotFound)
	}
}

func (h *Handler) methodNotAllowed(w http.ResponseWriter) {
	w.Header().Set("Allow", "GET, HEAD")
	http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
}

// viewer resolves the browser session when an identity source is configured.
func (h *Handler) viewer(r *http.Request) (*Viewer, bool) {
	if h.identity == nil {
		return nil, false
	}
	return h.identity(r)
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
	data := h.newPageData(r, nonce)
	data.Title = data.T("auth.login")
	data.BodyClass = "login-page"
	h.applyLoginInjections(data)
	h.renderer.render(w, http.StatusOK, "login", data)
}

// identityPageDef describes one public page in the email-link flows.
type identityPageDef struct {
	Template string
	TitleKey string
	Page     string // body data-identity value, consumed by identity.js
}

var publicIdentityPages = map[string]identityPageDef{
	// Forgot / reset share the login modal: the same template renders the
	// card, and the body data-identity attribute tells the inline script to
	// enter .recovery-mode on load so a deep link or an e-mail reset URL
	// lands directly on the recovery half of the modal.
	"/forgot-password": {Template: "login", TitleKey: "auth.forgot_title", Page: "forgot"},
	"/reset-password":  {Template: "login", TitleKey: "auth.reset_title", Page: "reset"},
	"/accept-invite":   {Template: "accept_invite_page", TitleKey: "auth.invite_accept", Page: "invite"},
}

func (h *Handler) handleIdentityPage(w http.ResponseWriter, r *http.Request, nonce string, page identityPageDef) {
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
	data := h.newPageData(r, nonce)
	data.Title = data.T(page.TitleKey)
	// The login template drives its own layout via .login-page; only the
	// standalone identity pages (currently just /accept-invite) still need
	// the extra identity-page hook.
	if page.Template == "login" {
		data.BodyClass = "login-page"
		h.applyLoginInjections(data)
	} else {
		data.BodyClass = "login-page identity-page"
	}
	data.Message = page.Page
	h.renderer.render(w, http.StatusOK, page.Template, data)
}

// handlePage renders a page that is fully served by the Go console.
func (h *Handler) handlePage(w http.ResponseWriter, r *http.Request, nonce string, viewer *Viewer, page pageDef) {
	data := h.shellData(r, nonce, viewer, page.Page)
	data.Title = data.TOr(page.TitleKey, humanizePage(page.Page))
	data.BodyClass = page.BodyClass
	data.Styles = page.Styles
	data.Scripts = page.Scripts
	if page.Page == "pairing" {
		data.BetterRdpState, data.BetterRdpAPIURL = h.betterRdpPairingInfo(r)
	}
	h.renderer.renderPage(w, http.StatusOK, page.Template, data)
}

func clientFacingRequestHost(r *http.Request) string {
	if r == nil {
		return ""
	}
	raw := r.Header.Get("X-Forwarded-Host")
	if raw == "" {
		raw = r.Host
	}
	first := strings.TrimSpace(strings.Split(raw, ",")[0])
	if first == "" {
		return ""
	}
	if strings.HasPrefix(first, "[") {
		if end := strings.Index(first, "]"); end > 0 {
			return first[1:end]
		}
	}
	if strings.Count(first, ":") == 1 {
		return strings.SplitN(first, ":", 2)[0]
	}
	return first
}

// betterRdpPairingInfo derives the pairing guidance state: disabled when the
// integration is off, misconfigured when enabled without a usable host API
// address, otherwise enabled with the address the host should enter.
func (h *Handler) betterRdpPairingInfo(r *http.Request) (string, string) {
	if !h.betterRdpEnabled {
		return "disabled", ""
	}
	apiURL := h.publicAPIURL
	if apiURL == "" {
		host := clientFacingRequestHost(r)
		if host != "" {
			scheme := "http"
			if isHTTPS(r) {
				scheme = "https"
			}
			port := h.apiPort
			if port <= 0 {
				port = 21114
			}
			if (scheme == "https" && port == 443) || (scheme == "http" && port == 80) {
				apiURL = scheme + "://" + host
			} else {
				if strings.Contains(host, ":") && !strings.HasPrefix(host, "[") {
					host = "[" + host + "]"
				}
				apiURL = fmt.Sprintf("%s://%s:%d", scheme, host, port)
			}
		}
	}
	if apiURL == "" {
		return "misconfigured", ""
	}
	return "enabled", apiURL
}

// handleMigrationPage renders a section that still lives elsewhere. The shell,
// navigation and permissions are Go's; the body names the remaining owner and
// links to it instead of pretending the page is finished.
func (h *Handler) handleMigrationPage(w http.ResponseWriter, r *http.Request, nonce string, viewer *Viewer, page pageDef) {
	data := h.shellData(r, nonce, viewer, page.Page)
	data.Title = data.TOr(page.TitleKey, humanizePage(page.Page))
	data.BodyClass = "migration-page"
	data.Styles = []string{"ui-polish"}
	data.DeferredOwner = page.Deferred
	if page.Deferred == "hostd" {
		data.Message = data.TOr(page.DeferKey, data.TOr("console.hostd_notice",
			"Ta sekcja wymaga uprzywilejowanego demona hosta, który nie jest jeszcze częścią tej wersji."))
	} else {
		data.Message = data.TOr(page.DeferKey, data.TOr("console.migration_notice",
			"Ta sekcja jest jeszcze obsługiwana przez konsolę Node."))
	}
	h.renderer.renderPage(w, http.StatusOK, "migration_page", data)
}

func (h *Handler) shellData(r *http.Request, nonce string, viewer *Viewer, activePage string) *PageData {
	data := h.newPageData(r, nonce)
	data.Viewer = viewer
	data.Nav = BuildNav(viewer)
	if h.pluginReg != nil {
		data.Nav = appendPluginNav(data.Nav, h.pluginReg.NavPages(), viewer)
	}
	data.ActivePage = activePage
	data.ActiveTab = r.URL.Query().Get("tab")
	data.ActiveOrg = r.URL.Query().Get("org")
	data.ActiveDevice = r.URL.Query().Get("device")
	data.NodeURL = h.nodeURL
	h.applyPluginInjections(data, viewer)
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
	data := h.newPageData(r, nonce)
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

// handleSetLanguage persists the console language cookie. Route:
// POST /api/i18n/set/{lang}; the Node console exposed the same endpoint.
func (h *Handler) handleSetLanguage(w http.ResponseWriter, r *http.Request) {
	code := canonicalLocale(strings.TrimPrefix(r.URL.Path, "/api/i18n/set"))
	code = strings.TrimPrefix(code, "/")
	if code == "" || !i18n.Has(code) {
		writeJSONError(w, http.StatusBadRequest, "language not supported")
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name:     "betterdesk_lang",
		Value:    code,
		Path:     "/",
		MaxAge:   365 * 24 * 60 * 60,
		SameSite: http.SameSiteLaxMode,
		Secure:   isHTTPS(r),
	})
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = io.WriteString(w, `{"success":true}`)
}

// handleSupporters serves the supporter catalogue for the Help panel.
// Route: GET /api/panel/supporters
func (h *Handler) handleSupporters(w http.ResponseWriter, r *http.Request) {
	body, err := Supporters()
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "supporters unavailable")
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "public, max-age=300")
	_, _ = w.Write(body)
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

// newPageData builds the template payload and attaches the console branding
// every page shares, login included.
func (h *Handler) newPageData(r *http.Request, nonce string) *PageData {
	data := h.renderer.newPageData(r, nonce, "")
	if h.branding != nil {
		data.Branding = h.branding()
	}
	return data
}

// handleConsoleLogo serves the operator-uploaded console logo. Colours and
// micro-texts ride inside the page HTML; the image is the only branding asset
// large enough to deserve its own cacheable URL, versioned by revision.
func (h *Handler) handleConsoleLogo(w http.ResponseWriter, r *http.Request) {
	if h.branding == nil {
		http.NotFound(w, r)
		return
	}
	branding := h.branding()
	if !branding.HasLogo() {
		http.NotFound(w, r)
		return
	}
	etag := `"` + branding.Revision + `"`
	w.Header().Set("ETag", etag)
	w.Header().Set("Cache-Control", "public, max-age=300")
	if strings.TrimSpace(r.Header.Get("If-None-Match")) == etag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	w.Header().Set("Content-Type", branding.LogoMime)
	w.Header().Set("Content-Length", fmt.Sprintf("%d", len(branding.LogoBytes)))
	_, _ = w.Write(branding.LogoBytes)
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

	seeker, ok := file.(io.ReadSeeker)
	if !ok {
		http.Error(w, "asset is not seekable", http.StatusInternalServerError)
		return
	}

	// Fonts are the one asset class where `?v=` cannot be trusted as immutable.
	// The stylesheet pins the font's own hash, but a stale or mismatched ?v=
	// would otherwise be cached for a year and the console keeps painting raw
	// ligature text after an update (#583). They get a validating ETag instead,
	// so a wrong copy heals on the next load.
	if strings.HasPrefix(clean, "fonts/") {
		serveValidated(w, r, seeker, clean)
		return
	}

	if r.URL.Query().Get("v") != "" {
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	} else {
		w.Header().Set("Cache-Control", "public, max-age=3600")
	}
	http.ServeContent(w, r, clean, info.ModTime(), seeker)
}

// serveValidated serves an embedded asset with a content-derived ETag and a
// revalidating cache policy. The embedded FS reports a zero mod time, so without
// our own ETag http.ServeContent cannot answer If-None-Match and every request
// would re-download the file.
func serveValidated(w http.ResponseWriter, r *http.Request, seeker io.ReadSeeker, name string) {
	data, err := io.ReadAll(seeker)
	if err != nil {
		http.Error(w, "asset read failed", http.StatusInternalServerError)
		return
	}
	sum := sha256.Sum256(data)
	w.Header().Set("ETag", fmt.Sprintf("%q", hex.EncodeToString(sum[:12])))
	w.Header().Set("Cache-Control", "public, max-age=3600, must-revalidate")
	http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(data))
}

// serveAssetOrProxy serves an embedded asset, falling back to the Node console
// for the assets only the browser client uses. After the /remote carve-out the
// viewer's JavaScript and CSS live in one place — web-nodejs/public — and the
// Go console proxies them instead of keeping a second, drifting copy.
func (h *Handler) serveAssetOrProxy(w http.ResponseWriter, r *http.Request, name string) {
	clean := strings.TrimPrefix(path.Clean("/"+name), "/")
	if clean != "" && clean != "." {
		if info, err := fs.Stat(h.assets, clean); err == nil && !info.IsDir() {
			h.serveAsset(w, r, clean)
			return
		}
	}
	if h.node != nil {
		h.node.ServeHTTP(w, r)
		return
	}
	http.NotFound(w, r)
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
