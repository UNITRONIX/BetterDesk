// Package clientpanel is the public customer (helpdesk) panel: a standalone
// web application with its own listener, session store, cookies, views and
// narrow JSON API. It deliberately shares no routes, templates or assets with
// the administrator console.
//
// Isolation is enforced on every request: only helpdesk accounts can sign in,
// only customer-panel cookies are read, session records are bound to the
// company served by the listener, and every unregistered path - including
// admin console/API paths - is answered with 404.
package clientpanel

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"html/template"
	"io"
	"log"
	"mime"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/unitronix/betterdesk-server/audit"
	"github.com/unitronix/betterdesk-server/auth"
	"github.com/unitronix/betterdesk-server/config"
	"github.com/unitronix/betterdesk-server/db"
	eventsModule "github.com/unitronix/betterdesk-server/events"
)

const (
	// SessionCookieName and CSRFCookieName are distinct from the admin console
	// cookies so a cookie from one panel can never authenticate the other.
	SessionCookieName = "bd_helpdesk_sid"
	CSRFCookieName    = "bd_helpdesk_csrf"

	defaultSessionTTL = 12 * time.Hour
	defaultIdleTTL    = 30 * time.Minute
	maxLoginBody      = 16 << 10
	maxJSONBody       = 64 << 10
	maxUserAgent      = 200
)

var dummyPasswordOnce sync.Once
var dummyPasswordHash string
var dummyPasswordError error

// UserStore is the narrow account surface the client panel needs.
type UserStore interface {
	GetUser(username string) (*db.User, error)
	UpdateUserLogin(id int64) error
}

// CompanyLookup resolves an active company group from a hashed download token.
// *db.SQLiteDB and *db.PostgresDB satisfy it.
type CompanyLookup interface {
	GetCompanyGroupByTokenHash(hash string) (*db.CompanyGroup, error)
}

// Options configures one customer-panel instance (one company per listener).
type Options struct {
	Company   string
	Accounts  db.CompanyAccountStore
	Directory interface {
		GetCompanyGroupBySlug(string) (*db.CompanyGroup, error)
	}
	Audit                   *audit.Logger
	AttachmentDir           string
	AttachmentMaxBytes      int64
	AttachmentMaxTotalBytes int64
	AttachmentMaxCount      int
	Users                   UserStore
	Sessions                db.HelpdeskClientSessionStore
	// Tickets backs the helpdesk ticket pages and /api/helpdesk/tickets.
	Tickets db.PanelTicketStore
	// Events fans out ticket chat messages. When nil the panel uses a private
	// bus, which keeps tests and single-listener setups working.
	Events *eventsModule.Bus
	// Companies enables company download pages. When nil those routes 404.
	Companies CompanyLookup
	// DownloadDir holds the generic client installers offered on download pages.
	DownloadDir string
	// APIURL is the public Go API base URL embedded in the enrollment deep link.
	APIURL string
	// ClientIP resolves the caller address for rate limiting. When nil the
	// socket peer is used. Wire the proxy-aware resolver in main.go.
	ClientIP func(*http.Request) string
	Now      func() time.Time

	SessionTTL    time.Duration
	IdleTTL       time.Duration
	LoginLimit    int // attempts per LoginWindow per IP/account; 0 uses default
	LoginWindow   time.Duration
	RequestLimit  int // API requests per RequestWindow per IP; 0 uses default
	RequestWindow time.Duration
	PageLimit     int // page requests per PageWindow per IP; 0 uses default
	PageWindow    time.Duration
	MessageLimit  int // chat messages per MessageWindow per session; 0 uses default
	MessageWindow time.Duration
}

// Server is the standalone customer-panel HTTP application.
type Server struct {
	company   string
	accounts  db.CompanyAccountStore
	directory interface {
		GetCompanyGroupBySlug(string) (*db.CompanyGroup, error)
	}
	audit                   *audit.Logger
	attachmentDir           string
	attachmentMaxBytes      int64
	attachmentMaxTotalBytes int64
	attachmentMaxCount      int
	attachmentMu            sync.Mutex
	accountsLimiter         *windowLimiter
	uploadLimiter           *windowLimiter
	users                   UserStore
	sessions                db.HelpdeskClientSessionStore
	tickets                 db.PanelTicketStore
	events                  *eventsModule.Bus
	companies               CompanyLookup
	downloadDir             string
	apiURL                  string
	tmpl                    *template.Template
	mux                     *http.ServeMux
	clientIP                func(*http.Request) string
	now                     func() time.Time

	sessionTTL time.Duration
	idleTTL    time.Duration

	loginLimiter   *windowLimiter
	requestLimiter *windowLimiter
	pageLimiter    *windowLimiter
	messageLimiter *windowLimiter
}

// New builds a customer-panel application for one company.
func New(opts Options) (*Server, error) {
	dummyPasswordOnce.Do(func() {
		dummyPasswordHash, dummyPasswordError = auth.HashPassword("unusable-customer-login-placeholder")
	})
	if dummyPasswordError != nil {
		return nil, dummyPasswordError
	}
	if opts.Users == nil {
		return nil, errors.New("clientpanel: Users store is required")
	}
	if opts.Sessions == nil {
		return nil, errors.New("clientpanel: Sessions store is required")
	}
	company, err := config.NormalizeHelpdeskCompany(opts.Company)
	if err != nil {
		return nil, err
	}
	tmpl, err := parseTemplates()
	if err != nil {
		return nil, err
	}
	sessionTTL := opts.SessionTTL
	if sessionTTL <= 0 {
		sessionTTL = defaultSessionTTL
	}
	idleTTL := opts.IdleTTL
	if idleTTL <= 0 {
		idleTTL = defaultIdleTTL
	}
	loginLimit := opts.LoginLimit
	if loginLimit <= 0 {
		loginLimit = 5
	}
	loginWindow := opts.LoginWindow
	if loginWindow <= 0 {
		loginWindow = 5 * time.Minute
	}
	requestLimit := opts.RequestLimit
	if requestLimit <= 0 {
		requestLimit = 180
	}
	requestWindow := opts.RequestWindow
	if requestWindow <= 0 {
		requestWindow = time.Minute
	}
	pageLimit := opts.PageLimit
	if pageLimit <= 0 {
		pageLimit = 120
	}
	pageWindow := opts.PageWindow
	if pageWindow <= 0 {
		pageWindow = time.Minute
	}
	messageLimit := opts.MessageLimit
	if messageLimit <= 0 {
		messageLimit = 30
	}
	messageWindow := opts.MessageWindow
	if messageWindow <= 0 {
		messageWindow = time.Minute
	}
	eventBus := opts.Events
	if eventBus == nil {
		eventBus = eventsModule.NewBus()
	}
	clientIP := opts.ClientIP
	if clientIP == nil {
		clientIP = remoteIP
	}
	now := opts.Now
	if now == nil {
		now = time.Now
	}

	if opts.Accounts == nil {
		opts.Accounts, _ = opts.Users.(db.CompanyAccountStore)
	}
	if opts.Directory == nil {
		opts.Directory, _ = opts.Users.(interface {
			GetCompanyGroupBySlug(string) (*db.CompanyGroup, error)
		})
	}
	if opts.AttachmentMaxBytes <= 0 {
		opts.AttachmentMaxBytes = 10 << 20
	}
	if opts.AttachmentMaxTotalBytes <= 0 {
		opts.AttachmentMaxTotalBytes = 25 << 20
	}
	if opts.AttachmentMaxCount <= 0 {
		opts.AttachmentMaxCount = 10
	}
	s := &Server{
		accounts: opts.Accounts, directory: opts.Directory, audit: opts.Audit,
		attachmentDir: opts.AttachmentDir, attachmentMaxBytes: opts.AttachmentMaxBytes,
		attachmentMaxTotalBytes: opts.AttachmentMaxTotalBytes, attachmentMaxCount: opts.AttachmentMaxCount,
		accountsLimiter: newWindowLimiter(30, time.Hour), uploadLimiter: newWindowLimiter(30, time.Minute),
		company:        company,
		users:          opts.Users,
		sessions:       opts.Sessions,
		tickets:        opts.Tickets,
		events:         eventBus,
		companies:      opts.Companies,
		downloadDir:    strings.TrimSpace(opts.DownloadDir),
		apiURL:         strings.TrimRight(strings.TrimSpace(opts.APIURL), "/"),
		tmpl:           tmpl,
		clientIP:       clientIP,
		now:            now,
		sessionTTL:     sessionTTL,
		idleTTL:        idleTTL,
		loginLimiter:   newWindowLimiter(loginLimit, loginWindow),
		requestLimiter: newWindowLimiter(requestLimit, requestWindow),
		pageLimiter:    newWindowLimiter(pageLimit, pageWindow),
		messageLimiter: newWindowLimiter(messageLimit, messageWindow),
	}
	s.mux = s.routes()
	return s, nil
}

// Company reports which company this listener serves.
func (s *Server) Company() string { return s.company }

func (s *Server) routes() *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", s.handleHealthz)
	mux.HandleFunc("GET /login", s.handleLoginPage)
	mux.HandleFunc("GET /{$}", s.handleOverviewPage)
	mux.HandleFunc("GET /tickets", s.handleTicketsPage)
	mux.HandleFunc("GET /tickets/new", s.handleTicketNewPage)
	mux.HandleFunc("GET /tickets/{id}", s.handleTicketDetailPage)
	mux.HandleFunc("GET /assets/{name}", s.handleAsset)
	mux.HandleFunc("GET /company/{slug}/download/{token}", s.handleCompanyDownloadPage)
	mux.HandleFunc("GET /company/{slug}/download/{token}/file/{name}", s.handleCompanyDownloadFile)
	mux.HandleFunc("POST /api/helpdesk/session", s.handleLogin)
	mux.HandleFunc("GET /api/helpdesk/session", s.handleSession)
	mux.HandleFunc("POST /api/helpdesk/session/logout", s.handleLogout)
	mux.HandleFunc("DELETE /api/helpdesk/session", s.handleLogout)
	mux.HandleFunc("GET /api/helpdesk/tickets", s.handleTickets)
	mux.HandleFunc("POST /api/helpdesk/tickets", s.handleTicketCreate)
	mux.HandleFunc("GET /api/helpdesk/tickets/{id}", s.handleTicketDetail)
	mux.HandleFunc("POST /api/helpdesk/tickets/{id}/comments", s.handleTicketCommentCreate)
	mux.HandleFunc("GET /api/helpdesk/events", s.handleHelpdeskEvents)
	mux.HandleFunc("POST /api/helpdesk/tickets/{id}/attachments", s.handleAttachmentCreate)
	mux.HandleFunc("GET /api/helpdesk/tickets/{id}/attachments", s.handleAttachments)
	mux.HandleFunc("GET /api/helpdesk/attachments/{public_id}", s.handleAttachmentDownload)
	mux.HandleFunc("GET /company/accounts", s.handleCompanyAccountsPage)
	mux.HandleFunc("GET /api/helpdesk/company/accounts", s.handleCompanyAccounts)
	mux.HandleFunc("POST /api/helpdesk/company/accounts", s.handleCompanyAccountCreate)
	mux.HandleFunc("PUT /api/helpdesk/company/accounts/{userId}", s.handleCompanyAccountUpdate)
	mux.HandleFunc("POST /api/helpdesk/company/accounts/{userId}/reset-password", s.handleCompanyAccountReset)
	mux.HandleFunc("POST /api/helpdesk/company/accounts/{userId}/disable", s.handleCompanyAccountDisable)
	mux.HandleFunc("GET /account/password", s.handlePasswordPage)
	mux.HandleFunc("POST /api/helpdesk/password", s.handlePasswordChange)
	mux.HandleFunc("/", s.handleNotFound)
	return mux
}

// ServeHTTP applies security headers, request budgets and dispatches to the
// customer-panel mux. Anything not registered there is a 404; admin panel
// routes cannot be reached through this application.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	writeSecurityHeaders(w, r)
	now := s.now()
	ip := s.clientIP(r)

	if strings.HasPrefix(r.URL.Path, "/api/") {
		if !s.requestLimiter.allow(ip, now) {
			writeErrorJSON(w, http.StatusTooManyRequests, "Too many requests")
			return
		}
	} else if r.Method == http.MethodGet || r.Method == http.MethodHead {
		if !s.pageLimiter.allow(ip, now) {
			writeErrorJSON(w, http.StatusTooManyRequests, "Too many requests")
			return
		}
	}

	_, pattern := s.mux.Handler(r)
	if pattern != "/" && !passwordChangeExempt(r.URL.Path) {
		if session, _, ok := s.authenticate(r); ok && session.RequiresPasswordChange {
			if strings.HasPrefix(r.URL.Path, "/api/") {
				writeErrorJSON(w, http.StatusForbidden, "password_change_required")
			} else {
				http.Redirect(w, r, "/account/password", http.StatusSeeOther)
			}
			return
		}
	}
	s.mux.ServeHTTP(w, r)
}

func (s *Server) handleHealthz(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = io.WriteString(w, "ok\n")
}

func (s *Server) handleLoginPage(w http.ResponseWriter, r *http.Request) {
	if _, _, ok := s.authenticate(r); ok {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	s.render(w, http.StatusOK, "login.html", struct{ Company string }{Company: s.company})
}

func (s *Server) renderHelpdeskPage(w http.ResponseWriter, r *http.Request, templateName string, ticketID int64) {
	session, user, ok := s.authenticate(r)
	if !ok {
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return
	}
	s.render(w, http.StatusOK, templateName, helpdeskPageData{
		Company: s.company, Username: user.Username, CSRF: session.CSRF,
		Page: strings.TrimSuffix(templateName, ".html"), TicketID: ticketID,
		Manager: s.isCompanyManager(user.ID), MaxAttachmentBytes: s.attachmentMaxBytes,
		MaxAttachmentTotalBytes: s.attachmentMaxTotalBytes, MaxAttachmentCount: s.attachmentMaxCount,
	})
}

func (s *Server) handleOverviewPage(w http.ResponseWriter, r *http.Request) {
	s.renderHelpdeskPage(w, r, "overview.html", 0)
}

func (s *Server) handleTicketsPage(w http.ResponseWriter, r *http.Request) {
	s.renderHelpdeskPage(w, r, "tickets.html", 0)
}

func (s *Server) handleTicketNewPage(w http.ResponseWriter, r *http.Request) {
	s.renderHelpdeskPage(w, r, "ticket_new.html", 0)
}

func (s *Server) handleTicketDetailPage(w http.ResponseWriter, r *http.Request) {
	id, ok := parseHelpdeskTicketID(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	s.renderHelpdeskPage(w, r, "ticket_detail.html", id)
}

func (s *Server) handleAsset(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	var contentType string
	switch name {
	case "helpdesk-client.css":
		contentType = "text/css; charset=utf-8"
	case "helpdesk-client.js":
		contentType = "application/javascript; charset=utf-8"
	default:
		http.NotFound(w, r)
		return
	}
	data, err := readAsset(name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Cache-Control", "public, max-age=3600")
	_, _ = w.Write(data)
}

func (s *Server) handleCompanyDownloadPage(w http.ResponseWriter, r *http.Request) {
	group, token, ok := s.resolveCompanyDownload(w, r)
	if !ok {
		return
	}
	w.Header().Set("X-Robots-Tag", "noindex, nofollow")
	base := "/company/" + url.PathEscape(group.Slug) + "/download/" + url.PathEscape(token)
	files := make([]companyDownloadFile, 0, 4)
	if s.downloadDir != "" {
		if entries, err := os.ReadDir(s.downloadDir); err == nil {
			for _, entry := range entries {
				name := entry.Name()
				if !entry.Type().IsRegular() || !safeDownloadName(name) || strings.HasPrefix(name, ".") {
					continue
				}
				files = append(files, companyDownloadFile{
					Name: name,
					URL:  base + "/file/" + url.PathEscape(name),
				})
			}
		} else {
			log.Printf("[helpdesk-client] download directory unavailable: %v", err)
		}
	}
	query := url.Values{}
	query.Set("company_token", token)
	if s.apiURL != "" {
		query.Set("server", s.apiURL)
	}
	enrollURL := "betterdesk://enroll?" + query.Encode()
	s.render(w, http.StatusOK, "company-download.html", companyDownloadView{
		Company:   group.Name,
		Slug:      group.Slug,
		EnrollURL: template.URL(enrollURL),
		Files:     files,
	})
}

func (s *Server) handleCompanyDownloadFile(w http.ResponseWriter, r *http.Request) {
	_, _, ok := s.resolveCompanyDownload(w, r)
	if !ok {
		return
	}
	name := r.PathValue("name")
	if !safeDownloadName(name) || s.downloadDir == "" {
		http.NotFound(w, r)
		return
	}
	fullPath := filepath.Join(s.downloadDir, name)
	info, err := os.Lstat(fullPath)
	if err != nil || !info.Mode().IsRegular() {
		http.NotFound(w, r)
		return
	}
	file, err := os.Open(fullPath)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer file.Close()
	disposition := mime.FormatMediaType("attachment", map[string]string{"filename": name})
	if disposition == "" {
		disposition = "attachment"
	}
	w.Header().Set("X-Robots-Tag", "noindex, nofollow")
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", disposition)
	w.Header().Set("Cache-Control", "private, no-store")
	_, _ = io.Copy(w, file)
}

func (s *Server) resolveCompanyDownload(w http.ResponseWriter, r *http.Request) (*db.CompanyGroup, string, bool) {
	slug := strings.ToLower(strings.TrimSpace(r.PathValue("slug")))
	token := strings.TrimSpace(r.PathValue("token"))
	if s.companies == nil || !validDownloadSlug(slug) || !validDownloadToken(token) {
		s.writeDownloadNotFound(w)
		return nil, "", false
	}
	group, err := s.companies.GetCompanyGroupByTokenHash(db.HashCompanyGroupToken(token))
	if err != nil {
		log.Printf("[helpdesk-client] company download lookup failed: %v", err)
		s.writeDownloadNotFound(w)
		return nil, "", false
	}
	if group == nil || !group.TokenActive || group.Slug != slug {
		s.writeDownloadNotFound(w)
		return nil, "", false
	}
	return group, token, true
}

func (s *Server) writeDownloadNotFound(w http.ResponseWriter) {
	w.Header().Set("X-Robots-Tag", "noindex, nofollow")
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(http.StatusNotFound)
	_, _ = io.WriteString(w, "Not found\n")
}

func validDownloadSlug(slug string) bool {
	if slug == "" || len(slug) > 64 {
		return false
	}
	for _, r := range slug {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '.' || r == '_' || r == '-' {
			continue
		}
		return false
	}
	return true
}

func validDownloadToken(token string) bool {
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

func safeDownloadName(name string) bool {
	if name == "" || name == "." || name == ".." || strings.HasPrefix(name, ".") || len(name) > 200 ||
		strings.ContainsAny(name, `/\`) || strings.ContainsRune(name, 0) {
		return false
	}
	return filepath.Base(name) == name
}

type companyDownloadFile struct {
	Name string
	URL  string
}

type companyDownloadView struct {
	Company   string
	Slug      string
	EnrollURL template.URL
	Files     []companyDownloadFile
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	if !sameOrigin(r) {
		writeErrorJSON(w, http.StatusForbidden, "Cross-origin request rejected")
		return
	}
	contentType := strings.ToLower(r.Header.Get("Content-Type"))
	if !strings.HasPrefix(contentType, "application/json") {
		writeErrorJSON(w, http.StatusUnsupportedMediaType, "Content-Type must be application/json")
		return
	}
	now := s.now()
	ip := s.clientIP(r)
	if !s.loginLimiter.allow("ip:"+ip, now) {
		writeErrorJSON(w, http.StatusTooManyRequests, "Too many login attempts")
		return
	}
	var body struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := decodeJSON(w, r, &body, maxLoginBody); err != nil {
		writeErrorJSON(w, http.StatusBadRequest, "Invalid request")
		return
	}
	username := strings.TrimSpace(body.Username)
	if username == "" || body.Password == "" || len(username) > 128 || len(body.Password) > 200 {
		writeErrorJSON(w, http.StatusUnauthorized, "Invalid credentials")
		return
	}
	if !s.loginLimiter.allow("user:"+strings.ToLower(username), now) {
		writeErrorJSON(w, http.StatusTooManyRequests, "Too many login attempts")
		return
	}

	user, err := s.users.GetUser(username)
	if err != nil {
		log.Printf("[helpdesk-client] user lookup failed: %v", err)
		writeErrorJSON(w, http.StatusInternalServerError, "Internal server error")
		return
	}
	// Every failure (unknown account, wrong password, non-helpdesk account,
	// non-local provider) returns the same 401 body so the public endpoint
	// cannot be used to enumerate accounts or roles.
	passwordHash := dummyPasswordHash
	eligible := user != nil && user.Role == auth.RoleHelpdesk && localProvider(user.AuthProvider)
	if eligible {
		passwordHash = user.PasswordHash
	}
	passwordValid := auth.VerifyPassword(passwordHash, body.Password)
	if !eligible || !passwordValid {
		writeErrorJSON(w, http.StatusUnauthorized, "Invalid credentials")
		return
	}

	if _, ok := s.accountCompany(user.ID); !ok {
		writeErrorJSON(w, http.StatusUnauthorized, "Invalid credentials")
		return
	}
	mustChange, err := s.accounts.GetUserMustChangePassword(user.ID)
	if err != nil {
		writeErrorJSON(w, http.StatusInternalServerError, "Internal server error")
		return
	}
	sessionID, err := randomToken(32)
	if err != nil {
		writeErrorJSON(w, http.StatusInternalServerError, "Internal server error")
		return
	}
	csrf, err := randomToken(16)
	if err != nil {
		writeErrorJSON(w, http.StatusInternalServerError, "Internal server error")
		return
	}
	_, _ = s.sessions.DeleteExpiredHelpdeskClientSessions(now)
	session := &db.HelpdeskClientSession{
		RequiresPasswordChange: mustChange,
		ID:                     sessionID,
		Username:               user.Username,
		Company:                s.company,
		CSRF:                   csrf,
		CreatedAt:              now,
		LastSeen:               now,
		ExpiresAt:              now.Add(s.sessionTTL),
		IP:                     ip,
		UserAgent:              truncate(r.UserAgent(), maxUserAgent),
	}
	if err := s.sessions.CreateHelpdeskClientSession(session); err != nil {
		log.Printf("[helpdesk-client] create session failed: %v", err)
		writeErrorJSON(w, http.StatusInternalServerError, "Internal server error")
		return
	}
	_ = s.users.UpdateUserLogin(user.ID)
	s.setSessionCookies(w, r, sessionID, csrf, int(s.sessionTTL.Seconds()))
	writeJSON(w, http.StatusOK, map[string]any{
		"success":                  true,
		"user":                     map[string]string{"username": user.Username, "company": s.company},
		"csrf":                     csrf,
		"requires_password_change": mustChange,
	})
}

func (s *Server) handleSession(w http.ResponseWriter, r *http.Request) {
	session, user, ok := s.authenticate(r)
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"success": false, "authenticated": false})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"success":       true,
		"authenticated": true,
		"user":          map[string]string{"username": user.Username, "company": s.company},
		"csrf":          session.CSRF,
	})
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	if !sameOrigin(r) {
		writeErrorJSON(w, http.StatusForbidden, "Cross-origin request rejected")
		return
	}
	if session, _, ok := s.authenticate(r); ok {
		if !s.csrfValid(r, session) {
			writeErrorJSON(w, http.StatusForbidden, "Invalid CSRF token")
			return
		}
		_ = s.sessions.DeleteHelpdeskClientSession(session.ID)
	}
	s.clearSessionCookies(w, r)
	writeJSON(w, http.StatusOK, map[string]any{"success": true})
}

func (s *Server) handleNotFound(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, "/api/") {
		writeErrorJSON(w, http.StatusNotFound, "Not found")
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(http.StatusNotFound)
	_, _ = io.WriteString(w, "Not found\n")
}

// authenticate resolves the customer-panel session cookie and re-checks the
// account on every request: it must still exist, still be a helpdesk account,
// and still belong to the company this listener serves.
func (s *Server) authenticate(r *http.Request) (*db.HelpdeskClientSession, *db.User, bool) {
	cookie, err := r.Cookie(SessionCookieName)
	if err != nil || cookie.Value == "" {
		return nil, nil, false
	}
	session, err := s.sessions.GetHelpdeskClientSession(cookie.Value)
	if err != nil || session == nil {
		return nil, nil, false
	}
	if session.Company != s.company {
		return nil, nil, false
	}
	now := s.now()
	if !session.ExpiresAt.After(now) || !session.CreatedAt.Add(s.sessionTTL).After(now) {
		_ = s.sessions.DeleteHelpdeskClientSession(session.ID)
		return nil, nil, false
	}
	user, err := s.users.GetUser(session.Username)
	if err != nil || user == nil || user.Role != auth.RoleHelpdesk {
		_ = s.sessions.DeleteHelpdeskClientSession(session.ID)
		return nil, nil, false
	}
	if !localProvider(user.AuthProvider) {
		return nil, nil, false
	}
	if _, ok := s.accountCompany(user.ID); !ok {
		return nil, nil, false
	}
	mustChange, err := s.accounts.GetUserMustChangePassword(user.ID)
	if err != nil {
		return nil, nil, false
	}
	session.RequiresPasswordChange = mustChange
	expiresAt := now.Add(s.idleTTL)
	absolute := session.CreatedAt.Add(s.sessionTTL)
	if expiresAt.After(absolute) {
		expiresAt = absolute
	}
	_ = s.sessions.TouchHelpdeskClientSession(session.ID, expiresAt)
	session.LastSeen = now
	session.ExpiresAt = expiresAt
	return session, user, true
}

func (s *Server) csrfValid(r *http.Request, session *db.HelpdeskClientSession) bool {
	if r.Method == http.MethodGet || r.Method == http.MethodHead || r.Method == http.MethodOptions {
		return true
	}
	header := strings.TrimSpace(r.Header.Get("X-CSRF-Token"))
	if header == "" || session.CSRF == "" || len(header) != len(session.CSRF) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(header), []byte(session.CSRF)) == 1
}

func (s *Server) setSessionCookies(w http.ResponseWriter, r *http.Request, sessionID, csrf string, maxAge int) {
	secure := isHTTPS(r)
	http.SetCookie(w, &http.Cookie{
		Name: SessionCookieName, Value: sessionID, Path: "/", HttpOnly: true,
		SameSite: http.SameSiteLaxMode, Secure: secure, MaxAge: maxAge,
	})
	http.SetCookie(w, &http.Cookie{
		Name: CSRFCookieName, Value: csrf, Path: "/", HttpOnly: false,
		SameSite: http.SameSiteLaxMode, Secure: secure, MaxAge: maxAge,
	})
}

func (s *Server) clearSessionCookies(w http.ResponseWriter, r *http.Request) {
	secure := isHTTPS(r)
	http.SetCookie(w, &http.Cookie{
		Name: SessionCookieName, Value: "", Path: "/", MaxAge: -1, HttpOnly: true,
		SameSite: http.SameSiteLaxMode, Secure: secure,
	})
	http.SetCookie(w, &http.Cookie{
		Name: CSRFCookieName, Value: "", Path: "/", MaxAge: -1,
		SameSite: http.SameSiteLaxMode, Secure: secure,
	})
}

func (s *Server) render(w http.ResponseWriter, status int, name string, data any) {
	var buf strings.Builder
	if err := s.tmpl.ExecuteTemplate(&buf, name, data); err != nil {
		log.Printf("[helpdesk-client] render %s: %v", name, err)
		http.Error(w, "Internal server error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, buf.String())
}

func writeSecurityHeaders(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data:; connect-src 'self'; object-src 'none'; base-uri 'self'; form-action 'self'; frame-ancestors 'none'")
	h.Set("X-Frame-Options", "DENY")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Permissions-Policy", "geolocation=(), microphone=(), camera=(), payment=(), usb=()")
	h.Set("Cache-Control", "no-store")
	if isHTTPS(r) {
		h.Set("Strict-Transport-Security", "max-age=31536000; includeSubDomains")
	}
}

func writeJSON(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(data)
}

func writeErrorJSON(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]any{"success": false, "error": message})
}

func decodeJSON(w http.ResponseWriter, r *http.Request, dst any, maxBytes int64) error {
	r.Body = http.MaxBytesReader(w, r.Body, maxBytes)
	decoder := json.NewDecoder(r.Body)
	if err := decoder.Decode(dst); err != nil {
		return err
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return errors.New("request must contain one JSON value")
	}
	return nil
}

// decodeEmptyBody enforces the body limit on endpoints that do not take input
// while still rejecting oversized or malformed payloads early.
func decodeEmptyBody(w http.ResponseWriter, r *http.Request, maxBytes int64) (int64, error) {
	if r.Body == nil || r.ContentLength == 0 {
		return 0, nil
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxBytes)
	return io.Copy(io.Discard, r.Body)
}

func sameOrigin(r *http.Request) bool {
	origin := strings.TrimSpace(r.Header.Get("Origin"))
	if origin == "" {
		return true
	}
	parsed, err := url.Parse(origin)
	if err != nil || parsed.Host == "" {
		return false
	}
	return strings.EqualFold(parsed.Host, r.Host)
}

func isHTTPS(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	return strings.EqualFold(strings.TrimSpace(r.Header.Get("X-Forwarded-Proto")), "https")
}

func localProvider(provider string) bool {
	return provider == "" || provider == db.AuthProviderLocal
}

func remoteIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func randomToken(n int) (string, error) {
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

func truncate(value string, max int) string {
	if len(value) <= max {
		return value
	}
	return value[:max]
}

// windowLimiter is a small per-key sliding-window limiter without background
// goroutines, so a closed listener leaks nothing.
type windowLimiter struct {
	mu      sync.Mutex
	limit   int
	window  time.Duration
	entries map[string][]time.Time
	swept   time.Time
}

func newWindowLimiter(limit int, window time.Duration) *windowLimiter {
	return &windowLimiter{limit: limit, window: window, entries: map[string][]time.Time{}}
}

func (l *windowLimiter) allow(key string, now time.Time) bool {
	if l == nil || l.limit <= 0 {
		return true
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	cutoff := now.Add(-l.window)
	if now.Sub(l.swept) >= l.window {
		for k, stamps := range l.entries {
			fresh := stamps[:0]
			for _, stamp := range stamps {
				if stamp.After(cutoff) {
					fresh = append(fresh, stamp)
				}
			}
			if len(fresh) == 0 {
				delete(l.entries, k)
			} else {
				l.entries[k] = fresh
			}
		}
		l.swept = now
	}
	stamps := l.entries[key]
	fresh := stamps[:0]
	for _, stamp := range stamps {
		if stamp.After(cutoff) {
			fresh = append(fresh, stamp)
		}
	}
	if len(fresh) >= l.limit {
		l.entries[key] = fresh
		return false
	}
	l.entries[key] = append(fresh, now)
	return true
}
