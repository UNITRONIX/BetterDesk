package api

// Panel viewer resolution for the Go-hosted console.
//
// The page layer draws its navigation and its permission-gated controls from a
// web.Viewer. The session store and the effective permission set belong to this
// package, so the console receives them through this callback instead of
// keeping a second copy of the RBAC vocabulary.

import (
	"log"
	"net/http"

	"github.com/unitronix/betterdesk-server/auth"
	"github.com/unitronix/betterdesk-server/web"
)

// PanelViewer resolves the browser session on a console page request.
// It returns false when there is no live session, the account was deleted, or
// the principal is a device credential.
func (s *Server) PanelViewer(r *http.Request) (*web.Viewer, bool) {
	_, session, ok := s.browserSessionFromRequest(r)
	if !ok || s.db == nil {
		return nil, false
	}
	user, err := s.db.GetUser(session.Username)
	if err != nil || user == nil {
		s.browserSessions.delete(session.ID)
		return nil, false
	}
	if !auth.IsPanelAccountRole(user.Role) {
		return nil, false
	}
	s.browserSessions.touch(session.ID)

	permissions := map[string]bool{}
	var sectionAccess map[string]int
	if user.Role == auth.RoleUser {
		levels, _, err := s.userPanelAccess(user)
		if err != nil {
			return nil, false
		}
		ceiling, err := s.panelRoleCeiling(user.Role)
		if err != nil {
			return nil, false
		}
		for key, level := range levels {
			if level > ceiling[key] {
				levels[key] = ceiling[key]
			}
		}
		sectionAccess = levels
		permissions = panelPermissions(levels)
	} else if auth.IsSuperAdminRole(user.Role) {
		for _, permission := range auth.AllPermissions {
			permissions[permission] = true
		}
	} else {
		for permission, granted := range auth.DefaultRolePermissions[user.Role] {
			if granted {
				permissions[permission] = true
			}
		}
		if overrides, err := s.db.ListRolePermissions(user.Role); err == nil {
			for _, override := range overrides {
				if override != nil {
					permissions[override.Permission] = override.Granted
				}
			}
		} else {
			log.Printf("[console-web] permission overrides for role %q: %v", user.Role, err)
		}
		if auth.IsProRole(user.Role) {
			for permission := range permissions {
				if auth.ProRoleBlocksPermission(permission) {
					delete(permissions, permission)
				}
			}
		}
	}

	sectionRead := make(map[string]string, len(panelSectionCatalog))
	for _, section := range panelSectionCatalog {
		sectionRead[section.Key] = section.ReadPermission
	}

	return &web.Viewer{
		Username:      user.Username,
		Role:          user.Role,
		Permissions:   permissions,
		SectionRead:   sectionRead,
		SectionAccess: sectionAccess,
	}, true
}
