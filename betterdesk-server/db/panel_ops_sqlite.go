package db

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"sync"
)

type sqlitePanelOpsStore struct {
	db *sql.DB
	mu *sync.RWMutex
}

func migrateSQLitePanelOps(database *sql.DB) error {
	statements := []string{
		`CREATE TABLE IF NOT EXISTS activity_sessions (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			device_id TEXT NOT NULL,
			app_name TEXT NOT NULL DEFAULT '',
			window_title TEXT NOT NULL DEFAULT '',
			category TEXT DEFAULT 'other',
			started_at TEXT NOT NULL,
			ended_at TEXT NOT NULL,
			duration_secs INTEGER DEFAULT 0,
			created_at TEXT DEFAULT (datetime('now'))
		)`,
		`CREATE TABLE IF NOT EXISTS activity_summaries (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			device_id TEXT NOT NULL,
			idle_seconds INTEGER DEFAULT 0,
			session_count INTEGER DEFAULT 0,
			total_active_secs INTEGER DEFAULT 0,
			reported_at TEXT NOT NULL,
			received_at TEXT DEFAULT (datetime('now')),
			UNIQUE(device_id, reported_at)
		)`,
		`CREATE TABLE IF NOT EXISTS alert_rules (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			name TEXT NOT NULL,
			description TEXT DEFAULT '',
			enabled INTEGER DEFAULT 1,
			condition_type TEXT NOT NULL DEFAULT '',
			condition_op TEXT NOT NULL DEFAULT 'gt',
			condition_value REAL NOT NULL DEFAULT 0,
			severity TEXT DEFAULT 'warning',
			scope_device_id TEXT DEFAULT NULL,
			cooldown_secs INTEGER DEFAULT 300,
			notify_emails TEXT DEFAULT '',
			created_by TEXT DEFAULT NULL,
			created_at TEXT DEFAULT (datetime('now')),
			updated_at TEXT DEFAULT (datetime('now'))
		)`,
		`CREATE TABLE IF NOT EXISTS alert_history (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			rule_id INTEGER NOT NULL,
			device_id TEXT DEFAULT NULL,
			severity TEXT DEFAULT 'warning',
			message TEXT NOT NULL DEFAULT '',
			triggered_at TEXT NOT NULL DEFAULT (datetime('now')),
			acknowledged INTEGER DEFAULT 0,
			acknowledged_by TEXT DEFAULT NULL,
			acknowledged_at TEXT DEFAULT NULL,
			created_at TEXT DEFAULT (datetime('now')),
			FOREIGN KEY (rule_id) REFERENCES alert_rules(id) ON DELETE CASCADE
		)`,
		`CREATE TABLE IF NOT EXISTS remote_commands (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			device_id TEXT NOT NULL,
			command_type TEXT NOT NULL DEFAULT 'shell',
			payload TEXT NOT NULL DEFAULT '',
			status TEXT DEFAULT 'pending',
			result TEXT DEFAULT NULL,
			created_by TEXT NOT NULL,
			created_at TEXT DEFAULT (datetime('now')),
			executed_at TEXT DEFAULT NULL,
			completed_at TEXT DEFAULT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS saved_reports (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			title TEXT NOT NULL,
			report_type TEXT NOT NULL,
			filters TEXT DEFAULT '{}',
			payload TEXT DEFAULT '{}',
			created_by TEXT NOT NULL DEFAULT 'admin',
			created_at TEXT DEFAULT (datetime('now'))
		)`,
		`CREATE INDEX IF NOT EXISTS idx_activity_device ON activity_sessions(device_id)`,
		`CREATE INDEX IF NOT EXISTS idx_activity_time ON activity_sessions(started_at)`,
		`CREATE INDEX IF NOT EXISTS idx_alert_history_rule ON alert_history(rule_id)`,
		`CREATE INDEX IF NOT EXISTS idx_alert_history_device ON alert_history(device_id)`,
		`CREATE INDEX IF NOT EXISTS idx_remote_commands_device ON remote_commands(device_id, status)`,
		`CREATE INDEX IF NOT EXISTS idx_saved_reports_type ON saved_reports(report_type)`,
	}
	for _, statement := range statements {
		if _, err := database.Exec(statement); err != nil {
			return fmt.Errorf("db: SQLite panel operations migration failed: %w\nStatement: %s", err, statement)
		}
	}
	return nil
}

func migrateSQLitePanelAutomation(database *sql.DB) error {
	statements := []string{
		`CREATE TABLE IF NOT EXISTS alert_rules (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			name TEXT NOT NULL,
			description TEXT DEFAULT '',
			enabled INTEGER DEFAULT 1,
			condition_type TEXT NOT NULL DEFAULT '',
			condition_op TEXT NOT NULL DEFAULT 'gt',
			condition_value REAL NOT NULL DEFAULT 0,
			severity TEXT DEFAULT 'warning',
			scope_device_id TEXT DEFAULT NULL,
			cooldown_secs INTEGER DEFAULT 300,
			notify_emails TEXT DEFAULT '',
			created_by TEXT DEFAULT NULL,
			created_at TEXT DEFAULT (datetime('now')),
			updated_at TEXT DEFAULT (datetime('now'))
		)`,
		`CREATE TABLE IF NOT EXISTS alert_history (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			rule_id INTEGER NOT NULL,
			device_id TEXT DEFAULT NULL,
			severity TEXT DEFAULT 'warning',
			message TEXT NOT NULL DEFAULT '',
			triggered_at TEXT NOT NULL DEFAULT (datetime('now')),
			acknowledged INTEGER DEFAULT 0,
			acknowledged_by TEXT DEFAULT NULL,
			acknowledged_at TEXT DEFAULT NULL,
			created_at TEXT DEFAULT (datetime('now')),
			FOREIGN KEY (rule_id) REFERENCES alert_rules(id) ON DELETE CASCADE
		)`,
		`CREATE TABLE IF NOT EXISTS remote_commands (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			device_id TEXT NOT NULL,
			command_type TEXT NOT NULL DEFAULT 'shell',
			payload TEXT NOT NULL DEFAULT '',
			status TEXT DEFAULT 'pending',
			result TEXT DEFAULT NULL,
			created_by TEXT NOT NULL,
			created_at TEXT DEFAULT (datetime('now')),
			executed_at TEXT DEFAULT NULL,
			completed_at TEXT DEFAULT NULL
		)`,
		`CREATE INDEX IF NOT EXISTS idx_alert_history_rule ON alert_history(rule_id)`,
		`CREATE INDEX IF NOT EXISTS idx_alert_history_device ON alert_history(device_id)`,
		`CREATE INDEX IF NOT EXISTS idx_remote_commands_device ON remote_commands(device_id, status)`,
	}
	for _, statement := range statements {
		if _, err := database.Exec(statement); err != nil {
			return fmt.Errorf("db: SQLite panel automation migration failed: %w\nStatement: %s", err, statement)
		}
	}
	return nil
}

func (s *sqlitePanelOpsStore) ListPanelActivitySummaries(from, to string) ([]*PanelActivitySummary, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	clauses := []string{"1=1"}
	args := make([]any, 0, 2)
	if from != "" {
		clauses = append(clauses, "s.reported_at >= ?")
		args = append(args, from)
	}
	if to != "" {
		clauses = append(clauses, "s.reported_at <= ?")
		args = append(args, to)
	}
	rows, err := s.db.Query(`
		SELECT s.id, s.device_id, s.idle_seconds, s.session_count, s.total_active_secs,
			(SELECT COUNT(*) FROM activity_sessions a
			 WHERE a.device_id = s.device_id AND a.started_at >= s.reported_at),
			s.reported_at, s.received_at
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

func (s *sqlitePanelOpsStore) ListPanelActivitySessions(deviceID, from, to string, limit int) ([]*PanelActivitySession, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	clauses := []string{"device_id = ?"}
	args := []any{deviceID}
	if from != "" {
		clauses = append(clauses, "started_at >= ?")
		args = append(args, from)
	}
	if to != "" {
		clauses = append(clauses, "ended_at <= ?")
		args = append(args, to)
	}
	query := `SELECT id, device_id, app_name, window_title, category, started_at, ended_at, duration_secs, created_at
		FROM activity_sessions WHERE ` + strings.Join(clauses, " AND ") + ` ORDER BY started_at DESC`
	if limit > 0 {
		query += ` LIMIT ?`
		args = append(args, limit)
	}
	rows, err := s.db.Query(query, args...)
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

func (s *sqlitePanelOpsStore) ListPanelActivityDeviceSummaries(deviceID, from, to string) ([]*PanelActivitySummary, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	clauses := []string{"device_id = ?"}
	args := []any{deviceID}
	if from != "" {
		clauses = append(clauses, "reported_at >= ?")
		args = append(args, from)
	}
	if to != "" {
		clauses = append(clauses, "reported_at <= ?")
		args = append(args, to)
	}
	rows, err := s.db.Query(`
		SELECT id, device_id, idle_seconds, session_count, total_active_secs, reported_at, received_at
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

func (s *sqlitePanelOpsStore) ListPanelActivityTopApps(deviceID, from, to string, limit int) ([]*PanelActivityTopApp, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	clauses := []string{"device_id = ?"}
	args := []any{deviceID}
	if from != "" {
		clauses = append(clauses, "started_at >= ?")
		args = append(args, from)
	}
	if to != "" {
		clauses = append(clauses, "ended_at <= ?")
		args = append(args, to)
	}
	query := `SELECT app_name, category, SUM(duration_secs), COUNT(*)
		FROM activity_sessions WHERE ` + strings.Join(clauses, " AND ") +
		` GROUP BY app_name, category ORDER BY SUM(duration_secs) DESC`
	if limit > 0 {
		query += ` LIMIT ?`
		args = append(args, limit)
	}
	rows, err := s.db.Query(query, args...)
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

const sqlitePanelAlertRuleColumns = `id, name, description, enabled, condition_type, condition_op,
	condition_value, severity, scope_device_id, cooldown_secs, notify_emails, created_by, created_at, updated_at`

func scanSQLitePanelAlertRule(scanner panelTicketScanner) (*PanelAlertRule, error) {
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

func (s *sqlitePanelOpsStore) ListPanelAlertRules(filter PanelAlertRuleFilter) ([]*PanelAlertRule, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	clauses := []string{"1=1"}
	args := make([]any, 0, 2)
	if filter.Enabled != nil {
		clauses = append(clauses, "enabled = ?")
		args = append(args, *filter.Enabled)
	}
	if filter.ConditionType != "" {
		clauses = append(clauses, "condition_type = ?")
		args = append(args, filter.ConditionType)
	}
	rows, err := s.db.Query(`SELECT `+sqlitePanelAlertRuleColumns+` FROM alert_rules WHERE `+
		strings.Join(clauses, " AND ")+` ORDER BY created_at DESC`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]*PanelAlertRule, 0)
	for rows.Next() {
		item, err := scanSQLitePanelAlertRule(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

func (s *sqlitePanelOpsStore) GetPanelAlertRule(id int64) (*PanelAlertRule, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	item, err := scanSQLitePanelAlertRule(s.db.QueryRow(
		`SELECT `+sqlitePanelAlertRuleColumns+` FROM alert_rules WHERE id = ?`, id,
	))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return item, err
}

func (s *sqlitePanelOpsStore) CreatePanelAlertRule(item *PanelAlertRule) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	result, err := s.db.Exec(`
		INSERT INTO alert_rules (name, description, enabled, condition_type, condition_op, condition_value,
			severity, scope_device_id, cooldown_secs, notify_emails, created_by)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		item.Name, item.Description, item.Enabled, item.ConditionType, item.ConditionOp,
		item.ConditionValue, item.Severity, item.ScopeDeviceID, item.CooldownSecs,
		item.NotifyEmails, item.CreatedBy,
	)
	if err != nil {
		return err
	}
	item.ID, err = result.LastInsertId()
	return err
}

func (s *sqlitePanelOpsStore) UpdatePanelAlertRule(id int64, patch PanelAlertRulePatch) error {
	s.mu.Lock()
	defer s.mu.Unlock()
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
		sets = append(sets, column+" = ?")
		args = append(args, value)
	}
	if len(sets) == 0 {
		return nil
	}
	sets = append(sets, "updated_at = datetime('now')")
	args = append(args, id)
	_, err := s.db.Exec(`UPDATE alert_rules SET `+strings.Join(sets, ", ")+` WHERE id = ?`, args...)
	return err
}

func (s *sqlitePanelOpsStore) DeletePanelAlertRule(id int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(`DELETE FROM alert_history WHERE rule_id = ?`, id); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM alert_rules WHERE id = ?`, id); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *sqlitePanelOpsStore) ListPanelAlertHistory(filter PanelAlertFilter) ([]*PanelAlertHistory, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	clauses := []string{"1=1"}
	args := make([]any, 0, 4)
	if filter.DeviceID != "" {
		clauses = append(clauses, "h.device_id = ?")
		args = append(args, filter.DeviceID)
	}
	if filter.Severity != "" {
		clauses = append(clauses, "h.severity = ?")
		args = append(args, filter.Severity)
	}
	if filter.Acknowledged != nil {
		clauses = append(clauses, "h.acknowledged = ?")
		args = append(args, *filter.Acknowledged)
	}
	query := `SELECT h.id, h.rule_id, COALESCE(r.name, ''), h.device_id, h.severity, h.message,
		h.triggered_at, h.acknowledged, h.acknowledged_by, h.acknowledged_at, h.created_at
		FROM alert_history h LEFT JOIN alert_rules r ON r.id = h.rule_id
		WHERE ` + strings.Join(clauses, " AND ") + ` ORDER BY h.triggered_at DESC`
	if filter.Limit > 0 {
		query += ` LIMIT ?`
		args = append(args, filter.Limit)
	}
	rows, err := s.db.Query(query, args...)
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

func (s *sqlitePanelOpsStore) AcknowledgePanelAlert(id int64, username string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	result, err := s.db.Exec(`
		UPDATE alert_history
		SET acknowledged = 1, acknowledged_by = ?, acknowledged_at = datetime('now')
		WHERE id = ?`, username, id)
	if err != nil {
		return false, err
	}
	count, err := result.RowsAffected()
	return count > 0, err
}

func scanSQLitePanelRemoteCommand(scanner panelTicketScanner) (*PanelRemoteCommand, error) {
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

func (s *sqlitePanelOpsStore) ListPanelRemoteCommands(filter PanelRemoteCommandFilter) ([]*PanelRemoteCommand, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	clauses := []string{"1=1"}
	args := make([]any, 0, 3)
	if filter.DeviceID != "" {
		clauses = append(clauses, "device_id = ?")
		args = append(args, filter.DeviceID)
	}
	if filter.Status != "" {
		clauses = append(clauses, "status = ?")
		args = append(args, filter.Status)
	}
	query := `SELECT id, device_id, command_type, payload, status, result, created_by,
		created_at, executed_at, completed_at FROM remote_commands WHERE ` +
		strings.Join(clauses, " AND ") + ` ORDER BY created_at DESC`
	if filter.Limit > 0 {
		query += ` LIMIT ?`
		args = append(args, filter.Limit)
	}
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]*PanelRemoteCommand, 0)
	for rows.Next() {
		item, err := scanSQLitePanelRemoteCommand(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

func (s *sqlitePanelOpsStore) GetPanelRemoteCommand(id int64) (*PanelRemoteCommand, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	item, err := scanSQLitePanelRemoteCommand(s.db.QueryRow(`
		SELECT id, device_id, command_type, payload, status, result, created_by,
			created_at, executed_at, completed_at
		FROM remote_commands WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return item, err
}

const sqlitePanelSavedReportColumns = `id, title, report_type, filters, payload, created_by, created_at`

func scanSQLitePanelSavedReport(scanner panelTicketScanner) (*PanelSavedReport, error) {
	var item PanelSavedReport
	err := scanner.Scan(&item.ID, &item.Title, &item.ReportType, &item.Filters, &item.Payload, &item.CreatedBy, &item.CreatedAt)
	if err != nil {
		return nil, err
	}
	return &item, nil
}

func (s *sqlitePanelOpsStore) ListPanelSavedReports() ([]*PanelSavedReport, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rows, err := s.db.Query(`SELECT ` + sqlitePanelSavedReportColumns + ` FROM saved_reports ORDER BY created_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]*PanelSavedReport, 0)
	for rows.Next() {
		item, err := scanSQLitePanelSavedReport(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

func (s *sqlitePanelOpsStore) GetPanelSavedReport(id int64) (*PanelSavedReport, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	item, err := scanSQLitePanelSavedReport(s.db.QueryRow(
		`SELECT `+sqlitePanelSavedReportColumns+` FROM saved_reports WHERE id = ?`, id,
	))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return item, err
}

func (s *sqlitePanelOpsStore) CreatePanelSavedReport(item *PanelSavedReport) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	result, err := s.db.Exec(`
		INSERT INTO saved_reports (title, report_type, filters, payload, created_by)
		VALUES (?, ?, ?, ?, ?)`,
		item.Title, item.ReportType, item.Filters, item.Payload, item.CreatedBy,
	)
	if err != nil {
		return err
	}
	item.ID, err = result.LastInsertId()
	return err
}

func (s *sqlitePanelOpsStore) UpdatePanelSavedReport(id int64, patch PanelSavedReportPatch) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	sets := make([]string, 0, 4)
	args := make([]any, 0, 5)
	for _, field := range []struct {
		column string
		value  *string
	}{
		{"title", patch.Title}, {"report_type", patch.ReportType},
		{"filters", patch.Filters}, {"payload", patch.Payload},
	} {
		if field.value != nil {
			sets = append(sets, field.column+" = ?")
			args = append(args, *field.value)
		}
	}
	if len(sets) == 0 {
		return nil
	}
	args = append(args, id)
	_, err := s.db.Exec(`UPDATE saved_reports SET `+strings.Join(sets, ", ")+` WHERE id = ?`, args...)
	return err
}

func (s *sqlitePanelOpsStore) DeletePanelSavedReport(id int64) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	result, err := s.db.Exec(`DELETE FROM saved_reports WHERE id = ?`, id)
	if err != nil {
		return false, err
	}
	count, err := result.RowsAffected()
	return count > 0, err
}

var (
	_ PanelActivityStore   = (*SQLiteDB)(nil)
	_ PanelAutomationStore = (*SQLiteDB)(nil)
	_ PanelReportsStore    = (*SQLiteDB)(nil)
)

func (s *SQLiteDB) ListPanelActivitySummaries(from, to string) ([]*PanelActivitySummary, error) {
	return (&sqlitePanelOpsStore{db: s.db, mu: &s.mu}).ListPanelActivitySummaries(from, to)
}
func (s *SQLiteDB) ListPanelActivitySessions(deviceID, from, to string, limit int) ([]*PanelActivitySession, error) {
	return (&sqlitePanelOpsStore{db: s.db, mu: &s.mu}).ListPanelActivitySessions(deviceID, from, to, limit)
}
func (s *SQLiteDB) ListPanelActivityDeviceSummaries(deviceID, from, to string) ([]*PanelActivitySummary, error) {
	return (&sqlitePanelOpsStore{db: s.db, mu: &s.mu}).ListPanelActivityDeviceSummaries(deviceID, from, to)
}
func (s *SQLiteDB) ListPanelActivityTopApps(deviceID, from, to string, limit int) ([]*PanelActivityTopApp, error) {
	return (&sqlitePanelOpsStore{db: s.db, mu: &s.mu}).ListPanelActivityTopApps(deviceID, from, to, limit)
}
func (s *SQLiteDB) ListPanelAlertRules(filter PanelAlertRuleFilter) ([]*PanelAlertRule, error) {
	return (&sqlitePanelOpsStore{db: s.db, mu: &s.mu}).ListPanelAlertRules(filter)
}
func (s *SQLiteDB) GetPanelAlertRule(id int64) (*PanelAlertRule, error) {
	return (&sqlitePanelOpsStore{db: s.db, mu: &s.mu}).GetPanelAlertRule(id)
}
func (s *SQLiteDB) CreatePanelAlertRule(item *PanelAlertRule) error {
	return (&sqlitePanelOpsStore{db: s.db, mu: &s.mu}).CreatePanelAlertRule(item)
}
func (s *SQLiteDB) UpdatePanelAlertRule(id int64, patch PanelAlertRulePatch) error {
	return (&sqlitePanelOpsStore{db: s.db, mu: &s.mu}).UpdatePanelAlertRule(id, patch)
}
func (s *SQLiteDB) DeletePanelAlertRule(id int64) error {
	return (&sqlitePanelOpsStore{db: s.db, mu: &s.mu}).DeletePanelAlertRule(id)
}
func (s *SQLiteDB) ListPanelAlertHistory(filter PanelAlertFilter) ([]*PanelAlertHistory, error) {
	return (&sqlitePanelOpsStore{db: s.db, mu: &s.mu}).ListPanelAlertHistory(filter)
}
func (s *SQLiteDB) AcknowledgePanelAlert(id int64, username string) (bool, error) {
	return (&sqlitePanelOpsStore{db: s.db, mu: &s.mu}).AcknowledgePanelAlert(id, username)
}
func (s *SQLiteDB) ListPanelRemoteCommands(filter PanelRemoteCommandFilter) ([]*PanelRemoteCommand, error) {
	return (&sqlitePanelOpsStore{db: s.db, mu: &s.mu}).ListPanelRemoteCommands(filter)
}
func (s *SQLiteDB) GetPanelRemoteCommand(id int64) (*PanelRemoteCommand, error) {
	return (&sqlitePanelOpsStore{db: s.db, mu: &s.mu}).GetPanelRemoteCommand(id)
}
func (s *SQLiteDB) ListPanelSavedReports() ([]*PanelSavedReport, error) {
	return (&sqlitePanelOpsStore{db: s.db, mu: &s.mu}).ListPanelSavedReports()
}
func (s *SQLiteDB) GetPanelSavedReport(id int64) (*PanelSavedReport, error) {
	return (&sqlitePanelOpsStore{db: s.db, mu: &s.mu}).GetPanelSavedReport(id)
}
func (s *SQLiteDB) CreatePanelSavedReport(item *PanelSavedReport) error {
	return (&sqlitePanelOpsStore{db: s.db, mu: &s.mu}).CreatePanelSavedReport(item)
}
func (s *SQLiteDB) UpdatePanelSavedReport(id int64, patch PanelSavedReportPatch) error {
	return (&sqlitePanelOpsStore{db: s.db, mu: &s.mu}).UpdatePanelSavedReport(id, patch)
}
func (s *SQLiteDB) DeletePanelSavedReport(id int64) (bool, error) {
	return (&sqlitePanelOpsStore{db: s.db, mu: &s.mu}).DeletePanelSavedReport(id)
}
