package web

import (
	"net/http"
	"net/url"
	"regexp"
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

// RemoteView is the server-resolved state for one browser viewer document. The
// API package builds it because device lookup, device-scope ACLs and the live
// CDAP/mesh gateways all live there; the console only renders it.
type RemoteView struct {
	DeviceID     string
	DeviceName   string
	ServerPubKey string
	Capabilities map[string]any
	Connection   map[string]any
}

// RemoteViewFunc resolves the viewer state for a device. ok is false when the
// device does not exist or lies outside the session's device scope.
type RemoteViewFunc func(*http.Request, string) (*RemoteView, bool)

// remoteDeviceIDPattern matches Node's /remote/:deviceId guard exactly.
var remoteDeviceIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{3,64}$`)

// handleRemoteViewer renders the unified remote desktop viewer. Auth mirrors
// requireRemoteAccess: unknown devices and out-of-scope devices get the 404
// page, remote targets need remote_target.connect, everything else needs
// device.connect.
func (h *Handler) handleRemoteViewer(w http.ResponseWriter, r *http.Request, nonce string, viewer *Viewer, authenticated bool, deviceID string) {
	if !authenticated || viewer == nil || strings.EqualFold(viewer.Role, "pro") {
		if viewer != nil && strings.EqualFold(viewer.Role, "pro") {
			clearConsoleSession(w, r)
		}
		target := normalizeRemoteReturnURL(r.URL.RequestURI())
		if target == "" {
			target = "/remote"
		}
		http.Redirect(w, r, "/remote/login?return="+url.QueryEscape(target), http.StatusFound)
		return
	}

	if !remoteDeviceIDPattern.MatchString(deviceID) {
		http.Redirect(w, r, "/devices", http.StatusFound)
		return
	}

	permission := "device.connect"
	if strings.HasPrefix(deviceID, "rt_") {
		permission = "remote_target.connect"
	}
	if !viewer.Has(permission) {
		h.renderError(w, r, nonce, http.StatusForbidden)
		return
	}

	if h.remoteView == nil {
		h.renderError(w, r, nonce, http.StatusNotFound)
		return
	}
	view, ok := h.remoteView(r, deviceID)
	if !ok || view == nil {
		data := h.newPageData(r, nonce)
		data.Status = http.StatusNotFound
		data.Title = data.T("errors.not_found_title")
		data.Message = data.TOr("errors.device_not_found", "Device not found")
		h.renderer.render(w, http.StatusNotFound, "error", data)
		return
	}

	data := h.newPageData(r, nonce)
	data.Title = data.TOr("remote.title", "Remote Desktop") + " - " + view.DeviceID
	data.BodyClass = "viewer-body"
	data.Viewer = viewer
	data.DeviceID = view.DeviceID
	data.DeviceName = view.DeviceName
	data.ServerPubKey = view.ServerPubKey
	data.Capabilities = view.Capabilities
	data.Connection = view.Connection
	data.Translations = h.reg.MergedTranslations(data.Lang)
	data.User = map[string]any{
		"username":     viewer.Username,
		"role":         viewer.Role,
		"display_name": viewer.Username,
	}
	h.renderer.render(w, http.StatusOK, "viewer_layout", data)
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
