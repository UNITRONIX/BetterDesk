package cdap

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/unitronix/betterdesk-server/config"
	"github.com/unitronix/betterdesk-server/events"
	"github.com/unitronix/betterdesk-server/peer"
)

// View-only desktop sessions must reject every device-state mutation on the
// server, whatever the browser sends (GHSA-452p-g8mh-rmvm hardening).
func TestViewOnlyDesktopSessionRejectsMutations(t *testing.T) {
	gw := New(config.DefaultConfig(), nil, peer.NewMap(), events.NewBus())
	session := &DesktopSession{
		ID:         "desk_view_1",
		DeviceID:   "AGENT001",
		ViewOnly:   true,
		deviceConn: &DeviceConn{ID: "AGENT001"},
	}
	gw.desktopSessions.Store(session.ID, session)

	ctx := context.Background()
	if err := gw.RelayDesktopInput(ctx, session.ID, &DesktopInputPayload{Type: "mouse"}); !errors.Is(err, ErrViewOnly) {
		t.Fatalf("input error = %v, want ErrViewOnly", err)
	}
	if err := gw.RelayDesktopControl(ctx, session.ID, "lock_screen", true, nil); !errors.Is(err, ErrViewOnly) {
		t.Fatalf("control error = %v, want ErrViewOnly", err)
	}
	if err := gw.RelayClipboard(ctx, "AGENT001", session.ID, "text", "secret"); !errors.Is(err, ErrViewOnly) {
		t.Fatalf("clipboard error = %v, want ErrViewOnly", err)
	}
}

// Clipboard writes are only accepted for the live session on the same device.
func TestRelayClipboardRequiresMatchingSession(t *testing.T) {
	gw := New(config.DefaultConfig(), nil, peer.NewMap(), events.NewBus())
	session := &DesktopSession{
		ID:         "desk_rw_1",
		DeviceID:   "AGENT001",
		deviceConn: &DeviceConn{ID: "AGENT001"},
	}
	gw.desktopSessions.Store(session.ID, session)

	ctx := context.Background()
	if err := gw.RelayClipboard(ctx, "OTHER01", session.ID, "text", "x"); err == nil || errors.Is(err, ErrViewOnly) {
		t.Fatalf("clipboard for another device = %v, want a device mismatch error", err)
	}
	if err := gw.RelayClipboard(ctx, "AGENT001", "desk_missing", "text", "x"); err == nil {
		t.Fatal("clipboard for an unknown session must fail")
	}
}

// StartDesktopSession stores the flag and tells the agent, which must not
// start capturing input for a view-only operator.
func TestStartDesktopSessionViewOnlyReachesAgent(t *testing.T) {
	h := newRegisterHarness(t)
	h.key(t, "cdap-desktop-key-0123456789", "desk", "operator", "")

	agent := h.dial(t)
	agent.authenticate(t, "CDAP-DESK01", map[string]any{"method": "api_key", "key": "cdap-desktop-key-0123456789"})
	agent.send(t, "register", map[string]any{"manifest": map[string]any{
		"manifest_version":   "1.0",
		"device":             map[string]any{"name": "desk agent", "type": "iot"},
		"capabilities":       []string{"remote_desktop"},
		"heartbeat_interval": 15,
	}})
	if msg := agent.read(t); msg.Type != "registered" {
		t.Fatalf("register failed: %s", msg.Payload)
	}

	ds, err := h.gateway.StartDesktopSession(context.Background(), agent.conn, "CDAP-DESK01", "admin", "admin", true, 1280, 720, 70, 30, "", nil, "")
	if err != nil {
		t.Fatalf("StartDesktopSession: %v", err)
	}
	if !ds.ViewOnly {
		t.Fatal("session did not record view_only")
	}

	startMsg := agent.read(t)
	if startMsg.Type != "desktop_start" {
		t.Fatalf("expected desktop_start, got %q", startMsg.Type)
	}
	var payload DesktopStartPayload
	if err := json.Unmarshal(startMsg.Payload, &payload); err != nil {
		t.Fatal(err)
	}
	if !payload.ViewOnly {
		t.Fatal("desktop_start payload did not carry view_only to the agent")
	}
}
