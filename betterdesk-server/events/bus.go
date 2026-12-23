// Package events provides a publish-subscribe event bus for real-time notifications.
// Admin clients can connect via WebSocket to receive live status changes, bans,
// blocklist updates, and other server events as they happen.
package events

import (
	"encoding/json"
	"log"
	"sync"
	"time"
)

// EventType identifies the kind of event being broadcast.
type EventType string

const (
	EventPeerOnline        EventType = "peer_online"
	EventPeerDegraded      EventType = "peer_degraded"
	EventPeerCritical      EventType = "peer_critical"
	EventPeerOffline       EventType = "peer_offline"
	EventPeerBanned        EventType = "peer_banned"
	EventPeerUnbanned      EventType = "peer_unbanned"
	EventPeerDeleted       EventType = "peer_deleted"
	EventPeerRevoked       EventType = "peer_revoked"
	EventPeerRestored      EventType = "peer_restored"
	EventPeerIDChanged     EventType = "peer_id_changed"
	EventBlocklistAdd      EventType = "blocklist_add"
	EventBlocklistRemove   EventType = "blocklist_remove"
	EventServerStats       EventType = "server_stats"
	EventEnrollmentPending EventType = "enrollment_pending"
	EventHelpRequest       EventType = "help_request"
	// Remote session lifecycle (webhooks v1 emitters; recorded by the signal
	// session funnel and the relay-close hook).
	EventSessionStarted EventType = "session_started"
	EventSessionClosed  EventType = "session_closed"
	// Ticket lifecycle mirrors the ticket-history mutations emitted by the
	// workflow funnel; the webhook bridge maps them to the webhook catalog.
	// (Comments already ride the ticket_chat stream — ticketchat.Publish.)
	EventTicketCreated  EventType = "ticket_created"
	EventTicketAssigned EventType = "ticket_assigned"
	EventTicketStatus   EventType = "ticket_status_changed"
	EventOrgUpdated     EventType = "organization_updated"
)

// Event is a single notification pushed to subscribers.
type Event struct {
	Type      EventType         `json:"type"`
	Timestamp time.Time         `json:"timestamp"`
	Data      map[string]string `json:"data,omitempty"`
}

// Subscriber is a channel that receives events.
type Subscriber struct {
	Ch     chan Event
	Filter EventType // empty string = all events
	id     int64

	// Reliable mode (SubscribeReliable): publishers append to an internal
	// bounded queue instead of a non-blocking channel send, so a burst cannot
	// be silently dropped by the bus. When the queue overflows the oldest
	// event is discarded and the loss is logged with a counter.
	mu      sync.Mutex
	queue   []Event
	qcap    int
	cond    *sync.Cond
	done    chan struct{}
	drained chan struct{}
	closed  bool
	dropped int64
}

// Dropped returns how many events this subscriber's queue overflowed past its
// capacity (oldest-first policy).
func (s *Subscriber) Dropped() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.dropped
}

// offer appends evt to the reliable queue without ever blocking the publisher.
func (s *Subscriber) offer(evt Event) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	if len(s.queue) >= s.qcap {
		s.queue = s.queue[1:]
		s.dropped++
		if s.dropped == 1 || s.dropped%100 == 0 {
			log.Printf("[events] subscriber %d queue full (%d events); dropped %d total, oldest first", s.id, s.qcap, s.dropped)
		}
	}
	s.queue = append(s.queue, evt)
	s.cond.Signal()
}

// drain forwards the queue into Ch until the subscriber is stopped. The
// publisher side never blocks on Ch, so a stalled consumer only grows the
// bounded queue (drop-oldest); it never stalls the bus.
func (s *Subscriber) drain() {
	defer close(s.drained)
	for {
		s.mu.Lock()
		for len(s.queue) == 0 && !s.closed {
			s.cond.Wait()
		}
		if len(s.queue) == 0 {
			s.mu.Unlock()
			return
		}
		evt := s.queue[0]
		s.queue = s.queue[1:]
		s.mu.Unlock()
		select {
		case s.Ch <- evt:
		case <-s.done:
			return
		}
	}
}

// Bus is the central event bus for broadcasting events to subscribers.
type Bus struct {
	mu          sync.RWMutex
	subscribers map[int64]*Subscriber
	nextID      int64
}

// NewBus creates a new event bus.
func NewBus() *Bus {
	return &Bus{
		subscribers: make(map[int64]*Subscriber),
	}
}

// Subscribe registers a new subscriber. If filter is non-empty, only events
// matching that type will be sent. The returned Subscriber should be closed
// with Unsubscribe when done.
func (b *Bus) Subscribe(filter EventType) *Subscriber {
	b.mu.Lock()
	defer b.mu.Unlock()

	b.nextID++
	sub := &Subscriber{
		Ch:     make(chan Event, 64), // buffered to avoid blocking publishers
		Filter: filter,
		id:     b.nextID,
	}
	b.subscribers[sub.id] = sub
	return sub
}

// SubscribeReliable registers a subscriber whose events pass through a bounded
// internal queue instead of the non-blocking 64-slot channel. Publishers never
// block; on overflow the oldest queued event is dropped and counted (see
// Subscriber.Dropped) and the loss is logged. Use this for consumers that must
// not silently lose bursts (the webhooks bridge); capacity<=0 selects 1024.
func (b *Bus) SubscribeReliable(filter EventType, capacity int) *Subscriber {
	if capacity <= 0 {
		capacity = 1024
	}
	b.mu.Lock()
	defer b.mu.Unlock()

	b.nextID++
	sub := &Subscriber{
		Ch:     make(chan Event, 64),
		Filter: filter,
		id:     b.nextID,
		qcap:   capacity,
	}
	sub.cond = sync.NewCond(&sub.mu)
	sub.done = make(chan struct{})
	sub.drained = make(chan struct{})
	b.subscribers[sub.id] = sub
	go sub.drain()
	return sub
}

// Unsubscribe removes a subscriber from the bus and closes its channel.
// Calling it twice is a no-op (the channel stays closed exactly once).
func (b *Bus) Unsubscribe(sub *Subscriber) {
	b.mu.Lock()
	_, ok := b.subscribers[sub.id]
	if ok {
		delete(b.subscribers, sub.id)
	}
	b.mu.Unlock()
	if !ok {
		return
	}

	if sub.done != nil {
		// Reliable mode: stop the drainer first, then close the channel it
		// owns, so no send can race the close.
		sub.mu.Lock()
		sub.closed = true
		sub.cond.Broadcast()
		sub.mu.Unlock()
		close(sub.done)
		<-sub.drained
	}
	close(sub.Ch)
}

// Publish sends an event to all matching subscribers.
// Unreliable subscribers drop the event when their channel is full (never
// blocks the publisher); reliable subscribers append to their bounded queue
// (drop-oldest, logged) instead.
func (b *Bus) Publish(evt Event) {
	evt.Timestamp = time.Now()

	b.mu.RLock()
	defer b.mu.RUnlock()

	for _, sub := range b.subscribers {
		if sub.Filter != "" && sub.Filter != evt.Type {
			continue
		}
		if sub.done != nil {
			sub.offer(evt)
			continue
		}
		select {
		case sub.Ch <- evt:
		default:
			// Subscriber is slow — drop event to avoid blocking
			log.Printf("[events] Dropped event %s for slow subscriber %d", evt.Type, sub.id)
		}
	}
}

// Count returns the number of active subscribers.
func (b *Bus) Count() int {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return len(b.subscribers)
}

// MarshalEvent serializes an event to JSON bytes.
func MarshalEvent(evt Event) []byte {
	data, _ := json.Marshal(evt)
	return data
}
