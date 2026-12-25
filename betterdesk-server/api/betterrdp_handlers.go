package api

// BetterRDP connector integration.
//
// A BetterRDP host connects outbound over WebSocket, authenticates each
// upgrade with its paired P-256 identity key and relays opaque, end-to-end
// encrypted frames between the browser viewer and the host session. The
// server only pairs sessions and forwards frames; it never sees credentials
// or desktop content.

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"log"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/unitronix/betterdesk-server/db"
)

const (
	betterRdpIdentityKeyPrefix    = "betterrdp_identity_key_"
	betterRdpFingerprintPrefix    = "betterrdp_fingerprint_"
	betterRdpMaxFrameBytes        = 16 << 20
	betterRdpMaxViewersPerDevice  = 16
	betterRdpMaxSendQueue         = 128
	betterRdpAgentAuthVersionLine = "BDRDP-Agent-v1"
)

var (
	betterRdpDeviceIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{3,64}$`)
	betterRdpHubState        = newBetterRdpHub()
)

type betterRdpOut struct {
	msgType websocket.MessageType
	data    []byte
}

type betterRdpAgent struct {
	deviceID string
	conn     *websocket.Conn
	ctx      context.Context
	cancel   context.CancelFunc
	sendCh   chan betterRdpOut
}

type betterRdpViewer struct {
	deviceID string
	handle   uint32
	conn     *websocket.Conn
	ctx      context.Context
	cancel   context.CancelFunc
	sendCh   chan betterRdpOut
}

type betterRdpHub struct {
	mu         sync.Mutex
	agents     map[string]*betterRdpAgent
	viewers    map[string]map[uint32]*betterRdpViewer
	nextHandle uint32
}

func newBetterRdpHub() *betterRdpHub {
	return &betterRdpHub{
		agents:  make(map[string]*betterRdpAgent),
		viewers: make(map[string]map[uint32]*betterRdpViewer),
	}
}

func (h *betterRdpHub) connected(deviceID string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	_, ok := h.agents[deviceID]
	return ok
}

func (h *betterRdpHub) sessionCount(deviceID string) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.viewers[deviceID])
}

func (h *betterRdpHub) registerAgent(deviceID string, conn *websocket.Conn, ctx context.Context, cancel context.CancelFunc) (*betterRdpAgent, *betterRdpAgent) {
	agent := &betterRdpAgent{
		deviceID: deviceID,
		conn:     conn,
		ctx:      ctx,
		cancel:   cancel,
		sendCh:   make(chan betterRdpOut, betterRdpMaxSendQueue),
	}
	h.mu.Lock()
	previous := h.agents[deviceID]
	h.agents[deviceID] = agent
	viewers := h.viewers[deviceID]
	for _, viewer := range viewers {
		viewer.cancel()
	}
	delete(h.viewers, deviceID)
	h.mu.Unlock()
	if previous != nil {
		previous.cancel()
	}
	return agent, previous
}

func (h *betterRdpHub) unregisterAgent(agent *betterRdpAgent) bool {
	removed := false
	h.mu.Lock()
	if current, ok := h.agents[agent.deviceID]; ok && current == agent {
		delete(h.agents, agent.deviceID)
		for handle, viewer := range h.viewers[agent.deviceID] {
			viewer.cancel()
			delete(h.viewers[agent.deviceID], handle)
		}
		delete(h.viewers, agent.deviceID)
		removed = true
	}
	h.mu.Unlock()
	agent.cancel()
	return removed
}

func (h *betterRdpHub) registerViewer(deviceID string, conn *websocket.Conn, ctx context.Context, cancel context.CancelFunc) (*betterRdpViewer, *betterRdpAgent, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	agent, ok := h.agents[deviceID]
	if !ok {
		return nil, nil, false
	}
	if len(h.viewers[deviceID]) >= betterRdpMaxViewersPerDevice {
		return nil, agent, false
	}
	h.nextHandle++
	if h.nextHandle == 0 {
		h.nextHandle = 1
	}
	handle := h.nextHandle
	viewer := &betterRdpViewer{
		deviceID: deviceID,
		handle:   handle,
		conn:     conn,
		ctx:      ctx,
		cancel:   cancel,
		sendCh:   make(chan betterRdpOut, betterRdpMaxSendQueue),
	}
	if h.viewers[deviceID] == nil {
		h.viewers[deviceID] = make(map[uint32]*betterRdpViewer)
	}
	h.viewers[deviceID][handle] = viewer
	return viewer, agent, true
}

func (h *betterRdpHub) unregisterViewer(viewer *betterRdpViewer) {
	h.mu.Lock()
	if viewers, ok := h.viewers[viewer.deviceID]; ok {
		delete(viewers, viewer.handle)
		if len(viewers) == 0 {
			delete(h.viewers, viewer.deviceID)
		}
	}
	h.mu.Unlock()
	viewer.cancel()
}

func (h *betterRdpHub) agentFor(deviceID string) *betterRdpAgent {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.agents[deviceID]
}

func (h *betterRdpHub) viewerFor(deviceID string, handle uint32) *betterRdpViewer {
	h.mu.Lock()
	defer h.mu.Unlock()
	if viewers, ok := h.viewers[deviceID]; ok {
		return viewers[handle]
	}
	return nil
}

func (h *betterRdpHub) closeViewer(deviceID string, handle uint32) {
	h.mu.Lock()
	var viewer *betterRdpViewer
	if viewers, ok := h.viewers[deviceID]; ok {
		viewer = viewers[handle]
	}
	h.mu.Unlock()
	if viewer != nil {
		viewer.cancel()
	}
}

func (h *betterRdpHub) removeViewer(deviceID string, handle uint32) {
	h.mu.Lock()
	if viewers, ok := h.viewers[deviceID]; ok {
		delete(viewers, handle)
		if len(viewers) == 0 {
			delete(h.viewers, deviceID)
		}
	}
	h.mu.Unlock()
}

// revokeDevice drops the host channel and closes every active browser viewer
// for a device that has been deleted or banned.
func (h *betterRdpHub) revokeDevice(deviceID string) {
	h.mu.Lock()
	agent := h.agents[deviceID]
	delete(h.agents, deviceID)
	viewers := h.viewers[deviceID]
	delete(h.viewers, deviceID)
	h.mu.Unlock()
	if agent != nil {
		agent.cancel()
	}
	for _, viewer := range viewers {
		viewer.cancel()
	}
}

func (s *Server) revokeBetterRdpAccess(deviceID string) {
	betterRdpHubState.revokeDevice(deviceID)
	if s.db != nil {
		if err := s.db.DeleteUserBetterRdpCredentialsByDevice(deviceID); err != nil {
			log.Printf("[betterrdp] delete saved credentials for %s: %v", deviceID, err)
		}
	}
}

func (s *Server) betterRdpEnabled() bool {
	return s != nil && s.cfg != nil && s.cfg.BetterRdpEnabled
}

// handleBetterRdpPair enrolls a BetterRDP host with an operator pairing code.
// POST /api/betterrdp/pair
func (s *Server) handleBetterRdpPair(w http.ResponseWriter, r *http.Request) {
	if !s.betterRdpEnabled() {
		http.Error(w, "betterrdp_disabled", http.StatusServiceUnavailable)
		return
	}
	var body struct {
		Code        string `json:"code"`
		DeviceID    string `json:"device_id"`
		DeviceName  string `json:"device_name"`
		Hostname    string `json:"hostname"`
		Platform    string `json:"platform"`
		Version     string `json:"version"`
		IdentityKey string `json:"identity_key"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, "invalid JSON", http.StatusBadRequest)
		return
	}
	deviceID := strings.TrimSpace(body.DeviceID)
	if !betterRdpDeviceIDPattern.MatchString(deviceID) {
		http.Error(w, "invalid device_id", http.StatusBadRequest)
		return
	}
	keyDER, err := base64.StdEncoding.DecodeString(strings.TrimSpace(body.IdentityKey))
	if err != nil {
		http.Error(w, "invalid identity_key", http.StatusBadRequest)
		return
	}
	if _, err := parseBetterRdpIdentityKey(keyDER); err != nil {
		http.Error(w, "identity_key must be a P-256 public key", http.StatusBadRequest)
		return
	}
	if banned, _ := s.db.IsPeerBanned(deviceID); banned {
		http.Error(w, "device is banned", http.StatusForbidden)
		return
	}
	if removed, _ := s.db.IsPeerSoftDeleted(deviceID); removed {
		http.Error(w, "device has been removed", http.StatusForbidden)
		return
	}
	if existing, _ := s.db.GetPeer(deviceID); existing != nil &&
		existing.DeviceType != "" && !strings.EqualFold(existing.DeviceType, "betterrdp") {
		http.Error(w, "device_id is already used by another device type", http.StatusConflict)
		return
	}

	record := s.consumePairingCode(w, body.Code)
	if record == nil {
		return
	}

	clientIP := s.remoteIP(r)
	displayName := strings.TrimSpace(body.DeviceName)
	if len(displayName) > 128 {
		displayName = displayName[:128]
	}
	hostname := strings.TrimSpace(body.Hostname)
	if len(hostname) > 128 {
		hostname = hostname[:128]
	}
	fingerprint := betterRdpFingerprint(keyDER)
	if displayName == "" {
		displayName = hostname
	}
	if err := s.db.UpsertPeer(&db.Peer{
		ID:          deviceID,
		IP:          clientIP,
		Hostname:    hostname,
		DisplayName: displayName,
		OS:          strings.TrimSpace(body.Platform),
		Version:     strings.TrimSpace(body.Version),
		DeviceType:  "betterrdp",
		Status:      "ONLINE",
		LastOnline:  time.Now().UTC(),
	}); err != nil {
		http.Error(w, "failed to enroll BetterRDP host", http.StatusInternalServerError)
		return
	}
	_ = s.db.UpdatePeerFields(deviceID, map[string]string{"device_type": "betterrdp"})
	if err := s.db.SetConfig(betterRdpIdentityKeyPrefix+deviceID, base64.StdEncoding.EncodeToString(keyDER)); err != nil {
		http.Error(w, "failed to store host identity", http.StatusInternalServerError)
		return
	}
	if err := s.db.SetConfig(betterRdpFingerprintPrefix+deviceID, fingerprint); err != nil {
		http.Error(w, "failed to store host fingerprint", http.StatusInternalServerError)
		return
	}
	if displayName != "" {
		_ = s.db.SetConfig("device_display_name_"+deviceID, displayName)
	}
	if s.auditLog != nil {
		s.auditLog.Log("betterrdp_paired", clientIP, deviceID, map[string]string{
			"id": record.ID, "fingerprint": fingerprint, "hostname": hostname,
		})
	}
	serverName := s.loadBrandingConfig().CompanyName
	writeJSON(w, http.StatusOK, map[string]any{
		"success":     true,
		"device_id":   deviceID,
		"fingerprint": fingerprint,
		"server_name": serverName,
	})
}

// handleBetterRdpInfo returns public connector metadata for the console.
// GET /api/betterrdp/devices/{id}/info
func (s *Server) handleBetterRdpInfo(w http.ResponseWriter, r *http.Request) {
	if !s.betterRdpEnabled() {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "betterrdp_disabled"})
		return
	}
	deviceID := r.PathValue("id")
	if !betterRdpDeviceIDPattern.MatchString(deviceID) {
		http.Error(w, "invalid device id", http.StatusBadRequest)
		return
	}
	fingerprint, _ := s.db.GetConfig(betterRdpFingerprintPrefix + deviceID)
	writeJSON(w, http.StatusOK, map[string]any{
		"device_id":       deviceID,
		"device_type":     "betterrdp",
		"fingerprint":     fingerprint,
		"connected":       betterRdpHubState.connected(deviceID),
		"active_sessions": betterRdpHubState.sessionCount(deviceID),
		"protocol":        1,
	})
}

// handleBetterRdpViewer bridges one browser WebSocket to the paired host.
// GET /api/betterrdp/devices/{id}/session
func (s *Server) handleBetterRdpViewer(w http.ResponseWriter, r *http.Request) {
	if !s.betterRdpEnabled() {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "betterrdp_disabled"})
		return
	}
	deviceID := r.PathValue("id")
	if !betterRdpDeviceIDPattern.MatchString(deviceID) {
		http.Error(w, "invalid device id", http.StatusBadRequest)
		return
	}
	agent := betterRdpHubState.agentFor(deviceID)
	if agent == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "host_offline"})
		return
	}
	conn, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	conn.SetReadLimit(betterRdpMaxFrameBytes)

	ctx, cancel := context.WithCancel(r.Context())
	viewer, registeredAgent, ok := betterRdpHubState.registerViewer(deviceID, conn, ctx, cancel)
	if !ok || registeredAgent == nil {
		_ = conn.Close(websocket.StatusTryAgainLater, "host unavailable")
		return
	}
	defer func() {
		betterRdpHubState.removeViewer(viewer.deviceID, viewer.handle)
		viewer.cancel()
		conn.CloseNow()
	}()

	if err := sendBetterRdpControl(viewer.ctx, agent, map[string]any{
		"type": "session_open", "handle": viewer.handle,
	}); err != nil {
		return
	}

	var writerWG sync.WaitGroup
	writerWG.Add(1)
	go func() {
		defer writerWG.Done()
		for {
			select {
			case <-viewer.ctx.Done():
				return
			case out := <-viewer.sendCh:
				writeCtx, writeCancel := context.WithTimeout(viewer.ctx, 15*time.Second)
				err := viewer.conn.Write(writeCtx, out.msgType, out.data)
				writeCancel()
				if err != nil {
					viewer.cancel()
					return
				}
			}
		}
	}()

	for {
		msgType, data, err := conn.Read(viewer.ctx)
		if err != nil {
			break
		}
		kind := byte(0)
		if msgType == websocket.MessageBinary {
			kind = 1
		}
		wrapped := wrapBetterRdpFrame(viewer.handle, kind, data)
		if err := sendBetterRdpOut(viewer.ctx, agent, betterRdpOut{msgType: websocket.MessageBinary, data: wrapped}); err != nil {
			break
		}
	}

	_ = sendBetterRdpControl(context.Background(), agent, map[string]any{
		"type": "session_close", "handle": viewer.handle,
	})
	viewer.cancel()
	writerWG.Wait()
}

func wrapBetterRdpFrame(handle uint32, kind byte, payload []byte) []byte {
	frame := make([]byte, 5+len(payload))
	binary.BigEndian.PutUint32(frame[:4], handle)
	frame[4] = kind
	copy(frame[5:], payload)
	return frame
}

func unwrapBetterRdpFrame(frame []byte) (uint32, byte, []byte, bool) {
	if len(frame) < 5 {
		return 0, 0, nil, false
	}
	return binary.BigEndian.Uint32(frame[:4]), frame[4], frame[5:], true
}

func sendBetterRdpControl(ctx context.Context, agent *betterRdpAgent, payload any) error {
	data, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	return sendBetterRdpOut(ctx, agent, betterRdpOut{msgType: websocket.MessageText, data: data})
}

func sendBetterRdpOut(ctx context.Context, agent *betterRdpAgent, out betterRdpOut) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-agent.ctx.Done():
		return agent.ctx.Err()
	case agent.sendCh <- out:
		return nil
	}
}

// handleBetterRdpAgent accepts the host's outbound WebSocket connection.
// GET /ws/betterrdp/agent
func (s *Server) handleBetterRdpAgent(w http.ResponseWriter, r *http.Request) {
	if !s.betterRdpEnabled() {
		http.Error(w, "betterrdp_disabled", http.StatusServiceUnavailable)
		return
	}
	deviceID := strings.TrimSpace(r.Header.Get("X-BDRDP-Device"))
	if !betterRdpDeviceIDPattern.MatchString(deviceID) {
		http.Error(w, "invalid device", http.StatusUnauthorized)
		return
	}
	if err := s.verifyBetterRdpAgentRequest(r, deviceID); err != nil {
		http.Error(w, "device authentication failed", http.StatusUnauthorized)
		return
	}
	conn, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	conn.SetReadLimit(betterRdpMaxFrameBytes)

	ctx, cancel := context.WithCancel(r.Context())
	agent, _ := betterRdpHubState.registerAgent(deviceID, conn, ctx, cancel)
	agentIP := s.remoteIP(r)
	_ = s.db.UpdatePeerStatus(deviceID, "ONLINE", agentIP, "betterrdp")
	defer func() {
		if betterRdpHubState.unregisterAgent(agent) {
			_ = s.db.UpdatePeerStatus(deviceID, "OFFLINE", agentIP, "betterrdp")
		}
		conn.CloseNow()
	}()

	var writerWG sync.WaitGroup
	writerWG.Add(1)
	go func() {
		defer writerWG.Done()
		for {
			select {
			case <-agent.ctx.Done():
				return
			case out := <-agent.sendCh:
				writeCtx, writeCancel := context.WithTimeout(agent.ctx, 15*time.Second)
				err := agent.conn.Write(writeCtx, out.msgType, out.data)
				writeCancel()
				if err != nil {
					agent.cancel()
					return
				}
			}
		}
	}()

	_ = sendBetterRdpControl(ctx, agent, map[string]any{
		"type": "welcome", "device_id": deviceID, "protocol": 1,
	})

	for {
		msgType, data, err := conn.Read(ctx)
		if err != nil {
			break
		}
		if msgType == websocket.MessageBinary {
			handle, kind, payload, ok := unwrapBetterRdpFrame(data)
			if !ok {
				continue
			}
			viewer := betterRdpHubState.viewerFor(deviceID, handle)
			if viewer == nil {
				continue
			}
			outType := websocket.MessageText
			if kind == 1 {
				outType = websocket.MessageBinary
			}
			select {
			case <-viewer.ctx.Done():
			case viewer.sendCh <- betterRdpOut{msgType: outType, data: payload}:
			}
			continue
		}

		var ctrl struct {
			Type   string `json:"type"`
			Handle uint32 `json:"handle"`
			OK     *bool  `json:"ok"`
			Error  string `json:"error"`
		}
		if json.Unmarshal(data, &ctrl) != nil {
			continue
		}
		switch ctrl.Type {
		case "ping":
			_ = sendBetterRdpControl(ctx, agent, map[string]any{"type": "pong"})
		case "session_ack":
			if ctrl.OK != nil && !*ctrl.OK {
				betterRdpHubState.closeViewer(deviceID, ctrl.Handle)
			}
		case "session_closed":
			betterRdpHubState.closeViewer(deviceID, ctrl.Handle)
		}
	}

	agent.cancel()
	writerWG.Wait()
}

func (s *Server) verifyBetterRdpAgentRequest(r *http.Request, deviceID string) error {
	peer, err := s.db.GetPeer(deviceID)
	if err != nil || peer == nil {
		return errBetterRdpAuth("unknown device")
	}
	if peer.DeviceType != "" && !strings.EqualFold(peer.DeviceType, "betterrdp") {
		return errBetterRdpAuth("not a BetterRDP device")
	}
	if banned, _ := s.db.IsPeerBanned(deviceID); banned {
		return errBetterRdpAuth("device is banned")
	}
	if removed, _ := s.db.IsPeerSoftDeleted(deviceID); removed {
		return errBetterRdpAuth("device has been removed")
	}

	timestamp := strings.TrimSpace(r.Header.Get("X-BDRDP-Timestamp"))
	nonce := strings.TrimSpace(r.Header.Get("X-BDRDP-Nonce"))
	signatureB64 := strings.TrimSpace(r.Header.Get("X-BDRDP-Signature"))
	if timestamp == "" || nonce == "" || signatureB64 == "" {
		return errBetterRdpAuth("missing signed headers")
	}
	parsedTS, err := time.Parse(time.RFC3339, timestamp)
	if err != nil {
		return errBetterRdpAuth("invalid timestamp")
	}
	now := time.Now().UTC()
	delta := now.Sub(parsedTS.UTC())
	if delta < 0 {
		delta = -delta
	}
	if delta > 5*time.Minute {
		return errBetterRdpAuth("timestamp outside allowed skew")
	}
	stored, err := s.db.GetConfig(betterRdpIdentityKeyPrefix + deviceID)
	if err != nil || stored == "" {
		return errBetterRdpAuth("no stored identity key")
	}
	keyDER, err := base64.StdEncoding.DecodeString(stored)
	if err != nil {
		return errBetterRdpAuth("invalid stored identity key")
	}
	pub, err := parseBetterRdpIdentityKey(keyDER)
	if err != nil {
		return errBetterRdpAuth("invalid stored identity key")
	}
	signature, err := base64.StdEncoding.DecodeString(signatureB64)
	if err != nil {
		return errBetterRdpAuth("invalid signature encoding")
	}
	payload := betterRdpSignaturePayload(deviceID, timestamp, nonce)
	digest := sha256.Sum256(payload)
	if !ecdsa.VerifyASN1(pub, digest[:], signature) {
		return errBetterRdpAuth("invalid signature")
	}
	if mgmtNonceCache.markUsed("betterrdp:"+deviceID+":"+nonce, now) {
		return errBetterRdpAuth("replayed signature")
	}
	return nil
}

type betterRdpAuthError string

func (e betterRdpAuthError) Error() string { return string(e) }

func errBetterRdpAuth(reason string) error { return betterRdpAuthError(reason) }

func betterRdpSignaturePayload(deviceID, timestamp, nonce string) []byte {
	return []byte(betterRdpAgentAuthVersionLine + "\n" + deviceID + "\n" + timestamp + "\n" + nonce)
}

func parseBetterRdpIdentityKey(keyDER []byte) (*ecdsa.PublicKey, error) {
	parsed, err := x509.ParsePKIXPublicKey(keyDER)
	if err != nil {
		return nil, err
	}
	key, ok := parsed.(*ecdsa.PublicKey)
	if !ok || key.Curve != elliptic.P256() {
		return nil, betterRdpAuthError("identity key must be P-256 ECDSA")
	}
	return key, nil
}

func betterRdpFingerprint(keyDER []byte) string {
	sum := sha256.Sum256(keyDER)
	return hex.EncodeToString(sum[:])
}
