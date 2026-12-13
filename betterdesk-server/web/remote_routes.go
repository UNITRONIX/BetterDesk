package web

import (
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/unitronix/betterdesk-server/web/wsbridge"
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
	// The Node dashboard drops a stale guest cookie on every render; the guest
	// pages are the only entry point that re-establishes it.
	clearGuestCookie(w, h.secureCookies)
	h.renderer.render(w, http.StatusOK, "bdclient_dashboard", data)
}

// Guest Access Link cookie names, matching Node's middleware/guestAccess.js:
// TLS deployments use betterdesk.guest, plain HTTP uses bd.guest. Reads accept
// both so a scheme change never strands an active link.
const (
	guestCookieHTTP   = "bd.guest"
	guestCookieHTTPS  = "betterdesk.guest"
	guestCookieMaxAge = 24 * time.Hour
)

func guestCookieName(secure bool) string {
	if secure {
		return guestCookieHTTPS
	}
	return guestCookieHTTP
}

// guestTokenFromQuery is the explicit ?guest= / ?t= token. It is a conscious
// navigation, so an invalid value gets a hard refusal on the viewer.
func guestTokenFromQuery(r *http.Request) string {
	query := r.URL.Query()
	if token := strings.TrimSpace(query.Get("guest")); token != "" {
		return token
	}
	return strings.TrimSpace(query.Get("t"))
}

func guestTokenFromCookies(r *http.Request) string {
	for _, name := range []string{guestCookieHTTP, guestCookieHTTPS} {
		if cookie, err := r.Cookie(name); err == nil {
			if token := strings.TrimSpace(cookie.Value); token != "" {
				return token
			}
		}
	}
	return ""
}

// guestTokenFromRequest resolves the active token the way Node did (query
// wins) and reports whether it came from the query string.
func guestTokenFromRequest(r *http.Request) (string, bool) {
	if token := guestTokenFromQuery(r); token != "" {
		return token, true
	}
	return guestTokenFromCookies(r), false
}

func setGuestCookie(w http.ResponseWriter, secure bool, token string, expiresAt time.Time) {
	maxAge := guestCookieMaxAge
	if !expiresAt.IsZero() {
		if remaining := time.Until(expiresAt); remaining > 0 && remaining < maxAge {
			maxAge = remaining
		}
	}
	http.SetCookie(w, &http.Cookie{
		Name:     guestCookieName(secure),
		Value:    token,
		Path:     "/",
		MaxAge:   int(maxAge / time.Second),
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   secure,
	})
}

func clearGuestCookie(w http.ResponseWriter, secure bool) {
	http.SetCookie(w, &http.Cookie{
		Name:     guestCookieName(secure),
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   secure,
	})
}

// renderRemoteError renders the console error page with the guest-access copy
// the Node panel used for the same failures.
func (h *Handler) renderRemoteError(w http.ResponseWriter, r *http.Request, nonce string, status int, titleKey, messageKey, fallbackTitle, fallbackMessage string) {
	data := h.newPageData(r, nonce)
	data.Status = status
	data.Title = data.TOr(titleKey, fallbackTitle)
	data.Message = data.TOr(messageKey, fallbackMessage)
	h.renderer.render(w, status, "error", data)
}

// handleRemoteGuest renders the Guest Access Link dashboard: a public,
// allowlist-only device list with no console chrome. The grant is validated in
// the API package; the console only renders the payload.
func (h *Handler) handleRemoteGuest(w http.ResponseWriter, r *http.Request, nonce string) {
	token, _ := guestTokenFromRequest(r)
	if token == "" {
		h.renderRemoteError(w, r, nonce, http.StatusBadRequest,
			"guest_access.invalid_title", "guest_access.missing_token",
			"Invalid guest link", "This guest link is missing a token.")
		return
	}
	if h.guestPeers == nil {
		h.renderError(w, r, nonce, http.StatusNotFound)
		return
	}
	meta, ok := h.guestPeers(token)
	if !ok || meta == nil {
		h.renderRemoteError(w, r, nonce, http.StatusForbidden,
			"guest_access.invalid_title", "guest_access.expired",
			"Invalid guest link", "This guest link is invalid or expired.")
		return
	}
	expiresAt := time.Time{}
	if raw, isString := meta["expires_at"].(string); isString {
		if parsed, err := time.Parse(time.RFC3339, raw); err == nil {
			expiresAt = parsed
		}
	}
	setGuestCookie(w, h.secureCookies, token, expiresAt)

	data := h.newPageData(r, nonce)
	data.Title = data.TOr("guest_access.title", "Guest Remote")
	data.BodyClass = "rd-desk-body"
	data.GuestAccess = meta
	data.GuestToken = token
	data.Translations = h.reg.MergedTranslations(data.Lang)
	h.renderer.render(w, http.StatusOK, "bdclient_guest", data)
}

// handleLegacyRemoteAlias keeps /remote-cdap/{id} and /remote-desktop/{id}
// working as redirects into the unified viewer. Node kept both behind the
// operator device.connect guard, so the session is checked before the redirect.
func (h *Handler) handleLegacyRemoteAlias(w http.ResponseWriter, r *http.Request, nonce string, viewer *Viewer, authenticated bool, deviceID, transport string) {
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
	if !viewer.Has("device.connect") {
		h.renderError(w, r, nonce, http.StatusForbidden)
		return
	}
	if !remoteDeviceIDPattern.MatchString(deviceID) {
		http.Redirect(w, r, "/devices", http.StatusFound)
		return
	}
	target := "/remote/" + url.PathEscape(deviceID)
	if transport != "" {
		target += "?transport=" + url.QueryEscape(transport)
	}
	http.Redirect(w, r, target, http.StatusFound)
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
	// GuestToken and GuestExpiresAt are set only for Guest Access Link views;
	// rendering one refreshes the guest cookie, like the Node route did.
	GuestToken     string
	GuestExpiresAt time.Time
}

// RemoteViewFunc resolves the viewer state for a device. ok is false when the
// device does not exist or lies outside the session's device scope.
type RemoteViewFunc func(*http.Request, string) (*RemoteView, bool)

// GuestPeersFunc validates a Guest Access Link token and returns the device
// list the guest dashboard renders.
type GuestPeersFunc func(token string) (map[string]any, bool)

// GuestViewFunc resolves the viewer state a Guest Access Link grants for one
// device. The grant's allowlist replaces the operator device scope.
type GuestViewFunc func(*http.Request, string, string) (*RemoteView, bool)

// MeshShareViewFunc resolves the viewer state for a legacy single-device mesh
// share token.
type MeshShareViewFunc func(*http.Request, string, string) (*RemoteView, bool)

// RemoteProviders bundles the browser client seams the API package supplies so
// the console start-up call sites stay one argument, not four.
type RemoteProviders struct {
	Viewer     RemoteViewFunc
	GuestPeers GuestPeersFunc
	GuestView  GuestViewFunc
	MeshShare  MeshShareViewFunc
	// Bridge serves /ws/rendezvous and /ws/relay for the browser client.
	Bridge *wsbridge.Bridge
}

// remoteDeviceIDPattern matches Node's /remote/:deviceId guard exactly.
var remoteDeviceIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{3,64}$`)

// handleRemoteViewer renders the unified remote desktop viewer. Auth mirrors
// requireRemoteAccess: guests and legacy mesh shares may render without a
// session, everything else needs device.connect (or remote_target.connect for
// rt_ targets); unknown and out-of-scope devices get the 404 page.
func (h *Handler) handleRemoteViewer(w http.ResponseWriter, r *http.Request, nonce string, viewer *Viewer, authenticated bool, deviceID string) {
	isRemoteTarget := strings.HasPrefix(deviceID, "rt_")
	permission := "device.connect"
	if isRemoteTarget {
		permission = "remote_target.connect"
	}

	signedIn := authenticated && viewer != nil
	if signedIn && strings.EqualFold(viewer.Role, "pro") {
		clearConsoleSession(w, r)
		h.redirectToRemoteLogin(w, r)
		return
	}

	if signedIn && viewer.Has(permission) {
		if !remoteDeviceIDPattern.MatchString(deviceID) {
			http.Redirect(w, r, "/devices", http.StatusFound)
			return
		}
		if h.remoteView == nil {
			h.renderError(w, r, nonce, http.StatusNotFound)
			return
		}
		view, ok := h.remoteView(r, deviceID)
		if !ok || view == nil {
			h.renderRemoteDeviceNotFound(w, r, nonce)
			return
		}
		h.renderRemoteView(w, r, nonce, viewer, view, guestTokenFromQuery(r))
		return
	}

	// No session permission: requireRemoteAccess first tries the guest grant,
	// then the legacy mesh share, before the final requireRdClientAuth refusal.
	if !isRemoteTarget {
		token, fromQuery := guestTokenFromRequest(r)
		if token != "" {
			if h.guestView != nil {
				if view, ok := h.guestView(r, deviceID, token); ok && view != nil {
					h.renderRemoteView(w, r, nonce, nil, view, token)
					return
				}
			}
			// A token the visitor typed and navigated with gets a hard refusal;
			// a stale cookie falls through to the panel auth decision below.
			if fromQuery {
				h.renderRemoteError(w, r, nonce, http.StatusForbidden,
					"guest_access.invalid_title", "guest_access.device_denied",
					"Invalid guest link", "This guest link is invalid, expired, or does not allow this device.")
				return
			}
		}
		if share := strings.TrimSpace(r.URL.Query().Get("mesh_share")); share != "" && h.meshShare != nil {
			if view, ok := h.meshShare(r, deviceID, share); ok && view != nil {
				h.renderRemoteView(w, r, nonce, nil, view, guestTokenFromQuery(r))
				return
			}
		}
	}

	if signedIn {
		h.renderError(w, r, nonce, http.StatusForbidden)
		return
	}
	h.redirectToRemoteLogin(w, r)
}

// renderRemoteView renders the standalone viewer document and refreshes the
// guest cookie when the view came from a Guest Access Link. viewer is nil for
// guest and mesh-share renders, which is what the page scripts expect.
func (h *Handler) renderRemoteView(w http.ResponseWriter, r *http.Request, nonce string, viewer *Viewer, view *RemoteView, guestToken string) {
	if view.GuestToken != "" {
		setGuestCookie(w, h.secureCookies, view.GuestToken, view.GuestExpiresAt)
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
	data.GuestToken = guestToken
	data.Translations = h.reg.MergedTranslations(data.Lang)
	if viewer != nil {
		data.User = map[string]any{
			"username":     viewer.Username,
			"role":         viewer.Role,
			"display_name": viewer.Username,
		}
	}
	h.renderer.render(w, http.StatusOK, "viewer_layout", data)
}

// renderRemoteDeviceNotFound is the 404 the Node route rendered when the device
// was unknown or outside the operator's scope.
func (h *Handler) renderRemoteDeviceNotFound(w http.ResponseWriter, r *http.Request, nonce string) {
	data := h.newPageData(r, nonce)
	data.Status = http.StatusNotFound
	data.Title = data.T("errors.not_found_title")
	data.Message = data.TOr("errors.device_not_found", "Device not found")
	h.renderer.render(w, http.StatusNotFound, "error", data)
}

// redirectToRemoteLogin mirrors requireRdClientAuth for an anonymous visitor:
// the original request comes back as the return parameter.
func (h *Handler) redirectToRemoteLogin(w http.ResponseWriter, r *http.Request) {
	target := normalizeRemoteReturnURL(r.URL.RequestURI())
	if target == "" {
		target = "/remote"
	}
	http.Redirect(w, r, "/remote/login?return="+url.QueryEscape(target), http.StatusFound)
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
