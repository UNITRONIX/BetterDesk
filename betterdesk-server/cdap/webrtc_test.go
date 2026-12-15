package cdap

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/unitronix/betterdesk-server/config"
	"github.com/unitronix/betterdesk-server/db"
	"github.com/unitronix/betterdesk-server/events"
	"github.com/unitronix/betterdesk-server/peer"
)

func TestManifestAcceptsBrowserAgentAndWebRTCCapabilities(t *testing.T) {
	manifest := &Manifest{
		ManifestVersion: "1.0",
		Device: ManifestDevice{
			Name: "Browser agent",
			Type: "browser_agent",
		},
		Capabilities: []string{"remote_desktop", "webrtc_media"},
	}
	if err := ValidateManifest(manifest); err != nil {
		t.Fatalf("browser agent manifest rejected: %v", err)
	}
	manifest.Capabilities = []string{"remote_desktop", "not_a_capability"}
	if err := ValidateManifest(manifest); err == nil {
		t.Fatal("unknown capability must be rejected")
	}
}

func TestWebRTCICEServersEnvParsing(t *testing.T) {
	t.Setenv("BETTERDESK_WEBRTC_ICE_SERVERS", "stun:a.example:3478, turn:b.example:3478")
	t.Setenv("BETTERDESK_WEBRTC_ICE_USERNAME", "user")
	t.Setenv("BETTERDESK_WEBRTC_ICE_CREDENTIAL", "pass")
	servers := WebRTCICEServers()
	if len(servers) != 2 {
		t.Fatalf("len(servers) = %d, want 2", len(servers))
	}
	if servers[1].Username != "user" || servers[1].Credential != "pass" {
		t.Fatalf("TURN credentials not applied: %+v", servers[1])
	}

	t.Setenv("BETTERDESK_WEBRTC_ICE_SERVERS", `[{"urls":["turn:json.example"],"username":"u2","credential":"p2"}]`)
	servers = WebRTCICEServers()
	if len(servers) != 1 || servers[0].URLs[0] != "turn:json.example" || servers[0].Username != "u2" {
		t.Fatalf("JSON ICE servers not parsed: %+v", servers)
	}

	t.Setenv("BETTERDESK_WEBRTC_ICE_SERVERS", "")
	if got := WebRTCICEServers(); len(got) == 0 {
		t.Fatal("default ICE servers must be returned when env is unset")
	}
}

// browserWS creates a websocket pair. The returned client conn is read by the
// test; the server-side conn is what a desktop session writes to.
func browserWS(t *testing.T) (*websocket.Conn, *websocket.Conn) {
	t.Helper()
	accepted := make(chan *websocket.Conn, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		accepted <- c
	}))
	t.Cleanup(server.Close)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	t.Cleanup(cancel)
	client, _, err := websocket.Dial(ctx, strings.Replace(server.URL, "http://", "ws://", 1), nil)
	if err != nil {
		t.Fatalf("dial browser ws: %v", err)
	}
	t.Cleanup(func() { _ = client.Close(websocket.StatusNormalClosure, "") })
	select {
	case serverSide := <-accepted:
		t.Cleanup(func() { _ = serverSide.Close(websocket.StatusNormalClosure, "") })
		return client, serverSide
	case <-ctx.Done():
		t.Fatal("timed out accepting browser ws")
		return nil, nil
	}
}

func readFlat(t *testing.T, conn *websocket.Conn) map[string]any {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_, data, err := conn.Read(ctx)
	if err != nil {
		t.Fatalf("read browser: %v", err)
	}
	var out map[string]any
	if err := json.Unmarshal(data, &out); err != nil {
		t.Fatalf("decode browser message: %v", err)
	}
	return out
}

func TestBrowserAgentSessionIsViewOnlyWebRTCAndRelaysSignals(t *testing.T) {
	h := newRegisterHarness(t)
	const deviceID = "BRW-ABCDEF123456"
	if err := h.database.UpsertPeer(&db.Peer{
		ID:         deviceID,
		Hostname:   "Browser agent",
		Status:     "OFFLINE",
		DeviceType: "browser_agent",
		User:       "browser-agent",
	}); err != nil {
		t.Fatal(err)
	}
	const token = "browser-agent-device-token-0123456789"
	h.deviceToken(t, token, deviceID)

	agent := h.dial(t)
	agent.authenticate(t, deviceID, map[string]any{"method": "device_token", "token": token})
	agent.send(t, "register", map[string]any{"manifest": map[string]any{
		"manifest_version":   "1.0",
		"device":             map[string]any{"name": "Browser agent", "type": "browser_agent"},
		"bridge":             map[string]any{"name": "Browser Support Agent", "version": "web", "protocol": "browser"},
		"capabilities":       []string{"remote_desktop", "webrtc_media"},
		"heartbeat_interval": 15,
	}})
	if msg := agent.read(t); msg.Type != "registered" {
		t.Fatalf("register failed: %q %s", msg.Type, msg.Payload)
	}

	clientConn, serverConn := browserWS(t)
	ds, err := h.gateway.StartDesktopSessionWithOptions(context.Background(), serverConn, deviceID, "operator", "operator", false, 1280, 720, 70, 30, "", nil, "", DesktopSessionOptions{Media: "frames"})
	if err != nil {
		t.Fatalf("StartDesktopSessionWithOptions: %v", err)
	}
	if !ds.ViewOnly {
		t.Fatal("browser agent session must be forced view-only")
	}
	if ds.Media != "webrtc" || !ds.BrowserAgent {
		t.Fatalf("session media=%q browser_agent=%v, want webrtc/true", ds.Media, ds.BrowserAgent)
	}

	startMsg := agent.read(t)
	if startMsg.Type != "desktop_start" {
		t.Fatalf("expected desktop_start, got %q", startMsg.Type)
	}
	var start DesktopStartPayload
	if err := json.Unmarshal(startMsg.Payload, &start); err != nil {
		t.Fatal(err)
	}
	if !start.ViewOnly || start.Media != "webrtc" || !start.BrowserAgent {
		t.Fatalf("desktop_start flags view_only=%v media=%q browser_agent=%v", start.ViewOnly, start.Media, start.BrowserAgent)
	}
	if len(start.ICEServers) == 0 || len(start.ICEServers[0].URLs) == 0 {
		t.Fatalf("desktop_start missing ice_servers: %+v", start.ICEServers)
	}
	if start.SessionID != ds.ID {
		t.Fatalf("session id mismatch: %q vs %q", start.SessionID, ds.ID)
	}

	// Operator offer reaches device as a CDAP envelope carrying the session id.
	offer := json.RawMessage(`{"type":"webrtc_offer","sdp":{"type":"offer","sdp":"v=0"}}`)
	if err := h.gateway.RelayDesktopSignalToDevice(context.Background(), ds.ID, "webrtc_offer", offer); err != nil {
		t.Fatalf("RelayDesktopSignalToDevice: %v", err)
	}
	offerMsg := agent.read(t)
	if offerMsg.Type != "webrtc_offer" {
		t.Fatalf("device got %q, want webrtc_offer", offerMsg.Type)
	}
	var offerPayload map[string]any
	if err := json.Unmarshal(offerMsg.Payload, &offerPayload); err != nil {
		t.Fatal(err)
	}
	if offerPayload["session_id"] != ds.ID || offerPayload["source"] != "operator" {
		t.Fatalf("unexpected offer payload: %v", offerPayload)
	}

	// Device answer reaches the operator browser as flat JSON.
	agent.send(t, "webrtc_answer", map[string]any{
		"session_id": ds.ID,
		"sdp":        map[string]any{"type": "answer", "sdp": "v=0"},
	})
	answer := readFlat(t, clientConn)
	if answer["type"] != "webrtc_answer" || answer["session_id"] != ds.ID {
		t.Fatalf("unexpected answer envelope: %v", answer)
	}
	sdp, _ := answer["sdp"].(map[string]any)
	if sdp["type"] != "answer" {
		t.Fatalf("unexpected answer sdp: %v", answer["sdp"])
	}

	// Trickle ICE from the device also reaches the browser while view-only.
	agent.send(t, "webrtc_ice", map[string]any{
		"session_id": ds.ID,
		"candidate":  map[string]any{"candidate": "candidate:1", "sdpMid": "0"},
	})
	ice := readFlat(t, clientConn)
	if ice["type"] != "webrtc_ice" || ice["session_id"] != ds.ID {
		t.Fatalf("unexpected ice envelope: %v", ice)
	}

	// Input injection stays blocked in browser agent sessions.
	if err := h.gateway.RelayDesktopInput(context.Background(), ds.ID, &DesktopInputPayload{Type: "mouse"}); err != ErrViewOnly {
		t.Fatalf("input error = %v, want ErrViewOnly", err)
	}

	// Consent denial ends both legs.
	agent.send(t, "desktop_consent_denied", map[string]any{"session_id": ds.ID})
	endFlat := readFlat(t, clientConn)
	if endFlat["type"] != "end" || endFlat["reason"] != "consent_denied" {
		t.Fatalf("unexpected browser end message: %v", endFlat)
	}
	endDevice := agent.read(t)
	if endDevice.Type != "desktop_end" {
		t.Fatalf("expected desktop_end to device, got %q", endDevice.Type)
	}
	var endPayload DesktopEndPayload
	if err := json.Unmarshal(endDevice.Payload, &endPayload); err != nil {
		t.Fatal(err)
	}
	if endPayload.Reason != "consent_denied" {
		t.Fatalf("device end reason = %q, want consent_denied", endPayload.Reason)
	}
}

func TestWebRTCSignalsForOtherDeviceAreDropped(t *testing.T) {
	gw := New(config.DefaultConfig(), nil, peer.NewMap(), events.NewBus())
	_ = gw
	clientConn, serverConn := browserWS(t)
	ds := &DesktopSession{ID: "desk_dev_a", DeviceID: "DEV-A", ViewOnly: true, browser: serverConn, deviceConn: &DeviceConn{ID: "DEV-A"}}
	gw.desktopSessions.Store(ds.ID, ds)
	gw.HandleWebRTCSignalFromDevice(context.Background(), "DEV-OTHER", &Message{
		Type:    "webrtc_answer",
		Payload: json.RawMessage(`{"session_id":"desk_dev_a","sdp":{"type":"answer"}}`),
	})
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	if _, data, err := clientConn.Read(ctx); err == nil {
		t.Fatalf("message from wrong device must not be forwarded: %s", data)
	}
}
