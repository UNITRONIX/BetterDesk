package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/unitronix/betterdesk-server/config"
	"github.com/unitronix/betterdesk-server/db"
	"github.com/unitronix/betterdesk-server/peer"
)

// callJSON drives a handler directly with a JSON body and path values.
func callJSON(t *testing.T, handler http.HandlerFunc, target string, pathValues map[string]string, body string) *httptest.ResponseRecorder {
	t.Helper()
	request := httptest.NewRequest(http.MethodPost, target, strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	request.RemoteAddr = "192.0.2.10:1234"
	for k, v := range pathValues {
		request.SetPathValue(k, v)
	}
	recorder := httptest.NewRecorder()
	handler(recorder, request)
	return recorder
}

func newKeysTestServer(t *testing.T) (*Server, db.Database) {
	t.Helper()
	database := testSetupDB(t)
	t.Cleanup(func() { database.Close() })
	return New(config.DefaultConfig(), database, peer.NewMap(), nil, "test"), database
}

// An administrator can bind a key at creation time and the binding round-trips
// through the list endpoint (GHSA-cqpx-jpq3-cg4w).
func TestCreateAPIKeyWithDeviceBinding(t *testing.T) {
	srv, database := newKeysTestServer(t)

	recorder := callJSON(t, srv.handleCreateAPIKey, "/api/keys", nil, `{"name":"bound","role":"operator","device_id":"AGENT001"}`)
	if recorder.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201: %s", recorder.Code, recorder.Body.String())
	}
	var created map[string]any
	if err := json.Unmarshal(recorder.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if created["peer_id"] != "AGENT001" {
		t.Fatalf("peer_id = %v, want AGENT001", created["peer_id"])
	}

	bound, err := database.GetAPIKeyByPeerID("AGENT001")
	if err != nil || bound == nil {
		t.Fatalf("key not bound in database: %v", err)
	}

	listRecorder := httptest.NewRecorder()
	srv.handleListAPIKeys(listRecorder, httptest.NewRequest(http.MethodGet, "/api/keys", nil))
	if !strings.Contains(listRecorder.Body.String(), `"peer_id":"AGENT001"`) {
		t.Fatalf("list response lacks the binding: %s", listRecorder.Body.String())
	}
}

func TestCreateAPIKeyRejectsTakenDevice(t *testing.T) {
	srv, _ := newKeysTestServer(t)

	if rec := callJSON(t, srv.handleCreateAPIKey, "/api/keys", nil, `{"name":"a","device_id":"AGENT001"}`); rec.Code != http.StatusCreated {
		t.Fatalf("first create status = %d: %s", rec.Code, rec.Body.String())
	}
	rec := callJSON(t, srv.handleCreateAPIKey, "/api/keys", nil, `{"name":"b","device_id":"AGENT001"}`)
	if rec.Code != http.StatusConflict {
		t.Fatalf("second create status = %d, want 409: %s", rec.Code, rec.Body.String())
	}
}

// Bind → rebind conflict → unbind → rebind elsewhere, plus the error paths.
func TestBindAPIKeyPeerEndpointLifecycle(t *testing.T) {
	srv, database := newKeysTestServer(t)

	if rec := callJSON(t, srv.handleCreateAPIKey, "/api/keys", nil, `{"name":"alpha"}`); rec.Code != http.StatusCreated {
		t.Fatalf("create alpha: %d %s", rec.Code, rec.Body.String())
	}
	if rec := callJSON(t, srv.handleCreateAPIKey, "/api/keys", nil, `{"name":"beta"}`); rec.Code != http.StatusCreated {
		t.Fatalf("create beta: %d %s", rec.Code, rec.Body.String())
	}
	keys, err := database.ListAPIKeys()
	if err != nil {
		t.Fatal(err)
	}
	alphaID, betaID := int64(0), int64(0)
	for _, k := range keys {
		switch k.Name {
		case "alpha":
			alphaID = k.ID
		case "beta":
			betaID = k.ID
		}
	}

	rec := callJSON(t, srv.handleBindAPIKeyPeer, "/api/keys/"+strconv.FormatInt(alphaID, 10)+"/bind", map[string]string{"id": strconv.FormatInt(alphaID, 10)}, `{"device_id":"AGENT001"}`)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"status":"bound"`) {
		t.Fatalf("bind = %d %s", rec.Code, rec.Body.String())
	}
	if bound, _ := database.GetAPIKeyByPeerID("AGENT001"); bound == nil || bound.ID != alphaID {
		t.Fatalf("binding not persisted: %+v", bound)
	}

	// Another key cannot take the same device.
	rec = callJSON(t, srv.handleBindAPIKeyPeer, "/api/keys/"+strconv.FormatInt(betaID, 10)+"/bind", map[string]string{"id": strconv.FormatInt(betaID, 10)}, `{"device_id":"AGENT001"}`)
	if rec.Code != http.StatusConflict {
		t.Fatalf("conflicting bind = %d, want 409: %s", rec.Code, rec.Body.String())
	}

	// Empty device_id unbinds, which frees the device for another key.
	rec = callJSON(t, srv.handleBindAPIKeyPeer, "/api/keys/"+strconv.FormatInt(alphaID, 10)+"/bind", map[string]string{"id": strconv.FormatInt(alphaID, 10)}, `{"device_id":""}`)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"status":"unbound"`) {
		t.Fatalf("unbind = %d %s", rec.Code, rec.Body.String())
	}
	if bound, _ := database.GetAPIKeyByPeerID("AGENT001"); bound != nil {
		t.Fatalf("key still bound after unbind: %+v", bound)
	}
	rec = callJSON(t, srv.handleBindAPIKeyPeer, "/api/keys/"+strconv.FormatInt(betaID, 10)+"/bind", map[string]string{"id": strconv.FormatInt(betaID, 10)}, `{"device_id":"AGENT001"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("rebind after unbind = %d: %s", rec.Code, rec.Body.String())
	}

	// Unknown key.
	rec = callJSON(t, srv.handleBindAPIKeyPeer, "/api/keys/9999/bind", map[string]string{"id": "9999"}, `{"device_id":"AGENT002"}`)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("unknown key = %d, want 404: %s", rec.Code, rec.Body.String())
	}

	// Invalid new device ID format (no such peer yet).
	rec = callJSON(t, srv.handleBindAPIKeyPeer, "/api/keys/"+strconv.FormatInt(alphaID, 10)+"/bind", map[string]string{"id": strconv.FormatInt(alphaID, 10)}, `{"device_id":"bad id!"}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid device id = %d, want 400: %s", rec.Code, rec.Body.String())
	}

	// Soft-deleted device IDs are reserved and must not be rebound.
	if err := database.UpsertPeer(&db.Peer{ID: "GONE0001", Status: "OFFLINE"}); err != nil {
		t.Fatal(err)
	}
	if err := database.DeletePeer("GONE0001"); err != nil {
		t.Fatal(err)
	}
	rec = callJSON(t, srv.handleBindAPIKeyPeer, "/api/keys/"+strconv.FormatInt(alphaID, 10)+"/bind", map[string]string{"id": strconv.FormatInt(alphaID, 10)}, `{"device_id":"GONE0001"}`)
	if rec.Code != http.StatusConflict {
		t.Fatalf("soft-deleted device = %d, want 409: %s", rec.Code, rec.Body.String())
	}
}

// The REST authentication path must share the fail-closed expiry rule with
// CDAP: RFC 3339 timestamps work and malformed values never authenticate.
func TestAuthenticateRequestFailClosedAPIKeyExpiry(t *testing.T) {
	srv, database := newKeysTestServer(t)

	create := func(name, expiresAt string) {
		t.Helper()
		if err := database.CreateAPIKey(&db.APIKey{
			KeyHash:   hashAPIKey("key-" + name),
			KeyPrefix: ("key-" + name)[:8],
			Name:      name,
			Role:      "operator",
			ExpiresAt: expiresAt,
		}); err != nil {
			t.Fatal(err)
		}
	}
	create("future-rfc", time.Now().Add(time.Hour).UTC().Format(time.RFC3339))
	create("past-rfc", time.Now().Add(-time.Hour).UTC().Format(time.RFC3339))
	create("garbage", "not-a-date")

	attempt := func(name string) bool {
		request := httptest.NewRequest(http.MethodGet, "/api/devices", nil)
		request.Header.Set("X-API-Key", "key-"+name)
		_, _, ok := srv.authenticateRequest(request)
		return ok
	}

	if !attempt("future-rfc") {
		t.Fatal("RFC 3339 key in the future must authenticate")
	}
	if attempt("past-rfc") {
		t.Fatal("RFC 3339 key in the past must be rejected")
	}
	if attempt("garbage") {
		t.Fatal("unparseable expiry must fail closed on the REST path")
	}
}
