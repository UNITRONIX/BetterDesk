package db

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
)

// sqliteWebhookStore implements WebhookStore on the SQLite handle.
type sqliteWebhookStore struct {
	db *sql.DB
	mu *sync.RWMutex
}

func migrateSQLiteWebhooks(database *sql.DB) error {
	statements := []string{
		webhookEndpointsDDLSQLite,
		webhookDeliveriesDDLSQLite,
		`CREATE INDEX IF NOT EXISTS idx_webhook_deliveries_due ON webhook_deliveries(status,next_attempt_at)`,
		`CREATE INDEX IF NOT EXISTS idx_webhook_deliveries_endpoint ON webhook_deliveries(endpoint_id,created_at)`,
		`CREATE INDEX IF NOT EXISTS idx_webhook_endpoints_company ON webhook_endpoints(company_guid)`,
	}
	for _, statement := range statements {
		if _, err := database.Exec(statement); err != nil {
			return fmt.Errorf("db: SQLite webhook migration failed: %w\nStatement: %s", err, statement)
		}
	}
	return nil
}

func (s *SQLiteDB) EnsureWebhooksSchema() error { return migrateSQLiteWebhooks(s.db) }

const webhookCols = `id, company_guid, name, url, secret, events, enabled, consecutive_failures, disabled_reason, created_at, updated_at, last_success_at, last_failure_at`

func scanWebhookEndpoint(row scanner) (*WebhookEndpoint, error) {
	e := &WebhookEndpoint{}
	var eventsRaw string
	var enabled int
	if err := row.Scan(&e.ID, &e.CompanyGUID, &e.Name, &e.URL, &e.Secret, &eventsRaw, &enabled,
		&e.ConsecutiveFail, &e.DisabledReason, &e.CreatedAt, &e.UpdatedAt, &e.LastSuccessAt, &e.LastFailureAt); err != nil {
		return nil, err
	}
	e.Enabled = enabled != 0
	if eventsRaw != "" {
		if err := json.Unmarshal([]byte(eventsRaw), &e.Events); err != nil {
			e.Events = nil
		}
	}
	return e, nil
}

func (w *sqliteWebhookStore) CreateWebhookEndpoint(e *WebhookEndpoint) error {
	events, err := json.Marshal(e.Events)
	if err != nil {
		return err
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	_, err = w.db.Exec(`INSERT INTO webhook_endpoints (`+webhookCols+`) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		e.ID, e.CompanyGUID, e.Name, e.URL, e.Secret, string(events), e.Enabled, e.ConsecutiveFail,
		e.DisabledReason, e.CreatedAt, e.UpdatedAt, e.LastSuccessAt, e.LastFailureAt)
	if err != nil {
		return fmt.Errorf("db: create webhook endpoint: %w", err)
	}
	return nil
}

func (w *sqliteWebhookStore) ListWebhookEndpoints() ([]*WebhookEndpoint, error) {
	w.mu.RLock()
	defer w.mu.RUnlock()
	rows, err := w.db.Query(`SELECT ` + webhookCols + ` FROM webhook_endpoints ORDER BY created_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*WebhookEndpoint
	for rows.Next() {
		e, err := scanWebhookEndpoint(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func (w *sqliteWebhookStore) GetWebhookEndpoint(id string) (*WebhookEndpoint, error) {
	w.mu.RLock()
	defer w.mu.RUnlock()
	row := w.db.QueryRow(`SELECT `+webhookCols+` FROM webhook_endpoints WHERE id = ?`, id)
	e, err := scanWebhookEndpoint(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return e, err
}

func (w *sqliteWebhookStore) UpdateWebhookEndpoint(e *WebhookEndpoint) error {
	events, err := json.Marshal(e.Events)
	if err != nil {
		return err
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	_, err = w.db.Exec(`UPDATE webhook_endpoints SET company_guid=?, name=?, url=?, secret=?, events=?, enabled=?,
		consecutive_failures=?, disabled_reason=?, updated_at=? WHERE id=?`,
		e.CompanyGUID, e.Name, e.URL, e.Secret, string(events), e.Enabled, e.ConsecutiveFail,
		e.DisabledReason, e.UpdatedAt, e.ID)
	return err
}

func (w *sqliteWebhookStore) DeleteWebhookEndpoint(id string) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if _, err := w.db.Exec(`DELETE FROM webhook_deliveries WHERE endpoint_id=?`, id); err != nil {
		return err
	}
	_, err := w.db.Exec(`DELETE FROM webhook_endpoints WHERE id=?`, id)
	return err
}

func (w *sqliteWebhookStore) InsertWebhookDelivery(d *WebhookDelivery) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	_, err := w.db.Exec(`INSERT INTO webhook_deliveries (id, endpoint_id, event_id, event, payload, status, attempts, next_attempt_at, last_error, response_code, created_at, delivered_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?)`,
		d.ID, d.EndpointID, d.EventID, d.Event, d.Payload, d.Status, d.Attempts, d.NextAt, d.LastError, d.ResponseCode, d.CreatedAt, d.DeliveredAt)
	return err
}

func (w *sqliteWebhookStore) DueWebhookDeliveries(limit int) ([]*WebhookDelivery, error) {
	w.mu.RLock()
	defer w.mu.RUnlock()
	rows, err := w.db.Query(`SELECT id, endpoint_id, event_id, event, payload, status, attempts, next_attempt_at, last_error, response_code, created_at, delivered_at
		FROM webhook_deliveries WHERE status='pending' AND next_attempt_at <= strftime('%Y-%m-%dT%H:%M:%SZ','now') ORDER BY next_attempt_at ASC LIMIT ?`, limit)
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

func (w *sqliteWebhookStore) CompleteWebhookDelivery(d *WebhookDelivery) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	_, err := w.db.Exec(`UPDATE webhook_deliveries SET status=?, attempts=?, next_attempt_at=?, last_error=?, response_code=?, delivered_at=? WHERE id=?`,
		d.Status, d.Attempts, d.NextAt, d.LastError, d.ResponseCode, d.DeliveredAt, d.ID)
	return err
}

func (w *sqliteWebhookStore) ApplyWebhookOutcome(endpointID string, success bool, at string, maxFailures int) (bool, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if success {
		_, err := w.db.Exec(`UPDATE webhook_endpoints SET consecutive_failures=0, last_success_at=?, updated_at=? WHERE id=?`, at, at, endpointID)
		return false, err
	}
	var fails int
	err := w.db.QueryRow(`SELECT consecutive_failures+1 FROM webhook_endpoints WHERE id=?`, endpointID).Scan(&fails)
	if err != nil {
		return false, err
	}
	disabled := maxFailures > 0 && fails >= maxFailures
	if disabled {
		_, err = w.db.Exec(`UPDATE webhook_endpoints SET consecutive_failures=?, last_failure_at=?, updated_at=?, enabled=0, disabled_reason='auto_disabled_failures' WHERE id=?`,
			fails, at, at, endpointID)
	} else {
		_, err = w.db.Exec(`UPDATE webhook_endpoints SET consecutive_failures=?, last_failure_at=?, updated_at=? WHERE id=?`,
			fails, at, at, endpointID)
	}
	return disabled, err
}

func (w *sqliteWebhookStore) RecentWebhookDeliveries(endpointID string, limit int) ([]*WebhookDelivery, error) {
	w.mu.RLock()
	defer w.mu.RUnlock()
	query := `SELECT id, endpoint_id, event_id, event, payload, status, attempts, next_attempt_at, last_error, response_code, created_at, delivered_at
		FROM webhook_deliveries`
	args := []any{}
	if endpointID != "" {
		query += ` WHERE endpoint_id=?`
		args = append(args, endpointID)
	}
	query += ` ORDER BY created_at DESC LIMIT ?`
	args = append(args, limit)
	rows, err := w.db.Query(query, args...)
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

func (w *sqliteWebhookStore) WebhookDeliveryCounts(endpointID string) (int64, int64, int64, error) {
	w.mu.RLock()
	defer w.mu.RUnlock()
	var pending, delivered, failed int64
	err := w.db.QueryRow(`SELECT
		COALESCE(SUM(CASE WHEN status='pending' THEN 1 ELSE 0 END),0),
		COALESCE(SUM(CASE WHEN status='delivered' THEN 1 ELSE 0 END),0),
		COALESCE(SUM(CASE WHEN status IN ('failed','exhausted','skipped') THEN 1 ELSE 0 END),0)
		FROM webhook_deliveries WHERE endpoint_id=?`, endpointID).Scan(&pending, &delivered, &failed)
	return pending, delivered, failed, err
}

// PruneWebhookDeliveries keeps the newest keepPerEndpoint rows per endpoint
// and deletes the rest (retention sweep; the worker calls it every pass).
func (w *sqliteWebhookStore) PruneWebhookDeliveries(keepPerEndpoint int) (int64, error) {
	if keepPerEndpoint <= 0 {
		return 0, nil
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	res, err := w.db.Exec(`DELETE FROM webhook_deliveries WHERE id IN (
		SELECT id FROM (
			SELECT id, ROW_NUMBER() OVER (PARTITION BY endpoint_id ORDER BY created_at DESC, id DESC) AS rn
			FROM webhook_deliveries
		) ranked WHERE rn > ?)`, keepPerEndpoint)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// *SQLiteDB surfacing (mirrors the ticket store forwarding wrappers).
func (s *SQLiteDB) CreateWebhookEndpoint(e *WebhookEndpoint) error {
	return (&sqliteWebhookStore{db: s.db, mu: &s.mu}).CreateWebhookEndpoint(e)
}
func (s *SQLiteDB) ListWebhookEndpoints() ([]*WebhookEndpoint, error) {
	return (&sqliteWebhookStore{db: s.db, mu: &s.mu}).ListWebhookEndpoints()
}
func (s *SQLiteDB) GetWebhookEndpoint(id string) (*WebhookEndpoint, error) {
	return (&sqliteWebhookStore{db: s.db, mu: &s.mu}).GetWebhookEndpoint(id)
}
func (s *SQLiteDB) UpdateWebhookEndpoint(e *WebhookEndpoint) error {
	return (&sqliteWebhookStore{db: s.db, mu: &s.mu}).UpdateWebhookEndpoint(e)
}
func (s *SQLiteDB) DeleteWebhookEndpoint(id string) error {
	return (&sqliteWebhookStore{db: s.db, mu: &s.mu}).DeleteWebhookEndpoint(id)
}
func (s *SQLiteDB) InsertWebhookDelivery(d *WebhookDelivery) error {
	return (&sqliteWebhookStore{db: s.db, mu: &s.mu}).InsertWebhookDelivery(d)
}
func (s *SQLiteDB) DueWebhookDeliveries(limit int) ([]*WebhookDelivery, error) {
	return (&sqliteWebhookStore{db: s.db, mu: &s.mu}).DueWebhookDeliveries(limit)
}
func (s *SQLiteDB) CompleteWebhookDelivery(d *WebhookDelivery) error {
	return (&sqliteWebhookStore{db: s.db, mu: &s.mu}).CompleteWebhookDelivery(d)
}
func (s *SQLiteDB) ApplyWebhookOutcome(endpointID string, success bool, at string, maxFailures int) (bool, error) {
	return (&sqliteWebhookStore{db: s.db, mu: &s.mu}).ApplyWebhookOutcome(endpointID, success, at, maxFailures)
}
func (s *SQLiteDB) RecentWebhookDeliveries(endpointID string, limit int) ([]*WebhookDelivery, error) {
	return (&sqliteWebhookStore{db: s.db, mu: &s.mu}).RecentWebhookDeliveries(endpointID, limit)
}
func (s *SQLiteDB) WebhookDeliveryCounts(endpointID string) (int64, int64, int64, error) {
	return (&sqliteWebhookStore{db: s.db, mu: &s.mu}).WebhookDeliveryCounts(endpointID)
}
func (s *SQLiteDB) PruneWebhookDeliveries(keepPerEndpoint int) (int64, error) {
	return (&sqliteWebhookStore{db: s.db, mu: &s.mu}).PruneWebhookDeliveries(keepPerEndpoint)
}
