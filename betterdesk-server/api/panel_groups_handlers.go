package api

// Panel grouping endpoints: device groups, their membership and ACL, folders,
// and per-user device grants.
//
// These are the write side of what the RustDesk client reads through
// /api/device-group/accessible and /api/peers/list. Until stage P2 of
// docs/important/console-backend-strangler.md the Node console owned the
// writes; Go now owns both, so the panel and the client can never disagree
// about who sees which device.
//
// Routes (mounted with requirePanelAdmin / requirePermission wrappers):
//
//	GET    /api/panel/device-groups                    list groups with ACL + count
//	POST   /api/panel/device-groups                    create or update a group
//	DELETE /api/panel/device-groups/{guid}             delete a group
//	GET    /api/panel/device-groups/{guid}/peers       membership
//	PUT    /api/panel/device-groups/{guid}/peers       replace membership
//	GET    /api/panel/device-groups/{guid}/acl         ACL
//	PUT    /api/panel/device-groups/{guid}/acl         replace ACL
//	GET    /api/panel/folders                          list folders
//	POST   /api/panel/folders                          create a folder
//	PUT    /api/panel/folders/{id}                     update a folder
//	DELETE /api/panel/folders/{id}                     delete a folder
//	PUT    /api/panel/devices/{id}/folder              assign / clear a folder
//	GET    /api/panel/users/{id}/grants                direct device grants
//	PUT    /api/panel/users/{id}/grants                replace direct grants

import (
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"github.com/unitronix/betterdesk-server/auth"
	"github.com/unitronix/betterdesk-server/db"
	"github.com/unitronix/betterdesk-server/routereg"
)

// panelGroupStore returns the write store for the active database.
func (s *Server) panelGroupStore() (db.PanelGroupStore, error) {
	store, ok := s.db.(db.PanelGroupStore)
	if !ok {
		return nil, fmt.Errorf("the selected database does not support panel grouping")
	}
	return store, nil
}

// requirePanelGroupStore answers 503 (not 500) when the database cannot store
// panel grouping, so the console can fall back to its own writer during a
// staged rollout instead of showing a crash.
func (s *Server) requirePanelGroupStore(w http.ResponseWriter) (db.PanelGroupStore, bool) {
	store, err := s.panelGroupStore()
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": err.Error()})
		return nil, false
	}
	return store, true
}

// folderMirrorGroupGUID is the only client-chosen GUID the save endpoint
// creates on demand: a folder's access scope is written to its reserved
// folder_<id> shadow group right after the folder exists, so that save must
// upsert instead of 404. Every other unknown GUID is still rejected.
var folderMirrorGroupGUID = regexp.MustCompile(`^folder_[0-9]{1,18}$`)

// panelGroupView is the JSON shape the console renders.
type panelGroupView struct {
	GUID          string   `json:"guid"`
	Name          string   `json:"name"`
	Note          string   `json:"note"`
	TeamID        string   `json:"team_id"`
	SourceType    string   `json:"source_type"`
	TagFilter     string   `json:"tag_filter"`
	MemberCount   int      `json:"member_count"`
	AllowedUsers  []string `json:"allowed_users"`
	AllowedGroups []string `json:"allowed_groups"`
}

func (s *Server) handlePanelDeviceGroupsList(w http.ResponseWriter, r *http.Request) {
	store, ok := s.requirePanelGroupStore(w)
	if !ok {
		return
	}
	groups, err := s.db.ListDeviceGroups()
	if err != nil {
		writeInternalError(w, err, "ListDeviceGroups")
		return
	}
	out := make([]panelGroupView, 0, len(groups))
	for _, g := range groups {
		view := panelGroupView{
			GUID:          g.GUID,
			Name:          g.Name,
			Note:          g.Note,
			TeamID:        g.TeamID,
			SourceType:    g.SourceType,
			TagFilter:     g.TagFilter,
			AllowedUsers:  []string{},
			AllowedGroups: []string{},
		}
		if peers, err := store.ListDeviceGroupPeerIDs(g.GUID); err == nil {
			view.MemberCount = len(peers)
		}
		if acl, err := store.GetDeviceGroupACL(g.GUID); err == nil && acl != nil {
			view.AllowedUsers = acl.AllowedUsers
			view.AllowedGroups = acl.AllowedUserGroups
		}
		out = append(out, view)
	}
	writeJSON(w, http.StatusOK, map[string]any{"groups": out, "total": len(out)})
}

type panelGroupBody struct {
	GUID          string   `json:"guid"`
	Name          string   `json:"name"`
	Note          string   `json:"note"`
	TeamID        string   `json:"team_id"`
	SourceType    string   `json:"source_type"`
	TagFilter     string   `json:"tag_filter"`
	AllowedUsers  []string `json:"allowed_users"`
	AllowedGroups []string `json:"allowed_groups"`
	// The console's form also accepts a single comma-separated string.
	AllowedUsersRaw  string `json:"allowed_users_csv"`
	AllowedGroupsRaw string `json:"allowed_groups_csv"`
}

// handlePanelDeviceGroupsSave creates or updates a group and its ACL.
func (s *Server) handlePanelDeviceGroupsSave(w http.ResponseWriter, r *http.Request) {
	store, ok := s.requirePanelGroupStore(w)
	if !ok {
		return
	}
	var body panelGroupBody
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON"})
		return
	}
	body.GUID = strings.TrimSpace(body.GUID)
	body.Name = strings.TrimSpace(body.Name)
	if body.Name == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "name is required"})
		return
	}
	if len(body.Name) > 80 {
		body.Name = body.Name[:80]
	}
	sourceType := "manual"
	if body.SourceType == "tag" {
		sourceType = "tag"
	}
	tagFilter := ""
	if sourceType == "tag" {
		tagFilter = truncStr(strings.TrimSpace(body.TagFilter), 50)
	}
	note := truncStr(body.Note, 512)
	teamID := truncStr(strings.TrimSpace(body.TeamID), 64)

	companyStore, _ := s.db.(db.CompanyGroupStore)
	var existing *db.DeviceGroup
	var companyGroup *db.CompanyGroup
	if body.GUID != "" {
		var err error
		existing, err = s.db.GetDeviceGroup(body.GUID)
		if err != nil {
			writeInternalError(w, err, "GetDeviceGroup")
			return
		}
		if companyStore != nil && existing != nil {
			companyGroup, err = companyStore.GetCompanyGroup(body.GUID)
			if err != nil {
				writeInternalError(w, err, "GetCompanyGroup")
				return
			}
		}
		if companyGroup != nil || (existing != nil && existing.SourceType == "company") {
			// A company group keeps its source type and organization binding;
			// the generic group form may rename it but not convert it.
			sourceType = "company"
			tagFilter = ""
			if existing != nil {
				teamID = existing.TeamID
			}
		}
	}

	var created bool
	if body.GUID == "" {
		g := &db.DeviceGroup{
			Name:       body.Name,
			Note:       note,
			TeamID:     teamID,
			SourceType: sourceType,
			TagFilter:  tagFilter,
		}
		if err := s.db.CreateDeviceGroup(g); err != nil {
			writeInternalError(w, err, "CreateDeviceGroup")
			return
		}
		body.GUID = g.GUID
		created = true
	} else {
		switch {
		case existing == nil && folderMirrorGroupGUID.MatchString(body.GUID):
			g := &db.DeviceGroup{
				GUID:       body.GUID,
				Name:       body.Name,
				Note:       note,
				TeamID:     teamID,
				SourceType: sourceType,
				TagFilter:  tagFilter,
			}
			if err := s.db.CreateDeviceGroup(g); err != nil {
				writeInternalError(w, err, "CreateDeviceGroup")
				return
			}
			created = true
		case existing == nil:
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "group not found"})
			return
		default:
			update := &db.DeviceGroup{
				GUID:       body.GUID,
				Name:       body.Name,
				Note:       note,
				TeamID:     teamID,
				SourceType: sourceType,
				TagFilter:  tagFilter,
			}
			if err := s.db.UpdateDeviceGroup(body.GUID, update); err != nil {
				writeInternalError(w, err, "UpdateDeviceGroup")
				return
			}
		}
	}
	if companyGroup != nil && companyStore != nil {
		synced := *companyGroup
		synced.Name = body.Name
		synced.Note = note
		if err := companyStore.UpdateCompanyGroup(&synced); err != nil {
			writeInternalError(w, err, "UpdateCompanyGroup")
			return
		}
	}

	// The form may send either arrays or one comma-separated field.
	users := body.AllowedUsers
	if len(users) == 0 && body.AllowedUsersRaw != "" {
		users = strings.Split(body.AllowedUsersRaw, ",")
	}
	groups := body.AllowedGroups
	if len(groups) == 0 && body.AllowedGroupsRaw != "" {
		groups = strings.Split(body.AllowedGroupsRaw, ",")
	}
	if err := store.SetDeviceGroupACL(body.GUID, &db.DeviceGroupACL{
		AllowedUsers:      users,
		AllowedUserGroups: groups,
	}); err != nil {
		writeInternalError(w, err, "SetDeviceGroupACL")
		return
	}

	if s.auditLog != nil {
		s.auditLog.Log("device_group_saved", s.remoteIP(r), body.GUID, map[string]string{
			"name":        body.Name,
			"source_type": sourceType,
			"created":     strconv.FormatBool(created),
		})
	}

	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}
	writeJSON(w, status, map[string]any{
		"guid":           body.GUID,
		"name":           body.Name,
		"source_type":    sourceType,
		"tag_filter":     tagFilter,
		"allowed_users":  dedupe(users),
		"allowed_groups": dedupe(groups),
		"created":        created,
	})
}

func (s *Server) handlePanelDeviceGroupsDelete(w http.ResponseWriter, r *http.Request) {
	guid := strings.TrimSpace(r.PathValue("guid"))
	if guid == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "guid is required"})
		return
	}
	existing, err := s.db.GetDeviceGroup(guid)
	if err != nil {
		writeInternalError(w, err, "GetDeviceGroup")
		return
	}
	if existing == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "group not found"})
		return
	}
	if companyStore, ok := s.db.(db.CompanyGroupStore); ok {
		if companyGroup, err := companyStore.GetCompanyGroup(guid); err != nil {
			writeInternalError(w, err, "GetCompanyGroup")
			return
		} else if companyGroup != nil {
			if err := companyStore.DeleteCompanyGroup(guid); err != nil {
				if err == db.ErrCompanyGroupNotFound {
					writeJSON(w, http.StatusNotFound, map[string]string{"error": "group not found"})
					return
				}
				writeInternalError(w, err, "DeleteCompanyGroup")
				return
			}
			if s.auditLog != nil {
				s.auditLog.Log("device_group_deleted", s.remoteIP(r), guid, map[string]string{
					"name": existing.Name, "source_type": "company",
				})
			}
			writeJSON(w, http.StatusOK, map[string]any{"guid": guid, "deleted": true})
			return
		}
	}
	if err := s.db.DeleteDeviceGroup(guid); err != nil {
		writeInternalError(w, err, "DeleteDeviceGroup")
		return
	}
	if s.auditLog != nil {
		s.auditLog.Log("device_group_deleted", s.remoteIP(r), guid, map[string]string{
			"name": existing.Name,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"guid": guid, "deleted": true})
}

func (s *Server) handlePanelDeviceGroupPeersGet(w http.ResponseWriter, r *http.Request) {
	store, ok := s.requirePanelGroupStore(w)
	if !ok {
		return
	}
	guid := strings.TrimSpace(r.PathValue("guid"))
	peers, err := store.ListDeviceGroupPeerIDs(guid)
	if err != nil {
		writeInternalError(w, err, "ListDeviceGroupPeerIDs")
		return
	}
	if peers == nil {
		peers = []string{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"guid": guid, "peers": peers, "total": len(peers)})
}

func (s *Server) handlePanelDeviceGroupPeersPut(w http.ResponseWriter, r *http.Request) {
	store, ok := s.requirePanelGroupStore(w)
	if !ok {
		return
	}
	guid := strings.TrimSpace(r.PathValue("guid"))
	var body struct {
		Peers []string `json:"peers"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON"})
		return
	}
	if existing, err := s.db.GetDeviceGroup(guid); err != nil {
		writeInternalError(w, err, "GetDeviceGroup")
		return
	} else if existing == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "group not found"})
		return
	}
	allowed, scopeErr := s.callerCanAccessAllPeers(r, body.Peers)
	if scopeErr != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "Organization scope unavailable"})
		return
	}
	if !allowed {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "Device not in your organization"})
		return
	}
	companyStore, _ := s.db.(db.CompanyGroupStore)
	var companyGroup *db.CompanyGroup
	if companyStore != nil {
		var err error
		companyGroup, err = companyStore.GetCompanyGroup(guid)
		if err != nil {
			writeInternalError(w, err, "GetCompanyGroup")
			return
		}
	}
	var previousPeers []string
	if companyGroup != nil {
		previousPeers, _ = store.ListDeviceGroupPeerIDs(guid)
		peers := dedupe(body.Peers)
		if companyGroup.SeatLimit > 0 && len(peers) > companyGroup.SeatLimit {
			writeJSON(w, http.StatusConflict, map[string]any{
				"error":      "seat_limit_exceeded",
				"seat_limit": companyGroup.SeatLimit,
				"current":    companyGroup.DeviceCount,
				"requested":  len(peers),
			})
			return
		}
		if err := store.SetDeviceGroupPeers(guid, peers); err != nil {
			writeInternalError(w, err, "SetDeviceGroupPeers")
			return
		}
		if companyGroup.OrganizationID != "" {
			s.syncCompanyGroupOrgDevices(companyGroup.OrganizationID, previousPeers, peers)
		}
		if s.auditLog != nil {
			s.auditLog.Log("company_group_peers_updated", s.remoteIP(r), guid, map[string]string{
				"slug":  companyGroup.Slug,
				"total": strconv.Itoa(len(peers)),
			})
		}
		updated, _ := store.ListDeviceGroupPeerIDs(guid)
		if updated == nil {
			updated = []string{}
		}
		writeJSON(w, http.StatusOK, map[string]any{"guid": guid, "peers": updated, "total": len(updated)})
		return
	}
	if err := store.SetDeviceGroupPeers(guid, body.Peers); err != nil {
		writeInternalError(w, err, "SetDeviceGroupPeers")
		return
	}
	peers, _ := store.ListDeviceGroupPeerIDs(guid)
	if peers == nil {
		peers = []string{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"guid": guid, "peers": peers, "total": len(peers)})
}

func (s *Server) handlePanelDeviceGroupACLGet(w http.ResponseWriter, r *http.Request) {
	store, ok := s.requirePanelGroupStore(w)
	if !ok {
		return
	}
	guid := strings.TrimSpace(r.PathValue("guid"))
	acl, err := store.GetDeviceGroupACL(guid)
	if err != nil {
		writeInternalError(w, err, "GetDeviceGroupACL")
		return
	}
	if acl == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "group not found"})
		return
	}
	writeJSON(w, http.StatusOK, acl)
}

func (s *Server) handlePanelDeviceGroupACLPut(w http.ResponseWriter, r *http.Request) {
	store, ok := s.requirePanelGroupStore(w)
	if !ok {
		return
	}
	guid := strings.TrimSpace(r.PathValue("guid"))
	var body db.DeviceGroupACL
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON"})
		return
	}
	if existing, err := s.db.GetDeviceGroup(guid); err != nil {
		writeInternalError(w, err, "GetDeviceGroup")
		return
	} else if existing == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "group not found"})
		return
	}
	if err := store.SetDeviceGroupACL(guid, &body); err != nil {
		writeInternalError(w, err, "SetDeviceGroupACL")
		return
	}
	acl, err := store.GetDeviceGroupACL(guid)
	if err != nil {
		writeInternalError(w, err, "GetDeviceGroupACL")
		return
	}
	writeJSON(w, http.StatusOK, acl)
}

// ── Folders ───────────────────────────────────────────────────────────

// syncFolderMirrorGroup keeps the folder_<id> shadow group in step with its
// folder: the Node console always created the ACL scope alongside the folder,
// and the client reads access through it, so the Go writer does the same.
// Mirrors are system groups; losing one on a database hiccup must not fail the
// folder write itself.
func (s *Server) syncFolderMirrorGroup(folder *db.Folder) {
	guid := fmt.Sprintf("folder_%d", folder.ID)
	group := &db.DeviceGroup{
		GUID:       guid,
		Name:       folder.Name,
		Note:       "BetterDesk folder access scope",
		SourceType: "manual",
	}
	existing, err := s.db.GetDeviceGroup(guid)
	if err != nil {
		return
	}
	if existing == nil {
		_ = s.db.CreateDeviceGroup(group)
		return
	}
	_ = s.db.UpdateDeviceGroup(guid, group)
}

func (s *Server) handlePanelFoldersList(w http.ResponseWriter, r *http.Request) {
	store, ok := s.requirePanelGroupStore(w)
	if !ok {
		return
	}
	folders, err := store.ListPanelFolders()
	if err != nil {
		writeInternalError(w, err, "ListPanelFolders")
		return
	}
	if folders == nil {
		folders = []*db.Folder{}
	}
	assignments, err := store.ListPanelDeviceFolderAssignments()
	if err != nil {
		writeInternalError(w, err, "ListPanelDeviceFolderAssignments")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"folders":     folders,
		"assignments": assignments,
	})
}

func (s *Server) handlePanelFoldersCreate(w http.ResponseWriter, r *http.Request) {
	store, ok := s.requirePanelGroupStore(w)
	if !ok {
		return
	}
	var body db.Folder
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON"})
		return
	}
	body.Name = truncStr(strings.TrimSpace(body.Name), 80)
	if body.Name == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "name is required"})
		return
	}
	if body.Color == "" {
		body.Color = "#6366f1"
	}
	if body.Icon == "" {
		body.Icon = "folder"
	}
	if err := store.CreatePanelFolder(&body); err != nil {
		writeInternalError(w, err, "CreatePanelFolder")
		return
	}
	s.syncFolderMirrorGroup(&body)
	if s.auditLog != nil {
		s.auditLog.Log("folder_created", s.remoteIP(r), body.Name, map[string]string{
			"folder_id": strconv.FormatInt(body.ID, 10),
		})
	}
	writeJSON(w, http.StatusCreated, body)
}

func (s *Server) handlePanelFoldersUpdate(w http.ResponseWriter, r *http.Request) {
	store, ok := s.requirePanelGroupStore(w)
	if !ok {
		return
	}
	id, ok := parsePanelID(w, r.PathValue("id"))
	if !ok {
		return
	}
	var body db.Folder
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON"})
		return
	}
	body.Name = truncStr(strings.TrimSpace(body.Name), 80)
	if body.Name == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "name is required"})
		return
	}
	if err := store.UpdatePanelFolder(id, &body); err != nil {
		writeInternalError(w, err, "UpdatePanelFolder")
		return
	}
	body.ID = id
	s.syncFolderMirrorGroup(&body)
	if s.auditLog != nil {
		s.auditLog.Log("folder_updated", s.remoteIP(r), body.Name, map[string]string{
			"folder_id": strconv.FormatInt(id, 10),
		})
	}
	writeJSON(w, http.StatusOK, body)
}

func (s *Server) handlePanelFoldersDelete(w http.ResponseWriter, r *http.Request) {
	store, ok := s.requirePanelGroupStore(w)
	if !ok {
		return
	}
	id, ok := parsePanelID(w, r.PathValue("id"))
	if !ok {
		return
	}
	if err := store.DeletePanelFolder(id); err != nil {
		writeInternalError(w, err, "DeletePanelFolder")
		return
	}
	// The folder's ACL lives in its folder_<id> shadow group; both go together.
	_ = s.db.DeleteDeviceGroup(fmt.Sprintf("folder_%d", id))
	if s.auditLog != nil {
		s.auditLog.Log("folder_deleted", s.remoteIP(r), fmt.Sprintf("folder_%d", id), map[string]string{
			"folder_id": strconv.FormatInt(id, 10),
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": id, "deleted": true})
}

// handlePanelDeviceFolder assigns a device to a folder (folder_id 0 clears it).
func (s *Server) handlePanelDeviceFolder(w http.ResponseWriter, r *http.Request) {
	store, ok := s.requirePanelGroupStore(w)
	if !ok {
		return
	}
	peerID := strings.TrimSpace(r.PathValue("id"))
	if peerID == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "device id is required"})
		return
	}
	allowed, scopeErr := s.callerCanAccessAllPeers(r, []string{peerID})
	if scopeErr != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "Organization scope unavailable"})
		return
	}
	if !allowed {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "Device not in your organization"})
		return
	}
	var body struct {
		FolderID int64 `json:"folder_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON"})
		return
	}
	if err := store.SetDevicePanelFolder(peerID, body.FolderID); err != nil {
		writeInternalError(w, err, "SetDevicePanelFolder")
		return
	}
	if s.auditLog != nil {
		s.auditLog.Log("device_folder_assigned", s.remoteIP(r), peerID, map[string]string{
			"folder_id": strconv.FormatInt(body.FolderID, 10),
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"device_id": peerID, "folder_id": body.FolderID})
}

// ── Per-user grants ───────────────────────────────────────────────────

func (s *Server) handlePanelUserGrantsGet(w http.ResponseWriter, r *http.Request) {
	store, ok := s.requirePanelGroupStore(w)
	if !ok {
		return
	}
	id, ok := parsePanelID(w, r.PathValue("id"))
	if !ok {
		return
	}
	grants, err := store.ListPanelUserPeerGrants(id)
	if err != nil {
		writeInternalError(w, err, "ListPanelUserPeerGrants")
		return
	}
	if grants == nil {
		grants = []string{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"user_id": id, "peers": grants, "total": len(grants)})
}

func (s *Server) handlePanelUserGrantsPut(w http.ResponseWriter, r *http.Request) {
	store, ok := s.requirePanelGroupStore(w)
	if !ok {
		return
	}
	id, ok := parsePanelID(w, r.PathValue("id"))
	if !ok {
		return
	}
	var body struct {
		Peers []string `json:"peers"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON"})
		return
	}
	allowed, scopeErr := s.callerCanAccessAllPeers(r, body.Peers)
	if scopeErr != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "Organization scope unavailable"})
		return
	}
	if !allowed {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "Device not in your organization"})
		return
	}
	if err := store.SetUserPeerGrants(id, body.Peers); err != nil {
		writeInternalError(w, err, "SetUserPeerGrants")
		return
	}
	grants, _ := store.ListPanelUserPeerGrants(id)
	if grants == nil {
		grants = []string{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"user_id": id, "peers": grants, "total": len(grants)})
}

// ── helpers ───────────────────────────────────────────────────────────

func parsePanelID(w http.ResponseWriter, raw string) (int64, bool) {
	raw = strings.TrimSpace(raw)
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id <= 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid id"})
		return 0, false
	}
	return id, true
}

func dedupe(values []string) []string {
	seen := make(map[string]bool, len(values))
	out := make([]string, 0, len(values))
	for _, raw := range values {
		value := strings.TrimSpace(raw)
		if value == "" || seen[value] {
			continue
		}
		seen[value] = true
		out = append(out, value)
	}
	return out
}

// registerPanelGroupRoutes mounts the grouping endpoints. Writes need
// device.edit (groups) or user.edit (grants); reads need device.view or
// user.view, so a viewer can see the folders but not change them.
func (s *Server) registerPanelGroupRoutes(rs *routereg.Set) {
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/panel/device-groups", "perm:device.view", s.requirePermission(auth.PermDeviceView, s.handlePanelDeviceGroupsList))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "POST /api/panel/device-groups", "perm:device.edit", s.requirePermission(auth.PermDeviceEdit, s.handlePanelDeviceGroupsSave))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "DELETE /api/panel/device-groups/{guid}", "perm:device.edit", s.requirePermission(auth.PermDeviceEdit, s.handlePanelDeviceGroupsDelete))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/panel/device-groups/{guid}/peers", "perm:device.view", s.requirePermission(auth.PermDeviceView, s.handlePanelDeviceGroupPeersGet))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "PUT /api/panel/device-groups/{guid}/peers", "perm:device.edit", s.requirePermission(auth.PermDeviceEdit, s.handlePanelDeviceGroupPeersPut))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/panel/device-groups/{guid}/acl", "perm:device.view", s.requirePermission(auth.PermDeviceView, s.handlePanelDeviceGroupACLGet))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "PUT /api/panel/device-groups/{guid}/acl", "perm:device.edit", s.requirePermission(auth.PermDeviceEdit, s.handlePanelDeviceGroupACLPut))

	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/panel/folders", "perm:device.view", s.requirePermission(auth.PermDeviceView, s.handlePanelFoldersList))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "POST /api/panel/folders", "perm:device.edit", s.requirePermission(auth.PermDeviceEdit, s.handlePanelFoldersCreate))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "PUT /api/panel/folders/{id}", "perm:device.edit", s.requirePermission(auth.PermDeviceEdit, s.handlePanelFoldersUpdate))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "DELETE /api/panel/folders/{id}", "perm:device.edit", s.requirePermission(auth.PermDeviceEdit, s.handlePanelFoldersDelete))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "PUT /api/panel/devices/{id}/folder", "perm:device.edit", s.requirePermission(auth.PermDeviceEdit, s.handlePanelDeviceFolder))

	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/panel/users/{id}/grants", "perm:user.view", s.requirePermission(auth.PermUserView, s.handlePanelUserGrantsGet))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "PUT /api/panel/users/{id}/grants", "perm:user.edit", s.requirePermission(auth.PermUserEdit, s.handlePanelUserGrantsPut))
}
