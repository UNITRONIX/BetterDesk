// db/webhooks.go — Webhooks v1 storage (panel/operator, company-scoped).
package db

// ConfigWebhooksAllowPrivateTargets opts the SSRF default-deny off for
// webhook sinks (loopback/private/link-local + plain http). Registry-catalogued
// bool in server_config; read per delivery attempt so changes apply live.
const ConfigWebhooksAllowPrivateTargets = "webhooks_allow_private_targets"

// WebhookEndpoint is a per-company outbound webhook target. Secret is never
// serialized into list responses (reveal-once on create/rotate).
type WebhookEndpoint struct {
	ID              string   `json:"id"`
	CompanyGUID     string   `json:"company_guid"`
	Name            string   `json:"name"`
	URL             string   `json:"url"`
	Secret          string   `json:"-"`
	Events          []string `json:"events"`
	Enabled         bool     `json:"enabled"`
	ConsecutiveFail int      `json:"consecutiveFailures"`
	DisabledReason  string   `json:"disabledReason,omitempty"`
	CreatedAt       string   `json:"createdAt"`
	UpdatedAt       string   `json:"updatedAt"`
	LastSuccessAt   string   `json:"lastSuccessAt,omitempty"`
	LastFailureAt   string   `json:"lastFailureAt,omitempty"`
}

// WebhookDelivery is one queued attempt set for one endpoint+event pair.
// Status: pending | delivered | failed (retryable, NextAttemptAt schedules it)
// | exhausted (retry budget spent) | skipped (endpoint removed/disabled).
type WebhookDelivery struct {
	ID           string `json:"id"`
	EndpointID   string `json:"endpointId"`
	EventID      string `json:"eventId"`
	Event        string `json:"event"`
	Payload      string `json:"payload"`
	Status       string `json:"status"`
	Attempts     int    `json:"attempts"`
	NextAt       string `json:"nextAttemptAt"`
	LastError    string `json:"lastError,omitempty"`
	ResponseCode int    `json:"responseCode,omitempty"`
	CreatedAt    string `json:"createdAt"`
	DeliveredAt  string `json:"deliveredAt,omitempty"`
}

// WebhookStore is implemented by both engines. Times travel as RFC3339 UTC
// strings, mirroring the ticket stores.
type WebhookStore interface {
	CreateWebhookEndpoint(e *WebhookEndpoint) error
	ListWebhookEndpoints() ([]*WebhookEndpoint, error)
	GetWebhookEndpoint(id string) (*WebhookEndpoint, error)
	UpdateWebhookEndpoint(e *WebhookEndpoint) error
	DeleteWebhookEndpoint(id string) error
	InsertWebhookDelivery(d *WebhookDelivery) error
	DueWebhookDeliveries(limit int) ([]*WebhookDelivery, error)
	CompleteWebhookDelivery(d *WebhookDelivery) error
	// ApplyWebhookOutcome records one attempt outcome and, when the endpoint
	// crosses the disable threshold, flips enabled=false with a reason.
	ApplyWebhookOutcome(endpointID string, success bool, at string, maxFailures int) (disabled bool, err error)
	RecentWebhookDeliveries(endpointID string, limit int) ([]*WebhookDelivery, error)
	WebhookDeliveryCounts(endpointID string) (pending int64, delivered int64, failed int64, err error)
	// PruneWebhookDeliveries keeps the newest keepPerEndpoint rows per endpoint
	// (created_at desc, id as tie-break) and deletes the rest, bounding table
	// growth. The delivery worker sweeps this on every pass.
	PruneWebhookDeliveries(keepPerEndpoint int) (int64, error)
}

const webhookEndpointsDDLSQLite = `CREATE TABLE IF NOT EXISTS webhook_endpoints (
	id TEXT PRIMARY KEY,
	company_guid TEXT NOT NULL DEFAULT '',
	name TEXT NOT NULL,
	url TEXT NOT NULL,
	secret TEXT NOT NULL,
	events TEXT NOT NULL DEFAULT '[]',
	enabled INTEGER NOT NULL DEFAULT 1,
	consecutive_failures INTEGER NOT NULL DEFAULT 0,
	disabled_reason TEXT NOT NULL DEFAULT '',
	created_at TEXT NOT NULL,
	updated_at TEXT NOT NULL,
	last_success_at TEXT NOT NULL DEFAULT '',
	last_failure_at TEXT NOT NULL DEFAULT ''
)`

const webhookDeliveriesDDLSQLite = `CREATE TABLE IF NOT EXISTS webhook_deliveries (
	id TEXT PRIMARY KEY,
	endpoint_id TEXT NOT NULL,
	event_id TEXT NOT NULL,
	event TEXT NOT NULL,
	payload TEXT NOT NULL,
	status TEXT NOT NULL DEFAULT 'pending',
	attempts INTEGER NOT NULL DEFAULT 0,
	next_attempt_at TEXT NOT NULL,
	last_error TEXT NOT NULL DEFAULT '',
	response_code INTEGER NOT NULL DEFAULT 0,
	created_at TEXT NOT NULL,
	delivered_at TEXT NOT NULL DEFAULT ''
)`

const webhookEndpointsDDLPostgres = `CREATE TABLE IF NOT EXISTS webhook_endpoints (
	id TEXT PRIMARY KEY,
	company_guid TEXT NOT NULL DEFAULT '',
	name TEXT NOT NULL,
	url TEXT NOT NULL,
	secret TEXT NOT NULL,
	events JSONB NOT NULL DEFAULT '[]',
	enabled BOOLEAN NOT NULL DEFAULT TRUE,
	consecutive_failures INTEGER NOT NULL DEFAULT 0,
	disabled_reason TEXT NOT NULL DEFAULT '',
	created_at TEXT NOT NULL,
	updated_at TEXT NOT NULL,
	last_success_at TEXT NOT NULL DEFAULT '',
	last_failure_at TEXT NOT NULL DEFAULT ''
)`

const webhookDeliveriesDDLPostgres = `CREATE TABLE IF NOT EXISTS webhook_deliveries (
	id TEXT PRIMARY KEY,
	endpoint_id TEXT NOT NULL,
	event_id TEXT NOT NULL,
	event TEXT NOT NULL,
	payload TEXT NOT NULL,
	status TEXT NOT NULL DEFAULT 'pending',
	attempts INTEGER NOT NULL DEFAULT 0,
	next_attempt_at TEXT NOT NULL,
	last_error TEXT NOT NULL DEFAULT '',
	response_code INTEGER NOT NULL DEFAULT 0,
	created_at TEXT NOT NULL,
	delivered_at TEXT NOT NULL DEFAULT ''
)`
