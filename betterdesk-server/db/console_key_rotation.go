package db

import (
	"database/sql"
	"errors"

	"github.com/jackc/pgx/v5"
)

const ConsoleBridgeKeyRotatedKey = "console_bridge_key_rotated"

// ConsoleKeyRotationStore atomically replaces the shared console-bridge API
// key. Implemented by both SQL backends so only one process can win a startup
// rotation race.
type ConsoleKeyRotationStore interface {
	RotateConsoleBridgeAPIKey(oldHash, newHash, newPrefix, newAPIKey string) (bool, error)
}

func (s *SQLiteDB) RotateConsoleBridgeAPIKey(oldHash, newHash, newPrefix, newAPIKey string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	tx, err := s.db.Begin()
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()

	marker, err := sqliteConfigValueTx(tx, s.codec, ConsoleBridgeKeyRotatedKey)
	if err != nil {
		return false, err
	}
	if marker == "1" {
		return false, nil
	}

	var name string
	err = tx.QueryRow(`SELECT name FROM api_keys WHERE key_hash = ?`, oldHash).Scan(&name)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && name != "console-bridge") {
		return false, nil
	}
	if err != nil {
		return false, err
	}

	if _, err := tx.Exec(
		`INSERT INTO api_keys (key_hash, key_prefix, name, role) VALUES (?, ?, 'console-bridge', 'admin')`,
		newHash, newPrefix,
	); err != nil {
		return false, err
	}
	if _, err := tx.Exec(`DELETE FROM api_keys WHERE key_hash = ?`, oldHash); err != nil {
		return false, err
	}
	apiKeySealed, err := sealConfigValue(s.codec, ConfigStoreServerConfig, "api_key", newAPIKey)
	if err != nil {
		return false, err
	}
	if _, err := tx.Exec(
		`INSERT INTO server_config (key, value) VALUES ('api_key', ?)
		 ON CONFLICT(key) DO UPDATE SET value = excluded.value`, apiKeySealed,
	); err != nil {
		return false, err
	}
	markerSealed, err := sealConfigValue(s.codec, ConfigStoreServerConfig, ConsoleBridgeKeyRotatedKey, "1")
	if err != nil {
		return false, err
	}
	if _, err := tx.Exec(
		`INSERT INTO server_config (key, value) VALUES (?, ?)
		 ON CONFLICT(key) DO UPDATE SET value = excluded.value`, ConsoleBridgeKeyRotatedKey, markerSealed,
	); err != nil {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

func sqliteConfigValueTx(tx *sql.Tx, codec ConfigCodec, key string) (string, error) {
	var raw string
	err := tx.QueryRow(`SELECT value FROM server_config WHERE key = ?`, key).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return openConfigValue(codec, ConfigStoreServerConfig, key, raw)
}

func (pg *PostgresDB) RotateConsoleBridgeAPIKey(oldHash, newHash, newPrefix, newAPIKey string) (bool, error) {
	tx, err := pg.pool.Begin(pg.ctx)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback(pg.ctx) }()

	var rawMarker string
	err = tx.QueryRow(pg.ctx, `SELECT value FROM server_config WHERE key = $1`, ConsoleBridgeKeyRotatedKey).Scan(&rawMarker)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return false, err
	}
	if rawMarker != "" {
		marker, err := openConfigValue(pg.codec, ConfigStoreServerConfig, ConsoleBridgeKeyRotatedKey, rawMarker)
		if err != nil {
			return false, err
		}
		if marker == "1" {
			return false, nil
		}
	}

	var name string
	err = tx.QueryRow(pg.ctx, `SELECT name FROM api_keys WHERE key_hash = $1`, oldHash).Scan(&name)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if name != "console-bridge" {
		return false, nil
	}

	if _, err := tx.Exec(pg.ctx,
		`INSERT INTO api_keys (key_hash, key_prefix, name, role) VALUES ($1, $2, 'console-bridge', 'admin')`,
		newHash, newPrefix,
	); err != nil {
		return false, err
	}
	if _, err := tx.Exec(pg.ctx, `DELETE FROM api_keys WHERE key_hash = $1`, oldHash); err != nil {
		return false, err
	}
	apiKeySealed, err := sealConfigValue(pg.codec, ConfigStoreServerConfig, "api_key", newAPIKey)
	if err != nil {
		return false, err
	}
	if _, err := tx.Exec(pg.ctx,
		`INSERT INTO server_config (key, value) VALUES ('api_key', $1)
		 ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value`, apiKeySealed,
	); err != nil {
		return false, err
	}
	markerSealed, err := sealConfigValue(pg.codec, ConfigStoreServerConfig, ConsoleBridgeKeyRotatedKey, "1")
	if err != nil {
		return false, err
	}
	if _, err := tx.Exec(pg.ctx,
		`INSERT INTO server_config (key, value) VALUES ($1, $2)
		 ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value`, ConsoleBridgeKeyRotatedKey, markerSealed,
	); err != nil {
		return false, err
	}
	if err := tx.Commit(pg.ctx); err != nil {
		return false, err
	}
	return true, nil
}
