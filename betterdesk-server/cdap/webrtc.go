package cdap

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/coder/websocket"
)

// ICEServer describes one STUN/TURN server passed to browsers through the
// desktop session ready message and desktop_start payload.
type ICEServer struct {
	URLs       []string `json:"urls"`
	Username   string   `json:"username,omitempty"`
	Credential string   `json:"credential,omitempty"`
}

// DefaultWebRTCICEServers is used when BETTERDESK_WEBRTC_ICE_SERVERS is unset.
var DefaultWebRTCICEServers = []ICEServer{{URLs: []string{"stun:stun.l.google.com:19302"}}}

// WebRTCICEServers returns the configured ICE server list. The environment
// variable accepts either a JSON array matching ICEServer or a comma-separated
// list of STUN/TURN URLs. A single shared username/credential pair can be
// supplied with BETTERDESK_WEBRTC_ICE_USERNAME and BETTERDESK_WEBRTC_ICE_CREDENTIAL.
func WebRTCICEServers() []ICEServer {
	raw := strings.TrimSpace(os.Getenv("BETTERDESK_WEBRTC_ICE_SERVERS"))
	if raw == "" {
		return append([]ICEServer(nil), DefaultWebRTCICEServers...)
	}
	if strings.HasPrefix(raw, "[") {
		var servers []ICEServer
		if err := json.Unmarshal([]byte(raw), &servers); err == nil {
			return servers
		}
	}
	servers := make([]ICEServer, 0, 4)
	for _, entry := range strings.Split(raw, ",") {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		servers = append(servers, ICEServer{
			URLs:       []string{entry},
			Username:   strings.TrimSpace(os.Getenv("BETTERDESK_WEBRTC_ICE_USERNAME")),
			Credential: strings.TrimSpace(os.Getenv("BETTERDESK_WEBRTC_ICE_CREDENTIAL")),
		})
	}
	if len(servers) == 0 {
		return []ICEServer{}
	}
	return servers
}

func isBrowserAgentType(t string) bool {
	return strings.EqualFold(strings.TrimSpace(t), "browser_agent")
}

// IsBrowserAgentDevice reports whether the device is an enrolled browser
// support agent. It checks the live manifest first and then the peer record.
func (g *Gateway) IsBrowserAgentDevice(deviceID string) bool {
	if g == nil || deviceID == "" {
		return false
	}
	if dc := g.GetDeviceConn(deviceID); dc != nil && dc.Manifest != nil {
		if isBrowserAgentType(dc.Manifest.Device.Type) {
			return true
		}
	}
	if g.db != nil {
		if p, err := g.db.GetPeer(deviceID); err == nil && p != nil && isBrowserAgentType(p.DeviceType) {
			return true
		}
	}
	return false
}

func (s *DesktopSession) effectiveMedia() string {
	if s != nil && strings.EqualFold(s.Media, "webrtc") {
		return "webrtc"
	}
	return "frames"
}

func (s *DesktopSession) iceServersCopy() []ICEServer {
	if s == nil || len(s.ICEServers) == 0 {
		return nil
	}
	out := make([]ICEServer, len(s.ICEServers))
	for i, srv := range s.ICEServers {
		out[i] = ICEServer{URLs: append([]string(nil), srv.URLs...), Username: srv.Username, Credential: srv.Credential}
	}
	return out
}

// HandleWebRTCSignalFromDevice forwards a device-originated WebRTC signaling
// message (offer, answer, ICE candidate, or end) to the operator browser.
// Signaling is transport setup, not device input, so it is permitted for
// view-only sessions as well.
func (g *Gateway) HandleWebRTCSignalFromDevice(ctx context.Context, deviceID string, msg *Message) {
	if g == nil || msg == nil {
		return
	}
	signalType := strings.ToLower(strings.TrimSpace(msg.Type))
	if !isWebRTCSignalType(signalType) {
		return
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(msg.Payload, &raw); err != nil {
		return
	}
	sessionID := rawString(raw, "session_id")
	if sessionID == "" {
		return
	}
	val, ok := g.desktopSessions.Load(sessionID)
	if !ok {
		return
	}
	ds := val.(*DesktopSession)
	if ds.closed.Load() || ds.DeviceID != deviceID {
		return
	}

	out := make(map[string]any, len(raw)+1)
	for k, v := range raw {
		out[k] = v
	}
	out["type"] = signalType
	out["session_id"] = sessionID
	encoded, err := json.Marshal(out)
	if err != nil {
		return
	}
	ds.mu.Lock()
	_ = ds.browser.Write(ctx, websocket.MessageText, encoded)
	ds.mu.Unlock()
}

// RelayDesktopSignalToDevice forwards a browser-originated WebRTC signaling
// message to the session device. It is intentionally not blocked by ViewOnly.
func (g *Gateway) RelayDesktopSignalToDevice(ctx context.Context, sessionID, signalType string, raw json.RawMessage) error {
	signalType = strings.ToLower(strings.TrimSpace(signalType))
	if !isWebRTCSignalType(signalType) {
		return fmt.Errorf("unsupported webrtc signal type: %s", signalType)
	}
	val, ok := g.desktopSessions.Load(sessionID)
	if !ok {
		return fmt.Errorf("desktop session %s not found", sessionID)
	}
	ds := val.(*DesktopSession)
	if ds.closed.Load() {
		return fmt.Errorf("desktop session %s is closed", sessionID)
	}

	var payload map[string]any
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &payload); err != nil {
			return fmt.Errorf("invalid webrtc signal payload: %w", err)
		}
	}
	if payload == nil {
		payload = map[string]any{}
	}
	payload["session_id"] = sessionID
	payload["type"] = signalType
	if _, ok := payload["source"]; !ok {
		payload["source"] = "operator"
	}
	encoded, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	msg := &Message{
		Type:      signalType,
		Timestamp: time.Now().UTC().Format(time.RFC3339),
		Payload:   encoded,
	}
	return ds.deviceConn.WriteMessage(ctx, msg)
}

func isWebRTCSignalType(t string) bool {
	switch t {
	case "webrtc_offer", "webrtc_answer", "webrtc_ice", "webrtc_end":
		return true
	}
	return false
}

func rawString(raw map[string]json.RawMessage, key string) string {
	v, ok := raw[key]
	if !ok {
		return ""
	}
	var s string
	if err := json.Unmarshal(v, &s); err != nil {
		return ""
	}
	return s
}
