package db

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"sync"
)

type sqlitePanelObserveStore struct {
	db *sql.DB
	mu *sync.RWMutex
}

func migrateSQLitePanelObserve(database *sql.DB) error {
	statements := []string{
		`CREATE TABLE IF NOT EXISTS network_targets (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			name TEXT NOT NULL,
			host TEXT DEFAULT '',
			port INTEGER DEFAULT NULL,
			url TEXT DEFAULT NULL,
			check_type TEXT NOT NULL DEFAULT 'ping',
			timeout_ms INTEGER DEFAULT 5000,
			interval_ms INTEGER DEFAULT 60000,
			enabled INTEGER DEFAULT 1,
			last_status TEXT DEFAULT NULL,
			last_check_at TEXT DEFAULT NULL,
			last_rtt_ms REAL DEFAULT NULL,
			created_at TEXT DEFAULT (datetime('now')),
			updated_at TEXT DEFAULT (datetime('now'))
		)`,
		`CREATE TABLE IF NOT EXISTS network_checks (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			target_id INTEGER NOT NULL,
			status TEXT NOT NULL DEFAULT 'unknown',
			rtt_ms REAL DEFAULT NULL,
			status_code INTEGER DEFAULT NULL,
			error_msg TEXT DEFAULT NULL,
			checked_at TEXT DEFAULT (datetime('now')),
			FOREIGN KEY (target_id) REFERENCES network_targets(id) ON DELETE CASCADE
		)`,
		`CREATE INDEX IF NOT EXISTS idx_network_checks_target ON network_checks (target_id)`,
		`CREATE INDEX IF NOT EXISTS idx_network_checks_time ON network_checks (checked_at)`,
		`CREATE TABLE IF NOT EXISTS dlp_policies (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			name TEXT NOT NULL,
			description TEXT DEFAULT '',
			policy_type TEXT DEFAULT '',
			action TEXT DEFAULT 'log',
			scope TEXT DEFAULT '',
			enabled INTEGER DEFAULT 1,
			rules TEXT DEFAULT '[]',
			created_at TEXT DEFAULT (datetime('now')),
			updated_at TEXT DEFAULT (datetime('now'))
		)`,
		`CREATE TABLE IF NOT EXISTS dlp_events (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			device_id TEXT NOT NULL,
			event_source TEXT NOT NULL DEFAULT 'unknown',
			event_type TEXT NOT NULL DEFAULT 'info',
			policy_id INTEGER DEFAULT NULL,
			policy_name TEXT DEFAULT '',
			action TEXT DEFAULT 'log',
			details TEXT DEFAULT '{}',
			created_at TEXT DEFAULT (datetime('now')),
			FOREIGN KEY (policy_id) REFERENCES dlp_policies(id) ON DELETE SET NULL
		)`,
		`CREATE INDEX IF NOT EXISTS idx_dlp_events_device ON dlp_events (device_id)`,
		`CREATE INDEX IF NOT EXISTS idx_dlp_events_time ON dlp_events (created_at)`,
		`CREATE INDEX IF NOT EXISTS idx_dlp_events_source ON dlp_events (event_source)`,
	}
	for _, statement := range statements {
		if _, err := database.Exec(statement); err != nil {
			return fmt.Errorf("db: SQLite panel observe migration failed: %w\nStatement: %s", err, statement)
		}
	}
	for _, column := range []struct{ name, ddl string }{
		{"policy_type", `ALTER TABLE dlp_policies ADD COLUMN policy_type TEXT DEFAULT ''`},
		{"action", `ALTER TABLE dlp_policies ADD COLUMN action TEXT DEFAULT 'log'`},
		{"scope", `ALTER TABLE dlp_policies ADD COLUMN scope TEXT DEFAULT ''`},
	} {
		var count int
		err := database.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('dlp_policies') WHERE name = ?`, column.name).Scan(&count)
		if err != nil {
			return err
		}
		if count == 0 {
			if _, err := database.Exec(column.ddl); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *SQLiteDB) observe() *sqlitePanelObserveStore {
	return &sqlitePanelObserveStore{db: s.db, mu: &s.mu}
}

const sqliteNetworkTargetColumns = `id, name, host, port, url, check_type, timeout_ms, interval_ms, enabled,
	last_status, last_check_at, last_rtt_ms, created_at, updated_at`

func scanSQLiteNetworkTarget(scanner panelTicketScanner) (*PanelNetworkTarget, error) {
	var item PanelNetworkTarget
	var port, enabled sql.NullInt64
	var url, lastStatus, lastCheck sql.NullString
	var lastRtt sql.NullFloat64
	err := scanner.Scan(
		&item.ID, &item.Name, &item.Host, &port, &url, &item.CheckType, &item.TimeoutMs, &item.IntervalMs,
		&enabled, &lastStatus, &lastCheck, &lastRtt, &item.CreatedAt, &item.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	if port.Valid {
		value := int(port.Int64)
		item.Port = &value
	}
	item.URL = nullableTicketString(url)
	item.Enabled = enabled.Valid && enabled.Int64 != 0
	item.LastStatus = nullableTicketString(lastStatus)
	item.LastCheckAt = nullableTicketString(lastCheck)
	if lastRtt.Valid {
		value := lastRtt.Float64
		item.LastRttMs = &value
	}
	return &item, nil
}

func (s *sqlitePanelObserveStore) ListPanelNetworkTargets(filter PanelNetworkTargetFilter) ([]*PanelNetworkTarget, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	clauses := []string{"1=1"}
	args := make([]any, 0, 2)
	if filter.Enabled != nil {
		clauses = append(clauses, "enabled = ?")
		if *filter.Enabled {
			args = append(args, 1)
		} else {
			args = append(args, 0)
		}
	}
	if filter.CheckType != "" {
		clauses = append(clauses, "check_type = ?")
		args = append(args, filter.CheckType)
	}
	rows, err := s.db.Query(`SELECT `+sqliteNetworkTargetColumns+` FROM network_targets WHERE `+
		strings.Join(clauses, " AND ")+` ORDER BY name`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]*PanelNetworkTarget, 0)
	for rows.Next() {
		item, err := scanSQLiteNetworkTarget(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

func (s *sqlitePanelObserveStore) GetPanelNetworkTarget(id int64) (*PanelNetworkTarget, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	item, err := scanSQLiteNetworkTarget(s.db.QueryRow(
		`SELECT `+sqliteNetworkTargetColumns+` FROM network_targets WHERE id = ?`, id,
	))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return item, err
}

func (s *sqlitePanelObserveStore) CreatePanelNetworkTarget(item *PanelNetworkTarget) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	enabled := 0
	if item.Enabled {
		enabled = 1
	}
	res, err := s.db.Exec(`
		INSERT INTO network_targets (name, host, port, url, check_type, timeout_ms, interval_ms, enabled)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		item.Name, item.Host, item.Port, item.URL, item.CheckType, item.TimeoutMs, item.IntervalMs, enabled,
	)
	if err != nil {
		return err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return err
	}
	item.ID = id
	return nil
}

func (s *sqlitePanelObserveStore) UpdatePanelNetworkTarget(item *PanelNetworkTarget) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	enabled := 0
	if item.Enabled {
		enabled = 1
	}
	res, err := s.db.Exec(`
		UPDATE network_targets
		SET name = ?, host = ?, port = ?, url = ?, check_type = ?, timeout_ms = ?, interval_ms = ?,
			enabled = ?, last_status = ?, last_check_at = ?, last_rtt_ms = ?, updated_at = datetime('now')
		WHERE id = ?`,
		item.Name, item.Host, item.Port, item.URL, item.CheckType, item.TimeoutMs, item.IntervalMs,
		enabled, item.LastStatus, item.LastCheckAt, item.LastRttMs, item.ID,
	)
	if err != nil {
		return err
	}
	count, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if count == 0 {
		return sql.ErrNoRows
	}
	return nil
}

func (s *sqlitePanelObserveStore) DeletePanelNetworkTarget(id int64) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	res, err := s.db.Exec(`DELETE FROM network_targets WHERE id = ?`, id)
	if err != nil {
		return false, err
	}
	count, err := res.RowsAffected()
	return count > 0, err
}

func (s *sqlitePanelObserveStore) ListPanelNetworkChecks(targetID int64, from, to string, limit int) ([]*PanelNetworkCheck, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	clauses := []string{"target_id = ?"}
	args := []any{targetID}
	if from != "" {
		clauses = append(clauses, "checked_at >= ?")
		args = append(args, from)
	}
	if to != "" {
		clauses = append(clauses, "checked_at <= ?")
		args = append(args, to)
	}
	query := `SELECT id, target_id, status, rtt_ms, status_code, error_msg, checked_at
		FROM network_checks WHERE ` + strings.Join(clauses, " AND ") + ` ORDER BY checked_at DESC`
	if limit > 0 {
		query += ` LIMIT ?`
		args = append(args, limit)
	}
	rows, err := s.db.Query(query, args...)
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

func (s *sqlitePanelObserveStore) RecordPanelNetworkCheck(targetID int64, check *PanelNetworkCheck, checkedAt string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	res, err := tx.Exec(`
		INSERT INTO network_checks (target_id, status, rtt_ms, status_code, error_msg, checked_at)
		VALUES (?, ?, ?, ?, ?, ?)`,
		targetID, check.Status, check.RttMs, check.StatusCode, check.ErrorMsg, checkedAt,
	)
	if err != nil {
		return err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return err
	}
	check.ID = id
	check.TargetID = targetID
	check.CheckedAt = checkedAt
	res, err = tx.Exec(`
		UPDATE network_targets
		SET last_status = ?, last_check_at = ?, last_rtt_ms = ?, updated_at = datetime('now')
		WHERE id = ?`, check.Status, checkedAt, check.RttMs, targetID)
	if err != nil {
		return err
	}
	count, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if count == 0 {
		return sql.ErrNoRows
	}
	return tx.Commit()
}

const sqliteDlpPolicyColumns = `id, name, description, policy_type, action, scope, enabled, rules, created_at, updated_at`

func scanSQLiteDlpPolicy(scanner panelTicketScanner) (*PanelDlpPolicy, error) {
	var item PanelDlpPolicy
	var enabled sql.NullInt64
	err := scanner.Scan(
		&item.ID, &item.Name, &item.Description, &item.PolicyType, &item.Action, &item.Scope,
		&enabled, &item.Rules, &item.CreatedAt, &item.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	item.Enabled = !enabled.Valid || enabled.Int64 != 0
	if item.Rules == "" {
		item.Rules = "[]"
	}
	return &item, nil
}

func (s *sqlitePanelObserveStore) ListPanelDlpPolicies() ([]*PanelDlpPolicy, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rows, err := s.db.Query(`SELECT ` + sqliteDlpPolicyColumns + ` FROM dlp_policies ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]*PanelDlpPolicy, 0)
	for rows.Next() {
		item, err := scanSQLiteDlpPolicy(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

func (s *sqlitePanelObserveStore) GetPanelDlpPolicy(id int64) (*PanelDlpPolicy, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	item, err := scanSQLiteDlpPolicy(s.db.QueryRow(`SELECT `+sqliteDlpPolicyColumns+` FROM dlp_policies WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return item, err
}

func (s *sqlitePanelObserveStore) CreatePanelDlpPolicy(item *PanelDlpPolicy) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	enabled := 0
	if item.Enabled {
		enabled = 1
	}
	if item.Rules == "" {
		item.Rules = "[]"
	}
	res, err := s.db.Exec(`
		INSERT INTO dlp_policies (name, description, policy_type, action, scope, enabled, rules)
		VALUES (?, ?, ?, ?, ?, ?, ?)`,
		item.Name, item.Description, item.PolicyType, item.Action, item.Scope, enabled, item.Rules,
	)
	if err != nil {
		return err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return err
	}
	item.ID = id
	return nil
}

func (s *sqlitePanelObserveStore) UpdatePanelDlpPolicy(item *PanelDlpPolicy) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	enabled := 0
	if item.Enabled {
		enabled = 1
	}
	res, err := s.db.Exec(`
		UPDATE dlp_policies
		SET name = ?, description = ?, policy_type = ?, action = ?, scope = ?, enabled = ?, rules = ?,
			updated_at = datetime('now')
		WHERE id = ?`,
		item.Name, item.Description, item.PolicyType, item.Action, item.Scope, enabled, item.Rules, item.ID,
	)
	if err != nil {
		return err
	}
	count, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if count == 0 {
		return sql.ErrNoRows
	}
	return nil
}

func (s *sqlitePanelObserveStore) DeletePanelDlpPolicy(id int64) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	res, err := s.db.Exec(`DELETE FROM dlp_policies WHERE id = ?`, id)
	if err != nil {
		return false, err
	}
	count, err := res.RowsAffected()
	return count > 0, err
}

func (s *sqlitePanelObserveStore) InsertPanelDlpEvent(item *PanelDlpEvent) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if item.Details == "" {
		item.Details = "{}"
	}
	res, err := s.db.Exec(`
		INSERT INTO dlp_events (device_id, event_source, event_type, policy_id, policy_name, action, details)
		VALUES (?, ?, ?, ?, ?, ?, ?)`,
		item.DeviceID, item.EventSource, item.EventType, item.PolicyID, item.PolicyName, item.Action, item.Details,
	)
	if err != nil {
		return err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return err
	}
	item.ID = id
	return nil
}

func (s *sqlitePanelObserveStore) ListPanelDlpEvents(filter PanelDlpEventFilter) ([]*PanelDlpEvent, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	clauses := []string{"1=1"}
	args := make([]any, 0, 6)
	if filter.DeviceID != "" {
		clauses = append(clauses, "device_id = ?")
		args = append(args, filter.DeviceID)
	}
	if filter.EventSource != "" {
		clauses = append(clauses, "event_source = ?")
		args = append(args, filter.EventSource)
	}
	if filter.EventType != "" {
		clauses = append(clauses, "event_type = ?")
		args = append(args, filter.EventType)
	}
	if filter.From != "" {
		clauses = append(clauses, "created_at >= ?")
		args = append(args, filter.From)
	}
	if filter.To != "" {
		clauses = append(clauses, "created_at <= ?")
		args = append(args, filter.To)
	}
	query := `SELECT id, device_id, event_source, event_type, policy_id, policy_name, action, details, created_at
		FROM dlp_events WHERE ` + strings.Join(clauses, " AND ") + ` ORDER BY created_at DESC`
	if filter.Limit > 0 {
		query += ` LIMIT ?`
		args = append(args, filter.Limit)
	}
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanSQLiteDlpEvents(rows)
}

func scanSQLiteDlpEvents(rows *sql.Rows) ([]*PanelDlpEvent, error) {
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

func (s *sqlitePanelObserveStore) PanelDlpEventStats() (*PanelDlpStats, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var stats PanelDlpStats
	err := s.db.QueryRow(`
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

func (s *SQLiteDB) ListPanelNetworkTargets(filter PanelNetworkTargetFilter) ([]*PanelNetworkTarget, error) {
	return s.observe().ListPanelNetworkTargets(filter)
}
func (s *SQLiteDB) GetPanelNetworkTarget(id int64) (*PanelNetworkTarget, error) {
	return s.observe().GetPanelNetworkTarget(id)
}
func (s *SQLiteDB) CreatePanelNetworkTarget(item *PanelNetworkTarget) error {
	return s.observe().CreatePanelNetworkTarget(item)
}
func (s *SQLiteDB) UpdatePanelNetworkTarget(item *PanelNetworkTarget) error {
	return s.observe().UpdatePanelNetworkTarget(item)
}
func (s *SQLiteDB) DeletePanelNetworkTarget(id int64) (bool, error) {
	return s.observe().DeletePanelNetworkTarget(id)
}
func (s *SQLiteDB) ListPanelNetworkChecks(targetID int64, from, to string, limit int) ([]*PanelNetworkCheck, error) {
	return s.observe().ListPanelNetworkChecks(targetID, from, to, limit)
}
func (s *SQLiteDB) RecordPanelNetworkCheck(targetID int64, check *PanelNetworkCheck, checkedAt string) error {
	return s.observe().RecordPanelNetworkCheck(targetID, check, checkedAt)
}
func (s *SQLiteDB) ListPanelDlpPolicies() ([]*PanelDlpPolicy, error) {
	return s.observe().ListPanelDlpPolicies()
}
func (s *SQLiteDB) GetPanelDlpPolicy(id int64) (*PanelDlpPolicy, error) {
	return s.observe().GetPanelDlpPolicy(id)
}
func (s *SQLiteDB) CreatePanelDlpPolicy(item *PanelDlpPolicy) error {
	return s.observe().CreatePanelDlpPolicy(item)
}
func (s *SQLiteDB) UpdatePanelDlpPolicy(item *PanelDlpPolicy) error {
	return s.observe().UpdatePanelDlpPolicy(item)
}
func (s *SQLiteDB) DeletePanelDlpPolicy(id int64) (bool, error) {
	return s.observe().DeletePanelDlpPolicy(id)
}
func (s *SQLiteDB) InsertPanelDlpEvent(item *PanelDlpEvent) error {
	return s.observe().InsertPanelDlpEvent(item)
}
func (s *SQLiteDB) ListPanelDlpEvents(filter PanelDlpEventFilter) ([]*PanelDlpEvent, error) {
	return s.observe().ListPanelDlpEvents(filter)
}
func (s *SQLiteDB) PanelDlpEventStats() (*PanelDlpStats, error) {
	return s.observe().PanelDlpEventStats()
}
