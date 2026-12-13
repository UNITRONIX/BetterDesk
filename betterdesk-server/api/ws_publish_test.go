package api

import (
	"bytes"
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

// TestWSPublishInjectsPanelEvent covers the console bridge: a panel event with no
// Go-side producer is published into the bus and reaches the browser with its
// type and fields intact.
func TestWSPublishInjectsPanelEvent(t *testing.T) {
	bus := eventsModule.NewBus()
	s := &Server{cfg: config.DefaultConfig(), wsTickets: newWSTicketStore(), eventBus: bus}

	body, _ := json.Marshal(map[string]any{
		"type":      "automation_alert",
		"rule_name": "Disk full",
		"message":   "C: above 95%",
		"nested":    map[string]any{"level": "critical"},
		"timestamp": 1700000000000,
	})
	req := httptest.NewRequest(http.MethodPost, "/api/panel/ws-publish", bytes.NewReader(body))
	rec := httptest.NewRecorder()
	s.handleWSPublish(rec, req)

	if rec.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want 202 (body %s)", rec.Code, rec.Body.String())
	}

	sub := bus.Subscribe("")
	defer bus.Unsubscribe(sub)

	// Publish once more and read the event the channel would translate.
	go func() {
		req2 := httptest.NewRequest(http.MethodPost, "/api/panel/ws-publish", bytes.NewReader(body))
		s.handleWSPublish(httptest.NewRecorder(), req2)
	}()

	select {
	case evt := <-sub.Ch:
		if string(evt.Type) != "automation_alert" {
			t.Fatalf("type = %s, want automation_alert", evt.Type)
		}
		if evt.Data["rule_name"] != "Disk full" {
			t.Fatalf("rule_name = %q", evt.Data["rule_name"])
		}
	case <-time.After(2 * time.Second):
		t.Fatal("event was not published to the bus")
	}
}

func TestWSPublishRejectsUnlistedType(t *testing.T) {
	s := &Server{cfg: config.DefaultConfig(), wsTickets: newWSTicketStore(), eventBus: eventsModule.NewBus()}
	body := []byte(`{"type":"peer_online","peer_id":"X"}`)
	req := httptest.NewRequest(http.MethodPost, "/api/panel/ws-publish", bytes.NewReader(body))
	rec := httptest.NewRecorder()
	s.handleWSPublish(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400: the console may not inject arbitrary frames", rec.Code)
	}
}

func TestWSPublishRequiresEventBus(t *testing.T) {
	s := &Server{cfg: config.DefaultConfig(), wsTickets: newWSTicketStore()}
	req := httptest.NewRequest(http.MethodPost, "/api/panel/ws-publish", bytes.NewReader([]byte(`{"type":"automation_alert"}`)))
	rec := httptest.NewRecorder()
	s.handleWSPublish(rec, req)

	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", rec.Code)
	}
}

// TestInjectedPanelEventReachesBrowser is the end-to-end shape of the bridge:
// publish over HTTP, read the frame from the browser socket, and check that a
// nested object survives the bus's string-only data map.
func TestInjectedPanelEventReachesBrowser(t *testing.T) {
	bus := eventsModule.NewBus()
	s := &Server{cfg: config.DefaultConfig(), wsTickets: newWSTicketStore(), eventBus: bus}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /ws/panel-events", s.handleWSPanelEvents)
	mux.HandleFunc("POST /api/panel/ws-publish", s.handleWSPublish)
	server := httptest.NewServer(mux)
	defer server.Close()

	ticket, _, err := s.wsTickets.issue("operator", "panel-events")
	if err != nil {
		t.Fatalf("issue: %v", err)
	}
	wsURL := "ws" + strings.TrimPrefix(server.URL, "http") + "/ws/panel-events?ticket=" + ticket

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.CloseNow()

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && bus.Count() == 0 {
		time.Sleep(10 * time.Millisecond)
	}

	body, _ := json.Marshal(map[string]any{
		"type":      "automation_alert",
		"rule_name": "Disk full",
		"nested":    map[string]any{"level": "critical"},
	})
	resp, err := http.Post(server.URL+"/api/panel/ws-publish", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatalf("publish: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("publish status = %d", resp.StatusCode)
	}

	_, raw, err := conn.Read(ctx)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	var frame map[string]any
	if err := json.Unmarshal(raw, &frame); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if frame["type"] != "automation_alert" {
		t.Fatalf("type = %v, want automation_alert (frame %s)", frame["type"], raw)
	}
	if frame["rule_name"] != "Disk full" {
		t.Fatalf("rule_name lost: %s", raw)
	}
	nested, ok := frame["nested"].(map[string]any)
	if !ok {
		t.Fatalf("nested object was not restored, got %T: %s", frame["nested"], raw)
	}
	if nested["level"] != "critical" {
		t.Fatalf("nested.level = %v", nested["level"])
	}
}
