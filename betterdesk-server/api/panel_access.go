package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"

	"github.com/unitronix/betterdesk-server/auth"
	"github.com/unitronix/betterdesk-server/db"
	"github.com/unitronix/betterdesk-server/routereg"
)

func (s *Server) requirePanelPrincipal(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !auth.IsPanelAccountRole(getRoleFromCtx(r)) {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "This account cannot access the operator console"})
			return
		}
		next(w, r)
	}
}

func (s *Server) registerPanelAccessRoutes(rs *routereg.Set) {
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/panel/access/migration", "perm:user.edit", s.requirePermission(auth.PermUserEdit, s.handleAccountMigrationSummary))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/panel/access/effective", "none", s.handlePanelAccessEffective)
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/panel/access/users/{id}", "perm:user.view", s.requirePermission(auth.PermUserView, s.handlePanelUserAccessGet))
	rs.Add(routereg.ClassAdmin, routereg.AudOperator, "PUT /api/panel/access/users/{id}", "panel-admin", s.requirePanelAdmin(s.handlePanelUserAccessPut))
}

func (s *Server) handleAccountMigrationSummary(w http.ResponseWriter, r *http.Request) {
	store, ok := s.db.(db.PanelAccessStore)
	if !ok {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "Migration summary unavailable"})
		return
	}
	summary, err := store.GetAccountMigrationSummary()
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "Migration summary unavailable"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"success": true, "data": summary})
}

func (s *Server) userPanelAccess(user *db.User) (map[string]int, []db.PanelAccessPolicy, error) {
	store, ok := s.db.(db.PanelAccessStore)
	if !ok {
		return nil, nil, fmt.Errorf("panel access storage is unavailable")
	}
	policies, err := store.GetPanelAccessPolicies("user", db.UserPolicyID(user))
	if err != nil {
		return nil, nil, err
	}
	return db.UserSectionLevels(user, policies), policies, nil
}

func (s *Server) userPanelPermission(r *http.Request, permission string) (bool, error) {
	if getOrgIDFromCtx(r) != "" {
		return false, nil
	}
	user, err := s.db.GetUser(getUsernameFromCtx(r))
	if err != nil {
		return false, err
	}
	if user == nil || user.Role != auth.RoleUser {
		return false, nil
	}
	levels, _, err := s.userPanelAccess(user)
	if err != nil {
		return false, err
	}
	section := auth.SectionForRequest(r.URL.Path, permission)
	writeRequest := r.Method != http.MethodGet && r.Method != http.MethodHead && r.Method != http.MethodOptions
	writeRequest = writeRequest || r.Header.Get("Upgrade") != ""
	return auth.SectionAllowsPermission(section, permission, levels[section], writeRequest), nil
}

func panelPermissions(levels map[string]int) map[string]bool {
	permissions := map[string]bool{}
	for _, area := range auth.PanelSections {
		for _, permission := range auth.AllPermissions {
			if auth.SectionAllowsPermission(area.Key, permission, levels[area.Key], false) {
				permissions[permission] = true
			}
		}
	}
	return permissions
}

func (s *Server) panelAccessPayload(user *db.User) (map[string]any, error) {
	levels, raw, err := s.userPanelAccess(user)
	if err != nil {
		return nil, err
	}
	sections := map[string]any{}
	for _, area := range auth.PanelSections {
		level := []string{"none", "read", "write"}[levels[area.Key]]
		sections[area.Key] = map[string]any{"access": level, "source": "user", "role_ceiling": "write"}
	}
	return map[string]any{
		"subject_type": "user", "subject_id": db.UserPolicyID(user), "sections": sections,
		"raw_sections": raw, "permissions": panelPermissions(levels), "features": map[string]any{}, "groups": []any{},
	}, nil
}

func (s *Server) handlePanelAccessEffective(w http.ResponseWriter, r *http.Request) {
	if !auth.IsPanelAccountRole(getRoleFromCtx(r)) || getOrgIDFromCtx(r) != "" {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "This account cannot access the operator console"})
		return
	}
	username := getUsernameFromCtx(r)
	if target := r.URL.Query().Get("username"); target != "" {
		if target != username && !auth.IsSuperAdminRole(getRoleFromCtx(r)) {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "Cannot read another account's access policy"})
			return
		}
		username = target
	}
	user, err := s.db.GetUser(username)
	if err != nil || user == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "User not found"})
		return
	}
	payload, err := s.panelAccessPayload(user)
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "Panel access policy unavailable"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"success": true, "data": payload})
}

func (s *Server) panelAccessTarget(w http.ResponseWriter, r *http.Request) (*db.User, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id < 1 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Invalid user ID"})
		return nil, false
	}
	user, err := s.db.GetUserByID(id)
	if err != nil || user == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "User not found"})
		return nil, false
	}
	return user, true
}

func (s *Server) handlePanelUserAccessGet(w http.ResponseWriter, r *http.Request) {
	user, ok := s.panelAccessTarget(w, r)
	if !ok {
		return
	}
	payload, err := s.panelAccessPayload(user)
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "Panel access policy unavailable"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"success": true, "data": map[string]any{
		"user_id": user.ID, "sections": payload["raw_sections"], "features": []any{}, "effective": payload,
	}})
}

func (s *Server) handlePanelUserAccessPut(w http.ResponseWriter, r *http.Request) {
	user, ok := s.panelAccessTarget(w, r)
	if !ok {
		return
	}
	if user.Role != auth.RoleUser {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Only User accounts have configurable panel access"})
		return
	}
	var body struct {
		Sections []db.PanelAccessPolicy `json:"sections"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 65536)
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Invalid access policy"})
		return
	}
	known := map[string]bool{}
	for _, area := range auth.PanelSections {
		known[area.Key] = true
		known["group:"+area.Group] = true
	}
	seen := map[string]bool{}
	for _, policy := range body.Sections {
		if !known[policy.ResourceKey] || seen[policy.ResourceKey] || (policy.AccessLevel != "none" && policy.AccessLevel != "read" && policy.AccessLevel != "write") {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Invalid access policy"})
			return
		}
		seen[policy.ResourceKey] = true
	}
	store, ok := s.db.(db.PanelAccessStore)
	if !ok {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "Panel access storage is unavailable"})
		return
	}
	if err := store.SetPanelAccessPolicies("user", db.UserPolicyID(user), body.Sections); err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "Could not save access policy"})
		return
	}
	if s.auditLog != nil {
		s.auditLog.Log("user_access_policy_updated", s.remoteIP(r), getUsernameFromCtx(r), map[string]string{"user_id": db.UserPolicyID(user)})
	}
	s.handlePanelUserAccessGet(w, r)
}
