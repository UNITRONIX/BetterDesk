// RustDesk desktop client OIDC endpoints (stock client protocol).
//
//	POST /api/oidc/auth       — start OAuth; returns {code, url}
//	GET  /api/oidc/auth-query — poll until access_token is ready
//	GET  /api/oidc/callback   — alias of /api/auth/oidc/callback (same Redirect URL)
package api

import (
	"encoding/json"
	"fmt"
	"html"
	"log"
	"net/http"
	"strings"

	"github.com/unitronix/betterdesk-server/audit"
	"github.com/unitronix/betterdesk-server/auth"
	"github.com/unitronix/betterdesk-server/db"
)

// handleClientOIDCAuth starts OIDC for the stock RustDesk desktop client.
// POST /api/oidc/auth
func (s *Server) handleClientOIDCAuth(w http.ResponseWriter, r *http.Request) {
	if s.oidcProvider == nil || !s.oidcProvider.IsEnabled() {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "OIDC is not enabled"})
		return
	}

	var body struct {
		Op         string `json:"op"`
		ID         string `json:"id"`
		UUID       string `json:"uuid"`
		DeviceInfo struct {
			Name string `json:"name"`
			OS   string `json:"os"`
			Type string `json:"type"`
		} `json:"deviceInfo"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Invalid JSON"})
		return
	}

	authURL, code, err := s.oidcProvider.BuildClientAuthURL(body.ID, body.UUID, auth.ClientDeviceInfo{
		Name: body.DeviceInfo.Name,
		OS:   body.DeviceInfo.OS,
		Type: body.DeviceInfo.Type,
	})
	if err != nil {
		log.Printf("[OIDC] client auth URL failed: %v", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "Failed to initiate OIDC login"})
		return
	}

	writeJSON(w, http.StatusOK, map[string]string{
		"code": code,
		"url":  authURL,
	})
}

// handleClientOIDCAuthQuery is polled by the RustDesk client after browser SSO.
// GET /api/oidc/auth-query?code=&id=&uuid=
func (s *Server) handleClientOIDCAuthQuery(w http.ResponseWriter, r *http.Request) {
	if s.oidcProvider == nil || !s.oidcProvider.IsEnabled() {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "OIDC is not enabled"})
		return
	}

	code := r.URL.Query().Get("code")
	clientID := r.URL.Query().Get("id")
	clientUUID := r.URL.Query().Get("uuid")
	if code == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "missing code"})
		return
	}

	pending := s.oidcProvider.PeekClientPending(code)
	if pending == nil {
		// Stock client ignores this exact phrase and keeps polling.
		writeJSON(w, http.StatusOK, map[string]string{
			"error":   "No authed oidc is found",
			"message": "Authorization in progress",
		})
		return
	}

	if !pending.Authed {
		writeJSON(w, http.StatusOK, map[string]string{
			"error":   "No authed oidc is found",
			"message": "Authorization in progress",
		})
		return
	}

	// When the pending login bound a device, require matching non-empty id/uuid on
	// every poll (omitting params must not skip binding — token theft via leaked state).
	if pending.ClientID != "" {
		if clientID == "" || pending.ClientID != clientID {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "device id mismatch"})
			return
		}
	}
	if pending.ClientUUID != "" {
		if clientUUID == "" || pending.ClientUUID != clientUUID {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "device uuid mismatch"})
			return
		}
	}

	consumed := s.oidcProvider.ConsumeClientPending(code)
	if consumed == nil {
		writeJSON(w, http.StatusOK, map[string]string{
			"error":   "No authed oidc is found",
			"message": "Authorization in progress",
		})
		return
	}

	user, err := s.db.GetUser(consumed.Username)
	if err != nil || user == nil {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "User not found"})
		return
	}

	clientIP := s.remoteIP(r)
	token, err := s.issueClientSession(user, consumed.ClientID, consumed.ClientUUID, clientIP)
	if err != nil {
		log.Printf("[OIDC] client session issue failed for %q: %v", user.Username, err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "Token generation failed"})
		return
	}

	_ = s.db.UpdateUserLogin(user.ID)
	if s.auditLog != nil {
		s.auditLog.Log(audit.ActionAuthLogin, clientIP, user.Username, map[string]string{
			"method":    "oidc_client",
			"client_id": consumed.ClientID,
		})
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"type":         "access_token",
		"access_token": token,
		"user":         rustdeskUserPayload(user.Username, user.Role),
	})
}

// ensureOIDCUser finds or provisions the local account for a verified OIDC
// login. The account key is the (issuer, subject) pair from the IdP; usernames
// are never used to adopt existing accounts (GHSA-c72v-gcpw-jq86).
// On failure it returns an error code suitable for panel redirects / HTML pages.
func (s *Server) ensureOIDCUser(result *auth.OIDCResult, cfg *auth.OIDCConfig) (*db.User, string) {
	if result == nil || result.Username == "" || result.Subject == "" || result.Issuer == "" {
		log.Printf("[OIDC] refusing login without stable issuer/subject claims")
		return nil, "oidc_error"
	}

	// 1) Identity already bound — the stable subject is the account key.
	user, err := s.db.GetUserByOIDCSubject(result.Issuer, result.Subject)
	if err != nil {
		log.Printf("[OIDC] DB error looking up subject for %s: %v", result.Username, err)
		return nil, "oidc_error"
	}
	if user != nil {
		return s.finishOIDCUser(user, result), ""
	}

	// Username collisions are checked before any write. A local or LDAP account
	// that happens to share the IdP username is never adopted.
	existing, err := s.db.GetUser(result.Username)
	if err != nil {
		log.Printf("[OIDC] DB error looking up user %s: %v", result.Username, err)
		return nil, "oidc_error"
	}
	if existing != nil {
		if existing.AuthProvider != db.AuthProviderOIDC || existing.OIDCSubject != "" {
			log.Printf("[OIDC] refusing to adopt account %q (provider=%s, bound=%v)",
				result.Username, existing.AuthProvider, existing.OIDCSubject != "")
			s.auditOIDCRefusal(result, "username_collision", existing.Username)
			return nil, "oidc_collision"
		}

		// 2) One-time legacy bind: accounts created before subject storage are
		// still provider=oidc with an empty subject. Require a verified e-mail
		// and, when the account has a stored address, an address match.
		if !result.EmailVerified {
			log.Printf("[OIDC] legacy bind for %q refused: e-mail not verified", result.Username)
			s.auditOIDCRefusal(result, "legacy_bind_unverified_email", existing.Username)
			return nil, "oidc_unverified_email"
		}
		if _, _, storedEmail, identErr := s.db.GetUserIdentity(existing.ID); identErr == nil {
			storedEmail = strings.TrimSpace(storedEmail)
			if storedEmail != "" && !strings.EqualFold(storedEmail, strings.TrimSpace(result.Email)) {
				log.Printf("[OIDC] legacy bind for %q refused: stored e-mail does not match IdP", result.Username)
				s.auditOIDCRefusal(result, "legacy_bind_email_mismatch", existing.Username)
				return nil, "oidc_no_account"
			}
		}
		if err := s.db.BindUserOIDC(existing.ID, result.Issuer, result.Subject); err != nil {
			log.Printf("[OIDC] legacy bind for %q failed: %v", result.Username, err)
			s.auditOIDCRefusal(result, "legacy_bind_failed", existing.Username)
			return nil, "oidc_collision"
		}
		existing.OIDCIssuer = result.Issuer
		existing.OIDCSubject = result.Subject
		existing.AuthProvider = db.AuthProviderOIDC
		log.Printf("[OIDC] bound legacy account %q to issuer %s", result.Username, result.Issuer)
		return s.finishOIDCUser(existing, result), ""
	}

	// 3) Provision a new account. New identities need the IdP to vouch for the
	// e-mail address, or no e-mail claim at all (subject-based IdPs).
	if cfg == nil || !cfg.AllowSignup {
		log.Printf("[OIDC] User %s not found and auto-signup disabled", result.Username)
		return nil, "oidc_no_account"
	}
	if result.Email != "" && !result.EmailVerified {
		log.Printf("[OIDC] auto-signup for %q refused: e-mail not verified", result.Username)
		s.auditOIDCRefusal(result, "signup_unverified_email", "")
		return nil, "oidc_unverified_email"
	}

	randomPass, err := auth.GenerateRandomString(32)
	if err != nil {
		log.Printf("[OIDC] Failed to generate random password: %v", err)
		return nil, "oidc_error"
	}
	hash, err := auth.HashPassword(randomPass)
	if err != nil {
		log.Printf("[OIDC] Failed to hash password: %v", err)
		return nil, "oidc_error"
	}

	role := auth.NextAccountRole(result.Role)
	if role == "" {
		role = auth.RoleUser
	}

	newUser := &db.User{
		Username:     result.Username,
		PasswordHash: hash,
		Role:         role,
		AuthProvider: db.AuthProviderOIDC,
		OIDCIssuer:   result.Issuer,
		OIDCSubject:  result.Subject,
	}
	if createErr := s.db.CreateUser(newUser); createErr != nil {
		// Concurrent provisioning may have won the race; resolve by subject.
		if raced, lookupErr := s.db.GetUserByOIDCSubject(result.Issuer, result.Subject); lookupErr == nil && raced != nil {
			return s.finishOIDCUser(raced, result), ""
		}
		log.Printf("[OIDC] Failed to create user %s: %v", result.Username, createErr)
		return nil, "oidc_error"
	}

	user, _ = s.db.GetUserByOIDCSubject(result.Issuer, result.Subject)
	if user == nil {
		return nil, "oidc_error"
	}
	s.fillDirectoryProfile(user.ID, result.GivenName, result.FamilyName, result.DisplayName, result.Email)
	log.Printf("[OIDC] Auto-provisioned user %s with role %s", result.Username, role)
	return user, ""
}

// finishOIDCUser applies the IdP-driven role and profile updates to an
// already-resolved account. Only an explicit group mapping may change the role;
// the default role must not undo an administrator's choice.
func (s *Server) finishOIDCUser(user *db.User, result *auth.OIDCResult) *db.User {
	changed := false
	if result.RoleFromGroup && result.Role != "" && auth.NextAccountRole(result.Role) != user.Role {
		user.Role = auth.NextAccountRole(result.Role)
		changed = true
		log.Printf("[OIDC] Updated role for %s to %s", result.Username, result.Role)
	}
	if user.AuthProvider != db.AuthProviderOIDC {
		user.AuthProvider = db.AuthProviderOIDC
		changed = true
	}
	if changed {
		_ = s.db.UpdateUser(user)
	}
	s.fillDirectoryProfile(user.ID, result.GivenName, result.FamilyName, result.DisplayName, result.Email)
	return user
}

// auditOIDCRefusal records a denied OIDC account-mapping attempt.
func (s *Server) auditOIDCRefusal(result *auth.OIDCResult, reason, localUsername string) {
	if s.auditLog == nil || result == nil {
		return
	}
	s.auditLog.Log(audit.ActionAuthLoginFailed, "oidc", result.Username, map[string]string{
		"method":         "oidc",
		"reason":         reason,
		"issuer":         result.Issuer,
		"local_username": localUsername,
	})
}

func writeClientOIDCResultPage(w http.ResponseWriter, success bool, message string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	title := "Sign-in failed"
	if success {
		title = "Sign-in successful"
	}
	safeMsg := html.EscapeString(message)
	safeTitle := html.EscapeString(title)
	_, _ = fmt.Fprintf(w, `<!DOCTYPE html>
<html><head><meta charset="utf-8"><title>%s</title>
<style>
body{font-family:system-ui,sans-serif;display:flex;align-items:center;justify-content:center;
min-height:100vh;margin:0;background:#0f1419;color:#e7ecf3}
.card{max-width:28rem;padding:2rem;border-radius:12px;background:#1a2332;text-align:center}
h1{font-size:1.25rem;margin:0 0 .75rem}p{margin:0;opacity:.85;line-height:1.5}
</style></head><body><div class="card"><h1>%s</h1><p>%s</p></div></body></html>`,
		safeTitle, safeTitle, safeMsg)
}

func clientOIDCErrorMessage(code string) string {
	switch code {
	case "oidc_denied":
		return "Access was denied by the identity provider."
	case "oidc_invalid":
		return "Invalid OIDC response. Please try again from the RustDesk client."
	case "oidc_failed":
		return "OIDC authentication failed. Check client secret and redirect URL."
	case "oidc_no_account":
		return "Your account was not found and auto-provisioning is disabled."
	case "oidc_collision":
		return "A different account already uses this username. Sign in with that account or ask an administrator to rename it."
	case "oidc_unverified_email":
		return "The identity provider did not confirm your e-mail address, so the account cannot be linked automatically. Contact an administrator."
	default:
		return "An error occurred during SSO login."
	}
}

// finishClientOIDCCallback completes the desktop-client branch after code exchange.
func (s *Server) finishClientOIDCCallback(w http.ResponseWriter, r *http.Request, result *auth.OIDCResult, cfg *auth.OIDCConfig) {
	user, errCode := s.ensureOIDCUser(result, cfg)
	if errCode != "" {
		s.oidcProvider.FailClientPending(result.State)
		writeClientOIDCResultPage(w, false, clientOIDCErrorMessage(errCode))
		return
	}

	if !s.oidcProvider.CompleteClientPending(result.State, user.ID, user.Username, user.Role) {
		log.Printf("[OIDC] client pending missing for state after auth (user=%s)", user.Username)
		writeClientOIDCResultPage(w, false, "Login session expired. Please try again from the RustDesk client.")
		return
	}

	if s.auditLog != nil {
		s.auditLog.Log(audit.ActionAuthLogin, s.remoteIP(r), user.Username, map[string]string{
			"method": "oidc_client_callback",
		})
	}
	_ = s.db.UpdateUserLogin(user.ID)

	writeClientOIDCResultPage(w, true, "You can close this window and return to RustDesk.")
}
