package db

import "time"

// Hardware/software inventory persistence (plan P12). The tables match the
// Node console schema (device_inventory, device_telemetry) so both consoles
// can read the same rows during the migration window.
//
// Hardware and Software are raw JSON documents kept as text so the store never
// interprets the agent payload; the API layer decodes and flattens them.

// DeviceInventory is the latest hardware/software snapshot of one device.
type DeviceInventory struct {
	ID          int64
	DeviceID    string
	Hardware    string
	Software    string
	CollectedAt *time.Time
	ReceivedAt  time.Time
}

// DeviceTelemetry is the latest lightweight telemetry sample of one device.
type DeviceTelemetry struct {
	ID               int64
	DeviceID         string
	CPUUsagePercent  float64
	MemoryUsedBytes  int64
	MemoryTotalBytes int64
	UptimeSecs       int64
	Timestamp        *time.Time
	ReceivedAt       time.Time
}

// InventoryStore is the persistence surface for the inventory domain (plan
// P12). Both SQLite and PostgreSQL implement it.
type InventoryStore interface {
	UpsertInventory(inventory *DeviceInventory) error
	GetInventory(deviceID string) (*DeviceInventory, error)
	ListInventories() ([]*DeviceInventory, error)

	UpsertTelemetry(telemetry *DeviceTelemetry) error
	GetTelemetry(deviceID string) (*DeviceTelemetry, error)
}

var (
	_ InventoryStore = (*SQLiteDB)(nil)
	_ InventoryStore = (*PostgresDB)(nil)
)
