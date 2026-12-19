// Package ticketchat carries ticket conversation messages over the shared
// event bus. It deliberately understands nothing about storage or HTTP: the
// writers publish after their transaction commits and the live channels parse
// the bus event into one browser frame.
package ticketchat

import (
	"encoding/json"
	"strconv"

	"github.com/unitronix/betterdesk-server/events"
)

const (
	// EventPublic is published for a customer-visible ticket message.
	EventPublic events.EventType = "ticket_chat"
	// EventInternal is published for an operator internal note. It must never
	// be forwarded to a customer panel or to a read-only operator viewer.
	EventInternal events.EventType = "ticket_chat_internal"
	// FrameType is the browser-facing message type for both events.
	FrameType = "ticket_chat"
)

// Ticket identifies the conversation owner for scoping decisions.
type Ticket struct {
	ID          int64
	CompanyGUID string
	CreatedBy   string
	Lead        string
	Helpers     []string
}

// Comment is the persisted message that was just written.
type Comment struct {
	ID         int64
	PublicID   string
	AuthorKind string
	Author     string
	Body       string
	IsInternal bool
	CreatedAt  string
}

// Message is the browser-facing representation of one comment.
type Message struct {
	ID         int64  `json:"id"`
	PublicID   string `json:"public_id"`
	AuthorKind string `json:"author_kind"`
	Author     string `json:"author"`
	Body       string `json:"body"`
	IsInternal bool   `json:"is_internal"`
	CreatedAt  string `json:"created_at"`
}

// Frame is the payload pushed over a live chat channel.
type Frame struct {
	Type        string   `json:"type"`
	TicketID    int64    `json:"ticket_id"`
	CompanyGUID string   `json:"company_guid"`
	CreatedBy   string   `json:"created_by"`
	Lead        string   `json:"lead,omitempty"`
	Helpers     []string `json:"helpers,omitempty"`
	Message     Message  `json:"message"`
	Timestamp   int64    `json:"timestamp"`
}

// IsChatEvent reports whether an event type belongs to the ticket chat stream.
func IsChatEvent(eventType events.EventType) bool {
	return eventType == EventPublic || eventType == EventInternal
}

// Publish puts a committed message on the bus. An internal note travels under
// its own event type so a public event can never carry internal content.
func Publish(bus *events.Bus, ticket Ticket, comment Comment) {
	if bus == nil || ticket.ID < 1 || comment.PublicID == "" {
		return
	}
	eventType := EventPublic
	if comment.IsInternal {
		eventType = EventInternal
	}
	helpers, err := json.Marshal(ticket.Helpers)
	if err != nil {
		helpers = []byte("[]")
	}
	bus.Publish(events.Event{
		Type: eventType,
		Data: map[string]string{
			"ticket_id":        strconv.FormatInt(ticket.ID, 10),
			"company_guid":     ticket.CompanyGUID,
			"created_by":       ticket.CreatedBy,
			"lead":             ticket.Lead,
			"helpers":          string(helpers),
			"message_id":       strconv.FormatInt(comment.ID, 10),
			"public_id":        comment.PublicID,
			"author_kind":      comment.AuthorKind,
			"author":           comment.Author,
			"body":             comment.Body,
			"created_at":       comment.CreatedAt,
		},
	})
}

// Parse converts a bus event back into a browser frame. A public event always
// parses with IsInternal=false even if its data map was tampered with.
func Parse(evt events.Event) (Frame, bool) {
	if evt.Type != EventPublic && evt.Type != EventInternal {
		return Frame{}, false
	}
	data := evt.Data
	ticketID, err := strconv.ParseInt(data["ticket_id"], 10, 64)
	if err != nil || ticketID < 1 {
		return Frame{}, false
	}
	if data["public_id"] == "" || data["author"] == "" {
		return Frame{}, false
	}
	messageID, _ := strconv.ParseInt(data["message_id"], 10, 64)
	helpers := []string{}
	if raw := data["helpers"]; raw != "" {
		_ = json.Unmarshal([]byte(raw), &helpers)
	}
	authorKind := data["author_kind"]
	if authorKind == "" {
		authorKind = "agent"
	}
	timestamp := evt.Timestamp.UnixMilli()
	if evt.Timestamp.IsZero() {
		timestamp = 0
	}
	return Frame{
		Type:        FrameType,
		TicketID:    ticketID,
		CompanyGUID: data["company_guid"],
		CreatedBy:   data["created_by"],
		Lead:        data["lead"],
		Helpers:     helpers,
		Message: Message{
			ID:         messageID,
			PublicID:   data["public_id"],
			AuthorKind: authorKind,
			Author:     data["author"],
			Body:       data["body"],
			IsInternal: evt.Type == EventInternal,
			CreatedAt:  data["created_at"],
		},
		Timestamp: timestamp,
	}, true
}
