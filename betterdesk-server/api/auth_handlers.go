// Auth handlers implement user authentication, user management,
// API key management, and TOTP 2FA endpoints for the BetterDesk API.
package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/unitronix/betterdesk-server/audit"
	"github.com/unitronix/betterdesk-server/auth"
	"github.com/unitronix/betterdesk-server/cdap"
	"github.com/unitronix/betterdesk-server/db"
)

// Context keys for authenticated request metadata.
type contextKey string

const (
	ctxKeyRole     contextKey = "role"
	ctxKeyUsername contextKey = "username"
	ctxKeyUser     contextKey = "user"     // Full db.User object
	ctxKeyOrgID    contextKey = "org_id"   // Organization ID (empty for global users)
	ctxKeyOrgRole  contextKey = "org_role" // Organization role for org-scoped tokens
)

// getRoleFromCtx returns the authenticated user's role from the request context.
func getRoleFromCtx(r *http.Request) string {
	if v, ok := r.Context().Value(ctxKeyRole).(string); ok {
		return v
	}
	return ""
}

// getUsernameFromCtx returns the authenticated username from the request context.
func getUsernameFromCtx(r *http.Request) string {
	if v, ok := r.Context().Value(ctxKeyUsername).(string); ok {
		return v
	}
	return ""
}

// getOrgIDFromCtx returns the org ID embedded in the JWT token (empty for global users).
func getOrgIDFromCtx(r *http.Request) string {
	if v, ok := r.Context().Value(ctxKeyOrgID).(string); ok {
		return v
	}
	return ""
}

// getOrgRoleFromCtx returns the organization role for an org-scoped principal.
func getOrgRoleFromCtx(r *http.Request) string {
	if v, ok := r.Context().Value(ctxKeyOrgRole).(string); ok {
		return v
	}
	return ""
}

// peerOrgScopeCheck verifies org-scoped users have access to the target peer.
// Returns true if access is allowed, false if denied (response already written).
// Global roles bypass the check; every other principal must have an active
// organization membership covering the device. Missing org context is denied.
func (s *Server) peerOrgScopeCheck(w http.ResponseWriter, r *http.Request, peerID string) bool {
	global, orgIDs, err := s.resolveCallerOrgScope(r)
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "Organization scope unavailable"})
		return false
	}
	if global {
		return true
	}
	for _, orgID := range orgIDs {
		if od, err := s.db.GetOrgDevice(orgID, peerID); err == nil && od != nil {
			return true
		}
	}
	writeJSON(w, http.StatusForbidden, map[string]string{"error": "Device not in your organization"})
	return false
}

// requireRole wraps a handler to enforce minimum role permissions.
func (s *Server) requireRole(role string, handler http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		userRole := getRoleFromCtx(r)
		if auth.IsOrgScopedRole(userRole) {
			if !auth.OrgRoleSatisfiesServerRole(getOrgRoleFromCtx(r), role) {
				writeJSON(w, http.StatusForbidden, map[string]string{"error": "Insufficient permissions"})
				return
			}
			handler(w, r)
			return
		}
		if !auth.HasPermission(userRole, role) {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "Insufficient permissions"})
			return
		}
		handler(w, r)
	}
}

// requirePanelAdmin allows super_admin, legacy admin, and global_admin.
// Matches Node.js requireAdmin (web-nodejs/middleware/auth.js).
func (s *Server) requirePanelAdmin(handler http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		userRole := getRoleFromCtx(r)
		if auth.IsOrgScopedRole(userRole) {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "Insufficient permissions"})
			return
		}
		if auth.IsSuperAdminRole(userRole) || userRole == auth.RoleGlobalAdmin {
			handler(w, r)
			return
		}
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "Insufficient permissions"})
	}
}

// resolvePermission applies the persisted role override, if present, before
// falling back to the built-in role map. The bool pair is
// (granted, hasOverride). Database failures are returned to the caller so
// authorization never silently falls back to a permissive default.
func (s *Server) resolvePermission(role, permission string) (bool, bool, error) {
	if s.db == nil {
		return auth.RoleHasPermission(role, permission), false, nil
	}

	overrides, err := s.db.ListRolePermissions(role)
	if err != nil {
		return false, false, err
	}
	for _, override := range overrides {
		if override != nil && override.Permission == permission {
			return override.Granted, true, nil
		}
	}
	return auth.RoleHasPermission(role, permission), false, nil
}

// resolvePanelRolePermission resolves the role-side ceiling used by the panel
// authorization middleware. A User starts from all panel permissions; only an
// explicit role_permissions denial removes one.
func (s *Server) resolvePanelRolePermission(role, permission string) (bool, error) {
	if role != auth.RoleUser {
		granted, _, err := s.resolvePermission(role, permission)
		return granted, err
	}
	if s.db != nil {
		overrides, err := s.db.ListRolePermissions(role)
		if err != nil {
			return false, err
		}
		for _, override := range overrides {
			if override != nil && override.Permission == permission {
				return override.Granted, nil
			}
		}
	}
	return auth.PanelRoleAllowsPermission(role, permission), nil
}

// requirePermission wraps a handler to enforce a specific granular permission.
// Checks custom DB overrides first, then falls back to default role permissions.
func (s *Server) requirePermission(perm string, handler http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		userRole := getRoleFromCtx(r)

		// Device credentials authenticate an agent to its own protocol only.
		// Never honor DB permission overrides for this internal role.
		if auth.IsDeviceRole(userRole) {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "Device credentials cannot access this endpoint"})
			return
		}

		// Organization tokens carry only organization-scoped permissions. They
		// never inherit server role permissions or DB overrides.
		if auth.IsOrgScopedRole(userRole) {
			if getOrgIDFromCtx(r) == "" || !auth.OrgRoleHasPermission(getOrgRoleFromCtx(r), perm) {
				writeJSON(w, http.StatusForbidden, map[string]string{"error": "Insufficient permissions"})
				return
			}
			handler(w, r)
			return
		}

		if auth.IsProRole(userRole) || userRole == auth.RoleHelpdesk {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "Insufficient permissions"})
			return
		}

		if userRole == auth.RoleUser {
			allowed, err := s.userPanelPermission(r, perm)
			if err != nil {
				writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "Panel access policy unavailable"})
				return
			}
			if allowed {
				allowed, err = s.resolvePanelRolePermission(userRole, perm)
				if err != nil {
					writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "Permission service unavailable"})
					return
				}
			}
			if !allowed {
				writeJSON(w, http.StatusForbidden, map[string]string{"error": "Insufficient permissions"})
				return
			}
			handler(w, r)
			return
		}

		// Super admin (and legacy admin) always has all permissions
		if auth.IsSuperAdminRole(userRole) {
			handler(w, r)
			return
		}

		// Check DB-stored custom permission overrides first. Do not treat a
		// database failure as "no override": that would fail open for roles
		// whose defaults grant the permission.
		if s.db != nil {
			granted, overridden, err := s.resolvePermission(userRole, perm)
			if err != nil {
				log.Printf("api: permission lookup failed for role %q permission %q: %v", userRole, perm, err)
				writeJSON(w, http.StatusServiceUnavailable, map[string]string{
					"error": "Permission service unavailable",
				})
				return
			}
			if overridden {
				if granted {
					handler(w, r)
					return
				}
				writeJSON(w, http.StatusForbidden, map[string]string{"error": "Insufficient permissions"})
				return
			}
		}

		// Fall back to built-in default role permissions
		if auth.RoleHasPermission(userRole, perm) {
			handler(w, r)
			return
		}

		writeJSON(w, http.StatusForbidden, map[string]string{"error": "Insufficient permissions"})
	}
}

// requireOrgMembership wraps a handler to enforce that the authenticated user
// belongs to the organization identified by the URL path parameter.
// Global admins bypass the check. Org-scoped users must match their JWT org_id.
func (s *Server) requireOrgMembership(paramName string, handler http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		userRole := getRoleFromCtx(r)

		// Super admin, legacy admin, and global_admin can access any org
		if auth.IsSuperAdminRole(userRole) || userRole == auth.RoleGlobalAdmin {
			handler(w, r)
			return
		}

		// Get the org ID from the URL path parameter
		targetOrgID := r.PathValue(paramName)
		if targetOrgID == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Organization ID required"})
			return
		}

		// Check if the user's JWT org_id matches the target org
		userOrgID := getOrgIDFromCtx(r)
		if userOrgID != "" && userOrgID == targetOrgID {
			handler(w, r)
			return
		}

		// For global users (no org_id in JWT), check DB membership
		username := getUsernameFromCtx(r)
		if username != "" {
			orgUser, err := s.db.GetOrgUserByUsername(targetOrgID, username)
			if err == nil && orgUser != nil {
				handler(w, r)
				return
			}
		}

		writeJSON(w, http.StatusForbidden, map[string]string{"error": "Not a member of this organization"})
	}
}

// canReadDeviceOrg reports whether the caller may read data for a device that
// belongs to orgID.
//
// Devices without an organisation are server-level and visible to any caller
// that already passed the route's permission check. For org-bound devices only
// server admins, global admins and members of that organisation may read.
// (audit M8, 2026-11-13)
func (s *Server) canReadDeviceOrg(r *http.Request, orgID string) bool {
	global, orgIDs, err := s.resolveCallerOrgScope(r)
	if err != nil {
		return false
	}
	if orgID == "" {
		return global
	}
	if global {
		return true
	}
	for _, id := range orgIDs {
		if id == orgID {
			return true
		}
	}
	return false
}

// --- Login Handlers ---

// handleLogin authenticates a user with username+password and returns a JWT token.
// If TOTP is enabled, returns a partial token requiring 2FA completion.
// POST /api/auth/login
func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	// Per-IP login rate limiting (S8)
	clientIP := s.remoteIP(r)
	if s.loginLimiter != nil && !s.loginLimiter.Allow(clientIP) {
		writeJSON(w, http.StatusTooManyRequests, map[string]string{
			"error": "Too many login attempts. Please try again later.",
		})
		return
	}

	var body struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Invalid JSON"})
		return
	}
	if body.Username == "" || body.Password == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Username and password required"})
		return
	}

	// SECURITY (audit fix H-03, 2026-04-10): per-username rate limiting in
	// addition to per-IP. Defeats credential-stuffing from a rotating IP pool
	// hammering a single high-value account (e.g. "admin").
	if s.loginLimiter != nil && !s.loginLimiter.Allow("user:"+strings.ToLower(body.Username)) {
		writeJSON(w, http.StatusTooManyRequests, map[string]string{
			"error": "Too many login attempts. Please try again later.",
		})
		return
	}

	login := s.authenticatePasswordLogin(body.Username, body.Password, clientIP)
	switch login.Status {
	case passwordLoginInternal:
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "Internal error"})
		return
	case passwordLoginOIDC:
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "This account uses single sign-on. Please log in with your identity provider."})
		return
	case passwordLoginInvalid:
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "Invalid credentials"})
		return
	}

	user := login.User

	// If TOTP is enabled, issue a short-lived partial token that requires 2FA completion.
	// H4: Use 5-minute TTL instead of the default 24h to limit brute-force window.
	if user.TOTPEnabled {
		partialToken, err := s.jwtManager.GenerateWithTTL(user.Username, "__2fa_pending__", 5*time.Minute)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "Token generation failed"})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"requires_2fa":  true,
			"partial_token": partialToken,
		})
		return
	}

	// No 2FA — issue full token
	token, err := s.jwtManager.Generate(user.Username, user.Role)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "Token generation failed"})
		return
	}

	_ = s.db.UpdateUserLogin(user.ID)
	writeLoginSuccess(w, user, token)
}

func writeLoginSuccess(w http.ResponseWriter, user *db.User, token string, extra ...map[string]any) {
	provider := user.AuthProvider
	if provider == "" {
		provider = db.AuthProviderLocal
	}
	resp := map[string]any{
		"token":         token,
		"role":          user.Role,
		"username":      user.Username,
		"auth_provider": provider,
	}
	if len(extra) > 0 {
		for k, v := range extra[0] {
			resp[k] = v
		}
	}
	writeJSON(w, http.StatusOK, resp)
}

// handleLogin2FA completes a two-factor authentication login.
// POST /api/auth/login/2fa
func (s *Server) handleLogin2FA(w http.ResponseWriter, r *http.Request) {
	// Per-IP rate limiting for 2FA attempts (H3: prevent TOTP brute-force)
	clientIP := s.remoteIP(r)
	if s.loginLimiter != nil && !s.loginLimiter.Allow(clientIP) {
		writeJSON(w, http.StatusTooManyRequests, map[string]string{
			"error": "Too many 2FA attempts. Please try again later.",
		})
		return
	}

	var body struct {
		PartialToken string `json:"partial_token"`
		Code         string `json:"code"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Invalid JSON"})
		return
	}

	claims, err := s.jwtManager.Validate(body.PartialToken)
	if err != nil {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "Invalid or expired partial token"})
		return
	}

	// H-03: per-username 2FA rate limiting (in addition to per-IP).
	if claims != nil && claims.Sub != "" {
		if s.loginLimiter != nil && !s.loginLimiter.Allow("user:"+strings.ToLower(claims.Sub)) {
			writeJSON(w, http.StatusTooManyRequests, map[string]string{
				"error": "Too many 2FA attempts. Please try again later.",
			})
			return
		}
	}
	if claims.Role != "__2fa_pending__" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Not a 2FA partial token"})
		return
	}

	user, err := s.db.GetUser(claims.Sub)
	if err != nil || user == nil {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "User not found"})
		return
	}

	if !auth.ValidateTOTP(user.TOTPSecret, body.Code) {
		// H4: fall back to recovery code consumption (single-use).
		if user.TOTPRecoveryCodes != "" {
			newStore, matched, rcErr := auth.ConsumeRecoveryCode(user.TOTPRecoveryCodes, body.Code)
			if rcErr != nil {
				log.Printf("api: recovery code consume failed for user %d: %v", user.ID, rcErr)
			}
			if matched {
				user.TOTPRecoveryCodes = newStore
				if err := s.db.UpdateUser(user); err != nil {
					log.Printf("api: persist consumed recovery code failed for user %d: %v", user.ID, err)
					writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal error"})
					return
				}
				if s.auditLog != nil {
					s.auditLog.Log(audit.ActionAuthLogin, s.remoteIP(r), user.Username, map[string]string{"2fa": "recovery_code"})
				}
				token, err := s.jwtManager.Generate(user.Username, user.Role)
				if err != nil {
					writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "Token generation failed"})
					return
				}
				_ = s.db.UpdateUserLogin(user.ID)
				writeLoginSuccess(w, user, token, map[string]any{"used_recovery_code": true})
				return
			}
		}

		if s.auditLog != nil {
			s.auditLog.Log(audit.ActionAuthLoginFailed, s.remoteIP(r), claims.Sub, map[string]string{"reason": "invalid_totp"})
		}
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "Invalid TOTP code"})
		return
	}

	token, err := s.jwtManager.Generate(user.Username, user.Role)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "Token generation failed"})
		return
	}

	_ = s.db.UpdateUserLogin(user.ID)

	if s.auditLog != nil {
		s.auditLog.Log(audit.ActionAuthLogin, s.remoteIP(r), user.Username, map[string]string{"2fa": "true"})
	}

	writeLoginSuccess(w, user, token)
}

// handleAuthMe returns current authenticated user info.
// GET /api/auth/me
func (s *Server) handleAuthMe(w http.ResponseWriter, r *http.Request) {
	username := getUsernameFromCtx(r)
	user, err := s.db.GetUser(username)
	if err != nil || user == nil {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "User not found"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"id":              user.ID,
		"username":        user.Username,
		"role":            user.Role,
		"totp_enabled":    user.TOTPEnabled,
		"is_server_admin": user.IsServerAdmin,
		"created_at":      user.CreatedAt,
		"last_login":      user.LastLogin,
	})
}

// --- User Management Handlers (admin only) ---

// handleListUsers returns all users without sensitive fields.
// GET /api/users
func (s *Server) handleListUsers(w http.ResponseWriter, r *http.Request) {
	// Detect RustDesk client group model request: sends ?accessible&status=1
	// and expects {total,data} envelope with UserPayload format.
	if r.URL.Query().Has("accessible") || r.URL.Query().Has("pageSize") {
		s.handleClientUsersList(w, r)
		return
	}

	users, err := s.db.ListUsers()
	if err != nil {
		log.Printf("api: list users failed: %v", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal error"})
		return
	}

	type userView struct {
		ID            int64  `json:"id"`
		Username      string `json:"username"`
		Role          string `json:"role"`
		AuthProvider  string `json:"auth_provider"`
		TOTPEnabled   bool   `json:"totp_enabled"`
		IsServerAdmin bool   `json:"is_server_admin"`
		CreatedAt     string `json:"created_at"`
		LastLogin     string `json:"last_login,omitempty"`
	}

	result := make([]userView, len(users))
	for i, u := range users {
		provider := u.AuthProvider
		if provider == "" {
			provider = db.AuthProviderLocal
		}
		result[i] = userView{
			ID: u.ID, Username: u.Username, Role: u.Role,
			AuthProvider: provider,
			TOTPEnabled:  u.TOTPEnabled, IsServerAdmin: u.IsServerAdmin,
			CreatedAt: u.CreatedAt, LastLogin: u.LastLogin,
		}
	}
	writeJSON(w, http.StatusOK, result)
}

// handleClientUsersList returns users in the {total,data} envelope format
// expected by the RustDesk Flutter client's group model (UserPayload format).
//
// Issue #138 (2.3): Only return users that have at least one device assigned
// (peer.User matches username). Users without devices create misleading sidebar
// entries that lead to empty device lists when clicked.
func (s *Server) handleClientUsersList(w http.ResponseWriter, r *http.Request) {
	users, err := s.db.ListUsers()
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"total": 0,
			"data":  []any{},
		})
		return
	}

	// Build set of usernames that have at least one peer assigned
	allPeers, _ := s.db.ListPeers(false)
	usersWithDevices := make(map[string]bool)
	for _, p := range allPeers {
		if p.User != "" {
			usersWithDevices[p.User] = true
		}
	}

	result := make([]map[string]any, 0, len(users))
	for _, u := range users {
		// Skip users that have no devices assigned — they create empty
		// sidebar entries in the RustDesk client (Issue #138 point 2.3)
		if !usersWithDevices[u.Username] {
			continue
		}

		// Convert role to status int: 1=active (normal), 0=disabled
		statusInt := 1
		isAdmin := u.Role == "admin" || u.Role == "super_admin" || u.IsServerAdmin

		userGUID, _ := s.db.ResolveUserAssignmentKey(u.Username)

		result = append(result, map[string]any{
			"name":         u.Username,
			"display_name": u.Username,
			"guid":         userGUID,
			"email":        "",
			"note":         "",
			"status":       statusInt,
			"is_admin":     isAdmin,
		})
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"total": len(result),
		"data":  result,
	})
}

// handleUsersWithClientFallback detects RustDesk client requests (with
// ?accessible or ?pageSize) and returns the current user without requiring
// user.view permission. This prevents the client's group pull from failing
// for operator users. Admin panel requests fall through to the full
// permission-protected list handler.
// Issue #138: _getUsers() failure causes _getPeers() to never run.
func (s *Server) handleUsersWithClientFallback(w http.ResponseWriter, r *http.Request) {
	// RustDesk client sends ?accessible=&status=1&pageSize=100
	if r.URL.Query().Has("accessible") || r.URL.Query().Has("pageSize") {
		username := getUsernameFromCtx(r)
		role := getRoleFromCtx(r)

		// Pro accounts activate RustDesk PRO only — no device inventory sidebar.
		if auth.IsProRole(role) {
			writeJSON(w, http.StatusOK, map[string]any{
				"total": 0,
				"data":  []any{},
			})
			return
		}

		// If user has effective user.view permission, return full list.
		// This must include role_permissions denies; client requests are not a
		// bypass for the panel's full user directory.
		hasUserView := auth.IsSuperAdminRole(role)
		if !hasUserView {
			granted, _, err := s.resolvePermission(role, auth.PermUserView)
			hasUserView = err == nil && granted
		}
		if hasUserView {
			s.handleClientUsersList(w, r)
			return
		}

		// For operators without user.view: only include this user in the
		// sidebar if they have at least one device assigned. Otherwise
		// clicking the name shows an empty device list (Issue #138 point 2.3).
		// Returning {total:0, data:[]} still satisfies _getUsers() so _getPeers()
		// is called and all devices are shown under groups.
		allPeers, _ := s.db.ListPeers(false)
		hasDevices := false
		for _, p := range allPeers {
			if p.User == username {
				hasDevices = true
				break
			}
		}
		if !hasDevices {
			writeJSON(w, http.StatusOK, map[string]any{
				"total": 0,
				"data":  []any{},
			})
			return
		}

		statusInt := 1
		isAdmin := auth.IsSuperAdminRole(role)
		writeJSON(w, http.StatusOK, map[string]any{
			"total": 1,
			"data": []map[string]any{{
				"name":         username,
				"display_name": username,
				"email":        "",
				"note":         "",
				"status":       statusInt,
				"is_admin":     isAdmin,
			}},
		})
		return
	}

	// Admin panel request — require user.view permission
	s.requirePermission(auth.PermUserView, s.handleListUsers)(w, r)
}

// handleCreateUser creates a new user account.
// POST /api/users
func (s *Server) handleCreateUser(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Username string `json:"username"`
		Password string `json:"password"`
		Role     string `json:"role"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Invalid JSON"})
		return
	}
	if body.Username == "" || body.Password == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Username and password required"})
		return
	}
	if body.Role == "" {
		body.Role = auth.RoleUser
	}
	if !auth.ValidRole(body.Role) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Invalid role"})
		return
	}

	// Role boundary: use CanAssignRole for branched hierarchy support.
	callerRole := getRoleFromCtx(r)
	if !auth.CanAssignRole(callerRole, body.Role) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "Cannot assign a role higher than your own"})
		return
	}

	hash, err := auth.HashPassword(body.Password)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "Password hash failed"})
		return
	}

	user := &db.User{
		Username:     body.Username,
		PasswordHash: hash,
		Role:         body.Role,
		AuthProvider: db.AuthProviderLocal,
	}
	if err := s.db.CreateUser(user); err != nil {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "Username already exists or DB error"})
		return
	}

	if s.auditLog != nil {
		s.auditLog.Log(audit.ActionUserCreated, s.remoteIP(r), body.Username, map[string]string{"role": body.Role})
	}

	writeJSON(w, http.StatusCreated, map[string]any{
		"id": user.ID, "username": user.Username, "role": user.Role,
	})
}

// handleUpdateUser updates a user's password and/or role.
// PUT /api/users/{id}
func (s *Server) handleUpdateUser(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Invalid user ID"})
		return
	}

	user, err := s.db.GetUserByID(id)
	if err != nil || user == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "User not found"})
		return
	}

	if !auth.CanAssignRole(getRoleFromCtx(r), user.Role) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "Cannot modify this account"})
		return
	}

	var body struct {
		Username string `json:"username,omitempty"`
		Password string `json:"password,omitempty"`
		Role     string `json:"role,omitempty"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Invalid JSON"})
		return
	}

	// Username change (issue #498, 2026-11-13). Provider-managed accounts keep
	// the name the IdP/Directory issues, otherwise the next login would recreate
	// the old identity. The rename cascades to address books, org membership and
	// strategy assignments in one transaction.
	if newUsername := strings.TrimSpace(body.Username); newUsername != "" && newUsername != user.Username {
		provider := user.AuthProvider
		if provider == "" {
			provider = db.AuthProviderLocal
		}
		if provider != db.AuthProviderLocal {
			writeJSON(w, http.StatusBadRequest, map[string]string{
				"error": "Username is managed by the identity provider for LDAP/OIDC accounts",
			})
			return
		}
		if !db.ValidUsername(newUsername) {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Invalid username"})
			return
		}
		if err := s.db.RenameUser(id, newUsername); err != nil {
			switch {
			case errors.Is(err, db.ErrUsernameTaken):
				writeJSON(w, http.StatusConflict, map[string]string{"error": "Username already exists"})
			case errors.Is(err, db.ErrInvalidUsername):
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Invalid username"})
			default:
				log.Printf("api: rename user %d failed: %v", id, err)
				writeInternalError(w, err, "RenameUser")
			}
			return
		}
		if s.auditLog != nil {
			s.auditLog.Log(audit.ActionUserUpdated, s.remoteIP(r), newUsername, map[string]string{
				"renamed_from": user.Username,
			})
		}
		user.Username = newUsername
	}

	if body.Password != "" {
		// Issue #148: LDAP/OIDC accounts have no usable local password. Setting
		// one here would re-open the dual-authentication hole, so reject it.
		provider := user.AuthProvider
		if provider == "" {
			provider = db.AuthProviderLocal
		}
		if provider != db.AuthProviderLocal {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Cannot set a local password on an LDAP/OIDC account"})
			return
		}
		hash, err := auth.HashPassword(body.Password)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "Password hash failed"})
			return
		}
		user.PasswordHash = hash
	}
	if body.Role != "" && body.Role != user.Role {
		if !auth.ValidRole(body.Role) {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Invalid role"})
			return
		}

		callerUsername := getUsernameFromCtx(r)
		callerRole := getRoleFromCtx(r)

		// Prevent self-demotion (admin cannot lower their own role).
		if user.Username == callerUsername && auth.RoleLevel(body.Role) < auth.RoleLevel(user.Role) {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "Cannot demote yourself"})
			return
		}

		// Role boundary: use CanAssignRole for branched hierarchy.
		if !auth.CanAssignRole(callerRole, body.Role) {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "Cannot assign a role higher than your own"})
			return
		}

		// Prevent demoting the last super-admin/admin.
		if auth.IsSuperAdminRole(user.Role) && !auth.IsSuperAdminRole(body.Role) {
			users, listErr := s.db.ListUsers()
			if listErr != nil {
				log.Printf("api: update user %d: list users for last-admin check failed: %v", user.ID, listErr)
				writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal error"})
				return
			}
			adminCount := 0
			for _, u := range users {
				if auth.IsSuperAdminRole(u.Role) {
					adminCount++
				}
			}
			if adminCount <= 1 {
				writeJSON(w, http.StatusConflict, map[string]string{"error": "Cannot demote the last admin"})
				return
			}
		}

		// Prevent demoting a server admin unless caller is also a server admin.
		if user.IsServerAdmin {
			callerUser, _ := s.db.GetUser(callerUsername)
			if callerUser == nil || !callerUser.IsServerAdmin {
				writeJSON(w, http.StatusForbidden, map[string]string{"error": "Only server admins can modify other server admins"})
				return
			}
		}

		user.Role = body.Role
	}

	if err := s.db.UpdateUser(user); err != nil {
		log.Printf("api: update user %d failed: %v", user.ID, err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal error"})
		return
	}

	if s.auditLog != nil {
		s.auditLog.Log(audit.ActionUserUpdated, s.remoteIP(r), user.Username, nil)
	}

	writeJSON(w, http.StatusOK, map[string]any{"status": "updated", "id": user.ID})
}

// handleDeleteUser removes a user. Refuses to delete the last admin.
// DELETE /api/users/{id}
func (s *Server) handleDeleteUser(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Invalid user ID"})
		return
	}

	user, err := s.db.GetUserByID(id)
	if err != nil || user == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "User not found"})
		return
	}

	if !auth.CanAssignRole(getRoleFromCtx(r), user.Role) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "Cannot modify this account"})
		return
	}

	// Prevent deleting the last super-admin/admin (Discussion #99).
	if auth.IsSuperAdminRole(user.Role) {
		users, listErr := s.db.ListUsers()
		if listErr != nil {
			log.Printf("api: delete user %d: list users for last-admin check failed: %v", id, listErr)
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal error"})
			return
		}
		adminCount := 0
		for _, u := range users {
			if auth.IsSuperAdminRole(u.Role) {
				adminCount++
			}
		}
		if adminCount <= 1 {
			writeJSON(w, http.StatusConflict, map[string]string{"error": "Cannot delete the last admin user"})
			return
		}
	}

	// Prevent deleting a server admin unless caller is also a server admin.
	if user.IsServerAdmin {
		callerUsername := getUsernameFromCtx(r)
		callerUser, _ := s.db.GetUser(callerUsername)
		if callerUser == nil || !callerUser.IsServerAdmin {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "Only server admins can delete other server admins"})
			return
		}
	}

	if err := s.db.DeleteUser(id); err != nil {
		log.Printf("api: delete user %d failed: %v", id, err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal error"})
		return
	}

	if s.auditLog != nil {
		s.auditLog.Log(audit.ActionUserDeleted, s.remoteIP(r), user.Username, nil)
	}

	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

// handleResetUserPassword sets a new password for another account.
// POST /api/users/{id}/reset-password
//
// The Node console exposed the same route; the panel uses it instead of a full
// PUT so the audit trail names the operation and the strength check runs in one
// place. LDAP/OIDC accounts have no usable local password, so setting one here
// would re-open the dual-authentication hole (issue #148) and is refused.
func (s *Server) handleResetUserPassword(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Invalid user ID"})
		return
	}

	user, err := s.db.GetUserByID(id)
	if err != nil || user == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "User not found"})
		return
	}

	if !auth.CanAssignRole(getRoleFromCtx(r), user.Role) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "Cannot modify this account"})
		return
	}

	var body struct {
		NewPassword string `json:"newPassword"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Invalid JSON"})
		return
	}
	if strings.TrimSpace(body.NewPassword) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Password is required"})
		return
	}

	provider := user.AuthProvider
	if provider == "" {
		provider = db.AuthProviderLocal
	}
	if provider != db.AuthProviderLocal {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Cannot set a local password on an LDAP/OIDC account"})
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

	if s.auditLog != nil {
		s.auditLog.Log(audit.ActionUserUpdated, s.remoteIP(r), user.Username, map[string]string{
			"event": "password_reset",
		})
	}

	writeJSON(w, http.StatusOK, map[string]string{"status": "password_reset"})
}

// handleSetupTOTP generates a new TOTP secret for a user.
// The secret is NOT active until confirmed with a valid code.
// POST /api/users/{id}/totp/setup
func (s *Server) handleSetupTOTP(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Invalid user ID"})
		return
	}

	user, err := s.db.GetUserByID(id)
	if err != nil || user == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "User not found"})
		return
	}

	if user.TOTPEnabled {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "TOTP already enabled"})
		return
	}

	secret := auth.GenerateTOTPSecret()
	user.TOTPSecret = secret
	// Not enabled yet — user must confirm with a valid code.
	user.TOTPEnabled = false

	if err := s.db.UpdateUser(user); err != nil {
		log.Printf("api: totp setup persist failed for user %d: %v", user.ID, err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal error"})
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"secret": secret,
		"uri":    auth.TOTPUri(secret, "BetterDesk", user.Username),
	})
}

// handleConfirmTOTP activates TOTP after verifying a valid code.
// POST /api/users/{id}/totp/confirm
func (s *Server) handleConfirmTOTP(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Invalid user ID"})
		return
	}

	var body struct {
		Code string `json:"code"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Invalid JSON"})
		return
	}

	user, err := s.db.GetUserByID(id)
	if err != nil || user == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "User not found"})
		return
	}
	if user.TOTPSecret == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "TOTP not set up — call setup first"})
		return
	}

	if !auth.ValidateTOTP(user.TOTPSecret, body.Code) {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "Invalid TOTP code"})
		return
	}

	user.TOTPEnabled = true

	// H4: generate one-shot recovery codes on enable and return them ONCE in
	// plaintext. Only bcrypt hashes are persisted. The user must save them
	// somewhere safe — there is no way to retrieve them later.
	plainCodes, err := auth.GenerateRecoveryCodes()
	if err != nil {
		log.Printf("api: totp recovery code gen failed for user %d: %v", user.ID, err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal error"})
		return
	}
	hashed, err := auth.HashRecoveryCodes(plainCodes)
	if err != nil {
		log.Printf("api: totp recovery code hash failed for user %d: %v", user.ID, err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal error"})
		return
	}
	user.TOTPRecoveryCodes = hashed

	if err := s.db.UpdateUser(user); err != nil {
		log.Printf("api: totp confirm persist failed for user %d: %v", user.ID, err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal error"})
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"status":         "totp_enabled",
		"recovery_codes": plainCodes,
	})
}

// handleDisableTOTP removes TOTP for a user.
// DELETE /api/users/{id}/totp
func (s *Server) handleDisableTOTP(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Invalid user ID"})
		return
	}

	user, err := s.db.GetUserByID(id)
	if err != nil || user == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "User not found"})
		return
	}

	user.TOTPSecret = ""
	user.TOTPEnabled = false
	user.TOTPRecoveryCodes = ""
	if err := s.db.UpdateUser(user); err != nil {
		log.Printf("api: totp disable persist failed for user %d: %v", user.ID, err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal error"})
		return
	}

	writeJSON(w, http.StatusOK, map[string]string{"status": "totp_disabled"})
}

// --- API Key Handlers ---

// handleListAPIKeys returns all API keys (hashes are not exposed).
// GET /api/keys
func (s *Server) handleListAPIKeys(w http.ResponseWriter, r *http.Request) {
	keys, err := s.db.ListAPIKeys()
	if err != nil {
		log.Printf("api: list api keys failed: %v", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal error"})
		return
	}

	type keyView struct {
		ID        int64  `json:"id"`
		KeyPrefix string `json:"key_prefix"`
		Name      string `json:"name"`
		Role      string `json:"role"`
		PeerID    string `json:"peer_id,omitempty"`
		CreatedAt string `json:"created_at"`
		ExpiresAt string `json:"expires_at,omitempty"`
		LastUsed  string `json:"last_used,omitempty"`
	}

	result := make([]keyView, len(keys))
	for i, k := range keys {
		result[i] = keyView{
			ID: k.ID, KeyPrefix: k.KeyPrefix, Name: k.Name, Role: k.Role,
			PeerID:    k.PeerID,
			CreatedAt: k.CreatedAt, ExpiresAt: k.ExpiresAt, LastUsed: k.LastUsed,
		}
	}
	writeJSON(w, http.StatusOK, result)
}

// handleCreateAPIKey generates a new API key. The plaintext key is returned ONCE.
// POST /api/keys
func (s *Server) handleCreateAPIKey(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name      string `json:"name"`
		Role      string `json:"role"`
		ExpiresIn int    `json:"expires_in_days,omitempty"`
		DeviceID  string `json:"device_id,omitempty"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Invalid JSON"})
		return
	}
	if body.Name == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Name required"})
		return
	}
	if body.Role == "" {
		body.Role = auth.RoleViewer
	}
	if !auth.ValidRole(auth.NextAccountRole(body.Role)) || body.Role == auth.RoleUser || body.Role == auth.RoleHelpdesk {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Invalid role"})
		return
	}
	deviceID := strings.TrimSpace(body.DeviceID)
	if msg, status := s.validateKeyDeviceBinding(deviceID); status != http.StatusOK {
		writeJSON(w, status, map[string]string{"error": msg})
		return
	}

	// Generate a random 32-byte (64 hex char) API key
	plainKey, err := auth.GenerateRandomString(32)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "Key generation failed"})
		return
	}

	hash := sha256.Sum256([]byte(plainKey))
	keyHash := hex.EncodeToString(hash[:])

	key := &db.APIKey{
		KeyHash:   keyHash,
		KeyPrefix: plainKey[:8],
		Name:      body.Name,
		Role:      body.Role,
		PeerID:    deviceID,
	}
	if body.ExpiresIn > 0 {
		exp := time.Now().Add(time.Duration(body.ExpiresIn) * 24 * time.Hour).Format("2006-01-02 15:04:05")
		key.ExpiresAt = exp
	}

	if err := s.db.CreateAPIKey(key); err != nil {
		if errors.Is(err, db.ErrPeerIDAlreadyBound) {
			writeJSON(w, http.StatusConflict, map[string]string{"error": "Device already has an API key bound"})
			return
		}
		log.Printf("api: create api key %q failed: %v", body.Name, err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal error"})
		return
	}

	if s.auditLog != nil {
		details := map[string]string{"role": body.Role}
		if deviceID != "" {
			details["device_id"] = deviceID
		}
		s.auditLog.Log(audit.ActionAPIKeyCreated, s.remoteIP(r), body.Name, details)
	}

	writeJSON(w, http.StatusCreated, map[string]any{
		"id":         key.ID,
		"key":        plainKey, // returned once only
		"prefix":     key.KeyPrefix,
		"name":       key.Name,
		"role":       key.Role,
		"peer_id":    deviceID,
		"expires_at": key.ExpiresAt,
	})
}

// handleBindAPIKeyPeer binds an API key to a device, or unbinds it when
// device_id is empty. Optional peer_id is edited only by administrators with
// the server.keys permission (GHSA-cqpx-jpq3-cg4w).
// POST /api/keys/{id}/bind
func (s *Server) handleBindAPIKeyPeer(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Invalid key ID"})
		return
	}

	var body struct {
		DeviceID string `json:"device_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Invalid JSON"})
		return
	}
	deviceID := strings.TrimSpace(body.DeviceID)

	keys, err := s.db.ListAPIKeys()
	if err != nil {
		log.Printf("api: list api keys for bind failed: %v", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal error"})
		return
	}
	found := false
	for _, k := range keys {
		if k.ID == id {
			found = true
			break
		}
	}
	if !found {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "API key not found"})
		return
	}

	if msg, status := s.validateKeyDeviceBinding(deviceID); status != http.StatusOK {
		writeJSON(w, status, map[string]string{"error": msg})
		return
	}

	if err := s.db.BindAPIKeyPeer(id, deviceID); err != nil {
		switch {
		case errors.Is(err, db.ErrPeerIDAlreadyBound):
			writeJSON(w, http.StatusConflict, map[string]string{"error": "API key is already bound to another device"})
		case errors.Is(err, db.ErrAPIKeyNotFound):
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "API key not found"})
		default:
			log.Printf("api: bind api key %d failed: %v", id, err)
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal error"})
		}
		return
	}

	status := "bound"
	if deviceID == "" {
		status = "unbound"
	}
	if s.auditLog != nil {
		s.auditLog.Log(audit.ActionAPIKeyBound, s.remoteIP(r), fmt.Sprintf("key:%d", id), map[string]string{"device_id": deviceID})
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": status, "id": id, "peer_id": deviceID})
}

// validateKeyDeviceBinding checks a device ID offered as an API key binding.
// Existing active peers are accepted as-is (legacy IDs keep working); a new ID
// must match the CDAP device ID format; soft-deleted devices are refused.
func (s *Server) validateKeyDeviceBinding(deviceID string) (string, int) {
	if deviceID == "" {
		return "", http.StatusOK
	}
	state, err := s.db.GetPeerIDState(deviceID)
	if err != nil {
		log.Printf("api: device state lookup %q failed: %v", deviceID, err)
		return "internal error", http.StatusInternalServerError
	}
	switch state {
	case db.PeerIDSoftDeleted:
		return "Device ID belongs to a deleted device", http.StatusConflict
	case db.PeerIDMissing:
		if !cdap.ValidDeviceID(deviceID) {
			return "Invalid device ID format", http.StatusBadRequest
		}
	}
	return "", http.StatusOK
}

// handleDeleteAPIKey revokes an API key by ID.
// DELETE /api/keys/{id}
func (s *Server) handleDeleteAPIKey(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Invalid key ID"})
		return
	}

	if err := s.db.DeleteAPIKey(id); err != nil {
		log.Printf("api: delete api key %d failed: %v", id, err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal error"})
		return
	}

	if s.auditLog != nil {
		s.auditLog.Log(audit.ActionAPIKeyRevoked, s.remoteIP(r), fmt.Sprintf("key:%d", id), nil)
	}

	writeJSON(w, http.StatusOK, map[string]string{"status": "revoked"})
}

// hashAPIKey computes a SHA-256 digest used only as a stable lookup index for API keys.
// Keys are high-entropy random tokens — this is not password storage.
func hashAPIKey(key string) string {
	h := sha256.Sum256([]byte(key))
	return hex.EncodeToString(h[:])
}

type requestIdentity struct {
	username string
	role     string
	orgID    string
	orgRole  string
}

// authenticateRequest extracts and validates credentials from a request.
// Returns (username, role, ok). If ok is false, an error response has been written.
// Auth order: Bearer JWT → X-API-Key (scoped DB lookup).
func (s *Server) authenticateRequest(r *http.Request) (username, role string, ok bool) {
	identity, ok := s.resolveRequestIdentity(r)
	if !ok {
		return "", "", false
	}
	return identity.username, identity.role, true
}

// resolveRequestIdentity authenticates a request and returns the authoritative
// principal identity. Roles are always re-read from the database where the
// credential maps to a user account; claims and signed statements are hints,
// never server-level authority.
func (s *Server) resolveRequestIdentity(r *http.Request) (requestIdentity, bool) {
	// 0. Panel trust bridge — a statement signed by the Node console for a
	//    signed-in operator. A request that presents the panel-trust header
	//    must not fall through to API-key authentication: doing so would
	//    silently authenticate the bridge principal (for example,
	//    apikey:console-bridge) and can write data under the wrong operator.
	//    Only accepted on the loopback hop (unless the operator explicitly
	//    allows remote panel hosts) and when the bridge has a secret; the role
	//    still comes from the database when the account exists, so a stale or
	//    forged claim cannot raise privileges.
	if r.Header.Get(PanelTrustHeader) != "" {
		if !s.panelTrustEnabled() {
			log.Printf("[panel-trust] rejected %s %s: bridge is not configured", r.Method, redactPathSegment(r.URL.Path))
			return requestIdentity{}, false
		}
		if !s.panelTrustPeerAllowed(r) {
			log.Printf("[panel-trust] rejected %s %s: peer is not allowed", r.Method, redactPathSegment(r.URL.Path))
			return requestIdentity{}, false
		}
		claim, err := s.verifyPanelTrust(r)
		if err != nil {
			log.Printf("[panel-trust] rejected %s %s: %v", r.Method, redactPathSegment(r.URL.Path), err)
			return requestIdentity{}, false
		}
		if claim.OrgID != "" {
			// An organization statement is always org-scoped, even if a global
			// account happens to share the username. Never resolve it through
			// the server role lookup, which could turn an org admin into a
			// global administrator.
			if s.db == nil {
				return requestIdentity{}, false
			}
			member, err := s.db.GetOrgUserByUsername(claim.OrgID, claim.Subject)
			if err != nil || member == nil || !auth.ValidOrgRole(member.Role) {
				return requestIdentity{}, false
			}
			return requestIdentity{
				username: claim.Subject,
				role:     auth.RoleOrgScoped,
				orgID:    claim.OrgID,
				orgRole:  member.Role,
			}, true
		}
		role := s.resolvePanelRole(claim)
		if role == "" {
			return requestIdentity{}, false
		}
		return requestIdentity{username: claim.Subject, role: role}, true
	}

	// 1. Bearer token — opaque client session (RustDesk desktop) or JWT (panel/API)
	if bearer := r.Header.Get("Authorization"); len(bearer) > 7 && strings.EqualFold(bearer[:7], "Bearer ") {
		token := strings.TrimSpace(bearer[7:])
		if isOpaqueClientToken(token) {
			if username, role, ok := s.authenticateClientSession(token); ok {
				return requestIdentity{username: username, role: role}, true
			}
			return requestIdentity{}, false
		}
		if s.jwtManager != nil {
			claims, err := s.jwtManager.Validate(token)
			if err == nil && claims.Role != "__2fa_pending__" {
				if claims.OrgID != "" {
					if s.db == nil {
						return requestIdentity{}, false
					}
					// Both new and legacy organization tokens are resolved
					// from org_users. Never trust the role claim for an org
					// token: legacy tokens put "admin" there and used to
					// escalate to server super_admin.
					member, err := s.db.GetOrgUserByUsername(claims.OrgID, claims.Sub)
					if err != nil || member == nil || !auth.ValidOrgRole(member.Role) {
						return requestIdentity{}, false
					}
					return requestIdentity{
						username: claims.Sub,
						role:     auth.RoleOrgScoped,
						orgID:    claims.OrgID,
						orgRole:  member.Role,
					}, true
				}
				if claims.Role != auth.RoleDevice && s.db != nil {
					user, err := s.db.GetUser(claims.Sub)
					if err != nil || user == nil {
						return requestIdentity{}, false
					}
					return requestIdentity{username: user.Username, role: user.Role}, true
				}
				return requestIdentity{username: claims.Sub, role: claims.Role}, true
			}
		}
	}

	// 2. X-API-Key header (query param removed — BD-2026-005: query transport leaks keys in logs/proxies)
	apiKey := r.Header.Get("X-API-Key")
	if apiKey != "" {
		keyHash := hashAPIKey(apiKey)
		if k, err := s.db.GetAPIKeyByHash(keyHash); err == nil && k != nil {
			// GHSA-7j6j-h4qf-86mq: fail-closed expiry shared with CDAP; an
			// unparseable non-empty timestamp counts as expired.
			if db.APIKeyExpiryPassed(k.ExpiresAt, time.Now()) {
				return requestIdentity{}, false
			}
			// Update last_used in background
			go func() { _ = s.db.TouchAPIKey(k.ID) }()
			return requestIdentity{username: "apikey:" + k.Name, role: k.Role}, true
		}
	}

	// 3. Browser session cookie for the experimental Go-hosted console.
	//    API keys and panel-trust keep priority. Mutating requests must
	//    present the matching CSRF token.
	if _, session, ok := s.browserSessionFromRequest(r); ok {
		if !s.browserSessionCSRFValid(r, session) {
			log.Printf("[browser-session] rejected %s %s: csrf", r.Method, redactPathSegment(r.URL.Path))
			return requestIdentity{}, false
		}
		return requestIdentity{username: session.Username, role: session.Role}, true
	}

	return requestIdentity{}, false
}

// extractOrgIDFromRequest reads the org_id from the Bearer JWT token.
// Returns empty string if no JWT, no org_id, or API key auth (non-JWT).
func (s *Server) extractOrgIDFromRequest(r *http.Request) string {
	if s.jwtManager == nil {
		return ""
	}
	bearer := r.Header.Get("Authorization")
	if len(bearer) <= 7 || bearer[:7] != "Bearer " {
		return ""
	}
	claims, err := s.jwtManager.Validate(bearer[7:])
	if err != nil {
		return ""
	}
	return claims.OrgID
}

// redactPathSegment masks high-cardinality identifiers in URL paths so that
// device IDs / user IDs do not leak verbatim into access logs (audit fix L-04).
// Currently rewrites:
//   - /api/peers/{id}/...     -> /api/peers/<id>/...
//   - /api/cdap/devices/{id}/ -> /api/cdap/devices/<id>/
//   - /ws/bd-mgmt/{id}        -> /ws/bd-mgmt/<id>
func redactPathSegment(p string) string {
	for _, prefix := range []string{"/api/peers/", "/api/cdap/devices/", "/ws/bd-mgmt/", "/api/tokens/", "/api/users/", "/api/orgs/"} {
		if !strings.HasPrefix(p, prefix) {
			continue
		}
		rest := p[len(prefix):]
		slash := strings.IndexByte(rest, '/')
		if slash < 0 {
			return prefix + "<id>"
		}
		return prefix + "<id>" + rest[slash:]
	}
	return p
}

// authMiddleware replaces the old apiKeyMiddleware.
// It authenticates every request and attaches role + username to the context.
// Public endpoints are excluded from authentication.
func (s *Server) authMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Log incoming HTTP requests. SECURITY (audit fix L-04, 2026-04-10):
		//   - skip noisy public probes (heartbeat / sysinfo / metrics / health)
		//   - redact /peers/{id} segments so device IDs do not leak into logs
		path := r.URL.Path
		if path != "/api/heartbeat" && path != "/api/sysinfo" && path != "/api/sysinfo_ver" &&
			path != "/metrics" && path != "/api/health" {
			log.Printf("[api] %s %s from %s", r.Method, redactPathSegment(path), s.remoteIP(r))
		}

		// Limit request body size to 1 MB for all requests (S10)
		r.Body = http.MaxBytesReader(w, r.Body, 1<<20)

		// MeshCentral compatibility — binary agent auth on the WebSocket itself (no JWT).
		if path == "/agent.ashx" || path == "/meshrelay.ashx" ||
			path == "/bettercore.js" || path == "/meshcore.js" {
			next.ServeHTTP(w, r)
			return
		}
		// control.ashx uses x-meshauth / Bearer inside handleControlWS.
		if path == "/control.ashx" {
			next.ServeHTTP(w, r)
			return
		}

		// Public endpoints — no auth required. The decision is a table
		// (auth_public_paths.go) so it can be cross-checked against the route manifest
		// in both directions: a row that matches no mounted route is a hole left behind
		// by a removed endpoint, a mounted route with no row is a client that 401s.
		// /metrics and /api/auth/ldap/verify are deliberately absent from that table —
		// see the security notes recorded with it (audit H1/H5, 2026-11-13).
		if isPublicPath(path, r.Method) {
			next.ServeHTTP(w, r)
			return
		}

		// HTTPS enforcement
		if s.cfg.ForceHTTPS && r.TLS == nil {
			if r.Header.Get("X-Forwarded-Proto") != "https" {
				writeJSON(w, http.StatusForbidden, map[string]string{"error": "HTTPS required"})
				return
			}
		}

		// Console browser session (CONSOLE_UI=go). Checked before the API-key
		// path so a browser is never authenticated as the shared console
		// principal: the session carries the signed-in operator's identity.
		// Mutating requests must present the CSRF header that matches the
		// session, otherwise a cross-site form post could act as that operator.
		if sessionID, session, hasSession := s.browserSessionFromRequest(r); hasSession {
			// Sign-out is deliberately allowed without a CSRF token: it only
			// removes the caller's own session, so a cross-site logout is a
			// nuisance, not a privilege change. Requiring the token here would
			// leave a session row behind whenever a tab closed mid-request.
			isLogout := r.Method == http.MethodPost && r.URL.Path == "/api/panel/session/logout"
			if !isLogout && !s.browserSessionCSRFValid(r, session) {
				writeJSON(w, http.StatusForbidden, map[string]string{"error": "Missing or invalid CSRF token"})
				return
			}
			// The role is re-read from the users table so a demotion applies on
			// the next request instead of at the next restart.
			user, err := s.db.GetUser(session.Username)
			if err != nil || user == nil {
				s.browserSessions.delete(sessionID)
				s.clearBrowserSessionCookies(w, r)
				writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "Invalid or missing credentials"})
				return
			}
			s.browserSessions.touch(sessionID)
			if !auth.IsPanelAccountRole(user.Role) {
				writeJSON(w, http.StatusForbidden, map[string]string{"error": "Device credentials cannot access this endpoint"})
				return
			}

			ctx := context.WithValue(r.Context(), ctxKeyRole, user.Role)
			ctx = context.WithValue(ctx, ctxKeyUsername, user.Username)
			if orgID := s.extractOrgIDFromRequest(r); orgID != "" {
				ctx = context.WithValue(ctx, ctxKeyOrgID, orgID)
			}
			ctx = context.WithValue(ctx, ctxKeyUser, user)
			next.ServeHTTP(w, r.WithContext(ctx))
			return
		}

		identity, ok := s.resolveRequestIdentity(r)
		if !ok {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "Invalid or missing credentials"})
			return
		}
		if auth.IsDeviceRole(identity.role) {
			// Device JWTs are issued for the CDAP session only. The REST device
			// self-service endpoints validate a bound device token explicitly,
			// rather than treating a device as an operator-level API principal.
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "Device credentials cannot access this endpoint"})
			return
		}
		if auth.IsOrgScopedRole(identity.role) && !orgScopedPathAllowed(r.URL.Path) {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "Organization tokens cannot access this endpoint"})
			return
		}

		ctx := context.WithValue(r.Context(), ctxKeyRole, identity.role)
		ctx = context.WithValue(ctx, ctxKeyUsername, identity.username)
		if identity.orgID != "" {
			ctx = context.WithValue(ctx, ctxKeyOrgID, identity.orgID)
		}
		if identity.orgRole != "" {
			ctx = context.WithValue(ctx, ctxKeyOrgRole, identity.orgRole)
		}

		// Only global principals get the server users-table row. An org token
		// can share a username with a global account and must never inherit it.
		if !auth.IsOrgScopedRole(identity.role) {
			if user, err := s.db.GetUser(identity.username); err == nil && user != nil {
				ctx = context.WithValue(ctx, ctxKeyUser, user)
			}
		}

		next.ServeHTTP(w, r.WithContext(ctx))
	})
}
