package db

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

func (pg *PostgresDB) migrateWebhooks() error {
	statements := []string{
		webhookEndpointsDDLPostgres,
		webhookDeliveriesDDLPostgres,
		`CREATE INDEX IF NOT EXISTS idx_webhook_deliveries_due ON webhook_deliveries(status,next_attempt_at)`,
		`CREATE INDEX IF NOT EXISTS idx_webhook_deliveries_endpoint ON webhook_deliveries(endpoint_id,created_at)`,
		`CREATE INDEX IF NOT EXISTS idx_webhook_endpoints_company ON webhook_endpoints(company_guid)`,
	}
	for _, statement := range statements {
		if _, err := pg.pool.Exec(pg.ctx, statement); err != nil {
			return fmt.Errorf("db: postgres webhook migration failed: %w", err)
		}
	}
	return nil
}

func (pg *PostgresDB) EnsureWebhooksSchema() error { return pg.migrateWebhooks() }

func scanWebhookEndpointPG(row interface{ Scan(dest ...any) error }) (*WebhookEndpoint, error) {
	e := &WebhookEndpoint{}
	var eventsRaw []byte
	var enabled bool
	if err := row.Scan(&e.ID, &e.CompanyGUID, &e.Name, &e.URL, &e.Secret, &eventsRaw, &enabled,
		&e.ConsecutiveFail, &e.DisabledReason, &e.CreatedAt, &e.UpdatedAt, &e.LastSuccessAt, &e.LastFailureAt); err != nil {
		return nil, err
	}
	e.Enabled = enabled
	if len(eventsRaw) > 0 {
		if err := json.Unmarshal(eventsRaw, &e.Events); err != nil {
			e.Events = nil
		}
	}
	return e, nil
}

const webhookColsPG = `id, company_guid, name, url, secret, events, enabled, consecutive_failures, disabled_reason, created_at, updated_at, last_success_at, last_failure_at`

func (pg *PostgresDB) CreateWebhookEndpoint(e *WebhookEndpoint) error {
	events, err := json.Marshal(e.Events)
	if err != nil {
		return err
	}
	ctx, cancel := pg.opCtx()
	defer cancel()
	_, err = pg.pool.Exec(ctx, `INSERT INTO webhook_endpoints (`+webhookColsPG+`) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13)`,
		e.ID, e.CompanyGUID, e.Name, e.URL, e.Secret, string(events), e.Enabled, e.ConsecutiveFail,
		e.DisabledReason, e.CreatedAt, e.UpdatedAt, e.LastSuccessAt, e.LastFailureAt)
	if err != nil {
		return fmt.Errorf("db: create webhook endpoint: %w", err)
	}
	return nil
}

func (pg *PostgresDB) ListWebhookEndpoints() ([]*WebhookEndpoint, error) {
	ctx, cancel := pg.opCtx()
	defer cancel()
	rows, err := pg.pool.Query(ctx, `SELECT `+webhookColsPG+` FROM webhook_endpoints ORDER BY created_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*WebhookEndpoint
	for rows.Next() {
		e, err := scanWebhookEndpointPG(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func (pg *PostgresDB) GetWebhookEndpoint(id string) (*WebhookEndpoint, error) {
	ctx, cancel := pg.opCtx()
	defer cancel()
	e, err := scanWebhookEndpointPG(pg.pool.QueryRow(ctx, `SELECT `+webhookColsPG+` FROM webhook_endpoints WHERE id=$1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return e, err
}

func (pg *PostgresDB) UpdateWebhookEndpoint(e *WebhookEndpoint) error {
	events, err := json.Marshal(e.Events)
	if err != nil {
		return err
	}
	ctx, cancel := pg.opCtx()
	defer cancel()
	_, err = pg.pool.Exec(ctx, `UPDATE webhook_endpoints SET company_guid=$1, name=$2, url=$3, secret=$4, events=$5, enabled=$6,
		consecutive_failures=$7, disabled_reason=$8, updated_at=$9 WHERE id=$10`,
		e.CompanyGUID, e.Name, e.URL, e.Secret, string(events), e.Enabled, e.ConsecutiveFail,
		e.DisabledReason, e.UpdatedAt, e.ID)
	return err
}

func (pg *PostgresDB) DeleteWebhookEndpoint(id string) error {
	ctx, cancel := pg.opCtx()
	defer cancel()
	if _, err := pg.pool.Exec(ctx, `DELETE FROM webhook_deliveries WHERE endpoint_id=$1`, id); err != nil {
		return err
	}
	_, err := pg.pool.Exec(ctx, `DELETE FROM webhook_endpoints WHERE id=$1`, id)
	return err
}

func (pg *PostgresDB) InsertWebhookDelivery(d *WebhookDelivery) error {
	ctx, cancel := pg.opCtx()
	defer cancel()
	_, err := pg.pool.Exec(ctx, `INSERT INTO webhook_deliveries (id, endpoint_id, event_id, event, payload, status, attempts, next_attempt_at, last_error, response_code, created_at, delivered_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12)`,
		d.ID, d.EndpointID, d.EventID, d.Event, d.Payload, d.Status, d.Attempts, d.NextAt, d.LastError, d.ResponseCode, d.CreatedAt, d.DeliveredAt)
	return err
}

func (pg *PostgresDB) DueWebhookDeliveries(limit int) ([]*WebhookDelivery, error) {
	ctx, cancel := pg.opCtx()
	defer cancel()
	now := time.Now().UTC().Format(time.RFC3339)
	rows, err := pg.pool.Query(ctx, `UPDATE webhook_deliveries SET claimed_at = NOW()
		WHERE id IN (
			SELECT id FROM webhook_deliveries
			WHERE status='pending' AND next_attempt_at <= $1
			  AND (claimed_at IS NULL OR claimed_at < NOW() - INTERVAL '5 minutes')
			ORDER BY next_attempt_at ASC LIMIT $2 FOR UPDATE SKIP LOCKED
		)
		RETURNING id, endpoint_id, event_id, event, payload, status, attempts, next_attempt_at, last_error, response_code, created_at, delivered_at`, now, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*WebhookDelivery
	for rows.Next() {
		d := &WebhookDelivery{}
		if err := rows.Scan(&d.ID, &d.EndpointID, &d.EventID, &d.Event, &d.Payload, &d.Status, &d.Attempts,
			&d.NextAt, &d.LastError, &d.ResponseCode, &d.CreatedAt, &d.DeliveredAt); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

func (pg *PostgresDB) CompleteWebhookDelivery(d *WebhookDelivery) error {
	ctx, cancel := pg.opCtx()
	defer cancel()
	_, err := pg.pool.Exec(ctx, `UPDATE webhook_deliveries SET status=$1, attempts=$2, next_attempt_at=$3, last_error=$4, response_code=$5, delivered_at=$6, claimed_at=NULL WHERE id=$7`,
		d.Status, d.Attempts, d.NextAt, d.LastError, d.ResponseCode, d.DeliveredAt, d.ID)
	return err
}

func (pg *PostgresDB) ApplyWebhookOutcome(endpointID string, success bool, at string, maxFailures int) (bool, error) {
	ctx, cancel := pg.opCtx()
	defer cancel()
	if success {
		_, err := pg.pool.Exec(ctx, `UPDATE webhook_endpoints SET consecutive_failures=0, last_success_at=$1, updated_at=$1 WHERE id=$2`, at, endpointID)
		return false, err
	}
	var fails int
	if err := pg.pool.QueryRow(ctx, `SELECT consecutive_failures+1 FROM webhook_endpoints WHERE id=$1`, endpointID).Scan(&fails); err != nil {
		return false, err
	}
	disabled := maxFailures > 0 && fails >= maxFailures
	if disabled {
		_, err := pg.pool.Exec(ctx, `UPDATE webhook_endpoints SET consecutive_failures=$1, last_failure_at=$2, updated_at=$2, enabled=FALSE, disabled_reason='auto_disabled_failures' WHERE id=$3`,
			fails, at, endpointID)
		return disabled, err
	}
	_, err := pg.pool.Exec(ctx, `UPDATE webhook_endpoints SET consecutive_failures=$1, last_failure_at=$2, updated_at=$2 WHERE id=$3`,
		fails, at, endpointID)
	return disabled, err
}

func (pg *PostgresDB) RecentWebhookDeliveries(endpointID string, limit int) ([]*WebhookDelivery, error) {
	ctx, cancel := pg.opCtx()
	defer cancel()
	query := `SELECT id, endpoint_id, event_id, event, payload, status, attempts, next_attempt_at, last_error, response_code, created_at, delivered_at FROM webhook_deliveries`
	args := []any{}
	if endpointID != "" {
		query += ` WHERE endpoint_id=$1`
		args = append(args, endpointID)
	}
	query += ` ORDER BY created_at DESC LIMIT $` + fmt.Sprint(len(args)+1)
	args = append(args, limit)
	rows, err := pg.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*WebhookDelivery
	for rows.Next() {
		d := &WebhookDelivery{}
		if err := rows.Scan(&d.ID, &d.EndpointID, &d.EventID, &d.Event, &d.Payload, &d.Status, &d.Attempts,
			&d.NextAt, &d.LastError, &d.ResponseCode, &d.CreatedAt, &d.DeliveredAt); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

func (pg *PostgresDB) WebhookDeliveryCounts(endpointID string) (int64, int64, int64, error) {
	ctx, cancel := pg.opCtx()
	defer cancel()
	var pending, delivered, failed int64
	err := pg.pool.QueryRow(ctx, `SELECT
		COUNT(*) FILTER (WHERE status='pending'),
		COUNT(*) FILTER (WHERE status='delivered'),
		COUNT(*) FILTER (WHERE status IN ('failed','exhausted','skipped'))
		FROM webhook_deliveries WHERE endpoint_id=$1`, endpointID).Scan(&pending, &delivered, &failed)
	return pending, delivered, failed, err
}

// PruneWebhookDeliveries keeps the newest keepPerEndpoint rows per endpoint
// and deletes the rest (retention sweep; the worker calls it every pass).
func (pg *PostgresDB) PruneWebhookDeliveries(keepPerEndpoint int) (int64, error) {
	if keepPerEndpoint <= 0 {
		return 0, nil
	}
	ctx, cancel := pg.opCtx()
	defer cancel()
	tag, err := pg.pool.Exec(ctx, `DELETE FROM webhook_deliveries WHERE id IN (
		SELECT id FROM (
			SELECT id, ROW_NUMBER() OVER (PARTITION BY endpoint_id ORDER BY created_at DESC, id DESC) AS rn
			FROM webhook_deliveries
		) ranked WHERE rn > $1)`, keepPerEndpoint)
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}
