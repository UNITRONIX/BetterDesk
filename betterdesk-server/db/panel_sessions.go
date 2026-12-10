package db

// Panel browser sessions.
//
// The Go console used to keep console sessions in a process-local map
// (api/panel_browser_session.go), which meant every restart signed every
// operator out, a second instance could not share them, and nothing else in
// the server could authenticate a browser at all. This store moves them into
// the same database every other panel domain already uses.
//
// Sessions are keyed by an opaque random id stored in an HttpOnly cookie. Only
// the id, the CSRF token and the identity are stored — no password material,
// and the role is re-read from the users table on every request so a demotion
// takes effect immediately instead of at the next restart.

import "time"

// PanelSession is one signed-in browser session.
type PanelSession struct {
	ID        string
	Username  string
	Role      string
	CSRF      string
	CreatedAt time.Time
	LastSeen  time.Time
	ExpiresAt time.Time
	IP        string
	UserAgent string
}

// PanelSessionStore persists console browser sessions.
type PanelSessionStore interface {
	CreatePanelSession(s *PanelSession) error
	// GetPanelSession returns the session when it exists and has not expired.
	// An expired row is reported as missing.
	GetPanelSession(id string) (*PanelSession, error)
	// TouchPanelSession extends the session's idle window. It is a no-op for
	// unknown or expired ids.
	TouchPanelSession(id string, expiresAt time.Time) error
	DeletePanelSession(id string) error
	// DeletePanelSessionsForUser removes every session of one account. Used when
	// the session limit is enforced and when a password changes.
	DeletePanelSessionsForUser(username string) error
	// DeleteExpiredPanelSessions prunes rows whose expiry has passed.
	DeleteExpiredPanelSessions(before time.Time) (int64, error)
	// CountPanelSessionsForUser reports how many live sessions an account holds.
	CountPanelSessionsForUser(username string, now time.Time) (int, error)
}

// Compile-time checks: both engines must satisfy the store.
var (
	_ PanelSessionStore = (*SQLiteDB)(nil)
	_ PanelSessionStore = (*PostgresDB)(nil)
)
