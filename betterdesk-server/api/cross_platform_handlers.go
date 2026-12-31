package api

import (
	"net/http"
	"strings"
	"time"

	"github.com/unitronix/betterdesk-server/config"
	"github.com/unitronix/betterdesk-server/db"
)

// Cross-platform compatibility APIs (P11).
//
// These aggregate the registered peer list for the /cross-platform screen.
// The Node console exposed the same three panel routes; they now live on the
// Go API so the Go console page works without the Node proxy.

func (s *Server) peerLiveOnline(p *db.Peer) bool {
	if p == nil {
		return false
	}
	if s.peers != nil && s.peers.IsOnline(p.ID, config.RegTimeout) {
		return true
	}
	if p.DeviceType != "browser_agent" && p.DeviceType != "betterrdp" &&
		!p.LastOnline.IsZero() && time.Since(p.LastOnline) <= config.RegTimeout {
		return true
	}
	if betterRdpHubState.connected(p.ID) {
		return true
	}
	if s.cdapGw != nil && s.cdapGw.IsConnected(p.ID) {
		return true
	}
	if s.meshGw != nil && s.meshGw.IsConnected(p.ID) {
		return true
	}
	return false
}

// loadCrossPlatformPeers returns the peers visible to the caller's organization
// scope, mirroring GET /api/peers when the Node console aggregated it.
func (s *Server) loadCrossPlatformPeers(w http.ResponseWriter, r *http.Request) ([]*db.Peer, bool) {
	if s.db == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "database unavailable"})
		return nil, false
	}
	globalScope, callerOrgIDs, err := s.resolveCallerOrgScope(r)
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "Organization scope unavailable"})
		return nil, false
	}
	if !globalScope && len(callerOrgIDs) == 0 {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "No organization scope for this account"})
		return nil, false
	}

	var peers []*db.Peer
	if globalScope {
		orgID := getOrgIDFromCtx(r)
		if orgID != "" {
			peers, err = s.db.ListPeersForOrg(orgID, false)
		} else {
			peers, err = s.db.ListPeers(false)
		}
	} else {
		seen := make(map[string]bool)
		for _, orgID := range callerOrgIDs {
			orgPeers, listErr := s.db.ListPeersForOrg(orgID, false)
			if listErr != nil {
				err = listErr
				break
			}
			for _, p := range orgPeers {
				if p != nil && !seen[p.ID] {
					seen[p.ID] = true
					peers = append(peers, p)
				}
			}
		}
	}
	if err != nil {
		writeInternalError(w, err, "ListPeers")
		return nil, false
	}

	if !globalScope {
		peerByID := make(map[string]*db.Peer, len(peers))
		for _, p := range peers {
			if p != nil {
				peerByID[p.ID] = p
			}
		}
		username := getUsernameFromCtx(r)
		role := getRoleFromCtx(r)
		user := s.rustDeskUserForGroups(r, username, role)
		if visible := s.rustDeskVisiblePeerSet(user, role, peerByID); visible != nil {
			filtered := make([]*db.Peer, 0, len(peers))
			for _, p := range peers {
				if p != nil && visible[p.ID] {
					filtered = append(filtered, p)
				}
			}
			peers = filtered
		}
	}
	return peers, true
}

func crossPlatformKey(osName string) string {
	raw := strings.ToLower(strings.TrimSpace(osName))
	if raw == "" {
		raw = "unknown"
	}
	switch {
	case strings.Contains(raw, "windows"):
		return "windows"
	case strings.Contains(raw, "linux"):
		return "linux"
	case strings.Contains(raw, "mac") || strings.Contains(raw, "darwin"):
		return "macos"
	case strings.Contains(raw, "android"):
		return "android"
	case strings.Contains(raw, "ios") || strings.Contains(raw, "iphone") || strings.Contains(raw, "ipad"):
		return "ios"
	case strings.Contains(raw, "chrome"):
		return "chromeos"
	case raw != "unknown":
		return raw
	default:
		return "other"
	}
}

// GET /api/panel/cross-platform/distribution
func (s *Server) handleCrossPlatformDistribution(w http.ResponseWriter, r *http.Request) {
	peers, ok := s.loadCrossPlatformPeers(w, r)
	if !ok {
		return
	}
	platforms := map[string]int{}
	archs := map[string]int{}
	versions := map[string]int{}
	for _, p := range peers {
		plat := p.OS
		if plat == "" {
			plat = "Unknown"
		}
		key := crossPlatformKey(plat)
		platforms[key]++
		archs["unknown"]++
		version := strings.TrimSpace(p.Version)
		if version == "" {
			version = "unknown"
		}
		versions[version]++
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"total":     len(peers),
		"platforms": platforms,
		"archs":     archs,
		"versions":  versions,
	})
}

// GET /api/panel/cross-platform/protocols
func (s *Server) handleCrossPlatformProtocols(w http.ResponseWriter, r *http.Request) {
	peers, ok := s.loadCrossPlatformPeers(w, r)
	if !ok {
		return
	}
	totalOnline := 0
	codecs := map[string]int{}
	features := map[string]int{}
	for _, p := range peers {
		if s.peerLiveOnline(p) {
			totalOnline++
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"totalOnline": totalOnline,
		"codecs":      codecs,
		"features":    features,
	})
}

// GET /api/panel/cross-platform/capabilities/{deviceId}
func (s *Server) handleCrossPlatformCapabilities(w http.ResponseWriter, r *http.Request) {
	r.SetPathValue("id", strings.TrimSpace(r.PathValue("deviceId")))
	s.handleGetPeer(w, r)
}
