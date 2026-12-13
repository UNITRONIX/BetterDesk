package api

// Browser client WebSocket upgrade authentication for the Go-hosted console.
//
// The console offloads /ws/rendezvous and /ws/relay to web/wsbridge. That
// package knows nothing about sessions, RBAC or guest grants, so the API
// package decides who owns an upgrade here, mirroring the Node proxy:
// an operator console session needs device.connect (and device scope when the
// browser names a peer), otherwise a Guest Access Link must validate against
// the requested peer. Everything else is refused before the upgrade.

import (
	"net/http"
	"regexp"
	"strings"

	"github.com/unitronix/betterdesk-server/auth"
	"github.com/unitronix/betterdesk-server/web/wsbridge"
)

// panelWSPeerIDPattern matches the Node /remote/:deviceId guard.
var panelWSPeerIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{3,64}$`)

// Guest Access Link cookie names, matching middleware/guestAccess.js: TLS
// deployments use betterdesk.guest, plain HTTP uses bd.guest.
const (
	guestCookiePlain = "bd.guest"
	guestCookieTLS   = "betterdesk.guest"
	guestSessionMax  = 128
)

// PanelRemoteWSPrincipal resolves the owner of a browser WebSocket upgrade.
// The returned status is zero on success; otherwise it is the HTTP status the
// bridge answers with (400 malformed peer id, 401 anonymous, 403 missing
// permission or invalid grant, 404 out-of-scope device).
func (s *Server) PanelRemoteWSPrincipal(r *http.Request, peerID string) (*wsbridge.Principal, int) {
	if s == nil || s.db == nil || r == nil {
		return nil, http.StatusServiceUnavailable
	}
	if _, session, ok := s.browserSessionFromRequest(r); ok && session != nil {
		user, err := s.db.GetUser(session.Username)
		if err != nil || user == nil || auth.IsDeviceRole(user.Role) || auth.IsProRole(user.Role) {
			return nil, http.StatusForbidden
		}
		viewer, ok := s.PanelViewer(r)
		if !ok || !viewer.Has("device.connect") {
			return nil, http.StatusForbidden
		}
		if peerID != "" {
			if !panelWSPeerIDPattern.MatchString(peerID) {
				return nil, http.StatusBadRequest
			}
			if !s.remotePeerInScope(r, user, session.Username, peerID) {
				return nil, http.StatusNotFound
			}
		}
		return &wsbridge.Principal{Username: session.Username}, 0
	}

	token := strings.TrimSpace(r.URL.Query().Get("guest"))
	if token == "" {
		token = strings.TrimSpace(r.URL.Query().Get("t"))
	}
	if token == "" {
		token = guestCookieToken(r)
	}
	if token == "" {
		return nil, http.StatusUnauthorized
	}
	sessionID := strings.TrimSpace(r.URL.Query().Get("guest_session"))
	if peerID == "" || !panelWSPeerIDPattern.MatchString(peerID) ||
		sessionID == "" || len(sessionID) > guestSessionMax {
		return nil, http.StatusForbidden
	}
	grant, err := s.guestAccessStore().Validate(token, peerID)
	if err != nil || grant == nil {
		return nil, http.StatusForbidden
	}
	return &wsbridge.Principal{
		Guest:     true,
		GrantID:   grant.ID,
		Token:     token,
		ExpiresAt: grant.ExpiresAt,
		SessionID: sessionID,
	}, 0
}

func guestCookieToken(r *http.Request) string {
	for _, name := range []string{guestCookiePlain, guestCookieTLS} {
		if cookie, err := r.Cookie(name); err == nil {
			if token := strings.TrimSpace(cookie.Value); token != "" {
				return token
			}
		}
	}
	return ""
}

// RemoteIP is the trusted client address for browser WebSocket limits and
// guest audit rows. It honors X-Forwarded-For/X-Real-IP only when proxy trust
// is configured, exactly like the rest of the API.
func (s *Server) RemoteIP(r *http.Request) string {
	if s == nil || r == nil {
		return ""
	}
	return s.remoteIP(r)
}
