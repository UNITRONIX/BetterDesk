package api

// Panel strategy endpoints: the console's own view of access-control
// strategies, plus the pickers its edit and assign dialogs need.
//
// The RustDesk client surface (/api/strategies, /api/user-groups) stays where it
// is: those routes are frozen for the Flutter client and answer with the
// {data,total} envelope it expects. The console needs a different shape — a
// {groups,strategies} envelope, a PATCH update and a display-refs detail — so it
// gets its own /api/panel/* routes instead of a second meaning bolted onto the
// client ones.
//
// Routes (mounted with requirePermission wrappers):
//
//	GET    /api/panel/strategies              list strategies
//	POST   /api/panel/strategies              create a strategy
//	PATCH  /api/panel/strategies/{guid}       update a strategy
//	GET    /api/panel/strategies/{guid}       strategy + resolved assignments
//	POST   /api/panel/strategies/{guid}/assign  assign to peers/users/groups
//	POST   /api/panel/strategies/unassign     clear direct assignments
//	DELETE /api/panel/strategies/{guid}       delete a strategy
//	GET    /api/panel/user-groups             user groups for the pickers

import (
	"encoding/json"
	"net/http"
	"regexp"
	"strings"

	"github.com/unitronix/betterdesk-server/auth"
	"github.com/unitronix/betterdesk-server/db"
	"github.com/unitronix/betterdesk-server/routereg"
)

// strategyGUIDPattern mirrors the Node console's isValidGroupGuid: a strategy
// GUID is a client-chosen identifier, so it is validated before it reaches a
// query rather than trusted because it arrived in a path segment.
var strategyGUIDPattern = regexp.MustCompile(`^[A-Za-z0-9_.:-]{1,80}$`)

// strategyPermissionKeys is the RustDesk advanced-setting vocabulary a strategy
// may carry. It mirrors rustDeskStrategyOptionKeys and the Node console's
// RUSTDESK_STRATEGY_PERM_KEYS; the console renders one control per entry.
var strategyPermissionKeys = []string{
	"enable-file-transfer",
	"disable-clipboard",
	"enable-clipboard",
	"enable-audio",
	"enable-tunnel",
	"enable-camera",
	"enable-remote-restart",
	"enable-block-input",
}

// panelStrategyView is the JSON shape the console renders. It is the client
// shape plus permission_keys, so the page never has to hard-code the vocabulary.
type panelStrategyView struct {
	ID              int64          `json:"id"`
	GUID            string         `json:"guid"`
	Name            string         `json:"name"`
	UserGroupGUID   string         `json:"user_group_guid"`
	DeviceGroupGUID string         `json:"device_group_guid"`
	Enabled         bool           `json:"enabled"`
	Permissions     map[string]any `json:"permissions"`
	PermissionKeys  []string       `json:"permission_keys"`
	CreatedAt       string         `json:"created_at"`
	UpdatedAt       string         `json:"updated_at"`
}

func panelStrategyViewOf(st *db.Strategy) panelStrategyView {
	perms := map[string]any{}
	if st.Permissions != "" {
		_ = json.Unmarshal([]byte(st.Permissions), &perms)
	}
	return panelStrategyView{
		ID:              st.ID,
		GUID:            st.GUID,
		Name:            st.Name,
		UserGroupGUID:   st.UserGroupGUID,
		DeviceGroupGUID: st.DeviceGroupGUID,
		Enabled:         st.Enabled,
		Permissions:     perms,
		PermissionKeys:  strategyPermissionKeys,
		CreatedAt:       st.CreatedAt,
		UpdatedAt:       st.UpdatedAt,
	}
}

// panelStrategyBody is the create/update payload. Permissions arrives as raw
// JSON so a malformed object is rejected instead of silently dropped.
type panelStrategyBody struct {
	Name            string          `json:"name"`
	UserGroupGUID   string          `json:"user_group_guid"`
	DeviceGroupGUID string          `json:"device_group_guid"`
	Enabled         *bool           `json:"enabled"`
	Permissions     json.RawMessage `json:"permissions"`
}

// handlePanelStrategiesList lists every strategy.
// Route: GET /api/panel/strategies
func (s *Server) handlePanelStrategiesList(w http.ResponseWriter, r *http.Request) {
	rows, err := s.db.ListStrategies()
	if err != nil {
		writeInternalError(w, err, "ListStrategies")
		return
	}
	out := make([]panelStrategyView, 0, len(rows))
	for _, st := range rows {
		out = append(out, panelStrategyViewOf(st))
	}
	writeJSON(w, http.StatusOK, map[string]any{"strategies": out, "total": len(out)})
}

// handlePanelStrategiesCreate creates a strategy.
// Route: POST /api/panel/strategies
func (s *Server) handlePanelStrategiesCreate(w http.ResponseWriter, r *http.Request) {
	body, ok := decodePanelStrategyBody(w, r)
	if !ok {
		return
	}
	enabled := true
	if body.Enabled != nil {
		enabled = *body.Enabled
	}
	perms, err := normalizeRustDeskStrategyPermissions(body.Permissions)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid strategy permissions"})
		return
	}
	st := &db.Strategy{
		Name:            body.Name,
		UserGroupGUID:   body.UserGroupGUID,
		DeviceGroupGUID: body.DeviceGroupGUID,
		Enabled:         enabled,
		Permissions:     perms,
	}
	if err := s.db.CreateStrategy(st); err != nil {
		writeInternalError(w, err, "CreateStrategy")
		return
	}
	if s.auditLog != nil {
		s.auditLog.Log("strategy_created", s.remoteIP(r), st.GUID, map[string]string{"name": st.Name})
	}
	writeJSON(w, http.StatusOK, map[string]any{"strategy": panelStrategyViewOf(st)})
}

// handlePanelStrategiesUpdate updates a strategy in place.
// Route: PATCH /api/panel/strategies/{guid}
func (s *Server) handlePanelStrategiesUpdate(w http.ResponseWriter, r *http.Request) {
	guid, ok := panelStrategyGUID(w, r)
	if !ok {
		return
	}
	existing, err := s.db.GetStrategy(guid)
	if err != nil {
		writeInternalError(w, err, "GetStrategy")
		return
	}
	if existing == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "strategy not found"})
		return
	}
	body, ok := decodePanelStrategyBody(w, r)
	if !ok {
		return
	}
	enabled := existing.Enabled
	if body.Enabled != nil {
		enabled = *body.Enabled
	}
	perms := existing.Permissions
	if len(body.Permissions) > 0 {
		normalized, err := normalizeRustDeskStrategyPermissions(body.Permissions)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid strategy permissions"})
			return
		}
		perms = normalized
	}
	updated := &db.Strategy{
		Name:            body.Name,
		UserGroupGUID:   body.UserGroupGUID,
		DeviceGroupGUID: body.DeviceGroupGUID,
		Enabled:         enabled,
		Permissions:     perms,
	}
	if err := s.db.UpdateStrategy(guid, updated); err != nil {
		writeInternalError(w, err, "UpdateStrategy")
		return
	}
	saved, err := s.db.GetStrategy(guid)
	if err != nil {
		writeInternalError(w, err, "GetStrategy")
		return
	}
	if s.auditLog != nil {
		s.auditLog.Log("strategy_updated", s.remoteIP(r), guid, map[string]string{"name": updated.Name})
	}
	writeJSON(w, http.StatusOK, map[string]any{"strategy": panelStrategyViewOf(saved)})
}

// handlePanelStrategiesGet returns one strategy with its assignments resolved to
// the identifiers the console renders.
// Route: GET /api/panel/strategies/{guid}
func (s *Server) handlePanelStrategiesGet(w http.ResponseWriter, r *http.Request) {
	guid, ok := panelStrategyGUID(w, r)
	if !ok {
		return
	}
	st, err := s.db.GetStrategy(guid)
	if err != nil {
		writeInternalError(w, err, "GetStrategy")
		return
	}
	if st == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "strategy not found"})
		return
	}
	refs, err := s.db.GetStrategyAssignmentDisplayRefs(guid)
	if err != nil {
		writeInternalError(w, err, "GetStrategyAssignmentDisplayRefs")
		return
	}
	view := panelStrategyViewOf(st)
	writeJSON(w, http.StatusOK, map[string]any{
		"strategy": map[string]any{
			"id":                 view.ID,
			"guid":               view.GUID,
			"name":               view.Name,
			"user_group_guid":    view.UserGroupGUID,
			"device_group_guid":  view.DeviceGroupGUID,
			"enabled":            view.Enabled,
			"permissions":        view.Permissions,
			"permission_keys":    view.PermissionKeys,
			"created_at":         view.CreatedAt,
			"updated_at":         view.UpdatedAt,
			"peer_count":         refs.PeerCount,
			"user_count":         refs.UserCount,
			"device_group_count": refs.DeviceGroupCount,
			"peer_ids":           refs.PeerIDs,
			"user_names":         refs.UserNames,
			"group_guids":        refs.GroupGUIDs,
		},
	})
}

// handlePanelStrategiesAssign assigns a strategy to peers, users and device
// groups. An empty strategy GUID clears the direct assignment instead.
// Route: POST /api/panel/strategies/{guid}/assign
func (s *Server) handlePanelStrategiesAssign(w http.ResponseWriter, r *http.Request) {
	guid, ok := panelStrategyGUID(w, r)
	if !ok {
		return
	}
	if existing, err := s.db.GetStrategy(guid); err != nil {
		writeInternalError(w, err, "GetStrategy")
		return
	} else if existing == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "strategy not found"})
		return
	}
	s.applyStrategyAssignment(w, r, guid)
}

// handlePanelStrategiesUnassign clears the direct assignment of the listed
// targets, leaving them on their group policy.
// Route: POST /api/panel/strategies/unassign
func (s *Server) handlePanelStrategiesUnassign(w http.ResponseWriter, r *http.Request) {
	s.applyStrategyAssignment(w, r, "")
}

// applyStrategyAssignment resolves the target references and writes the
// assignment. An empty strategyGUID unassigns.
func (s *Server) applyStrategyAssignment(w http.ResponseWriter, r *http.Request, strategyGUID string) {
	var body struct {
		Peers  []string `json:"peers"`
		Users  []string `json:"users"`
		Groups []string `json:"groups"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON"})
		return
	}
	if len(body.Peers) == 0 && len(body.Users) == 0 && len(body.Groups) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "at least one target is required"})
		return
	}
	peerKeys, err := resolveStrategyRefs(s.db.ResolvePeerAssignmentKey, body.Peers, "peer")
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	userKeys, err := resolveStrategyRefs(s.db.ResolveUserAssignmentKey, body.Users, "user")
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	groupKeys, err := resolveStrategyRefs(s.db.ResolveDeviceGroupAssignmentKey, body.Groups, "device group")
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if err := s.db.AssignStrategy(strategyGUID, peerKeys, userKeys, groupKeys); err != nil {
		if strings.Contains(err.Error(), "not found") {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
		writeInternalError(w, err, "AssignStrategy")
		return
	}
	if s.auditLog != nil {
		s.auditLog.Log("strategy_assigned", s.remoteIP(r), strategyGUID, map[string]string{
			"peers":  strings.Join(peerKeys, ","),
			"users":  strings.Join(userKeys, ","),
			"groups": strings.Join(groupKeys, ","),
		})
	}
	summary, err := s.db.GetStrategyAssignmentSummary(strategyGUID)
	if err != nil {
		writeInternalError(w, err, "GetStrategyAssignmentSummary")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"summary": summary})
}

// handlePanelStrategiesDelete removes a strategy.
// Route: DELETE /api/panel/strategies/{guid}
func (s *Server) handlePanelStrategiesDelete(w http.ResponseWriter, r *http.Request) {
	guid, ok := panelStrategyGUID(w, r)
	if !ok {
		return
	}
	existing, err := s.db.GetStrategy(guid)
	if err != nil {
		writeInternalError(w, err, "GetStrategy")
		return
	}
	if existing == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "strategy not found"})
		return
	}
	if err := s.db.DeleteStrategy(guid); err != nil {
		writeInternalError(w, err, "DeleteStrategy")
		return
	}
	if s.auditLog != nil {
		s.auditLog.Log("strategy_deleted", s.remoteIP(r), guid, map[string]string{"name": existing.Name})
	}
	writeJSON(w, http.StatusOK, map[string]any{"guid": guid, "deleted": true})
}

// handlePanelUserGroupsList lists user groups for the strategy pickers.
// Route: GET /api/panel/user-groups
func (s *Server) handlePanelUserGroupsList(w http.ResponseWriter, r *http.Request) {
	rows, err := s.db.ListUserGroups()
	if err != nil {
		writeInternalError(w, err, "ListUserGroups")
		return
	}
	if rows == nil {
		rows = []*db.UserGroup{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"groups": rows, "total": len(rows)})
}

// panelStrategyGUID validates the {guid} path value.
func panelStrategyGUID(w http.ResponseWriter, r *http.Request) (string, bool) {
	guid := strings.TrimSpace(r.PathValue("guid"))
	if !strategyGUIDPattern.MatchString(guid) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid strategy identifier"})
		return "", false
	}
	return guid, true
}

// decodePanelStrategyBody reads and validates the create/update payload.
func decodePanelStrategyBody(w http.ResponseWriter, r *http.Request) (panelStrategyBody, bool) {
	var body panelStrategyBody
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON"})
		return body, false
	}
	body.Name = truncStr(strings.TrimSpace(body.Name), maxHostnameLen)
	if body.Name == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "name is required"})
		return body, false
	}
	body.UserGroupGUID = truncStr(strings.TrimSpace(body.UserGroupGUID), maxIDLen)
	body.DeviceGroupGUID = truncStr(strings.TrimSpace(body.DeviceGroupGUID), maxIDLen)
	return body, true
}

// registerPanelStrategyRoutes mounts the console's strategy surface. Reads need
// device.view, writes need device.edit, matching the Node console's guards.
func (s *Server) registerPanelStrategyRoutes(rs *routereg.Set) {
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/panel/strategies", "perm:device.view", s.requirePermission(auth.PermDeviceView, s.handlePanelStrategiesList))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "POST /api/panel/strategies", "perm:device.edit", s.requirePermission(auth.PermDeviceEdit, s.handlePanelStrategiesCreate))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/panel/strategies/{guid}", "perm:device.view", s.requirePermission(auth.PermDeviceView, s.handlePanelStrategiesGet))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "PATCH /api/panel/strategies/{guid}", "perm:device.edit", s.requirePermission(auth.PermDeviceEdit, s.handlePanelStrategiesUpdate))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "DELETE /api/panel/strategies/{guid}", "perm:device.edit", s.requirePermission(auth.PermDeviceEdit, s.handlePanelStrategiesDelete))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "POST /api/panel/strategies/{guid}/assign", "perm:device.edit", s.requirePermission(auth.PermDeviceEdit, s.handlePanelStrategiesAssign))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "POST /api/panel/strategies/unassign", "perm:device.edit", s.requirePermission(auth.PermDeviceEdit, s.handlePanelStrategiesUnassign))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/panel/user-groups", "perm:device.view", s.requirePermission(auth.PermDeviceView, s.handlePanelUserGroupsList))
}
