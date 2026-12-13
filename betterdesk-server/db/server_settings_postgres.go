package db

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
)

func migratePostgresServerSettings(pg *PostgresDB) error {
	_, err := pg.pool.Exec(context.Background(), `CREATE TABLE IF NOT EXISTS server_settings (
		key TEXT PRIMARY KEY,
		value TEXT NOT NULL DEFAULT '',
		updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
	)`)
	return err
}

var _ ServerSettingsStore = (*PostgresDB)(nil)

func (pg *PostgresDB) GetServerSetting(key string) (string, error) {
	ctx, cancel := pg.opCtx()
	defer cancel()
	var value string
	if err := pg.pool.QueryRow(ctx, `SELECT value FROM server_settings WHERE key = $1`, key).Scan(&value); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return "", nil
		}
		return "", err
	}
	return openConfigValue(pg.codec, ConfigStoreServerSettings, key, value)
}

func (pg *PostgresDB) SetServerSetting(key, value string) error {
	ctx, cancel := pg.opCtx()
	defer cancel()
	stored, err := sealConfigValue(pg.codec, ConfigStoreServerSettings, key, value)
	if err != nil {
		return err
	}
	_, err = pg.pool.Exec(ctx, `
		INSERT INTO server_settings (key, value, updated_at) VALUES ($1, $2, NOW())
		ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_at = NOW()`,
		key, stored)
	return err
}

func (pg *PostgresDB) DeleteServerSetting(key string) error {
	ctx, cancel := pg.opCtx()
	defer cancel()
	_, err := pg.pool.Exec(ctx, `DELETE FROM server_settings WHERE key = $1`, key)
	return err
}

func (pg *PostgresDB) ListServerSettings(prefix string) (map[string]string, error) {
	ctx, cancel := pg.opCtx()
	defer cancel()
	query := `SELECT key, value FROM server_settings`
	args := []any{}
	if prefix != "" {
		query += ` WHERE key LIKE $1 ESCAPE '\'`
		args = append(args, escapeLikePrefix(prefix)+"%")
	}
	rows, err := pg.pool.Query(ctx, query, args...)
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
		plain, err := openConfigValue(pg.codec, ConfigStoreServerSettings, key, value)
		if err != nil {
			return nil, err
		}
		out[key] = plain
	}
	return out, rows.Err()
}
