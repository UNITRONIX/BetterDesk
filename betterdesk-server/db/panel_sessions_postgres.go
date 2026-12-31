package db

import (
	"database/sql"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

// PostgreSQL implementation of PanelSessionStore (see panel_sessions.go).

func migratePostgresPanelSessions(pg *PostgresDB) error {
	statements := []string{
		`CREATE TABLE IF NOT EXISTS go_console_sessions (
			id TEXT PRIMARY KEY,
			username TEXT NOT NULL,
			role TEXT NOT NULL DEFAULT '',
			csrf TEXT NOT NULL,
			created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
			last_seen TIMESTAMPTZ NOT NULL DEFAULT NOW(),
			expires_at TIMESTAMPTZ NOT NULL,
			elevated_until TIMESTAMPTZ,
			ip TEXT NOT NULL DEFAULT '',
			user_agent TEXT NOT NULL DEFAULT ''
		)`,
		`ALTER TABLE go_console_sessions ADD COLUMN IF NOT EXISTS elevated_until TIMESTAMPTZ`,
		`CREATE INDEX IF NOT EXISTS idx_go_console_sessions_expires ON go_console_sessions(expires_at)`,
		`CREATE INDEX IF NOT EXISTS idx_go_console_sessions_username ON go_console_sessions(username)`,
	}
	for _, stmt := range statements {
		if _, err := pg.pool.Exec(pg.ctx, stmt); err != nil {
			return err
		}
	}
	return nil
}

func (pg *PostgresDB) CreatePanelSession(session *PanelSession) error {
	ctx, cancel := pg.opCtx()
	defer cancel()
	var elevatedUntil any
	if !session.ElevatedUntil.IsZero() {
		elevatedUntil = session.ElevatedUntil.UTC()
	}
	_, err := pg.pool.Exec(ctx, `
		INSERT INTO go_console_sessions (id, username, role, csrf, created_at, last_seen, expires_at, elevated_until, ip, user_agent)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)`,
		session.ID, session.Username, session.Role, session.CSRF,
		session.CreatedAt.UTC(), session.LastSeen.UTC(), session.ExpiresAt.UTC(),
		elevatedUntil,
		session.IP, session.UserAgent,
	)
	return err
}

func (pg *PostgresDB) GetPanelSession(id string) (*PanelSession, error) {
	ctx, cancel := pg.opCtx()
	defer cancel()
	var elevated sql.NullTime
	var session PanelSession
	err := pg.pool.QueryRow(ctx, `
		SELECT id, username, role, csrf, created_at, last_seen, expires_at, elevated_until, ip, user_agent
		FROM go_console_sessions WHERE id = $1`, id).
		Scan(&session.ID, &session.Username, &session.Role, &session.CSRF,
			&session.CreatedAt, &session.LastSeen, &session.ExpiresAt,
			&elevated, &session.IP, &session.UserAgent)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if elevated.Valid {
		session.ElevatedUntil = elevated.Time.UTC()
	}
	if !session.ExpiresAt.After(time.Now()) {
		return nil, nil
	}
	return &session, nil
}

func (pg *PostgresDB) TouchPanelSession(id string, expiresAt time.Time) error {
	ctx, cancel := pg.opCtx()
	defer cancel()
	_, err := pg.pool.Exec(ctx, `
		UPDATE go_console_sessions SET last_seen = NOW(), expires_at = $2 WHERE id = $1`,
		id, expiresAt.UTC())
	return err
}

func (pg *PostgresDB) DeletePanelSession(id string) error {
	ctx, cancel := pg.opCtx()
	defer cancel()
	_, err := pg.pool.Exec(ctx, `DELETE FROM go_console_sessions WHERE id = $1`, id)
	return err
}

func (pg *PostgresDB) DeletePanelSessionsForUser(username string) error {
	ctx, cancel := pg.opCtx()
	defer cancel()
	_, err := pg.pool.Exec(ctx, `DELETE FROM go_console_sessions WHERE username = $1`, username)
	return err
}

func (pg *PostgresDB) DeleteExpiredPanelSessions(before time.Time) (int64, error) {
	ctx, cancel := pg.opCtx()
	defer cancel()
	result, err := pg.pool.Exec(ctx, `DELETE FROM go_console_sessions WHERE expires_at < $1`, before.UTC())
	if err != nil {
		return 0, err
	}
	return result.RowsAffected(), nil
}

func (pg *PostgresDB) SetPanelSessionElevation(id string, elevatedUntil time.Time) error {
	ctx, cancel := pg.opCtx()
	defer cancel()
	var value any
	if !elevatedUntil.IsZero() {
		value = elevatedUntil.UTC()
	}
	_, err := pg.pool.Exec(ctx, `UPDATE go_console_sessions SET elevated_until = $2 WHERE id = $1`, id, value)
	return err
}

func (pg *PostgresDB) CountPanelSessionsForUser(username string, now time.Time) (int, error) {
	ctx, cancel := pg.opCtx()
	defer cancel()
	var count int
	err := pg.pool.QueryRow(ctx, `
		SELECT COUNT(*) FROM go_console_sessions WHERE username = $1 AND expires_at > $2`,
		username, now.UTC()).Scan(&count)
	return count, err
}

// EnsurePanelSessionsSchema creates the table and its indexes. Idempotent.
func (pg *PostgresDB) EnsurePanelSessionsSchema() error {
	return migratePostgresPanelSessions(pg)
}
