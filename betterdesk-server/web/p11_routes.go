package web

// P11 — small Node-only screens, public pages and legacy deep links.
//
// Public standalone pages (/portal, /browser-agent) render without a console
// session; legacy Node routes redirect to their Go equivalents; the public
// downloads portal serves cached release assets from the shared release cache.

import (
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/unitronix/betterdesk-server/internal/portalreleases"
)

// publicPageDef describes one standalone public page (the Node templates used
// layout: false). It keeps the same template/CSS/JS contract as pageDef while
// deliberately staying outside the authenticated console registry and sidebar.
type publicPageDef struct {
	Template      string
	TitleKey      string
	Page          string
	BodyClass     string
	Styles        []string
	Scripts       []string
	NoIndex       bool
	RateLimitPage bool // shares the rdClientPageLimiter budget, like Node
}

// publicPages is the complete allowlist of standalone public console pages
// (besides /login and publicIdentityPages). Anything not listed here requires
// a session.
var publicPages = map[string]publicPageDef{
	"/browser-agent": {
		Template:      "browser_agent_page",
		TitleKey:      "browser_agent_page.title",
		Page:          "browser-agent",
		BodyClass:     "browser-agent-page",
		Styles:        []string{"material-icons-local", "browser-agent"},
		Scripts:       []string{"browser-agent"},
		NoIndex:       true,
		RateLimitPage: true,
	},
	"/portal": {
		Template:  "downloads_portal_page",
		TitleKey:  "portal.title",
		Page:      "portal",
		BodyClass: "portal-page",
		Styles:    []string{"portal"},
		Scripts:   []string{"portal"},
	},
}

func (h *Handler) handlePublicPage(w http.ResponseWriter, r *http.Request, nonce string, page publicPageDef) {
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
	data.Title = data.TOr(page.TitleKey, humanizePage(page.Page))
	data.BodyClass = page.BodyClass
	data.Styles = page.Styles
	data.Scripts = page.Scripts
	if page.NoIndex {
		w.Header().Set("X-Robots-Tag", "noindex, nofollow, noarchive")
	}
	h.renderer.render(w, http.StatusOK, page.Template, data)
}

// handleLegacyRoutes serves the Node routes that were retired (redirects and
// deep-link aliases). It reports whether the request matched one of them.
func (h *Handler) handleLegacyRoutes(w http.ResponseWriter, r *http.Request, nonce string, viewer *Viewer, authenticated bool) bool {
	requestPath := r.URL.Path
	isRead := r.Method == http.MethodGet || r.Method == http.MethodHead

	switch requestPath {
	case "/logout":
		if !isRead {
			h.methodNotAllowed(w)
			return true
		}
		http.Redirect(w, r, "/login", http.StatusFound)
		return true
	case "/desktop-login":
		if !isRead {
			h.methodNotAllowed(w)
			return true
		}
		http.Redirect(w, r, "/login?desktop=1", http.StatusFound)
		return true
	case "/downloads-portal":
		if !isRead {
			h.methodNotAllowed(w)
			return true
		}
		http.Redirect(w, r, "/portal", http.StatusFound)
		return true
	case "/login/reset", "/login-reset":
		if !isRead {
			h.methodNotAllowed(w)
			return true
		}
		if authenticated {
			http.Redirect(w, r, "/", http.StatusSeeOther)
			return true
		}
		token := r.URL.Query().Get("token")
		target := "/reset-password"
		if r.URL.Query().Get("kind") == "invite" {
			target = "/accept-invite"
		}
		http.Redirect(w, r, target+"?"+url.Values{"token": {token}}.Encode(), http.StatusFound)
		return true
	case "/lab":
		if !isRead {
			h.methodNotAllowed(w)
			return true
		}
		if !authenticated {
			http.Redirect(w, r, "/login", http.StatusSeeOther)
			return true
		}
		http.Redirect(w, r, "/", http.StatusFound)
		return true
	case "/generator":
		if !isRead {
			h.methodNotAllowed(w)
			return true
		}
		if !authenticated {
			http.Redirect(w, r, "/login", http.StatusSeeOther)
			return true
		}
		http.Redirect(w, r, "/client-builds", http.StatusFound)
		return true
	case "/tenants":
		if !isRead {
			h.methodNotAllowed(w)
			return true
		}
		if !authenticated {
			http.Redirect(w, r, "/login", http.StatusSeeOther)
			return true
		}
		if viewer == nil || (viewer.Role != "admin" && viewer.Role != "super_admin") {
			h.renderError(w, r, nonce, http.StatusForbidden)
			return true
		}
		http.Redirect(w, r, "/organizations", http.StatusFound)
		return true
	}

	if rest, ok := strings.CutPrefix(requestPath, "/organizations/"); ok {
		if rest == "" || strings.Contains(rest, "/") {
			return false
		}
		if !isRead {
			h.methodNotAllowed(w)
			return true
		}
		if !authenticated {
			http.Redirect(w, r, "/login", http.StatusSeeOther)
			return true
		}
		if viewer == nil || !viewer.HasSection("organizations") {
			h.renderError(w, r, nonce, http.StatusForbidden)
			return true
		}
		http.Redirect(w, r, "/organizations?org="+url.QueryEscape(rest), http.StatusFound)
		return true
	}

	if rest, ok := strings.CutPrefix(requestPath, "/policies/"); ok {
		if rest == "" || strings.Contains(rest, "/") {
			return false
		}
		if !isRead {
			h.methodNotAllowed(w)
			return true
		}
		if !authenticated {
			http.Redirect(w, r, "/login", http.StatusSeeOther)
			return true
		}
		if viewer == nil || !viewer.HasSection("settings") {
			h.renderError(w, r, nonce, http.StatusForbidden)
			return true
		}
		http.Redirect(w, r, "/policies?org="+url.QueryEscape(rest), http.StatusFound)
		return true
	}

	return false
}

// handlePortalDownload serves the public download endpoints used by /portal:
//
//	GET /downloads/generic-agent/{tag}/{name}
//	GET /downloads/configured-agent/{name}
func (h *Handler) handlePortalDownload(w http.ResponseWriter, r *http.Request) {
	requestPath := r.URL.Path
	const notFoundGeneric = "Agent release asset not found"
	const notFoundConfigured = "Configured agent not found"

	if rest, ok := strings.CutPrefix(requestPath, "/downloads/generic-agent/"); ok {
		parts := strings.Split(rest, "/")
		if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
			http.Error(w, notFoundGeneric, http.StatusNotFound)
			return
		}
		resolved, err := portalreleases.ResolveAsset(parts[0], parts[1])
		if err != nil {
			http.Error(w, notFoundGeneric, http.StatusNotFound)
			return
		}
		serveAttachment(w, r, resolved, filepath.Base(resolved), notFoundGeneric)
		return
	}

	if rest, ok := strings.CutPrefix(requestPath, "/downloads/configured-agent/"); ok {
		if rest == "" || strings.Contains(rest, "/") {
			http.Error(w, notFoundConfigured, http.StatusNotFound)
			return
		}
		dir, usable := portalreleases.ConfiguredWindowsDir()
		if !usable {
			http.Error(w, notFoundConfigured, http.StatusNotFound)
			return
		}
		if _, _, ok := portalreleases.ParseConfiguredWindowsName(rest); !ok {
			http.Error(w, notFoundConfigured, http.StatusNotFound)
			return
		}
		file := filepath.Join(dir, rest)
		info, err := os.Lstat(file)
		if err != nil || !info.Mode().IsRegular() {
			http.Error(w, notFoundConfigured, http.StatusNotFound)
			return
		}
		serveAttachment(w, r, file, rest, notFoundConfigured)
		return
	}

	http.NotFound(w, r)
}

func serveAttachment(w http.ResponseWriter, r *http.Request, file, downloadName, notFound string) {
	f, err := os.Open(file)
	if err != nil {
		http.Error(w, notFound, http.StatusNotFound)
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		http.Error(w, notFound, http.StatusNotFound)
		return
	}
	disposition := mime.FormatMediaType("attachment", map[string]string{"filename": downloadName})
	if disposition == "" {
		disposition = `attachment; filename="` + strings.ReplaceAll(downloadName, `"`, "") + `"`
	}
	w.Header().Set("Content-Disposition", disposition)
	if contentType := mime.TypeByExtension(filepath.Ext(downloadName)); contentType != "" {
		w.Header().Set("Content-Type", contentType)
	}
	http.ServeContent(w, r, downloadName, info.ModTime(), f)
}

// downloadRateKey is separate from remotePagePath so the limiter tests can
// exercise both without coupling the file and viewer budgets.
func (h *Handler) allowFileAccess(r *http.Request) bool {
	if h.fileLimiter == nil {
		return true
	}
	return h.fileLimiter.allow(clientIP(r), time.Now())
}
