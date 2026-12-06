package api

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/unitronix/betterdesk-server/db"
)

const (
	controlPlaneBackupPrefix = "betterdesk-"
	controlPlaneBackupSuffix = ".sqlite"
)

type controlPlaneStatusResponse struct {
	Updater   string `json:"updater"`
	Backup    string `json:"backup"`
	Migrate   string `json:"migrate"`
	ConsoleUI string `json:"consoleUI"`
}

func (s *Server) handleControlPlaneStatus(w http.ResponseWriter, _ *http.Request) {
	consoleUI := ""
	if s.cfg != nil {
		consoleUI = s.cfg.ConsoleUI
	}
	if configured := strings.TrimSpace(os.Getenv("CONSOLE_UI")); configured != "" {
		consoleUI = configured
	}
	consoleUI = strings.ToLower(strings.TrimSpace(consoleUI))
	if consoleUI != "go" {
		consoleUI = "node"
	}

	writeJSON(w, http.StatusOK, controlPlaneStatusResponse{
		Updater:   "node",
		Backup:    "go",
		Migrate:   "node",
		ConsoleUI: consoleUI,
	})
}

type controlPlaneBackup struct {
	Name      string `json:"name"`
	Size      int64  `json:"size"`
	CreatedAt string `json:"createdAt"`
}

func (s *Server) handleBackupCreate(w http.ResponseWriter, r *http.Request) {
	if s.db == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"code": "database_unavailable"})
		return
	}
	sqlite, ok := s.db.(*db.SQLiteDB)
	if !ok {
		writeJSON(w, http.StatusNotImplemented, map[string]string{"code": "backup_engine_unsupported"})
		return
	}
	if s.cfg == nil || strings.TrimSpace(s.cfg.DBPath) == "" {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"code": "database_path_unavailable"})
		return
	}

	backupDir := filepath.Join(s.controlPlaneDataDir(), "backups")
	if err := os.MkdirAll(backupDir, 0o700); err != nil {
		writeInternalError(w, err, "CreateBackupDirectory")
		return
	}

	// SQLite VACUUM INTO requires a nonexistent destination. A private temporary
	// subdirectory keeps the snapshot out of the list until it is complete.
	tempDir, err := os.MkdirTemp(backupDir, ".betterdesk-backup-")
	if err != nil {
		writeInternalError(w, err, "CreateTemporaryBackupDirectory")
		return
	}
	defer os.RemoveAll(tempDir)

	tempPath := filepath.Join(tempDir, "snapshot.sqlite")
	suffix := strings.TrimPrefix(filepath.Base(tempDir), ".betterdesk-backup-")
	name := fmt.Sprintf("%s%s-%s%s", controlPlaneBackupPrefix, time.Now().UTC().Format("20060102T150405.000000000Z"), suffix, controlPlaneBackupSuffix)
	finalPath := filepath.Join(backupDir, name)
	if err := sqlite.SnapshotTo(r.Context(), tempPath); err != nil {
		_ = os.Remove(tempPath)
		writeInternalError(w, err, "CreateSQLiteBackup")
		return
	}
	if err := os.Chmod(tempPath, 0o600); err != nil {
		_ = os.Remove(tempPath)
		writeInternalError(w, err, "SecureSQLiteBackup")
		return
	}
	if err := os.Rename(tempPath, finalPath); err != nil {
		_ = os.Remove(tempPath)
		writeInternalError(w, err, "PublishSQLiteBackup")
		return
	}

	info, err := os.Stat(finalPath)
	if err != nil {
		writeInternalError(w, err, "StatSQLiteBackup")
		return
	}
	writeJSON(w, http.StatusCreated, controlPlaneBackup{
		Name:      name,
		Size:      info.Size(),
		CreatedAt: info.ModTime().UTC().Format(time.RFC3339),
	})
}

func (s *Server) handleBackupList(w http.ResponseWriter, _ *http.Request) {
	backupDir := filepath.Join(s.controlPlaneDataDir(), "backups")
	entries, err := os.ReadDir(backupDir)
	if os.IsNotExist(err) {
		writeJSON(w, http.StatusOK, map[string]any{"backups": []controlPlaneBackup{}})
		return
	}
	if err != nil {
		writeInternalError(w, err, "ListBackups")
		return
	}

	backups := make([]controlPlaneBackup, 0, len(entries))
	for _, entry := range entries {
		if !strings.HasPrefix(entry.Name(), controlPlaneBackupPrefix) ||
			!strings.HasSuffix(entry.Name(), controlPlaneBackupSuffix) ||
			entry.Type()&os.ModeSymlink != 0 {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			writeInternalError(w, err, "InspectBackup")
			return
		}
		if !info.Mode().IsRegular() {
			continue
		}
		backups = append(backups, controlPlaneBackup{
			Name:      entry.Name(),
			Size:      info.Size(),
			CreatedAt: info.ModTime().UTC().Format(time.RFC3339),
		})
	}
	sort.Slice(backups, func(i, j int) bool {
		return backups[i].CreatedAt > backups[j].CreatedAt
	})
	writeJSON(w, http.StatusOK, map[string]any{"backups": backups})
}

func (s *Server) handleUpdaterCheck(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusNotImplemented, map[string]string{
		"code":    "updater_not_native_yet",
		"message": "The Node console remains the updater owner until Go update and rollback support is implemented.",
	})
}

func (s *Server) controlPlaneDataDir() string {
	for _, key := range []string{"DATA_DIR", "CONSOLE_DATA_DIR"} {
		if value := strings.TrimSpace(os.Getenv(key)); value != "" {
			return value
		}
	}
	if s.cfg != nil && strings.TrimSpace(s.cfg.DBPath) != "" &&
		!strings.HasPrefix(strings.ToLower(s.cfg.DBPath), "postgres://") &&
		!strings.HasPrefix(strings.ToLower(s.cfg.DBPath), "postgresql://") {
		return filepath.Dir(s.cfg.DBPath)
	}
	return "data"
}
