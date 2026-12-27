package api

// Webhooks v1 panel surface (settings → webhooks). Operator-grade CRUD over
// per-company outbound webhook endpoints plus delivery status and test pings.
// All routes are ClassPanel/AudOperator with perm:server.config; CSRF and
// session auth are enforced by the panel middleware chain. Mutations are
// audited as webhook_changed. Secrets are reveal-once: the store returns them
// but list/get views serialize without the secret (db.WebhookEndpoint.Secret
// is json:"-").

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/unitronix/betterdesk-server/audit"
	"github.com/unitronix/betterdesk-server/auth"
	"github.com/unitronix/betterdesk-server/db"
	"github.com/unitronix/betterdesk-server/routereg"
	"github.com/unitronix/betterdesk-server/webhooks"
)

func (s *Server) registerWebhookRoutes(rs *routereg.Set) {
	// Patterns are written as literals at each mount so the AST route manifest
	// (routes_ast_test.go) can see them; every route is server-config gated.
	guard := func(h http.HandlerFunc) http.HandlerFunc {
		return s.requirePermission(auth.PermServerConfig, h)
	}
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/panel/webhooks", "perm:server.config", guard(s.handleWebhooksList))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "POST /api/panel/webhooks", "perm:server.config", guard(s.handleWebhooksCreate))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "PUT /api/panel/webhooks/{id}", "perm:server.config", guard(s.handleWebhooksUpdate))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "DELETE /api/panel/webhooks/{id}", "perm:server.config", guard(s.handleWebhooksDelete))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "POST /api/panel/webhooks/{id}/rotate", "perm:server.config", guard(s.handleWebhooksRotate))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "POST /api/panel/webhooks/{id}/test", "perm:server.config", guard(s.handleWebhooksTest))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/panel/webhooks/deliveries", "perm:server.config", guard(s.handleWebhookDeliveries))
}

func (s *Server) getWebhookStore() (db.WebhookStore, error) {
	if s.webhookStore != nil {
		return s.webhookStore, nil
	}
	store, ok := s.db.(db.WebhookStore)
	if !ok {
		return nil, errNoWebhookStore
	}
	return store, nil
}

type webhookStoreUnavailableError struct{}

func (webhookStoreUnavailableError) Error() string {
	return "the selected database does not support webhooks"
}

var errNoWebhookStore = webhookStoreUnavailableError{}

func (s *Server) requireWebhookStore(w http.ResponseWriter) (db.WebhookStore, bool) {
	store, err := s.getWebhookStore()
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": err.Error()})
		return nil, false
	}
	return store, true
}

// webhookAllowPrivate reads the SSRF opt-in per call so a settings change
// applies without a restart (matches the delivery worker's closure).
func (s *Server) webhookAllowPrivate() bool {
	getter, ok := s.db.(interface{ GetConfig(string) (string, error) })
	if !ok {
		return false
	}
	value, err := getter.GetConfig(db.ConfigWebhooksAllowPrivateTargets)
	return err == nil && strings.EqualFold(strings.TrimSpace(value), "true")
}

// webhookCallerScope returns the company_guid a caller is limited to, or ""
// for unrestricted platform admins. Non-admin server.config holders only see
// (and manage) the company bound to their organization. A failed or missing
// group lookup is an error, never a silent "" scope: "" would place the caller
// in the platform namespace and expose every company's endpoints.
func (s *Server) webhookCallerScope(r *http.Request) (companyGUID string, unrestricted bool, err error) {
	role := getRoleFromCtx(r)
	if auth.IsSuperAdminRole(role) || role == auth.RoleGlobalAdmin {
		return "", true, nil
	}
	orgID := getOrgIDFromCtx(r)
	if orgID == "" {
		return "", false, fmt.Errorf("webhook scope: caller has no organization binding")
	}
	groups, ok := s.db.(db.CompanyGroupStore)
	if !ok {
		return "", false, fmt.Errorf("webhook scope: the selected database does not support company groups")
	}
	group, err := groups.GetCompanyGroupByOrganization(orgID)
	if err != nil {
		return "", false, err
	}
	if group == nil {
		return "", false, fmt.Errorf("webhook scope: organization %q has no company group", orgID)
	}
	return group.GUID, false, nil
}

func (s *Server) handleWebhooksList(w http.ResponseWriter, r *http.Request) {
	store, ok := s.requireWebhookStore(w)
	if !ok {
		return
	}
	endpoints, err := store.ListWebhookEndpoints()
	if err != nil {
		writeInternalError(w, err, "ListWebhookEndpoints")
		return
	}
	scope, unrestricted, scopeErr := s.webhookCallerScope(r)
	if scopeErr != nil {
		writeInternalError(w, scopeErr, "webhookCallerScope")
		return
	}
	out := []map[string]any{}
	for _, e := range endpoints {
		if !unrestricted && e.CompanyGUID != scope {
			continue
		}
		pending, delivered, failed, _ := store.WebhookDeliveryCounts(e.ID)
		out = append(out, map[string]any{
			"endpoint":            e,
			"pending":             pending,
			"delivered":           delivered,
			"failed":              failed,
			"backoff":             len(webhooks.BackoffSchedule),
			"maxConsecutive":      webhooks.MaxConsecutiveFailures,
			"allowPrivateTargets": s.webhookAllowPrivate(),
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"webhooks": out, "unrestricted": unrestricted, "events": webhooks.AllEvents})
}

type webhookBody struct {
	CompanyGUID *string  `json:"company_guid"`
	Name        string   `json:"name"`
	URL         string   `json:"url"`
	Events      []string `json:"events"`
	Enabled     *bool    `json:"enabled"`
}

func (b *webhookBody) decode(w http.ResponseWriter, r *http.Request) bool {
	if err := json.NewDecoder(io.LimitReader(r.Body, 32*1024)).Decode(b); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON"})
		return false
	}
	return true
}

func webhookEventsOrError(w http.ResponseWriter, events []string) ([]string, bool) {
	if len(events) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "at least one event type is required"})
		return nil, false
	}
	seen := map[string]bool{}
	for _, name := range events {
		name = strings.TrimSpace(name)
		if !webhooks.ValidEvent(name) {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "unknown event type " + name})
			return nil, false
		}
		seen[name] = true
	}
	out := make([]string, 0, len(seen))
	for _, name := range webhooks.AllEvents {
		if seen[name] {
			out = append(out, name)
		}
	}
	return out, true
}

func (s *Server) handleWebhooksCreate(w http.ResponseWriter, r *http.Request) {
	if !s.ensureWriteGlobalConfig(w) {
		return
	}
	store, ok := s.requireWebhookStore(w)
	if !ok {
		return
	}
	var body webhookBody
	if !body.decode(w, r) {
		return
	}
	name := strings.TrimSpace(body.Name)
	if name == "" || len(name) > 120 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "name is required (max 120 chars)"})
		return
	}
	events, ok := webhookEventsOrError(w, body.Events)
	if !ok {
		return
	}
	scope, unrestricted, scopeErr := s.webhookCallerScope(r)
	if scopeErr != nil {
		writeInternalError(w, scopeErr, "webhookCallerScope")
		return
	}
	company := scope
	if body.CompanyGUID != nil && strings.TrimSpace(*body.CompanyGUID) != "" {
		if !unrestricted {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "only platform admins can bind webhooks to other companies"})
			return
		}
		company = strings.TrimSpace(*body.CompanyGUID)
	}
	if _, _, err := webhooks.ValidateTargetURL(body.URL, s.webhookAllowPrivate()); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error(), "code": "target_refused"})
		return
	}
	now := time.Now().UTC().Format(time.RFC3339)
	endpoint := &db.WebhookEndpoint{
		ID: uuid.NewString(), CompanyGUID: company, Name: name, URL: strings.TrimSpace(body.URL),
		Secret: webhooks.NewSecret(), Events: events, Enabled: true, CreatedAt: now, UpdatedAt: now,
	}
	if body.Enabled != nil {
		endpoint.Enabled = *body.Enabled
	}
	if err := store.CreateWebhookEndpoint(endpoint); err != nil {
		writeInternalError(w, err, "CreateWebhookEndpoint")
		return
	}
	s.auditWebhook(r, "create", endpoint, "")
	// Reveal-once: the secret rides only on this response body.
	writeJSON(w, http.StatusCreated, map[string]any{"success": true, "endpoint": endpoint, "secret": endpoint.Secret})
}

func (s *Server) loadScopedWebhook(w http.ResponseWriter, r *http.Request, store db.WebhookStore) (*db.WebhookEndpoint, bool) {
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "id required"})
		return nil, false
	}
	endpoint, err := store.GetWebhookEndpoint(id)
	if err != nil {
		writeInternalError(w, err, "GetWebhookEndpoint")
		return nil, false
	}
	if endpoint == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "webhook endpoint not found"})
		return nil, false
	}
	scope, unrestricted, scopeErr := s.webhookCallerScope(r)
	if scopeErr != nil {
		writeInternalError(w, scopeErr, "webhookCallerScope")
		return nil, false
	}
	if !unrestricted && endpoint.CompanyGUID != scope {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "webhook endpoint not found"})
		return nil, false
	}
	return endpoint, true
}

func (s *Server) handleWebhooksUpdate(w http.ResponseWriter, r *http.Request) {
	if !s.ensureWriteGlobalConfig(w) {
		return
	}
	store, ok := s.requireWebhookStore(w)
	if !ok {
		return
	}
	endpoint, ok := s.loadScopedWebhook(w, r, store)
	if !ok {
		return
	}
	var body webhookBody
	if !body.decode(w, r) {
		return
	}
	if strings.TrimSpace(body.Name) != "" {
		endpoint.Name = strings.TrimSpace(body.Name)
	}
	if strings.TrimSpace(body.URL) != "" {
		if _, _, err := webhooks.ValidateTargetURL(body.URL, s.webhookAllowPrivate()); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error(), "code": "target_refused"})
			return
		}
		endpoint.URL = strings.TrimSpace(body.URL)
	}
	if len(body.Events) > 0 {
		events, ok := webhookEventsOrError(w, body.Events)
		if !ok {
			return
		}
		endpoint.Events = events
	}
	if body.Enabled != nil {
		endpoint.Enabled = *body.Enabled
		if *body.Enabled {
			// Manual re-enable resets the failure window and its reason.
			endpoint.ConsecutiveFail = 0
			endpoint.DisabledReason = ""
		}
	}
	endpoint.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	if err := store.UpdateWebhookEndpoint(endpoint); err != nil {
		writeInternalError(w, err, "UpdateWebhookEndpoint")
		return
	}
	s.auditWebhook(r, "update", endpoint, "")
	writeJSON(w, http.StatusOK, map[string]any{"success": true, "endpoint": endpoint})
}

func (s *Server) handleWebhooksDelete(w http.ResponseWriter, r *http.Request) {
	if !s.ensureWriteGlobalConfig(w) {
		return
	}
	store, ok := s.requireWebhookStore(w)
	if !ok {
		return
	}
	endpoint, ok := s.loadScopedWebhook(w, r, store)
	if !ok {
		return
	}
	if err := store.DeleteWebhookEndpoint(endpoint.ID); err != nil {
		writeInternalError(w, err, "DeleteWebhookEndpoint")
		return
	}
	s.auditWebhook(r, "delete", endpoint, "")
	writeJSON(w, http.StatusOK, map[string]any{"success": true})
}

func (s *Server) handleWebhooksRotate(w http.ResponseWriter, r *http.Request) {
	if !s.ensureWriteGlobalConfig(w) {
		return
	}
	store, ok := s.requireWebhookStore(w)
	if !ok {
		return
	}
	endpoint, ok := s.loadScopedWebhook(w, r, store)
	if !ok {
		return
	}
	endpoint.Secret = webhooks.NewSecret()
	endpoint.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	if err := store.UpdateWebhookEndpoint(endpoint); err != nil {
		writeInternalError(w, err, "RotateWebhookSecret")
		return
	}
	s.auditWebhook(r, "rotate", endpoint, "")
	writeJSON(w, http.StatusOK, map[string]any{"success": true, "secret": endpoint.Secret, "endpoint": endpoint})
}

func (s *Server) handleWebhooksTest(w http.ResponseWriter, r *http.Request) {
	store, ok := s.requireWebhookStore(w)
	if !ok {
		return
	}
	endpoint, ok := s.loadScopedWebhook(w, r, store)
	if !ok {
		return
	}
	if s.webhookWorker == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "webhook worker is not running"})
		return
	}
	code, status, err := s.webhookWorker.DeliverNow(r.Context(), endpoint)
	if err != nil {
		s.auditWebhook(r, "test", endpoint, "error")
		writeJSON(w, http.StatusBadGateway, map[string]any{"success": false, "code": code, "error": err.Error()})
		return
	}
	s.auditWebhook(r, "test", endpoint, status)
	writeJSON(w, http.StatusOK, map[string]any{"success": code >= 200 && code < 300, "code": code, "status": status})
}

func (s *Server) handleWebhookDeliveries(w http.ResponseWriter, r *http.Request) {
	store, ok := s.requireWebhookStore(w)
	if !ok {
		return
	}
	limit := 50
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		if parsed, err := strconv.Atoi(raw); err == nil && parsed > 0 && parsed <= 200 {
			limit = parsed
		}
	}
	endpointID := strings.TrimSpace(r.URL.Query().Get("endpoint_id"))
	if endpointID != "" {
		if _, ok := s.loadScopedWebhookByID(w, r, store, endpointID); !ok {
			return
		}
	} else {
		_, unrestricted, scopeErr := s.webhookCallerScope(r)
		if scopeErr != nil {
			writeInternalError(w, scopeErr, "webhookCallerScope")
			return
		}
		if !unrestricted {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "endpoint_id required outside platform scope"})
			return
		}
	}
	rows, err := store.RecentWebhookDeliveries(endpointID, limit)
	if err != nil {
		writeInternalError(w, err, "RecentWebhookDeliveries")
		return
	}
	if rows == nil {
		rows = []*db.WebhookDelivery{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"deliveries": rows})
}

// loadScopedWebhookByID applies the same visibility rules as path-scoped
// handlers for query-scoped lookups (the deliveries list filters by endpoint).
func (s *Server) loadScopedWebhookByID(w http.ResponseWriter, r *http.Request, store db.WebhookStore, id string) (*db.WebhookEndpoint, bool) {
	endpoint, err := store.GetWebhookEndpoint(id)
	if err != nil {
		writeInternalError(w, err, "GetWebhookEndpoint")
		return nil, false
	}
	if endpoint == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "webhook endpoint not found"})
		return nil, false
	}
	scope, unrestricted, scopeErr := s.webhookCallerScope(r)
	if scopeErr != nil {
		writeInternalError(w, scopeErr, "webhookCallerScope")
		return nil, false
	}
	if !unrestricted && endpoint.CompanyGUID != scope {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "webhook endpoint not found"})
		return nil, false
	}
	return endpoint, true
}

func (s *Server) auditWebhook(r *http.Request, op string, e *db.WebhookEndpoint, detail string) {
	if s.auditLog == nil {
		return
	}
	s.auditLog.Log(audit.ActionWebhookChanged, s.remoteIP(r), getUsernameFromCtx(r), map[string]string{
		"op": op, "endpoint_id": e.ID, "name": e.Name, "company_guid": e.CompanyGUID,
		"result": "ok", "detail": detail,
	})
}
