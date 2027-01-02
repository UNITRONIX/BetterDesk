package db

import (
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// SQLite implementation of InventoryStore (see inventory.go). The DDL and
// queries mirror web-nodejs/services/dbAdapter.js so Node and Go read and write
// the same rows with identical semantics.

func migrateSQLiteInventory(database *sql.DB) error {
	statements := []string{
		`CREATE TABLE IF NOT EXISTS device_inventory (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			device_id TEXT NOT NULL,
			hardware TEXT DEFAULT '{}',
			software TEXT DEFAULT '{}',
			collected_at TEXT,
			received_at TEXT DEFAULT (datetime('now')),
			UNIQUE(device_id)
		)`,
		`CREATE TABLE IF NOT EXISTS device_telemetry (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			device_id TEXT NOT NULL,
			cpu_usage_percent REAL DEFAULT 0,
			memory_used_bytes INTEGER DEFAULT 0,
			memory_total_bytes INTEGER DEFAULT 0,
			uptime_secs INTEGER DEFAULT 0,
			timestamp TEXT,
			received_at TEXT DEFAULT (datetime('now')),
			UNIQUE(device_id)
		)`,
	}
	for _, statement := range statements {
		if _, err := database.Exec(statement); err != nil {
			return fmt.Errorf("db: SQLite inventory migration failed: %w\nStatement: %s", err, statement)
		}
	}
	return nil
}

func sqliteNullTime(value sql.NullString) *time.Time {
	if !value.Valid || value.String == "" {
		return nil
	}
	parsed := parsePanelSessionTime(value.String)
	if parsed.IsZero() {
		return nil
	}
	return &parsed
}

func (s *SQLiteDB) UpsertInventory(inventory *DeviceInventory) error {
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
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`
		INSERT INTO device_inventory (device_id, hardware, software, collected_at, received_at)
		VALUES (?, ?, ?, ?, datetime('now'))
		ON CONFLICT(device_id) DO UPDATE SET
			hardware = excluded.hardware,
			software = excluded.software,
			collected_at = excluded.collected_at,
			received_at = datetime('now')`,
		inventory.DeviceID, hardware, software, formatPanelSessionTime(collectedAt))
	return err
}

func (s *SQLiteDB) scanSQLiteInventory(scanner interface{ Scan(...any) error }) (*DeviceInventory, error) {
	var (
		inventory   DeviceInventory
		collectedAt sql.NullString
		receivedAt  sql.NullString
	)
	if err := scanner.Scan(&inventory.ID, &inventory.DeviceID, &inventory.Hardware, &inventory.Software, &collectedAt, &receivedAt); err != nil {
		return nil, err
	}
	inventory.CollectedAt = sqliteNullTime(collectedAt)
	if parsed := sqliteNullTime(receivedAt); parsed != nil {
		inventory.ReceivedAt = *parsed
	}
	return &inventory, nil
}

func (s *SQLiteDB) GetInventory(deviceID string) (*DeviceInventory, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	row := s.db.QueryRow(`
		SELECT id, device_id, COALESCE(hardware, '{}'), COALESCE(software, '{}'), collected_at, received_at
		FROM device_inventory WHERE device_id = ?`, deviceID)
	inventory, err := s.scanSQLiteInventory(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return inventory, nil
}

func (s *SQLiteDB) ListInventories() ([]*DeviceInventory, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rows, err := s.db.Query(`
		SELECT id, device_id, COALESCE(hardware, '{}'), COALESCE(software, '{}'), collected_at, received_at
		FROM device_inventory ORDER BY received_at DESC, id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*DeviceInventory
	for rows.Next() {
		inventory, err := s.scanSQLiteInventory(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, inventory)
	}
	return out, rows.Err()
}

func (s *SQLiteDB) UpsertTelemetry(telemetry *DeviceTelemetry) error {
	if telemetry == nil || telemetry.DeviceID == "" {
		return errors.New("db: telemetry device_id is required")
	}
	timestamp := time.Now().UTC()
	if telemetry.Timestamp != nil && !telemetry.Timestamp.IsZero() {
		timestamp = telemetry.Timestamp.UTC()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`
		INSERT INTO device_telemetry (device_id, cpu_usage_percent, memory_used_bytes, memory_total_bytes, uptime_secs, timestamp, received_at)
		VALUES (?, ?, ?, ?, ?, ?, datetime('now'))
		ON CONFLICT(device_id) DO UPDATE SET
			cpu_usage_percent = excluded.cpu_usage_percent,
			memory_used_bytes = excluded.memory_used_bytes,
			memory_total_bytes = excluded.memory_total_bytes,
			uptime_secs = excluded.uptime_secs,
			timestamp = excluded.timestamp,
			received_at = datetime('now')`,
		telemetry.DeviceID, telemetry.CPUUsagePercent, telemetry.MemoryUsedBytes,
		telemetry.MemoryTotalBytes, telemetry.UptimeSecs, formatPanelSessionTime(timestamp))
	return err
}

func (s *SQLiteDB) GetTelemetry(deviceID string) (*DeviceTelemetry, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var (
		telemetry DeviceTelemetry
		timestamp sql.NullString
		received  sql.NullString
	)
	err := s.db.QueryRow(`
		SELECT id, device_id, COALESCE(cpu_usage_percent, 0), COALESCE(memory_used_bytes, 0),
			COALESCE(memory_total_bytes, 0), COALESCE(uptime_secs, 0), timestamp, received_at
		FROM device_telemetry WHERE device_id = ?`, deviceID).
		Scan(&telemetry.ID, &telemetry.DeviceID, &telemetry.CPUUsagePercent,
			&telemetry.MemoryUsedBytes, &telemetry.MemoryTotalBytes, &telemetry.UptimeSecs,
			&timestamp, &received)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	telemetry.Timestamp = sqliteNullTime(timestamp)
	if parsed := sqliteNullTime(received); parsed != nil {
		telemetry.ReceivedAt = *parsed
	}
	return &telemetry, nil
}
