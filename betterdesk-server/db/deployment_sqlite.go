package db

import (
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// SQLite implementation of DeploymentStore (see deployment.go).

func migrateSQLiteDeploymentCenter(database *sql.DB) error {
	statements := []string{
		`CREATE TABLE IF NOT EXISTS deployment_wizard_state (
			wizard_id TEXT PRIMARY KEY,
			version TEXT NOT NULL DEFAULT '',
			completed_by TEXT NOT NULL DEFAULT '',
			completed_at TEXT NOT NULL DEFAULT ''
		)`,
		`CREATE TABLE IF NOT EXISTS deployment_wizard_drafts (
			user_id INTEGER NOT NULL,
			wizard_id TEXT NOT NULL,
			payload TEXT NOT NULL DEFAULT '{}',
			updated_at TEXT NOT NULL DEFAULT '',
			PRIMARY KEY (user_id, wizard_id)
		)`,
		`CREATE TABLE IF NOT EXISTS panel_nav_prefs (
			user_id INTEGER NOT NULL,
			page TEXT NOT NULL,
			created_at TEXT NOT NULL DEFAULT '',
			PRIMARY KEY (user_id, page)
		)`,
		`CREATE TABLE IF NOT EXISTS panel_notice_acks (
			notice_key TEXT NOT NULL,
			user_id INTEGER NOT NULL,
			acknowledged_at TEXT NOT NULL DEFAULT '',
			PRIMARY KEY (notice_key, user_id)
		)`,
	}
	for _, statement := range statements {
		if _, err := database.Exec(statement); err != nil {
			return fmt.Errorf("db: SQLite deployment center migration failed: %w\nStatement: %s", err, statement)
		}
	}
	return nil
}

func (s *SQLiteDB) GetDeploymentWizardCompletion(wizardID string) (*DeploymentWizardCompletion, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var (
		completion  DeploymentWizardCompletion
		completedAt string
	)
	err := s.db.QueryRow(`
		SELECT wizard_id, version, completed_by, completed_at
		FROM deployment_wizard_state WHERE wizard_id = ?`, wizardID).
		Scan(&completion.WizardID, &completion.Version, &completion.CompletedBy, &completedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	completion.CompletedAt = parsePanelSessionTime(completedAt)
	return &completion, nil
}

func (s *SQLiteDB) ListDeploymentWizardCompletions() ([]*DeploymentWizardCompletion, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rows, err := s.db.Query(`
		SELECT wizard_id, version, completed_by, completed_at
		FROM deployment_wizard_state ORDER BY wizard_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*DeploymentWizardCompletion
	for rows.Next() {
		var (
			completion  DeploymentWizardCompletion
			completedAt string
		)
		if err := rows.Scan(&completion.WizardID, &completion.Version, &completion.CompletedBy, &completedAt); err != nil {
			return nil, err
		}
		completion.CompletedAt = parsePanelSessionTime(completedAt)
		out = append(out, &completion)
	}
	return out, rows.Err()
}

func (s *SQLiteDB) CompleteDeploymentWizard(completion *DeploymentWizardCompletion) error {
	if completion == nil || completion.WizardID == "" {
		return errors.New("db: wizard id is required")
	}
	completedAt := completion.CompletedAt
	if completedAt.IsZero() {
		completedAt = time.Now().UTC()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`
		INSERT INTO deployment_wizard_state (wizard_id, version, completed_by, completed_at)
		VALUES (?, ?, ?, ?)
		ON CONFLICT(wizard_id) DO UPDATE SET
			version = excluded.version,
			completed_by = excluded.completed_by,
			completed_at = excluded.completed_at`,
		completion.WizardID, completion.Version, completion.CompletedBy, formatPanelSessionTime(completedAt))
	return err
}

func (s *SQLiteDB) GetDeploymentWizardDraft(userID int64, wizardID string) (*DeploymentWizardDraft, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var (
		draft     DeploymentWizardDraft
		updatedAt string
	)
	err := s.db.QueryRow(`
		SELECT user_id, wizard_id, payload, updated_at
		FROM deployment_wizard_drafts WHERE user_id = ? AND wizard_id = ?`, userID, wizardID).
		Scan(&draft.UserID, &draft.WizardID, &draft.Payload, &updatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	draft.UpdatedAt = parsePanelSessionTime(updatedAt)
	return &draft, nil
}

func (s *SQLiteDB) ListDeploymentWizardDrafts(userID int64) ([]*DeploymentWizardDraft, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rows, err := s.db.Query(`
		SELECT user_id, wizard_id, payload, updated_at
		FROM deployment_wizard_drafts WHERE user_id = ? ORDER BY wizard_id`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*DeploymentWizardDraft
	for rows.Next() {
		var (
			draft     DeploymentWizardDraft
			updatedAt string
		)
		if err := rows.Scan(&draft.UserID, &draft.WizardID, &draft.Payload, &updatedAt); err != nil {
			return nil, err
		}
		draft.UpdatedAt = parsePanelSessionTime(updatedAt)
		out = append(out, &draft)
	}
	return out, rows.Err()
}

func (s *SQLiteDB) SaveDeploymentWizardDraft(draft *DeploymentWizardDraft) error {
	if draft == nil || draft.WizardID == "" {
		return errors.New("db: wizard id is required")
	}
	updatedAt := draft.UpdatedAt
	if updatedAt.IsZero() {
		updatedAt = time.Now().UTC()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`
		INSERT INTO deployment_wizard_drafts (user_id, wizard_id, payload, updated_at)
		VALUES (?, ?, ?, ?)
		ON CONFLICT(user_id, wizard_id) DO UPDATE SET
			payload = excluded.payload,
			updated_at = excluded.updated_at`,
		draft.UserID, draft.WizardID, draft.Payload, formatPanelSessionTime(updatedAt))
	return err
}

func (s *SQLiteDB) DeleteDeploymentWizardDraft(userID int64, wizardID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`DELETE FROM deployment_wizard_drafts WHERE user_id = ? AND wizard_id = ?`, userID, wizardID)
	return err
}

func (s *SQLiteDB) ListPanelNavPrefs(userID int64) ([]string, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rows, err := s.db.Query(`SELECT page FROM panel_nav_prefs WHERE user_id = ? ORDER BY page`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var pages []string
	for rows.Next() {
		var page string
		if err := rows.Scan(&page); err != nil {
			return nil, err
		}
		pages = append(pages, page)
	}
	return pages, rows.Err()
}

func (s *SQLiteDB) SetPanelNavPrefs(userID int64, pages []string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM panel_nav_prefs WHERE user_id = ?`, userID); err != nil {
		return err
	}
	now := formatPanelSessionTime(time.Now().UTC())
	seen := make(map[string]bool, len(pages))
	for _, page := range pages {
		if page == "" || seen[page] {
			continue
		}
		seen[page] = true
		if _, err := tx.Exec(`INSERT INTO panel_nav_prefs (user_id, page, created_at) VALUES (?, ?, ?)`, userID, page, now); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *SQLiteDB) ListPanelNoticeAcks(userID int64) ([]string, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rows, err := s.db.Query(`SELECT notice_key FROM panel_notice_acks WHERE user_id = ? ORDER BY notice_key`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var keys []string
	for rows.Next() {
		var key string
		if err := rows.Scan(&key); err != nil {
			return nil, err
		}
		keys = append(keys, key)
	}
	return keys, rows.Err()
}

func (s *SQLiteDB) AcknowledgePanelNotice(noticeKey string, userID int64, acknowledgedAt time.Time) error {
	if noticeKey == "" {
		return errors.New("db: notice key is required")
	}
	if acknowledgedAt.IsZero() {
		acknowledgedAt = time.Now().UTC()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`
		INSERT INTO panel_notice_acks (notice_key, user_id, acknowledged_at)
		VALUES (?, ?, ?) ON CONFLICT(notice_key, user_id) DO NOTHING`,
		noticeKey, userID, formatPanelSessionTime(acknowledgedAt))
	return err
}
