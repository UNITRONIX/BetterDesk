package db

import (
	"database/sql"
	"strings"
)

func migrateSQLiteServerSettings(database *sql.DB) error {
	_, err := database.Exec(`CREATE TABLE IF NOT EXISTS server_settings (
		key TEXT PRIMARY KEY,
		value TEXT NOT NULL DEFAULT '',
		updated_at TEXT NOT NULL DEFAULT (datetime('now'))
	)`)
	return err
}

var _ ServerSettingsStore = (*SQLiteDB)(nil)

func (s *SQLiteDB) GetServerSetting(key string) (string, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var value string
	err := s.db.QueryRow(`SELECT value FROM server_settings WHERE key = ?`, key).Scan(&value)
	if err == sql.ErrNoRows {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return openConfigValue(s.codec, ConfigStoreServerSettings, key, value)
}

func (s *SQLiteDB) SetServerSetting(key, value string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	stored, err := sealConfigValue(s.codec, ConfigStoreServerSettings, key, value)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`
		INSERT INTO server_settings (key, value, updated_at) VALUES (?, ?, datetime('now'))
		ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_at = datetime('now')`,
		key, stored)
	return err
}

func (s *SQLiteDB) DeleteServerSetting(key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`DELETE FROM server_settings WHERE key = ?`, key)
	return err
}

func (s *SQLiteDB) ListServerSettings(prefix string) (map[string]string, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	query := `SELECT key, value FROM server_settings`
	args := []any{}
	if prefix != "" {
		query += ` WHERE key LIKE ? ESCAPE '\'`
		args = append(args, escapeLikePrefix(prefix)+"%")
	}
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var key, value string
		if err := rows.Scan(&key, &value); err != nil {
			return nil, err
		}
		plain, err := openConfigValue(s.codec, ConfigStoreServerSettings, key, value)
		if err != nil {
			return nil, err
		}
		out[key] = plain
	}
	return out, rows.Err()
}

func escapeLikePrefix(prefix string) string {
	replacer := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return replacer.Replace(prefix)
}
