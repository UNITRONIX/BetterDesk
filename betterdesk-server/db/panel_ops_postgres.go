package db

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
)

func migratePostgresPanelOps(pg *PostgresDB) error {
	statements := []string{
		`CREATE TABLE IF NOT EXISTS activity_sessions (
			id SERIAL PRIMARY KEY,
			device_id TEXT NOT NULL,
			app_name TEXT NOT NULL DEFAULT '',
			window_title TEXT NOT NULL DEFAULT '',
			category TEXT DEFAULT 'other',
			started_at TIMESTAMPTZ NOT NULL,
			ended_at TIMESTAMPTZ NOT NULL,
			duration_secs INTEGER DEFAULT 0,
			created_at TIMESTAMPTZ DEFAULT NOW()
		)`,
		`CREATE TABLE IF NOT EXISTS activity_summaries (
			id SERIAL PRIMARY KEY,
			device_id TEXT NOT NULL,
			idle_seconds INTEGER DEFAULT 0,
			session_count INTEGER DEFAULT 0,
			total_active_secs INTEGER DEFAULT 0,
			reported_at TIMESTAMPTZ NOT NULL,
			received_at TIMESTAMPTZ DEFAULT NOW(),
			UNIQUE(device_id, reported_at)
		)`,
		`CREATE TABLE IF NOT EXISTS alert_rules (
			id SERIAL PRIMARY KEY,
			name TEXT NOT NULL,
			description TEXT DEFAULT '',
			enabled BOOLEAN DEFAULT TRUE,
			condition_type TEXT NOT NULL DEFAULT '',
			condition_op TEXT NOT NULL DEFAULT 'gt',
			condition_value REAL NOT NULL DEFAULT 0,
			severity TEXT DEFAULT 'warning',
			scope_device_id TEXT DEFAULT NULL,
			cooldown_secs INTEGER DEFAULT 300,
			notify_emails TEXT DEFAULT '',
			created_by TEXT DEFAULT NULL,
			created_at TIMESTAMPTZ DEFAULT NOW(),
			updated_at TIMESTAMPTZ DEFAULT NOW()
		)`,
		`CREATE TABLE IF NOT EXISTS alert_history (
			id SERIAL PRIMARY KEY,
			rule_id INTEGER NOT NULL REFERENCES alert_rules(id) ON DELETE CASCADE,
			device_id TEXT DEFAULT NULL,
			severity TEXT DEFAULT 'warning',
			message TEXT NOT NULL DEFAULT '',
			triggered_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
			acknowledged BOOLEAN DEFAULT FALSE,
			acknowledged_by TEXT DEFAULT NULL,
			acknowledged_at TIMESTAMPTZ DEFAULT NULL,
			created_at TIMESTAMPTZ DEFAULT NOW()
		)`,
		`CREATE TABLE IF NOT EXISTS remote_commands (
			id SERIAL PRIMARY KEY,
			device_id TEXT NOT NULL,
			command_type TEXT NOT NULL DEFAULT 'shell',
			payload TEXT NOT NULL DEFAULT '',
			status TEXT DEFAULT 'pending',
			result TEXT DEFAULT NULL,
			created_by TEXT NOT NULL,
			created_at TIMESTAMPTZ DEFAULT NOW(),
			executed_at TIMESTAMPTZ DEFAULT NULL,
			completed_at TIMESTAMPTZ DEFAULT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS saved_reports (
			id SERIAL PRIMARY KEY,
			title TEXT NOT NULL,
			report_type TEXT NOT NULL,
			filters JSONB DEFAULT '{}',
			payload JSONB DEFAULT '{}',
			created_by TEXT NOT NULL DEFAULT 'admin',
			created_at TIMESTAMPTZ DEFAULT NOW()
		)`,
		`CREATE INDEX IF NOT EXISTS idx_activity_device ON activity_sessions(device_id)`,
		`CREATE INDEX IF NOT EXISTS idx_activity_time ON activity_sessions(started_at)`,
		`CREATE INDEX IF NOT EXISTS idx_alert_history_rule ON alert_history(rule_id)`,
		`CREATE INDEX IF NOT EXISTS idx_alert_history_device ON alert_history(device_id)`,
		`CREATE INDEX IF NOT EXISTS idx_remote_commands_device ON remote_commands(device_id, status)`,
		`CREATE INDEX IF NOT EXISTS idx_saved_reports_type ON saved_reports(report_type)`,
	}
	for _, statement := range statements {
		if _, err := pg.pool.Exec(pg.ctx, statement); err != nil {
			return fmt.Errorf("db: PostgreSQL panel operations migration failed: %w\nStatement: %s", err, statement)
		}
	}
	return nil
}

func (pg *PostgresDB) ListPanelActivitySummaries(from, to string) ([]*PanelActivitySummary, error) {
	ctx, cancel := pg.opCtx()
	defer cancel()
	clauses := []string{"TRUE"}
	args := make([]any, 0, 2)
	if from != "" {
		args = append(args, from)
		clauses = append(clauses, fmt.Sprintf("s.reported_at >= $%d", len(args)))
	}
	if to != "" {
		args = append(args, to)
		clauses = append(clauses, fmt.Sprintf("s.reported_at <= $%d", len(args)))
	}
	rows, err := pg.pool.Query(ctx, `
		SELECT s.id, s.device_id, s.idle_seconds, s.session_count, s.total_active_secs,
			(SELECT COUNT(*) FROM activity_sessions a
			 WHERE a.device_id = s.device_id AND a.started_at >= s.reported_at),
			s.reported_at::text, s.received_at::text
		FROM activity_summaries s WHERE `+strings.Join(clauses, " AND ")+`
		ORDER BY s.received_at DESC`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]*PanelActivitySummary, 0)
	for rows.Next() {
		var item PanelActivitySummary
		if err := rows.Scan(
			&item.ID, &item.DeviceID, &item.IdleSeconds, &item.SessionCount,
			&item.TotalActiveSecs, &item.DetailCount, &item.ReportedAt, &item.ReceivedAt,
		); err != nil {
			return nil, err
		}
		out = append(out, &item)
	}
	return out, rows.Err()
}

func (pg *PostgresDB) ListPanelActivitySessions(deviceID, from, to string, limit int) ([]*PanelActivitySession, error) {
	ctx, cancel := pg.opCtx()
	defer cancel()
	args := []any{deviceID}
	clauses := []string{"device_id = $1"}
	if from != "" {
		args = append(args, from)
		clauses = append(clauses, fmt.Sprintf("started_at >= $%d", len(args)))
	}
	if to != "" {
		args = append(args, to)
		clauses = append(clauses, fmt.Sprintf("ended_at <= $%d", len(args)))
	}
	query := `SELECT id, device_id, app_name, window_title, category, started_at::text, ended_at::text,
		duration_secs, created_at::text FROM activity_sessions WHERE ` +
		strings.Join(clauses, " AND ") + ` ORDER BY started_at DESC`
	if limit > 0 {
		args = append(args, limit)
		query += fmt.Sprintf(" LIMIT $%d", len(args))
	}
	rows, err := pg.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]*PanelActivitySession, 0)
	for rows.Next() {
		var item PanelActivitySession
		if err := rows.Scan(
			&item.ID, &item.DeviceID, &item.AppName, &item.WindowTitle, &item.Category,
			&item.StartedAt, &item.EndedAt, &item.DurationSecs, &item.CreatedAt,
		); err != nil {
			return nil, err
		}
		out = append(out, &item)
	}
	return out, rows.Err()
}

func (pg *PostgresDB) ListPanelActivityDeviceSummaries(deviceID, from, to string) ([]*PanelActivitySummary, error) {
	ctx, cancel := pg.opCtx()
	defer cancel()
	args := []any{deviceID}
	clauses := []string{"device_id = $1"}
	if from != "" {
		args = append(args, from)
		clauses = append(clauses, fmt.Sprintf("reported_at >= $%d", len(args)))
	}
	if to != "" {
		args = append(args, to)
		clauses = append(clauses, fmt.Sprintf("reported_at <= $%d", len(args)))
	}
	rows, err := pg.pool.Query(ctx, `
		SELECT id, device_id, idle_seconds, session_count, total_active_secs, reported_at::text, received_at::text
		FROM activity_summaries WHERE `+strings.Join(clauses, " AND ")+`
		ORDER BY reported_at DESC`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]*PanelActivitySummary, 0)
	for rows.Next() {
		var item PanelActivitySummary
		if err := rows.Scan(
			&item.ID, &item.DeviceID, &item.IdleSeconds, &item.SessionCount,
			&item.TotalActiveSecs, &item.ReportedAt, &item.ReceivedAt,
		); err != nil {
			return nil, err
		}
		out = append(out, &item)
	}
	return out, rows.Err()
}

func (pg *PostgresDB) ListPanelActivityTopApps(deviceID, from, to string, limit int) ([]*PanelActivityTopApp, error) {
	ctx, cancel := pg.opCtx()
	defer cancel()
	args := []any{deviceID}
	clauses := []string{"device_id = $1"}
	if from != "" {
		args = append(args, from)
		clauses = append(clauses, fmt.Sprintf("started_at >= $%d", len(args)))
	}
	if to != "" {
		args = append(args, to)
		clauses = append(clauses, fmt.Sprintf("ended_at <= $%d", len(args)))
	}
	query := `SELECT app_name, category, SUM(duration_secs), COUNT(*)
		FROM activity_sessions WHERE ` + strings.Join(clauses, " AND ") +
		` GROUP BY app_name, category ORDER BY SUM(duration_secs) DESC`
	if limit > 0 {
		args = append(args, limit)
		query += fmt.Sprintf(" LIMIT $%d", len(args))
	}
	rows, err := pg.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]*PanelActivityTopApp, 0)
	for rows.Next() {
		var item PanelActivityTopApp
		if err := rows.Scan(&item.AppName, &item.Category, &item.TotalSecs, &item.SessionCount); err != nil {
			return nil, err
		}
		out = append(out, &item)
	}
	return out, rows.Err()
}

const postgresPanelAlertRuleColumns = `id, name, description, enabled, condition_type, condition_op,
	condition_value, severity, scope_device_id, cooldown_secs, notify_emails, created_by,
	created_at::text, updated_at::text`

func scanPostgresPanelAlertRule(scanner panelTicketScanner) (*PanelAlertRule, error) {
	var item PanelAlertRule
	var scopeID, createdBy sql.NullString
	err := scanner.Scan(
		&item.ID, &item.Name, &item.Description, &item.Enabled, &item.ConditionType,
		&item.ConditionOp, &item.ConditionValue, &item.Severity, &scopeID, &item.CooldownSecs,
		&item.NotifyEmails, &createdBy, &item.CreatedAt, &item.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	item.ScopeDeviceID = nullableTicketString(scopeID)
	item.CreatedBy = nullableTicketString(createdBy)
	return &item, nil
}

func (pg *PostgresDB) ListPanelAlertRules(filter PanelAlertRuleFilter) ([]*PanelAlertRule, error) {
	ctx, cancel := pg.opCtx()
	defer cancel()
	clauses := []string{"TRUE"}
	args := make([]any, 0, 2)
	if filter.Enabled != nil {
		args = append(args, *filter.Enabled)
		clauses = append(clauses, fmt.Sprintf("enabled = $%d", len(args)))
	}
	if filter.ConditionType != "" {
		args = append(args, filter.ConditionType)
		clauses = append(clauses, fmt.Sprintf("condition_type = $%d", len(args)))
	}
	rows, err := pg.pool.Query(ctx, `SELECT `+postgresPanelAlertRuleColumns+` FROM alert_rules WHERE `+
		strings.Join(clauses, " AND ")+` ORDER BY created_at DESC`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]*PanelAlertRule, 0)
	for rows.Next() {
		item, err := scanPostgresPanelAlertRule(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

func (pg *PostgresDB) GetPanelAlertRule(id int64) (*PanelAlertRule, error) {
	ctx, cancel := pg.opCtx()
	defer cancel()
	item, err := scanPostgresPanelAlertRule(pg.pool.QueryRow(ctx,
		`SELECT `+postgresPanelAlertRuleColumns+` FROM alert_rules WHERE id = $1`, id,
	))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return item, err
}

func (pg *PostgresDB) CreatePanelAlertRule(item *PanelAlertRule) error {
	ctx, cancel := pg.opCtx()
	defer cancel()
	return pg.pool.QueryRow(ctx, `
		INSERT INTO alert_rules (name, description, enabled, condition_type, condition_op, condition_value,
			severity, scope_device_id, cooldown_secs, notify_emails, created_by)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11) RETURNING id`,
		item.Name, item.Description, item.Enabled, item.ConditionType, item.ConditionOp,
		item.ConditionValue, item.Severity, item.ScopeDeviceID, item.CooldownSecs,
		item.NotifyEmails, item.CreatedBy,
	).Scan(&item.ID)
}

func (pg *PostgresDB) UpdatePanelAlertRule(id int64, patch PanelAlertRulePatch) error {
	ctx, cancel := pg.opCtx()
	defer cancel()
	allowed := []string{
		"name", "description", "enabled", "condition_type", "condition_op", "condition_value",
		"severity", "scope_device_id", "cooldown_secs", "notify_emails",
	}
	sets := make([]string, 0, len(patch.Fields)+1)
	args := make([]any, 0, len(patch.Fields)+1)
	for _, column := range allowed {
		value, ok := patch.Fields[column]
		if !ok {
			continue
		}
		args = append(args, value)
		sets = append(sets, fmt.Sprintf("%s = $%d", column, len(args)))
	}
	if len(sets) == 0 {
		return nil
	}
	sets = append(sets, "updated_at = NOW()")
	args = append(args, id)
	_, err := pg.pool.Exec(ctx, `UPDATE alert_rules SET `+strings.Join(sets, ", ")+
		fmt.Sprintf(" WHERE id = $%d", len(args)), args...)
	return err
}

func (pg *PostgresDB) DeletePanelAlertRule(id int64) error {
	ctx, cancel := pg.opCtx()
	defer cancel()
	tx, err := pg.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `DELETE FROM alert_history WHERE rule_id = $1`, id); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM alert_rules WHERE id = $1`, id); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (pg *PostgresDB) ListPanelAlertHistory(filter PanelAlertFilter) ([]*PanelAlertHistory, error) {
	ctx, cancel := pg.opCtx()
	defer cancel()
	clauses := []string{"TRUE"}
	args := make([]any, 0, 4)
	add := func(column string, value any) {
		args = append(args, value)
		clauses = append(clauses, fmt.Sprintf("%s = $%d", column, len(args)))
	}
	if filter.DeviceID != "" {
		add("h.device_id", filter.DeviceID)
	}
	if filter.Severity != "" {
		add("h.severity", filter.Severity)
	}
	if filter.Acknowledged != nil {
		add("h.acknowledged", *filter.Acknowledged)
	}
	query := `SELECT h.id, h.rule_id, COALESCE(r.name, ''), h.device_id, h.severity, h.message,
		h.triggered_at::text, h.acknowledged, h.acknowledged_by, h.acknowledged_at::text, h.created_at::text
		FROM alert_history h LEFT JOIN alert_rules r ON r.id = h.rule_id
		WHERE ` + strings.Join(clauses, " AND ") + ` ORDER BY h.triggered_at DESC`
	if filter.Limit > 0 {
		args = append(args, filter.Limit)
		query += fmt.Sprintf(" LIMIT $%d", len(args))
	}
	rows, err := pg.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]*PanelAlertHistory, 0)
	for rows.Next() {
		var item PanelAlertHistory
		var deviceID, acknowledgedBy, acknowledgedAt sql.NullString
		if err := rows.Scan(
			&item.ID, &item.RuleID, &item.RuleName, &deviceID, &item.Severity,
			&item.Message, &item.TriggeredAt, &item.Acknowledged, &acknowledgedBy,
			&acknowledgedAt, &item.CreatedAt,
		); err != nil {
			return nil, err
		}
		item.DeviceID = nullableTicketString(deviceID)
		item.AcknowledgedBy = nullableTicketString(acknowledgedBy)
		item.AcknowledgedAt = nullableTicketString(acknowledgedAt)
		out = append(out, &item)
	}
	return out, rows.Err()
}

func (pg *PostgresDB) AcknowledgePanelAlert(id int64, username string) (bool, error) {
	ctx, cancel := pg.opCtx()
	defer cancel()
	result, err := pg.pool.Exec(ctx, `
		UPDATE alert_history
		SET acknowledged = TRUE, acknowledged_by = $1, acknowledged_at = NOW()
		WHERE id = $2`, username, id)
	if err != nil {
		return false, err
	}
	return result.RowsAffected() > 0, nil
}

func scanPostgresPanelRemoteCommand(scanner panelTicketScanner) (*PanelRemoteCommand, error) {
	var item PanelRemoteCommand
	var result, executedAt, completedAt sql.NullString
	err := scanner.Scan(
		&item.ID, &item.DeviceID, &item.CommandType, &item.Payload, &item.Status,
		&result, &item.CreatedBy, &item.CreatedAt, &executedAt, &completedAt,
	)
	if err != nil {
		return nil, err
	}
	item.Result = nullableTicketString(result)
	item.ExecutedAt = nullableTicketString(executedAt)
	item.CompletedAt = nullableTicketString(completedAt)
	return &item, nil
}

func (pg *PostgresDB) ListPanelRemoteCommands(filter PanelRemoteCommandFilter) ([]*PanelRemoteCommand, error) {
	ctx, cancel := pg.opCtx()
	defer cancel()
	clauses := []string{"TRUE"}
	args := make([]any, 0, 3)
	if filter.DeviceID != "" {
		args = append(args, filter.DeviceID)
		clauses = append(clauses, fmt.Sprintf("device_id = $%d", len(args)))
	}
	if filter.Status != "" {
		args = append(args, filter.Status)
		clauses = append(clauses, fmt.Sprintf("status = $%d", len(args)))
	}
	query := `SELECT id, device_id, command_type, payload, status, result, created_by,
		created_at::text, executed_at::text, completed_at::text FROM remote_commands WHERE ` +
		strings.Join(clauses, " AND ") + ` ORDER BY created_at DESC`
	if filter.Limit > 0 {
		args = append(args, filter.Limit)
		query += fmt.Sprintf(" LIMIT $%d", len(args))
	}
	rows, err := pg.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]*PanelRemoteCommand, 0)
	for rows.Next() {
		item, err := scanPostgresPanelRemoteCommand(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

func (pg *PostgresDB) GetPanelRemoteCommand(id int64) (*PanelRemoteCommand, error) {
	ctx, cancel := pg.opCtx()
	defer cancel()
	item, err := scanPostgresPanelRemoteCommand(pg.pool.QueryRow(ctx, `
		SELECT id, device_id, command_type, payload, status, result, created_by,
			created_at::text, executed_at::text, completed_at::text
		FROM remote_commands WHERE id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return item, err
}

const postgresPanelSavedReportColumns = `id, title, report_type, filters::text, payload::text, created_by, created_at::text`

func scanPostgresPanelSavedReport(scanner panelTicketScanner) (*PanelSavedReport, error) {
	var item PanelSavedReport
	err := scanner.Scan(&item.ID, &item.Title, &item.ReportType, &item.Filters, &item.Payload, &item.CreatedBy, &item.CreatedAt)
	if err != nil {
		return nil, err
	}
	return &item, nil
}

func (pg *PostgresDB) ListPanelSavedReports() ([]*PanelSavedReport, error) {
	ctx, cancel := pg.opCtx()
	defer cancel()
	rows, err := pg.pool.Query(ctx, `SELECT `+postgresPanelSavedReportColumns+` FROM saved_reports ORDER BY created_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]*PanelSavedReport, 0)
	for rows.Next() {
		item, err := scanPostgresPanelSavedReport(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

func (pg *PostgresDB) GetPanelSavedReport(id int64) (*PanelSavedReport, error) {
	ctx, cancel := pg.opCtx()
	defer cancel()
	item, err := scanPostgresPanelSavedReport(pg.pool.QueryRow(ctx,
		`SELECT `+postgresPanelSavedReportColumns+` FROM saved_reports WHERE id = $1`, id,
	))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return item, err
}

func (pg *PostgresDB) CreatePanelSavedReport(item *PanelSavedReport) error {
	ctx, cancel := pg.opCtx()
	defer cancel()
	return pg.pool.QueryRow(ctx, `
		INSERT INTO saved_reports (title, report_type, filters, payload, created_by)
		VALUES ($1, $2, $3::jsonb, $4::jsonb, $5) RETURNING id`,
		item.Title, item.ReportType, item.Filters, item.Payload, item.CreatedBy,
	).Scan(&item.ID)
}

func (pg *PostgresDB) UpdatePanelSavedReport(id int64, patch PanelSavedReportPatch) error {
	ctx, cancel := pg.opCtx()
	defer cancel()
	sets := make([]string, 0, 4)
	args := make([]any, 0, 5)
	for _, field := range []struct {
		column string
		value  *string
		json   bool
	}{
		{"title", patch.Title, false}, {"report_type", patch.ReportType, false},
		{"filters", patch.Filters, true}, {"payload", patch.Payload, true},
	} {
		if field.value == nil {
			continue
		}
		args = append(args, *field.value)
		expression := fmt.Sprintf("$%d", len(args))
		if field.json {
			expression += "::jsonb"
		}
		sets = append(sets, field.column+" = "+expression)
	}
	if len(sets) == 0 {
		return nil
	}
	args = append(args, id)
	_, err := pg.pool.Exec(ctx, `UPDATE saved_reports SET `+strings.Join(sets, ", ")+
		fmt.Sprintf(" WHERE id = $%d", len(args)), args...)
	return err
}

func (pg *PostgresDB) DeletePanelSavedReport(id int64) (bool, error) {
	ctx, cancel := pg.opCtx()
	defer cancel()
	result, err := pg.pool.Exec(ctx, `DELETE FROM saved_reports WHERE id = $1`, id)
	if err != nil {
		return false, err
	}
	return result.RowsAffected() > 0, nil
}

var (
	_ PanelActivityStore   = (*PostgresDB)(nil)
	_ PanelAutomationStore = (*PostgresDB)(nil)
	_ PanelReportsStore    = (*PostgresDB)(nil)
)
