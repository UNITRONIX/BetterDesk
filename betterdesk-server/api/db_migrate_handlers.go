package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/unitronix/betterdesk-server/audit"
	"github.com/unitronix/betterdesk-server/db"
	"github.com/unitronix/betterdesk-server/internal/migrate"
)

type databaseMigrateJob struct {
	ID          string
	Status      string
	DryRun      bool
	StartedAt   time.Time
	FinishedAt  time.Time
	Report      *migrate.Report
	Error       string
	RequestedBy string
}

type databaseMigrateJobView struct {
	JobID           string          `json:"job_id"`
	Status          string          `json:"status"`
	DryRun          bool            `json:"dry_run"`
	StartedAt       time.Time       `json:"started_at"`
	FinishedAt      *time.Time      `json:"finished_at,omitempty"`
	Report          *migrate.Report `json:"report,omitempty"`
	Error           string          `json:"error,omitempty"`
	RestartRequired bool            `json:"restart_required"`
	Steps           []string        `json:"steps,omitempty"`
}

func (s *Server) migrateJobView(job *databaseMigrateJob) databaseMigrateJobView {
	view := databaseMigrateJobView{
		JobID:     job.ID,
		Status:    job.Status,
		DryRun:    job.DryRun,
		StartedAt: job.StartedAt,
		Report:    job.Report,
		Error:     job.Error,
	}
	if !job.FinishedAt.IsZero() {
		finished := job.FinishedAt
		view.FinishedAt = &finished
	}
	if job.Status == "completed" && !job.DryRun {
		view.RestartRequired = true
		view.Steps = []string{
			"Stop the BetterDesk server.",
			"Set DB_URL to the PostgreSQL DSN used for this migration.",
			"Start the same binary; it applies any remaining PostgreSQL migrations on boot.",
			"The original SQLite file is untouched and remains the rollback path if you clear DB_URL.",
		}
	}
	return view
}

func (s *Server) currentMigrateJob() *databaseMigrateJob {
	s.dbMigrateMu.Lock()
	defer s.dbMigrateMu.Unlock()
	if s.dbMigrateJob == nil {
		return nil
	}
	copied := *s.dbMigrateJob
	return &copied
}

// handleDatabaseMigratePostgres starts an asynchronous SQLite -> PostgreSQL
// copy of the live database. POST /api/system/database/migrate-postgres.
//
// The copy reads a VACUUM INTO snapshot so the running server keeps serving
// from SQLite while the job runs. The switch itself is a restart with DB_URL
// pointing at PostgreSQL; nothing is changed automatically.
func (s *Server) handleDatabaseMigratePostgres(w http.ResponseWriter, r *http.Request) {
	if s.db == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"code": "database_unavailable"})
		return
	}
	sqlite, ok := s.db.(*db.SQLiteDB)
	if !ok {
		writeJSON(w, http.StatusConflict, map[string]string{
			"code":    "already_postgresql",
			"message": "The server is already using PostgreSQL.",
		})
		return
	}

	var body struct {
		TargetDSN string `json:"target_dsn"`
		DryRun    bool   `json:"dry_run"`
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, 1<<16))
	if err != nil || json.Unmarshal(raw, &body) != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON body"})
		return
	}
	target := strings.TrimSpace(body.TargetDSN)
	if !migrate.IsPostgresDSN(target) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "target_dsn must be a postgres:// or postgresql:// DSN"})
		return
	}
	if s.cfg != nil && strings.TrimSpace(s.cfg.DBPath) == target {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "target_dsn must differ from the current database"})
		return
	}

	s.dbMigrateMu.Lock()
	if s.dbMigrateJob != nil && s.dbMigrateJob.Status == "running" {
		running := s.dbMigrateJob.ID
		s.dbMigrateMu.Unlock()
		writeJSON(w, http.StatusConflict, map[string]string{
			"code":    "migration_in_progress",
			"message": "Another migration job is still running.",
			"job_id":  running,
		})
		return
	}
	jobID, err := randomToken(12)
	if err != nil {
		s.dbMigrateMu.Unlock()
		writeInternalError(w, err, "CreateMigrateJobID")
		return
	}
	job := &databaseMigrateJob{
		ID:          jobID,
		Status:      "running",
		DryRun:      body.DryRun,
		StartedAt:   time.Now().UTC(),
		RequestedBy: getUsernameFromCtx(r),
	}
	s.dbMigrateJob = job
	s.dbMigrateMu.Unlock()

	actor := s.remoteIP(r)
	if s.auditLog != nil {
		s.auditLog.Log(audit.ActionConfigChanged, actor, "database.migrate_postgres", map[string]string{
			"job_id":   jobID,
			"dry_run":  boolString(body.DryRun),
			"operator": job.RequestedBy,
		})
	}

	workRoot := filepath.Join(s.controlPlaneDataDir(), "migrate")
	if err := os.MkdirAll(workRoot, 0o700); err != nil {
		s.finishMigrateJob(jobID, nil, err)
		writeInternalError(w, err, "CreateMigrateWorkDirectory")
		return
	}
	workDir, err := os.MkdirTemp(workRoot, "job-")
	if err != nil {
		s.finishMigrateJob(jobID, nil, err)
		writeInternalError(w, err, "CreateMigrateWorkDirectory")
		return
	}

	go s.runDatabaseMigrateJob(jobID, sqlite, workDir, target, body.DryRun)

	writeJSON(w, http.StatusAccepted, map[string]any{
		"job_id":     jobID,
		"status":     "running",
		"dry_run":    body.DryRun,
		"status_url": "/api/system/database/migrate-postgres/" + jobID,
	})
}

func (s *Server) runDatabaseMigrateJob(jobID string, sqlite *db.SQLiteDB, workDir, target string, dryRun bool) {
	defer os.RemoveAll(workDir)
	snapshotPath := filepath.Join(workDir, "source.sqlite")
	if err := sqlite.SnapshotTo(context.Background(), snapshotPath); err != nil {
		s.finishMigrateJob(jobID, nil, err)
		return
	}
	report, err := migrate.Run(context.Background(), migrate.Options{
		SourcePath: snapshotPath,
		TargetDSN:  target,
		DryRun:     dryRun,
		SkipBackup: true,
		Log:        log.Printf,
	})
	if err != nil {
		// Driver errors can echo the connection string; never let the password
		// reach the job status that the browser polls.
		err = errors.New(strings.ReplaceAll(err.Error(), target, migrate.RedactedDSN(target)))
	} else if report != nil && report.Incomplete {
		err = incompleteMigrationError(report)
	}
	s.finishMigrateJob(jobID, report, err)
}

// incompleteMigrationError turns a partial copy into a failed job instead of
// a green "completed" status, so dropped rows cannot go unnoticed.
func incompleteMigrationError(report *migrate.Report) error {
	failedTables := 0
	missingTables := 0
	for _, tr := range report.Tables {
		if tr.Error != "" || tr.Failed > 0 {
			failedTables++
		}
		if tr.MissingInTarget {
			missingTables++
		}
	}
	parts := make([]string, 0, 2)
	if report.TotalFailed > 0 || failedTables > 0 {
		parts = append(parts, fmt.Sprintf("%d row(s) failed in %d table(s)", report.TotalFailed, failedTables))
	}
	if missingTables > 0 {
		parts = append(parts, fmt.Sprintf("%d source table(s) missing in target", missingTables))
	}
	return fmt.Errorf("migration incomplete: %s; the target database is not a full copy", strings.Join(parts, ", "))
}

func (s *Server) finishMigrateJob(jobID string, report *migrate.Report, runErr error) {
	s.dbMigrateMu.Lock()
	defer s.dbMigrateMu.Unlock()
	if s.dbMigrateJob == nil || s.dbMigrateJob.ID != jobID {
		return
	}
	s.dbMigrateJob.FinishedAt = time.Now().UTC()
	s.dbMigrateJob.Report = report
	if runErr != nil {
		s.dbMigrateJob.Status = "failed"
		s.dbMigrateJob.Error = runErr.Error()
		log.Printf("[migrate] job %s failed: %v", jobID, runErr)
		return
	}
	s.dbMigrateJob.Status = "completed"
	if report != nil {
		log.Printf("[migrate] job %s completed: %d rows copied, %d skipped", jobID, report.TotalCopied, report.TotalSkipped)
	}
}

// handleDatabaseMigratePostgresStatus reports an async migration job.
// GET /api/system/database/migrate-postgres/{job_id}
func (s *Server) handleDatabaseMigratePostgresStatus(w http.ResponseWriter, r *http.Request) {
	job := s.currentMigrateJob()
	if job == nil || job.ID != r.PathValue("job_id") {
		writeJSON(w, http.StatusNotFound, map[string]string{"code": "migration_job_not_found"})
		return
	}
	writeJSON(w, http.StatusOK, s.migrateJobView(job))
}

func boolString(v bool) string {
	if v {
		return "true"
	}
	return "false"
}
