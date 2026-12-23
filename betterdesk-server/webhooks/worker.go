package webhooks

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/unitronix/betterdesk-server/db"
)

// Store is the persistence subset the worker needs (satisfied by *db.SQLiteDB
// and *db.PostgresDB).
type Store interface {
	ListWebhookEndpoints() ([]*db.WebhookEndpoint, error)
	GetWebhookEndpoint(id string) (*db.WebhookEndpoint, error)
	InsertWebhookDelivery(d *db.WebhookDelivery) error
	DueWebhookDeliveries(limit int) ([]*db.WebhookDelivery, error)
	CompleteWebhookDelivery(d *db.WebhookDelivery) error
	ApplyWebhookOutcome(endpointID string, success bool, at string, maxFailures int) (bool, error)
	// PruneWebhookDeliveries keeps at most keepPerEndpoint delivery rows per
	// endpoint (newest first) and deletes the rest; it bounds table growth.
	PruneWebhookDeliveries(keepPerEndpoint int) (int64, error)
}

// DefaultRetainDeliveries is the per-endpoint delivery history cap the worker
// enforces on every pass (documented in docs/features/WEBHOOKS.md §5).
const DefaultRetainDeliveries = 500

// BackoffSchedule is the v1 retry cadence between attempts; the first attempt
// happens immediately on queue time. Total attempts = len+1, after which the
// delivery is marked exhausted.
var BackoffSchedule = []time.Duration{1 * time.Minute, 5 * time.Minute, 15 * time.Minute, time.Hour, 6 * time.Hour}

// MaxConsecutiveFailures disables an endpoint after this many failed attempts
// across deliveries (v1 policy; the panel shows disabled_reason).
const MaxConsecutiveFailures = 20

// Worker turns queued deliveries into signed HTTP POSTs.
type Worker struct {
	Store        Store
	AllowPrivate func() bool
	Interval     time.Duration
	BatchSize    int
	Timeout      time.Duration
	Now          func() time.Time
	Logf         func(format string, args ...any)
	// RetainDeliveries caps the delivery history kept per endpoint; the sweep
	// runs on every ProcessOnce pass. Zero or negative selects DefaultRetainDeliveries.
	RetainDeliveries int
}

func NewWorker(store Store, allowPrivate func() bool) *Worker {
	return &Worker{
		Store:        store,
		AllowPrivate: allowPrivate,
		Interval:     5 * time.Second,
		BatchSize:    25,
		Timeout:      15 * time.Second,
		Now:          func() time.Time { return time.Now().UTC() },
		Logf:         func(f string, a ...any) { log.Printf("[webhooks] "+f, a...) },
	}
}

func (w *Worker) clock() time.Time {
	if w.Now != nil {
		return w.Now()
	}
	return time.Now().UTC()
}

func (w *Worker) logger() func(string, ...any) {
	if w.Logf != nil {
		return w.Logf
	}
	return func(string, ...any) {}
}

func (w *Worker) timeout() time.Duration {
	if w.Timeout <= 0 {
		return 15 * time.Second
	}
	return w.Timeout
}

// eventCompany extracts the company scope of an event. Bus payloads are
// string-keyed objects; company_guid is present on ticket and organization
// events and absent on device/session traffic.
func eventCompany(data any) string {
	switch m := data.(type) {
	case map[string]string:
		return strings.TrimSpace(m["company_guid"])
	case map[string]any:
		if v, ok := m["company_guid"].(string); ok {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

// deliveryAllowed applies the scoping rule from docs/features/WEBHOOKS.md §1:
// an endpoint bound to a company receives only events tagged with that
// company, platform endpoints (empty CompanyGUID) receive everything, and
// untagged events never reach company-scoped endpoints — one org can neither
// see another's events nor receive the platform's untagged chatter.
func deliveryAllowed(e *db.WebhookEndpoint, company string) bool {
	if e.CompanyGUID == "" {
		return true
	}
	return company != "" && company == e.CompanyGUID
}

// QueueEvent snapshots one event and enqueues a delivery row per enabled
// endpoint subscribed to that event type and allowed to see its company.
// The same event id is shared across endpoints (each still gets its own
// signature). Returns the row count.
func (w *Worker) QueueEvent(event string, data any) (int, error) {
	if !ValidEvent(event) && event != EventTest {
		return 0, errors.New("unknown webhook event " + event)
	}
	p, body, err := NewPayload(event, data, w.clock())
	if err != nil {
		return 0, err
	}
	endpoints, err := w.Store.ListWebhookEndpoints()
	if err != nil {
		return 0, err
	}
	company := eventCompany(data)
	now := w.clock()
	queued := 0
	for _, e := range endpoints {
		if !e.Enabled || !subscribes(e.Events, event) {
			continue
		}
		if !deliveryAllowed(e, company) {
			continue
		}
		d := &db.WebhookDelivery{
			ID:         "dlv_" + p.ID + "_" + e.ID,
			EndpointID: e.ID,
			EventID:    p.ID,
			Event:      event,
			Payload:    string(body),
			Status:     "pending",
			NextAt:     now.Format(time.RFC3339),
			CreatedAt:  now.Format(time.RFC3339),
		}
		if err := w.Store.InsertWebhookDelivery(d); err != nil {
			return queued, err
		}
		queued++
	}
	return queued, nil
}

// EventTest is the synthetic event used by the panel "send test" button; it is
// not part of the selectable catalog.
const EventTest = "webhook.test"

// DeliverNow performs a single signed POST for test pings (no queue row).
func (w *Worker) DeliverNow(ctx context.Context, e *db.WebhookEndpoint) (int, string, error) {
	_, body, err := NewPayload(EventTest, map[string]string{"message": "BetterDesk webhook test ping", "endpoint": e.ID}, w.clock())
	if err != nil {
		return 0, "", err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return w.attempt(ctx, e, body)
}

// attempt validates the target, then posts the body with a per-attempt client
// that pins the validated addresses at dial time (closing the DNS-rebinding
// window between validation and connect) and re-validates every redirect hop
// before the signed request is sent to it.
func (w *Worker) attempt(ctx context.Context, e *db.WebhookEndpoint, body []byte) (int, string, error) {
	allowP := w.AllowPrivate != nil && w.AllowPrivate()
	u, ips, err := ValidateTargetURL(e.URL, allowP)
	if err != nil {
		return 0, "", errors.New("target refused: " + err.Error())
	}
	pinned := map[string][]string{}
	if host := u.Hostname(); len(ips) > 0 {
		lits := make([]string, 0, len(ips))
		for _, ip := range ips {
			lits = append(lits, ip.String())
		}
		pinned[host] = lits
	}
	client := newAttemptClient(w.timeout(), allowP, pinned)
	defer client.CloseIdleConnections()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, e.URL, bytes.NewReader(body))
	if err != nil {
		return 0, "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "BetterDesk-Webhooks/1")
	req.Header.Set(SignatureHeader, Sign(e.Secret, body, w.clock()))
	resp, err := client.Do(req)
	if err != nil {
		return 0, "", err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	return resp.StatusCode, resp.Status, nil
}

// Run processes due deliveries on a ticker until ctx ends.
func (w *Worker) Run(ctx context.Context) {
	interval := w.Interval
	if interval <= 0 {
		interval = 5 * time.Second
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			w.ProcessOnce(ctx)
		}
	}
}

// ProcessOnce runs one worker pass (exported for tests): the retention sweep
// bounds webhook_deliveries growth, then due deliveries are processed.
func (w *Worker) ProcessOnce(ctx context.Context) int {
	keep := w.RetainDeliveries
	if keep <= 0 {
		keep = DefaultRetainDeliveries
	}
	if pruned, err := w.Store.PruneWebhookDeliveries(keep); err != nil {
		w.logger()("prune deliveries: %v", err)
	} else if pruned > 0 {
		w.logger()("pruned %d delivery rows beyond %d per endpoint", pruned, keep)
	}
	due, err := w.Store.DueWebhookDeliveries(w.BatchSize)
	if err != nil {
		w.logger()("due deliveries: %v", err)
		return 0
	}
	handled := 0
	for _, d := range due {
		if ctx.Err() != nil {
			return handled
		}
		w.process(ctx, d)
		handled++
	}
	return handled
}

func (w *Worker) process(ctx context.Context, d *db.WebhookDelivery) {
	endpoint, err := w.Store.GetWebhookEndpoint(d.EndpointID)
	if err != nil {
		w.logger()("endpoint lookup %s: %v", d.EndpointID, err)
		return
	}
	now := w.clock()
	if endpoint == nil {
		d.Status = "skipped"
		d.LastError = "endpoint deleted"
		d.NextAt = now.Format(time.RFC3339)
		_ = w.Store.CompleteWebhookDelivery(d)
		return
	}
	if !endpoint.Enabled {
		d.Status = "skipped"
		d.LastError = "endpoint disabled"
		_ = w.Store.CompleteWebhookDelivery(d)
		return
	}
	code, _, err := w.attempt(ctx, endpoint, []byte(d.Payload))
	d.Attempts++
	d.ResponseCode = code
	if err != nil {
		d.LastError = truncate(err.Error(), 300)
	} else if code >= 200 && code < 300 {
		d.Status = "delivered"
		d.DeliveredAt = now.Format(time.RFC3339)
		d.LastError = ""
		if cerr := w.Store.CompleteWebhookDelivery(d); cerr != nil {
			w.logger()("complete %s: %v", d.ID, cerr)
		}
		if _, aerr := w.Store.ApplyWebhookOutcome(endpoint.ID, true, now.Format(time.RFC3339), MaxConsecutiveFailures); aerr != nil {
			w.logger()("outcome %s: %v", endpoint.ID, aerr)
		}
		return
	}
	// Failure path: retry with backoff until the budget is spent.
	maxAttempts := len(BackoffSchedule) + 1
	if d.Attempts >= maxAttempts {
		d.Status = "exhausted"
		d.NextAt = now.Format(time.RFC3339)
	} else {
		d.Status = "pending"
		d.NextAt = now.Add(BackoffSchedule[d.Attempts-1]).Format(time.RFC3339)
	}
	if cerr := w.Store.CompleteWebhookDelivery(d); cerr != nil {
		w.logger()("complete %s: %v", d.ID, cerr)
	}
	if disabled, aerr := w.Store.ApplyWebhookOutcome(endpoint.ID, false, now.Format(time.RFC3339), MaxConsecutiveFailures); aerr == nil && disabled {
		w.logger()("endpoint %s auto-disabled after repeated failures", endpoint.ID)
	}
}

func subscribes(events []string, event string) bool {
	for _, e := range events {
		if e == event {
			return true
		}
	}
	return false
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}
