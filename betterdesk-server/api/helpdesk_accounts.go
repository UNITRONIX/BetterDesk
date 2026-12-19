package api

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/mail"
	"strconv"
	"strings"

	"github.com/unitronix/betterdesk-server/audit"
	"github.com/unitronix/betterdesk-server/auth"
	"github.com/unitronix/betterdesk-server/db"
	"github.com/unitronix/betterdesk-server/routereg"
)

func (s *Server) registerHelpdeskAccountRoutes(rs *routereg.Set) {
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/panel/helpdesk-accounts", "perm:user.view", s.requirePermission(auth.PermUserView, s.handleHelpdeskAccounts))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "POST /api/panel/helpdesk-accounts", "perm:user.create", s.requirePermission(auth.PermUserCreate, s.handleHelpdeskAccountCreate))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "PUT /api/panel/helpdesk-accounts/{id}", "perm:user.edit", s.requirePermission(auth.PermUserEdit, s.handleHelpdeskAccountUpdate))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "POST /api/panel/helpdesk-accounts/{id}/reset-password", "perm:user.edit", s.requirePermission(auth.PermUserEdit, s.handleHelpdeskAccountReset))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "POST /api/panel/helpdesk-accounts/{id}/disable", "perm:user.delete", s.requirePermission(auth.PermUserDelete, s.handleHelpdeskAccountDisable))
}
func (s *Server) helpdeskAccountStore(w http.ResponseWriter) (db.CompanyAccountStore, bool) {
	store, ok := s.db.(db.CompanyAccountStore)
	if !ok {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "Account storage is unavailable"})
	}
	return store, ok
}
func decodeHelpdeskAccountBody(w http.ResponseWriter, r *http.Request, body any) error {
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(body); err != nil {
		return err
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return errors.New("invalid JSON")
	}
	return nil
}
func (s *Server) handleHelpdeskAccounts(w http.ResponseWriter, r *http.Request) {
	store, ok := s.helpdeskAccountStore(w)
	if !ok {
		return
	}
	guid := strings.TrimSpace(r.URL.Query().Get("company_guid"))
	if guid == "" {
		groups, ok := s.requireCompanyGroupStore(w)
		if !ok {
			return
		}
		companies, err := groups.ListCompanyGroups()
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "Internal server error"})
			return
		}
		out := []map[string]any{}
		for _, g := range companies {
			out = append(out, map[string]any{"guid": g.GUID, "name": g.Name, "account_count": g.AccountCount, "account_seat_limit": g.AccountSeatLimit, "device_count": g.DeviceCount, "seat_limit": g.SeatLimit})
		}
		writeJSON(w, http.StatusOK, map[string]any{"success": true, "companies": out})
		return
	}
	accounts, err := store.ListCompanyAccounts(guid)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "Internal server error"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"success": true, "accounts": accounts})
}

type helpdeskAccountBody struct {
	CompanyGUID        string `json:"company_guid"`
	Username           string `json:"username"`
	FirstName          string `json:"first_name"`
	LastName           string `json:"last_name"`
	Email              string `json:"email"`
	Password           string `json:"password"`
	CompanyRole        string `json:"company_role"`
	MustChangePassword *bool  `json:"must_change_password"`
	AllowOverLimit     bool   `json:"allow_over_limit"`
}

func validHelpdeskAccountDetails(username, first, last, email string) bool {
	address, err := mail.ParseAddress(email)
	return len(username) >= 3 && len(username) <= 128 && !strings.ContainsAny(username, "\r\n\t") && first != "" && last != "" && len(first) <= 100 && len(last) <= 100 && len(email) <= 254 && err == nil && address.Address == email
}
func (s *Server) accountOverrideAllowed(w http.ResponseWriter, r *http.Request, override bool) bool {
	if !auth.CanAssignRole(getRoleFromCtx(r), auth.RoleHelpdesk) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "Cannot manage company accounts"})
		return false
	}
	if override && !auth.IsSuperAdminRole(getRoleFromCtx(r)) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "Only administrators may exceed account seat limits"})
		return false
	}
	if override && s.auditLog == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "Audit logging is unavailable"})
		return false
	}
	return true
}
func (s *Server) handleHelpdeskAccountCreate(w http.ResponseWriter, r *http.Request) {
	store, ok := s.helpdeskAccountStore(w)
	if !ok {
		return
	}
	var body helpdeskAccountBody
	if err := decodeHelpdeskAccountBody(w, r, &body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Invalid request"})
		return
	}
	body.Username, body.Email = strings.TrimSpace(body.Username), strings.TrimSpace(body.Email)
	body.FirstName, body.LastName = strings.TrimSpace(body.FirstName), strings.TrimSpace(body.LastName)
	if body.Username == "" {
		body.Username = body.Email
	}
	if body.CompanyRole == "" {
		body.CompanyRole = "user"
	}
	if !s.accountOverrideAllowed(w, r, body.AllowOverLimit) {
		return
	}
	if body.CompanyGUID == "" || (body.CompanyRole != "user" && body.CompanyRole != "manager") || !validHelpdeskAccountDetails(body.Username, body.FirstName, body.LastName, body.Email) || validatePanelPassword(body.Password) != "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Invalid account details"})
		return
	}
	hash, err := auth.HashPassword(body.Password)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "Internal server error"})
		return
	}
	must := true
	if body.MustChangePassword != nil {
		must = *body.MustChangePassword
	}
	a := &db.CompanyAccountInput{CompanyAccount: db.CompanyAccount{CompanyGUID: body.CompanyGUID, Username: body.Username, FirstName: body.FirstName, LastName: body.LastName, Email: body.Email, CompanyRole: body.CompanyRole, CreatedBy: getUsernameFromCtx(r)}, PasswordHash: hash, MustChangePassword: must, AllowOverLimit: body.AllowOverLimit}
	if err := store.CreateCompanyAccount(a); err != nil {
		writeCompanyAccountError(w, err)
		return
	}
	s.auditCompanyAccount(r, audit.ActionHelpdeskAccountCreated, a)
	writeJSON(w, http.StatusCreated, map[string]any{"success": true, "account": a.CompanyAccount})
}
func (s *Server) accountByPath(w http.ResponseWriter, r *http.Request, store db.CompanyAccountStore) (*db.CompanyAccount, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id < 1 {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "Account not found"})
		return nil, false
	}
	a, err := store.GetCompanyAccount(id)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "Internal server error"})
		return nil, false
	}
	if a == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "Account not found"})
		return nil, false
	}
	return a, true
}
func (s *Server) handleHelpdeskAccountUpdate(w http.ResponseWriter, r *http.Request) {
	store, ok := s.helpdeskAccountStore(w)
	if !ok {
		return
	}
	existing, ok := s.accountByPath(w, r, store)
	if !ok {
		return
	}
	var body struct {
		CompanyGUID    *string `json:"company_guid"`
		FirstName      *string `json:"first_name"`
		LastName       *string `json:"last_name"`
		Email          *string `json:"email"`
		CompanyRole    *string `json:"company_role"`
		AllowOverLimit bool    `json:"allow_over_limit"`
	}
	if err := decodeHelpdeskAccountBody(w, r, &body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Invalid request"})
		return
	}
	if !s.accountOverrideAllowed(w, r, body.AllowOverLimit) {
		return
	}
	a := &db.CompanyAccountInput{CompanyAccount: *existing, AllowOverLimit: body.AllowOverLimit}
	if body.CompanyGUID != nil {
		a.CompanyGUID = strings.TrimSpace(*body.CompanyGUID)
	}
	if body.FirstName != nil {
		a.FirstName = strings.TrimSpace(*body.FirstName)
	}
	if body.LastName != nil {
		a.LastName = strings.TrimSpace(*body.LastName)
	}
	if body.Email != nil {
		a.Email = strings.TrimSpace(*body.Email)
	}
	if body.CompanyRole != nil {
		a.CompanyRole = *body.CompanyRole
	}
	if !validHelpdeskAccountDetails(a.Username, a.FirstName, a.LastName, a.Email) || db.ValidateCompanyAccountInput(a) != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Invalid account details"})
		return
	}
	if err := store.UpdateCompanyAccount(a); err != nil {
		writeCompanyAccountError(w, err)
		return
	}
	s.auditCompanyAccount(r, audit.ActionHelpdeskAccountUpdated, a)
	writeJSON(w, http.StatusOK, map[string]any{"success": true, "account": a.CompanyAccount})
}
func (s *Server) handleHelpdeskAccountReset(w http.ResponseWriter, r *http.Request) {
	store, ok := s.helpdeskAccountStore(w)
	if !ok {
		return
	}
	a, ok := s.accountByPath(w, r, store)
	if !ok {
		return
	}
	var body struct {
		Password string `json:"password"`
	}
	if err := decodeHelpdeskAccountBody(w, r, &body); err != nil || validatePanelPassword(body.Password) != "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Invalid password"})
		return
	}
	hash, err := auth.HashPassword(body.Password)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "Internal server error"})
		return
	}
	if err := store.ResetCompanyAccountPassword(a.UserID, a.CompanyGUID, hash, true); err != nil {
		writeCompanyAccountError(w, err)
		return
	}
	s.auditCompanyAccount(r, audit.ActionHelpdeskAccountPasswordReset, &db.CompanyAccountInput{CompanyAccount: *a})
	writeJSON(w, http.StatusOK, map[string]any{"success": true})
}
func (s *Server) handleHelpdeskAccountDisable(w http.ResponseWriter, r *http.Request) {
	store, ok := s.helpdeskAccountStore(w)
	if !ok {
		return
	}
	a, ok := s.accountByPath(w, r, store)
	if !ok {
		return
	}
	if err := store.DisableCompanyAccount(a.UserID, a.CompanyGUID); err != nil {
		writeCompanyAccountError(w, err)
		return
	}
	s.auditCompanyAccount(r, audit.ActionHelpdeskAccountDisabled, &db.CompanyAccountInput{CompanyAccount: *a})
	writeJSON(w, http.StatusOK, map[string]any{"success": true})
}
func writeCompanyAccountError(w http.ResponseWriter, err error) {
	if errors.Is(err, db.ErrAccountSeatLimit) {
		writeJSON(w, http.StatusConflict, map[string]any{"success": false, "code": "seat_limit_exceeded", "error": "Account seat limit exceeded"})
		return
	}
	if errors.Is(err, db.ErrCompanyAccountNotFound) || errors.Is(err, db.ErrCompanyGroupNotFound) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "Account or company not found"})
		return
	}
	writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Could not save the account"})
}
func (s *Server) auditCompanyAccount(r *http.Request, action audit.Action, a *db.CompanyAccountInput) {
	if s.auditLog == nil {
		return
	}
	details := map[string]string{"company_guid": a.CompanyGUID, "user_id": strconv.FormatInt(a.UserID, 10)}
	s.auditLog.Log(action, getUsernameFromCtx(r), details["user_id"], details)
	if a.OverLimit && a.AllowOverLimit {
		details = map[string]string{"company_guid": a.CompanyGUID, "user_id": strconv.FormatInt(a.UserID, 10), "limit": strconv.Itoa(a.AccountSeatLimit), "count": strconv.Itoa(a.AccountCount)}
		s.auditLog.Log(audit.ActionHelpdeskAccountOverSeatLimit, getUsernameFromCtx(r), details["user_id"], details)
	}
}
