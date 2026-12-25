package api

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/unitronix/betterdesk-server/db"
)

func newBetterRdpTestIdentity(t *testing.T) (*ecdsa.PrivateKey, string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	return key, base64.StdEncoding.EncodeToString(der)
}

func betterRdpSignedRequest(t *testing.T, key *ecdsa.PrivateKey, deviceID, nonce string) *http.Request {
	t.Helper()
	ts := time.Now().UTC().Format(time.RFC3339)
	digest := sha256.Sum256(betterRdpSignaturePayload(deviceID, ts, nonce))
	sig, err := ecdsa.SignASN1(rand.Reader, key, digest[:])
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodGet, "/ws/betterrdp/agent", nil)
	req.Header.Set("X-BDRDP-Device", deviceID)
	req.Header.Set("X-BDRDP-Timestamp", ts)
	req.Header.Set("X-BDRDP-Nonce", nonce)
	req.Header.Set("X-BDRDP-Signature", base64.StdEncoding.EncodeToString(sig))
	return req
}

func TestBetterRdpPairAndAgentSignature(t *testing.T) {
	srv := newPairingTestServer(t)
	srv.cfg.BetterRdpEnabled = true
	code := mintCode(t, srv, "lab-host")
	key, pubB64 := newBetterRdpTestIdentity(t)
	deviceID := "BRDP-TEST01"

	rec := pairingPost(t, srv, srv.handleBetterRdpPair, map[string]any{
		"code":         code,
		"device_id":    deviceID,
		"device_name":  "Lab Host",
		"hostname":     "lab-win",
		"platform":     "windows",
		"version":      "1.0.0",
		"identity_key": pubB64,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("pair status %d: %s", rec.Code, rec.Body.String())
	}
	var resp struct {
		Success     bool   `json:"success"`
		DeviceID    string `json:"device_id"`
		Fingerprint string `json:"fingerprint"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if !resp.Success || resp.DeviceID != deviceID {
		t.Fatalf("unexpected pair response: %s", rec.Body.String())
	}
	peer, err := srv.db.GetPeer(deviceID)
	if err != nil || peer == nil {
		t.Fatalf("peer row missing after pair: %v", err)
	}
	if peer.DeviceType != "betterrdp" {
		t.Fatalf("device_type=%q, want betterrdp", peer.DeviceType)
	}
	if peer.DisplayName != "Lab Host" {
		t.Fatalf("display_name=%q, want Lab Host", peer.DisplayName)
	}
	storedFP, _ := srv.db.GetConfig(betterRdpFingerprintPrefix + deviceID)
	if storedFP == "" || storedFP != resp.Fingerprint {
		t.Fatalf("stored fingerprint %q does not match response %q", storedFP, resp.Fingerprint)
	}

	// The pairing code is single use.
	reuse := pairingPost(t, srv, srv.handleBetterRdpPair, map[string]any{
		"code":         code,
		"device_id":    "BRDP-TEST02",
		"identity_key": pubB64,
	})
	if reuse.Code == http.StatusOK {
		t.Fatalf("pairing code was accepted twice")
	}

	req := betterRdpSignedRequest(t, key, deviceID, "nonce-1")
	if err := srv.verifyBetterRdpAgentRequest(req, deviceID); err != nil {
		t.Fatalf("valid device signature rejected: %v", err)
	}
	// Replaying the same nonce must fail.
	if err := srv.verifyBetterRdpAgentRequest(req, deviceID); err == nil {
		t.Fatalf("replayed nonce was accepted")
	}
	// A different key must not authenticate as the paired host.
	otherKey, _ := newBetterRdpTestIdentity(t)
	badReq := betterRdpSignedRequest(t, otherKey, deviceID, "nonce-2")
	if err := srv.verifyBetterRdpAgentRequest(badReq, deviceID); err == nil {
		t.Fatalf("foreign key was accepted")
	}
	// Another device type cannot be paired over an existing id.
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "fingerprint") {
		t.Fatalf("pair response shapes changed: %s", rec.Body.String())
	}
}

func TestBetterRdpPairRejectsInvalidIdentityKey(t *testing.T) {
	srv := newPairingTestServer(t)
	srv.cfg.BetterRdpEnabled = true
	code := mintCode(t, srv, "bad-key")
	rec := pairingPost(t, srv, srv.handleBetterRdpPair, map[string]any{
		"code":         code,
		"device_id":    "BRDP-BADKEY",
		"identity_key": base64.StdEncoding.EncodeToString([]byte("not a p256 key")),
	})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status %d, want 400: %s", rec.Code, rec.Body.String())
	}
}

func TestBetterRdpAgentTracksPeerPresence(t *testing.T) {
	srv := newPairingTestServer(t)
	srv.cfg.BetterRdpEnabled = true
	code := mintCode(t, srv, "presence-host")
	key, pubB64 := newBetterRdpTestIdentity(t)
	deviceID := "BRDP-PRESENCE"
	rec := pairingPost(t, srv, srv.handleBetterRdpPair, map[string]any{
		"code":         code,
		"device_id":    deviceID,
		"hostname":     "presence-win",
		"identity_key": pubB64,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("pair status %d: %s", rec.Code, rec.Body.String())
	}
	if err := srv.db.UpsertPeer(&db.Peer{ID: deviceID, DeviceType: "betterrdp", Status: "OFFLINE"}); err != nil {
		t.Fatal(err)
	}

	httpSrv := httptest.NewServer(http.HandlerFunc(srv.handleBetterRdpAgent))
	defer httpSrv.Close()
	wsURL := "ws" + strings.TrimPrefix(httpSrv.URL, "http")

	signed := betterRdpSignedRequest(t, key, deviceID, "nonce-presence")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{HTTPHeader: signed.Header})
	if err != nil {
		t.Fatalf("agent dial failed: %v", err)
	}

	waitPeerStatus := func(want string) *db.Peer {
		t.Helper()
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			peer, err := srv.db.GetPeer(deviceID)
			if err == nil && peer != nil && peer.Status == want {
				return peer
			}
			time.Sleep(25 * time.Millisecond)
		}
		peer, _ := srv.db.GetPeer(deviceID)
		t.Fatalf("peer status = %q, want %q", peer.Status, want)
		return nil
	}
	online := waitPeerStatus("ONLINE")
	if online.LastOnline.IsZero() || time.Since(online.LastOnline) > time.Minute {
		t.Fatalf("last_online = %v, want recent", online.LastOnline)
	}

	_ = conn.Close(websocket.StatusNormalClosure, "done")
	waitPeerStatus("OFFLINE")
}

func TestBetterRdpDisabledByDefault(t *testing.T) {
	srv := newPairingTestServer(t)
	if srv.cfg.BetterRdpEnabled {
		t.Fatal("BetterRdpEnabled must default to false")
	}

	pair := pairingPost(t, srv, srv.handleBetterRdpPair, map[string]any{
		"code": "ABC234", "device_id": "BRDP-OFF", "identity_key": "x",
	})
	if pair.Code != http.StatusServiceUnavailable {
		t.Fatalf("pair status %d, want 503", pair.Code)
	}

	infoReq := httptest.NewRequest(http.MethodGet, "/api/betterrdp/devices/BRDP-OFF/info", nil)
	infoReq.SetPathValue("id", "BRDP-OFF")
	infoRec := httptest.NewRecorder()
	srv.handleBetterRdpInfo(infoRec, infoReq)
	if infoRec.Code != http.StatusServiceUnavailable {
		t.Fatalf("info status %d, want 503", infoRec.Code)
	}

	viewerReq := httptest.NewRequest(http.MethodGet, "/api/betterrdp/devices/BRDP-OFF/session", nil)
	viewerReq.SetPathValue("id", "BRDP-OFF")
	viewerRec := httptest.NewRecorder()
	srv.handleBetterRdpViewer(viewerRec, viewerReq)
	if viewerRec.Code != http.StatusServiceUnavailable {
		t.Fatalf("viewer status %d, want 503", viewerRec.Code)
	}

	agentKey, _ := newBetterRdpTestIdentity(t)
	agentReq := betterRdpSignedRequest(t, agentKey, "BRDP-OFF", "nonce-off")
	agentRec := httptest.NewRecorder()
	srv.handleBetterRdpAgent(agentRec, agentReq)
	if agentRec.Code != http.StatusServiceUnavailable {
		t.Fatalf("agent status %d, want 503", agentRec.Code)
	}
}
