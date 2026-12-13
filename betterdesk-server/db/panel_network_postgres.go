package db

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
)

func migratePostgresPanelObserve(pg *PostgresDB) error {
	statements := []string{
		`CREATE TABLE IF NOT EXISTS network_targets (
			id SERIAL PRIMARY KEY,
			name TEXT NOT NULL,
			host TEXT DEFAULT '',
			port INTEGER DEFAULT NULL,
			url TEXT DEFAULT NULL,
			check_type TEXT NOT NULL DEFAULT 'ping',
			timeout_ms INTEGER DEFAULT 5000,
			interval_ms INTEGER DEFAULT 60000,
			enabled BOOLEAN DEFAULT TRUE,
			last_status TEXT DEFAULT NULL,
			last_check_at TIMESTAMPTZ DEFAULT NULL,
			last_rtt_ms REAL DEFAULT NULL,
			created_at TIMESTAMPTZ DEFAULT NOW(),
			updated_at TIMESTAMPTZ DEFAULT NOW()
		)`,
		`CREATE TABLE IF NOT EXISTS network_checks (
			id SERIAL PRIMARY KEY,
			target_id INTEGER NOT NULL REFERENCES network_targets(id) ON DELETE CASCADE,
			status TEXT NOT NULL DEFAULT 'unknown',
			rtt_ms REAL DEFAULT NULL,
			status_code INTEGER DEFAULT NULL,
			error_msg TEXT DEFAULT NULL,
			checked_at TIMESTAMPTZ DEFAULT NOW()
		)`,
		`CREATE INDEX IF NOT EXISTS idx_network_checks_target ON network_checks (target_id)`,
		`CREATE INDEX IF NOT EXISTS idx_network_checks_time ON network_checks (checked_at)`,
		`CREATE TABLE IF NOT EXISTS dlp_policies (
			id SERIAL PRIMARY KEY,
			name TEXT NOT NULL,
			description TEXT DEFAULT '',
			policy_type TEXT DEFAULT '',
			action TEXT DEFAULT 'log',
			scope TEXT DEFAULT '',
			enabled BOOLEAN DEFAULT TRUE,
			rules JSONB DEFAULT '[]',
			created_at TIMESTAMPTZ DEFAULT NOW(),
			updated_at TIMESTAMPTZ DEFAULT NOW()
		)`,
		`ALTER TABLE dlp_policies ADD COLUMN IF NOT EXISTS policy_type TEXT DEFAULT ''`,
		`ALTER TABLE dlp_policies ADD COLUMN IF NOT EXISTS action TEXT DEFAULT 'log'`,
		`ALTER TABLE dlp_policies ADD COLUMN IF NOT EXISTS scope TEXT DEFAULT ''`,
		`CREATE TABLE IF NOT EXISTS dlp_events (
			id SERIAL PRIMARY KEY,
			device_id TEXT NOT NULL,
			event_source TEXT NOT NULL DEFAULT 'unknown',
			event_type TEXT NOT NULL DEFAULT 'info',
			policy_id INTEGER DEFAULT NULL REFERENCES dlp_policies(id) ON DELETE SET NULL,
			policy_name TEXT DEFAULT '',
			action TEXT DEFAULT 'log',
			details JSONB DEFAULT '{}',
			created_at TIMESTAMPTZ DEFAULT NOW()
		)`,
		`CREATE INDEX IF NOT EXISTS idx_dlp_events_device ON dlp_events (device_id)`,
		`CREATE INDEX IF NOT EXISTS idx_dlp_events_time ON dlp_events (created_at)`,
		`CREATE INDEX IF NOT EXISTS idx_dlp_events_source ON dlp_events (event_source)`,
	}
	for _, statement := range statements {
		if _, err := pg.pool.Exec(pg.ctx, statement); err != nil {
			return fmt.Errorf("db: PostgreSQL panel observe migration failed: %w\nStatement: %s", err, statement)
		}
	}
	return nil
}

const postgresNetworkTargetColumns = `id, name, host, port, url, check_type, timeout_ms, interval_ms, enabled,
	last_status, last_check_at::text, last_rtt_ms, created_at::text, updated_at::text`

func scanPostgresNetworkTarget(scanner panelTicketScanner) (*PanelNetworkTarget, error) {
	var item PanelNetworkTarget
	var port sql.NullInt64
	var url, lastStatus, lastCheck sql.NullString
	var lastRtt sql.NullFloat64
	err := scanner.Scan(
		&item.ID, &item.Name, &item.Host, &port, &url, &item.CheckType, &item.TimeoutMs, &item.IntervalMs,
		&item.Enabled, &lastStatus, &lastCheck, &lastRtt, &item.CreatedAt, &item.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	if port.Valid {
		value := int(port.Int64)
		item.Port = &value
	}
	item.URL = nullableTicketString(url)
	item.LastStatus = nullableTicketString(lastStatus)
	item.LastCheckAt = nullableTicketString(lastCheck)
	if lastRtt.Valid {
		value := lastRtt.Float64
		item.LastRttMs = &value
	}
	return &item, nil
}

func (pg *PostgresDB) ListPanelNetworkTargets(filter PanelNetworkTargetFilter) ([]*PanelNetworkTarget, error) {
	ctx, cancel := pg.opCtx()
	defer cancel()
	clauses := []string{"1=1"}
	args := make([]any, 0, 2)
	if filter.Enabled != nil {
		args = append(args, *filter.Enabled)
		clauses = append(clauses, fmt.Sprintf("enabled = $%d", len(args)))
	}
	if filter.CheckType != "" {
		args = append(args, filter.CheckType)
		clauses = append(clauses, fmt.Sprintf("check_type = $%d", len(args)))
	}
	rows, err := pg.pool.Query(ctx, `SELECT `+postgresNetworkTargetColumns+` FROM network_targets WHERE `+
		strings.Join(clauses, " AND ")+` ORDER BY name`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]*PanelNetworkTarget, 0)
	for rows.Next() {
		item, err := scanPostgresNetworkTarget(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

func (pg *PostgresDB) GetPanelNetworkTarget(id int64) (*PanelNetworkTarget, error) {
	ctx, cancel := pg.opCtx()
	defer cancel()
	item, err := scanPostgresNetworkTarget(pg.pool.QueryRow(ctx,
		`SELECT `+postgresNetworkTargetColumns+` FROM network_targets WHERE id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return item, err
}

func (pg *PostgresDB) CreatePanelNetworkTarget(item *PanelNetworkTarget) error {
	ctx, cancel := pg.opCtx()
	defer cancel()
	return pg.pool.QueryRow(ctx, `
		INSERT INTO network_targets (name, host, port, url, check_type, timeout_ms, interval_ms, enabled)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8) RETURNING id`,
		item.Name, item.Host, item.Port, item.URL, item.CheckType, item.TimeoutMs, item.IntervalMs, item.Enabled,
	).Scan(&item.ID)
}

func (pg *PostgresDB) UpdatePanelNetworkTarget(item *PanelNetworkTarget) error {
	ctx, cancel := pg.opCtx()
	defer cancel()
	tag, err := pg.pool.Exec(ctx, `
		UPDATE network_targets
		SET name = $1, host = $2, port = $3, url = $4, check_type = $5, timeout_ms = $6, interval_ms = $7,
			enabled = $8, last_status = $9, last_check_at = $10, last_rtt_ms = $11, updated_at = NOW()
		WHERE id = $12`,
		item.Name, item.Host, item.Port, item.URL, item.CheckType, item.TimeoutMs, item.IntervalMs,
		item.Enabled, item.LastStatus, item.LastCheckAt, item.LastRttMs, item.ID,
	)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return pgx.ErrNoRows
	}
	return nil
}

func (pg *PostgresDB) DeletePanelNetworkTarget(id int64) (bool, error) {
	ctx, cancel := pg.opCtx()
	defer cancel()
	tag, err := pg.pool.Exec(ctx, `DELETE FROM network_targets WHERE id = $1`, id)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() > 0, nil
}

func (pg *PostgresDB) ListPanelNetworkChecks(targetID int64, from, to string, limit int) ([]*PanelNetworkCheck, error) {
	ctx, cancel := pg.opCtx()
	defer cancel()
	clauses := []string{"target_id = $1"}
	args := []any{targetID}
	if from != "" {
		args = append(args, from)
		clauses = append(clauses, fmt.Sprintf("checked_at >= $%d::timestamptz", len(args)))
	}
	if to != "" {
		args = append(args, to)
		clauses = append(clauses, fmt.Sprintf("checked_at <= $%d::timestamptz", len(args)))
	}
	query := `SELECT id, target_id, status, rtt_ms, status_code, error_msg, checked_at::text
		FROM network_checks WHERE ` + strings.Join(clauses, " AND ") + ` ORDER BY checked_at DESC`
	if limit > 0 {
		args = append(args, limit)
		query += fmt.Sprintf(` LIMIT $%d`, len(args))
	}
	rows, err := pg.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]*PanelNetworkCheck, 0)
	for rows.Next() {
		var item PanelNetworkCheck
		var rtt sql.NullFloat64
		var code sql.NullInt64
		var errMsg sql.NullString
		if err := rows.Scan(&item.ID, &item.TargetID, &item.Status, &rtt, &code, &errMsg, &item.CheckedAt); err != nil {
			return nil, err
		}
		if rtt.Valid {
			value := rtt.Float64
			item.RttMs = &value
		}
		if code.Valid {
			value := int(code.Int64)
			item.StatusCode = &value
		}
		item.ErrorMsg = nullableTicketString(errMsg)
		out = append(out, &item)
	}
	return out, rows.Err()
}

func (pg *PostgresDB) RecordPanelNetworkCheck(targetID int64, check *PanelNetworkCheck, checkedAt string) error {
	ctx, cancel := pg.opCtx()
	defer cancel()
	tx, err := pg.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	err = tx.QueryRow(ctx, `
		INSERT INTO network_checks (target_id, status, rtt_ms, status_code, error_msg, checked_at)
		VALUES ($1, $2, $3, $4, $5, $6::timestamptz) RETURNING id`,
		targetID, check.Status, check.RttMs, check.StatusCode, check.ErrorMsg, checkedAt,
	).Scan(&check.ID)
	if err != nil {
		return err
	}
	tag, err := tx.Exec(ctx, `
		UPDATE network_targets
		SET last_status = $1, last_check_at = $2::timestamptz, last_rtt_ms = $3, updated_at = NOW()
		WHERE id = $4`, check.Status, checkedAt, check.RttMs, targetID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return pgx.ErrNoRows
	}
	check.TargetID = targetID
	check.CheckedAt = checkedAt
	return tx.Commit(ctx)
}

const postgresDlpPolicyColumns = `id, name, description, COALESCE(policy_type, ''), COALESCE(action, 'log'),
	COALESCE(scope, ''), enabled, rules::text, created_at::text, updated_at::text`

func scanPostgresDlpPolicy(scanner panelTicketScanner) (*PanelDlpPolicy, error) {
	var item PanelDlpPolicy
	err := scanner.Scan(
		&item.ID, &item.Name, &item.Description, &item.PolicyType, &item.Action, &item.Scope,
		&item.Enabled, &item.Rules, &item.CreatedAt, &item.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	if item.Rules == "" {
		item.Rules = "[]"
	}
	return &item, nil
}

func (pg *PostgresDB) ListPanelDlpPolicies() ([]*PanelDlpPolicy, error) {
	ctx, cancel := pg.opCtx()
	defer cancel()
	rows, err := pg.pool.Query(ctx, `SELECT `+postgresDlpPolicyColumns+` FROM dlp_policies ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]*PanelDlpPolicy, 0)
	for rows.Next() {
		item, err := scanPostgresDlpPolicy(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

func (pg *PostgresDB) GetPanelDlpPolicy(id int64) (*PanelDlpPolicy, error) {
	ctx, cancel := pg.opCtx()
	defer cancel()
	item, err := scanPostgresDlpPolicy(pg.pool.QueryRow(ctx,
		`SELECT `+postgresDlpPolicyColumns+` FROM dlp_policies WHERE id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return item, err
}

func (pg *PostgresDB) CreatePanelDlpPolicy(item *PanelDlpPolicy) error {
	ctx, cancel := pg.opCtx()
	defer cancel()
	if item.Rules == "" {
		item.Rules = "[]"
	}
	return pg.pool.QueryRow(ctx, `
		INSERT INTO dlp_policies (name, description, policy_type, action, scope, enabled, rules)
		VALUES ($1, $2, $3, $4, $5, $6, $7::jsonb) RETURNING id`,
		item.Name, item.Description, item.PolicyType, item.Action, item.Scope, item.Enabled, item.Rules,
	).Scan(&item.ID)
}

func (pg *PostgresDB) UpdatePanelDlpPolicy(item *PanelDlpPolicy) error {
	ctx, cancel := pg.opCtx()
	defer cancel()
	tag, err := pg.pool.Exec(ctx, `
		UPDATE dlp_policies
		SET name = $1, description = $2, policy_type = $3, action = $4, scope = $5, enabled = $6,
			rules = $7::jsonb, updated_at = NOW()
		WHERE id = $8`,
		item.Name, item.Description, item.PolicyType, item.Action, item.Scope, item.Enabled, item.Rules, item.ID,
	)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return pgx.ErrNoRows
	}
	return nil
}

func (pg *PostgresDB) DeletePanelDlpPolicy(id int64) (bool, error) {
	ctx, cancel := pg.opCtx()
	defer cancel()
	tag, err := pg.pool.Exec(ctx, `DELETE FROM dlp_policies WHERE id = $1`, id)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() > 0, nil
}

func (pg *PostgresDB) InsertPanelDlpEvent(item *PanelDlpEvent) error {
	ctx, cancel := pg.opCtx()
	defer cancel()
	if item.Details == "" {
		item.Details = "{}"
	}
	return pg.pool.QueryRow(ctx, `
		INSERT INTO dlp_events (device_id, event_source, event_type, policy_id, policy_name, action, details)
		VALUES ($1, $2, $3, $4, $5, $6, $7::jsonb) RETURNING id`,
		item.DeviceID, item.EventSource, item.EventType, item.PolicyID, item.PolicyName, item.Action, item.Details,
	).Scan(&item.ID)
}

func (pg *PostgresDB) ListPanelDlpEvents(filter PanelDlpEventFilter) ([]*PanelDlpEvent, error) {
	ctx, cancel := pg.opCtx()
	defer cancel()
	clauses := []string{"1=1"}
	args := make([]any, 0, 6)
	add := func(column, value string) {
		if value == "" {
			return
		}
		args = append(args, value)
		clauses = append(clauses, fmt.Sprintf("%s = $%d", column, len(args)))
	}
	add("device_id", filter.DeviceID)
	add("event_source", filter.EventSource)
	add("event_type", filter.EventType)
	if filter.From != "" {
		args = append(args, filter.From)
		clauses = append(clauses, fmt.Sprintf("created_at >= $%d::timestamptz", len(args)))
	}
	if filter.To != "" {
		args = append(args, filter.To)
		clauses = append(clauses, fmt.Sprintf("created_at <= $%d::timestamptz", len(args)))
	}
	query := `SELECT id, device_id, event_source, event_type, policy_id, policy_name, action, details::text, created_at::text
		FROM dlp_events WHERE ` + strings.Join(clauses, " AND ") + ` ORDER BY created_at DESC`
	if filter.Limit > 0 {
		args = append(args, filter.Limit)
		query += fmt.Sprintf(` LIMIT $%d`, len(args))
	}
	rows, err := pg.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]*PanelDlpEvent, 0)
	for rows.Next() {
		var item PanelDlpEvent
		var policyID sql.NullInt64
		if err := rows.Scan(
			&item.ID, &item.DeviceID, &item.EventSource, &item.EventType, &policyID,
			&item.PolicyName, &item.Action, &item.Details, &item.CreatedAt,
		); err != nil {
			return nil, err
		}
		if policyID.Valid {
			value := policyID.Int64
			item.PolicyID = &value
		}
		out = append(out, &item)
	}
	return out, rows.Err()
}

func (pg *PostgresDB) PanelDlpEventStats() (*PanelDlpStats, error) {
	ctx, cancel := pg.opCtx()
	defer cancel()
	var stats PanelDlpStats
	err := pg.pool.QueryRow(ctx, `
		SELECT
			COUNT(*),
			COALESCE(SUM(CASE WHEN action = 'block' THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN action = 'log' THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN event_source = 'usb' THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN event_source = 'file' THEN 1 ELSE 0 END), 0)
		FROM dlp_events`).Scan(&stats.Total, &stats.Blocked, &stats.Logged, &stats.USBEvents, &stats.FileEvents)
	if err != nil {
		return nil, err
	}
	return &stats, nil
}
