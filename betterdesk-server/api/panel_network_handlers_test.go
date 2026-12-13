package api

import (
	"fmt"
	"net"
	"net/http"
	"testing"
)

func TestPanelNetworkTargetLifecycle(t *testing.T) {
	_, base := panelGroupTestServer(t, 19941)
	response, body := doPanelJSON(t, http.MethodPost, base+"/api/panel/network/targets", map[string]any{
		"name": "Lab gateway", "host": "10.10.67.1", "check_type": "ping", "interval_ms": 60000,
	})
	if response.StatusCode != http.StatusCreated {
		t.Fatalf("create target status = %d, body = %#v", response.StatusCode, body)
	}
	id := int64(body["id"].(float64))
	if body["enabled"] != true || body["check_type"] != "ping" {
		t.Fatalf("created target = %#v", body)
	}

	response, body = doPanelJSON(t, http.MethodGet, base+"/api/panel/network/targets", nil)
	if response.StatusCode != http.StatusOK {
		t.Fatalf("list status = %d, body = %#v", response.StatusCode, body)
	}

	response, body = doPanelJSON(t, http.MethodPost, fmt.Sprintf("%s/api/panel/network/targets/%d/checks", base, id), map[string]any{
		"status": "up", "rtt_ms": 12.5,
	})
	if response.StatusCode != http.StatusCreated {
		t.Fatalf("record check status = %d, body = %#v", response.StatusCode, body)
	}
	response, body = doPanelJSON(t, http.MethodGet, fmt.Sprintf("%s/api/panel/network/targets/%d", base, id), nil)
	if response.StatusCode != http.StatusOK || body["last_status"] != "up" || body["last_latency_ms"] == nil {
		t.Fatalf("target after check status = %d, body = %#v", response.StatusCode, body)
	}
	response, body = doPanelJSON(t, http.MethodGet, base+"/api/panel/network/stats", nil)
	if response.StatusCode != http.StatusOK || body["up"] != float64(1) {
		t.Fatalf("stats status = %d, body = %#v", response.StatusCode, body)
	}

	response, body = doPanelJSON(t, http.MethodPatch, fmt.Sprintf("%s/api/panel/network/targets/%d", base, id), map[string]any{
		"enabled": false,
	})
	if response.StatusCode != http.StatusOK || body["enabled"] != false {
		t.Fatalf("update status = %d, body = %#v", response.StatusCode, body)
	}
	response, body = doPanelJSON(t, http.MethodDelete, fmt.Sprintf("%s/api/panel/network/targets/%d", base, id), nil)
	if response.StatusCode != http.StatusOK || body["status"] != "deleted" {
		t.Fatalf("delete status = %d, body = %#v", response.StatusCode, body)
	}
}

func TestPanelNetworkRunCheck(t *testing.T) {
	_, base := panelGroupTestServer(t, 19943)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer listener.Close()
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			_ = conn.Close()
		}
	}()
	port := listener.Addr().(*net.TCPAddr).Port

	response, body := doPanelJSON(t, http.MethodPost, base+"/api/panel/network/targets", map[string]any{
		"name": "loopback", "host": "127.0.0.1", "port": port, "check_type": "tcp", "timeout_ms": 2000,
	})
	if response.StatusCode != http.StatusCreated {
		t.Fatalf("create tcp target status = %d, body = %#v", response.StatusCode, body)
	}
	id := int64(body["id"].(float64))

	response, body = doPanelJSON(t, http.MethodPost, fmt.Sprintf("%s/api/panel/network/targets/%d/run-check", base, id), nil)
	if response.StatusCode != http.StatusCreated || body["status"] != "up" || body["rtt_ms"] == nil {
		t.Fatalf("run tcp check status = %d, body = %#v", response.StatusCode, body)
	}
	response, body = doPanelJSON(t, http.MethodGet, fmt.Sprintf("%s/api/panel/network/targets/%d", base, id), nil)
	if response.StatusCode != http.StatusOK || body["last_status"] != "up" {
		t.Fatalf("target after run status = %d, body = %#v", response.StatusCode, body)
	}

	response, body = doPanelJSON(t, http.MethodPost, base+"/api/panel/network/targets", map[string]any{
		"name": "icmp", "host": "127.0.0.1", "check_type": "ping",
	})
	if response.StatusCode != http.StatusCreated {
		t.Fatalf("create ping target status = %d, body = %#v", response.StatusCode, body)
	}
	pingID := int64(body["id"].(float64))
	response, body = doPanelJSON(t, http.MethodPost, fmt.Sprintf("%s/api/panel/network/targets/%d/run-check", base, pingID), nil)
	if response.StatusCode != http.StatusBadRequest {
		t.Fatalf("run ping check status = %d, body = %#v", response.StatusCode, body)
	}
	if message, _ := body["error"].(string); message == "" {
		t.Fatalf("run ping check returned no error message: %#v", body)
	}
}

func TestPanelDataGuardLifecycle(t *testing.T) {
	_, base := panelGroupTestServer(t, 19942)
	response, body := doPanelJSON(t, http.MethodPost, base+"/api/panel/dataguard/policies", map[string]any{
		"name": "Block USB", "action": "block", "rules": []any{map[string]any{"rule_type": "usb"}},
	})
	if response.StatusCode != http.StatusCreated {
		t.Fatalf("create policy status = %d, body = %#v", response.StatusCode, body)
	}
	id := int64(body["id"].(float64))
	rules, ok := body["rules"].([]any)
	if !ok || len(rules) != 1 {
		t.Fatalf("rules = %#v", body["rules"])
	}

	response, body = doPanelJSON(t, http.MethodPost, base+"/api/panel/dataguard/events", map[string]any{
		"device_id": "dev-1", "event_source": "usb", "action": "block", "policy_id": id,
	})
	if response.StatusCode != http.StatusCreated {
		t.Fatalf("create event status = %d, body = %#v", response.StatusCode, body)
	}
	response, body = doPanelJSON(t, http.MethodGet, base+"/api/panel/dataguard/stats", nil)
	if response.StatusCode != http.StatusOK || body["blocked"] != float64(1) || body["usb_events"] != float64(1) {
		t.Fatalf("stats status = %d, body = %#v", response.StatusCode, body)
	}
	response, body = doPanelJSON(t, http.MethodDelete, fmt.Sprintf("%s/api/panel/dataguard/policies/%d", base, id), nil)
	if response.StatusCode != http.StatusOK || body["ok"] != true {
		t.Fatalf("delete policy status = %d, body = %#v", response.StatusCode, body)
	}
}
