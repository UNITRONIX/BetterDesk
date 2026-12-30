package api

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"strings"

	"github.com/unitronix/betterdesk-server/audit"
	"github.com/unitronix/betterdesk-server/auth"
	"github.com/unitronix/betterdesk-server/db"
)

const (
	abPersonalName = "My address book"
	abLegacyName   = "Legacy address book"
	abVaultName    = "Saved passwords"
	abShareRead    = 1
)

// abProfileSecret is the server secret that makes address-book guids
// unguessable. A missing secret keeps the legacy 404 probe so clients stay
// on GET /api/ab instead of leaving legacy mode with an empty book.
func (s *Server) abProfileSecret() string {
	if s == nil || s.cfg == nil {
		return ""
	}
	if secret := strings.TrimSpace(s.cfg.OrgPeerVaultKey); len(secret) >= 16 {
		return secret
	}
	if secret := strings.TrimSpace(s.cfg.JWTSecret); len(secret) >= 16 {
		return secret
	}
	return ""
}

func stableABGuid(secret, kind, id string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(kind))
	_, _ = mac.Write([]byte{0})
	_, _ = mac.Write([]byte(id))
	sum := mac.Sum(nil)[:16]
	sum[6] = (sum[6] & 0x0f) | 0x50
	sum[8] = (sum[8] & 0x3f) | 0x80
	return fmt.Sprintf("%s-%s-%s-%s-%s",
		hex.EncodeToString(sum[0:4]),
		hex.EncodeToString(sum[4:6]),
		hex.EncodeToString(sum[6:8]),
		hex.EncodeToString(sum[8:10]),
		hex.EncodeToString(sum[10:16]))
}

func (s *Server) personalABGuid(user *db.User) (string, bool) {
	secret := s.abProfileSecret()
	if user == nil || user.ID <= 0 || secret == "" {
		return "", false
	}
	return stableABGuid(secret, "personal", strconv.FormatInt(user.ID, 10)), true
}

func (s *Server) userVaultABGuid(user *db.User) (string, bool) {
	secret := s.abProfileSecret()
	if user == nil || user.ID <= 0 || secret == "" {
		return "", false
	}
	return stableABGuid(secret, "uservault", strconv.FormatInt(user.ID, 10)), true
}

func (s *Server) orgABGuid(orgID string) (string, bool) {
	secret := s.abProfileSecret()
	orgID = strings.TrimSpace(orgID)
	if secret == "" || orgID == "" {
		return "", false
	}
	return stableABGuid(secret, "org", orgID), true
}

type abProfileMatch struct {
	kind  string
	orgID string
}

func (s *Server) matchABGuid(r *http.Request, guid string) (abProfileMatch, bool) {
	guid = strings.TrimSpace(guid)
	user, ok := s.currentAccountUser(r)
	if !ok || guid == "" {
		return abProfileMatch{}, false
	}
	if personal, ok := s.personalABGuid(user); ok && hmac.Equal([]byte(guid), []byte(personal)) {
		return abProfileMatch{kind: "personal"}, true
	}
	if vault, ok := s.userVaultABGuid(user); ok && hmac.Equal([]byte(guid), []byte(vault)) {
		return abProfileMatch{kind: "uservault"}, true
	}
	for _, orgID := range s.resolveUserOrgIDsForAB(r) {
		if !s.orgSharedAddressBookEnabled(orgID) {
			continue
		}
		orgGuid, ok := s.orgABGuid(orgID)
		if ok && hmac.Equal([]byte(guid), []byte(orgGuid)) {
			return abProfileMatch{kind: "org", orgID: orgID}, true
		}
	}
	return abProfileMatch{}, false
}

func abPageBounds(r *http.Request, total int) (start, end int) {
	pageSize := 100
	current := 1
	if n, err := strconv.Atoi(r.URL.Query().Get("pageSize")); err == nil && n > 0 {
		pageSize = n
	}
	if pageSize > 500 {
		pageSize = 500
	}
	if n, err := strconv.Atoi(r.URL.Query().Get("current")); err == nil && n > 0 {
		current = n
	}
	start = (current - 1) * pageSize
	if start > total {
		start = total
	}
	end = start + pageSize
	if end > total {
		end = total
	}
	return start, end
}

func (s *Server) handleAbSettings(w http.ResponseWriter, r *http.Request) {
	if getUsernameFromCtx(r) == "" {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "Not authenticated"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"max_peer_one_ab": 0})
}

func (s *Server) handleAbSharedProfiles(w http.ResponseWriter, r *http.Request) {
	user, ok := s.currentAccountUser(r)
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "not found"})
		return
	}
	if s.abProfileSecret() == "" {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "not found"})
		return
	}
	profiles := s.sharedABProfiles(r, user)
	start, end := abPageBounds(r, len(profiles))
	page := profiles[start:end]
	if page == nil {
		page = []map[string]any{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"total": len(profiles), "data": page})
}

func (s *Server) sharedABProfiles(r *http.Request, user *db.User) []map[string]any {
	seen := map[string]bool{
		abPersonalName: true,
		abLegacyName:   true,
	}
	var profiles []map[string]any
	for _, orgID := range s.resolveUserOrgIDsForAB(r) {
		if !s.orgSharedAddressBookEnabled(orgID) {
			continue
		}
		guid, ok := s.orgABGuid(orgID)
		if !ok {
			continue
		}
		name := orgID
		if org, err := s.db.GetOrganization(orgID); err == nil && org != nil && strings.TrimSpace(org.Name) != "" {
			name = strings.TrimSpace(org.Name)
		}
		if seen[name] {
			name = name + " (" + orgID + ")"
		}
		seen[name] = true
		profiles = append(profiles, abProfileJSON(guid, name, name))
	}
	if guid, ok := s.userVaultABGuid(user); ok {
		name := abVaultName
		if seen[name] {
			name = name + " (" + user.Username + ")"
		}
		profiles = append(profiles, abProfileJSON(guid, name, user.Username))
	}
	if profiles == nil {
		profiles = []map[string]any{}
	}
	return profiles
}

func abProfileJSON(guid, name, owner string) map[string]any {
	return map[string]any{
		"guid":  guid,
		"name":  name,
		"owner": owner,
		"note":  "",
		"rule":  abShareRead,
		"info":  nil,
	}
}

func (s *Server) handleAbPeers(w http.ResponseWriter, r *http.Request) {
	guid := strings.TrimSpace(r.URL.Query().Get("ab"))
	match, ok := s.matchABGuid(r, guid)
	if !ok {
		http.NotFound(w, r)
		return
	}
	peers := s.peersForABMatch(r, match)
	start, end := abPageBounds(r, len(peers))
	page := peers[start:end]
	if page == nil {
		page = []map[string]any{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"total": len(peers), "data": page})
}

func (s *Server) peersForABMatch(r *http.Request, match abProfileMatch) []map[string]any {
	switch match.kind {
	case "personal":
		return s.personalABPeers(r)
	case "org":
		return s.orgSharedABPeers(r, match.orgID)
	case "uservault":
		return s.userVaultABPeers(r)
	default:
		return []map[string]any{}
	}
}

func (s *Server) personalABPeers(r *http.Request) []map[string]any {
	username := getUsernameFromCtx(r)
	data, err := s.db.GetAddressBook(username, "legacy")
	if err != nil {
		log.Printf("[api] personal AB peers for %s: %v", username, err)
		return []map[string]any{}
	}
	data = stripSecretsFromOrgAddressBook(data)
	peers := toPeerSlice(parseAddressBookMap(data)["peers"])
	if peers == nil {
		return []map[string]any{}
	}
	return peers
}

func (s *Server) orgSharedABPeers(r *http.Request, orgID string) []map[string]any {
	role := getRoleFromCtx(r)
	if auth.IsProRole(role) {
		return []map[string]any{}
	}
	data, err := s.db.GetOrgAddressBook(orgID, "legacy")
	if err != nil {
		log.Printf("[api] org AB peers org=%s: %v", orgID, err)
		return []map[string]any{}
	}
	username := getUsernameFromCtx(r)
	peerByID, _ := s.loadRustDeskPeerByID(r, username, role)
	visible := s.visiblePeerIDs(r, username, role, peerByID)
	raw := toPeerSlice(parseAddressBookMap(data)["peers"])
	out := make([]map[string]any, 0, len(raw))
	passwords := 0
	for _, p := range raw {
		id, _ := p["id"].(string)
		id = strings.TrimSpace(id)
		if !peerKnownAndVisible(id, peerByID, visible) {
			continue
		}
		cleaned := peerMapWithoutSecrets(p)
		if plain := s.orgPresetPassword(orgID, id); plain != "" {
			cleaned["password"] = plain
			passwords++
		}
		out = append(out, cleaned)
	}
	if passwords > 0 && s.auditLog != nil {
		s.auditLog.Log(audit.ActionOrgPeerCredentialFetch, s.remoteIP(r), orgID, map[string]string{
			"actor":  username,
			"action": "bulk",
			"org_id": orgID,
			"count":  strconv.Itoa(passwords),
		})
	}
	return out
}

func (s *Server) userVaultABPeers(r *http.Request) []map[string]any {
	user, ok := s.currentAccountUser(r)
	if !ok || auth.IsProRole(getRoleFromCtx(r)) {
		return []map[string]any{}
	}
	flags, err := s.db.ListUserPeerCredentialFlags(user.ID)
	if err != nil {
		log.Printf("[vault] list for shared profile user=%d: %v", user.ID, err)
		return []map[string]any{}
	}
	username := getUsernameFromCtx(r)
	role := getRoleFromCtx(r)
	peerByID, _ := s.loadRustDeskPeerByID(r, username, role)
	visible := s.visiblePeerIDs(r, username, role, peerByID)
	out := make([]map[string]any, 0, len(flags))
	for _, f := range flags {
		if f == nil || !peerKnownAndVisible(f.PeerID, peerByID, visible) {
			continue
		}
		plain, found := s.openUserPeerPassword(user.ID, f.PeerID)
		if !found {
			continue
		}
		peer := map[string]any{"id": f.PeerID, "password": plain}
		if row := peerByID[f.PeerID]; row != nil {
			if alias := strings.TrimSpace(row.DisplayName); alias != "" {
				peer["alias"] = alias
			} else if alias := strings.TrimSpace(row.Hostname); alias != "" {
				peer["alias"] = alias
			}
		}
		out = append(out, peer)
	}
	if len(out) > 0 && s.auditLog != nil {
		s.auditLog.Log(audit.ActionUserPeerCredentialExport, s.remoteIP(r), user.Username, map[string]string{
			"actor":  user.Username,
			"action": "bulk",
			"count":  strconv.Itoa(len(out)),
		})
	}
	return out
}

func (s *Server) visiblePeerIDs(r *http.Request, username, role string, peerByID map[string]*db.Peer) map[string]bool {
	if auth.IsSuperAdminRole(role) || role == auth.RoleGlobalAdmin || role == auth.RoleServerAdmin {
		return nil
	}
	user := s.rustDeskUserForGroups(r, username, role)
	return s.rustDeskVisiblePeerSet(user, role, peerByID)
}

// peerKnownAndVisible drops unknown ids. visible == nil means every known peer.
func peerKnownAndVisible(id string, known map[string]*db.Peer, visible map[string]bool) bool {
	id = strings.TrimSpace(id)
	if !peerIDRegexp.MatchString(id) {
		return false
	}
	if _, ok := known[id]; !ok {
		return false
	}
	if visible == nil {
		return true
	}
	return visible[id]
}

func peerMapWithoutSecrets(p map[string]any) map[string]any {
	out := make(map[string]any, len(p))
	for k, v := range p {
		if k == "password" || k == "hash" {
			continue
		}
		out[k] = v
	}
	return out
}

func (s *Server) orgPresetPassword(orgID, peerID string) string {
	if s.peerVault == nil || s.db == nil {
		return ""
	}
	row, err := s.db.GetOrgPeerCredential(orgID, peerID)
	if err != nil || row == nil || row.Ciphertext == "" {
		if err != nil {
			log.Printf("[vault] org preset peer=%s: %v", peerID, err)
		}
		return ""
	}
	plain, err := s.peerVault.Open(row.Nonce, row.Ciphertext, row.KeyID)
	if err != nil {
		log.Printf("[vault] org preset open peer=%s: %v", peerID, err)
		return ""
	}
	return strings.TrimSpace(plain)
}

func (s *Server) handleAbTagsByGuid(w http.ResponseWriter, r *http.Request) {
	guid := strings.TrimSpace(r.PathValue("guid"))
	match, ok := s.matchABGuid(r, guid)
	if !ok {
		http.NotFound(w, r)
		return
	}
	tags := s.tagsForABMatch(r, match)
	if tags == nil {
		tags = []map[string]any{}
	}
	writeJSON(w, http.StatusOK, tags)
}

func (s *Server) tagsForABMatch(r *http.Request, match abProfileMatch) []map[string]any {
	switch match.kind {
	case "uservault":
		return []map[string]any{}
	case "org":
		if auth.IsProRole(getRoleFromCtx(r)) {
			return []map[string]any{}
		}
		data, err := s.db.GetOrgAddressBook(match.orgID, "legacy")
		if err != nil {
			return []map[string]any{}
		}
		return abTagsFromData(data)
	default:
		data, err := s.db.GetAddressBook(getUsernameFromCtx(r), "legacy")
		if err != nil {
			return []map[string]any{}
		}
		return abTagsFromData(data)
	}
}

func abTagsFromData(data string) []map[string]any {
	ab := parseAddressBookMap(data)
	colors := map[string]int{}
	if raw, ok := ab["tag_colors"].(map[string]any); ok {
		for name, value := range raw {
			switch n := value.(type) {
			case float64:
				colors[name] = int(n)
			case int:
				colors[name] = n
			}
		}
	}
	var tags []map[string]any
	switch raw := ab["tags"].(type) {
	case []any:
		for _, item := range raw {
			switch t := item.(type) {
			case string:
				name := strings.TrimSpace(t)
				if name == "" {
					continue
				}
				tags = append(tags, map[string]any{"name": name, "color": colors[name]})
			case map[string]any:
				name, _ := t["name"].(string)
				name = strings.TrimSpace(name)
				if name == "" {
					continue
				}
				color := colors[name]
				if n, ok := t["color"].(float64); ok {
					color = int(n)
				}
				tags = append(tags, map[string]any{"name": name, "color": color})
			}
		}
	}
	if tags == nil {
		tags = []map[string]any{}
	}
	return tags
}

// handleRejectAbPeerUpdate refuses client writes that would store a shared
// password back into address-book JSON.
func (s *Server) handleRejectAbPeerUpdate(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusForbidden, map[string]string{"error": "address book is read only"})
}
