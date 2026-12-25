package api

import (
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"strings"

	"github.com/unitronix/betterdesk-server/audit"
	"github.com/unitronix/betterdesk-server/db"
)

const (
	maxBetterRdpCredentialUserLen = 256
	maxBetterRdpCredentialPassLen = 256
	betterRdpCredentialVersion    = 1
)

type betterRdpCredentialPayload struct {
	Version  int    `json:"version"`
	Username string `json:"username"`
	Password string `json:"password"`
}

func betterRdpCredentialAAD(userID int64, deviceID string) []byte {
	return []byte(fmt.Sprintf("betterrdp-credential|v1|user:%d|device:%s", userID, deviceID))
}

func setNoStore(w http.ResponseWriter) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Pragma", "no-cache")
}

// authorizeBetterRdpCredential resolves the signed-in account and checks that it
// may manage credentials for this paired BetterRDP device. API keys are refused.
func (s *Server) authorizeBetterRdpCredential(w http.ResponseWriter, r *http.Request) (*db.User, string, bool) {
	setNoStore(w)
	user, ok := s.currentAccountUser(r)
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "Not authenticated"})
		return nil, "", false
	}
	deviceID := strings.TrimSpace(r.PathValue("deviceId"))
	if !betterRdpDeviceIDPattern.MatchString(deviceID) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid device id"})
		return nil, "", false
	}
	peer, err := s.db.GetPeer(deviceID)
	if err != nil {
		writeInternalError(w, err, "GetPeer")
		return nil, "", false
	}
	if peer == nil || !strings.EqualFold(peer.DeviceType, "betterrdp") {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "betterrdp device not found"})
		return nil, "", false
	}
	if peer.SoftDeleted {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "betterrdp device not found"})
		return nil, "", false
	}
	if peer.Banned || peer.Disabled {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "device unavailable"})
		return nil, "", false
	}
	if !s.peerOrgScopeCheck(w, r, peer.ID) {
		return nil, "", false
	}
	if !s.remotePeerInScope(r, user, user.Username, peer.ID) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden"})
		return nil, "", false
	}
	return user, peer.ID, true
}

// GET /api/account/betterrdp-credentials/{deviceId}
func (s *Server) handleGetBetterRdpCredential(w http.ResponseWriter, r *http.Request) {
	if !s.betterRdpEnabled() {
		setNoStore(w)
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "betterrdp_disabled"})
		return
	}
	user, deviceID, ok := s.authorizeBetterRdpCredential(w, r)
	if !ok {
		return
	}
	if s.peerVault == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "credential vault not configured"})
		return
	}
	row, err := s.db.GetUserBetterRdpCredential(user.ID, deviceID)
	if err != nil {
		log.Printf("[vault] get betterrdp credential user=%d device=%s: %v", user.ID, deviceID, err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to load credential"})
		return
	}
	if row == nil || row.Ciphertext == "" {
		writeJSON(w, http.StatusNotFound, map[string]any{"saved": false})
		return
	}
	plain, err := s.peerVault.OpenAAD(row.Nonce, row.Ciphertext, row.KeyID, betterRdpCredentialAAD(user.ID, deviceID))
	if err != nil {
		log.Printf("[vault] open betterrdp credential user=%d device=%s: %v", user.ID, deviceID, err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to open credential"})
		return
	}
	var payload betterRdpCredentialPayload
	if err := json.Unmarshal([]byte(plain), &payload); err != nil || payload.Version != betterRdpCredentialVersion {
		log.Printf("[vault] invalid betterrdp credential payload user=%d device=%s", user.ID, deviceID)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to open credential"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"saved":      true,
		"username":   payload.Username,
		"password":   payload.Password,
		"updated_at": row.UpdatedAt,
	})
	if s.auditLog != nil {
		s.auditLog.Log(audit.ActionUserBetterRdpCredentialFetch, s.remoteIP(r), deviceID, map[string]string{
			"actor":  user.Username,
			"action": "fetch",
		})
	}
}

// PUT /api/account/betterrdp-credentials/{deviceId}
func (s *Server) handlePutBetterRdpCredential(w http.ResponseWriter, r *http.Request) {
	if !s.betterRdpEnabled() {
		setNoStore(w)
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "betterrdp_disabled"})
		return
	}
	user, deviceID, ok := s.authorizeBetterRdpCredential(w, r)
	if !ok {
		return
	}
	if s.peerVault == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "credential vault not configured"})
		return
	}
	var body struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON"})
		return
	}
	username := strings.TrimSpace(body.Username)
	password := body.Password
	if username == "" || password == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "username and password required"})
		return
	}
	if len(username) > maxBetterRdpCredentialUserLen || len(password) > maxBetterRdpCredentialPassLen {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "credential too long"})
		return
	}
	encoded, err := json.Marshal(betterRdpCredentialPayload{
		Version:  betterRdpCredentialVersion,
		Username: username,
		Password: password,
	})
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to encode credential"})
		return
	}
	nonce, ciphertext, keyID, err := s.peerVault.SealAAD(string(encoded), betterRdpCredentialAAD(user.ID, deviceID))
	if err != nil {
		log.Printf("[vault] seal betterrdp credential user=%d device=%s: %v", user.ID, deviceID, err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to encrypt credential"})
		return
	}
	if err := s.db.SaveUserBetterRdpCredential(&db.UserBetterRdpCredential{
		UserID:     user.ID,
		DeviceID:   deviceID,
		Ciphertext: ciphertext,
		Nonce:      nonce,
		KeyID:      keyID,
	}); err != nil {
		log.Printf("[vault] save betterrdp credential user=%d device=%s: %v", user.ID, deviceID, err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to save credential"})
		return
	}
	if s.auditLog != nil {
		s.auditLog.Log(audit.ActionUserBetterRdpCredentialSet, s.remoteIP(r), deviceID, map[string]string{
			"actor":  user.Username,
			"action": "set",
		})
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// DELETE /api/account/betterrdp-credentials/{deviceId}
func (s *Server) handleDeleteBetterRdpCredential(w http.ResponseWriter, r *http.Request) {
	if !s.betterRdpEnabled() {
		setNoStore(w)
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "betterrdp_disabled"})
		return
	}
	user, deviceID, ok := s.authorizeBetterRdpCredential(w, r)
	if !ok {
		return
	}
	if err := s.db.DeleteUserBetterRdpCredential(user.ID, deviceID); err != nil {
		log.Printf("[vault] delete betterrdp credential user=%d device=%s: %v", user.ID, deviceID, err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to clear credential"})
		return
	}
	if s.auditLog != nil {
		s.auditLog.Log(audit.ActionUserBetterRdpCredentialClear, s.remoteIP(r), deviceID, map[string]string{
			"actor":  user.Username,
			"action": "clear",
		})
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}
