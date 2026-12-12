package api

import (
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/unitronix/betterdesk-server/auth"
	"github.com/unitronix/betterdesk-server/db"
	"github.com/unitronix/betterdesk-server/routereg"
)

const panelOpsMaxBody = 2 << 20

var panelAlertConditionTypes = map[string]bool{
	"cpu_usage": true, "memory_usage": true, "disk_usage": true,
	"offline_duration": true, "idle_duration": true, "custom": true,
}
var panelAlertOperators = map[string]bool{
	"gt": true, "gte": true, "lt": true, "lte": true, "eq": true, "neq": true,
}
var panelAlertSeverities = map[string]bool{
	"info": true, "warning": true, "critical": true,
}

func (s *Server) getPanelActivityStore() (db.PanelActivityStore, bool) {
	if s.panelActivityConfigured {
		return s.panelActivityStore, s.panelActivityStore != nil
	}
	store, ok := s.db.(db.PanelActivityStore)
	return store, ok
}

func (s *Server) getPanelAutomationStore() (db.PanelAutomationStore, bool) {
	if s.panelAutomationConfigured {
		return s.panelAutomationStore, s.panelAutomationStore != nil
	}
	store, ok := s.db.(db.PanelAutomationStore)
	return store, ok
}

func (s *Server) getPanelReportsStore() (db.PanelReportsStore, bool) {
	if s.panelReportsConfigured {
		return s.panelReportsStore, s.panelReportsStore != nil
	}
	store, ok := s.db.(db.PanelReportsStore)
	return store, ok
}

func (s *Server) registerPanelOpsRoutes(rs *routereg.Set) {
	activityRead := func(handler http.HandlerFunc) http.HandlerFunc {
		return s.requirePermission(auth.PermAuditView, handler)
	}
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/panel/activity", "perm:audit.view", activityRead(s.handlePanelActivityList))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/panel/activity/{id}", "perm:audit.view", activityRead(s.handlePanelActivityDevice))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/panel/activity/{id}/top", "perm:audit.view", activityRead(s.handlePanelActivityTop))

	automationRead := func(handler http.HandlerFunc) http.HandlerFunc {
		return s.requirePermission(auth.PermDeviceView, handler)
	}
	automationWrite := func(handler http.HandlerFunc) http.HandlerFunc {
		return s.requirePermission(auth.PermServerConfig, handler)
	}
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/panel/automation/rules", "perm:device.view", automationRead(s.handlePanelAlertRulesList))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "POST /api/panel/automation/rules", "perm:server.config", automationWrite(s.handlePanelAlertRuleCreate))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/panel/automation/rules/{id}", "perm:device.view", automationRead(s.handlePanelAlertRuleGet))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "PATCH /api/panel/automation/rules/{id}", "perm:server.config", automationWrite(s.handlePanelAlertRuleUpdate))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "DELETE /api/panel/automation/rules/{id}", "perm:server.config", automationWrite(s.handlePanelAlertRuleDelete))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/panel/automation/alerts", "perm:device.view", automationRead(s.handlePanelAlertHistory))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "POST /api/panel/automation/alerts/{id}/ack", "perm:device.view", automationRead(s.handlePanelAlertAcknowledge))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/panel/automation/commands", "perm:device.view", automationRead(s.handlePanelRemoteCommandsList))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/panel/automation/commands/{id}", "perm:device.view", automationRead(s.handlePanelRemoteCommandGet))

	reportRead := func(handler http.HandlerFunc) http.HandlerFunc {
		return s.requirePermission(auth.PermMetricsView, handler)
	}
	reportWrite := func(handler http.HandlerFunc) http.HandlerFunc {
		return s.requirePermission(auth.PermReportManage, handler)
	}
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/panel/reports/saved", "perm:metrics.view", reportRead(s.handlePanelSavedReportsList))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/panel/reports/saved/{id}", "perm:metrics.view", reportRead(s.handlePanelSavedReportGet))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "POST /api/panel/reports/saved", "perm:report.manage", reportWrite(s.handlePanelSavedReportCreate))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "PATCH /api/panel/reports/saved/{id}", "perm:report.manage", reportWrite(s.handlePanelSavedReportUpdate))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "DELETE /api/panel/reports/saved/{id}", "perm:report.manage", reportWrite(s.handlePanelSavedReportDelete))
}

func parsePanelOpsID(w http.ResponseWriter, r *http.Request, kind string) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id < 1 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid " + kind + " id"})
		return 0, false
	}
	return id, true
}

func panelOpsDateFilter(w http.ResponseWriter, raw, name string) (string, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", true
	}
	if _, err := time.Parse(time.RFC3339Nano, raw); err == nil {
		return raw, true
	}
	if _, err := time.Parse("2006-01-02", raw); err == nil {
		return raw, true
	}
	writeJSON(w, http.StatusBadRequest, map[string]string{"error": name + " must be an ISO 8601 date or timestamp"})
	return "", false
}

func boundedPanelQueryInt(w http.ResponseWriter, raw, name string, fallback, max int) (int, bool) {
	if strings.TrimSpace(raw) == "" {
		return fallback, true
	}
	value, err := strconv.Atoi(raw)
	if err != nil || value < 1 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": name + " must be a positive integer"})
		return 0, false
	}
	if value > max {
		value = max
	}
	return value, true
}

func (s *Server) handlePanelActivityList(w http.ResponseWriter, r *http.Request) {
	store, ok := s.getPanelActivityStore()
	if !ok {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "activity storage is unavailable"})
		return
	}
	from, ok := panelOpsDateFilter(w, r.URL.Query().Get("from"), "from")
	if !ok {
		return
	}
	to, ok := panelOpsDateFilter(w, r.URL.Query().Get("to"), "to")
	if !ok {
		return
	}
	summaries, err := store.ListPanelActivitySummaries(from, to)
	if err != nil {
		writeInternalError(w, err, "ListPanelActivitySummaries")
		return
	}
	type summaryView struct {
		DeviceID        string `json:"device_id"`
		Hostname        string `json:"hostname"`
		IdleSeconds     int64  `json:"idle_seconds"`
		SessionCount    int64  `json:"session_count"`
		TotalActiveSecs int64  `json:"total_active_secs"`
		DetailCount     int64  `json:"detail_count"`
		ReportedAt      string `json:"reported_at"`
		ReceivedAt      string `json:"received_at"`
	}
	out := make([]summaryView, 0, len(summaries))
	for _, item := range summaries {
		hostname := item.DeviceID
		if peer, err := s.db.GetPeer(item.DeviceID); err == nil && peer != nil {
			if strings.TrimSpace(peer.Note) != "" {
				hostname = peer.Note
			} else if strings.TrimSpace(peer.Hostname) != "" {
				hostname = peer.Hostname
			}
		}
		out = append(out, summaryView{
			DeviceID: item.DeviceID, Hostname: hostname, IdleSeconds: item.IdleSeconds,
			SessionCount: item.SessionCount, TotalActiveSecs: item.TotalActiveSecs,
			DetailCount: item.DetailCount, ReportedAt: item.ReportedAt, ReceivedAt: item.ReceivedAt,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"summaries": out, "total": len(out)})
}

func (s *Server) handlePanelActivityDevice(w http.ResponseWriter, r *http.Request) {
	store, ok := s.getPanelActivityStore()
	if !ok {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "activity storage is unavailable"})
		return
	}
	deviceID := strings.TrimSpace(r.PathValue("id"))
	if deviceID == "" || len(deviceID) > 255 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid device id"})
		return
	}
	from, ok := panelOpsDateFilter(w, r.URL.Query().Get("from"), "from")
	if !ok {
		return
	}
	to, ok := panelOpsDateFilter(w, r.URL.Query().Get("to"), "to")
	if !ok {
		return
	}
	limit, ok := boundedPanelQueryInt(w, r.URL.Query().Get("limit"), "limit", 100, 500)
	if !ok {
		return
	}
	sessions, err := store.ListPanelActivitySessions(deviceID, from, to, limit)
	if err != nil {
		writeInternalError(w, err, "ListPanelActivitySessions")
		return
	}
	summaries, err := store.ListPanelActivityDeviceSummaries(deviceID, from, to)
	if err != nil {
		writeInternalError(w, err, "ListPanelActivityDeviceSummaries")
		return
	}
	hostname := deviceID
	if peer, err := s.db.GetPeer(deviceID); err == nil && peer != nil {
		if strings.TrimSpace(peer.Note) != "" {
			hostname = peer.Note
		} else if strings.TrimSpace(peer.Hostname) != "" {
			hostname = peer.Hostname
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"device_id": deviceID, "hostname": hostname, "sessions": sessions,
		"summaries": summaries, "session_count": len(sessions),
	})
}

func (s *Server) handlePanelActivityTop(w http.ResponseWriter, r *http.Request) {
	store, ok := s.getPanelActivityStore()
	if !ok {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "activity storage is unavailable"})
		return
	}
	deviceID := strings.TrimSpace(r.PathValue("id"))
	if deviceID == "" || len(deviceID) > 255 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid device id"})
		return
	}
	from, ok := panelOpsDateFilter(w, r.URL.Query().Get("from"), "from")
	if !ok {
		return
	}
	to, ok := panelOpsDateFilter(w, r.URL.Query().Get("to"), "to")
	if !ok {
		return
	}
	limit, ok := boundedPanelQueryInt(w, r.URL.Query().Get("limit"), "limit", 10, 100)
	if !ok {
		return
	}
	apps, err := store.ListPanelActivityTopApps(deviceID, from, to, limit)
	if err != nil {
		writeInternalError(w, err, "ListPanelActivityTopApps")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"device_id": deviceID, "top_apps": apps})
}

func (s *Server) handlePanelAlertRulesList(w http.ResponseWriter, r *http.Request) {
	store, ok := s.getPanelAutomationStore()
	if !ok {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "automation storage is unavailable"})
		return
	}
	filter := db.PanelAlertRuleFilter{ConditionType: r.URL.Query().Get("condition_type")}
	if raw := r.URL.Query().Get("enabled"); raw != "" {
		value, err := strconv.ParseBool(raw)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "enabled must be true or false"})
			return
		}
		filter.Enabled = &value
	}
	rules, err := store.ListPanelAlertRules(filter)
	if err != nil {
		writeInternalError(w, err, "ListPanelAlertRules")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"rules": rules, "total": len(rules)})
}

func (s *Server) handlePanelAlertRuleGet(w http.ResponseWriter, r *http.Request) {
	store, ok := s.getPanelAutomationStore()
	if !ok {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "automation storage is unavailable"})
		return
	}
	id, ok := parsePanelOpsID(w, r, "rule")
	if !ok {
		return
	}
	item, err := store.GetPanelAlertRule(id)
	if err != nil {
		writeInternalError(w, err, "GetPanelAlertRule")
		return
	}
	if item == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "Rule not found"})
		return
	}
	writeJSON(w, http.StatusOK, item)
}

type panelAlertRuleBody struct {
	Name           string   `json:"name"`
	Description    string   `json:"description"`
	Enabled        *bool    `json:"enabled"`
	ConditionType  string   `json:"condition_type"`
	ConditionOp    string   `json:"condition_op"`
	ConditionValue *float64 `json:"condition_value"`
	Severity       string   `json:"severity"`
	ScopeDeviceID  *string  `json:"scope_device_id"`
	CooldownSecs   *int64   `json:"cooldown_secs"`
	NotifyEmails   string   `json:"notify_emails"`
}

func validatePanelAlertRuleBody(w http.ResponseWriter, body *panelAlertRuleBody, create bool) bool {
	body.Name = strings.TrimSpace(body.Name)
	if create && body.Name == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Rule name is required"})
		return false
	}
	if len(body.Name) > 200 || len(body.Description) > 5000 || len(body.NotifyEmails) > 2000 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "rule text exceeds the allowed length"})
		return false
	}
	if create || body.ConditionType != "" {
		if !panelAlertConditionTypes[body.ConditionType] {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid condition_type"})
			return false
		}
	}
	if body.ConditionOp != "" && !panelAlertOperators[body.ConditionOp] {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid condition_op"})
		return false
	}
	if body.Severity != "" && !panelAlertSeverities[body.Severity] {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid severity"})
		return false
	}
	if body.ConditionValue != nil && (math.IsNaN(*body.ConditionValue) || math.IsInf(*body.ConditionValue, 0)) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "condition_value must be finite"})
		return false
	}
	if body.CooldownSecs != nil && (*body.CooldownSecs < 0 || *body.CooldownSecs > 86400) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "cooldown_secs must be between 0 and 86400"})
		return false
	}
	if body.ScopeDeviceID != nil {
		scope := strings.TrimSpace(*body.ScopeDeviceID)
		if len(scope) > 255 {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "scope_device_id is too long"})
			return false
		}
		if scope == "" {
			body.ScopeDeviceID = nil
		} else {
			body.ScopeDeviceID = &scope
		}
	}
	return true
}

func (s *Server) handlePanelAlertRuleCreate(w http.ResponseWriter, r *http.Request) {
	store, ok := s.getPanelAutomationStore()
	if !ok {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "automation storage is unavailable"})
		return
	}
	var body panelAlertRuleBody
	if err := decodePanelTicketJSON(w, r, &body, panelOpsMaxBody); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON"})
		return
	}
	if !validatePanelAlertRuleBody(w, &body, true) {
		return
	}
	enabled := true
	if body.Enabled != nil {
		enabled = *body.Enabled
	}
	conditionOp := body.ConditionOp
	if conditionOp == "" {
		conditionOp = "gt"
	}
	conditionValue := float64(0)
	if body.ConditionValue != nil {
		conditionValue = *body.ConditionValue
	}
	severity := body.Severity
	if severity == "" {
		severity = "warning"
	}
	cooldown := int64(300)
	if body.CooldownSecs != nil {
		cooldown = *body.CooldownSecs
	}
	item := &db.PanelAlertRule{
		Name: body.Name, Description: body.Description, Enabled: enabled,
		ConditionType: body.ConditionType, ConditionOp: conditionOp, ConditionValue: conditionValue,
		Severity: severity, ScopeDeviceID: body.ScopeDeviceID, CooldownSecs: cooldown,
		NotifyEmails: body.NotifyEmails,
	}
	if username := getUsernameFromCtx(r); username != "" {
		item.CreatedBy = &username
	}
	if err := store.CreatePanelAlertRule(item); err != nil {
		writeInternalError(w, err, "CreatePanelAlertRule")
		return
	}
	created, err := store.GetPanelAlertRule(item.ID)
	if err != nil {
		writeInternalError(w, err, "GetPanelAlertRule")
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"success": true, "rule": created})
}

func (s *Server) handlePanelAlertRuleUpdate(w http.ResponseWriter, r *http.Request) {
	store, ok := s.getPanelAutomationStore()
	if !ok {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "automation storage is unavailable"})
		return
	}
	id, ok := parsePanelOpsID(w, r, "rule")
	if !ok {
		return
	}
	if item, err := store.GetPanelAlertRule(id); err != nil {
		writeInternalError(w, err, "GetPanelAlertRule")
		return
	} else if item == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "Rule not found"})
		return
	}
	var raw map[string]json.RawMessage
	if err := decodePanelTicketJSON(w, r, &raw, panelOpsMaxBody); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON"})
		return
	}
	patch := db.PanelAlertRulePatch{Fields: make(map[string]any)}
	for key, value := range raw {
		switch key {
		case "name", "description", "condition_type", "condition_op", "severity", "notify_emails":
			var text string
			if err := json.Unmarshal(value, &text); err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": key + " must be a string"})
				return
			}
			switch key {
			case "name":
				text = strings.TrimSpace(text)
				if text == "" || len(text) > 200 {
					writeJSON(w, http.StatusBadRequest, map[string]string{"error": "name is invalid"})
					return
				}
			case "description":
				if len(text) > 5000 {
					writeJSON(w, http.StatusBadRequest, map[string]string{"error": "description is too long"})
					return
				}
			case "condition_type":
				if !panelAlertConditionTypes[text] {
					writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid condition_type"})
					return
				}
			case "condition_op":
				if !panelAlertOperators[text] {
					writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid condition_op"})
					return
				}
			case "severity":
				if !panelAlertSeverities[text] {
					writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid severity"})
					return
				}
			case "notify_emails":
				if len(text) > 2000 {
					writeJSON(w, http.StatusBadRequest, map[string]string{"error": "notify_emails is too long"})
					return
				}
			}
			patch.Fields[key] = text
		case "enabled":
			var enabled bool
			if err := json.Unmarshal(value, &enabled); err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "enabled must be a boolean"})
				return
			}
			patch.Fields[key] = enabled
		case "condition_value":
			var number float64
			if err := json.Unmarshal(value, &number); err != nil || math.IsNaN(number) || math.IsInf(number, 0) {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "condition_value must be finite"})
				return
			}
			patch.Fields[key] = number
		case "cooldown_secs":
			var value int64
			if err := json.Unmarshal(raw[key], &value); err != nil || value < 0 || value > 86400 {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "cooldown_secs must be between 0 and 86400"})
				return
			}
			patch.Fields[key] = value
		case "scope_device_id":
			if string(value) == "null" {
				patch.Fields[key] = nil
				continue
			}
			var scope string
			if err := json.Unmarshal(value, &scope); err != nil || len(scope) > 255 {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "scope_device_id must be a short string or null"})
				return
			}
			if strings.TrimSpace(scope) == "" {
				patch.Fields[key] = nil
			} else {
				patch.Fields[key] = strings.TrimSpace(scope)
			}
		}
	}
	if err := store.UpdatePanelAlertRule(id, patch); err != nil {
		writeInternalError(w, err, "UpdatePanelAlertRule")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"success": true})
}

func (s *Server) handlePanelAlertRuleDelete(w http.ResponseWriter, r *http.Request) {
	store, ok := s.getPanelAutomationStore()
	if !ok {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "automation storage is unavailable"})
		return
	}
	id, ok := parsePanelOpsID(w, r, "rule")
	if !ok {
		return
	}
	item, err := store.GetPanelAlertRule(id)
	if err != nil {
		writeInternalError(w, err, "GetPanelAlertRule")
		return
	}
	if item == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "Rule not found"})
		return
	}
	if err := store.DeletePanelAlertRule(id); err != nil {
		writeInternalError(w, err, "DeletePanelAlertRule")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"success": true})
}

func (s *Server) handlePanelAlertHistory(w http.ResponseWriter, r *http.Request) {
	store, ok := s.getPanelAutomationStore()
	if !ok {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "automation storage is unavailable"})
		return
	}
	filter := db.PanelAlertFilter{
		DeviceID: r.URL.Query().Get("device_id"), Severity: r.URL.Query().Get("severity"),
		Limit: 100,
	}
	if filter.Severity != "" && !panelAlertSeverities[filter.Severity] {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid severity"})
		return
	}
	if raw := r.URL.Query().Get("acknowledged"); raw != "" {
		value, err := strconv.ParseBool(raw)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "acknowledged must be true or false"})
			return
		}
		filter.Acknowledged = &value
	}
	limit, ok := boundedPanelQueryInt(w, r.URL.Query().Get("limit"), "limit", filter.Limit, 500)
	if !ok {
		return
	}
	filter.Limit = limit
	alerts, err := store.ListPanelAlertHistory(filter)
	if err != nil {
		writeInternalError(w, err, "ListPanelAlertHistory")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"alerts": alerts, "total": len(alerts)})
}

func (s *Server) handlePanelAlertAcknowledge(w http.ResponseWriter, r *http.Request) {
	store, ok := s.getPanelAutomationStore()
	if !ok {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "automation storage is unavailable"})
		return
	}
	id, ok := parsePanelOpsID(w, r, "alert")
	if !ok {
		return
	}
	username := getUsernameFromCtx(r)
	if username == "" {
		username = "unknown"
	}
	found, err := store.AcknowledgePanelAlert(id, username)
	if err != nil {
		writeInternalError(w, err, "AcknowledgePanelAlert")
		return
	}
	if !found {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "Alert not found"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"success": true})
}

var panelRemoteCommandStatuses = map[string]bool{
	"pending": true, "running": true, "completed": true, "failed": true,
}

func (s *Server) handlePanelRemoteCommandsList(w http.ResponseWriter, r *http.Request) {
	store, ok := s.getPanelAutomationStore()
	if !ok {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "automation storage is unavailable"})
		return
	}
	filter := db.PanelRemoteCommandFilter{
		DeviceID: strings.TrimSpace(r.URL.Query().Get("device_id")),
		Status:   strings.TrimSpace(r.URL.Query().Get("status")),
		Limit:    100,
	}
	if filter.Status != "" && !panelRemoteCommandStatuses[filter.Status] {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid command status"})
		return
	}
	limit, ok := boundedPanelQueryInt(w, r.URL.Query().Get("limit"), "limit", filter.Limit, 500)
	if !ok {
		return
	}
	filter.Limit = limit
	commands, err := store.ListPanelRemoteCommands(filter)
	if err != nil {
		writeInternalError(w, err, "ListPanelRemoteCommands")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"commands": commands, "total": len(commands)})
}

func (s *Server) handlePanelRemoteCommandGet(w http.ResponseWriter, r *http.Request) {
	store, ok := s.getPanelAutomationStore()
	if !ok {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "automation storage is unavailable"})
		return
	}
	id, ok := parsePanelOpsID(w, r, "command")
	if !ok {
		return
	}
	item, err := store.GetPanelRemoteCommand(id)
	if err != nil {
		writeInternalError(w, err, "GetPanelRemoteCommand")
		return
	}
	if item == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "Command not found"})
		return
	}
	writeJSON(w, http.StatusOK, item)
}

type panelSavedReportBody struct {
	Title      string          `json:"title"`
	ReportType string          `json:"report_type"`
	Filters    json.RawMessage `json:"filters"`
	Payload    json.RawMessage `json:"payload"`
	CreatedBy  string          `json:"created_by"`
}

func panelJSONText(raw json.RawMessage, fallback string) (string, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return fallback, nil
	}
	if raw[0] == '"' {
		var text string
		if err := json.Unmarshal(raw, &text); err != nil {
			return "", err
		}
		if !json.Valid([]byte(text)) {
			return "", errors.New("must contain valid JSON")
		}
		return text, nil
	}
	if !json.Valid(raw) {
		return "", errors.New("must contain valid JSON")
	}
	return string(raw), nil
}

func (s *Server) handlePanelSavedReportsList(w http.ResponseWriter, _ *http.Request) {
	store, ok := s.getPanelReportsStore()
	if !ok {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "saved report storage is unavailable"})
		return
	}
	reports, err := store.ListPanelSavedReports()
	if err != nil {
		writeInternalError(w, err, "ListPanelSavedReports")
		return
	}
	writeJSON(w, http.StatusOK, reports)
}

func (s *Server) handlePanelSavedReportGet(w http.ResponseWriter, r *http.Request) {
	store, ok := s.getPanelReportsStore()
	if !ok {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "saved report storage is unavailable"})
		return
	}
	id, ok := parsePanelOpsID(w, r, "report")
	if !ok {
		return
	}
	item, err := store.GetPanelSavedReport(id)
	if err != nil {
		writeInternalError(w, err, "GetPanelSavedReport")
		return
	}
	if item == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "Saved report not found"})
		return
	}
	writeJSON(w, http.StatusOK, item)
}

func (s *Server) handlePanelSavedReportCreate(w http.ResponseWriter, r *http.Request) {
	store, ok := s.getPanelReportsStore()
	if !ok {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "saved report storage is unavailable"})
		return
	}
	var body panelSavedReportBody
	if err := decodePanelTicketJSON(w, r, &body, panelOpsMaxBody); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON"})
		return
	}
	body.Title = strings.TrimSpace(body.Title)
	body.ReportType = strings.TrimSpace(body.ReportType)
	if body.Title == "" || len(body.Title) > 200 || body.ReportType == "" || len(body.ReportType) > 100 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "title and report_type are required and must be within length limits"})
		return
	}
	filters, err := panelJSONText(body.Filters, "{}")
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "filters " + err.Error()})
		return
	}
	payload, err := panelJSONText(body.Payload, "{}")
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "payload " + err.Error()})
		return
	}
	if len(filters) > panelOpsMaxBody || len(payload) > panelOpsMaxBody {
		writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "saved report is too large"})
		return
	}
	username := getUsernameFromCtx(r)
	if username == "" {
		username = "unknown"
	}
	item := &db.PanelSavedReport{
		Title: body.Title, ReportType: body.ReportType, Filters: filters,
		Payload: payload, CreatedBy: username,
	}
	if err := store.CreatePanelSavedReport(item); err != nil {
		writeInternalError(w, err, "CreatePanelSavedReport")
		return
	}
	created, err := store.GetPanelSavedReport(item.ID)
	if err != nil {
		writeInternalError(w, err, "GetPanelSavedReport")
		return
	}
	writeJSON(w, http.StatusCreated, created)
}

func (s *Server) handlePanelSavedReportUpdate(w http.ResponseWriter, r *http.Request) {
	store, ok := s.getPanelReportsStore()
	if !ok {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "saved report storage is unavailable"})
		return
	}
	id, ok := parsePanelOpsID(w, r, "report")
	if !ok {
		return
	}
	if item, err := store.GetPanelSavedReport(id); err != nil {
		writeInternalError(w, err, "GetPanelSavedReport")
		return
	} else if item == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "Saved report not found"})
		return
	}
	var raw map[string]json.RawMessage
	if err := decodePanelTicketJSON(w, r, &raw, panelOpsMaxBody); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON"})
		return
	}
	patch := db.PanelSavedReportPatch{}
	if encoded, exists := raw["title"]; exists {
		var title string
		if err := json.Unmarshal(encoded, &title); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "title is invalid"})
			return
		}
		value := strings.TrimSpace(title)
		if value == "" || len(value) > 200 {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "title is invalid"})
			return
		}
		patch.Title = &value
	}
	if encoded, exists := raw["report_type"]; exists {
		var reportType string
		if err := json.Unmarshal(encoded, &reportType); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "report_type is invalid"})
			return
		}
		value := strings.TrimSpace(reportType)
		if value == "" || len(value) > 100 {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "report_type is invalid"})
			return
		}
		patch.ReportType = &value
	}
	if encoded, exists := raw["filters"]; exists {
		value, err := panelJSONText(encoded, "{}")
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "filters " + err.Error()})
			return
		}
		patch.Filters = &value
	}
	if encoded, exists := raw["payload"]; exists {
		value, err := panelJSONText(encoded, "{}")
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "payload " + err.Error()})
			return
		}
		patch.Payload = &value
	}
	for _, value := range []*string{patch.Filters, patch.Payload} {
		if value != nil && len(*value) > panelOpsMaxBody {
			writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "saved report is too large"})
			return
		}
	}
	if patch.Title == nil && patch.ReportType == nil && patch.Filters == nil && patch.Payload == nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "at least one field is required"})
		return
	}
	if err := store.UpdatePanelSavedReport(id, patch); err != nil {
		writeInternalError(w, err, "UpdatePanelSavedReport")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"success": true})
}

func (s *Server) handlePanelSavedReportDelete(w http.ResponseWriter, r *http.Request) {
	store, ok := s.getPanelReportsStore()
	if !ok {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "saved report storage is unavailable"})
		return
	}
	id, ok := parsePanelOpsID(w, r, "report")
	if !ok {
		return
	}
	deleted, err := store.DeletePanelSavedReport(id)
	if err != nil {
		writeInternalError(w, err, "DeletePanelSavedReport")
		return
	}
	if !deleted {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "Saved report not found"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"success": true})
}
