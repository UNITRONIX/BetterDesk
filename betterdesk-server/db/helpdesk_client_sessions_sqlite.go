package db

import (
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// EnsureHelpdeskClientSessionsSchema creates the customer-panel session table
// and its indexes. Idempotent.
func (s *SQLiteDB) EnsureHelpdeskClientSessionsSchema() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	statements := []string{
		helpdeskClientSessionsSQLiteDDL,
		`CREATE INDEX IF NOT EXISTS idx_helpdesk_client_sessions_expires ON helpdesk_client_sessions(expires_at)`,
		`CREATE INDEX IF NOT EXISTS idx_helpdesk_client_sessions_username ON helpdesk_client_sessions(username)`,
		`CREATE INDEX IF NOT EXISTS idx_helpdesk_client_sessions_company ON helpdesk_client_sessions(company)`,
	}
	for _, stmt := range statements {
		if _, err := s.db.Exec(stmt); err != nil {
			return fmt.Errorf("db: EnsureHelpdeskClientSessionsSchema: %w", err)
		}
	}
	return nil
}

func (s *SQLiteDB) CreateHelpdeskClientSession(session *HelpdeskClientSession) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`
		INSERT INTO helpdesk_client_sessions (id, username, company, csrf, created_at, last_seen, expires_at, ip, user_agent, requires_password_change)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		session.ID, session.Username, session.Company, session.CSRF,
		formatPanelSessionTime(session.CreatedAt),
		formatPanelSessionTime(session.LastSeen),
		formatPanelSessionTime(session.ExpiresAt),
		session.IP, session.UserAgent, flagInt(session.RequiresPasswordChange),
	)
	return err
}

func (s *SQLiteDB) GetHelpdeskClientSession(id string) (*HelpdeskClientSession, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var (
		session                        HelpdeskClientSession
		createdAt, lastSeen, expiresAt string
	)
	err := s.db.QueryRow(`
		SELECT id, username, company, csrf, created_at, last_seen, expires_at, ip, user_agent, requires_password_change != 0
		FROM helpdesk_client_sessions WHERE id = ?`, id).
		Scan(&session.ID, &session.Username, &session.Company, &session.CSRF,
			&createdAt, &lastSeen, &expiresAt, &session.IP, &session.UserAgent, &session.RequiresPasswordChange)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	session.CreatedAt = parsePanelSessionTime(createdAt)
	session.LastSeen = parsePanelSessionTime(lastSeen)
	session.ExpiresAt = parsePanelSessionTime(expiresAt)
	if !session.ExpiresAt.After(time.Now()) {
		return nil, nil
	}
	return &session, nil
}

func (s *SQLiteDB) TouchHelpdeskClientSession(id string, expiresAt time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`
		UPDATE helpdesk_client_sessions SET last_seen = ?, expires_at = ? WHERE id = ?`,
		formatPanelSessionTime(time.Now()), formatPanelSessionTime(expiresAt), id)
	return err
}

func (s *SQLiteDB) DeleteHelpdeskClientSession(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`DELETE FROM helpdesk_client_sessions WHERE id = ?`, id)
	return err
}

func (s *SQLiteDB) DeleteExpiredHelpdeskClientSessions(before time.Time) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	result, err := s.db.Exec(`DELETE FROM helpdesk_client_sessions WHERE expires_at < ?`, formatPanelSessionTime(before))
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}
