package api

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/unitronix/betterdesk-server/auth"
	"github.com/unitronix/betterdesk-server/db"
)

const (
	browserSessionCookie = "bd_console_session"
	browserCSRFCookie    = "bd_console_csrf"
	browserSessionTTL    = 8 * time.Hour
)

type browserSession struct {
	Username string
	Role     string
	CSRF     string
	Expires  time.Time
}

type browserSessionStore struct {
	mu    sync.Mutex
	items map[string]browserSession
}

func newBrowserSessionStore() *browserSessionStore {
	return &browserSessionStore{items: map[string]browserSession{}}
}

func (s *browserSessionStore) put(id string, session browserSession) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	for key, item := range s.items {
		if now.After(item.Expires) {
			delete(s.items, key)
		}
	}
	s.items[id] = session
}

func (s *browserSessionStore) get(id string) (browserSession, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	item, ok := s.items[id]
	if !ok || time.Now().After(item.Expires) {
		delete(s.items, id)
		return browserSession{}, false
	}
	return item, true
}

func (s *browserSessionStore) delete(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.items, id)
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

func (s *Server) browserSessionFromRequest(r *http.Request) (string, browserSession, bool) {
	if s.browserSessions == nil || !s.consoleUIIsGo() {
		return "", browserSession{}, false
	}
	cookie, err := r.Cookie(browserSessionCookie)
	if err != nil || cookie.Value == "" {
		return "", browserSession{}, false
	}
	item, ok := s.browserSessions.get(cookie.Value)
	if !ok {
		return "", browserSession{}, false
	}
	return cookie.Value, item, true
}

func (s *Server) browserSessionCSRFValid(r *http.Request, session browserSession) bool {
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
		writeJSON(w, http.StatusForbidden, map[string]string{
			"code":  "totp_required",
			"error": "This account uses an authenticator code. Browser session login does not bypass it.",
		})
		return
	}
	sessionID, err := randomToken(32)
	if err != nil {
		writeInternalError(w, err, "CreateBrowserSession")
		return
	}
	csrf, err := randomToken(16)
	if err != nil {
		writeInternalError(w, err, "CreateBrowserCSRF")
		return
	}
	s.browserSessions.put(sessionID, browserSession{
		Username: user.Username,
		Role:     user.Role,
		CSRF:     csrf,
		Expires:  time.Now().Add(browserSessionTTL),
	})
	secure := r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
	http.SetCookie(w, &http.Cookie{
		Name: browserSessionCookie, Value: sessionID, Path: "/", HttpOnly: true,
		SameSite: http.SameSiteLaxMode, Secure: secure, MaxAge: int(browserSessionTTL.Seconds()),
	})
	http.SetCookie(w, &http.Cookie{
		Name: browserCSRFCookie, Value: csrf, Path: "/", HttpOnly: false,
		SameSite: http.SameSiteLaxMode, Secure: secure, MaxAge: int(browserSessionTTL.Seconds()),
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"username": user.Username, "role": user.Role, "csrf": csrf,
	})
}

func (s *Server) handlePanelBrowserSessionLogout(w http.ResponseWriter, r *http.Request) {
	if id, _, ok := s.browserSessionFromRequest(r); ok {
		s.browserSessions.delete(id)
	}
	http.SetCookie(w, &http.Cookie{Name: browserSessionCookie, Value: "", Path: "/", MaxAge: -1, HttpOnly: true})
	http.SetCookie(w, &http.Cookie{Name: browserCSRFCookie, Value: "", Path: "/", MaxAge: -1})
	writeJSON(w, http.StatusOK, map[string]string{"status": "logged_out"})
}

func (s *Server) handlePanelBrowserSessionMe(w http.ResponseWriter, r *http.Request) {
	_, session, ok := s.browserSessionFromRequest(r)
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "No browser session"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"username": session.Username, "role": session.Role})
}
