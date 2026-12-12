package api

import (
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/unitronix/betterdesk-server/db"
)

const (
	controlPlaneBackupPrefix = "betterdesk-"
	controlPlaneBackupSuffix = ".sqlite"
	controlPlaneDumpSuffix   = ".dump"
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
		Updater:   s.updaterOwner(),
		Backup:    "go",
		Migrate:   "go",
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
	if _, ok := s.db.(*db.PostgresDB); ok {
		s.createPostgresBackup(w, r)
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
		name := entry.Name()
		if !strings.HasPrefix(name, controlPlaneBackupPrefix) ||
			(!strings.HasSuffix(name, controlPlaneBackupSuffix) && !strings.HasSuffix(name, controlPlaneDumpSuffix)) ||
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
	version := ""
	if s != nil {
		version = s.version
	}
	// Install and rollback stay on the Node console. Go only reports that fact
	// so a future single-binary host can show the same status without a 501.
	writeJSON(w, http.StatusOK, map[string]any{
		"owner":         "node",
		"nativeInstall": false,
		"version":       version,
		"code":          "updater_owned_by_console",
		"message":       "The Node console remains the updater owner. Go does not install or roll back releases.",
	})
}

func (s *Server) createPostgresBackup(w http.ResponseWriter, r *http.Request) {
	if s.cfg == nil || !strings.HasPrefix(strings.ToLower(strings.TrimSpace(s.cfg.DBPath)), "postgres") {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"code": "database_path_unavailable"})
		return
	}
	if _, err := exec.LookPath("pg_dump"); err != nil {
		writeJSON(w, http.StatusNotImplemented, map[string]string{
			"code":    "backup_pg_dump_missing",
			"message": "PostgreSQL backup needs pg_dump on PATH. The Node console backup remains available.",
		})
		return
	}
	dsn, password, err := postgresDumpDSN(s.cfg.DBPath)
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"code": "database_path_unavailable"})
		return
	}
	backupDir := filepath.Join(s.controlPlaneDataDir(), "backups")
	if err := os.MkdirAll(backupDir, 0o700); err != nil {
		writeInternalError(w, err, "CreateBackupDirectory")
		return
	}
	name := fmt.Sprintf("%s%s%s", controlPlaneBackupPrefix, time.Now().UTC().Format("20060102T150405.000000000Z"), controlPlaneDumpSuffix)
	finalPath := filepath.Join(backupDir, name)
	cmd := exec.CommandContext(r.Context(), "pg_dump", "--format=custom", "--file", finalPath, "--dbname", dsn)
	cmd.Env = append(os.Environ(), "PGPASSWORD="+password)
	output, err := cmd.CombinedOutput()
	if err != nil {
		_ = os.Remove(finalPath)
		writeJSON(w, http.StatusBadGateway, map[string]string{
			"code":    "backup_pg_dump_failed",
			"message": trimDumpError(output),
		})
		return
	}
	if err := os.Chmod(finalPath, 0o600); err != nil {
		_ = os.Remove(finalPath)
		writeInternalError(w, err, "SecurePostgresBackup")
		return
	}
	info, err := os.Stat(finalPath)
	if err != nil {
		writeInternalError(w, err, "StatPostgresBackup")
		return
	}
	writeJSON(w, http.StatusCreated, controlPlaneBackup{
		Name:      name,
		Size:      info.Size(),
		CreatedAt: info.ModTime().UTC().Format(time.RFC3339),
	})
}

func postgresDumpDSN(raw string) (string, string, error) {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return "", "", err
	}
	if parsed.User == nil {
		return "", "", fmt.Errorf("postgres dsn has no user")
	}
	password, _ := parsed.User.Password()
	parsed.User = url.User(parsed.User.Username())
	query := parsed.Query()
	query.Del("pool_max_conns")
	parsed.RawQuery = query.Encode()
	return parsed.String(), password, nil
}

func trimDumpError(output []byte) string {
	text := strings.TrimSpace(string(output))
	if text == "" {
		return "pg_dump failed"
	}
	if len(text) > 240 {
		text = text[:240]
	}
	return text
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
