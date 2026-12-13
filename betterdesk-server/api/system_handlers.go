package api

import (
	"errors"
	"net/http"

	"github.com/unitronix/betterdesk-server/db"
)

type databaseStatusResponse struct {
	Engine             string `json:"engine"`
	ActiveDevices      int    `json:"activeDevices"`
	Limit              int    `json:"limit"`
	MigrationRequired  bool   `json:"migrationRequired"`
	MigrationAvailable bool   `json:"migrationAvailable"`
}

func (s *Server) handleDatabaseStatus(w http.ResponseWriter, _ *http.Request) {
	activeDevices, _, err := s.db.GetPeerCount()
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{
			"error": "database_status_unavailable",
		})
		return
	}

	status := databaseStatusResponse{
		Engine:        "postgres",
		ActiveDevices: activeDevices,
	}
	if db.IsSQLite(s.db) {
		status.Engine = "sqlite"
		status.Limit = db.SQLiteMaxActiveDevices()
		status.MigrationAvailable = true
		// At the limit new enrolls are already blocked — prompt migration then.
		status.MigrationRequired = activeDevices >= status.Limit
	}
	writeJSON(w, http.StatusOK, status)
}

func writeSQLiteDeviceLimitError(w http.ResponseWriter, err error) bool {
	if !errors.Is(err, db.ErrSQLiteDeviceLimit) {
		return false
	}
	writeJSON(w, http.StatusForbidden, map[string]string{
		"error": "sqlite_device_limit",
		"code":  "sqlite_device_limit",
	})
	return true
}
