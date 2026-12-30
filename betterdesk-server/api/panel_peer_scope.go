package api

// Panel device-scope ACL.
//
// The browser client moved back to the Node console, but the scope rule is
// still needed by the Go API: an org-scoped operator must not read a device
// outside their visible peer set, whatever endpoint asks.

import (
	"net/http"

	"github.com/unitronix/betterdesk-server/auth"
	"github.com/unitronix/betterdesk-server/db"
)

// remotePeerInScope applies the panel device-scope ACL. Administrators see
// every device; other roles are limited to the visible peer set.
func (s *Server) remotePeerInScope(r *http.Request, user *db.User, username, peerID string) bool {
	if user == nil || auth.IsSuperAdminRole(user.Role) ||
		user.Role == auth.RoleGlobalAdmin || user.Role == auth.RoleServerAdmin {
		return true
	}
	aclUser := s.rustDeskUserForGroups(r, username, user.Role)
	peerByID, _ := s.loadRustDeskPeerByID(r, username, user.Role)
	visible := s.rustDeskVisiblePeerSet(aclUser, user.Role, peerByID)
	if visible == nil {
		return true
	}
	return visible[peerID]
}
