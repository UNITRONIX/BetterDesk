package db

import (
	"database/sql"
	"errors"
	"time"
)

const panelSessionsSQLiteDDL = `CREATE TABLE IF NOT EXISTS go_console_sessions (
			id TEXT PRIMARY KEY,
			username TEXT NOT NULL,
			role TEXT NOT NULL DEFAULT '',
			csrf TEXT NOT NULL,
			created_at TEXT NOT NULL,
			last_seen TEXT NOT NULL,
			expires_at TEXT NOT NULL,
			elevated_until TEXT NOT NULL DEFAULT '',
			ip TEXT DEFAULT '',
			user_agent TEXT DEFAULT ''
		)`

// timeLayout matches the format the rest of the SQLite schema uses for
// timestamps written by Go (RFC3339, UTC).
const panelSessionTimeLayout = time.RFC3339Nano

func formatPanelSessionTime(t time.Time) string {
	return t.UTC().Format(panelSessionTimeLayout)
}

func parsePanelSessionTime(raw string) time.Time {
	if raw == "" {
		return time.Time{}
	}
	if parsed, err := time.Parse(panelSessionTimeLayout, raw); err == nil {
		return parsed
	}
	// Older rows or a hand-edited database may carry a plain SQLite timestamp.
	if parsed, err := time.Parse("2006-01-02 15:04:05", raw); err == nil {
		return parsed.UTC()
	}
	return time.Time{}
}

// EnsurePanelSessionsSchema creates the table and its indexes. Idempotent.
func (s *SQLiteDB) EnsurePanelSessionsSchema() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	statements := []string{
		panelSessionsSQLiteDDL,
		`CREATE INDEX IF NOT EXISTS idx_go_console_sessions_expires ON go_console_sessions(expires_at)`,
		`CREATE INDEX IF NOT EXISTS idx_go_console_sessions_username ON go_console_sessions(username)`,
	}
	for _, stmt := range statements {
		if _, err := s.db.Exec(stmt); err != nil {
			return err
		}
	}
	if !s.hasColumn("go_console_sessions", "elevated_until") {
		if _, err := s.db.Exec(`ALTER TABLE go_console_sessions ADD COLUMN elevated_until TEXT NOT NULL DEFAULT ''`); err != nil {
			return err
		}
	}
	return nil
}

func (s *SQLiteDB) CreatePanelSession(session *PanelSession) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	elevatedUntil := ""
	if !session.ElevatedUntil.IsZero() {
		elevatedUntil = formatPanelSessionTime(session.ElevatedUntil)
	}
	_, err := s.db.Exec(`
		INSERT INTO go_console_sessions (id, username, role, csrf, created_at, last_seen, expires_at, elevated_until, ip, user_agent)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		session.ID, session.Username, session.Role, session.CSRF,
		formatPanelSessionTime(session.CreatedAt),
		formatPanelSessionTime(session.LastSeen),
		formatPanelSessionTime(session.ExpiresAt),
		elevatedUntil,
		session.IP, session.UserAgent,
	)
	return err
}

func (s *SQLiteDB) GetPanelSession(id string) (*PanelSession, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var (
		session                        PanelSession
		createdAt, lastSeen, expiresAt string
		elevated                       sql.NullString
	)
	err := s.db.QueryRow(`
		SELECT id, username, role, csrf, created_at, last_seen, expires_at, elevated_until, ip, user_agent
		FROM go_console_sessions WHERE id = ?`, id).
		Scan(&session.ID, &session.Username, &session.Role, &session.CSRF,
			&createdAt, &lastSeen, &expiresAt, &elevated, &session.IP, &session.UserAgent)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	session.CreatedAt = parsePanelSessionTime(createdAt)
	session.LastSeen = parsePanelSessionTime(lastSeen)
	session.ExpiresAt = parsePanelSessionTime(expiresAt)
	if elevated.Valid {
		session.ElevatedUntil = parsePanelSessionTime(elevated.String)
	}
	if !session.ExpiresAt.After(time.Now()) {
		return nil, nil
	}
	return &session, nil
}

func (s *SQLiteDB) TouchPanelSession(id string, expiresAt time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	_, err := s.db.Exec(`
		UPDATE go_console_sessions SET last_seen = ?, expires_at = ? WHERE id = ?`,
		formatPanelSessionTime(now), formatPanelSessionTime(expiresAt), id)
	return err
}

func (s *SQLiteDB) DeletePanelSession(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`DELETE FROM go_console_sessions WHERE id = ?`, id)
	return err
}

func (s *SQLiteDB) DeletePanelSessionsForUser(username string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`DELETE FROM go_console_sessions WHERE username = ?`, username)
	return err
}

func (s *SQLiteDB) DeleteExpiredPanelSessions(before time.Time) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	result, err := s.db.Exec(`DELETE FROM go_console_sessions WHERE expires_at < ?`, formatPanelSessionTime(before))
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}

func (s *SQLiteDB) SetPanelSessionElevation(id string, elevatedUntil time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	value := ""
	if !elevatedUntil.IsZero() {
		value = formatPanelSessionTime(elevatedUntil)
	}
	_, err := s.db.Exec(`UPDATE go_console_sessions SET elevated_until = ? WHERE id = ?`, value, id)
	return err
}

func (s *SQLiteDB) CountPanelSessionsForUser(username string, now time.Time) (int, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var count int
	err := s.db.QueryRow(`
		SELECT COUNT(*) FROM go_console_sessions WHERE username = ? AND expires_at > ?`,
		username, formatPanelSessionTime(now)).Scan(&count)
	return count, err
}
