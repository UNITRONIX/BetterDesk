// Console browser sessions.
//
// Sessions live in the database (db.PanelSessionStore) so a sign-in survives a
// server restart and every panel endpoint can authenticate a cookie, not only
// the three session routes. The previous implementation kept them in a
// process-local map, which meant:
//
//   - a restart signed every operator out;
//   - authenticateRequest never consulted the cookie, so CONSOLE_UI=go could not
//     authorize a single API call;
//   - accounts with an authenticator app could not use the console at all.
package api

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/unitronix/betterdesk-server/audit"
	"github.com/unitronix/betterdesk-server/auth"
	"github.com/unitronix/betterdesk-server/db"
)

const (
	browserSessionCookie = "bd_console_session"
	browserCSRFCookie    = "bd_console_csrf"

	// browserSessionTTL is the absolute lifetime of a console session.
	browserSessionTTL = 8 * time.Hour
	// browserSessionIdleTTL is how long a session survives without a request.
	// Every authenticated request extends it back to at least this far.
	browserSessionIdleTTL = 30 * time.Minute
	// browserSessionMaxPerUser caps concurrent console sessions per account.
	// 0 disables the cap.
	browserSessionMaxPerUser = 10
	// browserTOTPPendingTTL bounds how long a half-authenticated login may sit
	// before the code has to be entered again.
	browserTOTPPendingTTL = 5 * time.Minute
)

// errNoPanelSessionStore is returned when the selected database engine does not
// implement db.PanelSessionStore. It only happens with test doubles.
var errNoPanelSessionStore = errors.New("api: database does not implement panel session storage")

// browserSessionStore is the API-level wrapper around db.PanelSessionStore plus
// the short-lived half-authenticated login state that has no place in the
// database (it carries no authorization and expires in minutes).
type browserSessionStore struct {
	store db.PanelSessionStore
	// handoffs shares half-authenticated login state between instances. It is
	// optional so test doubles that only implement PanelSessionStore keep using
	// the in-process map.
	handoffs db.ClusterStore

	mu            sync.Mutex
	pendingTOTP   map[string]browserTOTPPending
	lastSweepTime time.Time
}

const browserPendingHandoffKind = "panel_totp"

type browserPendingHandoff struct {
	Username  string    `json:"username"`
	ReturnURL string    `json:"return_url,omitempty"`
	AllowSkip bool      `json:"allow_skip,omitempty"`
	ExpiresAt time.Time `json:"expires_at"`
}

func browserPendingKey(token string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(token)))
	return hex.EncodeToString(sum[:])
}

type browserTOTPPending struct {
	Username  string
	ReturnURL string
	// AllowSkip marks pendings created from an OIDC login: the "2FA
	// recommended" step offers "continue without 2FA". Password logins never
	// set it — skipping there would bypass the code entirely.
	AllowSkip bool
	ExpiresAt time.Time
}

func newBrowserSessionStore(store db.PanelSessionStore) *browserSessionStore {
	s := &browserSessionStore{
		store:       store,
		pendingTOTP: map[string]browserTOTPPending{},
	}
	if handoffs, ok := store.(db.ClusterStore); ok {
		s.handoffs = handoffs
	}
	return s
}

// create persists a new session and returns its id.
func (s *browserSessionStore) create(session *db.PanelSession) error {
	if s.store == nil {
		return errNoPanelSessionStore
	}
	return s.store.CreatePanelSession(session)
}

// get returns a live session, or ok=false when it is unknown or expired.
func (s *browserSessionStore) get(id string) (*db.PanelSession, bool) {
	if s.store == nil {
		return nil, false
	}
	session, err := s.store.GetPanelSession(id)
	if err != nil || session == nil {
		return nil, false
	}
	return session, true
}

// touch extends the idle window. Failures are not fatal for the request: an
// unreachable database during a read-only call must not sign the operator out.
func (s *browserSessionStore) touch(id string) {
	if s.store == nil {
		return
	}
	expiresAt := time.Now().Add(browserSessionIdleTTL)
	if max := time.Now().Add(browserSessionTTL); expiresAt.After(max) {
		expiresAt = max
	}
	_ = s.store.TouchPanelSession(id, expiresAt)
}

func (s *browserSessionStore) delete(id string) {
	if s.store == nil {
		return
	}
	_ = s.store.DeletePanelSession(id)
}

func (s *browserSessionStore) deleteForUser(username string) {
	if s.store == nil {
		return
	}
	_ = s.store.DeletePanelSessionsForUser(username)
}

func (s *browserSessionStore) countForUser(username string) int {
	if s.store == nil {
		return 0
	}
	count, err := s.store.CountPanelSessionsForUser(username, time.Now())
	if err != nil {
		return 0
	}
	return count
}

// prune removes expired rows and stale pending logins. Called on login and by a
// periodic janitor so an idle instance does not accumulate rows.
func (s *browserSessionStore) prune() {
	if s.store != nil {
		_, _ = s.store.DeleteExpiredPanelSessions(time.Now())
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	if s.handoffs != nil {
		_ = s.handoffs.PruneAuthHandoffs(now.UTC())
	}
	for token, pending := range s.pendingTOTP {
		if !pending.ExpiresAt.After(now) {
			delete(s.pendingTOTP, token)
		}
	}
	s.lastSweepTime = now
}

func (s *browserSessionStore) putPending(token string, pending browserTOTPPending) {
	if s.handoffs != nil {
		raw, err := json.Marshal(browserPendingHandoff{
			Username:  pending.Username,
			ReturnURL: pending.ReturnURL,
			AllowSkip: pending.AllowSkip,
			ExpiresAt: pending.ExpiresAt,
		})
		if err == nil {
			if err := s.handoffs.PutAuthHandoff(browserPendingHandoffKind, browserPendingKey(token), string(raw), pending.ExpiresAt); err == nil {
				return
			} else {
				log.Printf("[api] shared pending login storage failed, using process-local state: %v", err)
			}
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pendingTOTP[token] = pending
}

func (s *browserSessionStore) putPendingTOTP(token, username string) {
	s.putPending(token, browserTOTPPending{Username: username, ExpiresAt: time.Now().Add(browserTOTPPendingTTL)})
}

// putPendingOIDCTOTP parks an SSO-verified login that may confirm or skip the
// second factor.
func (s *browserSessionStore) putPendingOIDCTOTP(token, username, returnURL string) {
	s.putPending(token, browserTOTPPending{
		Username:  username,
		ReturnURL: returnURL,
		AllowSkip: true,
		ExpiresAt: time.Now().Add(browserTOTPPendingTTL),
	})
}

func (s *browserSessionStore) takePendingTOTP(token string) (browserTOTPPending, bool) {
	if s.handoffs != nil {
		raw, ok, err := s.handoffs.TakeAuthHandoff(browserPendingHandoffKind, browserPendingKey(token), time.Now().UTC())
		if err != nil {
			log.Printf("[api] shared pending login lookup failed, falling back to process-local state: %v", err)
		} else if ok {
			var stored browserPendingHandoff
			if json.Unmarshal([]byte(raw), &stored) == nil && stored.ExpiresAt.After(time.Now()) {
				return browserTOTPPending{
					Username:  stored.Username,
					ReturnURL: stored.ReturnURL,
					AllowSkip: stored.AllowSkip,
					ExpiresAt: stored.ExpiresAt,
				}, true
			}
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	pending, ok := s.pendingTOTP[token]
	if !ok {
		return browserTOTPPending{}, false
	}
	delete(s.pendingTOTP, token)
	if !pending.ExpiresAt.After(time.Now()) {
		return browserTOTPPending{}, false
	}
	return pending, true
}

func (s *Server) consoleUIIsGo() bool {
	if s == nil || s.cfg == nil {
		return false
	}
	return strings.EqualFold(strings.TrimSpace(s.cfg.ConsoleUI), "go")
}

func randomToken(n int) (string, error) {
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

// browserSessionFromRequest resolves the console session cookie to a live
// session. It does not extend the session; callers that completed a request do
// that with touch.
func (s *Server) browserSessionFromRequest(r *http.Request) (string, *db.PanelSession, bool) {
	if s.browserSessions == nil || !s.consoleUIIsGo() {
		return "", nil, false
	}
	cookie, err := r.Cookie(browserSessionCookie)
	if err != nil || cookie.Value == "" {
		return "", nil, false
	}
	session, ok := s.browserSessions.get(cookie.Value)
	if !ok {
		return "", nil, false
	}
	return cookie.Value, session, true
}

func (s *Server) browserSessionCSRFValid(r *http.Request, session *db.PanelSession) bool {
	if r.Method == http.MethodGet || r.Method == http.MethodHead || r.Method == http.MethodOptions {
		return true
	}
	header := strings.TrimSpace(r.Header.Get("X-CSRF-Token"))
	if header == "" || session.CSRF == "" {
		return false
	}
	if len(header) != len(session.CSRF) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(header), []byte(session.CSRF)) == 1
}

func (s *Server) setBrowserSessionCookies(w http.ResponseWriter, r *http.Request, sessionID, csrf string) {
	secure := r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
	maxAge := int(browserSessionTTL.Seconds())
	http.SetCookie(w, &http.Cookie{
		Name: browserSessionCookie, Value: sessionID, Path: "/", HttpOnly: true,
		SameSite: http.SameSiteLaxMode, Secure: secure, MaxAge: maxAge,
	})
	http.SetCookie(w, &http.Cookie{
		Name: browserCSRFCookie, Value: csrf, Path: "/", HttpOnly: false,
		SameSite: http.SameSiteLaxMode, Secure: secure, MaxAge: maxAge,
	})
}

func (s *Server) clearBrowserSessionCookies(w http.ResponseWriter, r *http.Request) {
	secure := requestIsHTTPS(r)
	http.SetCookie(w, &http.Cookie{
		Name: browserSessionCookie, Value: "", Path: "/", MaxAge: -1, HttpOnly: true,
		SameSite: http.SameSiteLaxMode, Secure: secure,
	})
	http.SetCookie(w, &http.Cookie{
		Name: browserCSRFCookie, Value: "", Path: "/", MaxAge: -1,
		SameSite: http.SameSiteLaxMode, Secure: secure,
	})
}

// issueBrowserSession creates the session rows and sets both cookies.
func (s *Server) issueBrowserSession(w http.ResponseWriter, r *http.Request, user *db.User) (string, bool) {
	if !auth.IsPanelAccountRole(user.Role) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "This account cannot access the operator console"})
		return "", false
	}
	sessionID, err := randomToken(32)
	if err != nil {
		writeInternalError(w, err, "CreateBrowserSession")
		return "", false
	}
	csrf, err := randomToken(16)
	if err != nil {
		writeInternalError(w, err, "CreateBrowserCSRF")
		return "", false
	}

	// Enforce the per-account session cap by dropping the oldest sessions first.
	if browserSessionMaxPerUser > 0 && s.browserSessions.countForUser(user.Username) >= browserSessionMaxPerUser {
		s.browserSessions.deleteForUser(user.Username)
	}

	now := time.Now()
	session := &db.PanelSession{
		ID:        sessionID,
		Username:  user.Username,
		Role:      user.Role,
		CSRF:      csrf,
		CreatedAt: now,
		LastSeen:  now,
		ExpiresAt: now.Add(browserSessionTTL),
		IP:        s.remoteIP(r),
		UserAgent: truncateUserAgent(r.UserAgent()),
	}
	if err := s.browserSessions.create(session); err != nil {
		writeInternalError(w, err, "PersistBrowserSession")
		return "", false
	}
	s.setBrowserSessionCookies(w, r, sessionID, csrf)
	return csrf, true
}

func truncateUserAgent(ua string) string {
	const maxLen = 200
	if len(ua) > maxLen {
		return ua[:maxLen]
	}
	return ua
}

// handlePanelBrowserSessionLogin signs a console operator in.
// POST /api/panel/session
//
// Accounts with an authenticator app get a short-lived pending token instead of
// a session; they complete the flow on /api/panel/session/totp. Refusing them
// outright, as the first implementation did, locked those operators out of the
// Go console entirely.
func (s *Server) handlePanelBrowserSessionLogin(w http.ResponseWriter, r *http.Request) {
	if !s.consoleUIIsGo() {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "browser session is only available when CONSOLE_UI=go"})
		return
	}
	if s.loginLimiter != nil && !s.loginLimiter.Allow(s.remoteIP(r)) {
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "Too many login attempts"})
		return
	}
	defer r.Body.Close()
	var body struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, 1<<16))
	if err != nil || json.Unmarshal(raw, &body) != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON body"})
		return
	}
	username := strings.TrimSpace(body.Username)
	user, err := s.db.GetUser(username)
	if err != nil || user == nil || user.AuthProvider != db.AuthProviderLocal || !auth.VerifyPassword(user.PasswordHash, body.Password) {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "Invalid credentials"})
		return
	}

	if user.TOTPEnabled {
		pending, err := randomToken(24)
		if err != nil {
			writeInternalError(w, err, "CreateBrowserTOTPPending")
			return
		}
		s.browserSessions.putPendingTOTP(pending, user.Username)
		writeJSON(w, http.StatusOK, map[string]any{
			"requires_2fa":   true,
			"pending_token":  pending,
			"expires_in_sec": int(browserTOTPPendingTTL.Seconds()),
		})
		return
	}

	s.browserSessions.prune()
	csrf, ok := s.issueBrowserSession(w, r, user)
	if !ok {
		return
	}
	_ = s.db.UpdateUserLogin(user.ID)
	writeJSON(w, http.StatusOK, map[string]any{
		"username": user.Username, "role": user.Role, "csrf": csrf,
		"totp_setup_required": s.totpSetupRequired(user),
	})
}

// handlePanelBrowserSessionTOTP completes a login that needed a second factor.
// POST /api/panel/session/totp
func (s *Server) handlePanelBrowserSessionTOTP(w http.ResponseWriter, r *http.Request) {
	if !s.consoleUIIsGo() {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "browser session is only available when CONSOLE_UI=go"})
		return
	}
	if s.loginLimiter != nil && !s.loginLimiter.Allow(s.remoteIP(r)) {
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "Too many login attempts"})
		return
	}
	defer r.Body.Close()
	var body struct {
		PendingToken string `json:"pending_token"`
		Code         string `json:"code"`
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, 1<<16))
	if err != nil || json.Unmarshal(raw, &body) != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON body"})
		return
	}

	pending, ok := s.browserSessions.takePendingTOTP(strings.TrimSpace(body.PendingToken))
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "Login expired, sign in again"})
		return
	}
	username := pending.Username
	user, err := s.db.GetUser(username)
	if err != nil || user == nil || !user.TOTPEnabled {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "Invalid credentials"})
		return
	}
	code := strings.TrimSpace(body.Code)
	usedRecovery := false
	if !auth.ValidateTOTP(user.TOTPSecret, code) {
		// H4 parity with the API login: a recovery code signs in once and is
		// consumed so it cannot be replayed.
		if user.TOTPRecoveryCodes == "" {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "Invalid TOTP code"})
			return
		}
		newStore, matched, rcErr := auth.ConsumeRecoveryCode(user.TOTPRecoveryCodes, code)
		if rcErr != nil || !matched {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "Invalid TOTP code"})
			return
		}
		user.TOTPRecoveryCodes = newStore
		if err := s.db.UpdateUser(user); err != nil {
			writeInternalError(w, err, "PersistRecoveryCode")
			return
		}
		usedRecovery = true
	}

	csrf, ok := s.issueBrowserSession(w, r, user)
	if !ok {
		return
	}
	_ = s.db.UpdateUserLogin(user.ID)
	resp := map[string]any{"username": user.Username, "role": user.Role, "csrf": csrf}
	if pending.ReturnURL != "" {
		resp["return_url"] = pending.ReturnURL
	}
	if usedRecovery {
		resp["used_recovery_code"] = true
	}
	writeJSON(w, http.StatusOK, resp)
}

// handlePanelBrowserSessionTOTPSkip completes an OIDC login without the
// optional second-factor code. Only pendings created by the OIDC session flow
// may be skipped; password logins never set AllowSkip, so this endpoint can
// not bypass TOTP for them.
// POST /api/panel/session/totp/skip
func (s *Server) handlePanelBrowserSessionTOTPSkip(w http.ResponseWriter, r *http.Request) {
	if !s.consoleUIIsGo() {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "browser session is only available when CONSOLE_UI=go"})
		return
	}
	if s.loginLimiter != nil && !s.loginLimiter.Allow(s.remoteIP(r)) {
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "Too many login attempts"})
		return
	}
	defer r.Body.Close()
	var body struct {
		PendingToken string `json:"pending_token"`
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, 1<<16))
	if err != nil || json.Unmarshal(raw, &body) != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON body"})
		return
	}

	pending, ok := s.browserSessions.takePendingTOTP(strings.TrimSpace(body.PendingToken))
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "Login expired, sign in again"})
		return
	}
	if !pending.AllowSkip {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "This sign-in can not skip the second factor"})
		return
	}
	user, err := s.db.GetUser(pending.Username)
	if err != nil || user == nil {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "Invalid credentials"})
		return
	}

	csrf, ok := s.issueBrowserSession(w, r, user)
	if !ok {
		return
	}
	_ = s.db.UpdateUserLogin(user.ID)
	if s.auditLog != nil {
		s.auditLog.Log(audit.ActionAuthLogin, s.remoteIP(r), user.Username, map[string]string{
			"method": "oidc",
			"2fa":    "skipped",
		})
	}
	resp := map[string]any{"username": user.Username, "role": user.Role, "csrf": csrf, "skipped_2fa": true}
	if pending.ReturnURL != "" {
		resp["return_url"] = pending.ReturnURL
	}
	writeJSON(w, http.StatusOK, resp)
}

// handleWSPublish and publishablePanelEvent live in ws_live.go, beside the
// channel that consumes their events.

func (s *Server) handlePanelBrowserSessionLogout(w http.ResponseWriter, r *http.Request) {
	if id, _, ok := s.browserSessionFromRequest(r); ok {
		s.browserSessions.delete(id)
	}
	s.clearBrowserSessionCookies(w, r)
	writeJSON(w, http.StatusOK, map[string]string{"status": "logged_out"})
}

func (s *Server) handlePanelBrowserSessionMe(w http.ResponseWriter, r *http.Request) {
	_, session, ok := s.browserSessionFromRequest(r)
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "No browser session"})
		return
	}
	s.browserSessions.touch(session.ID)
	writeJSON(w, http.StatusOK, map[string]string{"username": session.Username, "role": session.Role})
}
