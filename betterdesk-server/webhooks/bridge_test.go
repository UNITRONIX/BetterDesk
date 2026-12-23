package webhooks

import (
	"testing"
	"time"

	"github.com/unitronix/betterdesk-server/db"
	"github.com/unitronix/betterdesk-server/events"
)

// TestBridgeSingleQueuePerPublish proves the no-double-emit property at the
// bus boundary: one publish enqueues exactly one row per subscribed endpoint,
// even for mapped types that the server may republish over time.
func TestBridgeMapsCatalogEventsOnceEach(t *testing.T) {
	endpoint := &db.WebhookEndpoint{
		ID: "e1", Name: "E", URL: "https://sink.example/", Secret: "whsec_b",
		Events: append([]string{}, AllEvents...), Enabled: true,
	}
	store := newFakeStore(endpoint)
	bus := events.NewBus()
	w := testWorker(store, false)
	b := StartBridge(bus, w)
	if b == nil {
		t.Fatal("bridge not started")
	}
	defer b.Stop()

	published := []events.EventType{
		events.EventPeerOnline, events.EventPeerOffline,
		events.EventEnrollmentPending, "device_approved",
		events.EventSessionStarted, events.EventSessionClosed,
		events.EventTicketCreated, events.EventTicketAssigned, events.EventTicketStatus,
		"ticket_chat", events.EventOrgUpdated,
	}
	for _, typ := range published {
		bus.Publish(events.Event{Type: typ, Data: map[string]string{"k": string(typ)}})
	}
	// Unmapped traffic (admin WS stream, internal notes, stats) never queues.
	bus.Publish(events.Event{Type: events.EventServerStats, Data: map[string]string{}})
	bus.Publish(events.Event{Type: "ticket_chat_internal", Data: map[string]string{}})
	bus.Publish(events.Event{Type: events.EventPeerBanned, Data: map[string]string{}})

	waitFor(t, func() bool { return store.insertCount() == len(published) })
	if got := store.insertCount(); got != len(published) {
		t.Fatalf("queued rows = %d, want %d", got, len(published))
	}
	names := map[string]bool{}
	for _, d := range store.allDeliveries() {
		if names[d.Event] {
			t.Fatalf("event %q queued twice", d.Event)
		}
		names[d.Event] = true
	}
	if len(names) != len(published) {
		t.Fatalf("distinct events = %d, want %d", len(names), len(published))
	}
}

// TestBridgeScopesCompanyEvents proves the emitter side of the scoping rule
// (review #1): a bus event tagged with one company queues exactly one row for
// that company's endpoint — the other org's endpoint never sees it.
func TestBridgeScopesCompanyEvents(t *testing.T) {
	compA := &db.WebhookEndpoint{ID: "ca", Name: "A", URL: "https://sink-a.example/", Secret: "whsec_a", CompanyGUID: "comp-a", Events: []string{EventTicketCreated}, Enabled: true}
	compB := &db.WebhookEndpoint{ID: "cb", Name: "B", URL: "https://sink-b.example/", Secret: "whsec_b", CompanyGUID: "comp-b", Events: []string{EventTicketCreated}, Enabled: true}
	store := newFakeStore(compA, compB)
	bus := events.NewBus()
	w := testWorker(store, false)
	b := StartBridge(bus, w)
	if b == nil {
		t.Fatal("bridge not started")
	}
	defer b.Stop()

	bus.Publish(events.Event{Type: events.EventTicketCreated, Data: map[string]string{
		"ticket_id": "7", "company_guid": "comp-a", "title": "scoped",
	}})
	waitFor(t, func() bool { return store.insertCount() == 1 })
	if got := store.insertCount(); got != 1 {
		t.Fatalf("queued rows = %d, want 1", got)
	}
	for _, d := range store.allDeliveries() {
		if d.EndpointID != "ca" {
			t.Fatalf("row queued for %s, want only comp-a", d.EndpointID)
		}
	}
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
}
