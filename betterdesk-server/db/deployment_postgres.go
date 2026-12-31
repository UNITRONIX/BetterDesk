package db

import (
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

// PostgreSQL implementation of DeploymentStore (see deployment.go).

func migratePostgresDeploymentCenter(pg *PostgresDB) error {
	statements := []string{
		`CREATE TABLE IF NOT EXISTS deployment_wizard_state (
			wizard_id TEXT PRIMARY KEY,
			version TEXT NOT NULL DEFAULT '',
			completed_by TEXT NOT NULL DEFAULT '',
			completed_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
		)`,
		`CREATE TABLE IF NOT EXISTS deployment_wizard_drafts (
			user_id BIGINT NOT NULL,
			wizard_id TEXT NOT NULL,
			payload TEXT NOT NULL DEFAULT '{}',
			updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
			PRIMARY KEY (user_id, wizard_id)
		)`,
		`CREATE TABLE IF NOT EXISTS panel_nav_prefs (
			user_id BIGINT NOT NULL,
			page TEXT NOT NULL,
			created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
			PRIMARY KEY (user_id, page)
		)`,
		`CREATE TABLE IF NOT EXISTS panel_notice_acks (
			notice_key TEXT NOT NULL,
			user_id BIGINT NOT NULL,
			acknowledged_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
			PRIMARY KEY (notice_key, user_id)
		)`,
	}
	for _, statement := range statements {
		if _, err := pg.pool.Exec(pg.ctx, statement); err != nil {
			return err
		}
	}
	return nil
}

func (pg *PostgresDB) GetDeploymentWizardCompletion(wizardID string) (*DeploymentWizardCompletion, error) {
	ctx, cancel := pg.opCtx()
	defer cancel()
	var completion DeploymentWizardCompletion
	err := pg.pool.QueryRow(ctx, `
		SELECT wizard_id, version, completed_by, completed_at
		FROM deployment_wizard_state WHERE wizard_id = $1`, wizardID).
		Scan(&completion.WizardID, &completion.Version, &completion.CompletedBy, &completion.CompletedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	completion.CompletedAt = completion.CompletedAt.UTC()
	return &completion, nil
}

func (pg *PostgresDB) ListDeploymentWizardCompletions() ([]*DeploymentWizardCompletion, error) {
	ctx, cancel := pg.opCtx()
	defer cancel()
	rows, err := pg.pool.Query(ctx, `
		SELECT wizard_id, version, completed_by, completed_at
		FROM deployment_wizard_state ORDER BY wizard_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*DeploymentWizardCompletion
	for rows.Next() {
		var completion DeploymentWizardCompletion
		if err := rows.Scan(&completion.WizardID, &completion.Version, &completion.CompletedBy, &completion.CompletedAt); err != nil {
			return nil, err
		}
		completion.CompletedAt = completion.CompletedAt.UTC()
		out = append(out, &completion)
	}
	return out, rows.Err()
}

func (pg *PostgresDB) CompleteDeploymentWizard(completion *DeploymentWizardCompletion) error {
	if completion == nil || completion.WizardID == "" {
		return errors.New("db: wizard id is required")
	}
	completedAt := completion.CompletedAt
	if completedAt.IsZero() {
		completedAt = time.Now().UTC()
	}
	ctx, cancel := pg.opCtx()
	defer cancel()
	_, err := pg.pool.Exec(ctx, `
		INSERT INTO deployment_wizard_state (wizard_id, version, completed_by, completed_at)
		VALUES ($1, $2, $3, $4)
		ON CONFLICT (wizard_id) DO UPDATE SET
			version = EXCLUDED.version,
			completed_by = EXCLUDED.completed_by,
			completed_at = EXCLUDED.completed_at`,
		completion.WizardID, completion.Version, completion.CompletedBy, completedAt.UTC())
	return err
}

func (pg *PostgresDB) GetDeploymentWizardDraft(userID int64, wizardID string) (*DeploymentWizardDraft, error) {
	ctx, cancel := pg.opCtx()
	defer cancel()
	var draft DeploymentWizardDraft
	err := pg.pool.QueryRow(ctx, `
		SELECT user_id, wizard_id, payload, updated_at
		FROM deployment_wizard_drafts WHERE user_id = $1 AND wizard_id = $2`, userID, wizardID).
		Scan(&draft.UserID, &draft.WizardID, &draft.Payload, &draft.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	draft.UpdatedAt = draft.UpdatedAt.UTC()
	return &draft, nil
}

func (pg *PostgresDB) ListDeploymentWizardDrafts(userID int64) ([]*DeploymentWizardDraft, error) {
	ctx, cancel := pg.opCtx()
	defer cancel()
	rows, err := pg.pool.Query(ctx, `
		SELECT user_id, wizard_id, payload, updated_at
		FROM deployment_wizard_drafts WHERE user_id = $1 ORDER BY wizard_id`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*DeploymentWizardDraft
	for rows.Next() {
		var draft DeploymentWizardDraft
		if err := rows.Scan(&draft.UserID, &draft.WizardID, &draft.Payload, &draft.UpdatedAt); err != nil {
			return nil, err
		}
		draft.UpdatedAt = draft.UpdatedAt.UTC()
		out = append(out, &draft)
	}
	return out, rows.Err()
}

func (pg *PostgresDB) SaveDeploymentWizardDraft(draft *DeploymentWizardDraft) error {
	if draft == nil || draft.WizardID == "" {
		return errors.New("db: wizard id is required")
	}
	updatedAt := draft.UpdatedAt
	if updatedAt.IsZero() {
		updatedAt = time.Now().UTC()
	}
	ctx, cancel := pg.opCtx()
	defer cancel()
	_, err := pg.pool.Exec(ctx, `
		INSERT INTO deployment_wizard_drafts (user_id, wizard_id, payload, updated_at)
		VALUES ($1, $2, $3, $4)
		ON CONFLICT (user_id, wizard_id) DO UPDATE SET
			payload = EXCLUDED.payload,
			updated_at = EXCLUDED.updated_at`,
		draft.UserID, draft.WizardID, draft.Payload, updatedAt.UTC())
	return err
}

func (pg *PostgresDB) DeleteDeploymentWizardDraft(userID int64, wizardID string) error {
	ctx, cancel := pg.opCtx()
	defer cancel()
	_, err := pg.pool.Exec(ctx, `DELETE FROM deployment_wizard_drafts WHERE user_id = $1 AND wizard_id = $2`, userID, wizardID)
	return err
}

func (pg *PostgresDB) ListPanelNavPrefs(userID int64) ([]string, error) {
	ctx, cancel := pg.opCtx()
	defer cancel()
	rows, err := pg.pool.Query(ctx, `SELECT page FROM panel_nav_prefs WHERE user_id = $1 ORDER BY page`, userID)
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

func (pg *PostgresDB) SetPanelNavPrefs(userID int64, pages []string) error {
	ctx, cancel := pg.opCtx()
	defer cancel()
	tx, err := pg.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `DELETE FROM panel_nav_prefs WHERE user_id = $1`, userID); err != nil {
		return err
	}
	now := time.Now().UTC()
	seen := make(map[string]bool, len(pages))
	for _, page := range pages {
		if page == "" || seen[page] {
			continue
		}
		seen[page] = true
		if _, err := tx.Exec(ctx, `INSERT INTO panel_nav_prefs (user_id, page, created_at) VALUES ($1, $2, $3)`, userID, page, now); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

func (pg *PostgresDB) ListPanelNoticeAcks(userID int64) ([]string, error) {
	ctx, cancel := pg.opCtx()
	defer cancel()
	rows, err := pg.pool.Query(ctx, `SELECT notice_key FROM panel_notice_acks WHERE user_id = $1 ORDER BY notice_key`, userID)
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

func (pg *PostgresDB) AcknowledgePanelNotice(noticeKey string, userID int64, acknowledgedAt time.Time) error {
	if noticeKey == "" {
		return errors.New("db: notice key is required")
	}
	if acknowledgedAt.IsZero() {
		acknowledgedAt = time.Now().UTC()
	}
	ctx, cancel := pg.opCtx()
	defer cancel()
	_, err := pg.pool.Exec(ctx, `
		INSERT INTO panel_notice_acks (notice_key, user_id, acknowledged_at)
		VALUES ($1, $2, $3) ON CONFLICT (notice_key, user_id) DO NOTHING`,
		noticeKey, userID, acknowledgedAt.UTC())
	return err
}
