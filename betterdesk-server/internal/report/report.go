// Package report generates console reports from existing database surfaces.
//
// Generators are plain functions over db.Database: the same code serves the
// JSON preview and the CSV export, so both stay in sync. Report types are
// only listed when their data source is available on the active engine.
package report

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/unitronix/betterdesk-server/db"
)

// MaxRows caps how many detail rows one report returns or exports.
const MaxRows = 5000

// Filters narrows report data. Dates accept ISO 8601 dates or timestamps.
type Filters struct {
	From     string `json:"from,omitempty"`
	To       string `json:"to,omitempty"`
	DeviceID string `json:"device_id,omitempty"`
	Limit    int    `json:"limit,omitempty"`
}

// Type describes one report type offered by the console.
type Type struct {
	Type  string `json:"type"`
	Label string `json:"label"`
}

// Result is one generated report. Header and Rows carry the detail table for
// the console preview and the CSV export.
type Result struct {
	Type        string         `json:"type"`
	Label       string         `json:"label"`
	GeneratedAt string         `json:"generated_at"`
	Filters     Filters        `json:"filters"`
	RowCount    int            `json:"row_count"`
	Data        map[string]any `json:"data"`
	Header      []string       `json:"header"`
	Rows        [][]string     `json:"rows"`
}

// UnknownTypeError is returned for report types the console does not ship.
type UnknownTypeError struct{ Type string }

func (e *UnknownTypeError) Error() string { return "unknown report type: " + e.Type }

// UnsupportedError reports that the active database engine cannot serve a type.
type UnsupportedError struct{ Type string }

func (e *UnsupportedError) Error() string {
	return "report type is unavailable on this database engine: " + e.Type
}

// Types lists the report types this binary can generate, after probing the
// active database for the optional panel stores.
func Types(database db.Database) []Type {
	out := []Type{
		{Type: "devices", Label: "Device Summary"},
		{Type: "security", Label: "Security Summary"},
	}
	if _, ok := database.(db.PanelActivityStore); ok {
		out = append(out, Type{Type: "activity", Label: "Activity Summary"})
	}
	if _, ok := database.(db.PanelTicketStore); ok {
		out = append(out, Type{Type: "tickets", Label: "Ticket Report"})
	}
	if _, ok := database.(db.PanelNetworkStore); ok {
		out = append(out, Type{Type: "network", Label: "Network Report"})
	}
	if _, ok := database.(db.PanelDataGuardStore); ok {
		out = append(out, Type{Type: "dataguard", Label: "DataGuard Report"})
	}
	if _, ok := database.(db.PanelAutomationStore); ok {
		out = append(out, Type{Type: "alerts", Label: "Alert Report"})
	}
	return out
}

// Generate builds one report.
func Generate(database db.Database, reportType string, filters Filters) (*Result, error) {
	filters.From = strings.TrimSpace(filters.From)
	filters.To = strings.TrimSpace(filters.To)
	filters.DeviceID = strings.TrimSpace(filters.DeviceID)
	if filters.Limit <= 0 || filters.Limit > MaxRows {
		filters.Limit = MaxRows
	}

	result := &Result{
		Type:        reportType,
		GeneratedAt: time.Now().UTC().Format(time.RFC3339),
		Filters:     filters,
		Data:        map[string]any{},
	}

	var err error
	switch reportType {
	case "devices":
		result.Label = "Device Summary"
		err = generateDevices(database, result)
	case "activity":
		result.Label = "Activity Summary"
		err = generateActivity(database, result)
	case "tickets":
		result.Label = "Ticket Report"
		err = generateTickets(database, result)
	case "network":
		result.Label = "Network Report"
		err = generateNetwork(database, result)
	case "dataguard":
		result.Label = "DataGuard Report"
		err = generateDataGuard(database, result)
	case "alerts":
		result.Label = "Alert Report"
		err = generateAlerts(database, result)
	case "security":
		result.Label = "Security Summary"
		err = generateSecurity(database, result)
	default:
		return nil, &UnknownTypeError{Type: reportType}
	}
	if err != nil {
		return nil, err
	}
	result.RowCount = len(result.Rows)
	return result, nil
}

func rowLimit(rows [][]string, limit int) [][]string {
	if limit <= 0 || len(rows) <= limit {
		return rows
	}
	return rows[:limit]
}

func text(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

func generateDevices(database db.Database, result *Result) error {
	peers, err := database.ListPeers(false)
	if err != nil {
		return err
	}
	platforms := map[string]int{}
	var online, banned, disabled int
	rows := make([][]string, 0, len(peers))
	for _, peer := range peers {
		platform := peer.OS
		if platform == "" {
			platform = "Unknown"
		}
		platforms[platform]++
		isOnline := strings.EqualFold(peer.Status, "ONLINE")
		if isOnline {
			online++
		}
		if peer.Banned {
			banned++
		}
		if peer.Disabled {
			disabled++
		}
		lastOnline := ""
		if !peer.LastOnline.IsZero() {
			lastOnline = peer.LastOnline.UTC().Format(time.RFC3339)
		}
		rows = append(rows, []string{
			peer.ID, peer.DisplayName, peer.Hostname, platform, peer.Version,
			peer.Status, fmt.Sprintf("%t", peer.Banned), lastOnline,
		})
	}
	result.Data = map[string]any{
		"total_devices":         len(peers),
		"online":                online,
		"offline":               len(peers) - online,
		"banned":                banned,
		"disabled":              disabled,
		"platform_distribution": platforms,
	}
	result.Header = []string{"id", "display_name", "hostname", "os", "version", "status", "banned", "last_online"}
	result.Rows = rowLimit(rows, result.Filters.Limit)
	return nil
}

func generateActivity(database db.Database, result *Result) error {
	store, ok := database.(db.PanelActivityStore)
	if !ok {
		return &UnsupportedError{Type: "activity"}
	}
	summaries, err := store.ListPanelActivitySummaries(result.Filters.From, result.Filters.To)
	if err != nil {
		return err
	}
	var active, idle, sessions int64
	rows := make([][]string, 0, len(summaries))
	for _, summary := range summaries {
		if result.Filters.DeviceID != "" && summary.DeviceID != result.Filters.DeviceID {
			continue
		}
		active += summary.TotalActiveSecs
		idle += summary.IdleSeconds
		sessions += summary.SessionCount
		rows = append(rows, []string{
			summary.DeviceID, fmt.Sprintf("%d", summary.TotalActiveSecs),
			fmt.Sprintf("%d", summary.IdleSeconds), fmt.Sprintf("%d", summary.SessionCount),
			summary.ReportedAt,
		})
	}
	result.Data = map[string]any{
		"total_devices_with_activity": len(rows),
		"total_active_seconds":        active,
		"total_idle_seconds":          idle,
		"total_sessions":              sessions,
	}
	result.Header = []string{"device_id", "active_seconds", "idle_seconds", "sessions", "reported_at"}
	result.Rows = rowLimit(rows, result.Filters.Limit)
	return nil
}

func withinRange(createdAt string, filters Filters) bool {
	if filters.From != "" && createdAt < filters.From {
		return false
	}
	if filters.To != "" && createdAt > filters.To {
		return false
	}
	return true
}

func generateTickets(database db.Database, result *Result) error {
	store, ok := database.(db.PanelTicketStore)
	if !ok {
		return &UnsupportedError{Type: "tickets"}
	}
	tickets, err := store.ListPanelTickets(db.PanelTicketFilter{DeviceID: result.Filters.DeviceID})
	if err != nil {
		return err
	}
	stats, err := store.GetPanelTicketStats()
	if err != nil {
		return err
	}
	rows := make([][]string, 0, len(tickets))
	for _, ticket := range tickets {
		if !withinRange(ticket.CreatedAt, result.Filters) {
			continue
		}
		rows = append(rows, []string{
			fmt.Sprintf("%d", ticket.ID), ticket.Title, ticket.Status, ticket.Priority,
			ticket.Category, ticket.CreatedBy, text(ticket.AssignedTo), text(ticket.DeviceID),
			ticket.CreatedAt, ticket.UpdatedAt,
		})
	}
	result.Data = map[string]any{
		"stats":      stats,
		"total_rows": len(rows),
	}
	result.Header = []string{"id", "title", "status", "priority", "category", "created_by", "assigned_to", "device_id", "created_at", "updated_at"}
	result.Rows = rowLimit(rows, result.Filters.Limit)
	return nil
}

func generateNetwork(database db.Database, result *Result) error {
	store, ok := database.(db.PanelNetworkStore)
	if !ok {
		return &UnsupportedError{Type: "network"}
	}
	targets, err := store.ListPanelNetworkTargets(db.PanelNetworkTargetFilter{})
	if err != nil {
		return err
	}
	var up, down int
	summaries := make([]map[string]any, 0, len(targets))
	rows := make([][]string, 0, len(targets))
	for _, target := range targets {
		status := text(target.LastStatus)
		if status == "up" {
			up++
		} else if status == "down" {
			down++
		}
		endpoint := text(target.URL)
		if endpoint == "" && target.Host != "" {
			endpoint = target.Host
			if target.Port != nil && *target.Port > 0 {
				endpoint = fmt.Sprintf("%s:%d", target.Host, *target.Port)
			}
		}
		summaries = append(summaries, map[string]any{
			"id": target.ID, "name": target.Name, "check_type": target.CheckType,
			"endpoint": endpoint, "enabled": target.Enabled, "last_status": status,
		})
		rtt := ""
		if target.LastRttMs != nil {
			rtt = fmt.Sprintf("%.1f", *target.LastRttMs)
		}
		rows = append(rows, []string{
			target.Name, target.CheckType, endpoint, fmt.Sprintf("%t", target.Enabled),
			status, rtt, text(target.LastCheckAt),
		})
	}
	result.Data = map[string]any{
		"total_targets": len(targets),
		"up":            up,
		"down":          down,
		"unknown":       len(targets) - up - down,
		"targets":       summaries,
	}
	result.Header = []string{"name", "check_type", "endpoint", "enabled", "last_status", "last_rtt_ms", "last_check_at"}
	result.Rows = rowLimit(rows, result.Filters.Limit)
	return nil
}

func generateDataGuard(database db.Database, result *Result) error {
	store, ok := database.(db.PanelDataGuardStore)
	if !ok {
		return &UnsupportedError{Type: "dataguard"}
	}
	policies, err := store.ListPanelDlpPolicies()
	if err != nil {
		return err
	}
	events, err := store.ListPanelDlpEvents(db.PanelDlpEventFilter{
		DeviceID: result.Filters.DeviceID,
		From:     result.Filters.From,
		To:       result.Filters.To,
		Limit:    result.Filters.Limit,
	})
	if err != nil {
		return err
	}
	stats, err := store.PanelDlpEventStats()
	if err != nil {
		return err
	}
	rows := make([][]string, 0, len(events))
	for _, event := range events {
		rows = append(rows, []string{
			event.CreatedAt, event.DeviceID, event.EventSource, event.EventType,
			event.PolicyName, event.Action, event.Details,
		})
	}
	result.Data = map[string]any{
		"policy_count": len(policies),
		"stats":        stats,
	}
	result.Header = []string{"created_at", "device_id", "event_source", "event_type", "policy_name", "action", "details"}
	result.Rows = rowLimit(rows, result.Filters.Limit)
	return nil
}

func generateAlerts(database db.Database, result *Result) error {
	store, ok := database.(db.PanelAutomationStore)
	if !ok {
		return &UnsupportedError{Type: "alerts"}
	}
	history, err := store.ListPanelAlertHistory(db.PanelAlertFilter{
		DeviceID: result.Filters.DeviceID,
		Limit:    result.Filters.Limit,
	})
	if err != nil {
		return err
	}
	severity := map[string]int{}
	rows := make([][]string, 0, len(history))
	for _, alert := range history {
		severity[alert.Severity]++
		rows = append(rows, []string{
			alert.TriggeredAt, alert.RuleName, text(alert.DeviceID), alert.Severity,
			alert.Message, fmt.Sprintf("%t", alert.Acknowledged), text(alert.AcknowledgedBy),
		})
	}
	result.Data = map[string]any{
		"total_alerts": len(history),
		"by_severity":  severity,
	}
	result.Header = []string{"triggered_at", "rule", "device_id", "severity", "message", "acknowledged", "acknowledged_by"}
	result.Rows = rowLimit(rows, result.Filters.Limit)
	return nil
}

func generateSecurity(database db.Database, result *Result) error {
	peers, err := database.ListPeers(false)
	if err != nil {
		return err
	}
	var banned, disabled int
	for _, peer := range peers {
		if peer.Banned {
			banned++
		}
		if peer.Disabled {
			disabled++
		}
	}
	keys, err := database.ListAPIKeys()
	if err != nil {
		return err
	}
	rows := make([][]string, 0, len(keys))
	for _, key := range keys {
		rows = append(rows, []string{key.Name, key.Role, key.KeyPrefix, key.CreatedAt, key.ExpiresAt, key.LastUsed})
	}
	data := map[string]any{
		"total_devices":    len(peers),
		"banned_devices":   banned,
		"disabled_devices": disabled,
		"api_keys":         len(keys),
	}
	if store, ok := database.(db.PanelDataGuardStore); ok {
		if stats, err := store.PanelDlpEventStats(); err == nil {
			data["dlp"] = stats
		}
	}
	result.Data = data
	result.Header = []string{"key_name", "role", "key_prefix", "created_at", "expires_at", "last_used"}
	result.Rows = rowLimit(rows, result.Filters.Limit)
	return nil
}

// SortedPlatformKeys is a helper for callers that render platform maps.
func SortedPlatformKeys(platforms map[string]int) []string {
	keys := make([]string, 0, len(platforms))
	for key := range platforms {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}
