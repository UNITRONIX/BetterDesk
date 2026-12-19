package clientpanel

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/coder/websocket"

	"github.com/unitronix/betterdesk-server/ticketchat"
)

// validHelpdeskChatText rejects malformed UTF-8 and control characters other
// than tab/newline/carriage return. The browser renders bodies with
// textContent, so this is content validation rather than escaping.
func validHelpdeskChatText(text string) bool {
	if !utf8.ValidString(text) {
		return false
	}
	for _, r := range text {
		if r == 0 {
			return false
		}
		if r == '\n' || r == '\r' || r == '\t' {
			continue
		}
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}

// handleHelpdeskEvents streams public ticket chat messages for the signed-in
// account. Only events addressed to this customer's company and authored by
// this customer's own tickets are forwarded; internal notes use a different
// event type and are never parsed here.
func (s *Server) handleHelpdeskEvents(w http.ResponseWriter, r *http.Request) {
	if !sameOrigin(r) {
		writeErrorJSON(w, http.StatusForbidden, "Cross-origin request rejected")
		return
	}
	session, _, ok := s.authenticate(r)
	if !ok {
		writeErrorJSON(w, http.StatusUnauthorized, "Authentication required")
		return
	}
	group, ok := s.companyGroup()
	if !ok {
		writeErrorJSON(w, http.StatusServiceUnavailable, "account_directory_unavailable")
		return
	}
	if s.events == nil {
		writeErrorJSON(w, http.StatusServiceUnavailable, "Realtime unavailable")
		return
	}

	// The listener configures read/write timeouts for ordinary requests;
	// a live socket must outlive them.
	controller := http.NewResponseController(w)
	_ = controller.SetReadDeadline(time.Time{})
	_ = controller.SetWriteDeadline(time.Time{})

	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{})
	if err != nil {
		log.Printf("[helpdesk-client] events upgrade failed: %v", err)
		return
	}
	defer conn.CloseNow()

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()

	// Drain incoming frames so a browser close is noticed even when no ticket
	// message is being published.
	go func() {
		for {
			if _, _, err := conn.Read(ctx); err != nil {
				cancel()
				return
			}
		}
	}()

	sub := s.events.Subscribe("")
	defer s.events.Unsubscribe(sub)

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
			if evt.Type != ticketchat.EventPublic {
				continue
			}
			frame, ok := ticketchat.Parse(evt)
			if !ok || frame.Message.IsInternal {
				continue
			}
			if frame.CompanyGUID != group.GUID || frame.CreatedBy != session.Username {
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
