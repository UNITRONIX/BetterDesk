package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/unitronix/betterdesk-server/auth"
	"github.com/unitronix/betterdesk-server/config"
	"github.com/unitronix/betterdesk-server/db"
	"github.com/unitronix/betterdesk-server/peer"
	"github.com/unitronix/betterdesk-server/webhooks"
)

type webhookActor struct {
	username string
	role     string
	orgID    string
}

// webhookTestServer returns a server on the temp SQLite handle; the engine
// implements db.WebhookStore through the standard migration chain.
func webhookTestServer(t *testing.T) *Server {
	t.Helper()
	database := testSetupDB(t)
	t.Cleanup(func() { database.Close() })
	return New(config.DefaultConfig(), database, peer.NewMap(), nil, "test")
}

func webhookMux(srv *Server, actor webhookActor, checkPerm bool) http.Handler {
	mux := http.NewServeMux()
	wrap := func(h http.HandlerFunc) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ctx := r.Context()
			ctx = context.WithValue(ctx, ctxKeyRole, actor.role)
			ctx = context.WithValue(ctx, ctxKeyUsername, actor.username)
			if actor.orgID != "" {
				ctx = context.WithValue(ctx, ctxKeyOrgID, actor.orgID)
			}
			req := r.WithContext(ctx)
			if checkPerm {
				srv.requirePermission(auth.PermServerConfig, h)(w, req)
				return
			}
			h(w, req)
		})
	}
	mux.Handle("GET /api/panel/webhooks", wrap(srv.handleWebhooksList))
	mux.Handle("POST /api/panel/webhooks", wrap(srv.handleWebhooksCreate))
	mux.Handle("PUT /api/panel/webhooks/{id}", wrap(srv.handleWebhooksUpdate))
	mux.Handle("DELETE /api/panel/webhooks/{id}", wrap(srv.handleWebhooksDelete))
	mux.Handle("POST /api/panel/webhooks/{id}/rotate", wrap(srv.handleWebhooksRotate))
	mux.Handle("POST /api/panel/webhooks/{id}/test", wrap(srv.handleWebhooksTest))
	mux.Handle("GET /api/panel/webhooks/deliveries", wrap(srv.handleWebhookDeliveries))
	return mux
}

func doWh(t *testing.T, handler http.Handler, method, target string, body any) (int, map[string]any) {
	t.Helper()
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		reader = bytes.NewReader(raw)
	}
	req := httptest.NewRequest(method, target, reader)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	var out map[string]any
	if rec.Body.Len() > 0 {
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("decode %s: %v", rec.Body.String(), err)
		}
	}
	return rec.Code, out
}

const publicSinkURL = "https://93.184.216.34/hook" // literal global IP: no DNS needed in tests

func TestWebhooksRoleGating(t *testing.T) {
	srv := webhookTestServer(t)
	if err := srv.db.CreateUser(&db.User{Username: "wh-plain", PasswordHash: "hash", Role: auth.RoleUser, AuthProvider: db.AuthProviderLocal}); err != nil {
		t.Fatal(err)
	}
	plain := webhookMux(srv, webhookActor{username: "wh-plain", role: auth.RoleUser}, true)
	for _, call := range []struct{ method, target string }{
		{http.MethodGet, "/api/panel/webhooks"},
		{http.MethodPost, "/api/panel/webhooks"},
		{http.MethodPost, "/api/panel/webhooks/x/test"},
	} {
		if code, body := doWh(t, plain, call.method, call.target, map[string]any{}); code != http.StatusForbidden {
			t.Fatalf("role=user %s %s = %d %#v, want 403", call.method, call.target, code, body)
		}
	}
	admin := webhookMux(srv, webhookActor{username: "admin", role: auth.RoleAdmin}, true)
	if code, _ := doWh(t, admin, http.MethodGet, "/api/panel/webhooks", nil); code != http.StatusOK {
		t.Fatalf("admin list = %d, want 200", code)
	}
}

func TestWebhooksLifecycle(t *testing.T) {
	srv := webhookTestServer(t)
	admin := webhookMux(srv, webhookActor{username: "admin", role: auth.RoleAdmin}, false)

	// Validation: empty events, unknown event, missing name.
	if code, body := doWh(t, admin, http.MethodPost, "/api/panel/webhooks", map[string]any{"name": "x", "url": publicSinkURL, "events": []string{}}); code != http.StatusBadRequest {
		t.Fatalf("empty events = %d %#v", code, body)
	}
	if code, body := doWh(t, admin, http.MethodPost, "/api/panel/webhooks", map[string]any{"name": "x", "url": publicSinkURL, "events": []string{"bogus.event"}}); code != http.StatusBadRequest {
		t.Fatalf("unknown event = %d %#v", code, body)
	}
	// SSRF default-deny: loopback literal refused (registry opt-in off).
	if code, body := doWh(t, admin, http.MethodPost, "/api/panel/webhooks", map[string]any{"name": "x", "url": "http://127.0.0.1:8080/hook", "events": []string{"device.online"}}); code != http.StatusBadRequest || body["code"] != "target_refused" {
		t.Fatalf("private target = %d %#v, want 400 target_refused", code, body)
	}

	code, body := doWh(t, admin, http.MethodPost, "/api/panel/webhooks", map[string]any{
		"name": "Ops", "url": publicSinkURL, "events": []string{"device.online", "ticket.created"},
	})
	if code != http.StatusCreated {
		t.Fatalf("create = %d %#v", code, body)
	}
	secret, _ := body["secret"].(string)
	if len(secret) < 20 || secret[:6] != "whsec_" {
		t.Fatalf("reveal-once secret missing: %#v", body["secret"])
	}
	endpoint := body["endpoint"].(map[string]any)
	if _, leaked := endpoint["secret"]; leaked {
		t.Fatal("endpoint JSON must never carry the secret")
	}
	id, _ := endpoint["id"].(string)
	if id == "" {
		t.Fatalf("endpoint id missing: %#v", endpoint)
	}

	// List hides the secret and reports delivery counters.
	code, body = doWh(t, admin, http.MethodGet, "/api/panel/webhooks", nil)
	if code != http.StatusOK {
		t.Fatalf("list = %d", code)
	}
	items := body["webhooks"].([]any)
	if len(items) != 1 {
		t.Fatalf("list items = %d", len(items))
	}
	row := items[0].(map[string]any)
	ep := row["endpoint"].(map[string]any)
	if _, leaked := ep["secret"]; leaked {
		t.Fatal("list leaked secret field")
	}
	if row["pending"].(float64) != 0 || row["allowPrivateTargets"].(bool) {
		t.Fatalf("row counters: %#v", row)
	}

	// Update: rename + disable; enabling resets the failure window.
	if _, err := srv.db.(db.WebhookStore).ApplyWebhookOutcome(id, false, time.Now().UTC().Format(time.RFC3339), 100); err != nil {
		t.Fatal(err)
	}
	code, body = doWh(t, admin, http.MethodPut, "/api/panel/webhooks/"+id, map[string]any{"name": "Renamed", "enabled": false})
	if code != http.StatusOK || body["endpoint"].(map[string]any)["name"] != "Renamed" {
		t.Fatalf("update = %d %#v", code, body)
	}
	code, body = doWh(t, admin, http.MethodPut, "/api/panel/webhooks/"+id, map[string]any{"enabled": true})
	if code != http.StatusOK {
		t.Fatal(code)
	}
	reloaded, err := srv.db.(db.WebhookStore).GetWebhookEndpoint(id)
	if err != nil || reloaded.ConsecutiveFail != 0 || !reloaded.Enabled {
		t.Fatalf("re-enable did not reset window: %+v err=%v", reloaded, err)
	}
	// Invalid URL on update is refused before persisting.
	if code, _ := doWh(t, admin, http.MethodPut, "/api/panel/webhooks/"+id, map[string]any{"url": "http://10.0.0.5/x"}); code != http.StatusBadRequest {
		t.Fatalf("private update url = %d", code)
	}

	// Rotate: fresh secret, reveal-once again.
	code, body = doWh(t, admin, http.MethodPost, "/api/panel/webhooks/"+id+"/rotate", nil)
	if code != http.StatusOK {
		t.Fatalf("rotate = %d", code)
	}
	rotated, _ := body["secret"].(string)
	if rotated == secret || len(rotated) < 20 || rotated[:6] != "whsec_" {
		t.Fatalf("rotate secret: %q", rotated)
	}
	stored, _ := srv.db.(db.WebhookStore).GetWebhookEndpoint(id)
	if stored.Secret != rotated {
		t.Fatal("rotated secret not persisted")
	}

	// Test ping without a worker: 503; with a worker: proxied outcome.
	if code, _ := doWh(t, admin, http.MethodPost, "/api/panel/webhooks/"+id+"/test", nil); code != http.StatusServiceUnavailable {
		t.Fatalf("test without worker = %d", code)
	}
	sink := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(webhooks.SignatureHeader) == "" {
			http.Error(w, "unsigned", http.StatusPreconditionFailed)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer sink.Close()
	target, _ := srv.db.(db.WebhookStore).GetWebhookEndpoint(id)
	target.URL = sink.URL
	if err := srv.db.(db.WebhookStore).UpdateWebhookEndpoint(target); err != nil {
		t.Fatal(err)
	}
	srv.SetWebhooks(webhooks.NewWorker(srv.db.(db.WebhookStore), func() bool { return true }))
	code, body = doWh(t, admin, http.MethodPost, "/api/panel/webhooks/"+id+"/test", nil)
	if code != http.StatusOK || body["success"] != true || body["code"].(float64) != http.StatusNoContent {
		t.Fatalf("test ping = %d %#v", code, body)
	}

	// Deliveries view (admin unrestricted).
	if code, body := doWh(t, admin, http.MethodGet, "/api/panel/webhooks/deliveries", nil); code != http.StatusOK {
		t.Fatalf("deliveries = %d %#v", code, body)
	}

	// Delete, then 404s.
	if code, _ := doWh(t, admin, http.MethodDelete, "/api/panel/webhooks/"+id, nil); code != http.StatusOK {
		t.Fatalf("delete = %d", code)
	}
	if code, _ := doWh(t, admin, http.MethodDelete, "/api/panel/webhooks/"+id, nil); code != http.StatusNotFound {
		t.Fatalf("second delete = %d", code)
	}
	if code, _ := doWh(t, admin, http.MethodPut, "/api/panel/webhooks/missing-id", map[string]any{"name": "x"}); code != http.StatusNotFound {
		t.Fatalf("update missing = %d", code)
	}
}

func TestWebhooksCompanyScoping(t *testing.T) {
	srv := webhookTestServer(t)
	groups, ok := srv.db.(db.CompanyGroupStore)
	if !ok {
		t.Fatal("company group store unavailable")
	}
	for _, g := range []*db.CompanyGroup{
		{GUID: "comp-a", OrganizationID: "org-a", Slug: "a", Name: "Alpha"},
		{GUID: "comp-b", OrganizationID: "org-b", Slug: "b", Name: "Beta"},
	} {
		if err := groups.CreateCompanyGroup(g, ""); err != nil {
			t.Fatal(err)
		}
	}
	admin := webhookMux(srv, webhookActor{username: "admin", role: auth.RoleAdmin}, false)
	mk := func(company, name string) string {
		code, body := doWh(t, admin, http.MethodPost, "/api/panel/webhooks", map[string]any{
			"company_guid": company, "name": name, "url": publicSinkURL, "events": []string{"device.online"},
		})
		if code != http.StatusCreated {
			t.Fatalf("create %s = %d %#v", name, code, body)
		}
		return body["endpoint"].(map[string]any)["id"].(string)
	}
	idA := mk("comp-a", "Alpha hook")
	idB := mk("comp-b", "Beta hook")

	scoped := webhookMux(srv, webhookActor{username: "org-user", role: auth.RoleUser, orgID: "org-a"}, false)
	code, body := doWh(t, scoped, http.MethodGet, "/api/panel/webhooks", nil)
	if code != http.StatusOK {
		t.Fatal(code)
	}
	items := body["webhooks"].([]any)
	if len(items) != 1 || items[0].(map[string]any)["endpoint"].(map[string]any)["name"] != "Alpha hook" {
		t.Fatalf("scoped list = %#v, want only Alpha", body)
	}
	if body["unrestricted"].(bool) {
		t.Fatal("scoped caller must not be unrestricted")
	}
	// Company B endpoints are invisible (404, not 403, to avoid probing).
	if code, _ := doWh(t, scoped, http.MethodPut, "/api/panel/webhooks/"+idB, map[string]any{"name": "x"}); code != http.StatusNotFound {
		t.Fatalf("cross-company update = %d, want 404", code)
	}
	if code, _ := doWh(t, scoped, http.MethodDelete, "/api/panel/webhooks/"+idB, nil); code != http.StatusNotFound {
		t.Fatalf("cross-company delete = %d, want 404", code)
	}
	if code, _ := doWh(t, scoped, http.MethodPost, "/api/panel/webhooks/"+idB+"/rotate", nil); code != http.StatusNotFound {
		t.Fatalf("cross-company rotate = %d, want 404", code)
	}
	// Binding to another company is refused outright.
	if code, _ := doWh(t, scoped, http.MethodPost, "/api/panel/webhooks", map[string]any{
		"company_guid": "comp-b", "name": "sneaky", "url": publicSinkURL, "events": []string{"device.online"},
	}); code != http.StatusForbidden {
		t.Fatalf("cross-company create = %d, want 403", code)
	}
	// Deliveries require an in-scope endpoint id for scoped callers.
	if code, _ := doWh(t, scoped, http.MethodGet, "/api/panel/webhooks/deliveries", nil); code != http.StatusForbidden {
		t.Fatalf("unscoped deliveries = %d, want 403", code)
	}
	if code, _ := doWh(t, scoped, http.MethodGet, "/api/panel/webhooks/deliveries?endpoint_id="+idB, nil); code != http.StatusNotFound {
		t.Fatalf("cross-company deliveries = %d, want 404", code)
	}
	if code, body := doWh(t, scoped, http.MethodGet, "/api/panel/webhooks/deliveries?endpoint_id="+idA, nil); code != http.StatusOK {
		t.Fatalf("own deliveries = %d %#v", code, body)
	}
	// Scoped create defaults to the caller company.
	idAuto := mk2(t, scoped)
	if idAuto == "" {
		t.Fatal("scoped default create failed")
	}
}

func mk2(t *testing.T, handler http.Handler) string {
	t.Helper()
	code, body := doWh(t, handler, http.MethodPost, "/api/panel/webhooks", map[string]any{
		"name": "Default scope", "url": publicSinkURL, "events": []string{"ticket.created"},
	})
	if code != http.StatusCreated {
		t.Fatalf("scoped default create = %d %#v", code, body)
	}
	ep := body["endpoint"].(map[string]any)
	if ep["company_guid"] != "comp-a" {
		t.Fatalf("company default = %v, want comp-a", ep["company_guid"])
	}
	return ep["id"].(string)
}
