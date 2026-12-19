package api

import (
	"net/http"
	"strconv"
	"testing"
	"time"

	"github.com/unitronix/betterdesk-server/auth"
	"github.com/unitronix/betterdesk-server/events"
	"github.com/unitronix/betterdesk-server/ratelimit"
)

func nextBusEvent(t *testing.T, ch <-chan events.Event, want events.EventType) events.Event {
	t.Helper()
	timeout := time.After(2 * time.Second)
	for {
		select {
		case evt, ok := <-ch:
			if !ok {
				t.Fatal("event channel closed")
			}
			if evt.Type == want {
				return evt
			}
		case <-timeout:
			t.Fatalf("timed out waiting for event %q", want)
		}
	}
}

func TestTicketChatPublishPermissionsValidationAndRateLimit(t *testing.T) {
	srv, base := panelGroupTestServer(t, 19942)
	bus := events.NewBus()
	srv.SetEventBus(bus)
	sub := bus.Subscribe("")
	defer bus.Unsubscribe(sub)

	createTrustUser(t, srv, "chat-writer-a", auth.RoleUser, "write")
	createTrustUser(t, srv, "chat-writer-b", auth.RoleUser, "write")
	createTrustUser(t, srv, "chat-viewer", auth.RoleViewer, "")

	resp, body := doPanelJSON(t, http.MethodPost, base+"/api/panel/tickets", map[string]any{
		"title": "Chat API", "description": "details", "priority": "medium", "category": "general",
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create = %d %#v", resp.StatusCode, body)
	}
	id := int64(body["ticket"].(map[string]any)["id"].(float64))
	ticketPath := "/api/panel/tickets/" + strconv.FormatInt(id, 10)

	if resp, body := doTrustJSON(t, srv, base, http.MethodPost, ticketPath+"/start", "chat-writer-a", auth.RoleUser, "chat-start", nil); resp.StatusCode != http.StatusOK {
		t.Fatalf("start = %d %#v", resp.StatusCode, body)
	}

	// A writer who is not lead or helper cannot join the conversation.
	if resp, _ := doTrustJSON(t, srv, base, http.MethodPost, ticketPath+"/comments", "chat-writer-b", auth.RoleUser, "chat-foreign", map[string]any{"body": "hijack"}); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("non-participant comment = %d, want 403", resp.StatusCode)
	}
	// Read-only viewer cannot write even with a valid statement.
	if resp, _ := doTrustJSON(t, srv, base, http.MethodPost, ticketPath+"/comments", "chat-viewer", auth.RoleViewer, "chat-viewer-write", map[string]any{"body": "nope"}); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("viewer comment = %d, want 403", resp.StatusCode)
	}
	// Control characters are rejected.
	if resp, _ := doTrustJSON(t, srv, base, http.MethodPost, ticketPath+"/comments", "chat-writer-a", auth.RoleUser, "chat-nul", map[string]any{"body": "bad\u0000text"}); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("NUL comment = %d, want 400", resp.StatusCode)
	}

	// Public reply publishes ticket_chat, internal note publishes ticket_chat_internal.
	resp, body = doTrustJSON(t, srv, base, http.MethodPost, ticketPath+"/comments", "chat-writer-a", auth.RoleUser, "chat-public", map[string]any{"body": "Public reply"})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("public comment = %d %#v", resp.StatusCode, body)
	}
	publicEvt := nextBusEvent(t, sub.Ch, "ticket_chat")
	if publicEvt.Data["ticket_id"] != strconv.FormatInt(id, 10) || publicEvt.Data["body"] != "Public reply" || publicEvt.Data["author_kind"] != "agent" {
		t.Fatalf("public event data = %#v", publicEvt.Data)
	}
	if publicEvt.Data["public_id"] == "" || publicEvt.Data["author"] != "chat-writer-a" {
		t.Fatalf("public event missing identity: %#v", publicEvt.Data)
	}

	resp, body = doTrustJSON(t, srv, base, http.MethodPost, ticketPath+"/comments", "chat-writer-a", auth.RoleUser, "chat-internal", map[string]any{"body": "Secret note", "is_internal": true})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("internal comment = %d %#v", resp.StatusCode, body)
	}
	internalEvt := nextBusEvent(t, sub.Ch, "ticket_chat_internal")
	if internalEvt.Data["body"] != "Secret note" {
		t.Fatalf("internal event data = %#v", internalEvt.Data)
	}

	// Viewer detail hides both the internal comment and its audit row.
	resp, body = doTrustJSON(t, srv, base, http.MethodGet, ticketPath, "chat-viewer", auth.RoleViewer, "chat-viewer-detail", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("viewer detail = %d %#v", resp.StatusCode, body)
	}
	for _, raw := range body["comments"].([]any) {
		if raw.(map[string]any)["is_internal"] == true {
			t.Fatalf("internal comment leaked to viewer: %#v", raw)
		}
	}
	for _, raw := range body["history"].([]any) {
		if raw.(map[string]any)["field"] == "internal_note" {
			t.Fatalf("internal note history leaked to viewer: %#v", raw)
		}
	}
	// Lead still sees the full audit trail.
	resp, body = doTrustJSON(t, srv, base, http.MethodGet, ticketPath, "chat-writer-a", auth.RoleUser, "chat-lead-detail", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("lead detail = %d", resp.StatusCode)
	}
	seenInternalHistory := false
	for _, raw := range body["history"].([]any) {
		if raw.(map[string]any)["field"] == "internal_note" {
			seenInternalHistory = true
		}
	}
	if !seenInternalHistory {
		t.Fatal("lead detail missing internal_note history row")
	}

	// Per-account chat rate limit.
	srv.ticketChatLimiter = ratelimit.NewIPLimiter(2, time.Minute, time.Minute)
	for i := 0; i < 2; i++ {
		resp, body = doTrustJSON(t, srv, base, http.MethodPost, ticketPath+"/comments", "chat-writer-a", auth.RoleUser, "chat-rl-"+strconv.Itoa(i), map[string]any{"body": "burst"})
		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("rate limit request %d = %d %#v", i, resp.StatusCode, body)
		}
		nextBusEvent(t, sub.Ch, "ticket_chat")
	}
	resp, _ = doTrustJSON(t, srv, base, http.MethodPost, ticketPath+"/comments", "chat-writer-a", auth.RoleUser, "chat-rl-over", map[string]any{"body": "over"})
	if resp.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("over rate limit = %d, want 429", resp.StatusCode)
	}

	// Closed tickets reject new messages with 409.
	srv.ticketChatLimiter = ratelimit.NewIPLimiter(100, time.Minute, time.Minute)
	if resp, body = doTrustJSON(t, srv, base, http.MethodPatch, ticketPath, "chat-writer-a", auth.RoleUser, "chat-resolve", map[string]any{"status": "resolved"}); resp.StatusCode != http.StatusOK {
		t.Fatalf("resolve = %d %#v", resp.StatusCode, body)
	}
	if resp, _ = doTrustJSON(t, srv, base, http.MethodPost, ticketPath+"/comments", "chat-writer-a", auth.RoleUser, "chat-resolved-comment", map[string]any{"body": "late"}); resp.StatusCode != http.StatusConflict {
		t.Fatalf("comment on resolved = %d, want 409", resp.StatusCode)
	}
}

