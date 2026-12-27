package cluster

import (
	"context"
	"encoding/json"
	"log"
	"time"

	"github.com/unitronix/betterdesk-server/db"
)

// ClusterChannel is the PostgreSQL NOTIFY channel used purely as a wakeup for
// the cluster_events outbox. Payloads carry only the event sequence number.
const ClusterChannel = "bd_cluster"

// EventPublisher writes invalidation events into the shared outbox.
type EventPublisher struct {
	Store  db.ClusterStore
	Origin string
}

// Publish appends one event. String payloads are stored verbatim; other values
// are JSON-encoded.
func (p *EventPublisher) Publish(topic string, payload any) error {
	if p == nil || p.Store == nil {
		return nil
	}
	var encoded string
	switch v := payload.(type) {
	case string:
		encoded = v
	case []byte:
		encoded = string(v)
	default:
		b, err := json.Marshal(v)
		if err != nil {
			return err
		}
		encoded = string(b)
	}
	_, err := p.Store.AppendClusterEvent(p.Origin, topic, encoded)
	return err
}

type notifyListener interface {
	OnNotify(func(channel, payload string))
	ListenLoop(ctx context.Context, channels ...string)
}

// RunEventConsumer reads the outbox from this instance's cursor and delivers
// events published by other instances. Delivery is at-least-once; handlers
// must be idempotent. New instances start at the current tail so stale
// invalidations are not replayed.
func RunEventConsumer(ctx context.Context, store db.ClusterStore, instanceID string, handle func(topic, payload string)) {
	if store == nil || instanceID == "" {
		return
	}
	const consumer = "default"
	cursor, err := store.GetClusterCursor(instanceID, consumer)
	if err != nil {
		log.Printf("cluster: read event cursor failed: %v", err)
		return
	}
	if cursor == 0 {
		if max, err := store.MaxClusterEventSeq(); err == nil {
			cursor = max
			_ = store.SetClusterCursor(instanceID, consumer, cursor)
		}
	}
	wake := make(chan struct{}, 1)
	if nl, ok := store.(notifyListener); ok {
		nl.OnNotify(func(channel, payload string) {
			if channel == ClusterChannel {
				select {
				case wake <- struct{}{}:
				default:
				}
			}
		})
		go nl.ListenLoop(ctx, ClusterChannel)
	}
	consume := func() {
		for {
			events, err := store.ReadClusterEvents(cursor, 200)
			if err != nil {
				log.Printf("cluster: read events failed: %v", err)
				return
			}
			if len(events) == 0 {
				return
			}
			for _, ev := range events {
				cursor = ev.Seq
				if ev.OriginInstance == instanceID {
					continue
				}
				handle(ev.Topic, ev.Payload)
			}
			if err := store.SetClusterCursor(instanceID, consumer, cursor); err != nil {
				log.Printf("cluster: update event cursor failed: %v", err)
			}
			if len(events) < 200 {
				return
			}
		}
	}
	consume()
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-wake:
			consume()
		case <-ticker.C:
			consume()
		}
	}
}
