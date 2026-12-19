package api

// Company groups (Next 4.0 tenant groups).
//
// A company group is a device group with a company slug, an optional
// organization binding, a seat limit and one active download token. The token
// is shown once on create/rotate and stored as SHA-256 only; the public
// download page and device enrollment resolve it server-side so a client can
// never pick a different company.
//
// Routes:
//
//	GET    /api/panel/company-groups                         list groups
//	POST   /api/panel/company-groups                         create group + token
//	PUT    /api/panel/company-groups/{guid}                  update group
//	DELETE /api/panel/company-groups/{guid}                  delete group
//	POST   /api/panel/company-groups/{guid}/rotate-token     rotate download token
//	POST   /api/panel/company-groups/{guid}/revoke-token     revoke download token

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"github.com/unitronix/betterdesk-server/auth"
	"github.com/unitronix/betterdesk-server/db"
	"github.com/unitronix/betterdesk-server/routereg"
)

var companyGroupSlugPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)

func (s *Server) companyGroupStore() (db.CompanyGroupStore, error) {
	store, ok := s.db.(db.CompanyGroupStore)
	if !ok {
		return nil, errors.New("the selected database does not support company groups")
	}
	return store, nil
}

func (s *Server) requireCompanyGroupStore(w http.ResponseWriter) (db.CompanyGroupStore, bool) {
	store, err := s.companyGroupStore()
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": err.Error()})
		return nil, false
	}
	return store, true
}

// newCompanyDownloadToken returns 32 random bytes encoded as URL-safe base64
// (43 characters, 256 bits of entropy).
func newCompanyDownloadToken() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}

func validCompanyDownloadTokenShape(token string) bool {
	if len(token) < 16 || len(token) > 512 {
		return false
	}
	for _, r := range token {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			continue
		}
		return false
	}
	return true
}

func deriveCompanySlug(name string) string {
	raw := strings.ToLower(strings.TrimSpace(name))
	var b strings.Builder
	lastDash := false
	for _, r := range raw {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '.' || r == '_' {
			b.WriteRune(r)
			lastDash = false
			continue
		}
		if !lastDash {
			b.WriteByte('-')
			lastDash = true
		}
	}
	slug := strings.Trim(b.String(), "-._")
	if len(slug) > 64 {
		slug = strings.TrimRight(slug[:64], "-._")
	}
	if slug == "" {
		return "company"
	}
	return slug
}

func companyDownloadPath(slug, token string) string {
	return "/company/" + slug + "/download/" + token
}

func (s *Server) companyDownloadURL(slug, token string) string {
	path := companyDownloadPath(slug, token)
	if s.cfg == nil {
		return path
	}
	base := strings.TrimRight(strings.TrimSpace(s.cfg.HelpdeskClientPublicURL), "/")
	if base == "" {
		return path
	}
	return base + path
}

func companySeatLimitFromOrgSettings(settings string) int {
	if strings.TrimSpace(settings) == "" {
		return 0
	}
	var parsed map[string]any
	if json.Unmarshal([]byte(settings), &parsed) != nil {
		return 0
	}
	for _, key := range []string{"seat_limit", "seats", "max_devices"} {
		value, ok := parsed[key]
		if !ok {
			continue
		}
		switch typed := value.(type) {
		case float64:
			if typed > 0 {
				return int(typed)
			}
		case string:
			if n, err := strconv.Atoi(strings.TrimSpace(typed)); err == nil && n > 0 {
				return n
			}
		}
	}
	return 0
}

// uniqueCompanySlug finds a free slug for an organization-linked group.
func (s *Server) uniqueCompanySlug(store db.CompanyGroupStore, base, excludeGUID string) (string, error) {
	slug := base
	for i := 0; i < 1000; i++ {
		candidate := slug
		if i > 0 {
			suffix := "-" + strconv.Itoa(i+1)
			if len(candidate) > 64-len(suffix) {
				candidate = candidate[:64-len(suffix)]
			}
			candidate += suffix
		}
		existing, err := store.GetCompanyGroupBySlug(candidate)
		if err != nil {
			return "", err
		}
		if existing == nil || existing.GUID == excludeGUID {
			return candidate, nil
		}
	}
	return "", db.ErrCompanyGroupConflict
}

// ensureOrgDevice links a device to an organization without overwriting any
// existing org metadata (department, location, tags).
func (s *Server) ensureOrgDevice(orgID, deviceID string) {
	orgID = strings.TrimSpace(orgID)
	deviceID = strings.TrimSpace(deviceID)
	if orgID == "" || deviceID == "" || s.db == nil {
		return
	}
	if existing, err := s.db.GetOrgDevice(orgID, deviceID); err == nil && existing != nil {
		return
	}
	if err := s.db.AssignDeviceToOrg(&db.OrgDevice{OrgID: orgID, DeviceID: deviceID}); err != nil {
		log.Printf("[company-groups] link org device failed: %v", err)
	}
}

// syncCompanyGroupOrgDevices mirrors manual membership edits on a company group
// into the linked organization's device list.
func (s *Server) syncCompanyGroupOrgDevices(orgID string, before, after []string) {
	orgID = strings.TrimSpace(orgID)
	if orgID == "" || s.db == nil {
		return
	}
	beforeSet := make(map[string]bool, len(before))
	for _, id := range before {
		beforeSet[strings.TrimSpace(id)] = true
	}
	afterSet := make(map[string]bool, len(after))
	for _, raw := range after {
		id := strings.TrimSpace(raw)
		if id == "" {
			continue
		}
		afterSet[id] = true
		if !beforeSet[id] {
			s.ensureOrgDevice(orgID, id)
		}
	}
	for id := range beforeSet {
		if id == "" || afterSet[id] {
			continue
		}
		if err := s.db.UnassignDeviceFromOrg(orgID, id); err != nil {
			log.Printf("[company-groups] unassign org device failed: %v", err)
		}
	}
}

func (s *Server) syncOrganizationDevicesToCompanyGroup(store db.CompanyGroupStore, orgID, groupGUID string) {
	if strings.TrimSpace(orgID) == "" || store == nil {
		return
	}
	devices, err := s.db.ListOrgDevices(orgID)
	if err != nil {
		log.Printf("[company-groups] list org devices failed: %v", err)
		return
	}
	for _, device := range devices {
		if device == nil || strings.TrimSpace(device.DeviceID) == "" {
			continue
		}
		if err := store.AddCompanyGroupDevice(groupGUID, strings.TrimSpace(device.DeviceID)); err != nil {
			log.Printf("[company-groups] add org device to group failed: %v", err)
		}
	}
}

func (s *Server) handlePanelCompanyGroupsList(w http.ResponseWriter, r *http.Request) {
	store, ok := s.requireCompanyGroupStore(w)
	if !ok {
		return
	}
	groups, err := store.ListCompanyGroups()
	if err != nil {
		writeInternalError(w, err, "ListCompanyGroups")
		return
	}
	if groups == nil {
		groups = []*db.CompanyGroup{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"success": true, "groups": groups, "total": len(groups)})
}

type companyGroupCreateBody struct {
	Name             string `json:"name"`
	Slug             string `json:"slug"`
	Note             string `json:"note"`
	SeatLimit        *int   `json:"seat_limit"`
	AccountSeatLimit *int   `json:"account_seat_limit"`
	OrganizationID   string `json:"organization_id"`
}

func (s *Server) handlePanelCompanyGroupCreate(w http.ResponseWriter, r *http.Request) {
	store, ok := s.requireCompanyGroupStore(w)
	if !ok {
		return
	}
	var body companyGroupCreateBody
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON"})
		return
	}
	name := strings.TrimSpace(body.Name)
	if name == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "name is required"})
		return
	}
	if len(name) > 120 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "name is too long"})
		return
	}
	slug := strings.ToLower(strings.TrimSpace(body.Slug))
	if slug == "" {
		slug = deriveCompanySlug(name)
	}
	if !companyGroupSlugPattern.MatchString(slug) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "slug must be lowercase letters, digits, dot, dash or underscore"})
		return
	}
	note := truncStr(strings.TrimSpace(body.Note), 512)
	seatLimit := 0
	if body.SeatLimit != nil {
		if *body.SeatLimit < 0 || *body.SeatLimit > 1_000_000 {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "seat_limit must be between 0 and 1000000"})
			return
		}
		seatLimit = *body.SeatLimit
	}
	orgID := strings.TrimSpace(body.OrganizationID)
	if orgID != "" {
		org, err := s.db.GetOrganization(orgID)
		if err != nil {
			writeInternalError(w, err, "GetOrganization")
			return
		}
		if org == nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "organization not found"})
			return
		}
		if existing, err := store.GetCompanyGroupByOrganization(orgID); err != nil {
			writeInternalError(w, err, "GetCompanyGroupByOrganization")
			return
		} else if existing != nil {
			writeJSON(w, http.StatusConflict, map[string]string{"error": "organization already has a company group"})
			return
		}
	}
	if existing, err := store.GetCompanyGroupBySlug(slug); err != nil {
		writeInternalError(w, err, "GetCompanyGroupBySlug")
		return
	} else if existing != nil {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "slug already in use"})
		return
	}

	token, err := newCompanyDownloadToken()
	if err != nil {
		writeInternalError(w, err, "newCompanyDownloadToken")
		return
	}
	accountLimit := 0
	if s.cfg != nil {
		accountLimit = s.cfg.HelpdeskAccountDefaultSeats
	}
	if body.AccountSeatLimit != nil {
		if *body.AccountSeatLimit < 0 || *body.AccountSeatLimit > 1_000_000 {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "account_seat_limit must be between 0 and 1000000"})
			return
		}
		accountLimit = *body.AccountSeatLimit
	}
	group := &db.CompanyGroup{
		AccountSeatLimit: accountLimit,
		OrganizationID:   orgID,
		Slug:             slug,
		Name:             name,
		Note:             note,
		SeatLimit:        seatLimit,
	}
	if err := store.CreateCompanyGroup(group, db.HashCompanyGroupToken(token)); err != nil {
		if errors.Is(err, db.ErrCompanyGroupConflict) {
			writeJSON(w, http.StatusConflict, map[string]string{"error": "company group already exists"})
			return
		}
		writeInternalError(w, err, "CreateCompanyGroup")
		return
	}
	s.syncOrganizationDevicesToCompanyGroup(store, orgID, group.GUID)
	if fresh, err := store.GetCompanyGroup(group.GUID); err == nil && fresh != nil {
		group = fresh
	}
	if s.auditLog != nil {
		s.auditLog.Log("company_group_created", s.remoteIP(r), group.GUID, map[string]string{
			"name":            group.Name,
			"slug":            group.Slug,
			"organization_id": group.OrganizationID,
			"seat_limit":      strconv.Itoa(group.SeatLimit),
			"token_active":    "true",
		})
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"success":        true,
		"group":          group,
		"download_token": token,
		"download_path":  companyDownloadPath(group.Slug, token),
		"download_url":   s.companyDownloadURL(group.Slug, token),
	})
}

func (s *Server) handlePanelCompanyGroupUpdate(w http.ResponseWriter, r *http.Request) {
	store, ok := s.requireCompanyGroupStore(w)
	if !ok {
		return
	}
	guid := strings.TrimSpace(r.PathValue("guid"))
	existing, err := store.GetCompanyGroup(guid)
	if err != nil {
		writeInternalError(w, err, "GetCompanyGroup")
		return
	}
	if existing == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "company group not found"})
		return
	}
	var body struct {
		Name             *string `json:"name"`
		Slug             *string `json:"slug"`
		Note             *string `json:"note"`
		SeatLimit        *int    `json:"seat_limit"`
		AccountSeatLimit *int    `json:"account_seat_limit"`
		OrganizationID   *string `json:"organization_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON"})
		return
	}
	updated := *existing
	if body.Name != nil {
		name := strings.TrimSpace(*body.Name)
		if name == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "name is required"})
			return
		}
		if len(name) > 120 {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "name is too long"})
			return
		}
		updated.Name = name
	}
	if body.Slug != nil {
		slug := strings.ToLower(strings.TrimSpace(*body.Slug))
		if !companyGroupSlugPattern.MatchString(slug) {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "slug must be lowercase letters, digits, dot, dash or underscore"})
			return
		}
		if slug != updated.Slug {
			other, err := store.GetCompanyGroupBySlug(slug)
			if err != nil {
				writeInternalError(w, err, "GetCompanyGroupBySlug")
				return
			}
			if other != nil && other.GUID != updated.GUID {
				writeJSON(w, http.StatusConflict, map[string]string{"error": "slug already in use"})
				return
			}
		}
		updated.Slug = slug
	}
	if body.Note != nil {
		updated.Note = truncStr(strings.TrimSpace(*body.Note), 512)
	}
	if body.SeatLimit != nil {
		if *body.SeatLimit < 0 || *body.SeatLimit > 1_000_000 {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "seat_limit must be between 0 and 1000000"})
			return
		}
		updated.SeatLimit = *body.SeatLimit
	}
	if body.AccountSeatLimit != nil {
		if !auth.IsSuperAdminRole(getRoleFromCtx(r)) {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "Only administrators may change account seat limits"})
			return
		}
		if *body.AccountSeatLimit < 0 || *body.AccountSeatLimit > 1_000_000 {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "account_seat_limit must be between 0 and 1000000"})
			return
		}
		updated.AccountSeatLimit = *body.AccountSeatLimit
	}
	orgChanged := false
	if body.OrganizationID != nil {
		orgID := strings.TrimSpace(*body.OrganizationID)
		if orgID != updated.OrganizationID {
			if orgID != "" {
				org, err := s.db.GetOrganization(orgID)
				if err != nil {
					writeInternalError(w, err, "GetOrganization")
					return
				}
				if org == nil {
					writeJSON(w, http.StatusBadRequest, map[string]string{"error": "organization not found"})
					return
				}
				if other, err := store.GetCompanyGroupByOrganization(orgID); err != nil {
					writeInternalError(w, err, "GetCompanyGroupByOrganization")
					return
				} else if other != nil && other.GUID != updated.GUID {
					writeJSON(w, http.StatusConflict, map[string]string{"error": "organization already has a company group"})
					return
				}
			}
			updated.OrganizationID = orgID
			orgChanged = true
		}
	}
	if err := store.UpdateCompanyGroup(&updated); err != nil {
		if errors.Is(err, db.ErrCompanyGroupConflict) {
			writeJSON(w, http.StatusConflict, map[string]string{"error": "company group conflict"})
			return
		}
		if errors.Is(err, db.ErrCompanyGroupNotFound) {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "company group not found"})
			return
		}
		writeInternalError(w, err, "UpdateCompanyGroup")
		return
	}
	if orgChanged && updated.OrganizationID != "" {
		s.syncOrganizationDevicesToCompanyGroup(store, updated.OrganizationID, updated.GUID)
	}
	fresh, err := store.GetCompanyGroup(updated.GUID)
	if err != nil {
		writeInternalError(w, err, "GetCompanyGroup")
		return
	}
	if fresh == nil {
		fresh = &updated
	}
	if s.auditLog != nil {
		s.auditLog.Log("company_group_updated", s.remoteIP(r), updated.GUID, map[string]string{
			"name":            fresh.Name,
			"slug":            fresh.Slug,
			"organization_id": fresh.OrganizationID,
			"seat_limit":      strconv.Itoa(fresh.SeatLimit),
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"success": true, "group": fresh})
}

func (s *Server) handlePanelCompanyGroupDelete(w http.ResponseWriter, r *http.Request) {
	store, ok := s.requireCompanyGroupStore(w)
	if !ok {
		return
	}
	guid := strings.TrimSpace(r.PathValue("guid"))
	existing, err := store.GetCompanyGroup(guid)
	if err != nil {
		writeInternalError(w, err, "GetCompanyGroup")
		return
	}
	if existing == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "company group not found"})
		return
	}
	if err := store.DeleteCompanyGroup(guid); err != nil {
		if errors.Is(err, db.ErrCompanyGroupNotFound) {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "company group not found"})
			return
		}
		writeInternalError(w, err, "DeleteCompanyGroup")
		return
	}
	if s.auditLog != nil {
		s.auditLog.Log("company_group_deleted", s.remoteIP(r), guid, map[string]string{
			"name": existing.Name,
			"slug": existing.Slug,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"success": true, "guid": guid, "deleted": true})
}

func (s *Server) handlePanelCompanyGroupRotateToken(w http.ResponseWriter, r *http.Request) {
	store, ok := s.requireCompanyGroupStore(w)
	if !ok {
		return
	}
	guid := strings.TrimSpace(r.PathValue("guid"))
	existing, err := store.GetCompanyGroup(guid)
	if err != nil {
		writeInternalError(w, err, "GetCompanyGroup")
		return
	}
	if existing == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "company group not found"})
		return
	}
	token, err := newCompanyDownloadToken()
	if err != nil {
		writeInternalError(w, err, "newCompanyDownloadToken")
		return
	}
	if err := store.SetCompanyGroupToken(guid, db.HashCompanyGroupToken(token)); err != nil {
		if errors.Is(err, db.ErrCompanyGroupNotFound) {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "company group not found"})
			return
		}
		writeInternalError(w, err, "SetCompanyGroupToken")
		return
	}
	fresh, err := store.GetCompanyGroup(guid)
	if err != nil {
		writeInternalError(w, err, "GetCompanyGroup")
		return
	}
	if fresh == nil {
		fresh = existing
	}
	if s.auditLog != nil {
		s.auditLog.Log("company_group_token_rotated", s.remoteIP(r), guid, map[string]string{
			"slug":         fresh.Slug,
			"token_active": "true",
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"success":        true,
		"group":          fresh,
		"download_token": token,
		"download_path":  companyDownloadPath(fresh.Slug, token),
		"download_url":   s.companyDownloadURL(fresh.Slug, token),
	})
}

func (s *Server) handlePanelCompanyGroupRevokeToken(w http.ResponseWriter, r *http.Request) {
	store, ok := s.requireCompanyGroupStore(w)
	if !ok {
		return
	}
	guid := strings.TrimSpace(r.PathValue("guid"))
	existing, err := store.GetCompanyGroup(guid)
	if err != nil {
		writeInternalError(w, err, "GetCompanyGroup")
		return
	}
	if existing == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "company group not found"})
		return
	}
	if err := store.SetCompanyGroupToken(guid, ""); err != nil {
		if errors.Is(err, db.ErrCompanyGroupNotFound) {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "company group not found"})
			return
		}
		writeInternalError(w, err, "SetCompanyGroupToken")
		return
	}
	fresh, err := store.GetCompanyGroup(guid)
	if err != nil {
		writeInternalError(w, err, "GetCompanyGroup")
		return
	}
	if fresh == nil {
		fresh = existing
	}
	if s.auditLog != nil {
		s.auditLog.Log("company_group_token_revoked", s.remoteIP(r), guid, map[string]string{
			"slug":         fresh.Slug,
			"token_active": "false",
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"success": true, "group": fresh})
}

func (s *Server) registerCompanyGroupRoutes(rs *routereg.Set) {
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/panel/company-groups", "perm:device.view", s.requirePermission(auth.PermDeviceView, s.handlePanelCompanyGroupsList))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "POST /api/panel/company-groups", "perm:device.edit", s.requirePermission(auth.PermDeviceEdit, s.handlePanelCompanyGroupCreate))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "PUT /api/panel/company-groups/{guid}", "perm:device.edit", s.requirePermission(auth.PermDeviceEdit, s.handlePanelCompanyGroupUpdate))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "DELETE /api/panel/company-groups/{guid}", "perm:device.edit", s.requirePermission(auth.PermDeviceEdit, s.handlePanelCompanyGroupDelete))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "POST /api/panel/company-groups/{guid}/rotate-token", "perm:device.edit", s.requirePermission(auth.PermDeviceEdit, s.handlePanelCompanyGroupRotateToken))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "POST /api/panel/company-groups/{guid}/revoke-token", "perm:device.edit", s.requirePermission(auth.PermDeviceEdit, s.handlePanelCompanyGroupRevokeToken))
}
