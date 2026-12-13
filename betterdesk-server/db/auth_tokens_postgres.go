package db

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

func migratePostgresAuthTokens(pg *PostgresDB) error {
	_, err := pg.pool.Exec(context.Background(), `CREATE TABLE IF NOT EXISTS auth_tokens (
		id BIGSERIAL PRIMARY KEY,
		token_hash TEXT NOT NULL UNIQUE,
		purpose TEXT NOT NULL,
		username TEXT NOT NULL DEFAULT '',
		email TEXT NOT NULL DEFAULT '',
		role TEXT NOT NULL DEFAULT '',
		metadata TEXT NOT NULL DEFAULT '',
		created_by TEXT NOT NULL DEFAULT '',
		created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
		expires_at TIMESTAMPTZ NOT NULL,
		used_at TIMESTAMPTZ
	)`)
	if err != nil {
		return err
	}
	_, err = pg.pool.Exec(context.Background(), `CREATE INDEX IF NOT EXISTS idx_auth_tokens_user
		ON auth_tokens (username, purpose)`)
	return err
}

var _ AuthTokenStore = (*PostgresDB)(nil)

func (pg *PostgresDB) CreateAuthToken(t *AuthToken) error {
	ctx, cancel := pg.opCtx()
	defer cancel()
	if t.CreatedAt.IsZero() {
		t.CreatedAt = time.Now()
	}
	return pg.pool.QueryRow(ctx, `INSERT INTO auth_tokens
		(token_hash, purpose, username, email, role, metadata, created_by, created_at, expires_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9) RETURNING id`,
		t.TokenHash, t.Purpose, t.Username, t.Email, t.Role, t.Metadata, t.CreatedBy,
		t.CreatedAt, t.ExpiresAt).Scan(&t.ID)
}

func (pg *PostgresDB) GetAuthToken(tokenHash, purpose string) (*AuthToken, error) {
	ctx, cancel := pg.opCtx()
	defer cancel()
	var (
		t      AuthToken
		usedAt *time.Time
	)
	err := pg.pool.QueryRow(ctx, `SELECT id, token_hash, purpose, username, email, role, metadata,
		created_by, created_at, expires_at, used_at
		FROM auth_tokens WHERE token_hash = $1 AND purpose = $2`, tokenHash, purpose).
		Scan(&t.ID, &t.TokenHash, &t.Purpose, &t.Username, &t.Email, &t.Role, &t.Metadata,
			&t.CreatedBy, &t.CreatedAt, &t.ExpiresAt, &usedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	t.UsedAt = usedAt
	return &t, nil
}

func (pg *PostgresDB) MarkAuthTokenUsed(id int64, usedAt time.Time) (bool, error) {
	ctx, cancel := pg.opCtx()
	defer cancel()
	tag, err := pg.pool.Exec(ctx, `UPDATE auth_tokens SET used_at = $1 WHERE id = $2 AND used_at IS NULL`,
		usedAt, id)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

func (pg *PostgresDB) DeleteAuthTokensForUsername(username, purpose string) error {
	ctx, cancel := pg.opCtx()
	defer cancel()
	_, err := pg.pool.Exec(ctx, `DELETE FROM auth_tokens WHERE username = $1 AND purpose = $2 AND used_at IS NULL`,
		username, purpose)
	return err
}
