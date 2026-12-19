package web

import (
	"context"
	"encoding/json"
	"log"
	"net/http"

	"github.com/coder/websocket"

	"github.com/unitronix/betterdesk-server/auth"
	eventsModule "github.com/unitronix/betterdesk-server/events"
	"github.com/unitronix/betterdesk-server/ticketchat"
)

// handleTicketChat serves the operator console's live ticket-chat channel.
// The Go console owns this socket directly when PANEL_UI=go, so the stream
// works without a Node process. Internal notes are filtered for read-only
// viewers, matching the REST comment view.
func (h *Handler) handleTicketChat(w http.ResponseWriter, r *http.Request) {
	viewer, ok := h.viewer(r)
	if !ok || viewer == nil {
		http.Error(w, "Authentication required", http.StatusUnauthorized)
		return
	}
	if !viewer.Has(auth.PermHelpdeskRead) || !auth.IsPanelAccountRole(viewer.Role) {
		http.Error(w, "Forbidden", http.StatusForbidden)
		return
	}
	if h.events == nil {
		http.Error(w, "Realtime unavailable", http.StatusServiceUnavailable)
		return
	}

	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{})
	if err != nil {
		log.Printf("[console-web] ticket chat upgrade failed: %v", err)
		return
	}
	defer conn.CloseNow()

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()

	go func() {
		for {
			if _, _, err := conn.Read(ctx); err != nil {
				cancel()
				return
			}
		}
	}()

	sub := h.events.Subscribe(eventsModule.EventType(""))
	defer h.events.Unsubscribe(sub)

	for {
		select {
		case <-ctx.Done():
			_ = conn.Close(websocket.StatusNormalClosure, "client closed")
			return
		case evt, ok := <-sub.Ch:
			if !ok {
				_ = conn.Close(websocket.StatusNormalClosure, "unsubscribed")
				return
			}
			if !ticketchat.IsChatEvent(evt.Type) {
				continue
			}
			frame, ok := ticketchat.Parse(evt)
			if !ok {
				continue
			}
			if frame.Message.IsInternal && viewer.Role == auth.RoleViewer {
				continue
			}
			raw, err := json.Marshal(frame)
			if err != nil {
				continue
			}
			if err := conn.Write(ctx, websocket.MessageText, raw); err != nil {
				return
			}
		}
	}
}
