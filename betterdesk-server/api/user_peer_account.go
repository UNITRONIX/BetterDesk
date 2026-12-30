package api

import (
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"strings"

	"github.com/unitronix/betterdesk-server/audit"
	"github.com/unitronix/betterdesk-server/auth"
	"github.com/unitronix/betterdesk-server/db"
)

const maxUserPeerPasswordLen = 128

func userPeerAAD(userID int64, peerID string) []byte {
	return []byte(fmt.Sprintf("user:%d|peer:%s", userID, peerID))
}

// currentAccountUser is the signed-in BetterDesk account. API-key principals
// are not an account, so they cannot read or write the private vault.
func (s *Server) currentAccountUser(r *http.Request) (*db.User, bool) {
	if user, ok := r.Context().Value(ctxKeyUser).(*db.User); ok && user != nil && user.ID > 0 {
		return user, true
	}
	username := strings.TrimSpace(getUsernameFromCtx(r))
	if username == "" || strings.HasPrefix(username, "apikey:") || s.db == nil {
		return nil, false
	}
	user, err := s.db.GetUser(username)
	if err != nil || user == nil || user.ID <= 0 {
		return nil, false
	}
	return user, true
}

// passwordPeerAllowed is the device ACL for a secret. The pro role sees nothing.
// An id that is not a known server peer is refused, including ids that the
// address-book filter would otherwise keep.
func (s *Server) passwordPeerAllowed(r *http.Request, peerID string) bool {
	peerID = strings.TrimSpace(peerID)
	if !peerIDRegexp.MatchString(peerID) {
		return false
	}
	role := getRoleFromCtx(r)
	if auth.IsProRole(role) {
		return false
	}
	username := getUsernameFromCtx(r)
	peerByID, _ := s.loadRustDeskPeerByID(r, username, role)
	if _, known := peerByID[peerID]; !known {
		return false
	}
	if auth.IsSuperAdminRole(role) || role == auth.RoleGlobalAdmin || role == auth.RoleServerAdmin {
		return true
	}
	user := s.rustDeskUserForGroups(r, username, role)
	visible := s.rustDeskVisiblePeerSet(user, role, peerByID)
	if visible == nil {
		return true
	}
	return visible[peerID]
}

func (s *Server) handleListUserPeerPasswords(w http.ResponseWriter, r *http.Request) {
	user, ok := s.currentAccountUser(r)
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "Not authenticated"})
		return
	}
	flags, err := s.db.ListUserPeerCredentialFlags(user.ID)
	if err != nil {
		log.Printf("[vault] list user peer credentials user=%d: %v", user.ID, err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal"})
		return
	}
	out := make([]map[string]any, 0, len(flags))
	for _, f := range flags {
		if f == nil || !s.passwordPeerAllowed(r, f.PeerID) {
			continue
		}
		out = append(out, map[string]any{
			"peer_id":      f.PeerID,
			"updated_at":   f.UpdatedAt,
			"password_set": true,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"credentials": out})
}

func (s *Server) handleGetUserPeerPassword(w http.ResponseWriter, r *http.Request) {
	user, ok := s.currentAccountUser(r)
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "Not authenticated"})
		return
	}
	peerID := strings.TrimSpace(r.PathValue("peerId"))
	if !s.passwordPeerAllowed(r, peerID) {
		writeJSON(w, http.StatusNotFound, map[string]any{"password_set": false})
		return
	}
	plain, found := s.openUserPeerPassword(user.ID, peerID)
	if !found {
		writeJSON(w, http.StatusNotFound, map[string]any{"password_set": false})
		return
	}
	if s.auditLog != nil {
		s.auditLog.Log(audit.ActionUserPeerCredentialFetch, s.remoteIP(r), peerID, map[string]string{
			"actor":  user.Username,
			"action": "fetch",
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"password_set": true, "password": plain})
}

func (s *Server) handlePutUserPeerPassword(w http.ResponseWriter, r *http.Request) {
	user, ok := s.currentAccountUser(r)
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "Not authenticated"})
		return
	}
	peerID := strings.TrimSpace(r.PathValue("peerId"))
	if !s.passwordPeerAllowed(r, peerID) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden"})
		return
	}
	if s.peerVault == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "peer credential vault not configured"})
		return
	}
	var body struct {
		Password string `json:"password"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON"})
		return
	}
	password := strings.TrimSpace(body.Password)
	if password == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "password required"})
		return
	}
	if len(password) > maxUserPeerPasswordLen {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "password too long"})
		return
	}
	nonce, ciphertext, keyID, err := s.peerVault.SealAAD(password, userPeerAAD(user.ID, peerID))
	if err != nil {
		log.Printf("[vault] seal user peer credential user=%d peer=%s: %v", user.ID, peerID, err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to encrypt password"})
		return
	}
	row := &db.UserPeerCredential{
		UserID:     user.ID,
		PeerID:     peerID,
		Ciphertext: ciphertext,
		Nonce:      nonce,
		KeyID:      keyID,
	}
	if err := s.db.SaveUserPeerCredential(row); err != nil {
		log.Printf("[vault] save user peer credential user=%d peer=%s: %v", user.ID, peerID, err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to save credential"})
		return
	}
	if s.auditLog != nil {
		s.auditLog.Log(audit.ActionUserPeerCredentialSet, s.remoteIP(r), peerID, map[string]string{
			"actor":  user.Username,
			"action": "set",
		})
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *Server) handleDeleteUserPeerPassword(w http.ResponseWriter, r *http.Request) {
	user, ok := s.currentAccountUser(r)
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "Not authenticated"})
		return
	}
	peerID := strings.TrimSpace(r.PathValue("peerId"))
	if !peerIDRegexp.MatchString(peerID) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid peer id"})
		return
	}
	if err := s.db.DeleteUserPeerCredential(user.ID, peerID); err != nil {
		log.Printf("[vault] delete user peer credential user=%d peer=%s: %v", user.ID, peerID, err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to clear credential"})
		return
	}
	if s.auditLog != nil {
		s.auditLog.Log(audit.ActionUserPeerCredentialClear, s.remoteIP(r), peerID, map[string]string{
			"actor":  user.Username,
			"action": "clear",
		})
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// openUserPeerPassword decrypts one row. The boolean is false when the row
// is missing or cannot be opened. The error is logged without the secret.
func (s *Server) openUserPeerPassword(userID int64, peerID string) (string, bool) {
	if s.peerVault == nil || s.db == nil {
		return "", false
	}
	row, err := s.db.GetUserPeerCredential(userID, peerID)
	if err != nil {
		log.Printf("[vault] get user peer credential user=%d peer=%s: %v", userID, peerID, err)
		return "", false
	}
	if row == nil || row.Ciphertext == "" {
		return "", false
	}
	plain, err := s.peerVault.OpenAAD(row.Nonce, row.Ciphertext, row.KeyID, userPeerAAD(userID, peerID))
	if err != nil {
		log.Printf("[vault] open user peer credential user=%d peer=%s: %v", userID, peerID, err)
		return "", false
	}
	plain = strings.TrimSpace(plain)
	if plain == "" {
		return "", false
	}
	return plain, true
}
