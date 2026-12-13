package web

import (
	"net/http"
	"net/url"
	"strings"
)

// normalizeRemoteReturnURL mirrors the Node console's RdClient rule: only
// same-origin /remote pages are acceptable redirect targets. Everything else,
// including /remote/login itself, collapses to the dashboard default.
func normalizeRemoteReturnURL(raw string) string {
	if raw == "" {
		return ""
	}
	if strings.ContainsAny(raw, "\r\n\x00\\") {
		return ""
	}
	lower := strings.ToLower(raw)
	for _, encoded := range []string{"%00", "%0a", "%0d", "%5c"} {
		if strings.Contains(lower, encoded) {
			return ""
		}
	}
	if !strings.HasPrefix(raw, "/") || strings.HasPrefix(raw, "//") {
		return ""
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.IsAbs() || parsed.Host != "" || parsed.Scheme != "" {
		return ""
	}
	path := parsed.Path
	if path != "/remote" && !strings.HasPrefix(path, "/remote/") {
		return ""
	}
	if path == "/remote/login" || strings.HasPrefix(path, "/remote/login/") {
		return ""
	}
	return raw
}

// handleRemoteLogin renders the browser client sign-in. The page posts to the
// Go panel session endpoints, so no Node session is involved; the return URL is
// normalized before it reaches the page or a redirect header.
func (h *Handler) handleRemoteLogin(w http.ResponseWriter, r *http.Request, nonce string, viewer *Viewer, authenticated bool) {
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

	returnURL := normalizeRemoteReturnURL(r.URL.Query().Get("return"))
	if returnURL == "" {
		returnURL = "/remote"
	}

	if authenticated && viewer != nil && !strings.EqualFold(viewer.Role, "pro") && viewer.Has("device.connect") {
		http.Redirect(w, r, returnURL, http.StatusFound)
		return
	}

	data := h.newPageData(r, nonce)
	data.ReturnURL = returnURL
	expired := r.URL.Query().Get("expired")
	data.SessionExpired = expired == "1" || strings.EqualFold(expired, "true")
	h.renderer.render(w, http.StatusOK, "bdclient_login", data)
}

// handleRemoteDashboard renders the standalone browser client address book.
// It mirrors requireRdClientAuth: visitors without a session and "pro" accounts
// (which only use the desktop client API) go to the client login, and operators
// without device.connect get the console's 403 page.
func (h *Handler) handleRemoteDashboard(w http.ResponseWriter, r *http.Request, nonce string, viewer *Viewer, authenticated bool) {
	if !authenticated || viewer == nil || strings.EqualFold(viewer.Role, "pro") {
		if viewer != nil && strings.EqualFold(viewer.Role, "pro") {
			clearConsoleSession(w, r)
		}
		http.Redirect(w, r, "/remote/login?return=%2Fremote", http.StatusFound)
		return
	}
	if !viewer.Has("device.connect") {
		h.renderError(w, r, nonce, http.StatusForbidden)
		return
	}

	data := h.newPageData(r, nonce)
	data.Title = data.TOr("remote_dashboard.title", "Remote Desktop")
	data.BodyClass = "rd-desk-body"
	data.Viewer = viewer
	data.Translations = h.reg.MergedTranslations(data.Lang)
	data.User = map[string]any{
		"username": viewer.Username,
		"role":     viewer.Role,
	}
	h.renderer.render(w, http.StatusOK, "bdclient_dashboard", data)
}

// clearConsoleSession drops the Go panel session cookies, mirroring the Node
// middleware destroying a session that belongs to a desktop-client account.
func clearConsoleSession(w http.ResponseWriter, r *http.Request) {
	secure := isHTTPS(r)
	http.SetCookie(w, &http.Cookie{
		Name:     "bd_console_session",
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   secure,
	})
	http.SetCookie(w, &http.Cookie{
		Name:     "bd_console_csrf",
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		SameSite: http.SameSiteLaxMode,
		Secure:   secure,
	})
}
