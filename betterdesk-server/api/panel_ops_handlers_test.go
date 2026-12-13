package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"github.com/unitronix/betterdesk-server/auth"
	"github.com/unitronix/betterdesk-server/db"
)

func TestPanelActivityReadAPI(t *testing.T) {
	_, base := panelGroupTestServer(t, 19933)
	response, body := doPanelJSON(t, http.MethodGet, base+"/api/panel/activity", nil)
	if response.StatusCode != http.StatusOK {
		t.Fatalf("activity list status = %d, body = %#v", response.StatusCode, body)
	}
	if summaries, ok := body["summaries"].([]any); !ok || len(summaries) != 0 {
		t.Fatalf("expected empty activity summaries, got %#v", body["summaries"])
	}

	response, body = doPanelJSON(t, http.MethodGet, base+"/api/panel/activity/device-123?limit=10", nil)
	if response.StatusCode != http.StatusOK || body["session_count"] != float64(0) {
		t.Fatalf("activity detail status = %d, body = %#v", response.StatusCode, body)
	}
}

func TestPanelAutomationRuleLifecycle(t *testing.T) {
	_, base := panelGroupTestServer(t, 19934)
	response, body := doPanelJSON(t, http.MethodPost, base+"/api/panel/automation/rules", map[string]any{
		"name": "High CPU", "condition_type": "cpu_usage", "condition_op": "gte",
		"condition_value": 90, "severity": "critical",
	})
	if response.StatusCode != http.StatusCreated {
		t.Fatalf("create rule status = %d, body = %#v", response.StatusCode, body)
	}
	rule, ok := body["rule"].(map[string]any)
	if !ok {
		t.Fatalf("create response omitted rule: %#v", body)
	}
	id := int64(rule["id"].(float64))

	response, body = doPanelJSON(t, http.MethodGet, base+"/api/panel/automation/rules", nil)
	if response.StatusCode != http.StatusOK || len(body["rules"].([]any)) != 1 {
		t.Fatalf("list rules status = %d, body = %#v", response.StatusCode, body)
	}
	response, body = doPanelJSON(t, http.MethodPatch, fmt.Sprintf("%s/api/panel/automation/rules/%d", base, id), map[string]any{
		"enabled": false, "description": "Threshold adjusted",
	})
	if response.StatusCode != http.StatusOK || body["success"] != true {
		t.Fatalf("update rule status = %d, body = %#v", response.StatusCode, body)
	}
	response, body = doPanelJSON(t, http.MethodGet, fmt.Sprintf("%s/api/panel/automation/rules/%d", base, id), nil)
	if response.StatusCode != http.StatusOK || body["enabled"] != false {
		t.Fatalf("get updated rule status = %d, body = %#v", response.StatusCode, body)
	}
	response, body = doPanelJSON(t, http.MethodDelete, fmt.Sprintf("%s/api/panel/automation/rules/%d", base, id), nil)
	if response.StatusCode != http.StatusOK || body["success"] != true {
		t.Fatalf("delete rule status = %d, body = %#v", response.StatusCode, body)
	}
	response, body = doPanelJSON(t, http.MethodGet, fmt.Sprintf("%s/api/panel/automation/rules/%d", base, id), nil)
	if response.StatusCode != http.StatusNotFound {
		t.Fatalf("deleted rule status = %d, body = %#v", response.StatusCode, body)
	}

	response, body = doPanelJSON(t, http.MethodGet, base+"/api/panel/automation/alerts?limit=25", nil)
	if response.StatusCode != http.StatusOK || len(body["alerts"].([]any)) != 0 {
		t.Fatalf("alert history status = %d, body = %#v", response.StatusCode, body)
	}
	response, body = doPanelJSON(t, http.MethodGet, base+"/api/panel/automation/commands?limit=25", nil)
	if response.StatusCode != http.StatusOK || len(body["commands"].([]any)) != 0 {
		t.Fatalf("remote command list status = %d, body = %#v", response.StatusCode, body)
	}
}

func TestPanelSavedReportLifecycle(t *testing.T) {
	_, base := panelGroupTestServer(t, 19935)
	response, body := doPanelJSON(t, http.MethodPost, base+"/api/panel/reports/saved", map[string]any{
		"title": "Fleet summary", "report_type": "devices",
		"filters": map[string]any{"from": "2026-01-01"},
		"payload": map[string]any{"count": 3},
	})
	if response.StatusCode != http.StatusCreated {
		t.Fatalf("create saved report status = %d, body = %#v", response.StatusCode, body)
	}
	id := int64(body["id"].(float64))

	response, body = doPanelJSON(t, http.MethodGet, fmt.Sprintf("%s/api/panel/reports/saved/%d", base, id), nil)
	if response.StatusCode != http.StatusOK || body["title"] != "Fleet summary" {
		t.Fatalf("get saved report status = %d, body = %#v", response.StatusCode, body)
	}
	response, body = doPanelJSON(t, http.MethodPatch, fmt.Sprintf("%s/api/panel/reports/saved/%d", base, id), map[string]any{
		"title": "Fleet summary updated", "payload": map[string]any{"count": 4},
	})
	if response.StatusCode != http.StatusOK || body["success"] != true {
		t.Fatalf("update saved report status = %d, body = %#v", response.StatusCode, body)
	}
	response, body = doPanelJSON(t, http.MethodGet, fmt.Sprintf("%s/api/panel/reports/saved/%d", base, id), nil)
	if response.StatusCode != http.StatusOK || body["title"] != "Fleet summary updated" {
		t.Fatalf("get updated report status = %d, body = %#v", response.StatusCode, body)
	}
	response, body = doPanelJSON(t, http.MethodDelete, fmt.Sprintf("%s/api/panel/reports/saved/%d", base, id), nil)
	if response.StatusCode != http.StatusOK || body["success"] != true {
		t.Fatalf("delete saved report status = %d, body = %#v", response.StatusCode, body)
	}
}

func TestPanelSavedReportWritePermissionIsNarrow(t *testing.T) {
	srv, base := panelGroupTestServer(t, 19936)
	srv.SetPanelTrustSecret(testPanelSecret)
	if err := srv.db.CreateUser(&db.User{
		Username: "viewer-reports", PasswordHash: "hash",
		Role: auth.RoleViewer, AuthProvider: db.AuthProviderLocal,
	}); err != nil {
		t.Fatal(err)
	}
	path := "/api/panel/reports/saved"
	readReq := panelTrustRequest(t, http.MethodGet, base+path, path,
		"viewer-reports", auth.RoleViewer, "nonce-report-read-1", nil)
	readReq.RemoteAddr = "127.0.0.1:5000"
	readResp, err := http.DefaultClient.Do(readReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = readResp.Body.Close()
	if readResp.StatusCode != http.StatusOK {
		t.Fatalf("viewer read status = %d, want 200", readResp.StatusCode)
	}

	writeReq := panelTrustRequest(t, http.MethodPost, base+path, path,
		"viewer-reports", auth.RoleViewer, "nonce-report-write-1",
		[]byte(`{"title":"not allowed","report_type":"devices","filters":{},"payload":{}}`))
	writeReq.RemoteAddr = "127.0.0.1:5000"
	writeResp, err := http.DefaultClient.Do(writeReq)
	if err != nil {
		t.Fatal(err)
	}
	defer writeResp.Body.Close()
	var response map[string]any
	_ = json.NewDecoder(writeResp.Body).Decode(&response)
	if writeResp.StatusCode != http.StatusForbidden {
		t.Fatalf("viewer write status = %d, body = %#v", writeResp.StatusCode, response)
	}
}
