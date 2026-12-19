package clientpanel

import (
	"errors"
	"net/http"
	"net/mail"
	"strconv"
	"strings"
	"time"

	"github.com/unitronix/betterdesk-server/audit"
	"github.com/unitronix/betterdesk-server/auth"
	"github.com/unitronix/betterdesk-server/db"
)

func (s *Server) companyGroup() (*db.CompanyGroup, bool) {
	if s.directory == nil {
		return nil, false
	}
	g, err := s.directory.GetCompanyGroupBySlug(s.company)
	return g, err == nil && g != nil
}
func (s *Server) accountCompany(id int64) (*db.CompanyAccount, bool) {
	if s.accounts == nil {
		return nil, false
	}
	g, ok := s.companyGroup()
	if !ok {
		return nil, false
	}
	a, err := s.accounts.GetCompanyAccount(id)
	return a, err == nil && a != nil && a.CompanyGUID == g.GUID
}
func (s *Server) isCompanyManager(id int64) bool {
	a, ok := s.accountCompany(id)
	return ok && a.CompanyRole == "manager"
}
func (s *Server) requireCompanyManager(w http.ResponseWriter, r *http.Request, write bool) (*db.User, bool) {
	var user *db.User
	var ok bool
	if write {
		_, user, ok = s.requireHelpdeskWrite(w, r)
	} else {
		_, user, ok = s.authenticate(r)
		if !ok {
			writeErrorJSON(w, http.StatusUnauthorized, "Authentication required")
		}
	}
	if !ok {
		return nil, false
	}
	if !s.isCompanyManager(user.ID) {
		writeErrorJSON(w, http.StatusForbidden, "Not available for this account")
		return nil, false
	}
	return user, true
}
func passwordChangeExempt(path string) bool {
	return path == "/account/password" || path == "/api/helpdesk/password" || path == "/api/helpdesk/session" || path == "/api/helpdesk/session/logout" || path == "/login" || path == "/healthz" || strings.HasPrefix(path, "/assets/") || strings.Contains(path, "/download/")
}
func validPreferredTime(from, to string, now time.Time) bool {
	if from == "" && to == "" {
		return true
	}
	start, err := time.Parse(time.RFC3339, from)
	if err != nil {
		return false
	}
	end, err := time.Parse(time.RFC3339, to)
	return err == nil && end.After(start) && !start.Before(now.AddDate(0, 0, -30)) && !end.After(now.AddDate(1, 0, 0))
}
func (s *Server) handleCompanyAccountsPage(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireCompanyManager(w, r, false); !ok {
		return
	}
	s.renderHelpdeskPage(w, r, "company_accounts.html", 0)
}
func (s *Server) handlePasswordPage(w http.ResponseWriter, r *http.Request) {
	s.renderHelpdeskPage(w, r, "password.html", 0)
}
func (s *Server) handleCompanyAccounts(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireCompanyManager(w, r, false); !ok {
		return
	}
	g, ok := s.companyGroup()
	if !ok {
		writeErrorJSON(w, http.StatusServiceUnavailable, "account_directory_unavailable")
		return
	}
	accounts, err := s.accounts.ListCompanyAccounts(g.GUID)
	if err != nil {
		writeErrorJSON(w, http.StatusInternalServerError, "Internal server error")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"success": true, "accounts": accounts, "account_count": g.AccountCount, "account_seat_limit": g.AccountSeatLimit})
}
func validAccountPassword(password string) bool { return len(password) >= 8 && len(password) <= 200 }
func (s *Server) handleCompanyAccountCreate(w http.ResponseWriter, r *http.Request) {
	actor, ok := s.requireCompanyManager(w, r, true)
	if !ok {
		return
	}
	if !s.accountsLimiter.allow("ip:"+s.clientIP(r), s.now()) || !s.accountsLimiter.allow("company:"+s.company, s.now()) {
		writeErrorJSON(w, http.StatusTooManyRequests, "Too many requests")
		return
	}
	var body struct {
		Username  string `json:"username"`
		FirstName string `json:"first_name"`
		LastName  string `json:"last_name"`
		Email     string `json:"email"`
		Password  string `json:"password"`
	}
	if err := decodeJSON(w, r, &body, maxJSONBody); err != nil {
		writeErrorJSON(w, http.StatusBadRequest, "Invalid request")
		return
	}
	body.FirstName, body.LastName = strings.TrimSpace(body.FirstName), strings.TrimSpace(body.LastName)
	body.Email = strings.TrimSpace(body.Email)
	body.Username = strings.TrimSpace(body.Username)
	if body.Username == "" {
		body.Username = body.Email
	}
	address, err := mail.ParseAddress(body.Email)
	if body.FirstName == "" || body.LastName == "" || err != nil || address.Address != body.Email || len(body.Email) > 254 || len(body.Username) < 3 || len(body.Username) > 128 || strings.ContainsAny(body.Username, "\r\n\t") || len(body.FirstName) > 100 || len(body.LastName) > 100 || !validAccountPassword(body.Password) {
		writeErrorJSON(w, http.StatusBadRequest, "Invalid account details")
		return
	}
	hash, err := auth.HashPassword(body.Password)
	if err != nil {
		writeErrorJSON(w, http.StatusInternalServerError, "Internal server error")
		return
	}
	g, ok := s.companyGroup()
	if !ok {
		writeErrorJSON(w, http.StatusServiceUnavailable, "account_directory_unavailable")
		return
	}
	a := &db.CompanyAccountInput{CompanyAccount: db.CompanyAccount{CompanyGUID: g.GUID, Username: body.Username, FirstName: strings.TrimSpace(body.FirstName), LastName: strings.TrimSpace(body.LastName), Email: body.Email, CompanyRole: "user", CreatedBy: actor.Username}, PasswordHash: hash, MustChangePassword: true}
	if err := s.accounts.CreateCompanyAccount(a); err != nil {
		if errors.Is(err, db.ErrAccountSeatLimit) {
			writeJSON(w, http.StatusConflict, map[string]any{"success": false, "code": "seat_limit_exceeded"})
			return
		}
		writeErrorJSON(w, http.StatusBadRequest, "Could not create the account")
		return
	}
	s.logAccount(audit.ActionHelpdeskAccountCreated, actor.Username, a.UserID, g.GUID)
	writeJSON(w, http.StatusCreated, map[string]any{"success": true, "account": a.CompanyAccount})
}
func (s *Server) ownedCompanyAccount(w http.ResponseWriter, r *http.Request, actorID int64) (*db.CompanyAccount, bool) {
	id, err := strconv.ParseInt(r.PathValue("userId"), 10, 64)
	if err != nil || id < 1 {
		writeErrorJSON(w, http.StatusNotFound, "Account not found")
		return nil, false
	}
	a, ok := s.accountCompany(id)
	if !ok {
		writeErrorJSON(w, http.StatusNotFound, "Account not found")
		return nil, false
	}
	if id == actorID {
		writeErrorJSON(w, http.StatusForbidden, "Not available for this account")
		return nil, false
	}
	return a, true
}
func (s *Server) handleCompanyAccountReset(w http.ResponseWriter, r *http.Request) {
	actor, ok := s.requireCompanyManager(w, r, true)
	if !ok {
		return
	}
	a, ok := s.ownedCompanyAccount(w, r, actor.ID)
	if !ok {
		return
	}
	var body struct {
		Password string `json:"password"`
	}
	if err := decodeJSON(w, r, &body, maxJSONBody); err != nil || !validAccountPassword(body.Password) {
		writeErrorJSON(w, http.StatusBadRequest, "Invalid password")
		return
	}
	hash, err := auth.HashPassword(body.Password)
	if err != nil {
		writeErrorJSON(w, http.StatusInternalServerError, "Internal server error")
		return
	}
	if err := s.accounts.ResetCompanyAccountPassword(a.UserID, a.CompanyGUID, hash, true); err != nil {
		writeErrorJSON(w, http.StatusInternalServerError, "Internal server error")
		return
	}
	s.logAccount(audit.ActionHelpdeskAccountPasswordReset, actor.Username, a.UserID, a.CompanyGUID)
	writeJSON(w, http.StatusOK, map[string]any{"success": true})
}
func (s *Server) handleCompanyAccountDisable(w http.ResponseWriter, r *http.Request) {
	actor, ok := s.requireCompanyManager(w, r, true)
	if !ok {
		return
	}
	a, ok := s.ownedCompanyAccount(w, r, actor.ID)
	if !ok {
		return
	}
	if _, err := decodeEmptyBody(w, r, maxJSONBody); err != nil {
		writeErrorJSON(w, http.StatusBadRequest, "Invalid request")
		return
	}
	if err := s.accounts.DisableCompanyAccount(a.UserID, a.CompanyGUID); err != nil {
		writeErrorJSON(w, http.StatusInternalServerError, "Internal server error")
		return
	}
	s.logAccount(audit.ActionHelpdeskAccountDisabled, actor.Username, a.UserID, a.CompanyGUID)
	writeJSON(w, http.StatusOK, map[string]any{"success": true})
}
func (s *Server) handlePasswordChange(w http.ResponseWriter, r *http.Request) {
	_, user, ok := s.requireHelpdeskWrite(w, r)
	if !ok {
		return
	}
	var body struct {
		CurrentPassword string `json:"current_password"`
		Password        string `json:"password"`
	}
	if err := decodeJSON(w, r, &body, maxJSONBody); err != nil || !validAccountPassword(body.Password) || len(body.CurrentPassword) > 200 {
		writeErrorJSON(w, http.StatusBadRequest, "Invalid password")
		return
	}
	if !s.loginLimiter.allow("password:"+user.Username, s.now()) {
		writeErrorJSON(w, http.StatusTooManyRequests, "Too many requests")
		return
	}
	if !auth.VerifyPassword(user.PasswordHash, body.CurrentPassword) || auth.VerifyPassword(user.PasswordHash, body.Password) {
		writeErrorJSON(w, http.StatusBadRequest, "Invalid password")
		return
	}
	hash, err := auth.HashPassword(body.Password)
	if err != nil {
		writeErrorJSON(w, http.StatusInternalServerError, "Internal server error")
		return
	}
	account, ok := s.accountCompany(user.ID)
	if !ok {
		writeErrorJSON(w, http.StatusUnauthorized, "Authentication required")
		return
	}
	if err := s.accounts.ResetCompanyAccountPassword(user.ID, account.CompanyGUID, hash, false); err != nil {
		writeErrorJSON(w, http.StatusInternalServerError, "Internal server error")
		return
	}
	s.logAccount(audit.ActionHelpdeskPasswordChanged, user.Username, user.ID, "")
	s.clearSessionCookies(w, r)
	writeJSON(w, http.StatusOK, map[string]any{"success": true})
}
func (s *Server) handleCompanyAccountUpdate(w http.ResponseWriter, r *http.Request) {
	actor, ok := s.requireCompanyManager(w, r, true)
	if !ok {
		return
	}
	a, ok := s.ownedCompanyAccount(w, r, actor.ID)
	if !ok {
		return
	}
	var body struct {
		FirstName string `json:"first_name"`
		LastName  string `json:"last_name"`
		Email     string `json:"email"`
	}
	if err := decodeJSON(w, r, &body, maxJSONBody); err != nil {
		writeErrorJSON(w, http.StatusBadRequest, "Invalid request")
		return
	}
	body.FirstName, body.LastName, body.Email = strings.TrimSpace(body.FirstName), strings.TrimSpace(body.LastName), strings.TrimSpace(body.Email)
	address, err := mail.ParseAddress(body.Email)
	if body.FirstName == "" || body.LastName == "" || len(body.FirstName) > 100 || len(body.LastName) > 100 || len(body.Email) > 254 || err != nil || address.Address != body.Email {
		writeErrorJSON(w, http.StatusBadRequest, "Invalid account details")
		return
	}
	a.FirstName, a.LastName, a.Email = body.FirstName, body.LastName, body.Email
	if err := s.accounts.UpdateCompanyAccount(&db.CompanyAccountInput{CompanyAccount: *a, ExistingCompanyGUID: a.CompanyGUID}); err != nil {
		writeErrorJSON(w, http.StatusNotFound, "Account not found")
		return
	}
	s.logAccount(audit.ActionHelpdeskAccountUpdated, actor.Username, a.UserID, a.CompanyGUID)
	writeJSON(w, http.StatusOK, map[string]any{"success": true, "account": a})
}

func (s *Server) logAccount(action audit.Action, actor string, id int64, company string) {
	if s.audit != nil {
		s.audit.Log(action, actor, strconv.FormatInt(id, 10), map[string]string{"company_guid": company})
	}
}
