package api

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/unitronix/betterdesk-server/auth"
	"github.com/unitronix/betterdesk-server/config"
	"github.com/unitronix/betterdesk-server/db"
	"github.com/unitronix/betterdesk-server/peer"
)

func operatorReq(t *testing.T, method, target string, body any) *http.Request {
	t.Helper()
	var reader *bytes.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		reader = bytes.NewReader(raw)
	} else {
		reader = bytes.NewReader(nil)
	}
	req := httptest.NewRequest(method, target, reader)
	req.Header.Set("Content-Type", "application/json")
	ctx := context.WithValue(req.Context(), ctxKeyUsername, "alice")
	ctx = context.WithValue(ctx, ctxKeyRole, auth.RoleOperator)
	return req.WithContext(ctx)
}

func baPostJSON(t *testing.T, target string, body any) *http.Request {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, target, bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	return req
}

func baDecodeBody(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode response %q: %v", rec.Body.String(), err)
	}
	return out
}

func TestBrowserAgentEnrollmentEnrollNotifyRevoke(t *testing.T) {
	database := testSetupDB(t)
	defer database.Close()
	srv := New(config.DefaultConfig(), database, peer.NewMap(), nil, "test")

	createRec := httptest.NewRecorder()
	srv.handleBrowserAgentEnrollmentCreate(createRec, operatorReq(t, http.MethodPost, "/api/browser-agents/enrollments", map[string]any{
		"label":       "Reception browser",
		"ttl_minutes": 30,
	}))
	if createRec.Code != http.StatusCreated {
		t.Fatalf("enrollment create status = %d body=%s", createRec.Code, createRec.Body.String())
	}
	created := baDecodeBody(t, createRec)
	enrollToken, _ := created["token"].(string)
	if enrollToken == "" || created["path"] != "/browser-agent?enroll="+enrollToken {
		t.Fatalf("unexpected enrollment payload: %v", created)
	}
	if strings.Contains(enrollToken, " ") || len(enrollToken) < 24 {
		t.Fatalf("weak enrollment token: %q", enrollToken)
	}

	listRec := httptest.NewRecorder()
	srv.handleBrowserAgentEnrollmentList(listRec, operatorReq(t, http.MethodGet, "/api/browser-agents/enrollments", nil))
	if listRec.Code != http.StatusOK {
		t.Fatalf("enrollment list status = %d", listRec.Code)
	}
	listed := baDecodeBody(t, listRec)
	if items, _ := listed["enrollments"].([]any); len(items) != 1 {
		t.Fatalf("expected 1 active enrollment, got %v", listed["enrollments"])
	}

	// Public enrollment consumes the link once and creates a durable credential.
	enrollRec := httptest.NewRecorder()
	srv.handleBrowserAgentEnroll(enrollRec, baPostJSON(t, "/api/browser-agents/enroll", map[string]any{"token": enrollToken}))
	if enrollRec.Code != http.StatusCreated {
		t.Fatalf("enroll status = %d body=%s", enrollRec.Code, enrollRec.Body.String())
	}
	enrolled := baDecodeBody(t, enrollRec)
	deviceID, _ := enrolled["device_id"].(string)
	deviceToken, _ := enrolled["device_token"].(string)
	if !strings.HasPrefix(deviceID, "BRW-") || deviceToken == "" {
		t.Fatalf("unexpected enroll response: %v", enrolled)
	}
	if enrolled["view_only"] != true || enrolled["name"] != "Reception browser" {
		t.Fatalf("unexpected enroll flags: %v", enrolled)
	}
	storedPeer, err := database.GetPeer(deviceID)
	if err != nil || storedPeer == nil {
		t.Fatalf("enrolled peer missing: %v", err)
	}
	if storedPeer.DeviceType != "browser_agent" || storedPeer.Hostname != "Reception browser" {
		t.Fatalf("unexpected stored peer: %+v", storedPeer)
	}

	// The one-time link cannot be reused.
	reuseRec := httptest.NewRecorder()
	srv.handleBrowserAgentEnroll(reuseRec, baPostJSON(t, "/api/browser-agents/enroll", map[string]any{"token": enrollToken}))
	if reuseRec.Code != http.StatusForbidden {
		t.Fatalf("reused enrollment status = %d, want 403", reuseRec.Code)
	}
	badTokenRec := httptest.NewRecorder()
	srv.handleBrowserAgentEnroll(badTokenRec, baPostJSON(t, "/api/browser-agents/enroll", map[string]any{"token": "nope"}))
	if badTokenRec.Code != http.StatusForbidden {
		t.Fatalf("invalid enrollment status = %d, want 403", badTokenRec.Code)
	}

	// VAPID public key is generated once and persisted.
	keysRec1 := httptest.NewRecorder()
	srv.handleBrowserAgentPushKey(keysRec1, httptest.NewRequest(http.MethodGet, "/api/browser-agents/push/key", nil))
	keysRec2 := httptest.NewRecorder()
	srv.handleBrowserAgentPushKey(keysRec2, httptest.NewRequest(http.MethodGet, "/api/browser-agents/push/key", nil))
	pub1, _ := baDecodeBody(t, keysRec1)["public_key"].(string)
	pub2, _ := baDecodeBody(t, keysRec2)["public_key"].(string)
	if pub1 == "" || pub1 != pub2 {
		t.Fatalf("VAPID public key not stable: %q vs %q", pub1, pub2)
	}

	// Push subscription validation: insecure endpoint rejected, wrong token rejected.
	priv, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	authSecret := make([]byte, 16)
	if _, err := rand.Read(authSecret); err != nil {
		t.Fatal(err)
	}
	subscription := map[string]any{
		"endpoint": "https://push.example.test/sub/1",
		"keys": map[string]any{
			"p256dh": base64.RawURLEncoding.EncodeToString(priv.PublicKey().Bytes()),
			"auth":   base64.RawURLEncoding.EncodeToString(authSecret),
		},
	}
	insecure := map[string]any{
		"endpoint": "http://push.example.test/sub/1",
		"keys":     subscription["keys"],
	}
	rec := httptest.NewRecorder()
	srv.handleBrowserAgentPushSubscribe(rec, baPostJSON(t, "/api/browser-agents/push/subscribe", map[string]any{
		"device_id": deviceID, "device_token": deviceToken, "subscription": insecure,
	}))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("http push endpoint status = %d, want 400", rec.Code)
	}
	rec = httptest.NewRecorder()
	srv.handleBrowserAgentPushSubscribe(rec, baPostJSON(t, "/api/browser-agents/push/subscribe", map[string]any{
		"device_id": deviceID, "device_token": "wrong-token", "subscription": subscription,
	}))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("wrong device token status = %d, want 403", rec.Code)
	}

	// Subscribe, confirm info, then unsubscribe.
	rec = httptest.NewRecorder()
	srv.handleBrowserAgentPushSubscribe(rec, baPostJSON(t, "/api/browser-agents/push/subscribe", map[string]any{
		"device_id": deviceID, "device_token": deviceToken, "subscription": subscription,
	}))
	if rec.Code != http.StatusOK || baDecodeBody(t, rec)["subscribed"] != true {
		t.Fatalf("subscribe status = %d body=%s", rec.Code, rec.Body.String())
	}
	infoRec := httptest.NewRecorder()
	infoReq := operatorReq(t, http.MethodGet, "/api/browser-agents/devices/"+deviceID, nil)
	infoReq.SetPathValue("id", deviceID)
	srv.handleBrowserAgentDeviceInfo(infoRec, infoReq)
	info := baDecodeBody(t, infoRec)
	if info["push_subscribed"] != true || info["connected"] != false || info["active_credentials"] != float64(1) {
		t.Fatalf("unexpected device info: %v", info)
	}
	rec = httptest.NewRecorder()
	srv.handleBrowserAgentPushUnsubscribe(rec, baPostJSON(t, "/api/browser-agents/push/unsubscribe", map[string]any{
		"device_id": deviceID, "device_token": deviceToken,
	}))
	if rec.Code != http.StatusOK {
		t.Fatalf("unsubscribe status = %d", rec.Code)
	}

	// Notify queues a pending request when no push subscription exists.
	notifyRec := httptest.NewRecorder()
	notifyReq := operatorReq(t, http.MethodPost, "/api/browser-agents/devices/"+deviceID+"/notify", map[string]any{"message": "Please share your screen"})
	notifyReq.SetPathValue("id", deviceID)
	srv.handleBrowserAgentNotify(notifyRec, notifyReq)
	if notifyRec.Code != http.StatusOK {
		t.Fatalf("notify status = %d body=%s", notifyRec.Code, notifyRec.Body.String())
	}
	notify := baDecodeBody(t, notifyRec)
	if notify["queued"] != true || notify["pushed"] != false || notify["reason"] != "not_subscribed" {
		t.Fatalf("unexpected notify result: %v", notify)
	}

	pendingRec := httptest.NewRecorder()
	srv.handleBrowserAgentPending(pendingRec, baPostJSON(t, "/api/browser-agents/pending", map[string]any{
		"device_id": deviceID, "device_token": deviceToken,
	}))
	pending := baDecodeBody(t, pendingRec)
	items, _ := pending["pending"].([]any)
	if len(items) != 1 {
		t.Fatalf("expected 1 pending request, got %v", pending)
	}
	first, _ := items[0].(map[string]any)
	if first["message"] != "Please share your screen" || first["requested_by"] != "alice" {
		t.Fatalf("unexpected pending item: %v", first)
	}
	requestID, _ := first["id"].(string)

	ackRec := httptest.NewRecorder()
	srv.handleBrowserAgentPendingAck(ackRec, baPostJSON(t, "/api/browser-agents/pending/ack", map[string]any{
		"device_id": deviceID, "device_token": deviceToken, "request_id": requestID,
	}))
	if ackRec.Code != http.StatusOK || baDecodeBody(t, ackRec)["acknowledged"] != true {
		t.Fatalf("ack status = %d body=%s", ackRec.Code, ackRec.Body.String())
	}
	pendingRec = httptest.NewRecorder()
	srv.handleBrowserAgentPending(pendingRec, baPostJSON(t, "/api/browser-agents/pending", map[string]any{
		"device_id": deviceID, "device_token": deviceToken,
	}))
	if items, _ := baDecodeBody(t, pendingRec)["pending"].([]any); len(items) != 0 {
		t.Fatalf("pending request was not cleared: %v", items)
	}

	// Revoke invalidates the credential and removes push/pending state.
	revokeRec := httptest.NewRecorder()
	revokeReq := operatorReq(t, http.MethodPost, "/api/browser-agents/devices/"+deviceID+"/revoke", nil)
	revokeReq.SetPathValue("id", deviceID)
	srv.handleBrowserAgentRevoke(revokeRec, revokeReq)
	if revokeRec.Code != http.StatusOK {
		t.Fatalf("revoke status = %d body=%s", revokeRec.Code, revokeRec.Body.String())
	}
	revoked := baDecodeBody(t, revokeRec)
	if revoked["revoked"] != true || revoked["revoked_tokens"] != float64(1) {
		t.Fatalf("unexpected revoke result: %v", revoked)
	}
	afterRec := httptest.NewRecorder()
	srv.handleBrowserAgentPending(afterRec, baPostJSON(t, "/api/browser-agents/pending", map[string]any{
		"device_id": deviceID, "device_token": deviceToken,
	}))
	if afterRec.Code != http.StatusForbidden {
		t.Fatalf("revoked credential status = %d, want 403", afterRec.Code)
	}
	infoRec = httptest.NewRecorder()
	infoReq = operatorReq(t, http.MethodGet, "/api/browser-agents/devices/"+deviceID, nil)
	infoReq.SetPathValue("id", deviceID)
	srv.handleBrowserAgentDeviceInfo(infoRec, infoReq)
	info = baDecodeBody(t, infoRec)
	if info["active_credentials"] != float64(0) {
		t.Fatalf("credentials still active after revoke: %v", info)
	}

	// Non-browser-agent peers are invisible to this surface.
	if err := database.UpsertPeer(&db.Peer{ID: "OS-PEER-1", Hostname: "desktop", DeviceType: "os_agent"}); err != nil {
		t.Fatal(err)
	}
	missingRec := httptest.NewRecorder()
	missingReq := operatorReq(t, http.MethodGet, "/api/browser-agents/devices/OS-PEER-1", nil)
	missingReq.SetPathValue("id", "OS-PEER-1")
	srv.handleBrowserAgentDeviceInfo(missingRec, missingReq)
	if missingRec.Code != http.StatusNotFound {
		t.Fatalf("non browser agent info status = %d, want 404", missingRec.Code)
	}
}

func TestBrowserAgentPeerStaysOfflineDespiteRecentLastOnline(t *testing.T) {
	database := testSetupDB(t)
	defer database.Close()
	srv := New(config.DefaultConfig(), database, peer.NewMap(), nil, "test")

	now := time.Now().UTC()
	for _, peerID := range []string{"BRW-OFFLINE0001", "OS-RECENT0001"} {
		peerType := "browser_agent"
		status := "OFFLINE"
		hostname := "Browser agent"
		if peerID == "OS-RECENT0001" {
			peerType, status, hostname = "os_agent", "ONLINE", "Desktop agent"
		}
		if err := database.UpsertPeer(&db.Peer{
			ID: peerID, Hostname: hostname, Status: status,
			DeviceType: peerType, LastOnline: now,
		}); err != nil {
			t.Fatal(err)
		}
	}
	if err := database.CreateOrganization(&db.Organization{
		ID: "org-browser", Name: "Browser Org", Slug: "browser-org", CreatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	if err := database.CreateOrgUser(&db.OrgUser{
		ID: "ou-browser-alice", OrgID: "org-browser", Username: "alice",
		PasswordHash: "x", Role: db.OrgRoleOperator, CreatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	for _, peerID := range []string{"BRW-OFFLINE0001", "OS-RECENT0001"} {
		if err := database.AssignDeviceToOrg(&db.OrgDevice{OrgID: "org-browser", DeviceID: peerID}); err != nil {
			t.Fatal(err)
		}
	}

	get := func(id string) map[string]any {
		rec := httptest.NewRecorder()
		req := operatorReq(t, http.MethodGet, "/api/peers/"+id, nil)
		req = req.WithContext(context.WithValue(req.Context(), ctxKeyOrgID, "org-browser"))
		req.SetPathValue("id", id)
		srv.handleGetPeer(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("get peer %s status = %d body=%s", id, rec.Code, rec.Body.String())
		}
		return baDecodeBody(t, rec)
	}

	browserPeer := get("BRW-OFFLINE0001")
	if browserPeer["live_online"] != false {
		t.Fatalf("offline browser agent reported live_online=true: %v", browserPeer)
	}
	if browserPeer["live_status"] == "online" {
		t.Fatalf("offline browser agent reported live_status=online: %v", browserPeer)
	}
	osPeer := get("OS-RECENT0001")
	if osPeer["live_online"] != true {
		t.Fatalf("recent HTTP-heartbeat os_agent should remain online: %v", osPeer)
	}
}
