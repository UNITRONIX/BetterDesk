package db

import (
	"database/sql"
	"time"
)

const sqliteAuthTokenLayout = "2006-01-02 15:04:05"

func migrateSQLiteAuthTokens(database *sql.DB) error {
	_, err := database.Exec(`CREATE TABLE IF NOT EXISTS auth_tokens (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		token_hash TEXT NOT NULL UNIQUE,
		purpose TEXT NOT NULL,
		username TEXT NOT NULL DEFAULT '',
		email TEXT NOT NULL DEFAULT '',
		role TEXT NOT NULL DEFAULT '',
		metadata TEXT NOT NULL DEFAULT '',
		created_by TEXT NOT NULL DEFAULT '',
		created_at TEXT NOT NULL,
		expires_at TEXT NOT NULL,
		used_at TEXT
	)`)
	if err != nil {
		return err
	}
	_, err = database.Exec(`CREATE INDEX IF NOT EXISTS idx_auth_tokens_user
		ON auth_tokens (username, purpose)`)
	return err
}

var _ AuthTokenStore = (*SQLiteDB)(nil)

func (s *SQLiteDB) CreateAuthToken(t *AuthToken) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	result, err := s.db.Exec(`INSERT INTO auth_tokens
		(token_hash, purpose, username, email, role, metadata, created_by, created_at, expires_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		t.TokenHash, t.Purpose, t.Username, t.Email, t.Role, t.Metadata, t.CreatedBy,
		t.CreatedAt.UTC().Format(sqliteAuthTokenLayout), t.ExpiresAt.UTC().Format(sqliteAuthTokenLayout))
	if err != nil {
		return err
	}
	t.ID, _ = result.LastInsertId()
	return nil
}

func (s *SQLiteDB) GetAuthToken(tokenHash, purpose string) (*AuthToken, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var (
		t       AuthToken
		created string
		expires string
		usedAt  sql.NullString
	)
	err := s.db.QueryRow(`SELECT id, token_hash, purpose, username, email, role, metadata,
		created_by, created_at, expires_at, used_at
		FROM auth_tokens WHERE token_hash = ? AND purpose = ?`, tokenHash, purpose).
		Scan(&t.ID, &t.TokenHash, &t.Purpose, &t.Username, &t.Email, &t.Role, &t.Metadata,
			&t.CreatedBy, &created, &expires, &usedAt)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	t.CreatedAt = parseSQLiteAuthTime(created)
	t.ExpiresAt = parseSQLiteAuthTime(expires)
	if usedAt.Valid {
		used := parseSQLiteAuthTime(usedAt.String)
		t.UsedAt = &used
	}
	return &t, nil
}

func (s *SQLiteDB) MarkAuthTokenUsed(id int64, usedAt time.Time) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	result, err := s.db.Exec(`UPDATE auth_tokens SET used_at = ? WHERE id = ? AND used_at IS NULL`,
		usedAt.UTC().Format(sqliteAuthTokenLayout), id)
	if err != nil {
		return false, err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return false, err
	}
	return n == 1, nil
}

func (s *SQLiteDB) DeleteAuthTokensForUsername(username, purpose string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`DELETE FROM auth_tokens WHERE username = ? AND purpose = ? AND used_at IS NULL`,
		username, purpose)
	return err
}

func parseSQLiteAuthTime(value string) time.Time {
	for _, layout := range []string{sqliteAuthTokenLayout, time.RFC3339} {
		if parsed, err := time.Parse(layout, value); err == nil {
			return parsed
		}
	}
	return time.Time{}
}
