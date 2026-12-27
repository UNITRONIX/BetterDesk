// Live device status and panel events over WebSocket, served by the Go server.
//
// The console used to own these two channels: it subscribed to Go's event bus,
// re-encoded each event and broadcast it to browsers. Every status change
// therefore crossed two WebSocket hops and one extra JSON round trip
// (Go → Node → browser). Both channels now terminate in Go, so a browser
// subscribes to the process that actually observes the change.
//
// Authentication is a one-time ticket instead of the console cookie: the panel
// runs on a different origin (and often a different port), so its cookie is not
// sent to the API listener. The panel asks Go for a ticket over the trusted
// panel hop, hands it to the browser, and the browser uses it exactly once.
package api

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/unitronix/betterdesk-server/db"
	eventsModule "github.com/unitronix/betterdesk-server/events"
)

const (
	wsTicketTTL = 30 * time.Second
	// wsTicketMaxPerUser bounds outstanding tickets so a page reload loop cannot
	// accumulate them.
	wsTicketMaxPerUser = 8
)

// wsTicket is a single-use credential for one live channel.
type wsTicket struct {
	Username  string
	Channel   string
	ExpiresAt time.Time
}

type wsTicketStore struct {
	mu    sync.Mutex
	items map[string]wsTicket
}

func newWSTicketStore() *wsTicketStore {
	return &wsTicketStore{items: map[string]wsTicket{}}
}

func (s *wsTicketStore) issue(username, channel string) (string, time.Time, error) {
	buf := make([]byte, 24)
	if _, err := rand.Read(buf); err != nil {
		return "", time.Time{}, err
	}
	ticket := hex.EncodeToString(buf)
	expiresAt := time.Now().Add(wsTicketTTL)

	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	outstanding := 0
	for id, item := range s.items {
		if !item.ExpiresAt.After(now) {
			delete(s.items, id)
			continue
		}
		if item.Username == username {
			outstanding++
		}
	}
	if outstanding >= wsTicketMaxPerUser {
		// Drop this user's outstanding tickets; they are short-lived anyway.
		for id, item := range s.items {
			if item.Username == username {
				delete(s.items, id)
			}
		}
	}
	s.items[ticket] = wsTicket{Username: username, Channel: channel, ExpiresAt: expiresAt}
	return ticket, expiresAt, nil
}

// consume validates and removes a ticket. A ticket works once, so a leaked URL
// cannot be replayed after the browser has connected.
func (s *wsTicketStore) consume(ticket, channel string) (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	item, ok := s.items[ticket]
	if !ok {
		return "", false
	}
	delete(s.items, ticket)
	if !item.ExpiresAt.After(time.Now()) {
		return "", false
	}
	if channel != "" && item.Channel != channel {
		return "", false
	}
	return item.Username, true
}

func (s *wsTicketStore) discard(ticket string) {
	s.mu.Lock()
	delete(s.items, ticket)
	s.mu.Unlock()
}

func (s *wsTicketStore) prune() {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	for id, item := range s.items {
		if !item.ExpiresAt.After(now) {
			delete(s.items, id)
		}
	}
}

// SetWSTicketStore is only used by tests; production uses the store created by New.
func (s *Server) SetWSTicketStore(store *wsTicketStore) {
	if store != nil {
		s.wsTickets = store
	}
}

// handleWSTicket mints a one-time ticket for a live channel.
// POST /api/panel/ws-ticket  {"channel":"device-status"|"panel-events"}
//
// Reachable with a console session or with the panel-trust bridge, i.e. only
// from the console process or a signed-in browser on the same origin.
func (s *Server) handleWSTicket(w http.ResponseWriter, r *http.Request) {
	username := getUsernameFromCtx(r)
	if username == "" {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "authentication required"})
		return
	}
	defer r.Body.Close()
	var body struct {
		Channel string `json:"channel"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON body"})
		return
	}
	channel := body.Channel
	if channel != "device-status" && channel != "panel-events" && channel != "events" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "unsupported channel"})
		return
	}

	ticket, expiresAt, err := s.wsTickets.issue(username, channel)
	if err != nil {
		writeInternalError(w, err, "IssueWSTicket")
		return
	}
	// Share tickets through the database so a browser can redeem a ticket on
	// another instance behind the load balancer. The raw ticket never lands in
	// the database; only its SHA-256 hash does.
	if store, ok := s.db.(db.ClusterStore); ok && s.db != nil {
		sum := sha256.Sum256([]byte(ticket))
		if storeErr := store.StoreWSTicket(hex.EncodeToString(sum[:]), username, channel, expiresAt); storeErr != nil {
			log.Printf("[api] shared ws ticket storage failed, using process-local ticket: %v", storeErr)
		} else {
			s.wsTickets.discard(ticket)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ticket":     ticket,
		"channel":    channel,
		"expires_at": expiresAt.UTC().Format(time.RFC3339),
	})
}

// handleWSDeviceStatus streams device status changes to a browser.
// GET /ws/device-status?ticket=...
//
// The payload shape matches what the console used to emit, so the existing
// browser code needs no changes: {type:"device_status", device_id, status, timestamp}.
func (s *Server) handleWSDeviceStatus(w http.ResponseWriter, r *http.Request) {
	s.serveLiveChannel(w, r, "device-status")
}

// handleWSPanelEvents streams registration/help events to operators.
// GET /ws/panel-events?ticket=...
func (s *Server) handleWSPanelEvents(w http.ResponseWriter, r *http.Request) {
	s.serveLiveChannel(w, r, "panel-events")
}

// serveLiveChannel upgrades the connection and forwards translated events until
// the client goes away.
func (s *Server) serveLiveChannel(w http.ResponseWriter, r *http.Request, channel string) {
	if s.eventBus == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "event bus not available"})
		return
	}
	s.wsTickets.prune()
	if _, ok := s.consumeWSTicket(r.URL.Query().Get("ticket"), channel); !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid or expired ticket"})
		return
	}

	acceptOpts := &websocket.AcceptOptions{}
	if origins := s.cfg.GetAPIAllowedWSOrigins(); len(origins) > 0 {
		acceptOpts.OriginPatterns = origins
	}
	conn, err := websocket.Accept(w, r, acceptOpts)
	if err != nil {
		log.Printf("[api] %s upgrade failed: %v", channel, err)
		return
	}
	defer conn.CloseNow()

	// Subscribe to every event type; the channel filters in the switch below.
	sub := s.eventBus.Subscribe("")
	defer s.eventBus.Unsubscribe(sub)

	ctx := r.Context()
	for {
		select {
		case <-ctx.Done():
			conn.Close(websocket.StatusNormalClosure, "client closed")
			return
		case evt, ok := <-sub.Ch:
			if !ok {
				conn.Close(websocket.StatusNormalClosure, "unsubscribed")
				return
			}
			frame, keep := liveChannelFrame(channel, evt)
			if !keep {
				continue
			}
			if err := conn.Write(ctx, websocket.MessageText, frame); err != nil {
				return
			}
		}
	}
}

func (s *Server) consumeWSTicket(ticket, channel string) (string, bool) {
	if ticket == "" {
		return "", false
	}
	if store, ok := s.db.(db.ClusterStore); ok && s.db != nil {
		sum := sha256.Sum256([]byte(ticket))
		username, consumed, err := store.ConsumeWSTicket(hex.EncodeToString(sum[:]), channel, time.Now().UTC())
		if err != nil {
			log.Printf("[api] shared ws ticket consume failed, falling back to process-local store: %v", err)
		} else {
			if consumed {
				return username, true
			}
			// A ticket that failed to persist may still sit in the local fallback.
		}
	}
	return s.wsTickets.consume(ticket, channel)
}

// liveChannelFrame maps a bus event to the browser payload for a channel.
// It returns keep=false for events the channel does not publish.
//
// The shapes are the ones web-nodejs/services/deviceStatusPush.js produced, so
// the console JavaScript keeps working unchanged while the hop disappears.
func liveChannelFrame(channel string, evt eventsModule.Event) ([]byte, bool) {
	timestamp := evt.Timestamp.UnixMilli()
	if evt.Timestamp.IsZero() {
		timestamp = time.Now().UnixMilli()
	}

	switch channel {
	case "device-status":
		switch string(evt.Type) {
		case "peer_id_changed":
			return liveFrameJSON(map[string]any{
				"type":      "device_id_changed",
				"old_id":    evt.Data["old_id"],
				"new_id":    evt.Data["new_id"],
				"source":    evt.Data["source"],
				"timestamp": timestamp,
			}), true
		case "peer_online", "peer_offline", "peer_status_changed", "peer_registered":
			status := evt.Data["status"]
			if status == "" {
				switch string(evt.Type) {
				case "peer_online":
					status = "online"
				case "peer_offline":
					status = "offline"
				}
			}
			deviceID := evt.Data["peer_id"]
			if deviceID == "" {
				deviceID = evt.Data["id"]
			}
			if deviceID == "" {
				deviceID = evt.Data["device_id"]
			}
			return liveFrameJSON(map[string]any{
				"type":      "device_status",
				"device_id": deviceID,
				"status":    status,
				"timestamp": timestamp,
				"details":   evt,
			}), true
		}
		return nil, false

	case "panel-events":
		switch string(evt.Type) {
		case "device_pending", "enrollment_pending":
			return liveFrameJSON(map[string]any{
				"type":         "registration_pending",
				"registration": evt.Data,
				"timestamp":    timestamp,
			}), true
		case "device_approved", "device_rejected", "enrollment_rejection_cleared":
			return liveFrameJSON(map[string]any{
				"type":         "registration_changed",
				"registration": evt.Data,
				"timestamp":    timestamp,
			}), true
		case "help_request":
			frame := map[string]any{"type": "help_request", "timestamp": timestamp}
			for key, value := range evt.Data {
				frame[key] = decodePanelValue(value)
			}
			return liveFrameJSON(frame), true
		}
		// Events the console injects through /api/panel/ws-publish (LAN
		// discovery, alert rules) already carry their browser-facing type.
		if publishablePanelEvent(string(evt.Type)) {
			frame := map[string]any{"type": string(evt.Type), "timestamp": timestamp}
			for key, value := range evt.Data {
				frame[key] = decodePanelValue(value)
			}
			return liveFrameJSON(frame), true
		}
		return nil, false
	}
	return nil, false
}

func liveFrameJSON(value any) []byte {
	raw, err := json.Marshal(value)
	if err != nil {
		return []byte(`{}`)
	}
	return raw
}

// handleWSPublish injects a panel event into the Go event bus.
// POST /api/panel/ws-publish  {"type":"automation_alert", ...fields}
//
// A few panel events have no Go-side producer: LAN discovery, alert rules and the
// registration bookkeeping that still runs in the console. Publishing them into
// the Go bus keeps ONE fan-out path to the browser instead of a second WebSocket
// server in Node, which is what this change removes.
//
// Reachable only through the panel-trust bridge or an operator session; the
// global auth middleware already enforces that for this path.
func (s *Server) handleWSPublish(w http.ResponseWriter, r *http.Request) {
	if s.eventBus == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "event bus not available"})
		return
	}
	defer r.Body.Close()
	var body map[string]any
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64*1024)).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON body"})
		return
	}
	eventType, _ := body["type"].(string)
	if !publishablePanelEvent(eventType) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "unsupported event type"})
		return
	}
	data := make(map[string]string, len(body))
	for key, value := range body {
		if key == "type" || key == "timestamp" {
			continue
		}
		switch typed := value.(type) {
		case string:
			data[key] = typed
		case nil:
			// omit
		default:
			raw, err := json.Marshal(typed)
			if err != nil {
				continue
			}
			data[key] = string(raw)
		}
	}
	s.eventBus.Publish(eventsModule.Event{Type: eventsModule.EventType(eventType), Data: data})
	writeJSON(w, http.StatusAccepted, map[string]string{"status": "published"})
}

// publishablePanelEvent is the allowlist of browser-facing types a console
// process may inject. Anything else would let a compromised panel broadcast
// arbitrary frames to every operator browser.
func publishablePanelEvent(eventType string) bool {
	switch eventType {
	case "registration_pending", "registration_changed", "automation_alert", "help_request":
		return true
	}
	return false
}

// decodePanelValue restores a nested object/array that handleWSPublish had to
// flatten into a string, because the bus carries string-valued data only.
// Scalars stay strings, which is what the browser code expects for them.
func decodePanelValue(value string) any {
	trimmed := strings.TrimSpace(value)
	if len(trimmed) < 2 {
		return value
	}
	if (trimmed[0] == '{' && trimmed[len(trimmed)-1] == '}') ||
		(trimmed[0] == '[' && trimmed[len(trimmed)-1] == ']') {
		var decoded any
		if err := json.Unmarshal([]byte(trimmed), &decoded); err == nil {
			return decoded
		}
	}
	return value
}

// runWSTicketJanitor drops expired tickets in the background.
func (s *Server) runWSTicketJanitor(ctx context.Context) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.wsTickets.prune()
			if store, ok := s.db.(db.ClusterStore); ok && s.db != nil {
				now := time.Now().UTC()
				_ = store.PruneWSTickets(now)
				_ = store.PruneAuthHandoffs(now)
			}
		}
	}
}
