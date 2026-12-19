package api

// Console identity: password reset, account invitations, and per-account
// security (password change, TOTP with recovery codes).
//
// Tokens are single-use and stored hashed (db.AuthTokenStore). Links are only
// delivered by email through the operator's SMTP relay, so the presence of a
// mailbox is never revealed by the forgot-password endpoint.

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/mail"
	"strings"
	"time"

	"github.com/unitronix/betterdesk-server/audit"
	"github.com/unitronix/betterdesk-server/auth"
	"github.com/unitronix/betterdesk-server/db"
	mailer "github.com/unitronix/betterdesk-server/internal/mail"
	"github.com/unitronix/betterdesk-server/routereg"
)

const (
	panelResetTokenTTL  = time.Hour
	panelInviteTokenTTL = 72 * time.Hour
	panelPasswordMinLen = 8
	panelPasswordMaxLen = 200
)

func (s *Server) registerPanelIdentityRoutes(rs *routereg.Set) {
	// Public: the visitor has no session yet (forgot/reset/invite acceptance).
	rs.Add(routereg.ClassPublic, routereg.AudOperator, "POST /api/panel/auth/forgot", "limit:loginLimiter", s.rateLimitPublic(s.loginLimiter, s.handlePanelAuthForgot))
	rs.Add(routereg.ClassPublic, routereg.AudOperator, "POST /api/panel/auth/reset", "limit:loginLimiter", s.rateLimitPublic(s.loginLimiter, s.handlePanelAuthReset))
	rs.Add(routereg.ClassPublic, routereg.AudOperator, "GET /api/panel/auth/invite-preview", "none", s.handlePanelInvitePreview)
	rs.Add(routereg.ClassPublic, routereg.AudOperator, "POST /api/panel/auth/accept-invite", "limit:loginLimiter", s.rateLimitPublic(s.loginLimiter, s.handlePanelInviteAccept))

	// Admin: send an invitation.
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "POST /api/panel/users/invite", "perm:user.create", s.requirePermission(auth.PermUserCreate, s.handlePanelUserInvite))

	// Signed-in self-service.
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/panel/account", "none", s.handlePanelAccountGet)
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "POST /api/panel/account/password", "none", s.handlePanelAccountPassword)
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "POST /api/panel/account/totp/setup", "none", s.handlePanelAccountTOTPSetup)
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "POST /api/panel/account/totp/enable", "none", s.handlePanelAccountTOTPEnable)
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "POST /api/panel/account/totp/disable", "none", s.handlePanelAccountTOTPDisable)
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "POST /api/panel/account/recovery-codes", "none", s.handlePanelAccountRecoveryCodes)
}

func (s *Server) authTokenStore() (db.AuthTokenStore, bool) {
	store, ok := s.db.(db.AuthTokenStore)
	return store, ok
}

func hashPanelToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// consoleBaseURL is the externally visible origin of the console, used to
// build the links in identity emails.
func (s *Server) consoleBaseURL(r *http.Request) string {
	if base := resolvePanelBaseURL(s.loadOIDCConfigFromDB()); base != "" {
		return base
	}
	scheme := "http"
	if requestIsHTTPS(r) {
		scheme = "https"
	}
	host := strings.TrimSpace(r.Host)
	if host == "" {
		return ""
	}
	return scheme + "://" + host
}

func (s *Server) emailForUser(user *db.User) string {
	if user == nil {
		return ""
	}
	_, _, email, err := s.db.GetUserIdentity(user.ID)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(email)
}

// findUserByIdentifier resolves a sign-in name or mailbox to an account.
func (s *Server) findUserByIdentifier(identifier string) *db.User {
	identifier = strings.TrimSpace(identifier)
	if identifier == "" {
		return nil
	}
	if user, err := s.db.GetUser(identifier); err == nil && user != nil {
		return user
	}
	if !strings.Contains(identifier, "@") {
		return nil
	}
	users, err := s.db.ListUsers()
	if err != nil {
		return nil
	}
	for _, candidate := range users {
		if candidate == nil {
			continue
		}
		if strings.EqualFold(s.emailForUser(candidate), identifier) {
			return candidate
		}
	}
	return nil
}

func (s *Server) sendPanelMail(to, subject, body string) error {
	cfg, configured, err := s.loadMailConfig()
	if err != nil {
		return err
	}
	if !configured || !cfg.Enabled {
		return errMailNotConfigured
	}
	return mailer.Send(cfg, mailer.Message{To: []string{to}, Subject: subject, Body: body})
}

var errMailNotConfigured = &panelAPIError{status: http.StatusServiceUnavailable, message: "SMTP delivery is not configured"}

type panelAPIError struct {
	status  int
	message string
}

func (e *panelAPIError) Error() string { return e.message }

func validatePanelPassword(password string) string {
	if len(password) < panelPasswordMinLen {
		return "Password must be at least 8 characters"
	}
	if len(password) > panelPasswordMaxLen {
		return "Password is too long"
	}
	return ""
}

// handlePanelAuthForgot emails a reset link when the identifier resolves to a
// local account with an address. The response never reveals the outcome.
// POST /api/panel/auth/forgot
func (s *Server) handlePanelAuthForgot(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Identifier string `json:"identifier"`
	}
	if err := decodePanelBody(r, &body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Invalid JSON"})
		return
	}
	store, ok := s.authTokenStore()
	if !ok {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "Identity storage is unavailable on this database engine"})
		return
	}

	user := s.findUserByIdentifier(body.Identifier)
	if user != nil && user.AuthProvider == db.AuthProviderLocal {
		if email := s.emailForUser(user); email != "" {
			if token, err := randomToken(32); err == nil {
				now := time.Now()
				if err := store.DeleteAuthTokensForUsername(user.Username, db.AuthTokenPurposePasswordReset); err != nil {
					log.Printf("api: reset token cleanup failed for %q: %v", user.Username, err)
				}
				record := &db.AuthToken{
					TokenHash: hashPanelToken(token),
					Purpose:   db.AuthTokenPurposePasswordReset,
					Username:  user.Username,
					Email:     email,
					CreatedAt: now,
					ExpiresAt: now.Add(panelResetTokenTTL),
				}
				if err := store.CreateAuthToken(record); err != nil {
					log.Printf("api: reset token store failed for %q: %v", user.Username, err)
				} else {
					link := s.consoleBaseURL(r) + "/reset-password?token=" + token
					text := "A password reset was requested for your BetterDesk account.\r\n\r\n" +
						"Open this link to choose a new password (valid for one hour):\r\n\r\n" + link +
						"\r\n\r\nIf you did not request this, you can ignore this message."
					if err := s.sendPanelMail(email, "Reset your BetterDesk password", text); err != nil {
						log.Printf("api: reset email delivery failed for %q: %v", user.Username, err)
					}
				}
			}
		}
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// handlePanelAuthReset consumes a reset token and sets the new password.
// POST /api/panel/auth/reset
func (s *Server) handlePanelAuthReset(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Token    string `json:"token"`
		Password string `json:"password"`
	}
	if err := decodePanelBody(r, &body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Invalid JSON"})
		return
	}
	if msg := validatePanelPassword(body.Password); msg != "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": msg})
		return
	}
	store, ok := s.authTokenStore()
	if !ok {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "Identity storage is unavailable on this database engine"})
		return
	}

	token, err := store.GetAuthToken(hashPanelToken(strings.TrimSpace(body.Token)), db.AuthTokenPurposePasswordReset)
	if err != nil {
		writeInternalError(w, err, "GetResetToken")
		return
	}
	if !token.ValidAt(time.Now()) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "This reset link is invalid or has expired"})
		return
	}
	claimed, err := store.MarkAuthTokenUsed(token.ID, time.Now())
	if err != nil || !claimed {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "This reset link is invalid or has expired"})
		return
	}

	user, err := s.db.GetUser(token.Username)
	if err != nil || user == nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "This reset link is invalid or has expired"})
		return
	}
	if user.AuthProvider != db.AuthProviderLocal {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "This account signs in through an external provider"})
		return
	}
	hash, err := auth.HashPassword(body.Password)
	if err != nil {
		writeInternalError(w, err, "HashPassword")
		return
	}
	user.PasswordHash = hash
	if err := s.db.UpdateUser(user); err != nil {
		writeInternalError(w, err, "UpdateUser")
		return
	}
	s.browserSessions.deleteForUser(user.Username)
	if s.auditLog != nil {
		s.auditLog.Log(audit.ActionPasswordReset, s.remoteIP(r), user.Username, nil)
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "password_reset"})
}

func decodePanelBody(r *http.Request, dst any) error {
	defer r.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(r.Body, 1<<16))
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, dst)
}

func maskEmail(email string) string {
	at := strings.LastIndex(email, "@")
	if at <= 0 {
		return ""
	}
	local, domain := email[:at], email[at+1:]
	if len(local) <= 1 {
		return "*@" + domain
	}
	return local[:1] + strings.Repeat("*", len(local)-1) + "@" + domain
}

// handlePanelInvitePreview tells the accept-invite page whether the link is
// still usable and whose invitation it is.
// GET /api/panel/auth/invite-preview?token=…
func (s *Server) handlePanelInvitePreview(w http.ResponseWriter, r *http.Request) {
	tokenValue := strings.TrimSpace(r.URL.Query().Get("token"))
	store, ok := s.authTokenStore()
	if !ok || tokenValue == "" {
		writeJSON(w, http.StatusOK, map[string]any{"valid": false})
		return
	}
	token, err := store.GetAuthToken(hashPanelToken(tokenValue), db.AuthTokenPurposeInvite)
	if err != nil {
		writeInternalError(w, err, "GetInviteToken")
		return
	}
	if !token.ValidAt(time.Now()) {
		writeJSON(w, http.StatusOK, map[string]any{"valid": false})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"valid":      true,
		"username":   token.Username,
		"email":      maskEmail(token.Email),
		"role":       token.Role,
		"expires_at": token.ExpiresAt.UTC().Format(time.RFC3339),
	})
}

// handlePanelInviteAccept creates the invited account with the chosen password.
// POST /api/panel/auth/accept-invite
func (s *Server) handlePanelInviteAccept(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Token    string `json:"token"`
		Password string `json:"password"`
	}
	if err := decodePanelBody(r, &body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Invalid JSON"})
		return
	}
	if msg := validatePanelPassword(body.Password); msg != "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": msg})
		return
	}
	store, ok := s.authTokenStore()
	if !ok {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "Identity storage is unavailable on this database engine"})
		return
	}
	token, err := store.GetAuthToken(hashPanelToken(strings.TrimSpace(body.Token)), db.AuthTokenPurposeInvite)
	if err != nil {
		writeInternalError(w, err, "GetInviteToken")
		return
	}
	if !token.ValidAt(time.Now()) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "This invitation is invalid or has expired"})
		return
	}
	if existing, _ := s.db.GetUser(token.Username); existing != nil {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "An account with this username already exists"})
		return
	}
	hash, err := auth.HashPassword(body.Password)
	if err != nil {
		writeInternalError(w, err, "HashPassword")
		return
	}
	role := auth.NextAccountRole(token.Role)
	if !auth.ValidRole(role) {
		role = auth.RoleUser
	}
	user := &db.User{
		Username:     token.Username,
		PasswordHash: hash,
		Role:         role,
		AuthProvider: db.AuthProviderLocal,
	}
	if err := s.db.CreateUser(user); err != nil {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "An account with this username already exists"})
		return
	}
	claimed, err := store.MarkAuthTokenUsed(token.ID, time.Now())
	if err != nil || !claimed {
		// Lost a race with another acceptance: undo the account we just made
		// so the invitation cannot mint two accounts.
		_ = s.db.DeleteUser(user.ID)
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "This invitation is invalid or has expired"})
		return
	}
	if token.Email != "" {
		if err := s.db.FillUserIdentityIfEmpty(user.ID, "", "", token.Email); err != nil {
			log.Printf("api: invite email persist failed for %q: %v", user.Username, err)
		}
	}
	if s.auditLog != nil {
		s.auditLog.Log(audit.ActionUserCreated, s.remoteIP(r), user.Username,
			map[string]string{"role": role, "via": "invite"})
	}
	writeJSON(w, http.StatusCreated, map[string]string{"status": "account_created", "username": user.Username})
}

// handlePanelUserInvite creates a single-use invitation for a new account.
// POST /api/panel/users/invite
func (s *Server) handlePanelUserInvite(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Username string `json:"username"`
		Email    string `json:"email"`
		Role     string `json:"role"`
	}
	if err := decodePanelBody(r, &body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Invalid JSON"})
		return
	}
	body.Username = strings.TrimSpace(body.Username)
	body.Email = strings.TrimSpace(body.Email)
	if !db.ValidUsername(body.Username) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Invalid username"})
		return
	}
	if _, err := mail.ParseAddress(body.Email); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "A valid email address is required"})
		return
	}
	if body.Role == "" {
		body.Role = auth.RoleUser
	}
	if !auth.ValidRole(body.Role) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Invalid role"})
		return
	}
	if !auth.CanAssignRole(getRoleFromCtx(r), body.Role) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "Cannot assign a role higher than your own"})
		return
	}
	if existing, _ := s.db.GetUser(body.Username); existing != nil {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "Username already exists"})
		return
	}
	cfg, configured, err := s.loadMailConfig()
	if err != nil {
		writeInternalError(w, err, "LoadMailConfig")
		return
	}
	if !configured || !cfg.Enabled {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "Configure SMTP delivery before sending invitations"})
		return
	}
	store, ok := s.authTokenStore()
	if !ok {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "Identity storage is unavailable on this database engine"})
		return
	}

	token, err := randomToken(32)
	if err != nil {
		writeInternalError(w, err, "InviteToken")
		return
	}
	now := time.Now()
	if err := store.DeleteAuthTokensForUsername(body.Username, db.AuthTokenPurposeInvite); err != nil {
		writeInternalError(w, err, "InviteTokenCleanup")
		return
	}
	record := &db.AuthToken{
		TokenHash: hashPanelToken(token),
		Purpose:   db.AuthTokenPurposeInvite,
		Username:  body.Username,
		Email:     body.Email,
		Role:      body.Role,
		CreatedBy: getUsernameFromCtx(r),
		CreatedAt: now,
		ExpiresAt: now.Add(panelInviteTokenTTL),
	}
	if err := store.CreateAuthToken(record); err != nil {
		writeInternalError(w, err, "CreateInviteToken")
		return
	}
	link := s.consoleBaseURL(r) + "/accept-invite?token=" + token
	text := "You have been invited to the BetterDesk console.\r\n\r\n" +
		"Open this link to activate your account and choose a password (valid for three days):\r\n\r\n" +
		link + "\r\n\r\nIf you were not expecting this invitation, you can ignore this message."
	if err := s.sendPanelMail(body.Email, "Your BetterDesk console invitation", text); err != nil {
		_ = store.DeleteAuthTokensForUsername(body.Username, db.AuthTokenPurposeInvite)
		log.Printf("api: invite email delivery failed for %q: %v", body.Username, err)
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "Could not send the invitation email: " + err.Error()})
		return
	}
	if s.auditLog != nil {
		s.auditLog.Log(audit.ActionUserInvited, s.remoteIP(r), body.Username,
			map[string]string{"role": body.Role})
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"status":     "invited",
		"username":   body.Username,
		"email":      body.Email,
		"role":       body.Role,
		"expires_at": record.ExpiresAt.UTC().Format(time.RFC3339),
	})
}

// handlePanelAccountGet describes the signed-in operator's own account.
// GET /api/panel/account
func (s *Server) handlePanelAccountGet(w http.ResponseWriter, r *http.Request) {
	user, err := s.db.GetUser(getUsernameFromCtx(r))
	if err != nil || user == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "User not found"})
		return
	}
	first, last, email, _ := s.db.GetUserIdentity(user.ID)
	provider := user.AuthProvider
	if provider == "" {
		provider = db.AuthProviderLocal
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"username":            user.Username,
		"role":                user.Role,
		"auth_provider":       provider,
		"email":               email,
		"first_name":          first,
		"last_name":           last,
		"totp_enabled":        user.TOTPEnabled,
		"has_recovery_codes":  user.TOTPRecoveryCodes != "",
		"can_change_password": provider == db.AuthProviderLocal,
		"created_at":          user.CreatedAt,
		"last_login":          user.LastLogin,
	})
}

// handlePanelAccountPassword changes the signed-in operator's password.
// Every other console session for the account is revoked.
// POST /api/panel/account/password
func (s *Server) handlePanelAccountPassword(w http.ResponseWriter, r *http.Request) {
	var body struct {
		CurrentPassword string `json:"current_password"`
		NewPassword     string `json:"new_password"`
	}
	if err := decodePanelBody(r, &body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Invalid JSON"})
		return
	}
	if msg := validatePanelPassword(body.NewPassword); msg != "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": msg})
		return
	}
	user, err := s.db.GetUser(getUsernameFromCtx(r))
	if err != nil || user == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "User not found"})
		return
	}
	if user.AuthProvider != db.AuthProviderLocal {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "This account signs in through an external provider"})
		return
	}
	if !auth.VerifyPassword(user.PasswordHash, body.CurrentPassword) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "Current password is incorrect"})
		return
	}
	hash, err := auth.HashPassword(body.NewPassword)
	if err != nil {
		writeInternalError(w, err, "HashPassword")
		return
	}
	user.PasswordHash = hash
	if err := s.db.UpdateUser(user); err != nil {
		writeInternalError(w, err, "UpdateUser")
		return
	}
	s.browserSessions.deleteForUser(user.Username)
	if s.auditLog != nil {
		s.auditLog.Log(audit.ActionUserUpdated, s.remoteIP(r), user.Username, map[string]string{"field": "password"})
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": "password_changed", "sessions_revoked": true})
}

// handlePanelAccountTOTPSetup starts TOTP enrollment for the signed-in user.
// POST /api/panel/account/totp/setup
func (s *Server) handlePanelAccountTOTPSetup(w http.ResponseWriter, r *http.Request) {
	user, err := s.db.GetUser(getUsernameFromCtx(r))
	if err != nil || user == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "User not found"})
		return
	}
	if user.TOTPEnabled {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "TOTP is already enabled"})
		return
	}
	secret := auth.GenerateTOTPSecret()
	user.TOTPSecret = secret
	user.TOTPEnabled = false
	if err := s.db.UpdateUser(user); err != nil {
		writeInternalError(w, err, "UpdateUser")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"secret": secret,
		"uri":    auth.TOTPUri(secret, "BetterDesk", user.Username),
	})
}

// handlePanelAccountTOTPEnable activates TOTP and returns recovery codes once.
// POST /api/panel/account/totp/enable
func (s *Server) handlePanelAccountTOTPEnable(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Code string `json:"code"`
	}
	if err := decodePanelBody(r, &body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Invalid JSON"})
		return
	}
	user, err := s.db.GetUser(getUsernameFromCtx(r))
	if err != nil || user == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "User not found"})
		return
	}
	if user.TOTPSecret == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Start TOTP setup first"})
		return
	}
	if !auth.ValidateTOTP(user.TOTPSecret, strings.TrimSpace(body.Code)) {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "Invalid TOTP code"})
		return
	}
	plain, err := auth.GenerateRecoveryCodes()
	if err != nil {
		writeInternalError(w, err, "GenerateRecoveryCodes")
		return
	}
	hashed, err := auth.HashRecoveryCodes(plain)
	if err != nil {
		writeInternalError(w, err, "HashRecoveryCodes")
		return
	}
	user.TOTPEnabled = true
	user.TOTPRecoveryCodes = hashed
	if err := s.db.UpdateUser(user); err != nil {
		writeInternalError(w, err, "UpdateUser")
		return
	}
	if s.auditLog != nil {
		s.auditLog.Log(audit.ActionUserUpdated, s.remoteIP(r), user.Username, map[string]string{"field": "totp", "state": "enabled"})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status":         "totp_enabled",
		"recovery_codes": plain,
	})
}

// handlePanelAccountTOTPDisable turns TOTP off. Local accounts confirm with the
// account password; provider accounts (and anyone who set a password) may also
// confirm with a current TOTP or recovery code.
// POST /api/panel/account/totp/disable
func (s *Server) handlePanelAccountTOTPDisable(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Password string `json:"password"`
		Code     string `json:"code"`
	}
	if err := decodePanelBody(r, &body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Invalid JSON"})
		return
	}
	user, err := s.db.GetUser(getUsernameFromCtx(r))
	if err != nil || user == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "User not found"})
		return
	}
	if !user.TOTPEnabled {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "TOTP is not enabled"})
		return
	}
	confirmed := false
	if strings.TrimSpace(body.Password) != "" && user.AuthProvider == db.AuthProviderLocal {
		confirmed = auth.VerifyPassword(user.PasswordHash, body.Password)
	}
	if !confirmed {
		code := strings.TrimSpace(body.Code)
		if code != "" {
			if auth.ValidateTOTP(user.TOTPSecret, code) {
				confirmed = true
			} else if user.TOTPRecoveryCodes != "" {
				_, matched, rcErr := auth.ConsumeRecoveryCode(user.TOTPRecoveryCodes, code)
				if rcErr == nil && matched {
					confirmed = true
				}
			}
		}
	}
	if !confirmed {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "Confirm with the account password or a current code"})
		return
	}
	user.TOTPSecret = ""
	user.TOTPEnabled = false
	user.TOTPRecoveryCodes = ""
	if err := s.db.UpdateUser(user); err != nil {
		writeInternalError(w, err, "UpdateUser")
		return
	}
	if s.auditLog != nil {
		s.auditLog.Log(audit.ActionUserUpdated, s.remoteIP(r), user.Username, map[string]string{"field": "totp", "state": "disabled"})
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "totp_disabled"})
}

// handlePanelAccountRecoveryCodes reissues recovery codes for an enabled
// authenticator. The current TOTP code must be presented.
// POST /api/panel/account/recovery-codes
func (s *Server) handlePanelAccountRecoveryCodes(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Code string `json:"code"`
	}
	if err := decodePanelBody(r, &body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Invalid JSON"})
		return
	}
	user, err := s.db.GetUser(getUsernameFromCtx(r))
	if err != nil || user == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "User not found"})
		return
	}
	if !user.TOTPEnabled {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "TOTP is not enabled"})
		return
	}
	if !auth.ValidateTOTP(user.TOTPSecret, strings.TrimSpace(body.Code)) {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "Invalid TOTP code"})
		return
	}
	plain, err := auth.GenerateRecoveryCodes()
	if err != nil {
		writeInternalError(w, err, "GenerateRecoveryCodes")
		return
	}
	hashed, err := auth.HashRecoveryCodes(plain)
	if err != nil {
		writeInternalError(w, err, "HashRecoveryCodes")
		return
	}
	user.TOTPRecoveryCodes = hashed
	if err := s.db.UpdateUser(user); err != nil {
		writeInternalError(w, err, "UpdateUser")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"recovery_codes": plain})
}
