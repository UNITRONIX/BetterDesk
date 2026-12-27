package api

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/unitronix/betterdesk-server/auth"
	"github.com/unitronix/betterdesk-server/cluster"
	"github.com/unitronix/betterdesk-server/db"
	"github.com/unitronix/betterdesk-server/routereg"
)

// SetClusterLocal records this process's instance identity for the cluster
// endpoints (self marker, capability checks, internal request signing).
func (s *Server) SetClusterLocal(instanceID string, op *cluster.OpIdentity) {
	s.clusterLocalID = instanceID
	s.clusterOp = op
}

var (
	scalingSafeTextRE = regexp.MustCompile(`^[\p{L}\p{N}\s._\-#/()]+$`)
	scalingAddressRE  = regexp.MustCompile(`^[A-Za-z0-9._\-:\[\]]+:[0-9]{1,5}$`)
)

const (
	maxScalingRelays = 100
	maxScalingRules  = 200
)

func (s *Server) registerPanelScalingRoutes(rs *routereg.Set) {
	configRead := func(h http.HandlerFunc) http.HandlerFunc {
		return s.requirePermission(auth.PermServerConfig, h)
	}
	manage := func(h http.HandlerFunc) http.HandlerFunc {
		return s.requirePermission(auth.PermClusterManage, h)
	}
	auditRead := func(h http.HandlerFunc) http.HandlerFunc {
		return s.requirePermission(auth.PermAuditView, h)
	}

	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/panel/scaling/overview", "perm:server.config", configRead(s.handleScalingOverview))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/panel/scaling/capacity", "perm:server.config", configRead(s.handleScalingCapacity))

	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/panel/scaling/instances", "perm:server.config", configRead(s.handleScalingInstancesList))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/panel/scaling/instances/{id}", "perm:server.config", configRead(s.handleScalingInstanceGet))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "PATCH /api/panel/scaling/instances/{id}", "perm:server.config", configRead(s.handleScalingInstanceRename))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "POST /api/panel/scaling/instances/{id}/approve", "perm:cluster.manage", manage(s.handleScalingInstanceApprove))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "POST /api/panel/scaling/instances/{id}/reject", "perm:cluster.manage", manage(s.handleScalingInstanceReject))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "POST /api/panel/scaling/instances/{id}/promote", "perm:cluster.manage", manage(s.handleScalingInstancePromote))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "POST /api/panel/scaling/instances/{id}/role", "perm:cluster.manage", manage(s.handleScalingInstanceRole))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "POST /api/panel/scaling/instances/{id}/capability", "perm:cluster.manage", manage(s.handleScalingInstanceCapability))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "POST /api/panel/scaling/instances/{id}/revoke", "perm:cluster.manage", manage(s.handleScalingInstanceRevoke))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "POST /api/panel/scaling/join-token", "perm:cluster.manage", manage(s.handleScalingJoinToken))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/panel/scaling/audit", "perm:audit.view", auditRead(s.handleScalingAudit))

	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/panel/scaling/relays", "perm:server.config", configRead(s.handleScalingRelaysList))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "POST /api/panel/scaling/relays", "perm:server.config", configRead(s.handleScalingRelayCreate))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/panel/scaling/relays/{nodeId}", "perm:server.config", configRead(s.handleScalingRelayGet))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "PUT /api/panel/scaling/relays/{nodeId}", "perm:server.config", configRead(s.handleScalingRelayUpdate))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "DELETE /api/panel/scaling/relays/{nodeId}", "perm:server.config", configRead(s.handleScalingRelayDelete))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/panel/scaling/relays/{nodeId}/health", "perm:server.config", configRead(s.handleScalingRelayHealth))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/panel/scaling/relays/{nodeId}/metrics", "perm:server.config", configRead(s.handleScalingRelayMetrics))

	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/panel/scaling/rules", "perm:server.config", configRead(s.handleScalingRulesList))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "POST /api/panel/scaling/rules", "perm:server.config", configRead(s.handleScalingRuleCreate))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "PUT /api/panel/scaling/rules/{ruleId}", "perm:server.config", configRead(s.handleScalingRuleUpdate))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "DELETE /api/panel/scaling/rules/{ruleId}", "perm:server.config", configRead(s.handleScalingRuleDelete))
}

func (s *Server) scalingClusterStore() (db.ClusterStore, bool) {
	store, ok := s.db.(db.ClusterStore)
	return store, ok
}

func (s *Server) scalingStore() (db.ScalingStore, bool) {
	store, ok := s.db.(db.ScalingStore)
	return store, ok
}

// ensureLocalCapability enforces the instance capability matrix for mutating
// requests. Single-node / test servers without a registered local instance
// are allowed so the panel keeps working before the registry row exists.
func (s *Server) ensureLocalCapability(w http.ResponseWriter, required string) bool {
	store, ok := s.scalingClusterStore()
	if !ok || s.clusterLocalID == "" {
		return true
	}
	inst, err := store.GetServerInstance(s.clusterLocalID)
	if errors.Is(err, db.ErrInstanceNotFound) {
		instances, lerr := store.ListServerInstances()
		if lerr == nil && len(instances) == 0 {
			return true
		}
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "this instance is not registered in the cluster"})
		return false
	}
	if err != nil {
		writeInternalError(w, err, "GetServerInstance")
		return false
	}
	if inst.Status != db.InstanceStatusActive {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "this instance is not active (" + inst.Status + ")"})
		return false
	}
	if required != "" && !inst.HasCapability(required) {
		writeJSON(w, http.StatusForbidden, map[string]string{
			"error": "this instance is read-only for cluster configuration (missing capability " + required + ")",
			"code":  "instance_capability_denied",
		})
		return false
	}
	return true
}

func (s *Server) scalingWhatIfReadOnly() bool {
	store, ok := s.scalingClusterStore()
	if !ok || s.clusterLocalID == "" {
		return false
	}
	inst, err := store.GetServerInstance(s.clusterLocalID)
	if err != nil {
		return false
	}
	return inst.Status != db.InstanceStatusActive || !inst.HasCapability(db.CapWriteGlobalConfig)
}

func (s *Server) scalingHeartbeatTTL() time.Duration {
	interval := s.cfg.ClusterHeartbeatInterval
	if interval <= 0 {
		interval = 10 * time.Second
	}
	return 3 * interval
}

func (s *Server) scalingPrimaryID(instances []*db.ServerInstance) string {
	for _, inst := range instances {
		if inst.Role == db.InstanceRolePrimary && inst.Status != db.InstanceStatusRevoked {
			return inst.ID
		}
	}
	return ""
}

func (s *Server) scalingLeaderID() string {
	store, ok := s.scalingClusterStore()
	if !ok {
		return ""
	}
	leases, err := store.ListClusterLeases()
	if err != nil {
		return ""
	}
	now := time.Now().UTC()
	for _, l := range leases {
		if l.Name == "leader" && l.ExpiresAt.After(now) {
			return l.OwnerInstance
		}
	}
	return ""
}

func (s *Server) scalingInstanceView(inst *db.ServerInstance, ttl time.Duration, now time.Time) map[string]any {
	return map[string]any{
		"id":                inst.ID,
		"name":              inst.Name,
		"role":              inst.Role,
		"status":            inst.Status,
		"effective_status":  inst.EffectiveStatus(ttl, now),
		"capabilities":      inst.Capabilities,
		"hostname":          inst.Hostname,
		"version":           inst.Version,
		"mode":              inst.Mode,
		"internal_url":      inst.InternalURL,
		"public_url":        inst.PublicURL,
		"key_fingerprint":   inst.KeyFingerprint,
		"op_public_key":     inst.OpPublicKey,
		"credential_epoch":  inst.CredentialEpoch,
		"origin_ip":         inst.OriginIP,
		"started_at":        inst.StartedAt,
		"last_heartbeat_at": inst.LastHeartbeatAt,
		"stopped_at":        inst.StoppedAt,
		"approved_by":       inst.ApprovedBy,
		"approved_at":       inst.ApprovedAt,
		"revoked_at":        inst.RevokedAt,
		"revoked_by":        inst.RevokedBy,
		"revoke_reason":     inst.RevokeReason,
		"created_at":        inst.CreatedAt,
		"updated_at":        inst.UpdatedAt,
		"is_self":           inst.ID == s.clusterLocalID,
	}
}

func (s *Server) scalingInstanceMeta(instances []*db.ServerInstance, now time.Time) map[string]any {
	ttl := s.scalingHeartbeatTTL()
	total, online, offline, pending, revoked := 0, 0, 0, 0, 0
	for _, inst := range instances {
		total++
		switch inst.EffectiveStatus(ttl, now) {
		case "online":
			online++
		case "pending":
			pending++
		case "revoked":
			revoked++
		default:
			offline++
		}
	}
	meta := map[string]any{
		"cluster_enabled":         s.cfg.ClusterEnabled,
		"this_instance_id":        s.clusterLocalID,
		"leader_instance_id":      s.scalingLeaderID(),
		"primary_instance_id":     s.scalingPrimaryID(instances),
		"heartbeat_ttl_sec":       int(ttl.Seconds()),
		"total":                   total,
		"online":                  online,
		"offline":                 offline,
		"pending":                 pending,
		"revoked":                 revoked,
		"read_only":               s.scalingWhatIfReadOnly(),
		"can_manage":              s.clusterLocalID == "" || s.scalingLocalHas(db.CapManageInstances),
		"can_write_global_config": s.clusterLocalID == "" || s.scalingLocalHas(db.CapWriteGlobalConfig),
	}
	return meta
}

func (s *Server) scalingLocalHas(cap string) bool {
	store, ok := s.scalingClusterStore()
	if !ok || s.clusterLocalID == "" {
		return true
	}
	inst, err := store.GetServerInstance(s.clusterLocalID)
	if err != nil {
		return true
	}
	return inst.Status == db.InstanceStatusActive && inst.HasCapability(cap)
}

func (s *Server) handleScalingInstancesList(w http.ResponseWriter, r *http.Request) {
	store, ok := s.scalingClusterStore()
	if !ok {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "cluster storage is unavailable"})
		return
	}
	instances, err := store.ListServerInstances()
	if err != nil {
		writeInternalError(w, err, "ListServerInstances")
		return
	}
	now := time.Now().UTC()
	ttl := s.scalingHeartbeatTTL()
	out := make([]map[string]any, 0, len(instances))
	for _, inst := range instances {
		out = append(out, s.scalingInstanceView(inst, ttl, now))
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": out, "meta": s.scalingInstanceMeta(instances, now)})
}

func (s *Server) reloadScalingInstance(w http.ResponseWriter, store db.ClusterStore, id string) (*db.ServerInstance, bool) {
	inst, err := store.GetServerInstance(id)
	if errors.Is(err, db.ErrInstanceNotFound) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "instance not found"})
		return nil, false
	}
	if err != nil {
		writeInternalError(w, err, "GetServerInstance")
		return nil, false
	}
	return inst, true
}

func (s *Server) handleScalingInstanceGet(w http.ResponseWriter, r *http.Request) {
	store, ok := s.scalingClusterStore()
	if !ok {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "cluster storage is unavailable"})
		return
	}
	inst, ok := s.reloadScalingInstance(w, store, r.PathValue("id"))
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": s.scalingInstanceView(inst, s.scalingHeartbeatTTL(), time.Now().UTC())})
}

func (s *Server) handleScalingInstanceRename(w http.ResponseWriter, r *http.Request) {
	if !s.ensureLocalCapability(w, db.CapWriteGlobalConfig) {
		return
	}
	store, ok := s.scalingClusterStore()
	if !ok {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "cluster storage is unavailable"})
		return
	}
	var body struct {
		Name string `json:"name"`
	}
	if !readPanelObserveBody(w, r, &body) {
		return
	}
	mgr := &cluster.Manager{Store: store}
	inst, err := mgr.Rename(getUsernameFromCtx(r), s.clusterLocalID, r.PathValue("id"), body.Name)
	if err != nil {
		writeScalingClusterError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": s.scalingInstanceView(inst, s.scalingHeartbeatTTL(), time.Now().UTC())})
}

func (s *Server) scalingManager() (*cluster.Manager, bool, bool) {
	store, ok := s.scalingClusterStore()
	if !ok {
		return nil, false, false
	}
	return &cluster.Manager{Store: store}, true, s.ensureLocalCapabilityNoWrite()
}

// ensureWriteGlobalConfig enforces the cluster capability that protects
// global configuration from writes on read-only/secondary instances.
func (s *Server) ensureWriteGlobalConfig(w http.ResponseWriter) bool {
	return s.ensureLocalCapability(w, db.CapWriteGlobalConfig)
}

func (s *Server) ensureLocalCapabilityNoWrite() bool { return true }

func (s *Server) handleScalingInstanceApprove(w http.ResponseWriter, r *http.Request) {
	if !s.ensureLocalCapability(w, db.CapManageInstances) {
		return
	}
	store, _ := s.scalingClusterStore()
	mgr := &cluster.Manager{Store: store}
	if err := mgr.Approve(getUsernameFromCtx(r), s.clusterLocalID, r.PathValue("id")); err != nil {
		writeScalingClusterError(w, err)
		return
	}
	inst, ok := s.reloadScalingInstance(w, store, r.PathValue("id"))
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": s.scalingInstanceView(inst, s.scalingHeartbeatTTL(), time.Now().UTC())})
}

func (s *Server) handleScalingInstanceReject(w http.ResponseWriter, r *http.Request) {
	if !s.ensureLocalCapability(w, db.CapManageInstances) {
		return
	}
	store, _ := s.scalingClusterStore()
	mgr := &cluster.Manager{Store: store}
	if err := mgr.Reject(getUsernameFromCtx(r), s.clusterLocalID, r.PathValue("id")); err != nil {
		writeScalingClusterError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleScalingInstancePromote(w http.ResponseWriter, r *http.Request) {
	if !s.ensureLocalCapability(w, db.CapManageInstances) {
		return
	}
	store, _ := s.scalingClusterStore()
	mgr := &cluster.Manager{Store: store}
	if err := mgr.Promote(getUsernameFromCtx(r), s.clusterLocalID, r.PathValue("id")); err != nil {
		writeScalingClusterError(w, err)
		return
	}
	inst, ok := s.reloadScalingInstance(w, store, r.PathValue("id"))
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": s.scalingInstanceView(inst, s.scalingHeartbeatTTL(), time.Now().UTC())})
}

func (s *Server) handleScalingInstanceRole(w http.ResponseWriter, r *http.Request) {
	if !s.ensureLocalCapability(w, db.CapManageInstances) {
		return
	}
	store, _ := s.scalingClusterStore()
	var body struct {
		Role string `json:"role"`
	}
	if !readPanelObserveBody(w, r, &body) {
		return
	}
	mgr := &cluster.Manager{Store: store}
	if err := mgr.SetRole(getUsernameFromCtx(r), s.clusterLocalID, r.PathValue("id"), strings.TrimSpace(body.Role)); err != nil {
		writeScalingClusterError(w, err)
		return
	}
	inst, ok := s.reloadScalingInstance(w, store, r.PathValue("id"))
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": s.scalingInstanceView(inst, s.scalingHeartbeatTTL(), time.Now().UTC())})
}

func (s *Server) handleScalingInstanceCapability(w http.ResponseWriter, r *http.Request) {
	if !s.ensureLocalCapability(w, db.CapManageInstances) {
		return
	}
	store, _ := s.scalingClusterStore()
	var body struct {
		Capability string `json:"capability"`
		Enabled    *bool  `json:"enabled"`
	}
	if !readPanelObserveBody(w, r, &body) {
		return
	}
	enabled := true
	if body.Enabled != nil {
		enabled = *body.Enabled
	}
	mgr := &cluster.Manager{Store: store}
	if err := mgr.SetCapability(getUsernameFromCtx(r), s.clusterLocalID, r.PathValue("id"), strings.TrimSpace(body.Capability), enabled); err != nil {
		writeScalingClusterError(w, err)
		return
	}
	inst, ok := s.reloadScalingInstance(w, store, r.PathValue("id"))
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": s.scalingInstanceView(inst, s.scalingHeartbeatTTL(), time.Now().UTC())})
}

func (s *Server) handleScalingInstanceRevoke(w http.ResponseWriter, r *http.Request) {
	if !s.ensureLocalCapability(w, db.CapManageInstances) {
		return
	}
	store, _ := s.scalingClusterStore()
	var body struct {
		Reason string `json:"reason"`
	}
	if !readPanelObserveBody(w, r, &body) {
		return
	}
	mgr := &cluster.Manager{Store: store}
	id := r.PathValue("id")
	if err := mgr.Revoke(getUsernameFromCtx(r), s.clusterLocalID, id, body.Reason); err != nil {
		writeScalingClusterError(w, err)
		return
	}
	if _, err := store.AppendClusterEvent(s.clusterLocalID, "instance_revoked", id); err != nil {
		// Best-effort broadcast; revocation is already committed.
	}
	inst, ok := s.reloadScalingInstance(w, store, id)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": s.scalingInstanceView(inst, s.scalingHeartbeatTTL(), time.Now().UTC())})
}

func (s *Server) handleScalingJoinToken(w http.ResponseWriter, r *http.Request) {
	if !s.ensureLocalCapability(w, db.CapManageInstances) {
		return
	}
	store, _ := s.scalingClusterStore()
	var body struct {
		TTLMinutes int `json:"ttl_minutes"`
	}
	if !readPanelObserveBody(w, r, &body) {
		return
	}
	ttl := time.Duration(body.TTLMinutes) * time.Minute
	if ttl <= 0 {
		ttl = 30 * time.Minute
	}
	if ttl > 24*time.Hour {
		ttl = 24 * time.Hour
	}
	mgr := &cluster.Manager{Store: store}
	token, expires, err := mgr.CreateJoinToken(getUsernameFromCtx(r), s.clusterLocalID, ttl)
	if err != nil {
		writeInternalError(w, err, "CreateJoinToken")
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"data": map[string]any{
		"token":      token,
		"expires_at": expires,
	}})
}

func (s *Server) handleScalingAudit(w http.ResponseWriter, r *http.Request) {
	store, ok := s.scalingClusterStore()
	if !ok {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "cluster storage is unavailable"})
		return
	}
	limit := 100
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			limit = n
		}
	}
	entries, err := store.ListClusterAudit(limit)
	if err != nil {
		writeInternalError(w, err, "ListClusterAudit")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": entries})
}

func writeScalingClusterError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, db.ErrInstanceNotFound):
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "instance not found"})
	case errors.Is(err, db.ErrInstanceNotPending):
		writeJSON(w, http.StatusConflict, map[string]string{"error": "instance is not pending", "code": "not_pending"})
	case errors.Is(err, db.ErrInstanceNotRevocable):
		writeJSON(w, http.StatusConflict, map[string]string{"error": "instance cannot be revoked in its current state", "code": "not_revocable"})
	case errors.Is(err, db.ErrInstanceNotActive):
		writeJSON(w, http.StatusConflict, map[string]string{"error": "instance is not active", "code": "not_active"})
	case errors.Is(err, db.ErrInvalidInstanceRole):
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "role must be primary or member"})
	case errors.Is(err, cluster.ErrInvalidInstanceName):
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "name must be 1-80 characters without control characters"})
	case errors.Is(err, cluster.ErrInvalidCapability):
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "unknown capability"})
	case errors.Is(err, cluster.ErrSelfManagement):
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "an instance cannot change its own role or capabilities", "code": "self_management"})
	case errors.Is(err, cluster.ErrReasonRequired):
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "reason is required"})
	default:
		writeInternalError(w, err, "ScalingCluster")
	}
}

// ── Overview / capacity ──────────────────────────────────────────────

func (s *Server) handleScalingOverview(w http.ResponseWriter, r *http.Request) {
	data := map[string]any{"cluster_enabled": s.cfg.ClusterEnabled}
	if store, ok := s.scalingClusterStore(); ok {
		instances, err := store.ListServerInstances()
		if err != nil {
			writeInternalError(w, err, "ListServerInstances")
			return
		}
		meta := s.scalingInstanceMeta(instances, time.Now().UTC())
		data["instances_total"] = meta["total"]
		data["instances_online"] = meta["online"]
		data["instances_offline"] = meta["offline"]
		data["instances_pending"] = meta["pending"]
		data["instances_revoked"] = meta["revoked"]
		data["leader_instance_id"] = meta["leader_instance_id"]
		data["primary_instance_id"] = meta["primary_instance_id"]
	}
	if sc, ok := s.scalingStore(); ok {
		if relays, err := sc.ListScalingRelays(); err == nil {
			data["relay_count"] = len(relays)
		}
		if rules, err := sc.ListScalingRules(); err == nil {
			data["rules_count"] = len(rules)
		}
	}
	if total, online, err := s.db.GetPeerCount(); err == nil {
		data["devices_total"] = total
		data["devices_online"] = online
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": data})
}

func (s *Server) handleScalingCapacity(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.scalingStore()
	if !ok {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "scaling storage is unavailable"})
		return
	}
	relays, err := sc.ListScalingRelays()
	if err != nil {
		writeInternalError(w, err, "ListScalingRelays")
		return
	}
	maxSessions, maxBW := 0, 0
	for _, relay := range relays {
		maxSessions += relay.MaxSessions
		maxBW += relay.MaxBandwidthMbps
	}
	if maxSessions == 0 {
		maxSessions = 50
	}
	if maxBW == 0 {
		maxBW = 100
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": map[string]any{
		"relay_count":        len(relays),
		"max_devices":        500 + len(relays)*200,
		"max_sessions":       maxSessions,
		"max_bandwidth_mbps": maxBW,
	}})
}

// ── Relays ───────────────────────────────────────────────────────────

type scalingRelayBody struct {
	Name             string `json:"name"`
	Address          string `json:"address"`
	Location         string `json:"location"`
	MaxSessions      *int   `json:"max_sessions"`
	MaxBandwidthMbps *int   `json:"max_bandwidth_mbps"`
}

func validateScalingRelayBody(body scalingRelayBody) (name, address, location string, maxSessions, maxBW int, errMsg string) {
	name = strings.TrimSpace(body.Name)
	address = strings.TrimSpace(body.Address)
	location = strings.TrimSpace(body.Location)
	if utf8.RuneCountInString(name) < 1 || utf8.RuneCountInString(name) > 80 {
		return "", "", "", 0, 0, "name must be 1-80 characters"
	}
	if !scalingSafeTextRE.MatchString(name) {
		return "", "", "", 0, 0, "name contains invalid characters"
	}
	if !scalingAddressRE.MatchString(address) {
		return "", "", "", 0, 0, "address must be host:port (e.g. relay.example.com:21117)"
	}
	idx := strings.LastIndex(address, ":")
	port, convErr := strconv.Atoi(address[idx+1:])
	if convErr != nil || port < 1 || port > 65535 {
		return "", "", "", 0, 0, "invalid port"
	}
	if location != "" && utf8.RuneCountInString(location) > 80 {
		return "", "", "", 0, 0, "location too long"
	}
	maxSessions = 50
	if body.MaxSessions != nil {
		if *body.MaxSessions < 1 || *body.MaxSessions > 100000 {
			return "", "", "", 0, 0, "max_sessions out of range"
		}
		maxSessions = *body.MaxSessions
	}
	maxBW = 100
	if body.MaxBandwidthMbps != nil {
		if *body.MaxBandwidthMbps < 1 || *body.MaxBandwidthMbps > 1000000 {
			return "", "", "", 0, 0, "max_bandwidth_mbps out of range"
		}
		maxBW = *body.MaxBandwidthMbps
	}
	return name, address, location, maxSessions, maxBW, ""
}

func newScalingID() string {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return "r-" + strconv.FormatInt(time.Now().UnixNano(), 16)
	}
	return "r-" + hex.EncodeToString(b)
}

func (s *Server) handleScalingRelaysList(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.scalingStore()
	if !ok {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "scaling storage is unavailable"})
		return
	}
	relays, err := sc.ListScalingRelays()
	if err != nil {
		writeInternalError(w, err, "ListScalingRelays")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": relays})
}

func (s *Server) handleScalingRelayGet(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.scalingStore()
	if !ok {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "scaling storage is unavailable"})
		return
	}
	relay, err := sc.GetScalingRelay(r.PathValue("nodeId"))
	if errors.Is(err, db.ErrScalingRelayNotFound) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "not found"})
		return
	}
	if err != nil {
		writeInternalError(w, err, "GetScalingRelay")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": relay})
}

func (s *Server) handleScalingRelayCreate(w http.ResponseWriter, r *http.Request) {
	if !s.ensureLocalCapability(w, db.CapWriteGlobalConfig) {
		return
	}
	sc, ok := s.scalingStore()
	if !ok {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "scaling storage is unavailable"})
		return
	}
	var body scalingRelayBody
	if !readPanelObserveBody(w, r, &body) {
		return
	}
	name, address, location, maxSessions, maxBW, msg := validateScalingRelayBody(body)
	if msg != "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": msg})
		return
	}
	if count, err := sc.CountScalingRelays(); err == nil && count >= maxScalingRelays {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "too many relay entries (max 100)"})
		return
	}
	relay := &db.ScalingRelayNode{
		ID: newScalingID(), Name: name, Address: address, Location: location,
		MaxSessions: maxSessions, MaxBandwidthMbps: maxBW,
	}
	if err := sc.CreateScalingRelay(relay); err != nil {
		if errors.Is(err, db.ErrScalingRelayAddressExists) {
			writeJSON(w, http.StatusConflict, map[string]string{"error": "a relay with this address already exists"})
			return
		}
		writeInternalError(w, err, "CreateScalingRelay")
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"data": relay})
}

func (s *Server) handleScalingRelayUpdate(w http.ResponseWriter, r *http.Request) {
	if !s.ensureLocalCapability(w, db.CapWriteGlobalConfig) {
		return
	}
	sc, ok := s.scalingStore()
	if !ok {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "scaling storage is unavailable"})
		return
	}
	var body scalingRelayBody
	if !readPanelObserveBody(w, r, &body) {
		return
	}
	name, address, location, maxSessions, maxBW, msg := validateScalingRelayBody(body)
	if msg != "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": msg})
		return
	}
	relay, err := sc.GetScalingRelay(r.PathValue("nodeId"))
	if errors.Is(err, db.ErrScalingRelayNotFound) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "not found"})
		return
	}
	if err != nil {
		writeInternalError(w, err, "GetScalingRelay")
		return
	}
	relay.Name, relay.Address, relay.Location = name, address, location
	relay.MaxSessions, relay.MaxBandwidthMbps = maxSessions, maxBW
	if err := sc.UpdateScalingRelay(relay); err != nil {
		if errors.Is(err, db.ErrScalingRelayAddressExists) {
			writeJSON(w, http.StatusConflict, map[string]string{"error": "another relay already uses this address"})
			return
		}
		if errors.Is(err, db.ErrScalingRelayNotFound) {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "not found"})
			return
		}
		writeInternalError(w, err, "UpdateScalingRelay")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": relay})
}

func (s *Server) handleScalingRelayDelete(w http.ResponseWriter, r *http.Request) {
	if !s.ensureLocalCapability(w, db.CapWriteGlobalConfig) {
		return
	}
	sc, ok := s.scalingStore()
	if !ok {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "scaling storage is unavailable"})
		return
	}
	deleted, err := sc.DeleteScalingRelay(r.PathValue("nodeId"))
	if err != nil {
		writeInternalError(w, err, "DeleteScalingRelay")
		return
	}
	if !deleted {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "not found"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleScalingRelayHealth(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"data": nil, "note": "live relay telemetry not yet available"})
}

func (s *Server) handleScalingRelayMetrics(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"data": []any{}, "note": "live relay telemetry not yet available"})
}

// ── Assignment rules ────────────────────────────────────────────────

type scalingRuleBody struct {
	Name        string `json:"name"`
	MatchType   string `json:"match_type"`
	MatchValue  string `json:"match_value"`
	TargetRelay string `json:"target_relay"`
	Fallback    string `json:"fallback"`
	Priority    *int   `json:"priority"`
	Enabled     *bool  `json:"enabled"`
}

func validateScalingRuleBody(body scalingRuleBody) (name, matchType, matchValue, target, fallback string, priority int, enabled bool, msg string) {
	name = strings.TrimSpace(body.Name)
	matchType = strings.TrimSpace(body.MatchType)
	matchValue = strings.TrimSpace(body.MatchValue)
	target = strings.TrimSpace(body.TargetRelay)
	fallback = strings.TrimSpace(body.Fallback)
	if utf8.RuneCountInString(name) < 1 || utf8.RuneCountInString(name) > 80 {
		return "", "", "", "", "", 0, false, "name must be 1-80 characters"
	}
	switch matchType {
	case "subnet", "group", "tag", "country", "device_id":
	default:
		return "", "", "", "", "", 0, false, "invalid match_type"
	}
	if utf8.RuneCountInString(matchValue) < 1 || utf8.RuneCountInString(matchValue) > 200 {
		return "", "", "", "", "", 0, false, "match_value required"
	}
	priority = 10
	if body.Priority != nil {
		if *body.Priority < 0 || *body.Priority > 1000 {
			return "", "", "", "", "", 0, false, "priority out of range"
		}
		priority = *body.Priority
	}
	if fallback == "" {
		fallback = "master"
	}
	enabled = true
	if body.Enabled != nil {
		enabled = *body.Enabled
	}
	return name, matchType, matchValue, target, fallback, priority, enabled, ""
}

func (s *Server) handleScalingRulesList(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.scalingStore()
	if !ok {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "scaling storage is unavailable"})
		return
	}
	rules, err := sc.ListScalingRules()
	if err != nil {
		writeInternalError(w, err, "ListScalingRules")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": rules})
}

func (s *Server) handleScalingRuleCreate(w http.ResponseWriter, r *http.Request) {
	if !s.ensureLocalCapability(w, db.CapWriteGlobalConfig) {
		return
	}
	sc, ok := s.scalingStore()
	if !ok {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "scaling storage is unavailable"})
		return
	}
	var body scalingRuleBody
	if !readPanelObserveBody(w, r, &body) {
		return
	}
	name, matchType, matchValue, target, fallback, priority, enabled, msg := validateScalingRuleBody(body)
	if msg != "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": msg})
		return
	}
	if count, err := sc.CountScalingRules(); err == nil && count >= maxScalingRules {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "too many rules (max 200)"})
		return
	}
	rule := &db.ScalingAssignmentRule{
		ID: newScalingID(), Name: name, MatchType: matchType, MatchValue: matchValue,
		TargetRelay: target, Fallback: fallback, Priority: priority, Enabled: enabled,
	}
	if err := sc.CreateScalingRule(rule); err != nil {
		writeInternalError(w, err, "CreateScalingRule")
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"data": rule})
}

func (s *Server) handleScalingRuleUpdate(w http.ResponseWriter, r *http.Request) {
	if !s.ensureLocalCapability(w, db.CapWriteGlobalConfig) {
		return
	}
	sc, ok := s.scalingStore()
	if !ok {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "scaling storage is unavailable"})
		return
	}
	var body scalingRuleBody
	if !readPanelObserveBody(w, r, &body) {
		return
	}
	name, matchType, matchValue, target, fallback, priority, enabled, msg := validateScalingRuleBody(body)
	if msg != "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": msg})
		return
	}
	rule, err := sc.GetScalingRule(r.PathValue("ruleId"))
	if errors.Is(err, db.ErrScalingRuleNotFound) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "not found"})
		return
	}
	if err != nil {
		writeInternalError(w, err, "GetScalingRule")
		return
	}
	rule.Name, rule.MatchType, rule.MatchValue = name, matchType, matchValue
	rule.TargetRelay, rule.Fallback, rule.Priority, rule.Enabled = target, fallback, priority, enabled
	if err := sc.UpdateScalingRule(rule); err != nil {
		if errors.Is(err, db.ErrScalingRuleNotFound) {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "not found"})
			return
		}
		writeInternalError(w, err, "UpdateScalingRule")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": rule})
}

func (s *Server) handleScalingRuleDelete(w http.ResponseWriter, r *http.Request) {
	if !s.ensureLocalCapability(w, db.CapWriteGlobalConfig) {
		return
	}
	sc, ok := s.scalingStore()
	if !ok {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "scaling storage is unavailable"})
		return
	}
	deleted, err := sc.DeleteScalingRule(r.PathValue("ruleId"))
	if err != nil {
		writeInternalError(w, err, "DeleteScalingRule")
		return
	}
	if !deleted {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "not found"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}
