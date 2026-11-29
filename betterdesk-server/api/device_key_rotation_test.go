package api

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/unitronix/betterdesk-server/config"
	"github.com/unitronix/betterdesk-server/db"
	"github.com/unitronix/betterdesk-server/peer"
)

// newKeyRotationServer builds a managed-mode server over a fresh test database.
func newKeyRotationServer(t *testing.T) (*Server, db.Database) {
	t.Helper()
	database := testSetupDB(t)
	cfg := config.DefaultConfig()
	cfg.EnrollmentMode = config.EnrollmentModeManaged
	return New(cfg, database, peer.NewMap(), nil, "test"), database
}

// Enrollment must never let an unauthenticated request replace a bound key.
// Instead of a dead end it parks the request so an operator can approve the
// rotation from the device page.
func TestReRegistrationWithNewKeyParksRotationRequest(t *testing.T) {
	srv, database := newKeyRotationServer(t)
	defer database.Close()

	deviceID := "KEY-ROT-1"
	oldKey := base64.StdEncoding.EncodeToString([]byte(strings.Repeat("a", 32)))
	newKey := base64.StdEncoding.EncodeToString([]byte(strings.Repeat("b", 32)))

	// Seed an enrolled device with a bound key.
	if err := database.UpsertPeer(&db.Peer{ID: deviceID, UUID: "uuid-1", IP: "203.0.113.1"}); err != nil {
		t.Fatalf("seed peer: %v", err)
	}
	if err := srv.storeBdMgmtPublicKey(deviceID, oldKey); err != nil {
		t.Fatalf("bind original key: %v", err)
	}

	body := `{"device_id":"` + deviceID + `","uuid":"uuid-1","public_key":"` + newKey + `"}`
	req := httptest.NewRequest(http.MethodPost, "/api/devices/register", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	srv.handleDeviceRegister(rec, req)

	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for unapproved key, got %d: %s", rec.Code, rec.Body.String())
	}
	var resp EnrollmentResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if resp.Error != "key_approval_required" {
		t.Fatalf("expected key_approval_required, got %q", resp.Error)
	}

	pending := srv.loadPendingDeviceKey(deviceID)
	if pending == nil {
		t.Fatal("expected a parked key rotation request")
	}
	canonical, _ := canonicalizeDevicePublicKey(newKey)
	if pending.PublicKey != canonical {
		t.Fatalf("parked key mismatch: %q", pending.PublicKey)
	}

	// The bound key must not change until an operator approves.
	bound, err := srv.loadBdMgmtPublicKey(deviceID)
	if err != nil {
		t.Fatalf("load bound key: %v", err)
	}
	if base64.StdEncoding.EncodeToString(bound) != oldKey {
		t.Fatal("bound key changed without approval")
	}
}

func TestApproveDeviceKeyBindsNewKeyAndClearsRequest(t *testing.T) {
	srv, database := newKeyRotationServer(t)
	defer database.Close()

	deviceID := "KEY-ROT-2"
	oldKey := base64.StdEncoding.EncodeToString([]byte(strings.Repeat("c", 32)))
	newKey := base64.StdEncoding.EncodeToString([]byte(strings.Repeat("d", 32)))
	if err := database.UpsertPeer(&db.Peer{ID: deviceID, UUID: "uuid-2"}); err != nil {
		t.Fatalf("seed peer: %v", err)
	}
	if err := srv.storeBdMgmtPublicKey(deviceID, oldKey); err != nil {
		t.Fatalf("bind original key: %v", err)
	}

	body := `{"device_id":"` + deviceID + `","uuid":"uuid-2","public_key":"` + newKey + `"}`
	req := httptest.NewRequest(http.MethodPost, "/api/devices/register", strings.NewReader(body))
	rec := httptest.NewRecorder()
	srv.handleDeviceRegister(rec, req)
	if got := srv.loadPendingDeviceKey(deviceID); got == nil {
		t.Fatal("expected pending rotation request")
	}

	approve := httptest.NewRequest(http.MethodPost, "/api/enrollment/pending-keys/"+deviceID+"/approve", nil)
	approve.SetPathValue("id", deviceID)
	approveRec := httptest.NewRecorder()
	srv.handleApproveDeviceKey(approveRec, approve)
	if approveRec.Code != http.StatusOK {
		t.Fatalf("approve failed: %d %s", approveRec.Code, approveRec.Body.String())
	}

	if srv.loadPendingDeviceKey(deviceID) != nil {
		t.Fatal("pending request should be cleared after approval")
	}
	bound, err := srv.loadBdMgmtPublicKey(deviceID)
	if err != nil {
		t.Fatalf("load bound key: %v", err)
	}
	canonical, _ := canonicalizeDevicePublicKey(newKey)
	if base64.StdEncoding.EncodeToString(bound) != canonical {
		t.Fatal("new key was not bound after approval")
	}
}

func TestRejectDeviceKeyKeepsOriginalBinding(t *testing.T) {
	srv, database := newKeyRotationServer(t)
	defer database.Close()

	deviceID := "KEY-ROT-3"
	oldKey := base64.StdEncoding.EncodeToString([]byte(strings.Repeat("e", 32)))
	newKey := base64.StdEncoding.EncodeToString([]byte(strings.Repeat("f", 32)))
	if err := database.UpsertPeer(&db.Peer{ID: deviceID, UUID: "uuid-3"}); err != nil {
		t.Fatalf("seed peer: %v", err)
	}
	if err := srv.storeBdMgmtPublicKey(deviceID, oldKey); err != nil {
		t.Fatalf("bind original key: %v", err)
	}

	body := `{"device_id":"` + deviceID + `","uuid":"uuid-3","public_key":"` + newKey + `"}`
	req := httptest.NewRequest(http.MethodPost, "/api/devices/register", strings.NewReader(body))
	srv.handleDeviceRegister(httptest.NewRecorder(), req)

	reject := httptest.NewRequest(http.MethodPost, "/api/enrollment/pending-keys/"+deviceID+"/reject", nil)
	reject.SetPathValue("id", deviceID)
	rejectRec := httptest.NewRecorder()
	srv.handleRejectDeviceKey(rejectRec, reject)
	if rejectRec.Code != http.StatusOK {
		t.Fatalf("reject failed: %d", rejectRec.Code)
	}

	if srv.loadPendingDeviceKey(deviceID) != nil {
		t.Fatal("pending request should be gone after rejection")
	}
	bound, _ := srv.loadBdMgmtPublicKey(deviceID)
	if base64.StdEncoding.EncodeToString(bound) != oldKey {
		t.Fatal("bound key must not change on rejection")
	}
}
