package db

import "time"

// HelpdeskClientSession is one signed-in session of the public customer
// (helpdesk) panel. It is deliberately stored apart from the admin console
// sessions: the two panels have different cookies, lifetimes and principals.
type HelpdeskClientSession struct {
	RequiresPasswordChange bool
	ID                     string
	Username               string
	Company                string
	CSRF                   string
	CreatedAt              time.Time
	LastSeen               time.Time
	ExpiresAt              time.Time
	IP                     string
	UserAgent              string
}

// HelpdeskClientSessionStore persists customer-panel browser sessions.
type HelpdeskClientSessionStore interface {
	CreateHelpdeskClientSession(s *HelpdeskClientSession) error
	// GetHelpdeskClientSession returns the session when it exists and has not
	// expired. An expired row is reported as missing.
	GetHelpdeskClientSession(id string) (*HelpdeskClientSession, error)
	// TouchHelpdeskClientSession extends the session's idle window.
	TouchHelpdeskClientSession(id string, expiresAt time.Time) error
	DeleteHelpdeskClientSession(id string) error
	DeleteExpiredHelpdeskClientSessions(before time.Time) (int64, error)
}

var (
	_ HelpdeskClientSessionStore = (*SQLiteDB)(nil)
	_ HelpdeskClientSessionStore = (*PostgresDB)(nil)
)

const helpdeskClientSessionsSQLiteDDL = `CREATE TABLE IF NOT EXISTS helpdesk_client_sessions (
	id TEXT PRIMARY KEY,
	username TEXT NOT NULL,
	company TEXT NOT NULL DEFAULT '',
	csrf TEXT NOT NULL,
	created_at TEXT NOT NULL,
	last_seen TEXT NOT NULL,
	expires_at TEXT NOT NULL,
	ip TEXT DEFAULT '',
	user_agent TEXT DEFAULT '',
	requires_password_change INTEGER NOT NULL DEFAULT 0
)`
