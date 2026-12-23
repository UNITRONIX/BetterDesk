package webhooks

import (
	"github.com/unitronix/betterdesk-server/events"
)

// Bridge subscribes to the shared events bus once and maps every bus event
// that belongs to the webhook catalog onto QueueEvent. Bus Data is
// map[string]string; payloads pass through as documented string objects.
// One bridge = one subscription, so an event enqueues exactly once per
// emission; the delivery worker retries queued rows, never re-emits.
type Bridge struct {
	worker *Worker
	bus    *events.Bus
	sub    *events.Subscriber
}

// bridgeMap pairs a bus event type with its webhook event name. ticket_chat
// (public only) covers comments; internal notes never leave the server.
var bridgeMap = map[events.EventType]string{
	events.EventPeerOnline:        EventDeviceOnline,
	events.EventPeerOffline:       EventDeviceOffline,
	events.EventEnrollmentPending: EventRegPending,
	"device_approved":             EventRegApproved,
	events.EventSessionStarted:    EventSessionStarted,
	events.EventSessionClosed:     EventSessionClosed,
	events.EventTicketCreated:     EventTicketCreated,
	events.EventTicketAssigned:    EventTicketAssigned,
	events.EventTicketStatus:      EventTicketStatus,
	"ticket_chat":                 EventTicketComment,
	events.EventOrgUpdated:        EventOrgUpdated,
}

// StartBridge attaches a bridge to the bus. A nil bus or worker is a no-op
// (webhooks disabled / store unavailable). The subscription is a reliable one:
// the bridge consumes from a bounded queue that never silently drops during a
// reconnect burst (drop-oldest with a logged counter past capacity).
func StartBridge(bus *events.Bus, worker *Worker) *Bridge {
	if bus == nil || worker == nil {
		return nil
	}
	b := &Bridge{worker: worker, bus: bus, sub: bus.SubscribeReliable("", bridgeQueueCapacity)}
	go b.run()
	return b
}

// bridgeQueueCapacity bounds the burst buffer in front of QueueEvent; a
// sustained backlog beyond this drops the oldest events (counted and logged
// by the bus) rather than growing without limit.
const bridgeQueueCapacity = 1024

func (b *Bridge) run() {
	for evt := range b.sub.Ch {
		name, ok := bridgeMap[evt.Type]
		if !ok {
			continue
		}
		data := evt.Data
		if data == nil {
			data = map[string]string{}
		}
		if _, err := b.worker.QueueEvent(name, data); err != nil {
			b.worker.logger()("queue %s: %v", name, err)
		}
	}
}

// Stop unsubscribes (tests + shutdown).
func (b *Bridge) Stop() {
	if b != nil && b.bus != nil && b.sub != nil {
		b.bus.Unsubscribe(b.sub)
	}
}
