package api

import (
	"net/http"
	"strings"

	"github.com/unitronix/betterdesk-server/auth"
	"github.com/unitronix/betterdesk-server/db"
)

// isGlobalDeviceScopeRole reports whether a server role may act across all
// organizations. server_admin is included for its read-only device.view;
// action routes still require permissions that role does not hold by default.
func isGlobalDeviceScopeRole(role string) bool {
	return auth.IsSuperAdminRole(role) || role == auth.RoleGlobalAdmin || role == auth.RoleServerAdmin
}

// resolveCallerOrgScope returns whether the caller is global and, when not
// global, the organization IDs whose devices the caller may access. An empty
// list without global=true means the caller has no device scope (fail closed).
func (s *Server) resolveCallerOrgScope(r *http.Request) (global bool, orgIDs []string, err error) {
	role := getRoleFromCtx(r)
	if isGlobalDeviceScopeRole(role) {
		return true, nil, nil
	}

	if auth.IsOrgScopedRole(role) {
		orgID := strings.TrimSpace(getOrgIDFromCtx(r))
		if orgID == "" {
			return false, nil, nil
		}
		return false, []string{orgID}, nil
	}

	// A panel-trust or session context may carry a selected organization.
	// Verify it against the membership table instead of trusting the claim.
	if orgID := strings.TrimSpace(getOrgIDFromCtx(r)); orgID != "" {
		username := getUsernameFromCtx(r)
		if username == "" {
			return false, nil, nil
		}
		member, err := s.db.GetOrgUserByUsername(orgID, username)
		if err != nil {
			return false, nil, err
		}
		if member == nil {
			return false, nil, nil
		}
		return false, []string{orgID}, nil
	}

	username := getUsernameFromCtx(r)
	if username == "" {
		return false, nil, nil
	}

	var userID int64
	if user, ok := r.Context().Value(ctxKeyUser).(*db.User); ok && user != nil {
		userID = user.ID
	}
	if userID <= 0 && s.db != nil {
		user, err := s.db.GetUser(username)
		if err != nil {
			return false, nil, err
		}
		if user != nil {
			userID = user.ID
		}
	}
	if userID <= 0 || s.db == nil {
		return false, nil, nil
	}

	orgs, err := s.db.ListUserOrganizations(userID)
	if err != nil {
		return false, nil, err
	}
	for _, org := range orgs {
		if org != nil && org.ID != "" {
			orgIDs = append(orgIDs, org.ID)
		}
	}
	return false, orgIDs, nil
}

func (s *Server) callerCanAccessPeer(r *http.Request, peerID string) (bool, error) {
	global, orgIDs, err := s.resolveCallerOrgScope(r)
	if err != nil {
		return false, err
	}
	if global {
		return true, nil
	}
	for _, orgID := range orgIDs {
		if od, err := s.db.GetOrgDevice(orgID, peerID); err == nil && od != nil {
			return true, nil
		}
	}
	return false, nil
}

func (s *Server) callerCanAccessOrg(r *http.Request, orgID string) (bool, error) {	global, orgIDs, err := s.resolveCallerOrgScope(r)
	if err != nil {
		return false, err
	}
	if global {
		return true, nil
	}
	if strings.TrimSpace(orgID) == "" {
		return false, nil
	}
	for _, id := range orgIDs {
		if id == orgID {
			return true, nil
		}
	}
	return false, nil
}

func (s *Server) callerCanAccessAllPeers(r *http.Request, peerIDs []string) (bool, error) {
	global, orgIDs, err := s.resolveCallerOrgScope(r)
	if err != nil {
		return false, err
	}
	if global {
		return true, nil
	}
	if len(orgIDs) == 0 {
		return false, nil
	}
	for _, peerID := range peerIDs {
		peerID = strings.TrimSpace(peerID)
		if peerID == "" {
			continue
		}
		allowed := false
		for _, orgID := range orgIDs {
			if od, err := s.db.GetOrgDevice(orgID, peerID); err == nil && od != nil {
				allowed = true
				break
			}
		}
		if !allowed {
			return false, nil
		}
	}
	return true, nil
}

func (s *Server) callerAllowsPermission(r *http.Request, perm string) bool {
	role := getRoleFromCtx(r)
	if auth.IsOrgScopedRole(role) {
		return auth.OrgRoleHasPermission(getOrgRoleFromCtx(r), perm)
	}
	return auth.RoleHasPermission(role, perm)
}

// orgScopedPathAllowed limits organization JWT principals to organization and
// device endpoints. Server-wide routes (users, keys, settings, system, panel
// administration) stay closed even if a handler forgets its permission wrapper.
func orgScopedPathAllowed(path string) bool {
	allowedPrefixes := []string{
		"/api/org",
		"/api/peers",
		"/api/group",
		"/api/device-group",
		"/api/cdap",
		"/api/mesh",
		"/api/bd/mgmt",
		"/api/telemetry",
		"/api/chat",
		"/api/files",
		"/api/remote-targets",
		"/api/betterrdp",
		"/api/browser-agents",
		"/api/devices",
		"/api/auth/me",
	}
	for _, prefix := range allowedPrefixes {
		if path == prefix || strings.HasPrefix(path, prefix+"/") {
			return true
		}
	}
	return false
}

// requirePanelRoute combines the operator-console principal check with device
// organization scoping for every route that addresses a device through the
// standard path parameters. Applying it as a class guard prevents future device
// routes from silently skipping peerOrgScopeCheck.
func (s *Server) requirePanelRoute(next http.HandlerFunc) http.HandlerFunc {
	return s.requirePanelPrincipal(func(w http.ResponseWriter, r *http.Request) {
		if peerID := devicePeerIDFromPath(r); peerID != "" {
			if !s.peerOrgScopeCheck(w, r, peerID) {
				return
			}
		}
		next(w, r)
	})
}

func devicePeerIDFromPath(r *http.Request) string {
	path := r.URL.Path
	switch {
	case strings.HasPrefix(path, "/api/peers/"):
		return strings.TrimSpace(r.PathValue("id"))
	case strings.HasPrefix(path, "/api/cdap/devices/"):
		return strings.TrimSpace(r.PathValue("id"))
	case strings.HasPrefix(path, "/api/mesh/devices/"):
		return strings.TrimSpace(r.PathValue("id"))
	case strings.HasPrefix(path, "/api/bd/mgmt/"):
		return strings.TrimSpace(r.PathValue("device_id"))
	case strings.HasPrefix(path, "/api/browser-agents/devices/"):
		return strings.TrimSpace(r.PathValue("id"))
	case strings.HasPrefix(path, "/api/betterrdp/devices/"):
		return strings.TrimSpace(r.PathValue("id"))
	default:
		return ""
	}
}

// requirePeerScope wraps a device handler that carries the device ID in one of
// the standard path parameters.
func (s *Server) requirePeerScope(handler http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		peerID := firstPathValue(r, "id", "device_id", "peerId", "deviceId")
		if peerID == "" {
			handler(w, r)
			return
		}
		if !s.peerOrgScopeCheck(w, r, peerID) {
			return
		}
		handler(w, r)
	}
}

func firstPathValue(r *http.Request, names ...string) string {
	for _, name := range names {
		if v := strings.TrimSpace(r.PathValue(name)); v != "" {
			return v
		}
	}
	return ""
}
