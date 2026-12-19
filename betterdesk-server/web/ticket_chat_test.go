package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/unitronix/betterdesk-server/auth"
	"github.com/unitronix/betterdesk-server/events"
	"github.com/unitronix/betterdesk-server/ticketchat"
)

func newTicketChatTestServer(t *testing.T, bus *events.Bus, identity IdentityFunc) *httptest.Server {
	t.Helper()
	renderer, err := New(Options{ProductVersion: "9.9.9", AppName: "BetterDesk"})
	if err != nil {
		t.Fatalf("New renderer: %v", err)
	}
	handler := NewHandler(http.NotFoundHandler(), nil, renderer, HandlerOptions{
		Identity: identity, Events: bus,
	})
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	return server
}

func chatViewer(role string, perms ...string) *Viewer {
	permissions := map[string]bool{}
	for _, perm := range perms {
		permissions[perm] = true
	}
	return &Viewer{Username: "operator-1", Role: role, Permissions: permissions}
}

func TestTicketChatWebSocketAuthAndViewerFiltering(t *testing.T) {
	bus := events.NewBus()
	server := newTicketChatTestServer(t, bus, func(r *http.Request) (*Viewer, bool) {
		switch r.URL.Query().Get("as") {
		case "operator":
			return chatViewer(auth.RoleOperator, auth.PermHelpdeskRead), true
		case "viewer":
			return chatViewer(auth.RoleViewer, auth.PermHelpdeskRead), true
		case "noperm":
			return chatViewer(auth.RoleOperator), true
		case "helpdesk":
			return chatViewer(auth.RoleHelpdesk, auth.PermHelpdeskRead), true
		}
		return nil, false
	})
	wsBase := "ws" + strings.TrimPrefix(server.URL, "http")

	// Missing session and missing permission are rejected before upgrade.
	for _, tc := range []struct {
		query string
		want  int
	}{
		{"", http.StatusUnauthorized},
		{"?as=noperm", http.StatusForbidden},
		{"?as=helpdesk", http.StatusForbidden},
	} {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		conn, resp, err := websocket.Dial(ctx, wsBase+"/ws/ticket-chat"+tc.query, nil)
		cancel()
		if err == nil {
			conn.CloseNow()
			t.Fatalf("dial %q succeeded, want %d", tc.query, tc.want)
		}
		if resp == nil || resp.StatusCode != tc.want {
			status := 0
			if resp != nil {
				status = resp.StatusCode
			}
			t.Fatalf("dial %q status = %d, want %d", tc.query, status, tc.want)
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, wsBase+"/ws/ticket-chat?as=viewer", nil)
	if err != nil {
		t.Fatalf("viewer dial: %v", err)
	}
	defer conn.CloseNow()

	// Give the handler a moment to subscribe.
	time.Sleep(80 * time.Millisecond)

	ticket := ticketchat.Ticket{ID: 9, CompanyGUID: "company-1", CreatedBy: "customer-1", Lead: "operator-1"}
	ticketchat.Publish(bus, ticket, ticketchat.Comment{
		ID: 1, PublicID: "internal-1", AuthorKind: "agent", Author: "operator-1",
		Body: "secret", IsInternal: true, CreatedAt: "2026-12-19T10:00:00Z",
	})
	ticketchat.Publish(bus, ticket, ticketchat.Comment{
		ID: 2, PublicID: "public-1", AuthorKind: "customer", Author: "customer-1",
		Body: "hello", CreatedAt: "2026-12-19T10:01:00Z",
	})

	_, raw, err := conn.Read(ctx)
	if err != nil {
		t.Fatalf("read frame: %v", err)
	}
	var frame ticketchat.Frame
	if err := json.Unmarshal(raw, &frame); err != nil {
		t.Fatalf("decode frame: %v", err)
	}
	if frame.Type != ticketchat.FrameType || frame.TicketID != 9 || frame.Message.PublicID != "public-1" || frame.Message.IsInternal {
		t.Fatalf("viewer received unexpected frame: %+v", frame)
	}
	if frame.Message.AuthorKind != "customer" || frame.Message.Body != "hello" {
		t.Fatalf("frame message = %+v", frame.Message)
	}
}

func TestTicketChatWebSocketOperatorReceivesInternalFrames(t *testing.T) {
	bus := events.NewBus()
	server := newTicketChatTestServer(t, bus, func(*http.Request) (*Viewer, bool) {
		return chatViewer(auth.RoleOperator, auth.PermHelpdeskRead), true
	})
	wsURL := "ws" + strings.TrimPrefix(server.URL, "http") + "/ws/ticket-chat"
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.CloseNow()
	time.Sleep(80 * time.Millisecond)

	ticket := ticketchat.Ticket{ID: 11, CompanyGUID: "company-2", CreatedBy: "customer-9"}
	ticketchat.Publish(bus, ticket, ticketchat.Comment{
		ID: 3, PublicID: "internal-2", AuthorKind: "agent", Author: "operator-1",
		Body: "operator secret", IsInternal: true,
	})
	_, raw, err := conn.Read(ctx)
	if err != nil {
		t.Fatalf("read internal frame: %v", err)
	}
	var frame ticketchat.Frame
	if err := json.Unmarshal(raw, &frame); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if !frame.Message.IsInternal || frame.Message.Body != "operator secret" {
		t.Fatalf("operator frame = %+v", frame)
	}
}

func TestTicketChatWithoutBusFallsBackToNodeCarveOut(t *testing.T) {
	renderer, err := New(Options{ProductVersion: "9.9.9", AppName: "BetterDesk"})
	if err != nil {
		t.Fatal(err)
	}
	node := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusTeapot)
	})
	handler := NewHandler(http.NotFoundHandler(), node, renderer, HandlerOptions{})
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/ws/ticket-chat", nil))
	if rec.Code != http.StatusTeapot {
		t.Fatalf("status = %d, want Node proxy (polling fallback path)", rec.Code)
	}
}
