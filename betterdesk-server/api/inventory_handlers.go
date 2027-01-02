package api

import (
	"encoding/json"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/unitronix/betterdesk-server/db"
)

// Inventory screen handlers (plan P12). They read the device_inventory and
// device_telemetry tables shared with the Node console and keep the same payload
// shapes as web-nodejs/routes/inventory.routes.js so the migration window can
// fall back to either console.

// inventoryStore returns the inventory persistence surface when the database
// implements it, writing the error response otherwise.
func (s *Server) inventoryStore(w http.ResponseWriter) (db.InventoryStore, bool) {
	if s.db == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "database unavailable"})
		return nil, false
	}
	store, ok := s.db.(db.InventoryStore)
	if !ok {
		writeInternalError(w, errInventoryStoreUnavailable{}, "InventoryStore")
		return nil, false
	}
	return store, true
}

type errInventoryStoreUnavailable struct{}

func (errInventoryStoreUnavailable) Error() string {
	return "database does not implement InventoryStore"
}

// parseInventoryPagination mirrors parsePagination() in
// web-nodejs/routes/inventory.routes.js: page defaults to 1, limit to 50 (max
// 100); non-digit values, zero or unsafe integers are rejected.
func parseInventoryPagination(r *http.Request) (page int64, limit int64, ok bool) {
	const maxSafeInteger = int64(9007199254740991)
	parse := func(name string, fallback, max int64) (int64, bool) {
		values, present := r.URL.Query()[name]
		if !present {
			return fallback, true
		}
		if len(values) != 1 {
			return 0, false
		}
		raw := values[0]
		if raw == "" {
			return 0, false
		}
		for i := 0; i < len(raw); i++ {
			if raw[i] < '0' || raw[i] > '9' {
				return 0, false
			}
		}
		parsed, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || parsed < 1 || parsed > maxSafeInteger {
			return 0, false
		}
		if parsed > max {
			parsed = max
		}
		return parsed, true
	}
	page, ok = parse("page", 1, maxSafeInteger)
	if !ok {
		return 0, 0, false
	}
	limit, ok = parse("limit", 50, 100)
	if !ok {
		return 0, 0, false
	}
	return page, limit, true
}

func inventoryDecodeMap(raw string) map[string]any {
	if strings.TrimSpace(raw) == "" {
		return map[string]any{}
	}
	var decoded map[string]any
	if err := json.Unmarshal([]byte(raw), &decoded); err != nil || decoded == nil {
		return map[string]any{}
	}
	return decoded
}

func inventoryMapField(m map[string]any, key string) map[string]any {
	if value, ok := m[key].(map[string]any); ok && value != nil {
		return value
	}
	return map[string]any{}
}

func inventoryStringField(m map[string]any, key string) string {
	if value, ok := m[key].(string); ok {
		return value
	}
	return ""
}

func inventoryNumberField(m map[string]any, key string) (float64, bool) {
	if value, ok := m[key].(float64); ok {
		return value, true
	}
	return 0, false
}

func inventorySliceField(m map[string]any, key string) []any {
	if value, ok := m[key].([]any); ok && value != nil {
		return value
	}
	return []any{}
}

func inventoryTimeOrNil(t *time.Time) any {
	if t == nil || t.IsZero() {
		return nil
	}
	return t.UTC().Format(time.RFC3339)
}

func inventoryTimeValue(t time.Time) any {
	if t.IsZero() {
		return nil
	}
	return t.UTC().Format(time.RFC3339)
}

func inventoryBytesToMB(bytes float64) int64 {
	if bytes <= 0 {
		return 0
	}
	return int64(math.Round(bytes / 1048576))
}

// inventoryHardwareView is the flattened subset of the hardware document the
// console consumes. It mirrors what Node derives inline in the list route.
type inventoryHardwareView struct {
	Hostname     string
	OS           string
	Architecture string
	Kernel       string
	Uptime       any
	CPU          string
	CPUCores     int64
	CPUUsage     any
	MemoryTotal  int64
	MemoryUsed   int64
	Disks        []any
	Network      []any
}

func inventoryFlattenHardware(hardware map[string]any) inventoryHardwareView {
	view := inventoryHardwareView{
		Hostname:     inventoryStringField(hardware, "hostname"),
		Architecture: inventoryStringField(hardware, "architecture"),
		Kernel:       inventoryStringField(hardware, "kernel"),
		Uptime:       hardware["uptime"],
		CPU:          "Unknown",
		Disks:        inventorySliceField(hardware, "disks"),
		Network:      inventorySliceField(hardware, "network_interfaces"),
	}
	osName := inventoryStringField(hardware, "os_name")
	osVersion := inventoryStringField(hardware, "os_version")
	view.OS = strings.TrimSpace(osName + " " + osVersion)

	cpu := inventoryMapField(hardware, "cpu")
	if brand := strings.TrimSpace(inventoryStringField(cpu, "brand")); brand != "" {
		view.CPU = brand
	}
	if cores, ok := inventoryNumberField(cpu, "logical_cores"); ok && cores > 0 {
		view.CPUCores = int64(cores)
	}
	if usage, ok := inventoryNumberField(cpu, "usage_percent"); ok {
		view.CPUUsage = usage
	}

	memory := inventoryMapField(hardware, "memory")
	if total, ok := inventoryNumberField(memory, "total_bytes"); ok {
		view.MemoryTotal = inventoryBytesToMB(total)
	}
	if used, ok := inventoryNumberField(memory, "used_bytes"); ok {
		view.MemoryUsed = inventoryBytesToMB(used)
	}
	return view
}

func inventoryListRow(inventory *db.DeviceInventory) map[string]any {
	hardware := inventoryDecodeMap(inventory.Hardware)
	software := inventoryDecodeMap(inventory.Software)
	view := inventoryFlattenHardware(hardware)
	hostname := view.Hostname
	if hostname == "" {
		hostname = inventory.DeviceID
	}
	var receivedAt any
	if !inventory.ReceivedAt.IsZero() {
		receivedAt = inventory.ReceivedAt.UTC().Format(time.RFC3339)
	}
	return map[string]any{
		"device_id":       inventory.DeviceID,
		"hostname":        hostname,
		"os":              view.OS,
		"cpu":             view.CPU,
		"cpu_cores":       view.CPUCores,
		"cpu_usage":       view.CPUUsage,
		"memory_total_mb": view.MemoryTotal,
		"memory_used_mb":  view.MemoryUsed,
		"disk_count":      len(view.Disks),
		"software_count":  len(inventorySliceField(software, "apps")),
		"last_seen":       receivedAt,
		"collected_at":    inventoryTimeOrNil(inventory.CollectedAt),
	}
}

func inventoryPeerFallbackRow(peer *db.Peer) map[string]any {
	hostname := peer.Hostname
	if hostname == "" {
		hostname = peer.ID
	}
	return map[string]any{
		"device_id":       peer.ID,
		"hostname":        hostname,
		"os":              peer.OS,
		"cpu":             "",
		"cpu_cores":       0,
		"cpu_usage":       nil,
		"memory_total_mb": 0,
		"memory_used_mb":  0,
		"disk_count":      0,
		"software_count":  0,
		"last_seen":       inventoryTimeValue(peer.LastOnline),
		"collected_at":    nil,
		"source":          "peer_list",
	}
}

// GET /api/panel/inventory
func (s *Server) handlePanelInventoryList(w http.ResponseWriter, r *http.Request) {
	page, limit, valid := parseInventoryPagination(r)
	if !valid {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Invalid pagination parameters"})
		return
	}
	store, ok := s.inventoryStore(w)
	if !ok {
		return
	}
	peers, ok := s.loadCrossPlatformPeers(w, r)
	if !ok {
		return
	}
	inventories, err := store.ListInventories()
	if err != nil {
		writeInternalError(w, err, "ListInventories")
		return
	}

	// Global callers without a selected organization see every inventory row
	// (Node parity); scoped callers only see devices in their visible peers.
	filterToVisiblePeers := !isGlobalDeviceScopeRole(getRoleFromCtx(r)) || strings.TrimSpace(getOrgIDFromCtx(r)) != ""
	visible := make(map[string]bool, len(peers))
	for _, peer := range peers {
		if peer != nil {
			visible[peer.ID] = true
		}
	}

	devices := make([]map[string]any, 0, len(inventories))
	for _, inventory := range inventories {
		if inventory == nil {
			continue
		}
		if filterToVisiblePeers && !visible[inventory.DeviceID] {
			continue
		}
		devices = append(devices, inventoryListRow(inventory))
	}
	if len(devices) == 0 {
		for _, peer := range peers {
			if peer != nil {
				devices = append(devices, inventoryPeerFallbackRow(peer))
			}
		}
	}

	total := int64(len(devices))
	totalPages := int64(0)
	if total > 0 {
		totalPages = (total + limit - 1) / limit
	}
	// Avoid multiplying an unbounded client-supplied page value.
	start := total
	if page <= totalPages {
		start = (page - 1) * limit
	}
	end := start + limit
	if start > total {
		start = total
	}
	if end > total {
		end = total
	}
	paged := devices[start:end]

	writeJSON(w, http.StatusOK, map[string]any{
		"devices":     paged,
		"total":       total,
		"page":        page,
		"limit":       limit,
		"total_pages": totalPages,
	})
}

// GET /api/panel/inventory/{deviceId}
func (s *Server) handlePanelInventoryDetail(w http.ResponseWriter, r *http.Request) {
	deviceID := strings.TrimSpace(r.PathValue("deviceId"))
	if deviceID == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "device_id_required"})
		return
	}
	store, ok := s.inventoryStore(w)
	if !ok {
		return
	}
	if !s.peerOrgScopeCheck(w, r, deviceID) {
		return
	}
	inventory, err := store.GetInventory(deviceID)
	if err != nil {
		writeInternalError(w, err, "GetInventory")
		return
	}
	if inventory == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "No inventory data for this device"})
		return
	}
	telemetry, err := store.GetTelemetry(deviceID)
	if err != nil {
		writeInternalError(w, err, "GetTelemetry")
		return
	}
	writeJSON(w, http.StatusOK, inventoryDetailPayload(inventory, telemetry))
}

// inventoryDetailPayload keeps the Node response shape ({device_id, hardware,
// software, collected_at, received_at, telemetry}) and also exposes the
// flattened fields the console renders (hostname, os, cpu, memory, disks,
// network_interfaces, software_count) at the top level.
func inventoryDetailPayload(inventory *db.DeviceInventory, telemetry *db.DeviceTelemetry) map[string]any {
	hardware := inventoryDecodeMap(inventory.Hardware)
	software := inventoryDecodeMap(inventory.Software)
	view := inventoryFlattenHardware(hardware)
	hostname := view.Hostname
	if hostname == "" {
		hostname = inventory.DeviceID
	}

	var telemetryPayload any
	if telemetry != nil {
		received := telemetry.ReceivedAt
		telemetryPayload = map[string]any{
			"device_id":          telemetry.DeviceID,
			"cpu_usage_percent":  telemetry.CPUUsagePercent,
			"memory_used_bytes":  telemetry.MemoryUsedBytes,
			"memory_total_bytes": telemetry.MemoryTotalBytes,
			"uptime_secs":        telemetry.UptimeSecs,
			"timestamp":          inventoryTimeOrNil(telemetry.Timestamp),
			"received_at":        inventoryTimeValue(received),
			// Aliases consumed by the Go console detail view.
			"cpu_usage":       telemetry.CPUUsagePercent,
			"uptime":          telemetry.UptimeSecs,
			"memory_used_mb":  inventoryBytesToMB(float64(telemetry.MemoryUsedBytes)),
			"memory_total_mb": inventoryBytesToMB(float64(telemetry.MemoryTotalBytes)),
		}
	}

	return map[string]any{
		"device_id":    inventory.DeviceID,
		"hardware":     hardware,
		"software":     software,
		"collected_at": inventoryTimeOrNil(inventory.CollectedAt),
		"received_at":  inventoryTimeValue(inventory.ReceivedAt),
		"telemetry":    telemetryPayload,
		// Flattened detail fields.
		"hostname":           hostname,
		"os":                 view.OS,
		"architecture":       view.Architecture,
		"kernel":             view.Kernel,
		"uptime":             view.Uptime,
		"cpu":                view.CPU,
		"cpu_cores":          view.CPUCores,
		"cpu_usage":          view.CPUUsage,
		"memory_total_mb":    view.MemoryTotal,
		"memory_used_mb":     view.MemoryUsed,
		"disks":              view.Disks,
		"network_interfaces": view.Network,
		"software_count":     len(inventorySliceField(software, "apps")),
	}
}

// POST /api/panel/inventory/{deviceId}/collect
func (s *Server) handlePanelInventoryCollect(w http.ResponseWriter, r *http.Request) {
	deviceID := strings.TrimSpace(r.PathValue("deviceId"))
	if deviceID == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "device_id_required"})
		return
	}
	if s.db == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "database unavailable"})
		return
	}
	if !s.peerOrgScopeCheck(w, r, deviceID) {
		return
	}
	// queueTelemetryCommand reads the standard {id} path parameter.
	r.SetPathValue("id", deviceID)
	s.queueTelemetryCommand(w, r, "collect.hardware", json.RawMessage(`{}`))
}
