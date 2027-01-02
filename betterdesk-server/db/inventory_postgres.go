package db

import (
	"database/sql"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

// PostgreSQL implementation of InventoryStore (see inventory.go). The DDL and
// queries mirror web-nodejs/services/dbAdapter.js so both consoles share rows.

func migratePostgresInventory(pg *PostgresDB) error {
	statements := []string{
		`CREATE TABLE IF NOT EXISTS device_inventory (
			id SERIAL PRIMARY KEY,
			device_id TEXT NOT NULL UNIQUE,
			hardware JSONB DEFAULT '{}',
			software JSONB DEFAULT '{}',
			collected_at TIMESTAMPTZ,
			received_at TIMESTAMPTZ DEFAULT NOW()
		)`,
		`CREATE TABLE IF NOT EXISTS device_telemetry (
			id SERIAL PRIMARY KEY,
			device_id TEXT NOT NULL UNIQUE,
			cpu_usage_percent REAL DEFAULT 0,
			memory_used_bytes BIGINT DEFAULT 0,
			memory_total_bytes BIGINT DEFAULT 0,
			uptime_secs INTEGER DEFAULT 0,
			timestamp TIMESTAMPTZ,
			received_at TIMESTAMPTZ DEFAULT NOW()
		)`,
	}
	for _, statement := range statements {
		if _, err := pg.pool.Exec(pg.ctx, statement); err != nil {
			return err
		}
	}
	return nil
}

func postgresNullTime(value sql.NullTime) *time.Time {
	if !value.Valid {
		return nil
	}
	parsed := value.Time.UTC()
	return &parsed
}

func (pg *PostgresDB) UpsertInventory(inventory *DeviceInventory) error {
	if inventory == nil || inventory.DeviceID == "" {
		return errors.New("db: inventory device_id is required")
	}
	hardware := inventory.Hardware
	if hardware == "" {
		hardware = "{}"
	}
	software := inventory.Software
	if software == "" {
		software = "{}"
	}
	collectedAt := time.Now().UTC()
	if inventory.CollectedAt != nil && !inventory.CollectedAt.IsZero() {
		collectedAt = inventory.CollectedAt.UTC()
	}
	ctx, cancel := pg.opCtx()
	defer cancel()
	_, err := pg.pool.Exec(ctx, `
		INSERT INTO device_inventory (device_id, hardware, software, collected_at, received_at)
		VALUES ($1, $2::jsonb, $3::jsonb, $4, NOW())
		ON CONFLICT (device_id) DO UPDATE SET
			hardware = $2::jsonb, software = $3::jsonb, collected_at = $4, received_at = NOW()`,
		inventory.DeviceID, hardware, software, collectedAt)
	return err
}

func (pg *PostgresDB) GetInventory(deviceID string) (*DeviceInventory, error) {
	ctx, cancel := pg.opCtx()
	defer cancel()
	var (
		inventory   DeviceInventory
		collectedAt sql.NullTime
		receivedAt  sql.NullTime
	)
	err := pg.pool.QueryRow(ctx, `
		SELECT id, device_id, COALESCE(hardware::text, '{}'), COALESCE(software::text, '{}'), collected_at, received_at
		FROM device_inventory WHERE device_id = $1`, deviceID).
		Scan(&inventory.ID, &inventory.DeviceID, &inventory.Hardware, &inventory.Software, &collectedAt, &receivedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	inventory.CollectedAt = postgresNullTime(collectedAt)
	if parsed := postgresNullTime(receivedAt); parsed != nil {
		inventory.ReceivedAt = *parsed
	}
	return &inventory, nil
}

func (pg *PostgresDB) ListInventories() ([]*DeviceInventory, error) {
	ctx, cancel := pg.opCtx()
	defer cancel()
	rows, err := pg.pool.Query(ctx, `
		SELECT id, device_id, COALESCE(hardware::text, '{}'), COALESCE(software::text, '{}'), collected_at, received_at
		FROM device_inventory ORDER BY received_at DESC, id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*DeviceInventory
	for rows.Next() {
		var (
			inventory   DeviceInventory
			collectedAt sql.NullTime
			receivedAt  sql.NullTime
		)
		if err := rows.Scan(&inventory.ID, &inventory.DeviceID, &inventory.Hardware, &inventory.Software, &collectedAt, &receivedAt); err != nil {
			return nil, err
		}
		inventory.CollectedAt = postgresNullTime(collectedAt)
		if parsed := postgresNullTime(receivedAt); parsed != nil {
			inventory.ReceivedAt = *parsed
		}
		out = append(out, &inventory)
	}
	return out, rows.Err()
}

func (pg *PostgresDB) UpsertTelemetry(telemetry *DeviceTelemetry) error {
	if telemetry == nil || telemetry.DeviceID == "" {
		return errors.New("db: telemetry device_id is required")
	}
	timestamp := time.Now().UTC()
	if telemetry.Timestamp != nil && !telemetry.Timestamp.IsZero() {
		timestamp = telemetry.Timestamp.UTC()
	}
	ctx, cancel := pg.opCtx()
	defer cancel()
	_, err := pg.pool.Exec(ctx, `
		INSERT INTO device_telemetry (device_id, cpu_usage_percent, memory_used_bytes, memory_total_bytes, uptime_secs, timestamp, received_at)
		VALUES ($1, $2, $3, $4, $5, $6, NOW())
		ON CONFLICT (device_id) DO UPDATE SET
			cpu_usage_percent = $2, memory_used_bytes = $3, memory_total_bytes = $4,
			uptime_secs = $5, timestamp = $6, received_at = NOW()`,
		telemetry.DeviceID, telemetry.CPUUsagePercent, telemetry.MemoryUsedBytes,
		telemetry.MemoryTotalBytes, telemetry.UptimeSecs, timestamp)
	return err
}

func (pg *PostgresDB) GetTelemetry(deviceID string) (*DeviceTelemetry, error) {
	ctx, cancel := pg.opCtx()
	defer cancel()
	var (
		telemetry DeviceTelemetry
		timestamp sql.NullTime
		received  sql.NullTime
	)
	err := pg.pool.QueryRow(ctx, `
		SELECT id, device_id, COALESCE(cpu_usage_percent, 0), COALESCE(memory_used_bytes, 0),
			COALESCE(memory_total_bytes, 0), COALESCE(uptime_secs, 0), timestamp, received_at
		FROM device_telemetry WHERE device_id = $1`, deviceID).
		Scan(&telemetry.ID, &telemetry.DeviceID, &telemetry.CPUUsagePercent,
			&telemetry.MemoryUsedBytes, &telemetry.MemoryTotalBytes, &telemetry.UptimeSecs,
			&timestamp, &received)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	telemetry.Timestamp = postgresNullTime(timestamp)
	if parsed := postgresNullTime(received); parsed != nil {
		telemetry.ReceivedAt = *parsed
	}
	return &telemetry, nil
}
