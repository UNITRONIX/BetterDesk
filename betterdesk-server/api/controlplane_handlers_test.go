package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/unitronix/betterdesk-server/config"
	"github.com/unitronix/betterdesk-server/db"
)

type unsupportedBackupDatabase struct {
	db.Database
}

func TestHandleControlPlaneStatus(t *testing.T) {
	t.Setenv("CONSOLE_UI", "")
	cfg := config.DefaultConfig()
	srv := &Server{cfg: cfg}

	recorder := httptest.NewRecorder()
	srv.handleControlPlaneStatus(recorder, httptest.NewRequest(http.MethodGet, "/api/system/control-plane/status", nil))
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", recorder.Code, recorder.Body.String())
	}

	var body controlPlaneStatusResponse
	if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if body != (controlPlaneStatusResponse{Updater: "node", Backup: "go", Migrate: "node", ConsoleUI: "node"}) {
		t.Fatalf("unexpected control-plane status: %+v", body)
	}

	t.Setenv("CONSOLE_UI", "go")
	recorder = httptest.NewRecorder()
	srv.handleControlPlaneStatus(recorder, httptest.NewRequest(http.MethodGet, "/api/system/control-plane/status", nil))
	if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode Go UI response: %v", err)
	}
	if body.ConsoleUI != "go" {
		t.Fatalf("consoleUI = %q, want go", body.ConsoleUI)
	}
}

func TestHandleBackupCreateAndListSQLite(t *testing.T) {
	dataDir := t.TempDir()
	t.Setenv("DATA_DIR", dataDir)
	t.Setenv("CONSOLE_DATA_DIR", "")

	databasePath := filepath.Join(dataDir, "betterdesk.sqlite3")
	database, err := db.OpenSQLite(databasePath)
	if err != nil {
		t.Fatalf("open SQLite database: %v", err)
	}
	defer database.Close()
	if err := database.Migrate(); err != nil {
		t.Fatalf("migrate SQLite database: %v", err)
	}
	if err := database.UpsertPeer(&db.Peer{ID: "BACKUP1", Hostname: "backup-test"}); err != nil {
		t.Fatalf("insert peer: %v", err)
	}

	cfg := config.DefaultConfig()
	cfg.DBPath = databasePath
	srv := &Server{cfg: cfg, db: database}

	createRecorder := httptest.NewRecorder()
	srv.handleBackupCreate(createRecorder, httptest.NewRequest(http.MethodPost, "/api/system/backup/create", nil))
	if createRecorder.Code != http.StatusCreated {
		t.Fatalf("create status = %d, want 201: %s", createRecorder.Code, createRecorder.Body.String())
	}
	var created controlPlaneBackup
	if err := json.Unmarshal(createRecorder.Body.Bytes(), &created); err != nil {
		t.Fatalf("decode create response: %v", err)
	}
	if created.Name == "" || created.Size == 0 {
		t.Fatalf("unexpected backup metadata: %+v", created)
	}

	backupPath := filepath.Join(dataDir, "backups", created.Name)
	if info, err := os.Stat(backupPath); err != nil {
		t.Fatalf("stat backup file: %v", err)
	} else if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("backup permissions = %o, want 600", info.Mode().Perm())
	}
	snapshot, err := db.OpenSQLite(backupPath)
	if err != nil {
		t.Fatalf("open backup snapshot: %v", err)
	}
	peer, err := snapshot.GetPeer("BACKUP1")
	_ = snapshot.Close()
	if err != nil || peer == nil || peer.Hostname != "backup-test" {
		t.Fatalf("backup snapshot did not preserve database contents: peer=%+v err=%v", peer, err)
	}

	listRecorder := httptest.NewRecorder()
	srv.handleBackupList(listRecorder, httptest.NewRequest(http.MethodGet, "/api/system/backup/list", nil))
	if listRecorder.Code != http.StatusOK {
		t.Fatalf("list status = %d, want 200: %s", listRecorder.Code, listRecorder.Body.String())
	}
	var listed struct {
		Backups []controlPlaneBackup `json:"backups"`
	}
	if err := json.Unmarshal(listRecorder.Body.Bytes(), &listed); err != nil {
		t.Fatalf("decode list response: %v", err)
	}
	if len(listed.Backups) != 1 || listed.Backups[0].Name != created.Name {
		t.Fatalf("unexpected listed backups: %+v", listed.Backups)
	}
}

func TestPostgresDumpDSNStripsPoolSetting(t *testing.T) {
	dsn, password, err := postgresDumpDSN("postgres://betterdesk:s3cret@127.0.0.1:5432/betterdesk?sslmode=disable&pool_max_conns=10")
	if err != nil {
		t.Fatal(err)
	}
	if password != "s3cret" {
		t.Fatalf("password = %q", password)
	}
	if strings.Contains(dsn, "s3cret") || strings.Contains(dsn, "pool_max_conns") {
		t.Fatalf("dump DSN leaked a secret or pool setting: %s", dsn)
	}
	if !strings.Contains(dsn, "sslmode=disable") {
		t.Fatalf("dump DSN = %s", dsn)
	}
}

func TestHandleBackupCreateRejectsUnsupportedDatabase(t *testing.T) {
	srv := &Server{cfg: config.DefaultConfig(), db: unsupportedBackupDatabase{}}
	recorder := httptest.NewRecorder()
	srv.handleBackupCreate(recorder, httptest.NewRequest(http.MethodPost, "/api/system/backup/create", nil))

	if recorder.Code != http.StatusNotImplemented {
		t.Fatalf("status = %d, want 501: %s", recorder.Code, recorder.Body.String())
	}
	var body map[string]string
	if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if body["code"] != "backup_engine_unsupported" {
		t.Fatalf("code = %q, want backup_engine_unsupported", body["code"])
	}
}
