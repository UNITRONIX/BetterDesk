package db

import (
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

func migratePostgresHelpdeskClientSessions(pg *PostgresDB) error {
	statements := []string{
		`CREATE TABLE IF NOT EXISTS helpdesk_client_sessions (
			id TEXT PRIMARY KEY,
			username TEXT NOT NULL,
			company TEXT NOT NULL DEFAULT '',
			csrf TEXT NOT NULL,
			created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
			last_seen TIMESTAMPTZ NOT NULL DEFAULT NOW(),
			expires_at TIMESTAMPTZ NOT NULL,
			ip TEXT NOT NULL DEFAULT '',
			user_agent TEXT NOT NULL DEFAULT '',
			requires_password_change INTEGER NOT NULL DEFAULT 0
		)`,
		`CREATE INDEX IF NOT EXISTS idx_helpdesk_client_sessions_expires ON helpdesk_client_sessions(expires_at)`,
		`CREATE INDEX IF NOT EXISTS idx_helpdesk_client_sessions_username ON helpdesk_client_sessions(username)`,
		`CREATE INDEX IF NOT EXISTS idx_helpdesk_client_sessions_company ON helpdesk_client_sessions(company)`,
	}
	for _, stmt := range statements {
		if _, err := pg.pool.Exec(pg.ctx, stmt); err != nil {
			return err
		}
	}
	return nil
}

// EnsureHelpdeskClientSessionsSchema creates the customer-panel session table.
func (pg *PostgresDB) EnsureHelpdeskClientSessionsSchema() error {
	return migratePostgresHelpdeskClientSessions(pg)
}

func (pg *PostgresDB) CreateHelpdeskClientSession(session *HelpdeskClientSession) error {
	ctx, cancel := pg.opCtx()
	defer cancel()
	_, err := pg.pool.Exec(ctx, `
		INSERT INTO helpdesk_client_sessions (id, username, company, csrf, created_at, last_seen, expires_at, ip, user_agent, requires_password_change)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)`,
		session.ID, session.Username, session.Company, session.CSRF,
		session.CreatedAt.UTC(), session.LastSeen.UTC(), session.ExpiresAt.UTC(),
		session.IP, session.UserAgent, flagInt(session.RequiresPasswordChange),
	)
	return err
}

func (pg *PostgresDB) GetHelpdeskClientSession(id string) (*HelpdeskClientSession, error) {
	ctx, cancel := pg.opCtx()
	defer cancel()
	var session HelpdeskClientSession
	err := pg.pool.QueryRow(ctx, `
		SELECT id, username, company, csrf, created_at, last_seen, expires_at, ip, user_agent, requires_password_change != 0
		FROM helpdesk_client_sessions WHERE id = $1`, id).
		Scan(&session.ID, &session.Username, &session.Company, &session.CSRF,
			&session.CreatedAt, &session.LastSeen, &session.ExpiresAt,
			&session.IP, &session.UserAgent, &session.RequiresPasswordChange)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !session.ExpiresAt.After(time.Now()) {
		return nil, nil
	}
	return &session, nil
}

func (pg *PostgresDB) TouchHelpdeskClientSession(id string, expiresAt time.Time) error {
	ctx, cancel := pg.opCtx()
	defer cancel()
	_, err := pg.pool.Exec(ctx, `
		UPDATE helpdesk_client_sessions SET last_seen = NOW(), expires_at = $2 WHERE id = $1`,
		id, expiresAt.UTC())
	return err
}

func (pg *PostgresDB) DeleteHelpdeskClientSession(id string) error {
	ctx, cancel := pg.opCtx()
	defer cancel()
	_, err := pg.pool.Exec(ctx, `DELETE FROM helpdesk_client_sessions WHERE id = $1`, id)
	return err
}

func (pg *PostgresDB) DeleteExpiredHelpdeskClientSessions(before time.Time) (int64, error) {
	ctx, cancel := pg.opCtx()
	defer cancel()
	result, err := pg.pool.Exec(ctx, `DELETE FROM helpdesk_client_sessions WHERE expires_at < $1`, before.UTC())
	if err != nil {
		return 0, err
	}
	return result.RowsAffected(), nil
}
