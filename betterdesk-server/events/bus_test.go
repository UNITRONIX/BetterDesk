package events

import (
	"strconv"
	"testing"
	"time"
)

func TestSubscribeAndPublish(t *testing.T) {
	bus := NewBus()

	sub := bus.Subscribe("") // all events
	defer bus.Unsubscribe(sub)

	bus.Publish(Event{
		Type: EventPeerOnline,
		Data: map[string]string{"id": "ABC123"},
	})

	select {
	case evt := <-sub.Ch:
		if evt.Type != EventPeerOnline {
			t.Errorf("expected peer_online, got %s", evt.Type)
		}
		if evt.Data["id"] != "ABC123" {
			t.Errorf("expected id ABC123, got %s", evt.Data["id"])
		}
		if evt.Timestamp.IsZero() {
			t.Error("timestamp should be set")
		}
	case <-time.After(time.Second):
		t.Fatal("timeout waiting for event")
	}
}

func TestFilteredSubscription(t *testing.T) {
	bus := NewBus()

	subBans := bus.Subscribe(EventPeerBanned)
	subAll := bus.Subscribe("")
	defer bus.Unsubscribe(subBans)
	defer bus.Unsubscribe(subAll)

	bus.Publish(Event{Type: EventPeerOnline, Data: map[string]string{"id": "A"}})
	bus.Publish(Event{Type: EventPeerBanned, Data: map[string]string{"id": "B"}})

	// subAll should receive both
	select {
	case evt := <-subAll.Ch:
		if evt.Type != EventPeerOnline {
			t.Errorf("expected peer_online, got %s", evt.Type)
		}
	case <-time.After(time.Second):
		t.Fatal("timeout")
	}
	select {
	case evt := <-subAll.Ch:
		if evt.Type != EventPeerBanned {
			t.Errorf("expected peer_banned, got %s", evt.Type)
		}
	case <-time.After(time.Second):
		t.Fatal("timeout")
	}

	// subBans should only receive the ban event
	select {
	case evt := <-subBans.Ch:
		if evt.Type != EventPeerBanned {
			t.Errorf("expected peer_banned, got %s", evt.Type)
		}
	case <-time.After(time.Second):
		t.Fatal("timeout")
	}
}

func TestUnsubscribe(t *testing.T) {
	bus := NewBus()

	sub := bus.Subscribe("")
	if bus.Count() != 1 {
		t.Fatalf("expected 1 subscriber, got %d", bus.Count())
	}

	bus.Unsubscribe(sub)
	if bus.Count() != 0 {
		t.Fatalf("expected 0 subscribers, got %d", bus.Count())
	}

	// Channel should be closed
	_, ok := <-sub.Ch
	if ok {
		t.Error("expected channel to be closed")
	}
}

func TestSlowSubscriberDropsEvents(t *testing.T) {
	bus := NewBus()

	sub := bus.Subscribe("")
	defer bus.Unsubscribe(sub)

	// Fill the buffer (64 capacity)
	for i := 0; i < 100; i++ {
		bus.Publish(Event{Type: EventServerStats})
	}

	// Should have 64 events in channel (rest dropped)
	if len(sub.Ch) != 64 {
		t.Errorf("expected 64 buffered events, got %d", len(sub.Ch))
	}
}

func TestMarshalEvent(t *testing.T) {
	evt := Event{
		Type:      EventPeerOnline,
		Timestamp: time.Now(),
		Data:      map[string]string{"id": "TEST"},
	}
	data := MarshalEvent(evt)
	if len(data) == 0 {
		t.Error("expected non-empty JSON")
	}
}

// TestReliableSubscriberAbsorbsBurst pins the webhooks-queue contract (review
// #5): a burst far beyond the buffers is absorbed by the bounded internal
// queue, and what the overflow drops is counted, not silent. With 300 events,
// a 64-slot channel and a 100-slot queue the accounting is exact:
// 300 = 64 (channel) + 100 (queue) + 135 (dropped, oldest first) + 1 (the one
// event the drainer holds in flight when Unsubscribe stops it).
func TestReliableSubscriberAbsorbsBurst(t *testing.T) {
	bus := NewBus()
	sub := bus.SubscribeReliable("", 100)

	const total = 300
	for i := 0; i < total; i++ {
		bus.Publish(Event{Type: EventPeerOnline, Data: map[string]string{"i": strconv.Itoa(i)}})
	}
	// Let the drainer settle: channel fills to capacity, queue to capacity.
	time.Sleep(200 * time.Millisecond)

	bus.Unsubscribe(sub)
	received := 0
	for range sub.Ch {
		received++
	}
	if received != 64 {
		t.Fatalf("received %d events, want 64 (channel capacity)", received)
	}
	if dropped := sub.Dropped(); dropped != total-64-100-1 {
		t.Fatalf("dropped %d, want %d", dropped, total-64-100-1)
	}
	// Double unsubscribe is a no-op; the channel closes exactly once.
	bus.Unsubscribe(sub)
}

// TestReliableSubscriberNoDropsWhenConsumed proves the common path: a
// consumer keeping up sees every event and the drop counter stays at zero.
func TestReliableSubscriberNoDropsWhenConsumed(t *testing.T) {
	bus := NewBus()
	sub := bus.SubscribeReliable("", 1024)
	defer bus.Unsubscribe(sub)

	const total = 500
	for i := 0; i < total; i++ {
		bus.Publish(Event{Type: EventPeerOnline})
	}
	received := 0
	deadline := time.After(3 * time.Second)
	for received < total {
		select {
		case _, ok := <-sub.Ch:
			if !ok {
				t.Fatal("channel closed early")
			}
			received++
		case <-deadline:
			t.Fatalf("received %d/%d — the reliable queue lost events during normal consumption", received, total)
		}
	}
	if dropped := sub.Dropped(); dropped != 0 {
		t.Fatalf("dropped %d, want 0", dropped)
	}
}
