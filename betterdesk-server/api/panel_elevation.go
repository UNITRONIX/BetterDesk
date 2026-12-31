package api

// Short-lived step-up re-authentication for the console session.
//
// Critical Deployment Center actions (TLS, ports, security, account, managed
// instance apply) must not ride on an ambient session cookie alone. The
// operator re-enters the current password or a TOTP code and the session row
// records `elevated_until = now + 5 min`. Non-browser credentials (API key,
// JWT, panel-trust bridge) authenticate each request explicitly and cannot use
// the browser re-auth flow, so the step-up requirement applies to browser
// sessions only.

import (
	"net/http"
	"strings"
	"time"

	"github.com/unitronix/betterdesk-server/audit"
	"github.com/unitronix/betterdesk-server/auth"
	"github.com/unitronix/betterdesk-server/db"
)

// panelReauthWindow is how long a successful step-up keeps the session
// elevated before the operator has to confirm again.
const panelReauthWindow = 5 * time.Minute

// browserSessionStore.elevate persists the step-up deadline for a session.
func (s *browserSessionStore) elevate(id string, until time.Time) error {
	if s.store == nil {
		return errNoPanelSessionStore
	}
	return s.store.SetPanelSessionElevation(id, until)
}

// requestElevated reports whether the current request satisfies the step-up
// requirement for a critical action. Browser sessions need a live
// elevated_until; non-browser credentials are not ambient sessions and pass.
func (s *Server) requestElevated(r *http.Request) bool {
	if _, session, ok := s.browserSessionFromRequest(r); ok {
		return !session.ElevatedUntil.IsZero() && session.ElevatedUntil.After(time.Now())
	}
	return getRoleFromCtx(r) != "" && getUsernameFromCtx(r) != ""
}

func writeReauthRequired(w http.ResponseWriter) {
	writeJSON(w, http.StatusForbidden, map[string]any{
		"error":           "Re-authentication required for this change",
		"code":            "reauth_required",
		"reauth_required": true,
	})
}

// requireElevation is the shared guard for critical endpoints. It is defined
// in P1 and consumed by the Deployment Center wizards and managed-instance
// apply endpoints in later phases.
func (s *Server) requireElevation(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.requestElevated(r) {
			writeReauthRequired(w)
			return
		}
		next(w, r)
	}
}

// handlePanelSessionReauth verifies the current password or a TOTP/recovery
// code for the signed-in console session and sets the short-lived elevation.
// POST /api/panel/session/reauth
func (s *Server) handlePanelSessionReauth(w http.ResponseWriter, r *http.Request) {
	sessionID, _, ok := s.browserSessionFromRequest(r)
	if !ok || sessionID == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{
			"error": "A console browser session is required for re-authentication",
			"code":  "session_required",
		})
		return
	}
	if s.loginLimiter != nil && !s.loginLimiter.Allow(s.remoteIP(r)) {
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "Too many re-authentication attempts"})
		return
	}
	defer r.Body.Close()
	var body struct {
		Password string `json:"password"`
		Code     string `json:"code"`
	}
	if err := decodePanelBody(r, &body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Invalid JSON"})
		return
	}
	password := body.Password
	code := strings.TrimSpace(body.Code)
	if password == "" && code == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Password or authenticator code is required"})
		return
	}

	user, err := s.db.GetUser(getUsernameFromCtx(r))
	if err != nil || user == nil {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "Invalid or missing credentials"})
		return
	}

	method := ""
	provider := user.AuthProvider
	if provider == "" {
		provider = db.AuthProviderLocal
	}
	if password != "" && provider == db.AuthProviderLocal && auth.VerifyPassword(user.PasswordHash, password) {
		method = "password"
	}
	if method == "" && code != "" && user.TOTPEnabled {
		if auth.ValidateTOTP(user.TOTPSecret, code) {
			method = "totp"
		} else if user.TOTPRecoveryCodes != "" {
			newStore, matched, rcErr := auth.ConsumeRecoveryCode(user.TOTPRecoveryCodes, code)
			if rcErr == nil && matched {
				user.TOTPRecoveryCodes = newStore
				if err := s.db.UpdateUser(user); err != nil {
					writeInternalError(w, err, "PersistRecoveryCode")
					return
				}
				method = "recovery_code"
			}
		}
	}
	if method == "" {
		if s.auditLog != nil {
			s.auditLog.Log(audit.ActionPanelSessionReauthFailed, s.remoteIP(r), user.Username,
				map[string]string{"reason": "invalid_credentials"})
		}
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "Invalid password or authenticator code"})
		return
	}

	elevatedUntil := time.Now().Add(panelReauthWindow)
	if err := s.browserSessions.elevate(sessionID, elevatedUntil); err != nil {
		writeInternalError(w, err, "ElevateBrowserSession")
		return
	}
	if s.auditLog != nil {
		s.auditLog.Log(audit.ActionPanelSessionReauth, s.remoteIP(r), user.Username, map[string]string{"method": method})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"success": true,
		"data": map[string]any{
			"elevated":       true,
			"elevated_until": elevatedUntil.UTC().Format(time.RFC3339),
			"ttl_seconds":    int(panelReauthWindow.Seconds()),
		},
	})
}
