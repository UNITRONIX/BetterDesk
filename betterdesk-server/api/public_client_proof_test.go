package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/unitronix/betterdesk-server/config"
	"github.com/unitronix/betterdesk-server/db"
	"github.com/unitronix/betterdesk-server/peer"
)

func TestUnsignedHeartbeatOmitsStrategyAndMetrics(t *testing.T) {
	database := testSetupDB(t)
	defer database.Close()
	if err := database.UpsertPeer(&db.Peer{ID: "HBPROOF1", Status: "OFFLINE", Hostname: "desk"}); err != nil {
		t.Fatal(err)
	}
	_ = database.SaveAccessPolicy(&db.AccessPolicy{
		PeerID:            "HBPROOF1",
		UnattendedEnabled: true,
		PasswordHash:      "LOCAL_ONLY",
	})

	cfg := config.DefaultConfig()
	cfg.APIPort = 0
	srv := New(cfg, database, peer.NewMap(), nil, "1.0.0-test")

	body, _ := json.Marshal(map[string]any{
		"id":     "HBPROOF1",
		"cpu":    77.0,
		"memory": 12.0,
	})
	req := httptest.NewRequest(http.MethodPost, "/api/heartbeat", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	srv.handleClientHeartbeat(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status %d body %s", rec.Code, rec.Body.String())
	}
	var resp map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if _, ok := resp["strategy"]; ok {
		t.Fatalf("unsigned heartbeat leaked strategy: %#v", resp)
	}
	if _, ok := resp["access_policy"]; ok {
		t.Fatalf("unsigned heartbeat leaked access_policy: %#v", resp)
	}
	if _, ok := resp["telemetry_commands"]; ok {
		t.Fatalf("unsigned heartbeat leaked telemetry_commands: %#v", resp)
	}

	metrics, err := database.GetPeerMetrics("HBPROOF1", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(metrics) != 0 {
		t.Fatalf("unsigned heartbeat stored metrics: %#v", metrics)
	}
}

func TestAuditConnPostRejectsAnonymous(t *testing.T) {
	database := testSetupDB(t)
	defer database.Close()
	cfg := config.DefaultConfig()
	srv := New(cfg, database, peer.NewMap(), nil, "1.0.0-test")

	body, _ := json.Marshal(map[string]any{"host_id": "H1", "action": "connect", "conn_type": 0})
	req := httptest.NewRequest(http.MethodPost, "/api/audit/conn", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	srv.handleAuditConnPost(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d %s", rec.Code, rec.Body.String())
	}
}

func TestPubKeyOmitsHex(t *testing.T) {
	cfg, cleanup := startTestServer(t, 19911)
	defer cleanup()

	resp, err := http.Get("http://127.0.0.1:19911/api/server/pubkey")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	if out["key"] == nil || out["key"] == "" {
		t.Fatalf("missing key: %#v", out)
	}
	if _, ok := out["key_hex"]; ok {
		t.Fatalf("key_hex must not be returned: %#v", out)
	}
	_ = cfg
}
