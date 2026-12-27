package api

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/unitronix/betterdesk-server/audit"
	"github.com/unitronix/betterdesk-server/browseragent"
	"github.com/unitronix/betterdesk-server/db"
	"github.com/unitronix/betterdesk-server/webpush"
)

const (
	browserAgentPushPrefix      = "browser_agent_push_"
	browserAgentPendingPrefix   = "browser_agent_pending_"
	browserAgentVAPIDPrivateKey = "browser_agent_vapid_private"
	browserAgentVAPIDPublicKey  = "browser_agent_vapid_public"
)

type browserAgentPushRecord struct {
	Subscription webpush.Subscription `json:"subscription"`
	UpdatedAt    time.Time            `json:"updated_at"`
}

type browserAgentPendingRecord struct {
	ID          string    `json:"id"`
	DeviceID    string    `json:"device_id"`
	RequestedBy string    `json:"requested_by"`
	RequestedAt time.Time `json:"requested_at"`
	ExpiresAt   time.Time `json:"expires_at"`
	Message     string    `json:"message"`
}

func (s *Server) browserAgentStore() *browseragent.Store {
	return &browseragent.Store{DB: s.db}
}

func randomHex(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func newBrowserAgentDeviceID() (string, error) {
	suffix, err := randomHex(6)
	if err != nil {
		return "", err
	}
	return "BRW-" + strings.ToUpper(suffix), nil
}

func (s *Server) browserAgentVAPIDKeys() (*webpush.VAPIDKeys, error) {
	s.vapidMu.Lock()
	defer s.vapidMu.Unlock()
	rawPrivate, err := s.db.GetConfig(browserAgentVAPIDPrivateKey)
	if err == nil && strings.TrimSpace(rawPrivate) != "" {
		keys, parseErr := webpush.ParseVAPIDKeys(rawPrivate)
		if parseErr == nil {
			_ = s.db.SetConfig(browserAgentVAPIDPublicKey, keys.PublicKeyBase64())
			return keys, nil
		}
		log.Printf("[browser-agent] stored VAPID key invalid, regenerating: %v", parseErr)
	}
	keys, privateB64, publicB64, err := webpush.GenerateVAPIDKeys()
	if err != nil {
		return nil, err
	}
	// First writer wins across instances sharing the database: generate locally,
	// try to claim the key, and adopt the winner when another instance won.
	if store, ok := s.db.(db.ClusterStore); ok {
		stored, created, err := store.GetOrCreateConfig(browserAgentVAPIDPrivateKey, privateB64)
		if err == nil && !created {
			if winner, parseErr := webpush.ParseVAPIDKeys(stored); parseErr == nil {
				_ = s.db.SetConfig(browserAgentVAPIDPublicKey, winner.PublicKeyBase64())
				return winner, nil
			}
			log.Printf("[browser-agent] stored VAPID key from database is invalid; replacing it")
		} else if err != nil {
			return nil, err
		}
	}
	if err := s.db.SetConfig(browserAgentVAPIDPrivateKey, privateB64); err != nil {
		return nil, err
	}
	if err := s.db.SetConfig(browserAgentVAPIDPublicKey, publicB64); err != nil {
		return nil, err
	}
	return keys, nil
}

func webPushSubject() string {
	if v := strings.TrimSpace(os.Getenv("BETTERDESK_WEBPUSH_SUBJECT")); v != "" {
		return v
	}
	return webpush.DefaultSubject
}

func decodePushKey(value string) ([]byte, error) {
	value = strings.TrimSpace(value)
	if data, err := base64.RawURLEncoding.DecodeString(value); err == nil {
		return data, nil
	}
	return base64.URLEncoding.DecodeString(value)
}

func validatePushSubscription(sub webpush.Subscription) error {
	endpoint := strings.TrimSpace(sub.Endpoint)
	if endpoint == "" || len(endpoint) > 2048 {
		return fmt.Errorf("invalid push endpoint")
	}
	parsed, err := url.Parse(endpoint)
	if err != nil || parsed.Scheme != "https" || parsed.Host == "" {
		return fmt.Errorf("push endpoint must be an https URL")
	}
	p256dh, err := decodePushKey(sub.Keys.P256dh)
	if err != nil || len(p256dh) != 65 || p256dh[0] != 4 {
		return fmt.Errorf("invalid p256dh key")
	}
	authSecret, err := decodePushKey(sub.Keys.Auth)
	if err != nil || len(authSecret) < 16 {
		return fmt.Errorf("invalid auth secret")
	}
	return nil
}

// requireBrowserAgentToken authenticates a public browser-agent API call using
// the active device token bound to an enabled browser_agent peer.
func (s *Server) requireBrowserAgentToken(w http.ResponseWriter, deviceID, token string) *db.Peer {
	if !s.hasBoundActiveDeviceToken(deviceID, token) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "invalid device token"})
		return nil
	}
	peer, err := s.db.GetPeer(deviceID)
	if err != nil || peer == nil || peer.DeviceType != "browser_agent" || peer.Disabled || peer.Banned || peer.SoftDeleted {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "invalid browser agent credential"})
		return nil
	}
	return peer
}

func (s *Server) browserAgentPushRecord(deviceID string) (*browserAgentPushRecord, error) {
	raw, err := s.db.GetConfig(browserAgentPushPrefix + deviceID)
	if err != nil || strings.TrimSpace(raw) == "" {
		return nil, err
	}
	var rec browserAgentPushRecord
	if err := json.Unmarshal([]byte(raw), &rec); err != nil {
		return nil, err
	}
	return &rec, nil
}

func (s *Server) browserAgentPendingRecord(deviceID string) (*browserAgentPendingRecord, error) {
	raw, err := s.db.GetConfig(browserAgentPendingPrefix + deviceID)
	if err != nil || strings.TrimSpace(raw) == "" {
		return nil, err
	}
	var rec browserAgentPendingRecord
	if err := json.Unmarshal([]byte(raw), &rec); err != nil {
		return nil, err
	}
	if time.Now().UTC().After(rec.ExpiresAt) {
		_ = s.db.DeleteConfig(browserAgentPendingPrefix + deviceID)
		return nil, nil
	}
	return &rec, nil
}

func decodeLimitedJSON(w http.ResponseWriter, r *http.Request, maxBytes int64, dst any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, maxBytes)
	if err := json.NewDecoder(r.Body).Decode(dst); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid json"})
		return false
	}
	return true
}

// POST /api/browser-agents/enroll (public, one-time link token)
func (s *Server) handleBrowserAgentEnroll(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Token string `json:"token"`
		Label string `json:"label"`
	}
	if !decodeLimitedJSON(w, r, 8*1024, &body) {
		return
	}
	if strings.TrimSpace(body.Token) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "token required"})
		return
	}
	link, err := s.browserAgentStore().Consume(body.Token)
	if err != nil {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": err.Error()})
		return
	}
	name := strings.TrimSpace(link.Label)
	if override := strings.TrimSpace(body.Label); override != "" {
		name = override
	}
	if name == "" {
		name = "Browser support agent"
	}
	if len(name) > 128 {
		name = name[:128]
	}
	deviceID := ""
	for attempt := 0; attempt < 4; attempt++ {
		candidate, err := newBrowserAgentDeviceID()
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to allocate device id"})
			return
		}
		if existing, err := s.db.GetPeer(candidate); err == nil && existing == nil {
			deviceID = candidate
			break
		}
	}
	if deviceID == "" {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to allocate device id"})
		return
	}
	now := time.Now().UTC()
	peer := &db.Peer{
		ID:         deviceID,
		Hostname:   name,
		Status:     "OFFLINE",
		DeviceType: "browser_agent",
		User:       "browser-agent",
		OS:         "browser",
		Version:    "web",
		LastOnline: now,
		CreatedAt:  now,
		Note:       "Browser support agent enrollment",
	}
	if err := s.db.UpsertPeer(peer); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to create browser agent device"})
		return
	}
	plainToken, err := generateSecureToken(32)
	if err != nil {
		_ = s.db.HardDeletePeer(deviceID)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to issue device credential"})
		return
	}
	token := &db.DeviceToken{
		Token:     plainToken,
		TokenHash: hashToken(plainToken),
		Name:      "BrowserAgent-" + deviceID,
		PeerID:    deviceID,
		Status:    db.TokenStatusActive,
		MaxUses:   0,
		UseCount:  0,
		CreatedBy: link.CreatedBy,
		Note:      "Browser support agent credential",
	}
	if err := s.db.CreateDeviceToken(token); err != nil {
		_ = s.db.HardDeletePeer(deviceID)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to issue device credential"})
		return
	}
	if s.auditLog != nil {
		s.auditLog.Log(audit.Action("browser_agent_enrolled"), s.remoteIP(r), deviceID, map[string]string{
			"enrollment_id": link.ID,
			"name":          name,
		})
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"device_id":     deviceID,
		"device_token":  plainToken,
		"name":          name,
		"view_only":     true,
		"enrollment_id": link.ID,
	})
}

// GET /api/browser-agents/push/key (public)
func (s *Server) handleBrowserAgentPushKey(w http.ResponseWriter, r *http.Request) {
	keys, err := s.browserAgentVAPIDKeys()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "web push unavailable"})
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]string{"public_key": keys.PublicKeyBase64()})
}

// POST /api/browser-agents/push/subscribe (public, device token)
func (s *Server) handleBrowserAgentPushSubscribe(w http.ResponseWriter, r *http.Request) {
	var body struct {
		DeviceID     string               `json:"device_id"`
		DeviceToken  string               `json:"device_token"`
		Subscription webpush.Subscription `json:"subscription"`
	}
	if !decodeLimitedJSON(w, r, 16*1024, &body) {
		return
	}
	if s.requireBrowserAgentToken(w, body.DeviceID, body.DeviceToken) == nil {
		return
	}
	if err := validatePushSubscription(body.Subscription); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	body.Subscription.Endpoint = strings.TrimSpace(body.Subscription.Endpoint)
	rec := browserAgentPushRecord{Subscription: body.Subscription, UpdatedAt: time.Now().UTC()}
	raw, err := json.Marshal(&rec)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to store subscription"})
		return
	}
	if err := s.db.SetConfig(browserAgentPushPrefix+body.DeviceID, string(raw)); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to store subscription"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"subscribed": true})
}

// POST /api/browser-agents/push/unsubscribe (public, device token)
func (s *Server) handleBrowserAgentPushUnsubscribe(w http.ResponseWriter, r *http.Request) {
	var body struct {
		DeviceID    string `json:"device_id"`
		DeviceToken string `json:"device_token"`
	}
	if !decodeLimitedJSON(w, r, 4*1024, &body) {
		return
	}
	if s.requireBrowserAgentToken(w, body.DeviceID, body.DeviceToken) == nil {
		return
	}
	_ = s.db.DeleteConfig(browserAgentPushPrefix + body.DeviceID)
	writeJSON(w, http.StatusOK, map[string]bool{"subscribed": false})
}

// POST /api/browser-agents/pending (public, device token)
func (s *Server) handleBrowserAgentPending(w http.ResponseWriter, r *http.Request) {
	var body struct {
		DeviceID    string `json:"device_id"`
		DeviceToken string `json:"device_token"`
	}
	if !decodeLimitedJSON(w, r, 4*1024, &body) {
		return
	}
	if s.requireBrowserAgentToken(w, body.DeviceID, body.DeviceToken) == nil {
		return
	}
	rec, err := s.browserAgentPendingRecord(body.DeviceID)
	if err != nil || rec == nil {
		writeJSON(w, http.StatusOK, map[string]any{"pending": []any{}})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"pending": []map[string]any{{
			"id":           rec.ID,
			"message":      rec.Message,
			"requested_by": rec.RequestedBy,
			"requested_at": rec.RequestedAt.Format(time.RFC3339),
			"expires_at":   rec.ExpiresAt.Format(time.RFC3339),
		}},
	})
}

// POST /api/browser-agents/pending/ack (public, device token)
func (s *Server) handleBrowserAgentPendingAck(w http.ResponseWriter, r *http.Request) {
	var body struct {
		DeviceID    string `json:"device_id"`
		DeviceToken string `json:"device_token"`
		RequestID   string `json:"request_id"`
	}
	if !decodeLimitedJSON(w, r, 4*1024, &body) {
		return
	}
	if s.requireBrowserAgentToken(w, body.DeviceID, body.DeviceToken) == nil {
		return
	}
	rec, err := s.browserAgentPendingRecord(body.DeviceID)
	if err == nil && rec != nil && (body.RequestID == "" || body.RequestID == rec.ID) {
		_ = s.db.DeleteConfig(browserAgentPendingPrefix + body.DeviceID)
	}
	writeJSON(w, http.StatusOK, map[string]bool{"acknowledged": true})
}

// POST /api/browser-agents/enrollments (operator+)
func (s *Server) handleBrowserAgentEnrollmentCreate(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Label      string `json:"label"`
		TTLMinutes int    `json:"ttl_minutes"`
	}
	if !decodeLimitedJSON(w, r, 8*1024, &body) {
		return
	}
	username := usernameFromRequest(r)
	token, link, err := s.browserAgentStore().Create(body.Label, username, body.TTLMinutes)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if s.auditLog != nil {
		s.auditLog.Log(audit.Action("browser_agent_enrollment_created"), username, link.ID, map[string]string{
			"ttl_minutes": strconv.Itoa(body.TTLMinutes),
			"label":       link.Label,
		})
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"id":           link.ID,
		"token":        token,
		"path":         "/browser-agent?enroll=" + token,
		"label":        link.Label,
		"expires_at":   link.ExpiresAt.Format(time.RFC3339),
		"token_prefix": link.TokenPrefix,
	})
}

// GET /api/browser-agents/enrollments (operator+)
func (s *Server) handleBrowserAgentEnrollmentList(w http.ResponseWriter, r *http.Request) {
	username := usernameFromRequest(r)
	role := getRoleFromCtx(r)
	links, err := s.browserAgentStore().ListActive(username, s.isGuestAdmin(role))
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	items := make([]map[string]any, 0, len(links))
	for _, link := range links {
		items = append(items, map[string]any{
			"id":           link.ID,
			"label":        link.Label,
			"created_by":   link.CreatedBy,
			"created_at":   link.CreatedAt.Format(time.RFC3339),
			"expires_at":   link.ExpiresAt.Format(time.RFC3339),
			"token_prefix": link.TokenPrefix,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"enrollments": items})
}

// DELETE /api/browser-agents/enrollments/{id} (operator+)
func (s *Server) handleBrowserAgentEnrollmentRevoke(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "id required"})
		return
	}
	username := usernameFromRequest(r)
	role := getRoleFromCtx(r)
	found, err := s.browserAgentStore().RevokeByID(id, username, s.isGuestAdmin(role))
	if err != nil {
		if err.Error() == "forbidden" {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden"})
			return
		}
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	if !found {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "not found"})
		return
	}
	if s.auditLog != nil {
		s.auditLog.Log(audit.Action("browser_agent_enrollment_revoked"), username, id, map[string]string{
			"enrollment_id": id,
		})
	}
	writeJSON(w, http.StatusOK, map[string]bool{"revoked": true})
}

func (s *Server) browserAgentPeer(w http.ResponseWriter, id string) *db.Peer {
	peer, err := s.db.GetPeer(id)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to load device"})
		return nil
	}
	if peer == nil || peer.DeviceType != "browser_agent" || peer.SoftDeleted {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "browser agent not found"})
		return nil
	}
	return peer
}

// GET /api/browser-agents/devices/{id} (operator+)
func (s *Server) handleBrowserAgentDeviceInfo(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	if s.browserAgentPeer(w, id) == nil {
		return
	}
	pushRec, _ := s.browserAgentPushRecord(id)
	pending, _ := s.browserAgentPendingRecord(id)
	connected := s.cdapGw != nil && s.cdapGw.GetDeviceConn(id) != nil
	activeTokens := 0
	if tokens, err := s.db.ListDeviceTokens(false); err == nil {
		for _, token := range tokens {
			if token.PeerID == id && token.Status == db.TokenStatusActive {
				activeTokens++
			}
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"device_id":          id,
		"connected":          connected,
		"push_subscribed":    pushRec != nil,
		"pending":            pending != nil,
		"active_credentials": activeTokens,
	})
}

// POST /api/browser-agents/devices/{id}/notify (operator+)
func (s *Server) handleBrowserAgentNotify(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	if s.browserAgentPeer(w, id) == nil {
		return
	}
	var body struct {
		Message string `json:"message"`
	}
	if r.ContentLength != 0 && !decodeLimitedJSON(w, r, 4*1024, &body) {
		return
	}
	message := strings.TrimSpace(body.Message)
	if message == "" {
		message = "An operator is requesting a screen sharing session"
	}
	if len(message) > 240 {
		message = message[:240]
	}
	username := usernameFromRequest(r)
	requestID, err := randomHex(8)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to create request"})
		return
	}
	now := time.Now().UTC()
	pending := browserAgentPendingRecord{
		ID:          requestID,
		DeviceID:    id,
		RequestedBy: username,
		RequestedAt: now,
		ExpiresAt:   now.Add(10 * time.Minute),
		Message:     message,
	}
	rawPending, err := json.Marshal(&pending)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to queue request"})
		return
	}
	if err := s.db.SetConfig(browserAgentPendingPrefix+id, string(rawPending)); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to queue request"})
		return
	}
	if s.auditLog != nil {
		s.auditLog.Log(audit.Action("browser_agent_notify"), username, id, map[string]string{
			"request_id": requestID,
		})
	}

	result := map[string]any{"queued": true, "pushed": false, "subscribed": false}
	pushRec, err := s.browserAgentPushRecord(id)
	if err == nil && pushRec != nil {
		result["subscribed"] = true
		keys, keyErr := s.browserAgentVAPIDKeys()
		if keyErr != nil {
			result["reason"] = "push_unavailable"
			writeJSON(w, http.StatusOK, result)
			return
		}
		payload, _ := json.Marshal(map[string]any{
			"type":         "support_request",
			"request_id":   requestID,
			"device_id":    id,
			"message":      message,
			"requested_by": username,
			"url":          "/browser-agent?pending=1",
		})
		sender := &webpush.Sender{
			Keys:    keys,
			Subject: webPushSubject(),
			Client:  &http.Client{Timeout: 10 * time.Second},
			TTL:     3600,
			Urgency: "high",
		}
		sendCtx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
		sendErr := sender.Send(sendCtx, pushRec.Subscription, payload)
		cancel()
		switch {
		case sendErr == nil:
			result["pushed"] = true
		case errors.Is(sendErr, webpush.ErrGone):
			_ = s.db.DeleteConfig(browserAgentPushPrefix + id)
			result["subscribed"] = false
			result["reason"] = "subscription_expired"
		default:
			log.Printf("[browser-agent] push delivery failed for %s: %v", id, sendErr)
			result["reason"] = "push_failed"
		}
	} else {
		result["reason"] = "not_subscribed"
	}
	writeJSON(w, http.StatusOK, result)
}

// POST /api/browser-agents/devices/{id}/revoke (operator+)
func (s *Server) handleBrowserAgentRevoke(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	if s.browserAgentPeer(w, id) == nil {
		return
	}
	username := usernameFromRequest(r)
	revoked := 0
	if tokens, err := s.db.ListDeviceTokens(true); err == nil {
		for _, token := range tokens {
			if token.PeerID == id && token.Status != db.TokenStatusRevoked {
				if err := s.db.RevokeDeviceToken(token.ID); err == nil {
					revoked++
				}
			}
		}
	}
	_ = s.db.DeleteConfig(browserAgentPushPrefix + id)
	_ = s.db.DeleteConfig(browserAgentPendingPrefix + id)
	if s.cdapGw != nil {
		s.cdapGw.DisconnectDevice(id, "browser agent credential revoked")
	}
	_ = s.db.UpdatePeerStatus(id, "OFFLINE", "", "browser-agent-revoke")
	if s.auditLog != nil {
		s.auditLog.Log(audit.Action("browser_agent_revoked"), username, id, map[string]string{
			"revoked_tokens": strconv.Itoa(revoked),
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"revoked": true, "revoked_tokens": revoked})
}
