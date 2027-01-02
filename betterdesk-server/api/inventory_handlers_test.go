package api

// P12 — Go handlers for the inventory screen. They read the shared
// device_inventory/device_telemetry tables, mirror the Node list/detail payload
// shapes and queue the collect-now device command through the telemetry queue.

import (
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

const p12Hardware = `{
	"hostname":"workstation-1",
	"os_name":"Windows",
	"os_version":"11",
	"architecture":"x86_64",
	"kernel":"10.0.22631",
	"cpu":{"brand":"AMD Ryzen 9","logical_cores":16,"usage_percent":37.5},
	"memory":{"total_bytes":17179869184,"used_bytes":8589934592},
	"disks":[
		{"mount_point":"C:","total_gb":512,"used_gb":256},
		{"mount_point":"D:","total_gb":1024,"used_gb":100}
	],
	"network_interfaces":[
		{"name":"Ethernet","mac":"AA:BB:CC:DD:EE:FF","ip_addresses":["192.168.1.10"]}
	]
}`

const p12Software = `{"apps":[{"name":"App1","version":"1.0"},{"name":"App2","version":"2.0"},{"name":"App3","version":"3.0"}]}`

func p12SeedInventory(t *testing.T, database db.Database) {
	t.Helper()
	collector, ok := database.(db.InventoryStore)
	if !ok {
		t.Fatal("test database does not implement db.InventoryStore")
	}
	collectedAt := time.Now().UTC().Add(-30 * time.Minute).Truncate(time.Second)
	if err := collector.UpsertInventory(&db.DeviceInventory{
		DeviceID:    "DEV-1",
		Hardware:    p12Hardware,
		Software:    p12Software,
		CollectedAt: &collectedAt,
	}); err != nil {
		t.Fatalf("UpsertInventory(DEV-1): %v", err)
	}
	if err := collector.UpsertInventory(&db.DeviceInventory{
		DeviceID: "DEV-2",
		Hardware: `{"cpu":{},"memory":{"total_bytes":0}}`,
		Software: `{}`,
	}); err != nil {
		t.Fatalf("UpsertInventory(DEV-2): %v", err)
	}
	timestamp := time.Now().UTC().Add(-5 * time.Minute).Truncate(time.Second)
	if err := collector.UpsertTelemetry(&db.DeviceTelemetry{
		DeviceID:         "DEV-1",
		CPUUsagePercent:  25.5,
		MemoryUsedBytes:  6 << 30,
		MemoryTotalBytes: 16 << 30,
		UptimeSecs:       90061,
		Timestamp:        &timestamp,
	}); err != nil {
		t.Fatalf("UpsertTelemetry(DEV-1): %v", err)
	}
}

func p12SeedPeers(t *testing.T, database db.Database) {
	t.Helper()
	now := time.Now().UTC().Add(-2 * time.Minute)
	for _, p := range []*db.Peer{
		{ID: "DEV-1", Hostname: "workstation-1", OS: "Windows", LastOnline: now},
		{ID: "DEV-2", Hostname: "", OS: "", LastOnline: time.Time{}},
	} {
		if err := database.UpsertPeer(p); err != nil {
			t.Fatalf("UpsertPeer(%s): %v", p.ID, err)
		}
	}
}

func p12SeedOrg(t *testing.T, database db.Database) {
	t.Helper()
	now := time.Now().UTC()
	if err := database.CreateOrganization(&db.Organization{ID: "ORG-1", Name: "Org One", Slug: "org-one", CreatedAt: now}); err != nil {
		t.Fatalf("CreateOrganization: %v", err)
	}
	if err := database.CreateOrgUser(&db.OrgUser{ID: "OU-1", OrgID: "ORG-1", Username: "ops", Role: auth.OrgRoleOperator, CreatedAt: now}); err != nil {
		t.Fatalf("CreateOrgUser: %v", err)
	}
	if err := database.AssignDeviceToOrg(&db.OrgDevice{OrgID: "ORG-1", DeviceID: "DEV-1"}); err != nil {
		t.Fatalf("AssignDeviceToOrg: %v", err)
	}
}

func p12Decode(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode response %q: %v", rec.Body.String(), err)
	}
	return out
}

func p12FindDevice(t *testing.T, devices []any, deviceID string) map[string]any {
	t.Helper()
	for _, item := range devices {
		row, _ := item.(map[string]any)
		if row["device_id"] == deviceID {
			return row
		}
	}
	t.Fatalf("device %q not found in %v", deviceID, devices)
	return nil
}

func TestP12InventoryListMappingAndPagination(t *testing.T) {
	database := testSetupDB(t)
	defer database.Close()
	p12SeedPeers(t, database)
	p12SeedInventory(t, database)
	srv := New(config.DefaultConfig(), database, peer.NewMap(), nil, "test")
	gate := func(handler http.HandlerFunc) http.HandlerFunc {
		return srv.requirePermission(auth.PermDeviceView, handler)
	}

	rec := httptest.NewRecorder()
	gate(srv.handlePanelInventoryList)(rec, p11Request(http.MethodGet, "/api/panel/inventory", "root", auth.RoleSuperAdmin, ""))
	if rec.Code != http.StatusOK {
		t.Fatalf("list status = %d body=%s", rec.Code, rec.Body.String())
	}
	out := p12Decode(t, rec)
	if out["total"] != float64(2) || out["page"] != float64(1) || out["limit"] != float64(50) || out["total_pages"] != float64(1) {
		t.Fatalf("pagination = %v", out)
	}
	devices, _ := out["devices"].([]any)
	if len(devices) != 2 {
		t.Fatalf("devices = %v, want 2", devices)
	}
	row := p12FindDevice(t, devices, "DEV-1")
	if row["hostname"] != "workstation-1" || row["os"] != "Windows 11" || row["cpu"] != "AMD Ryzen 9" ||
		row["cpu_cores"] != float64(16) || row["cpu_usage"] != 37.5 ||
		row["memory_total_mb"] != float64(16384) || row["memory_used_mb"] != float64(8192) ||
		row["disk_count"] != float64(2) || row["software_count"] != float64(3) {
		t.Errorf("DEV-1 row = %v", row)
	}
	if row["last_seen"] == nil || row["collected_at"] == nil {
		t.Errorf("DEV-1 timestamps = last_seen:%v collected_at:%v", row["last_seen"], row["collected_at"])
	}
	if _, hasSource := row["source"]; hasSource {
		t.Errorf("inventory row must not carry source=peer_list: %v", row)
	}
	row2 := p12FindDevice(t, devices, "DEV-2")
	if row2["hostname"] != "DEV-2" || row2["os"] != "" || row2["cpu"] != "Unknown" ||
		row2["cpu_cores"] != float64(0) || row2["cpu_usage"] != nil ||
		row2["memory_total_mb"] != float64(0) || row2["disk_count"] != float64(0) || row2["software_count"] != float64(0) {
		t.Errorf("DEV-2 row = %v", row2)
	}

	// Pagination: page 2 with limit 1 and a page past the end.
	rec = httptest.NewRecorder()
	gate(srv.handlePanelInventoryList)(rec, p11Request(http.MethodGet, "/api/panel/inventory?page=2&limit=1", "root", auth.RoleSuperAdmin, ""))
	out = p12Decode(t, rec)
	if rec.Code != http.StatusOK || out["page"] != float64(2) || out["limit"] != float64(1) || out["total_pages"] != float64(2) {
		t.Fatalf("page 2 = %d %v", rec.Code, out)
	}
	if devices, _ := out["devices"].([]any); len(devices) != 1 {
		t.Fatalf("page 2 devices = %v, want 1", out["devices"])
	}
	rec = httptest.NewRecorder()
	gate(srv.handlePanelInventoryList)(rec, p11Request(http.MethodGet, "/api/panel/inventory?page=9&limit=1", "root", auth.RoleSuperAdmin, ""))
	out = p12Decode(t, rec)
	if rec.Code != http.StatusOK || out["page"] != float64(9) {
		t.Fatalf("past-end page = %d %v", rec.Code, out)
	}
	if devices, _ := out["devices"].([]any); len(devices) != 0 {
		t.Fatalf("past-end devices = %v, want empty", out["devices"])
	}

	// limit is capped at 100; invalid values are rejected with 400.
	rec = httptest.NewRecorder()
	gate(srv.handlePanelInventoryList)(rec, p11Request(http.MethodGet, "/api/panel/inventory?limit=500", "root", auth.RoleSuperAdmin, ""))
	out = p12Decode(t, rec)
	if rec.Code != http.StatusOK || out["limit"] != float64(100) {
		t.Fatalf("capped limit = %d %v", rec.Code, out)
	}
	for _, query := range []string{"page=0", "page=abc", "limit=1.5", "limit=0", "page=-1"} {
		rec = httptest.NewRecorder()
		gate(srv.handlePanelInventoryList)(rec, p11Request(http.MethodGet, "/api/panel/inventory?"+query, "root", auth.RoleSuperAdmin, ""))
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "Invalid pagination parameters") {
			t.Errorf("query %q status = %d body=%s, want 400", query, rec.Code, rec.Body.String())
		}
	}

	// Permission gate: roles without device.view get 403.
	rec = httptest.NewRecorder()
	gate(srv.handlePanelInventoryList)(rec, p11Request(http.MethodGet, "/api/panel/inventory", "pro", auth.RolePro, ""))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("pro list status = %d, want 403", rec.Code)
	}
	// Non-global caller without organization scope fails closed.
	rec = httptest.NewRecorder()
	srv.handlePanelInventoryList(rec, p11Request(http.MethodGet, "/api/panel/inventory", "ghost", auth.RoleOperator, ""))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("operator without org scope status = %d, want 403", rec.Code)
	}
}

func TestP12InventoryListPeerFallback(t *testing.T) {
	database := testSetupDB(t)
	defer database.Close()
	p12SeedPeers(t, database)
	srv := New(config.DefaultConfig(), database, peer.NewMap(), nil, "test")
	gate := func(handler http.HandlerFunc) http.HandlerFunc {
		return srv.requirePermission(auth.PermDeviceView, handler)
	}

	rec := httptest.NewRecorder()
	gate(srv.handlePanelInventoryList)(rec, p11Request(http.MethodGet, "/api/panel/inventory", "root", auth.RoleSuperAdmin, ""))
	if rec.Code != http.StatusOK {
		t.Fatalf("fallback status = %d body=%s", rec.Code, rec.Body.String())
	}
	out := p12Decode(t, rec)
	devices, _ := out["devices"].([]any)
	if len(devices) != 2 || out["total"] != float64(2) {
		t.Fatalf("fallback devices = %v total=%v", devices, out["total"])
	}
	row := p12FindDevice(t, devices, "DEV-1")
	if row["source"] != "peer_list" || row["hostname"] != "workstation-1" || row["os"] != "Windows" || row["last_seen"] == nil || row["collected_at"] != nil {
		t.Errorf("peer fallback row = %v", row)
	}
	row2 := p12FindDevice(t, devices, "DEV-2")
	if row2["hostname"] != "DEV-2" || row2["last_seen"] != nil {
		t.Errorf("peer fallback row without hostname/last_seen = %v", row2)
	}
}

func TestP12InventoryListIsOrgScoped(t *testing.T) {
	database := testSetupDB(t)
	defer database.Close()
	p12SeedPeers(t, database)
	p12SeedInventory(t, database)
	p12SeedOrg(t, database)
	srv := New(config.DefaultConfig(), database, peer.NewMap(), nil, "test")
	gate := func(handler http.HandlerFunc) http.HandlerFunc {
		return srv.requirePermission(auth.PermDeviceView, handler)
	}

	rec := httptest.NewRecorder()
	gate(srv.handlePanelInventoryList)(rec, p11Request(http.MethodGet, "/api/panel/inventory", "ops", auth.RoleOperator, "ORG-1"))
	if rec.Code != http.StatusOK {
		t.Fatalf("org list status = %d body=%s", rec.Code, rec.Body.String())
	}
	out := p12Decode(t, rec)
	devices, _ := out["devices"].([]any)
	if len(devices) != 1 {
		t.Fatalf("org list devices = %v, want only DEV-1", devices)
	}
	if row := p12FindDevice(t, devices, "DEV-1"); row["hostname"] != "workstation-1" {
		t.Errorf("org row = %v", row)
	}
}

func TestP12InventoryDetailAndScope(t *testing.T) {
	database := testSetupDB(t)
	defer database.Close()
	p12SeedPeers(t, database)
	p12SeedInventory(t, database)
	p12SeedOrg(t, database)
	srv := New(config.DefaultConfig(), database, peer.NewMap(), nil, "test")
	gate := func(handler http.HandlerFunc) http.HandlerFunc {
		return srv.requirePermission(auth.PermDeviceView, handler)
	}

	req := p11Request(http.MethodGet, "/api/panel/inventory/DEV-1", "root", auth.RoleSuperAdmin, "")
	req.SetPathValue("deviceId", "DEV-1")
	rec := httptest.NewRecorder()
	gate(srv.handlePanelInventoryDetail)(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("detail status = %d body=%s", rec.Code, rec.Body.String())
	}
	out := p12Decode(t, rec)
	if out["device_id"] != "DEV-1" || out["hostname"] != "workstation-1" || out["os"] != "Windows 11" ||
		out["architecture"] != "x86_64" || out["kernel"] != "10.0.22631" || out["cpu"] != "AMD Ryzen 9" ||
		out["cpu_cores"] != float64(16) || out["cpu_usage"] != 37.5 ||
		out["memory_total_mb"] != float64(16384) || out["memory_used_mb"] != float64(8192) ||
		out["software_count"] != float64(3) {
		t.Errorf("flattened detail = %v", out)
	}
	if disks, _ := out["disks"].([]any); len(disks) != 2 {
		t.Errorf("disks = %v, want 2", out["disks"])
	}
	if nics, _ := out["network_interfaces"].([]any); len(nics) != 1 {
		t.Errorf("network_interfaces = %v, want 1", out["network_interfaces"])
	}
	hardware, _ := out["hardware"].(map[string]any)
	if hardware["hostname"] != "workstation-1" {
		t.Errorf("nested hardware = %v", out["hardware"])
	}
	software, _ := out["software"].(map[string]any)
	if apps, _ := software["apps"].([]any); len(apps) != 3 {
		t.Errorf("nested software = %v", out["software"])
	}
	telemetry, _ := out["telemetry"].(map[string]any)
	if telemetry == nil || telemetry["cpu_usage_percent"] != 25.5 || telemetry["cpu_usage"] != 25.5 ||
		telemetry["uptime"] != float64(90061) || telemetry["uptime_secs"] != float64(90061) ||
		telemetry["memory_total_mb"] != float64(16384) || telemetry["timestamp"] == nil {
		t.Errorf("telemetry = %v", telemetry)
	}

	// Missing inventory returns the Node-compatible 404.
	missing := p11Request(http.MethodGet, "/api/panel/inventory/DEV-NONE", "root", auth.RoleSuperAdmin, "")
	missing.SetPathValue("deviceId", "DEV-NONE")
	rec = httptest.NewRecorder()
	gate(srv.handlePanelInventoryDetail)(rec, missing)
	if rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), "No inventory data for this device") {
		t.Fatalf("missing detail = %d body=%s", rec.Code, rec.Body.String())
	}

	// Org-scoped operator may read DEV-1 but not DEV-2.
	scoped := p11Request(http.MethodGet, "/api/panel/inventory/DEV-1", "ops", auth.RoleOperator, "ORG-1")
	scoped.SetPathValue("deviceId", "DEV-1")
	rec = httptest.NewRecorder()
	gate(srv.handlePanelInventoryDetail)(rec, scoped)
	if rec.Code != http.StatusOK {
		t.Fatalf("org detail status = %d body=%s", rec.Code, rec.Body.String())
	}
	denied := p11Request(http.MethodGet, "/api/panel/inventory/DEV-2", "ops", auth.RoleOperator, "ORG-1")
	denied.SetPathValue("deviceId", "DEV-2")
	rec = httptest.NewRecorder()
	gate(srv.handlePanelInventoryDetail)(rec, denied)
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "Device not in your organization") {
		t.Fatalf("out-of-org detail = %d body=%s", rec.Code, rec.Body.String())
	}
}

func TestP12InventoryCollect(t *testing.T) {
	database := testSetupDB(t)
	defer database.Close()
	p12SeedPeers(t, database)
	p12SeedOrg(t, database)
	srv := New(config.DefaultConfig(), database, peer.NewMap(), nil, "test")
	editGate := func(handler http.HandlerFunc) http.HandlerFunc {
		return srv.requirePermission(auth.PermDeviceEdit, handler)
	}

	req := p11Request(http.MethodPost, "/api/panel/inventory/DEV-1/collect", "root", auth.RoleSuperAdmin, "")
	req.SetPathValue("deviceId", "DEV-1")
	rec := httptest.NewRecorder()
	editGate(srv.handlePanelInventoryCollect)(rec, req)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("collect status = %d body=%s", rec.Code, rec.Body.String())
	}
	out := p12Decode(t, rec)
	if out["accepted"] != true || out["device_id"] != "DEV-1" || out["command_id"] == nil {
		t.Errorf("collect payload = %v", out)
	}

	// Unknown device → 404 device_not_found from the shared telemetry queue.
	missing := p11Request(http.MethodPost, "/api/panel/inventory/NOPE/collect", "root", auth.RoleSuperAdmin, "")
	missing.SetPathValue("deviceId", "NOPE")
	rec = httptest.NewRecorder()
	editGate(srv.handlePanelInventoryCollect)(rec, missing)
	if rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), "device_not_found") {
		t.Fatalf("unknown collect = %d body=%s", rec.Code, rec.Body.String())
	}

	// Roles without device.edit (viewer holds device.view) get 403.
	viewer := p11Request(http.MethodPost, "/api/panel/inventory/DEV-1/collect", "viewer", auth.RoleViewer, "")
	viewer.SetPathValue("deviceId", "DEV-1")
	rec = httptest.NewRecorder()
	editGate(srv.handlePanelInventoryCollect)(rec, viewer)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("viewer collect status = %d, want 403", rec.Code)
	}

	// Org-scoped operator may collect on DEV-1 but not DEV-2.
	scoped := p11Request(http.MethodPost, "/api/panel/inventory/DEV-1/collect", "ops", auth.RoleOperator, "ORG-1")
	scoped.SetPathValue("deviceId", "DEV-1")
	rec = httptest.NewRecorder()
	editGate(srv.handlePanelInventoryCollect)(rec, scoped)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("org collect status = %d body=%s", rec.Code, rec.Body.String())
	}
	denied := p11Request(http.MethodPost, "/api/panel/inventory/DEV-2/collect", "ops", auth.RoleOperator, "ORG-1")
	denied.SetPathValue("deviceId", "DEV-2")
	rec = httptest.NewRecorder()
	editGate(srv.handlePanelInventoryCollect)(rec, denied)
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "Device not in your organization") {
		t.Fatalf("out-of-org collect = %d body=%s", rec.Code, rec.Body.String())
	}
}
