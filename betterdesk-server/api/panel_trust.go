// Package api — panel trust bridge.
//
// The console today is a Node.js process that owns the browser session (cookie,
// CSRF, idle timeout) and forwards most work to this server. Moving domains
// into Go stage by stage needs a way for Go to authorize a request that a
// signed-in operator made through the panel, without Go owning a browser
// session of its own.
//
// The bridge is deliberately narrow:
//
//   - the peer signs a short-lived statement with HMAC-SHA256 over
//     method, path, subject, role, org, issued-at, expiry and a nonce;
//   - Go verifies the signature, the time window and replays;
//   - the claimed role is never trusted above the session's real role, and the
//     existing permission middleware still runs afterwards;
//   - the header never reaches the browser: it is added on the loopback hop.
//
// The statement format and its crypto live in package panelauth, shared with
// the Go console's own handoff to Node (web/panel_handoff.go). One
// implementation, two directions.
//
// The secret lives in the installer-managed .env (appended, never overwritten
// by updates). With no secret configured the bridge is off and behaviour is
// exactly what it was before.
package api

import (
	"log"
	"net"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/unitronix/betterdesk-server/auth"
	"github.com/unitronix/betterdesk-server/panelauth"
)

const (
	// PanelTrustHeader carries the signed panel identity.
	PanelTrustHeader = panelauth.Header
	// PanelTrustSecretEnv names the shared secret in the environment.
	PanelTrustSecretEnv = panelauth.SecretEnv
)

// SetPanelTrustSecret enables the bridge. An empty secret leaves it disabled.
func (s *Server) SetPanelTrustSecret(secret string) {
	trimmed := strings.TrimSpace(secret)
	if trimmed == "" {
		s.panelTrustSecret = nil
		return
	}
	s.panelTrustSecret = []byte(trimmed)
}

// panelTrustEnabled reports whether the bridge can verify statements.
func (s *Server) panelTrustEnabled() bool {
	return len(s.panelTrustSecret) > 0
}

// panelTrustPeerAllowed limits the bridge to the hop from the console process.
// The console always talks to Go over loopback (both on the same host, or
// through the container network where the panel container's address is in the
// operator's allowlist). Anything else must be listed in
// PANEL_TRUST_ALLOWED_HOSTS — a statement from an arbitrary client is refused
// before the signature is even checked.
func (s *Server) panelTrustPeerAllowed(r *http.Request) bool {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	ip := net.ParseIP(strings.TrimSpace(host))
	if ip == nil {
		return false
	}
	if ip.IsLoopback() {
		return true
	}
	allowed := strings.TrimSpace(os.Getenv(panelauth.AllowedHostsEnv))
	if allowed == "" {
		return false
	}
	for _, entry := range strings.Split(allowed, ",") {
		candidate := strings.TrimSpace(entry)
		if candidate == "" {
			continue
		}
		if parsed := net.ParseIP(candidate); parsed != nil && parsed.Equal(ip) {
			return true
		}
		if _, network, err := net.ParseCIDR(candidate); err == nil && network.Contains(ip) {
			return true
		}
	}
	return false
}

// resolvePanelRole returns the role a panel statement may act with.
//
// The claim is a hint, not authority: when the account still exists, its role
// in the database wins, so a demoted or deleted user cannot keep the role their
// session was created with. When the account does not exist, the claim is used
// only for a known role — never a device or pro role, which exist for other
// transports.
func (s *Server) resolvePanelRole(claim panelauth.Claim) string {
	if s.db != nil {
		if user, err := s.db.GetUser(claim.Subject); err == nil && user != nil {
			if user.Role != "" && user.Role != claim.Role {
				log.Printf("[panel-trust] role for %s updated %q -> %q", claim.Subject, claim.Role, user.Role)
			}
			if !auth.ValidRole(user.Role) {
				return ""
			}
			return user.Role
		}
	}
	if !auth.ValidRole(claim.Role) || auth.IsDeviceRole(claim.Role) || auth.IsProRole(claim.Role) {
		return ""
	}
	return claim.Role
}

// verifyPanelTrust reads and verifies the panel statement for this request.
func (s *Server) verifyPanelTrust(r *http.Request) (panelauth.Claim, error) {
	var claim panelauth.Claim
	if !s.panelTrustEnabled() {
		return claim, panelauth.ErrNoSecret
	}
	claim, err := panelauth.Parse(
		r.Header.Get(PanelTrustHeader),
		s.panelTrustSecret,
		r.Method,
		r.URL.EscapedPath(),
		time.Now(),
	)
	if err != nil {
		return claim, err
	}
	if s.panelNonces == nil {
		s.panelNonces = panelauth.NewNonceCache()
	}
	if !s.panelNonces.Use(claim.Nonce, time.Now()) {
		return claim, panelauth.ErrReplay
	}
	return claim, nil
}
