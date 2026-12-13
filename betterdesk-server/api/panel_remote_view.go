package api

// Panel remote viewer state for the Go-hosted console.
//
// The /remote/{deviceId} document needs the same server-resolved snapshot the
// Node console produced: the device identity, the negotiated transport, the
// connection policy and the rendezvous public key. Those live in this package
// (database, live gateways, config), so the console receives them through this
// provider instead of re-implementing lookups or ACLs.

import (
	"net/http"
	"strings"

	"github.com/unitronix/betterdesk-server/auth"
	"github.com/unitronix/betterdesk-server/db"
	"github.com/unitronix/betterdesk-server/web"
)

// PanelRemoteView assembles the viewer state for one browser session. ok is
// false when the session is gone, the device is unknown, or the device lies
// outside the operator's device scope; the console renders 404 in that case,
// matching the Node route.
func (s *Server) PanelRemoteView(r *http.Request, deviceID string) (*web.RemoteView, bool) {
	if s == nil || s.db == nil || r == nil {
		return nil, false
	}
	_, session, ok := s.browserSessionFromRequest(r)
	if !ok || session == nil {
		return nil, false
	}
	user, err := s.db.GetUser(session.Username)
	if err != nil || user == nil || auth.IsDeviceRole(user.Role) || auth.IsProRole(user.Role) {
		return nil, false
	}

	view := &web.RemoteView{
		DeviceID:     deviceID,
		ServerPubKey: rendezvousKeyBase64(s),
		Connection:   s.remoteConnectionSnapshot(),
	}
	if strings.HasPrefix(deviceID, "rt_") {
		return s.remoteTargetView(deviceID, view)
	}
	return s.remotePeerView(r, user, session.Username, deviceID, view)
}

// remoteTargetView describes an RDP/VNC remote target. The transport is the
// target protocol, exactly like the Node route.
func (s *Server) remoteTargetView(deviceID string, view *web.RemoteView) (*web.RemoteView, bool) {
	target, err := s.db.GetRemoteTarget(deviceID)
	if err != nil || target == nil {
		return nil, false
	}
	protocol := strings.ToLower(strings.TrimSpace(target.Protocol))
	view.DeviceName = target.Name
	view.Capabilities = map[string]any{
		"transport":       protocol,
		"os_agent":        false,
		"cdap_connected":  false,
		"mesh_connected":  false,
		"device_type":     "",
		"mesh_share":      false,
		"mesh_view_only":  false,
		"remote_target":   true,
		"remote_protocol": protocol,
		"guest_access":    false,
		"guest_view_only": false,
		"guest_peer_ids":  []string{},
		"remote_target_config": map[string]any{
			"id":               target.ID,
			"name":             target.Name,
			"username":         target.Username,
			"credential_mode":  target.CredentialMode,
			"tls_mode":         target.TLSMode,
			"cert_fingerprint": target.CertFingerprint,
		},
	}
	return view, true
}

// remotePeerView describes a rendezvous peer and applies the same device-scope
// ACL as /api/peers listing and the address book.
func (s *Server) remotePeerView(r *http.Request, user *db.User, username, deviceID string, view *web.RemoteView) (*web.RemoteView, bool) {
	peer, err := s.db.GetPeer(deviceID)
	if err != nil || peer == nil || peer.SoftDeleted {
		return nil, false
	}
	if !s.remotePeerInScope(r, user, username, peer.ID) {
		return nil, false
	}

	isOSAgent := strings.EqualFold(peer.DeviceType, "os_agent")
	isMeshAgent := strings.EqualFold(peer.DeviceType, "mesh_agent")
	cdapConnected := s.cdapGw != nil && s.cdapGw.IsConnected(peer.ID)
	meshConnected := s.meshGw != nil && s.meshGw.IsConnected(peer.ID)

	transport := resolvePeerTransport(r.URL.Query().Get("transport"), isOSAgent, isMeshAgent, cdapConnected, meshConnected)

	view.DeviceName = peer.DisplayName
	if view.DeviceName == "" {
		view.DeviceName = peer.Hostname
	}
	view.Capabilities = map[string]any{
		"transport":            transport,
		"os_agent":             isOSAgent,
		"cdap_connected":       cdapConnected,
		"mesh_connected":       meshConnected,
		"device_type":          peer.DeviceType,
		"mesh_share":           false,
		"mesh_view_only":       false,
		"remote_target":        false,
		"remote_protocol":      "",
		"remote_target_config": nil,
		"guest_access":         false,
		"guest_view_only":      false,
		"guest_peer_ids":       []string{},
	}
	return view, true
}

// remotePeerInScope applies the panel device-scope ACL. Administrators see
// every device; other roles are limited to the visible peer set.
func (s *Server) remotePeerInScope(r *http.Request, user *db.User, username, peerID string) bool {
	if user == nil || auth.IsSuperAdminRole(user.Role) ||
		user.Role == auth.RoleGlobalAdmin || user.Role == auth.RoleServerAdmin {
		return true
	}
	aclUser := s.rustDeskUserForGroups(r, username, user.Role)
	peerByID, _ := s.loadRustDeskPeerByID(username, user.Role)
	visible := s.rustDeskVisiblePeerSet(aclUser, user.Role, peerByID)
	if visible == nil {
		return true
	}
	return visible[peerID]
}

// resolvePeerTransport picks the transport the same way the Node route did: an
// explicit ?transport=rd|mesh|cdap wins; otherwise connected mesh agents use
// mesh, OS agents and CDAP-connected devices use cdap, and everything else
// falls back to the RustDesk transport.
func resolvePeerTransport(forced string, osAgent, meshAgent, cdapConnected, meshConnected bool) string {
	switch forced = strings.ToLower(strings.TrimSpace(forced)); {
	case forced == "mesh" || forced == "cdap" || forced == "rd":
		return forced
	case meshAgent && meshConnected:
		return "mesh"
	case osAgent || cdapConnected:
		return "cdap"
	}
	return "rd"
}

// remoteConnectionSnapshot mirrors the connection block of /api/health so the
// viewer receives the live policy the same way it did from Node.
func (s *Server) remoteConnectionSnapshot() map[string]any {
	snapshot := map[string]any{
		"p2p_first":                  true,
		"always_use_relay":           false,
		"p2p_fallback_ms":            2000,
		"same_nat_relay":             true,
		"allow_shared_nat_initiator": false,
		"logged_in_only_initiator":   false,
		"operator_only_outbound":     false,
		"relay_servers":              "",
	}
	if s.cfg == nil {
		return snapshot
	}
	connection := s.cfg.ConnectionSettings()
	snapshot["p2p_first"] = connection.P2PFirst
	snapshot["always_use_relay"] = connection.AlwaysUseRelay
	snapshot["p2p_fallback_ms"] = connection.P2PFallbackMs
	snapshot["same_nat_relay"] = connection.SameNATRelay
	snapshot["allow_shared_nat_initiator"] = connection.AllowSharedNATInitiator
	snapshot["logged_in_only_initiator"] = connection.LoggedInOnlyInitiator
	snapshot["operator_only_outbound"] = connection.OperatorOnlyOutbound
	snapshot["relay_servers"] = s.cfg.RelayServers
	return snapshot
}
