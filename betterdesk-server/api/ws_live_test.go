package api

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
	eventsModule "github.com/unitronix/betterdesk-server/events"
)

func TestWSTicketIsSingleUse(t *testing.T) {
	store := newWSTicketStore()
	ticket, _, err := store.issue("operator", "device-status")
	if err != nil {
		t.Fatalf("issue: %v", err)
	}

	if _, ok := store.consume(ticket, "device-status"); !ok {
		t.Fatal("first consume must succeed")
	}
	if _, ok := store.consume(ticket, "device-status"); ok {
		t.Fatal("second consume must fail: a ticket works once")
	}
}

func TestWSTicketIsBoundToChannel(t *testing.T) {
	store := newWSTicketStore()
	ticket, _, err := store.issue("operator", "device-status")
	if err != nil {
		t.Fatalf("issue: %v", err)
	}
	// A ticket minted for one channel must not open another, and the mismatch
	// still burns it: consuming is the only path that reads the row.
	if _, ok := store.consume(ticket, "panel-events"); ok {
		t.Fatal("ticket must not be usable on a different channel")
	}
}

func TestWSTicketExpires(t *testing.T) {
	store := newWSTicketStore()
	store.items["stale"] = wsTicket{Username: "operator", Channel: "device-status", ExpiresAt: time.Now().Add(-time.Second)}
	if _, ok := store.consume("stale", "device-status"); ok {
		t.Fatal("expired ticket must be rejected")
	}
}

func TestWSTicketCapPerUser(t *testing.T) {
	store := newWSTicketStore()
	for i := 0; i < wsTicketMaxPerUser+3; i++ {
		if _, _, err := store.issue("noisy", "device-status"); err != nil {
			t.Fatalf("issue: %v", err)
		}
	}
	store.mu.Lock()
	count := 0
	for _, item := range store.items {
		if item.Username == "noisy" {
			count++
		}
	}
	store.mu.Unlock()
	if count > wsTicketMaxPerUser {
		t.Fatalf("outstanding tickets = %d, want <= %d", count, wsTicketMaxPerUser)
	}
}

func TestLiveChannelFrameDeviceStatus(t *testing.T) {
	evt := eventsModule.Event{
		Type:      "peer_online",
		Timestamp: time.UnixMilli(1700000000000),
		Data:      map[string]string{"peer_id": "PEER123"},
	}
	raw, keep := liveChannelFrame("device-status", evt)
	if !keep {
		t.Fatal("peer_online must be published on device-status")
	}
	var frame map[string]any
	if err := json.Unmarshal(raw, &frame); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if frame["type"] != "device_status" {
		t.Fatalf("type = %v, want device_status", frame["type"])
	}
	if frame["device_id"] != "PEER123" {
		t.Fatalf("device_id = %v, want PEER123", frame["device_id"])
	}
	if frame["status"] != "online" {
		t.Fatalf("status = %v, want online", frame["status"])
	}
	if frame["timestamp"] != float64(1700000000000) {
		t.Fatalf("timestamp = %v, want 1700000000000", frame["timestamp"])
	}
}

func TestLiveChannelFrameIdChange(t *testing.T) {
	evt := eventsModule.Event{
		Type: "peer_id_changed",
		Data: map[string]string{"old_id": "OLD", "new_id": "NEW", "source": "signal"},
	}
	raw, keep := liveChannelFrame("device-status", evt)
	if !keep {
		t.Fatal("peer_id_changed must be published")
	}
	var frame map[string]any
	if err := json.Unmarshal(raw, &frame); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if frame["type"] != "device_id_changed" || frame["old_id"] != "OLD" || frame["new_id"] != "NEW" {
		t.Fatalf("unexpected frame: %s", raw)
	}
}

func TestLiveChannelFrameRegistration(t *testing.T) {
	evt := eventsModule.Event{Type: "device_pending", Data: map[string]string{"device_id": "NEW1"}}
	raw, keep := liveChannelFrame("panel-events", evt)
	if !keep {
		t.Fatal("device_pending must be published on panel-events")
	}
	var frame map[string]any
	if err := json.Unmarshal(raw, &frame); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if frame["type"] != "registration_pending" {
		t.Fatalf("type = %v, want registration_pending", frame["type"])
	}
	registration, ok := frame["registration"].(map[string]any)
	if !ok || registration["device_id"] != "NEW1" {
		t.Fatalf("registration payload lost: %s", raw)
	}
}

func TestLiveChannelFrameIgnoresOtherEvents(t *testing.T) {
	cases := []struct {
		channel string
		typ     string
	}{
		{"device-status", "help_request"},
		{"panel-events", "peer_online"},
		{"device-status", "some_unrelated_event"},
	}
	for _, tc := range cases {
		evt := eventsModule.Event{Type: eventsModule.EventType(tc.typ), Data: map[string]string{}}
		if _, keep := liveChannelFrame(tc.channel, evt); keep {
			t.Errorf("%s must not publish %s", tc.channel, tc.typ)
		}
	}
}

func TestLiveChannelRejectsMissingTicket(t *testing.T) {
	s := &Server{cfg: config.DefaultConfig(), wsTickets: newWSTicketStore(), eventBus: eventsModule.NewBus()}
	req := httptest.NewRequest(http.MethodGet, "/ws/device-status", nil)
	rec := httptest.NewRecorder()
	s.handleWSDeviceStatus(rec, req)

	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", rec.Code)
	}
}

// TestLiveChannelDeliversEvent proves the whole path: mint a ticket, upgrade,
// publish an event on the bus, and read the frame the browser would receive.
func TestLiveChannelDeliversEvent(t *testing.T) {
	bus := eventsModule.NewBus()
	s := &Server{cfg: config.DefaultConfig(), wsTickets: newWSTicketStore(), eventBus: bus}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /ws/device-status", s.handleWSDeviceStatus)
	server := httptest.NewServer(mux)
	defer server.Close()

	ticket, _, err := s.wsTickets.issue("operator", "device-status")
	if err != nil {
		t.Fatalf("issue: %v", err)
	}
	wsURL := "ws" + strings.TrimPrefix(server.URL, "http") + "/ws/device-status?ticket=" + ticket

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.CloseNow()

	// Give the handler a moment to subscribe before publishing, otherwise the
	// event is emitted into a bus with no listener.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if bus.Count() > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	bus.Publish(eventsModule.Event{
		Type:      "peer_offline",
		Timestamp: time.Now(),
		Data:      map[string]string{"peer_id": "GONE1"},
	})

	_, raw, err := conn.Read(ctx)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	var frame map[string]any
	if err := json.Unmarshal(raw, &frame); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if frame["type"] != "device_status" || frame["device_id"] != "GONE1" || frame["status"] != "offline" {
		t.Fatalf("unexpected frame: %s", raw)
	}
}
