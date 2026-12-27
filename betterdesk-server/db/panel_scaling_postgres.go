package db

import (
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

const scalingRelayColumns = `id, name, address, location, max_sessions, max_bandwidth_mbps,
	connected_devices, active_sessions, bandwidth_mbps, cpu, memory, status, created_at, updated_at`

func scanScalingRelayPG(row pgx.Row) (*ScalingRelayNode, error) {
	n := &ScalingRelayNode{}
	if err := row.Scan(&n.ID, &n.Name, &n.Address, &n.Location, &n.MaxSessions, &n.MaxBandwidthMbps,
		&n.ConnectedDevices, &n.ActiveSessions, &n.BandwidthMbps, &n.CPU, &n.Memory, &n.Status,
		&n.CreatedAt, &n.UpdatedAt); err != nil {
		return nil, err
	}
	return n, nil
}

func (pg *PostgresDB) ListScalingRelays() ([]*ScalingRelayNode, error) {
	rows, err := pg.pool.Query(pg.ctx, `SELECT `+scalingRelayColumns+` FROM scaling_relay_nodes ORDER BY created_at, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]*ScalingRelayNode, 0)
	for rows.Next() {
		n, err := scanScalingRelayPG(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

func (pg *PostgresDB) GetScalingRelay(id string) (*ScalingRelayNode, error) {
	n, err := scanScalingRelayPG(pg.pool.QueryRow(pg.ctx,
		`SELECT `+scalingRelayColumns+` FROM scaling_relay_nodes WHERE id = $1`, id))
	if err == pgx.ErrNoRows {
		return nil, ErrScalingRelayNotFound
	}
	return n, err
}

func (pg *PostgresDB) CreateScalingRelay(n *ScalingRelayNode) error {
	now := time.Now().UTC()
	n.CreatedAt, n.UpdatedAt = now, now
	tag, err := pg.pool.Exec(pg.ctx,
		`INSERT INTO scaling_relay_nodes (id, name, address, location, max_sessions, max_bandwidth_mbps,
			connected_devices, active_sessions, bandwidth_mbps, cpu, memory, status, created_at, updated_at)
		 VALUES ($1,$2,$3,$4,$5,$6,0,0,0,0,0,'unknown',$7,$8)
		 ON CONFLICT (address) DO NOTHING`,
		n.ID, n.Name, n.Address, n.Location, n.MaxSessions, n.MaxBandwidthMbps, now, now)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrScalingRelayAddressExists
	}
	return nil
}

func (pg *PostgresDB) UpdateScalingRelay(n *ScalingRelayNode) error {
	var dup int
	if err := pg.pool.QueryRow(pg.ctx,
		`SELECT COUNT(*) FROM scaling_relay_nodes WHERE address = $1 AND id <> $2`, n.Address, n.ID).Scan(&dup); err != nil {
		return err
	}
	if dup > 0 {
		return ErrScalingRelayAddressExists
	}
	now := time.Now().UTC()
	n.UpdatedAt = now
	n.ConnectedDevices, n.ActiveSessions, n.BandwidthMbps, n.CPU, n.Memory = 0, 0, 0, 0, 0
	n.Status = "unknown"
	tag, err := pg.pool.Exec(pg.ctx,
		`UPDATE scaling_relay_nodes SET name=$2, address=$3, location=$4, max_sessions=$5,
			max_bandwidth_mbps=$6, connected_devices=0, active_sessions=0, bandwidth_mbps=0,
			cpu=0, memory=0, status='unknown', updated_at=$7 WHERE id=$1`,
		n.ID, n.Name, n.Address, n.Location, n.MaxSessions, n.MaxBandwidthMbps, now)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrScalingRelayNotFound
	}
	return nil
}

func (pg *PostgresDB) DeleteScalingRelay(id string) (bool, error) {
	tag, err := pg.pool.Exec(pg.ctx, `DELETE FROM scaling_relay_nodes WHERE id = $1`, id)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() > 0, nil
}

func (pg *PostgresDB) CountScalingRelays() (int, error) {
	var n int
	err := pg.pool.QueryRow(pg.ctx, `SELECT COUNT(*) FROM scaling_relay_nodes`).Scan(&n)
	return n, err
}

const scalingRuleColumns = `id, name, match_type, match_value, target_relay, fallback, priority, enabled, created_at, updated_at`

func scanScalingRulePG(row pgx.Row) (*ScalingAssignmentRule, error) {
	r := &ScalingAssignmentRule{}
	if err := row.Scan(&r.ID, &r.Name, &r.MatchType, &r.MatchValue, &r.TargetRelay, &r.Fallback,
		&r.Priority, &r.Enabled, &r.CreatedAt, &r.UpdatedAt); err != nil {
		return nil, err
	}
	return r, nil
}

func (pg *PostgresDB) ListScalingRules() ([]*ScalingAssignmentRule, error) {
	rows, err := pg.pool.Query(pg.ctx, `SELECT `+scalingRuleColumns+` FROM scaling_assignment_rules ORDER BY priority, created_at, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]*ScalingAssignmentRule, 0)
	for rows.Next() {
		r, err := scanScalingRulePG(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (pg *PostgresDB) GetScalingRule(id string) (*ScalingAssignmentRule, error) {
	r, err := scanScalingRulePG(pg.pool.QueryRow(pg.ctx,
		`SELECT `+scalingRuleColumns+` FROM scaling_assignment_rules WHERE id = $1`, id))
	if err == pgx.ErrNoRows {
		return nil, ErrScalingRuleNotFound
	}
	return r, err
}

func (pg *PostgresDB) CreateScalingRule(r *ScalingAssignmentRule) error {
	now := time.Now().UTC()
	r.CreatedAt, r.UpdatedAt = now, now
	_, err := pg.pool.Exec(pg.ctx,
		`INSERT INTO scaling_assignment_rules (id, name, match_type, match_value, target_relay, fallback, priority, enabled, created_at, updated_at)
		 VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)`,
		r.ID, r.Name, r.MatchType, r.MatchValue, r.TargetRelay, r.Fallback, r.Priority, r.Enabled, now, now)
	if err != nil {
		return fmt.Errorf("create scaling rule: %w", err)
	}
	return nil
}

func (pg *PostgresDB) UpdateScalingRule(r *ScalingAssignmentRule) error {
	now := time.Now().UTC()
	r.UpdatedAt = now
	tag, err := pg.pool.Exec(pg.ctx,
		`UPDATE scaling_assignment_rules SET name=$2, match_type=$3, match_value=$4, target_relay=$5,
			fallback=$6, priority=$7, enabled=$8, updated_at=$9 WHERE id=$1`,
		r.ID, r.Name, r.MatchType, r.MatchValue, r.TargetRelay, r.Fallback, r.Priority, r.Enabled, now)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrScalingRuleNotFound
	}
	return nil
}

func (pg *PostgresDB) DeleteScalingRule(id string) (bool, error) {
	tag, err := pg.pool.Exec(pg.ctx, `DELETE FROM scaling_assignment_rules WHERE id = $1`, id)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() > 0, nil
}

func (pg *PostgresDB) CountScalingRules() (int, error) {
	var n int
	err := pg.pool.QueryRow(pg.ctx, `SELECT COUNT(*) FROM scaling_assignment_rules`).Scan(&n)
	return n, err
}

var _ ScalingStore = (*PostgresDB)(nil)
