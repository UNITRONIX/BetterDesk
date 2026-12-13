package web

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net/http"
	"os"
	"path"
	"strings"
	"time"

	"github.com/unitronix/betterdesk-server/web/i18n"
	"github.com/unitronix/betterdesk-server/web/wsbridge"
)

// Handler serves the SSR console pages and embedded assets. API traffic is
// always delegated to the Go API handler; when node is non-nil (PANEL_UI=node)
// every non-API request is proxied to the Node console instead, giving the
// operator a single URL during the migration.
type Handler struct {
	api           http.Handler
	node          http.Handler
	renderer      *Renderer
	assets        fs.FS
	reg           *i18n.Registry
	identity      IdentityFunc
	branding      BrandingFunc
	remoteView    RemoteViewFunc
	guestPeers    GuestPeersFunc
	guestView     GuestViewFunc
	meshShare     MeshShareViewFunc
	bridge        *wsbridge.Bridge
	nodeURL       string
	rdLimiter     *rdPageLimiter
	secureCookies bool
}

// HandlerOptions carries the console-shell dependencies that live outside the
// renderer: session resolution, console branding, the browser viewer state
// provider, the guest and mesh-share grants, and the address of the Node
// console used by the migration placeholder.
type HandlerOptions struct {
	Identity   IdentityFunc
	NodeURL    string
	Branding   BrandingFunc
	RemoteView RemoteViewFunc
	GuestPeers GuestPeersFunc
	GuestView  GuestViewFunc
	MeshShare  MeshShareViewFunc
	// Bridge carries the browser client's /ws/rendezvous and /ws/relay
	// sessions to the local signal and relay TCP ports.
	Bridge *wsbridge.Bridge
}

// NewHandler builds the console web handler. api, renderer and identity are
// required; node and branding may be nil.
func NewHandler(api http.Handler, node http.Handler, renderer *Renderer, opts HandlerOptions) http.Handler {
	if renderer == nil {
		panic("web: NewHandler requires a renderer")
	}
	return &Handler{
		api:        api,
		node:       node,
		renderer:   renderer,
		assets:     Assets(),
		reg:        renderer.reg,
		identity:   opts.Identity,
		branding:   opts.Branding,
		remoteView: opts.RemoteView,
		guestPeers: opts.GuestPeers,
		guestView:  opts.GuestView,
		meshShare:  opts.MeshShare,
		bridge:     opts.Bridge,
		nodeURL:    strings.TrimRight(strings.TrimSpace(opts.NodeURL), "/"),
		rdLimiter:  newRDClientPageLimiter(),
		// Node names the guest cookie differently for TLS deployments and
		// decides it at boot from HTTPS_ENABLED, not per request.
		secureCookies: strings.EqualFold(strings.TrimSpace(os.Getenv("HTTPS_ENABLED")), "true"),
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

	// Browser client WebSocket paths. The Node console owned them; the Go
	// console bridges them to the local signal and relay TCP listeners.
	if h.bridge != nil && (requestPath == "/ws/rendezvous" || requestPath == "/ws/relay") {
		h.bridge.ServeHTTP(w, r)
		return
	}

	isRead := r.Method == http.MethodGet || r.Method == http.MethodHead
	viewer, authenticated := h.viewer(r)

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

	// Browser client sign-in. Operators already holding a device.connect grant
	// bounce straight to their return URL, mirroring the Node guest-only guard.
	if requestPath == "/remote/login" || requestPath == "/remote/login/" {
		if !isRead {
			h.methodNotAllowed(w)
			return
		}
		h.handleRemoteLogin(w, r, nonce, viewer, authenticated)
		return
	}

	// Browser client dashboard: a standalone full-screen document rather than a
	// page inside the console shell, because the Node dashboard renders its own
	// layout and the address book expects the viewport to be its own.
	if requestPath == "/remote" || requestPath == "/remote/" {
		if !isRead {
			h.methodNotAllowed(w)
			return
		}
		h.handleRemoteDashboard(w, r, nonce, viewer, authenticated)
		return
	}

	// Legacy bookmarks from the bottom navigation used this path.
	if requestPath == "/remote-dashboard" || requestPath == "/remote-dashboard/" {
		if !isRead {
			h.methodNotAllowed(w)
			return
		}
		http.Redirect(w, r, "/remote", http.StatusMovedPermanently)
		return
	}

	// Guest Access Link entry: a public mini dashboard limited to the grant's
	// allowlist, rendered before /remote/{deviceId} can claim the segment.
	if requestPath == "/remote/guest" || requestPath == "/remote/guest/" {
		h.handleRemoteGuest(w, r, nonce)
		return
	}

	// Legacy viewer aliases redirect into the unified entry. Node kept them
	// behind the operator device.connect guard, so they are authenticated
	// before the redirect.
	for _, legacy := range []struct {
		prefix    string
		transport string
	}{
		{prefix: "/remote-cdap/", transport: "cdap"},
		{prefix: "/remote-desktop/", transport: ""},
	} {
		if strings.HasPrefix(requestPath, legacy.prefix) {
			deviceID := strings.TrimSuffix(strings.TrimPrefix(requestPath, legacy.prefix), "/")
			if deviceID == "" || strings.Contains(deviceID, "/") {
				break
			}
			h.handleLegacyRemoteAlias(w, r, nonce, viewer, authenticated, deviceID, legacy.transport)
			return
		}
	}

	// Unified remote desktop viewer: /remote/{deviceId}. The reserved console
	// routes above win; any other single segment is a device id.
	if strings.HasPrefix(requestPath, "/remote/") {
		deviceID := strings.TrimSuffix(strings.TrimPrefix(requestPath, "/remote/"), "/")
		if deviceID != "" && !strings.Contains(deviceID, "/") {
			if !isRead {
				h.methodNotAllowed(w)
				return
			}
			h.handleRemoteViewer(w, r, nonce, viewer, authenticated, deviceID)
			return
		}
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

	// The help-request inbox is a tab of /tickets, matching the Node routes.
	if requestPath == "/help-requests" {
		if !isRead {
			h.methodNotAllowed(w)
			return
		}
		http.Redirect(w, r, helpRequestsRedirect, http.StatusFound)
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
		if page.Deferred != "" {
			h.handleMigrationPage(w, r, nonce, viewer, page)
			return
		}
		h.handlePage(w, r, nonce, viewer, page)
		return
	}

	switch {
	case isRead && (requestPath == "/favicon.svg" || requestPath == "/branding/favicon.svg"):
		h.serveAsset(w, r, "favicon.svg")
	case isRead && requestPath == "/branding/console-logo":
		h.handleConsoleLogo(w, r)
	case isRead && (strings.HasPrefix(requestPath, "/css/") || strings.HasPrefix(requestPath, "/fonts/") || strings.HasPrefix(requestPath, "/js/")):
		h.serveAsset(w, r, strings.TrimPrefix(requestPath, "/"))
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
	h.renderer.render(w, http.StatusOK, "login", data)
}

// identityPageDef describes one public page in the email-link flows.
type identityPageDef struct {
	Template string
	TitleKey string
	Page     string // body data-identity value, consumed by identity.js
}

var publicIdentityPages = map[string]identityPageDef{
	"/forgot-password": {Template: "forgot_password_page", TitleKey: "auth.forgot_title", Page: "forgot"},
	"/reset-password":  {Template: "reset_password_page", TitleKey: "auth.reset_title", Page: "reset"},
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
	data.BodyClass = "login-page identity-page"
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
	h.renderer.renderPage(w, http.StatusOK, page.Template, data)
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
	data.ActivePage = activePage
	data.ActiveTab = r.URL.Query().Get("tab")
	data.ActiveOrg = r.URL.Query().Get("org")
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
