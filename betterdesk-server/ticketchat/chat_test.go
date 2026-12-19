package ticketchat

import (
	"testing"

	"github.com/unitronix/betterdesk-server/events"
)

func TestPublishParseRoundTripSeparatesInternalNotes(t *testing.T) {
	bus := events.NewBus()
	sub := bus.Subscribe("")
	defer bus.Unsubscribe(sub)

	ticket := Ticket{ID: 42, CompanyGUID: "company-1", CreatedBy: "customer-1", Lead: "lead-a", Helpers: []string{"helper-b"}}
	Publish(bus, ticket, Comment{
		ID: 7, PublicID: "pub-1", AuthorKind: "customer", Author: "customer-1",
		Body: "Hello team", CreatedAt: "2026-12-19T10:00:00Z",
	})
	publicEvt := <-sub.Ch
	if publicEvt.Type != EventPublic {
		t.Fatalf("public event type = %q", publicEvt.Type)
	}
	frame, ok := Parse(publicEvt)
	if !ok {
		t.Fatal("public event did not parse")
	}
	if frame.TicketID != 42 || frame.CompanyGUID != "company-1" || frame.CreatedBy != "customer-1" ||
		frame.Message.PublicID != "pub-1" || frame.Message.AuthorKind != "customer" ||
		frame.Message.IsInternal || frame.Message.Body != "Hello team" || len(frame.Helpers) != 1 {
		t.Fatalf("unexpected public frame: %+v", frame)
	}

	Publish(bus, ticket, Comment{
		ID: 8, PublicID: "pub-2", AuthorKind: "agent", Author: "lead-a",
		Body: "secret", IsInternal: true, CreatedAt: "2026-12-19T10:01:00Z",
	})
	internalEvt := <-sub.Ch
	if internalEvt.Type != EventInternal {
		t.Fatalf("internal event type = %q", internalEvt.Type)
	}
	internalFrame, ok := Parse(internalEvt)
	if !ok {
		t.Fatal("internal event did not parse")
	}
	if !internalFrame.Message.IsInternal || internalFrame.Message.Body != "secret" {
		t.Fatalf("unexpected internal frame: %+v", internalFrame)
	}
}

func TestParseForcesPublicEventNonInternalAndRejectsMalformed(t *testing.T) {
	// A public event must never parse as internal even if its data map claims so.
	frame, ok := Parse(events.Event{
		Type: EventPublic,
		Data: map[string]string{
			"ticket_id": "5", "public_id": "pid", "author": "a", "is_internal": "true", "author_kind": "agent",
		},
	})
	if !ok || frame.Message.IsInternal {
		t.Fatalf("public tampering parsed as %+v ok=%v", frame, ok)
	}
	for _, evt := range []events.Event{
		{Type: "peer_online"},
		{Type: EventPublic, Data: map[string]string{"ticket_id": "0", "public_id": "p", "author": "a"}},
		{Type: EventPublic, Data: map[string]string{"ticket_id": "5", "author": "a"}},
		{Type: EventPublic, Data: map[string]string{"ticket_id": "5", "public_id": "p"}},
	} {
		if _, ok := Parse(evt); ok {
			t.Fatalf("malformed event parsed: %+v", evt)
		}
	}
}
