package db

import (
	"path/filepath"
	"testing"
	"time"
)

func testInventoryStore(t *testing.T, store InventoryStore) {
	t.Helper()

	if got, err := store.GetInventory("missing-device"); err != nil || got != nil {
		t.Fatalf("missing inventory = %+v, err=%v", got, err)
	}
	if got, err := store.GetTelemetry("missing-device"); err != nil || got != nil {
		t.Fatalf("missing telemetry = %+v, err=%v", got, err)
	}

	collectedAt := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	if err := store.UpsertInventory(&DeviceInventory{
		DeviceID:    "DEV-1",
		Hardware:    `{"hostname":"workstation-1","os_name":"Windows","os_version":"11"}`,
		Software:    `{"apps":[{"name":"Browser","version":"1.0"}]}`,
		CollectedAt: &collectedAt,
	}); err != nil {
		t.Fatalf("upsert first inventory: %v", err)
	}
	inventory, err := store.GetInventory("DEV-1")
	if err != nil || inventory == nil {
		t.Fatalf("get inventory = %+v, err=%v", inventory, err)
	}
	if inventory.DeviceID != "DEV-1" || inventory.Hardware != `{"hostname":"workstation-1","os_name":"Windows","os_version":"11"}` ||
		inventory.Software != `{"apps":[{"name":"Browser","version":"1.0"}]}` {
		t.Fatalf("inventory = %+v", inventory)
	}
	if inventory.CollectedAt == nil || !inventory.CollectedAt.Equal(collectedAt) {
		t.Fatalf("collected_at = %v, want %v", inventory.CollectedAt, collectedAt)
	}
	if inventory.ReceivedAt.IsZero() {
		t.Fatal("received_at is zero after upsert")
	}

	if err := store.UpsertInventory(&DeviceInventory{
		DeviceID:    "DEV-2",
		Hardware:    `{"hostname":"workstation-2"}`,
		Software:    `{"apps":[]}`,
		CollectedAt: &collectedAt,
	}); err != nil {
		t.Fatalf("upsert second inventory: %v", err)
	}
	list, err := store.ListInventories()
	if err != nil || len(list) < 2 {
		t.Fatalf("list inventories = %d, err=%v", len(list), err)
	}
	indexOne, indexTwo := -1, -1
	for i, row := range list {
		switch row.DeviceID {
		case "DEV-1":
			indexOne = i
		case "DEV-2":
			indexTwo = i
		}
	}
	if indexOne < 0 || indexTwo < 0 || indexTwo > indexOne {
		t.Fatalf("inventory order = one:%d two:%d", indexOne, indexTwo)
	}

	if err := store.UpsertInventory(&DeviceInventory{
		DeviceID:    "DEV-1",
		Hardware:    `{"hostname":"workstation-1-renamed"}`,
		Software:    `{"apps":[{"name":"Editor","version":"2.0"}]}`,
		CollectedAt: &collectedAt,
	}); err != nil {
		t.Fatalf("update inventory: %v", err)
	}
	inventory, err = store.GetInventory("DEV-1")
	if err != nil || inventory == nil || inventory.Hardware != `{"hostname":"workstation-1-renamed"}` ||
		inventory.Software != `{"apps":[{"name":"Editor","version":"2.0"}]}` {
		t.Fatalf("updated inventory = %+v, err=%v", inventory, err)
	}
	if list, err = store.ListInventories(); err != nil || len(list) < 2 {
		t.Fatalf("list after update = %d, err=%v", len(list), err)
	}

	timestamp := time.Now().UTC().Add(-10 * time.Minute).Truncate(time.Second)
	if err := store.UpsertTelemetry(&DeviceTelemetry{
		DeviceID:         "DEV-1",
		CPUUsagePercent:  12.5,
		MemoryUsedBytes:  4 << 30,
		MemoryTotalBytes: 16 << 30,
		UptimeSecs:       3600,
		Timestamp:        &timestamp,
	}); err != nil {
		t.Fatalf("upsert telemetry: %v", err)
	}
	telemetry, err := store.GetTelemetry("DEV-1")
	if err != nil || telemetry == nil {
		t.Fatalf("get telemetry = %+v, err=%v", telemetry, err)
	}
	if telemetry.CPUUsagePercent != 12.5 || telemetry.MemoryUsedBytes != 4<<30 ||
		telemetry.MemoryTotalBytes != 16<<30 || telemetry.UptimeSecs != 3600 {
		t.Fatalf("telemetry = %+v", telemetry)
	}
	if telemetry.Timestamp == nil || !telemetry.Timestamp.Equal(timestamp) {
		t.Fatalf("telemetry timestamp = %v, want %v", telemetry.Timestamp, timestamp)
	}
	if telemetry.ReceivedAt.IsZero() {
		t.Fatal("telemetry received_at is zero after upsert")
	}
	if err := store.UpsertTelemetry(&DeviceTelemetry{
		DeviceID:         "DEV-1",
		CPUUsagePercent:  42.0,
		MemoryUsedBytes:  6 << 30,
		MemoryTotalBytes: 16 << 30,
		UptimeSecs:       7200,
		Timestamp:        &timestamp,
	}); err != nil {
		t.Fatalf("update telemetry: %v", err)
	}
	telemetry, err = store.GetTelemetry("DEV-1")
	if err != nil || telemetry == nil || telemetry.CPUUsagePercent != 42.0 ||
		telemetry.MemoryUsedBytes != 6<<30 || telemetry.UptimeSecs != 7200 {
		t.Fatalf("updated telemetry = %+v, err=%v", telemetry, err)
	}
}

func TestInventorySQLiteNewDatabase(t *testing.T) {
	database, err := OpenSQLite(filepath.Join(t.TempDir(), "inventory.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	if err := database.Migrate(); err != nil {
		t.Fatal(err)
	}
	testInventoryStore(t, database)
	if err := database.Migrate(); err != nil {
		t.Fatalf("repeat migration: %v", err)
	}
	inventory, err := database.GetInventory("DEV-1")
	if err != nil || inventory == nil || inventory.Hardware != `{"hostname":"workstation-1-renamed"}` {
		t.Fatalf("inventory lost after repeat migration: %+v, %v", inventory, err)
	}
}

func TestInventorySQLiteUpgradePath(t *testing.T) {
	database, err := OpenSQLite(filepath.Join(t.TempDir(), "upgrade.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })

	// Simulate a Node-written database: the tables already exist with the Node
	// DDL and rows written by the Node console.
	if _, err := database.db.Exec(`
		CREATE TABLE device_inventory (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			device_id TEXT NOT NULL,
			hardware TEXT DEFAULT '{}',
			software TEXT DEFAULT '{}',
			collected_at TEXT,
			received_at TEXT DEFAULT (datetime('now')),
			UNIQUE(device_id)
		);
		CREATE TABLE device_telemetry (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			device_id TEXT NOT NULL,
			cpu_usage_percent REAL DEFAULT 0,
			memory_used_bytes INTEGER DEFAULT 0,
			memory_total_bytes INTEGER DEFAULT 0,
			uptime_secs INTEGER DEFAULT 0,
			timestamp TEXT,
			received_at TEXT DEFAULT (datetime('now')),
			UNIQUE(device_id)
		);
		INSERT INTO device_inventory (device_id, hardware, software, collected_at)
		VALUES ('LEGACY-1', '{"hostname":"legacy-node"}', '{"apps":[]}', '2026-01-01 10:00:00');
		INSERT INTO device_telemetry (device_id, cpu_usage_percent, memory_used_bytes, memory_total_bytes, uptime_secs, timestamp)
		VALUES ('LEGACY-1', 7.5, 1024, 2048, 60, '2026-01-01 10:00:00');
	`); err != nil {
		t.Fatal(err)
	}

	if err := database.Migrate(); err != nil {
		t.Fatalf("upgrade migration failed: %v", err)
	}
	inventory, err := database.GetInventory("LEGACY-1")
	if err != nil || inventory == nil {
		t.Fatalf("legacy inventory lost after upgrade: %+v, %v", inventory, err)
	}
	if inventory.Hardware != `{"hostname":"legacy-node"}` {
		t.Fatalf("legacy inventory hardware = %q", inventory.Hardware)
	}
	if inventory.CollectedAt == nil {
		t.Fatal("legacy collected_at was not parsed")
	}
	telemetry, err := database.GetTelemetry("LEGACY-1")
	if err != nil || telemetry == nil || telemetry.CPUUsagePercent != 7.5 || telemetry.MemoryTotalBytes != 2048 {
		t.Fatalf("legacy telemetry = %+v, %v", telemetry, err)
	}
	if telemetry.Timestamp == nil {
		t.Fatal("legacy telemetry timestamp was not parsed")
	}
	testInventoryStore(t, database)
}

func TestInventoryPostgresNewDatabase(t *testing.T) {
	database, cleanup := testPostgresIsolatedSchema(t, "inventory_new")
	t.Cleanup(cleanup)
	if err := database.Migrate(); err != nil {
		t.Fatal(err)
	}
	testInventoryStore(t, database)
	if err := database.Migrate(); err != nil {
		t.Fatalf("repeat migration: %v", err)
	}
	inventory, err := database.GetInventory("DEV-1")
	if err != nil || inventory == nil || inventory.Hardware != `{"hostname":"workstation-1-renamed"}` {
		t.Fatalf("inventory lost after repeat migration: %+v, %v", inventory, err)
	}
}

func TestInventoryPostgresUpgradePath(t *testing.T) {
	database, cleanup := testPostgresIsolatedSchema(t, "inventory_upgrade")
	t.Cleanup(cleanup)

	var exists bool
	if err := database.pool.QueryRow(database.ctx,
		`SELECT EXISTS (SELECT 1 FROM information_schema.tables WHERE table_schema = current_schema() AND table_name = 'device_inventory')`).Scan(&exists); err != nil {
		t.Fatal(err)
	}
	if exists {
		t.Fatal("isolated schema is not empty")
	}
	if _, err := database.pool.Exec(database.ctx, `
		CREATE TABLE device_inventory (
			id SERIAL PRIMARY KEY,
			device_id TEXT NOT NULL UNIQUE,
			hardware JSONB DEFAULT '{}',
			software JSONB DEFAULT '{}',
			collected_at TIMESTAMPTZ,
			received_at TIMESTAMPTZ DEFAULT NOW()
		);
		CREATE TABLE device_telemetry (
			id SERIAL PRIMARY KEY,
			device_id TEXT NOT NULL UNIQUE,
			cpu_usage_percent REAL DEFAULT 0,
			memory_used_bytes BIGINT DEFAULT 0,
			memory_total_bytes BIGINT DEFAULT 0,
			uptime_secs INTEGER DEFAULT 0,
			timestamp TIMESTAMPTZ,
			received_at TIMESTAMPTZ DEFAULT NOW()
		);
		INSERT INTO device_inventory (device_id, hardware, software, collected_at)
		VALUES ('LEGACY-1', '{"hostname":"legacy-node"}', '{"apps":[]}', '2026-01-01T10:00:00Z');
		INSERT INTO device_telemetry (device_id, cpu_usage_percent, memory_used_bytes, memory_total_bytes, uptime_secs, timestamp)
		VALUES ('LEGACY-1', 7.5, 1024, 2048, 60, '2026-01-01T10:00:00Z');
	`); err != nil {
		t.Fatal(err)
	}

	if err := database.Migrate(); err != nil {
		t.Fatalf("upgrade migration failed: %v", err)
	}
	inventory, err := database.GetInventory("LEGACY-1")
	if err != nil || inventory == nil {
		t.Fatalf("legacy inventory lost after upgrade: %+v, %v", inventory, err)
	}
	if inventory.Hardware != `{"hostname": "legacy-node"}` {
		t.Fatalf("legacy inventory hardware = %q", inventory.Hardware)
	}
	if inventory.CollectedAt == nil {
		t.Fatal("legacy collected_at was not parsed")
	}
	telemetry, err := database.GetTelemetry("LEGACY-1")
	if err != nil || telemetry == nil || telemetry.CPUUsagePercent != 7.5 || telemetry.MemoryTotalBytes != 2048 {
		t.Fatalf("legacy telemetry = %+v, %v", telemetry, err)
	}
	if telemetry.Timestamp == nil {
		t.Fatal("legacy telemetry timestamp was not parsed")
	}
	testInventoryStore(t, database)
}
