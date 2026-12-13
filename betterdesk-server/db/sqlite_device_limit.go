package db

import (
	"errors"
	"os"
	"strconv"
	"strings"
)

const (
	sqliteMaxActiveDevicesEnv = "SQLITE_MAX_ACTIVE_DEVICES"
	defaultSQLiteMaxDevices   = 50
)

// ErrSQLiteDeviceLimit indicates that a new peer cannot be enrolled because
// the SQLite active-device limit has been reached.
var ErrSQLiteDeviceLimit = errors.New("sqlite_device_limit")

// IsSQLite reports whether database is backed by SQLite.
func IsSQLite(database Database) bool {
	_, ok := database.(*SQLiteDB)
	return ok
}

// SQLiteMaxActiveDevices returns the configured SQLite active-device limit.
// Invalid values use the default; values below one are clamped to one.
func SQLiteMaxActiveDevices() int {
	value := strings.TrimSpace(os.Getenv(sqliteMaxActiveDevicesEnv))
	if value == "" {
		return defaultSQLiteMaxDevices
	}
	limit, err := strconv.Atoi(value)
	if err != nil {
		return defaultSQLiteMaxDevices
	}
	if limit < 1 {
		return 1
	}
	return limit
}

// EnforceSQLiteNewPeerLimit blocks only missing peer IDs when the SQLite
// active-device limit has been reached. Existing and soft-deleted IDs are not
// treated as new here; soft-deleted IDs are handled by the enrollment/restore
// flows independently.
func EnforceSQLiteNewPeerLimit(database Database, peerID string) error {
	if !IsSQLite(database) {
		return nil
	}

	state, err := database.GetPeerIDState(peerID)
	if err != nil {
		return err
	}
	if state != PeerIDMissing {
		return nil
	}

	activeDevices, _, err := database.GetPeerCount()
	if err != nil {
		return err
	}
	if activeDevices >= SQLiteMaxActiveDevices() {
		return ErrSQLiteDeviceLimit
	}
	return nil
}
