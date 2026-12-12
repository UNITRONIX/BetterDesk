package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/unitronix/betterdesk-server/auth"
	"github.com/unitronix/betterdesk-server/db"
	"github.com/unitronix/betterdesk-server/routereg"
)

var panelNetworkCheckTypes = map[string]bool{
	"ping": true, "tcp": true, "http": true, "https": true,
}

func (s *Server) getPanelNetworkStore() (db.PanelNetworkStore, bool) {
	store, ok := s.db.(db.PanelNetworkStore)
	return store, ok
}

func (s *Server) getPanelDataGuardStore() (db.PanelDataGuardStore, bool) {
	store, ok := s.db.(db.PanelDataGuardStore)
	return store, ok
}

func (s *Server) registerPanelObserveRoutes(rs *routereg.Set) {
	config := func(handler http.HandlerFunc) http.HandlerFunc {
		return s.requirePermission(auth.PermServerConfig, handler)
	}
	deviceRead := func(handler http.HandlerFunc) http.HandlerFunc {
		return s.requirePermission(auth.PermDeviceView, handler)
	}
	auditRead := func(handler http.HandlerFunc) http.HandlerFunc {
		return s.requirePermission(auth.PermAuditView, handler)
	}
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/panel/network/targets", "perm:server.config", config(s.handlePanelNetworkTargetsList))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "POST /api/panel/network/targets", "perm:server.config", config(s.handlePanelNetworkTargetCreate))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/panel/network/targets/{id}", "perm:server.config", config(s.handlePanelNetworkTargetGet))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "PATCH /api/panel/network/targets/{id}", "perm:server.config", config(s.handlePanelNetworkTargetUpdate))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "DELETE /api/panel/network/targets/{id}", "perm:server.config", config(s.handlePanelNetworkTargetDelete))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/panel/network/targets/{id}/history", "perm:server.config", config(s.handlePanelNetworkHistory))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "POST /api/panel/network/targets/{id}/checks", "perm:server.config", config(s.handlePanelNetworkRecordCheck))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "POST /api/panel/network/targets/{id}/run-check", "perm:server.config", config(s.handlePanelNetworkRunCheck))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/panel/network/stats", "perm:server.config", config(s.handlePanelNetworkStats))

	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/panel/dataguard/policies", "perm:device.view", deviceRead(s.handlePanelDlpPoliciesList))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "POST /api/panel/dataguard/policies", "perm:server.config", config(s.handlePanelDlpPolicyCreate))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/panel/dataguard/policies/{id}", "perm:device.view", deviceRead(s.handlePanelDlpPolicyGet))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "PATCH /api/panel/dataguard/policies/{id}", "perm:server.config", config(s.handlePanelDlpPolicyUpdate))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "DELETE /api/panel/dataguard/policies/{id}", "perm:server.config", config(s.handlePanelDlpPolicyDelete))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/panel/dataguard/events", "perm:audit.view", auditRead(s.handlePanelDlpEvents))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "POST /api/panel/dataguard/events", "perm:server.config", config(s.handlePanelDlpEventCreate))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/panel/dataguard/stats", "perm:audit.view", auditRead(s.handlePanelDlpStats))
}

func readPanelObserveBody(w http.ResponseWriter, r *http.Request, dest any) bool {
	defer r.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(r.Body, panelOpsMaxBody+1))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON body"})
		return false
	}
	if len(raw) > panelOpsMaxBody {
		writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "request body is too large"})
		return false
	}
	if len(raw) == 0 {
		return true
	}
	if err := json.Unmarshal(raw, dest); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON body"})
		return false
	}
	return true
}

func networkTargetView(item *db.PanelNetworkTarget) map[string]any {
	if item == nil {
		return nil
	}
	return map[string]any{
		"id": item.ID, "name": item.Name, "host": item.Host, "port": item.Port, "url": item.URL,
		"check_type": item.CheckType, "timeout_ms": item.TimeoutMs, "interval_ms": item.IntervalMs,
		"enabled": item.Enabled, "last_status": item.LastStatus, "last_check_at": item.LastCheckAt,
		"last_rtt_ms": item.LastRttMs, "last_latency_ms": item.LastRttMs,
		"created_at": item.CreatedAt, "updated_at": item.UpdatedAt,
	}
}

func (s *Server) reloadNetworkTarget(w http.ResponseWriter, store db.PanelNetworkStore, id int64) (*db.PanelNetworkTarget, bool) {
	item, err := store.GetPanelNetworkTarget(id)
	if err != nil {
		writeInternalError(w, err, "GetPanelNetworkTarget")
		return nil, false
	}
	if item == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "Target not found"})
		return nil, false
	}
	return item, true
}

func (s *Server) handlePanelNetworkTargetsList(w http.ResponseWriter, r *http.Request) {
	store, ok := s.getPanelNetworkStore()
	if !ok {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "network storage is unavailable"})
		return
	}
	filter := db.PanelNetworkTargetFilter{CheckType: strings.TrimSpace(r.URL.Query().Get("check_type"))}
	if raw := strings.TrimSpace(r.URL.Query().Get("enabled")); raw != "" {
		enabled := raw == "true" || raw == "1"
		if raw != "true" && raw != "false" && raw != "1" && raw != "0" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "enabled must be true or false"})
			return
		}
		filter.Enabled = &enabled
	}
	items, err := store.ListPanelNetworkTargets(filter)
	if err != nil {
		writeInternalError(w, err, "ListPanelNetworkTargets")
		return
	}
	out := make([]map[string]any, 0, len(items))
	for _, item := range items {
		out = append(out, networkTargetView(item))
	}
	writeJSON(w, http.StatusOK, out)
}

type networkTargetBody struct {
	Name       *string `json:"name"`
	Host       *string `json:"host"`
	Port       *int    `json:"port"`
	URL        *string `json:"url"`
	CheckType  *string `json:"check_type"`
	TimeoutMs  *int    `json:"timeout_ms"`
	IntervalMs *int    `json:"interval_ms"`
	Enabled    *bool   `json:"enabled"`
}

func applyNetworkTargetBody(item *db.PanelNetworkTarget, body networkTargetBody, creating bool) string {
	if body.Name != nil {
		item.Name = strings.TrimSpace(*body.Name)
	}
	if body.Host != nil {
		item.Host = strings.TrimSpace(*body.Host)
	}
	if body.Port != nil {
		item.Port = body.Port
	}
	if body.URL != nil {
		value := strings.TrimSpace(*body.URL)
		if value == "" {
			item.URL = nil
		} else {
			item.URL = &value
		}
	}
	if body.CheckType != nil {
		item.CheckType = strings.TrimSpace(*body.CheckType)
	}
	if body.TimeoutMs != nil {
		item.TimeoutMs = *body.TimeoutMs
	}
	if body.IntervalMs != nil {
		item.IntervalMs = *body.IntervalMs
	}
	if body.Enabled != nil {
		item.Enabled = *body.Enabled
	} else if creating {
		item.Enabled = true
	}
	if creating {
		if item.TimeoutMs == 0 {
			item.TimeoutMs = 5000
		}
		if item.IntervalMs == 0 {
			item.IntervalMs = 60000
		}
	}
	if item.Name == "" || len(item.Name) > 200 {
		return "name is required"
	}
	if item.CheckType == "" || !panelNetworkCheckTypes[item.CheckType] {
		return "check_type must be one of: ping, tcp, http, https"
	}
	if item.Host == "" && (item.URL == nil || *item.URL == "") {
		return "host or url is required"
	}
	if len(item.Host) > 253 {
		return "host is too long"
	}
	if item.URL != nil && len(*item.URL) > 2048 {
		return "url is too long"
	}
	if item.Port != nil && (*item.Port < 1 || *item.Port > 65535) {
		return "port must be between 1 and 65535"
	}
	if item.TimeoutMs < 100 || item.TimeoutMs > 120000 {
		return "timeout_ms is out of range"
	}
	if item.IntervalMs < 1000 || item.IntervalMs > 86400000 {
		return "interval_ms is out of range"
	}
	return ""
}

func (s *Server) handlePanelNetworkTargetCreate(w http.ResponseWriter, r *http.Request) {
	store, ok := s.getPanelNetworkStore()
	if !ok {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "network storage is unavailable"})
		return
	}
	var body networkTargetBody
	if !readPanelObserveBody(w, r, &body) {
		return
	}
	item := &db.PanelNetworkTarget{}
	if msg := applyNetworkTargetBody(item, body, true); msg != "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": msg})
		return
	}
	if err := store.CreatePanelNetworkTarget(item); err != nil {
		writeInternalError(w, err, "CreatePanelNetworkTarget")
		return
	}
	saved, ok := s.reloadNetworkTarget(w, store, item.ID)
	if !ok {
		return
	}
	writeJSON(w, http.StatusCreated, networkTargetView(saved))
}

func (s *Server) handlePanelNetworkTargetGet(w http.ResponseWriter, r *http.Request) {
	store, ok := s.getPanelNetworkStore()
	if !ok {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "network storage is unavailable"})
		return
	}
	id, ok := parsePanelOpsID(w, r, "target")
	if !ok {
		return
	}
	item, ok := s.reloadNetworkTarget(w, store, id)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, networkTargetView(item))
}

func (s *Server) handlePanelNetworkTargetUpdate(w http.ResponseWriter, r *http.Request) {
	store, ok := s.getPanelNetworkStore()
	if !ok {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "network storage is unavailable"})
		return
	}
	id, ok := parsePanelOpsID(w, r, "target")
	if !ok {
		return
	}
	item, ok := s.reloadNetworkTarget(w, store, id)
	if !ok {
		return
	}
	var body networkTargetBody
	if !readPanelObserveBody(w, r, &body) {
		return
	}
	if msg := applyNetworkTargetBody(item, body, false); msg != "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": msg})
		return
	}
	if err := store.UpdatePanelNetworkTarget(item); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "Target not found"})
			return
		}
		writeInternalError(w, err, "UpdatePanelNetworkTarget")
		return
	}
	saved, ok := s.reloadNetworkTarget(w, store, id)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, networkTargetView(saved))
}

func (s *Server) handlePanelNetworkTargetDelete(w http.ResponseWriter, r *http.Request) {
	store, ok := s.getPanelNetworkStore()
	if !ok {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "network storage is unavailable"})
		return
	}
	id, ok := parsePanelOpsID(w, r, "target")
	if !ok {
		return
	}
	deleted, err := store.DeletePanelNetworkTarget(id)
	if err != nil {
		writeInternalError(w, err, "DeletePanelNetworkTarget")
		return
	}
	if !deleted {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "Target not found"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

func (s *Server) handlePanelNetworkHistory(w http.ResponseWriter, r *http.Request) {
	store, ok := s.getPanelNetworkStore()
	if !ok {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "network storage is unavailable"})
		return
	}
	id, ok := parsePanelOpsID(w, r, "target")
	if !ok {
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
	items, err := store.ListPanelNetworkChecks(id, from, to, limit)
	if err != nil {
		writeInternalError(w, err, "ListPanelNetworkChecks")
		return
	}
	writeJSON(w, http.StatusOK, items)
}

type networkCheckBody struct {
	Status     string   `json:"status"`
	RttMs      *float64 `json:"rtt_ms"`
	StatusCode *int     `json:"status_code"`
	ErrorMsg   *string  `json:"error_msg"`
	CheckedAt  string   `json:"checked_at"`
}

func (s *Server) handlePanelNetworkRecordCheck(w http.ResponseWriter, r *http.Request) {
	store, ok := s.getPanelNetworkStore()
	if !ok {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "network storage is unavailable"})
		return
	}
	id, ok := parsePanelOpsID(w, r, "target")
	if !ok {
		return
	}
	var body networkCheckBody
	if !readPanelObserveBody(w, r, &body) {
		return
	}
	status := strings.TrimSpace(body.Status)
	if status != "up" && status != "down" && status != "unknown" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "status must be up, down, or unknown"})
		return
	}
	checkedAt := strings.TrimSpace(body.CheckedAt)
	if checkedAt == "" {
		checkedAt = time.Now().UTC().Format(time.RFC3339)
	} else if _, err := time.Parse(time.RFC3339, checkedAt); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "checked_at must be RFC3339"})
		return
	}
	check := &db.PanelNetworkCheck{Status: status, RttMs: body.RttMs, StatusCode: body.StatusCode, ErrorMsg: body.ErrorMsg}
	if err := store.RecordPanelNetworkCheck(id, check, checkedAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "Target not found"})
			return
		}
		writeInternalError(w, err, "RecordPanelNetworkCheck")
		return
	}
	writeJSON(w, http.StatusCreated, check)
}

func (s *Server) handlePanelNetworkRunCheck(w http.ResponseWriter, r *http.Request) {
	store, ok := s.getPanelNetworkStore()
	if !ok {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "network storage is unavailable"})
		return
	}
	id, ok := parsePanelOpsID(w, r, "target")
	if !ok {
		return
	}
	item, ok := s.reloadNetworkTarget(w, store, id)
	if !ok {
		return
	}
	if !item.Enabled {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "target is disabled"})
		return
	}
	check, msg := probeNetworkTarget(item)
	if msg != "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": msg})
		return
	}
	checkedAt := time.Now().UTC().Format(time.RFC3339)
	if err := store.RecordPanelNetworkCheck(id, check, checkedAt); err != nil {
		writeInternalError(w, err, "RecordPanelNetworkCheck")
		return
	}
	writeJSON(w, http.StatusCreated, check)
}

// probeNetworkTarget runs a server-side probe for TCP and HTTP(S) checks.
// ICMP is intentionally left to the monitoring agent: the server binary does
// not ship a raw-socket ping implementation.
func probeNetworkTarget(item *db.PanelNetworkTarget) (*db.PanelNetworkCheck, string) {
	timeout := time.Duration(item.TimeoutMs) * time.Millisecond
	if timeout < 100*time.Millisecond {
		timeout = 5 * time.Second
	}
	switch item.CheckType {
	case "tcp":
		host := strings.TrimSpace(item.Host)
		port := 0
		if item.Port != nil {
			port = *item.Port
		}
		if (host == "" || port == 0) && item.URL != nil && strings.TrimSpace(*item.URL) != "" {
			if parsed, err := url.Parse(strings.TrimSpace(*item.URL)); err == nil {
				if host == "" {
					host = parsed.Hostname()
				}
				if port == 0 {
					port, _ = strconv.Atoi(parsed.Port())
				}
			}
		}
		if host == "" || port == 0 {
			return nil, "tcp checks need a host and port (or a url with a port)"
		}
		start := time.Now()
		conn, err := net.DialTimeout("tcp", net.JoinHostPort(host, strconv.Itoa(port)), timeout)
		rtt := float64(time.Since(start).Microseconds()) / 1000
		check := &db.PanelNetworkCheck{RttMs: &rtt}
		if err != nil {
			check.Status = "down"
			message := err.Error()
			check.ErrorMsg = &message
			return check, ""
		}
		_ = conn.Close()
		check.Status = "up"
		return check, ""
	case "http", "https":
		raw := ""
		if item.URL != nil {
			raw = strings.TrimSpace(*item.URL)
		}
		if raw == "" {
			host := strings.TrimSpace(item.Host)
			if host == "" {
				return nil, "http checks need a url or host"
			}
			authority := host
			if item.Port != nil && *item.Port > 0 {
				authority = net.JoinHostPort(host, strconv.Itoa(*item.Port))
			}
			raw = item.CheckType + "://" + authority
		}
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
		if err != nil {
			return nil, "invalid url for http check"
		}
		start := time.Now()
		resp, err := http.DefaultClient.Do(req)
		rtt := float64(time.Since(start).Microseconds()) / 1000
		check := &db.PanelNetworkCheck{RttMs: &rtt}
		if err != nil {
			check.Status = "down"
			message := err.Error()
			check.ErrorMsg = &message
			return check, ""
		}
		defer resp.Body.Close()
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		code := resp.StatusCode
		check.StatusCode = &code
		if code >= 400 {
			check.Status = "down"
		} else {
			check.Status = "up"
		}
		return check, ""
	case "ping":
		return nil, "ping checks are recorded by the monitoring agent; use a TCP or HTTP check for server-side probes"
	}
	return nil, "unsupported check type"
}

func (s *Server) handlePanelNetworkStats(w http.ResponseWriter, r *http.Request) {
	store, ok := s.getPanelNetworkStore()
	if !ok {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "network storage is unavailable"})
		return
	}
	items, err := store.ListPanelNetworkTargets(db.PanelNetworkTargetFilter{})
	if err != nil {
		writeInternalError(w, err, "ListPanelNetworkTargets")
		return
	}
	var up, down int
	var latencySum float64
	var latencyCount int
	for _, item := range items {
		if item.LastStatus != nil && *item.LastStatus == "up" {
			up++
		} else if item.LastStatus != nil && *item.LastStatus == "down" {
			down++
		}
		if item.LastRttMs != nil {
			latencySum += *item.LastRttMs
			latencyCount++
		}
	}
	var avg any
	if latencyCount > 0 {
		avg = latencySum / float64(latencyCount)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"total": len(items), "up": up, "down": down, "unknown": len(items) - up - down, "avg_latency": avg,
	})
}

func dlpPolicyView(item *db.PanelDlpPolicy) map[string]any {
	var rules any
	if err := json.Unmarshal([]byte(item.Rules), &rules); err != nil || rules == nil {
		rules = []any{}
	}
	return map[string]any{
		"id": item.ID, "name": item.Name, "description": item.Description,
		"policy_type": item.PolicyType, "action": item.Action, "scope": item.Scope,
		"enabled": item.Enabled, "rules": rules, "created_at": item.CreatedAt, "updated_at": item.UpdatedAt,
	}
}

type dlpPolicyBody struct {
	Name        *string         `json:"name"`
	Description *string         `json:"description"`
	PolicyType  *string         `json:"policy_type"`
	Action      *string         `json:"action"`
	Scope       *string         `json:"scope"`
	Enabled     *bool           `json:"enabled"`
	Rules       json.RawMessage `json:"rules"`
}

func applyDlpPolicyBody(item *db.PanelDlpPolicy, body dlpPolicyBody, creating bool) string {
	if body.Name != nil {
		item.Name = strings.TrimSpace(*body.Name)
	}
	if body.Description != nil {
		item.Description = *body.Description
	}
	if body.PolicyType != nil {
		item.PolicyType = strings.TrimSpace(*body.PolicyType)
	}
	if body.Action != nil {
		item.Action = strings.TrimSpace(*body.Action)
	}
	if body.Scope != nil {
		item.Scope = strings.TrimSpace(*body.Scope)
	}
	if body.Enabled != nil {
		item.Enabled = *body.Enabled
	} else if creating {
		item.Enabled = true
	}
	if creating && item.Action == "" {
		item.Action = "log"
	}
	if len(body.Rules) > 0 {
		if !json.Valid(body.Rules) || body.Rules[0] != '[' {
			return "rules must be an array"
		}
		if len(body.Rules) > 65536 {
			return "rules are too large"
		}
		item.Rules = string(body.Rules)
	} else if item.Rules == "" {
		item.Rules = "[]"
	}
	if item.Name == "" || len(item.Name) > 200 {
		return "Policy name is required"
	}
	if len(item.Action) > 32 || len(item.PolicyType) > 64 || len(item.Scope) > 200 {
		return "policy field is too long"
	}
	return ""
}

func (s *Server) reloadDlpPolicy(w http.ResponseWriter, store db.PanelDataGuardStore, id int64) (*db.PanelDlpPolicy, bool) {
	item, err := store.GetPanelDlpPolicy(id)
	if err != nil {
		writeInternalError(w, err, "GetPanelDlpPolicy")
		return nil, false
	}
	if item == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "Policy not found"})
		return nil, false
	}
	return item, true
}

func (s *Server) handlePanelDlpPoliciesList(w http.ResponseWriter, r *http.Request) {
	store, ok := s.getPanelDataGuardStore()
	if !ok {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "dataguard storage is unavailable"})
		return
	}
	items, err := store.ListPanelDlpPolicies()
	if err != nil {
		writeInternalError(w, err, "ListPanelDlpPolicies")
		return
	}
	out := make([]map[string]any, 0, len(items))
	for _, item := range items {
		out = append(out, dlpPolicyView(item))
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handlePanelDlpPolicyGet(w http.ResponseWriter, r *http.Request) {
	store, ok := s.getPanelDataGuardStore()
	if !ok {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "dataguard storage is unavailable"})
		return
	}
	id, ok := parsePanelOpsID(w, r, "policy")
	if !ok {
		return
	}
	item, ok := s.reloadDlpPolicy(w, store, id)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, dlpPolicyView(item))
}

func (s *Server) handlePanelDlpPolicyCreate(w http.ResponseWriter, r *http.Request) {
	store, ok := s.getPanelDataGuardStore()
	if !ok {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "dataguard storage is unavailable"})
		return
	}
	var body dlpPolicyBody
	if !readPanelObserveBody(w, r, &body) {
		return
	}
	item := &db.PanelDlpPolicy{}
	if msg := applyDlpPolicyBody(item, body, true); msg != "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": msg})
		return
	}
	if err := store.CreatePanelDlpPolicy(item); err != nil {
		writeInternalError(w, err, "CreatePanelDlpPolicy")
		return
	}
	saved, ok := s.reloadDlpPolicy(w, store, item.ID)
	if !ok {
		return
	}
	writeJSON(w, http.StatusCreated, dlpPolicyView(saved))
}

func (s *Server) handlePanelDlpPolicyUpdate(w http.ResponseWriter, r *http.Request) {
	store, ok := s.getPanelDataGuardStore()
	if !ok {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "dataguard storage is unavailable"})
		return
	}
	id, ok := parsePanelOpsID(w, r, "policy")
	if !ok {
		return
	}
	item, ok := s.reloadDlpPolicy(w, store, id)
	if !ok {
		return
	}
	var body dlpPolicyBody
	if !readPanelObserveBody(w, r, &body) {
		return
	}
	if msg := applyDlpPolicyBody(item, body, false); msg != "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": msg})
		return
	}
	if err := store.UpdatePanelDlpPolicy(item); err != nil {
		writeInternalError(w, err, "UpdatePanelDlpPolicy")
		return
	}
	saved, ok := s.reloadDlpPolicy(w, store, id)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, dlpPolicyView(saved))
}

func (s *Server) handlePanelDlpPolicyDelete(w http.ResponseWriter, r *http.Request) {
	store, ok := s.getPanelDataGuardStore()
	if !ok {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "dataguard storage is unavailable"})
		return
	}
	id, ok := parsePanelOpsID(w, r, "policy")
	if !ok {
		return
	}
	deleted, err := store.DeletePanelDlpPolicy(id)
	if err != nil {
		writeInternalError(w, err, "DeletePanelDlpPolicy")
		return
	}
	if !deleted {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "Policy not found"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handlePanelDlpEvents(w http.ResponseWriter, r *http.Request) {
	store, ok := s.getPanelDataGuardStore()
	if !ok {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "dataguard storage is unavailable"})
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
	limit := 0
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		parsed, ok := boundedPanelQueryInt(w, raw, "limit", 100, 500)
		if !ok {
			return
		}
		limit = parsed
	}
	items, err := store.ListPanelDlpEvents(db.PanelDlpEventFilter{
		DeviceID:    strings.TrimSpace(r.URL.Query().Get("device_id")),
		EventSource: strings.TrimSpace(r.URL.Query().Get("event_source")),
		EventType:   strings.TrimSpace(r.URL.Query().Get("event_type")),
		From:        from,
		To:          to,
		Limit:       limit,
	})
	if err != nil {
		writeInternalError(w, err, "ListPanelDlpEvents")
		return
	}
	out := make([]map[string]any, 0, len(items))
	for _, item := range items {
		var details any
		if err := json.Unmarshal([]byte(item.Details), &details); err != nil || details == nil {
			details = map[string]any{}
		}
		out = append(out, map[string]any{
			"id": item.ID, "device_id": item.DeviceID, "event_source": item.EventSource,
			"event_type": item.EventType, "policy_id": item.PolicyID, "policy_name": item.PolicyName,
			"action": item.Action, "details": details, "created_at": item.CreatedAt,
		})
	}
	writeJSON(w, http.StatusOK, out)
}

type dlpEventBody struct {
	DeviceID    string          `json:"device_id"`
	EventSource string          `json:"event_source"`
	EventType   string          `json:"event_type"`
	PolicyID    *int64          `json:"policy_id"`
	PolicyName  string          `json:"policy_name"`
	Action      string          `json:"action"`
	Details     json.RawMessage `json:"details"`
}

func (s *Server) handlePanelDlpEventCreate(w http.ResponseWriter, r *http.Request) {
	store, ok := s.getPanelDataGuardStore()
	if !ok {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "dataguard storage is unavailable"})
		return
	}
	var body dlpEventBody
	if !readPanelObserveBody(w, r, &body) {
		return
	}
	deviceID := strings.TrimSpace(body.DeviceID)
	source := strings.TrimSpace(body.EventSource)
	if deviceID == "" || len(deviceID) > 255 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "device_id is required"})
		return
	}
	if source == "" || len(source) > 32 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "event_source is required"})
		return
	}
	details := "{}"
	if len(body.Details) > 0 {
		if !json.Valid(body.Details) || len(body.Details) > 65536 {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "details must be JSON"})
			return
		}
		details = string(body.Details)
	}
	eventType := strings.TrimSpace(body.EventType)
	if eventType == "" {
		eventType = "info"
	}
	action := strings.TrimSpace(body.Action)
	if action == "" {
		action = "log"
	}
	item := &db.PanelDlpEvent{
		DeviceID: deviceID, EventSource: source, EventType: eventType, PolicyID: body.PolicyID,
		PolicyName: body.PolicyName, Action: action, Details: details,
	}
	if err := store.InsertPanelDlpEvent(item); err != nil {
		writeInternalError(w, err, "InsertPanelDlpEvent")
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"ok": true, "id": item.ID})
}

func (s *Server) handlePanelDlpStats(w http.ResponseWriter, r *http.Request) {
	store, ok := s.getPanelDataGuardStore()
	if !ok {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "dataguard storage is unavailable"})
		return
	}
	stats, err := store.PanelDlpEventStats()
	if err != nil {
		writeInternalError(w, err, "PanelDlpEventStats")
		return
	}
	writeJSON(w, http.StatusOK, stats)
}
