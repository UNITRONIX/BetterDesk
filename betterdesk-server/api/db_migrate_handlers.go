package api

import (
	"net/http"
)

// handleDatabaseMigratePostgres reserves the native migration endpoint for
// future Go ownership. Until then, the Node panel orchestrator remains the
// supported migration path.
func (s *Server) handleDatabaseMigratePostgres(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusNotImplemented, map[string]string{
		"code":    "migrate_not_native_yet",
		"message": "use panel orchestrator",
	})
}
