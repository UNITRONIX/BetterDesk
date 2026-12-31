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
	"github.com/unitronix/betterdesk-server/db"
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

	viewer := &web.Viewer{
		Username:      user.Username,
		Role:          user.Role,
		Permissions:   permissions,
		SectionRead:   sectionRead,
		SectionAccess: sectionAccess,
	}

	// Navigation state: per-account hidden tabs, solid unconfigured markers and
	// the one-time upgrade notice. Each lookup is advisory; a storage error
	// leaves the sidebar on its safe defaults instead of failing the page.
	if unconfigured := s.deploymentUnconfiguredPages(); len(unconfigured) > 0 {
		viewer.UnconfiguredPages = unconfigured
	}
	if store, ok := s.deploymentStore(); ok {
		if pages, err := store.ListPanelNavPrefs(user.ID); err == nil && len(pages) > 0 {
			hidden := make(map[string]bool, len(pages))
			for _, page := range pages {
				hidden[page] = true
			}
			viewer.HiddenPages = hidden
		} else if err != nil {
			log.Printf("[console-web] nav prefs for %q: %v", user.Username, err)
		}
		acks, acksErr := store.ListPanelNoticeAcks(user.ID)
		if acksErr != nil {
			log.Printf("[console-web] notice acks for %q: %v", user.Username, acksErr)
		}
		if viewer.HasSection("settings") {
			viewer.FirstStart = s.firstStartStateFor(user, store, acks)
		}
		if viewer.HasSection("settings") && s.deploymentNoticeApplies() {
			if acksErr == nil && s.deploymentNoticeVisibleFor(user.ID, acks) {
				if notice, found := lookupDeploymentNotice(deploymentNoticeDeploymentCenterV1); found {
					viewer.Notice = &web.ConsoleNotice{
						Key:       notice.Key,
						TitleKey:  notice.TitleKey,
						BodyKey:   notice.BodyKey,
						ActionKey: notice.ActionKey,
						Href:      "/deployment",
					}
				}
			}
		}
	}

	return viewer, true
}

// firstStartStateFor derives the dashboard card and auto-open flags for one
// account. Completion is per instance; the snooze flag is per account.
func (s *Server) firstStartStateFor(user *db.User, store db.DeploymentStore, acks []string) *web.FirstStartState {
	completed := false
	if completion, err := store.GetDeploymentWizardCompletion("first-start"); err == nil && completion != nil {
		completed = true
	}
	snoozed := false
	for _, key := range acks {
		if key == deploymentFirstStartSnoozeKey {
			snoozed = true
			break
		}
	}
	fresh := s.deploymentInstanceIsFresh()
	return &web.FirstStartState{
		Visible:   !completed && (fresh || snoozed),
		Fresh:     fresh,
		Completed: completed,
		Snoozed:   snoozed,
		AutoOpen:  fresh && !completed && !snoozed && user != nil && auth.IsSuperAdminRole(user.Role),
	}
}
