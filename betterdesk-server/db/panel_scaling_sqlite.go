package db

import (
	"database/sql"
	"time"
)

func scanScalingRelaySQLite(row sqliteRowScanner) (*ScalingRelayNode, error) {
	n := &ScalingRelayNode{}
	var created, updated string
	if err := row.Scan(&n.ID, &n.Name, &n.Address, &n.Location, &n.MaxSessions, &n.MaxBandwidthMbps,
		&n.ConnectedDevices, &n.ActiveSessions, &n.BandwidthMbps, &n.CPU, &n.Memory, &n.Status,
		&created, &updated); err != nil {
		return nil, err
	}
	n.CreatedAt = parseFlexibleTime(created)
	n.UpdatedAt = parseFlexibleTime(updated)
	return n, nil
}

func (s *SQLiteDB) ListScalingRelays() ([]*ScalingRelayNode, error) {
	rows, err := s.db.Query(`SELECT ` + sqliteScalingRelayColumns + ` FROM scaling_relay_nodes ORDER BY created_at, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]*ScalingRelayNode, 0)
	for rows.Next() {
		n, err := scanScalingRelaySQLite(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

const sqliteScalingRelayColumns = `id, name, address, location, max_sessions, max_bandwidth_mbps,
	connected_devices, active_sessions, bandwidth_mbps, cpu, memory, status, created_at, updated_at`

func (s *SQLiteDB) GetScalingRelay(id string) (*ScalingRelayNode, error) {
	n, err := scanScalingRelaySQLite(s.db.QueryRow(
		`SELECT `+sqliteScalingRelayColumns+` FROM scaling_relay_nodes WHERE id = ?`, id))
	if err == sql.ErrNoRows {
		return nil, ErrScalingRelayNotFound
	}
	return n, err
}

func (s *SQLiteDB) CreateScalingRelay(n *ScalingRelayNode) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	var dup int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM scaling_relay_nodes WHERE address = ?`, n.Address).Scan(&dup); err != nil {
		return err
	}
	if dup > 0 {
		return ErrScalingRelayAddressExists
	}
	now := time.Now().UTC()
	n.CreatedAt, n.UpdatedAt = now, now
	n.ConnectedDevices, n.ActiveSessions, n.BandwidthMbps, n.CPU, n.Memory = 0, 0, 0, 0, 0
	n.Status = "unknown"
	_, err := s.db.Exec(`INSERT INTO scaling_relay_nodes (id, name, address, location, max_sessions, max_bandwidth_mbps,
		connected_devices, active_sessions, bandwidth_mbps, cpu, memory, status, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, 0, 0, 0, 0, 0, 'unknown', ?, ?)`,
		n.ID, n.Name, n.Address, n.Location, n.MaxSessions, n.MaxBandwidthMbps,
		now.Format(time.RFC3339), now.Format(time.RFC3339))
	return err
}

func (s *SQLiteDB) UpdateScalingRelay(n *ScalingRelayNode) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	var dup int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM scaling_relay_nodes WHERE address = ? AND id != ?`, n.Address, n.ID).Scan(&dup); err != nil {
		return err
	}
	if dup > 0 {
		return ErrScalingRelayAddressExists
	}
	now := time.Now().UTC()
	n.UpdatedAt = now
	n.ConnectedDevices, n.ActiveSessions, n.BandwidthMbps, n.CPU, n.Memory = 0, 0, 0, 0, 0
	n.Status = "unknown"
	res, err := s.db.Exec(`UPDATE scaling_relay_nodes SET name = ?, address = ?, location = ?, max_sessions = ?,
		max_bandwidth_mbps = ?, connected_devices = 0, active_sessions = 0, bandwidth_mbps = 0,
		cpu = 0, memory = 0, status = 'unknown', updated_at = ? WHERE id = ?`,
		n.Name, n.Address, n.Location, n.MaxSessions, n.MaxBandwidthMbps, now.Format(time.RFC3339), n.ID)
	if err != nil {
		return err
	}
	if rows, _ := res.RowsAffected(); rows == 0 {
		return ErrScalingRelayNotFound
	}
	return nil
}

func (s *SQLiteDB) DeleteScalingRelay(id string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	res, err := s.db.Exec(`DELETE FROM scaling_relay_nodes WHERE id = ?`, id)
	if err != nil {
		return false, err
	}
	rows, _ := res.RowsAffected()
	return rows > 0, nil
}

func (s *SQLiteDB) CountScalingRelays() (int, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM scaling_relay_nodes`).Scan(&n)
	return n, err
}

const sqliteScalingRuleColumns = `id, name, match_type, match_value, target_relay, fallback, priority, enabled, created_at, updated_at`

func scanScalingRuleSQLite(row sqliteRowScanner) (*ScalingAssignmentRule, error) {
	r := &ScalingAssignmentRule{}
	var enabled int
	var created, updated string
	if err := row.Scan(&r.ID, &r.Name, &r.MatchType, &r.MatchValue, &r.TargetRelay, &r.Fallback,
		&r.Priority, &enabled, &created, &updated); err != nil {
		return nil, err
	}
	r.Enabled = enabled != 0
	r.CreatedAt = parseFlexibleTime(created)
	r.UpdatedAt = parseFlexibleTime(updated)
	return r, nil
}

func (s *SQLiteDB) ListScalingRules() ([]*ScalingAssignmentRule, error) {
	rows, err := s.db.Query(`SELECT ` + sqliteScalingRuleColumns + ` FROM scaling_assignment_rules ORDER BY priority, created_at, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]*ScalingAssignmentRule, 0)
	for rows.Next() {
		r, err := scanScalingRuleSQLite(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *SQLiteDB) GetScalingRule(id string) (*ScalingAssignmentRule, error) {
	r, err := scanScalingRuleSQLite(s.db.QueryRow(
		`SELECT `+sqliteScalingRuleColumns+` FROM scaling_assignment_rules WHERE id = ?`, id))
	if err == sql.ErrNoRows {
		return nil, ErrScalingRuleNotFound
	}
	return r, err
}

func (s *SQLiteDB) CreateScalingRule(r *ScalingAssignmentRule) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now().UTC()
	r.CreatedAt, r.UpdatedAt = now, now
	enabled := 0
	if r.Enabled {
		enabled = 1
	}
	_, err := s.db.Exec(`INSERT INTO scaling_assignment_rules (id, name, match_type, match_value, target_relay, fallback, priority, enabled, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		r.ID, r.Name, r.MatchType, r.MatchValue, r.TargetRelay, r.Fallback, r.Priority, enabled,
		now.Format(time.RFC3339), now.Format(time.RFC3339))
	return err
}

func (s *SQLiteDB) UpdateScalingRule(r *ScalingAssignmentRule) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now().UTC()
	r.UpdatedAt = now
	enabled := 0
	if r.Enabled {
		enabled = 1
	}
	res, err := s.db.Exec(`UPDATE scaling_assignment_rules SET name = ?, match_type = ?, match_value = ?, target_relay = ?,
		fallback = ?, priority = ?, enabled = ?, updated_at = ? WHERE id = ?`,
		r.Name, r.MatchType, r.MatchValue, r.TargetRelay, r.Fallback, r.Priority, enabled, now.Format(time.RFC3339), r.ID)
	if err != nil {
		return err
	}
	if rows, _ := res.RowsAffected(); rows == 0 {
		return ErrScalingRuleNotFound
	}
	return nil
}

func (s *SQLiteDB) DeleteScalingRule(id string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	res, err := s.db.Exec(`DELETE FROM scaling_assignment_rules WHERE id = ?`, id)
	if err != nil {
		return false, err
	}
	rows, _ := res.RowsAffected()
	return rows > 0, nil
}

func (s *SQLiteDB) CountScalingRules() (int, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM scaling_assignment_rules`).Scan(&n)
	return n, err
}

var _ ScalingStore = (*SQLiteDB)(nil)
