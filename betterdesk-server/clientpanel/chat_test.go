package clientpanel

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/unitronix/betterdesk-server/db"
	"github.com/unitronix/betterdesk-server/events"
	"github.com/unitronix/betterdesk-server/ticketchat"
)

func cookieHeader(cookies []*http.Cookie) string {
	parts := make([]string, 0, len(cookies))
	for _, cookie := range cookies {
		if cookie != nil && cookie.Name != "" {
			parts = append(parts, cookie.Name+"="+cookie.Value)
		}
	}
	return strings.Join(parts, "; ")
}

func dialHelpdeskEvents(t *testing.T, serverURL string, cookies []*http.Cookie, origin string) (*websocket.Conn, *http.Response, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	header := http.Header{}
	if len(cookies) > 0 {
		header.Set("Cookie", cookieHeader(cookies))
	}
	if origin != "" {
		header.Set("Origin", origin)
	}
	url := "ws" + strings.TrimPrefix(serverURL, "http") + "/api/helpdesk/events"
	return websocket.Dial(ctx, url, &websocket.DialOptions{HTTPHeader: header})
}

func readChatFrame(t *testing.T, conn *websocket.Conn) ticketchat.Frame {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_, raw, err := conn.Read(ctx)
	if err != nil {
		t.Fatalf("read chat frame: %v", err)
	}
	var frame ticketchat.Frame
	if err := json.Unmarshal(raw, &frame); err != nil {
		t.Fatalf("decode chat frame: %v", err)
	}
	return frame
}

func TestHelpdeskEventsSocketAuthScopingInternalPrivacyAndReconnect(t *testing.T) {
	database := newTestDatabase(t)
	bus := events.NewBus()
	server := newTestServer(t, database, "acme", func(opts *Options) {
		opts.Events = bus
	})
	csrf, cookies := login(t, server, "customer", "pw-123456")
	ticket := createTicketViaAPI(t, server, cookies, csrf, "Socket privacy")
	if ticket.CompanyGUID == "" {
		t.Fatalf("ticket missing company guid: %+v", ticket)
	}

	httpServer := httptest.NewServer(server)
	defer httpServer.Close()

	// Authentication and origin are enforced before the upgrade.
	if conn, resp, err := dialHelpdeskEvents(t, httpServer.URL, nil, ""); err == nil {
		conn.CloseNow()
		t.Fatal("anonymous socket unexpectedly connected")
	} else if resp == nil || resp.StatusCode != http.StatusUnauthorized {
		status := 0
		if resp != nil {
			status = resp.StatusCode
		}
		t.Fatalf("anonymous status = %d, want 401", status)
	}
	if conn, resp, err := dialHelpdeskEvents(t, httpServer.URL, cookies, "http://evil.example"); err == nil {
		conn.CloseNow()
		t.Fatal("cross-origin socket unexpectedly connected")
	} else if resp == nil || resp.StatusCode != http.StatusForbidden {
		status := 0
		if resp != nil {
			status = resp.StatusCode
		}
		t.Fatalf("cross-origin status = %d, want 403", status)
	}

	conn, _, err := dialHelpdeskEvents(t, httpServer.URL, cookies, "")
	if err != nil {
		t.Fatalf("dial events: %v", err)
	}
	defer conn.CloseNow()
	time.Sleep(80 * time.Millisecond)

	baseTicket := ticketchat.Ticket{ID: ticket.ID, CompanyGUID: ticket.CompanyGUID, CreatedBy: "customer"}
	// An internal note, another company's ticket and another customer's ticket
	// must all be skipped before the valid public frame arrives.
	ticketchat.Publish(bus, baseTicket, ticketchat.Comment{
		ID: 1, PublicID: "internal-secret", AuthorKind: "agent", Author: "operator",
		Body: "INTERNAL ONLY", IsInternal: true,
	})
	otherCompany := baseTicket
	otherCompany.CompanyGUID = "other-company"
	ticketchat.Publish(bus, otherCompany, ticketchat.Comment{
		ID: 2, PublicID: "other-company-msg", AuthorKind: "agent", Author: "operator", Body: "foreign company",
	})
	otherCustomer := baseTicket
	otherCustomer.CreatedBy = "customer2"
	ticketchat.Publish(bus, otherCustomer, ticketchat.Comment{
		ID: 3, PublicID: "other-customer-msg", AuthorKind: "agent", Author: "operator", Body: "foreign customer",
	})
	ticketchat.Publish(bus, baseTicket, ticketchat.Comment{
		ID: 4, PublicID: "valid-public", AuthorKind: "agent", Author: "operator", Body: "Support reply",
	})

	frame := readChatFrame(t, conn)
	if frame.Type != ticketchat.FrameType || frame.TicketID != ticket.ID || frame.Message.PublicID != "valid-public" {
		t.Fatalf("unexpected frame delivered to client: %+v", frame)
	}
	if frame.Message.IsInternal || frame.Message.AuthorKind != "agent" || frame.Message.Body != "Support reply" {
		t.Fatalf("frame message = %+v", frame.Message)
	}
	if frame.CompanyGUID != ticket.CompanyGUID || frame.CreatedBy != "customer" {
		t.Fatalf("frame scoping = %+v", frame)
	}

	// A reconnect uses the same session cookie and sees new events.
	conn.CloseNow()
	reconnected, _, err := dialHelpdeskEvents(t, httpServer.URL, cookies, "")
	if err != nil {
		t.Fatalf("reconnect: %v", err)
	}
	defer reconnected.CloseNow()
	time.Sleep(80 * time.Millisecond)
	ticketchat.Publish(bus, baseTicket, ticketchat.Comment{
		ID: 5, PublicID: "after-reconnect", AuthorKind: "agent", Author: "operator", Body: "Welcome back",
	})
	next := readChatFrame(t, reconnected)
	if next.Message.PublicID != "after-reconnect" {
		t.Fatalf("frame after reconnect = %+v", next)
	}
}

func TestHelpdeskCommentValidationRateLimitAndPublish(t *testing.T) {
	database := newTestDatabase(t)
	bus := events.NewBus()
	server := newTestServer(t, database, "acme", func(opts *Options) {
		opts.Events = bus
		opts.MessageLimit = 1
		opts.MessageWindow = time.Minute
	})
	sub := bus.Subscribe("")
	defer bus.Unsubscribe(sub)

	csrf, cookies := login(t, server, "customer", "pw-123456")
	ticket := createTicketViaAPI(t, server, cookies, csrf, "Validation")
	id := strconv.FormatInt(ticket.ID, 10)

	for _, tc := range []struct {
		body string
		want int
	}{
		{`{"body":""}`, http.StatusBadRequest},
		{`{"body":"bad\u0000text"}`, http.StatusBadRequest},
		{`{"body":"` + strings.Repeat("a", maxTicketComment+1) + `"}`, http.StatusBadRequest},
	} {
		res := doRequest(t, server, http.MethodPost, "/api/helpdesk/tickets/"+id+"/comments", tc.body, cookies, csrf, nil)
		if res.Code != tc.want {
			t.Fatalf("body %q => %d, want %d (%s)", tc.body[:min(20, len(tc.body))], res.Code, tc.want, res.Body.String())
		}
	}

	res := doRequest(t, server, http.MethodPost, "/api/helpdesk/tickets/"+id+"/comments", `{"body":"Hello support"}`, cookies, csrf, nil)
	if res.Code != http.StatusCreated {
		t.Fatalf("comment status = %d, body = %s", res.Code, res.Body.String())
	}
	if strings.Contains(res.Body.String(), "is_internal") {
		t.Fatalf("client comment contract leaked is_internal: %s", res.Body.String())
	}
	var created struct {
		Comment helpdeskComment `json:"comment"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if created.Comment.PublicID == "" || created.Comment.AuthorKind != "customer" || created.Comment.Author != "customer" {
		t.Fatalf("created comment = %+v", created.Comment)
	}

	// The bus also carries the ticket_created emission from createTicketViaAPI
	// (webhooks stage), so skip non-chat chatter until the public comment lands.
	verified := false
	busDeadline := time.After(2 * time.Second)
	for !verified {
		select {
		case evt := <-sub.Ch:
			if evt.Type != ticketchat.EventPublic {
				continue
			}
			if evt.Data["public_id"] != created.Comment.PublicID || evt.Data["body"] != "Hello support" {
				t.Fatalf("published event = %+v", evt)
			}
			verified = true
		case <-busDeadline:
			t.Fatal("client comment was not published to the bus")
		}
	}

	// The same session has used its budget; another session still may write.
	limited := doRequest(t, server, http.MethodPost, "/api/helpdesk/tickets/"+id+"/comments", `{"body":"Again"}`, cookies, csrf, nil)
	if limited.Code != http.StatusTooManyRequests {
		t.Fatalf("second message status = %d, want 429", limited.Code)
	}
	otherCSRF, otherCookies := login(t, server, "customer2", "pw-123456")
	otherTicket := createTicketViaAPI(t, server, otherCookies, otherCSRF, "Other session")
	otherRes := doRequest(t, server, http.MethodPost, "/api/helpdesk/tickets/"+strconv.FormatInt(otherTicket.ID, 10)+"/comments",
		`{"body":"Own budget"}`, otherCookies, otherCSRF, nil)
	if otherRes.Code != http.StatusCreated {
		t.Fatalf("other session comment = %d, want 201 (%s)", otherRes.Code, otherRes.Body.String())
	}
}

func TestHelpdeskChatClosedResolvedBlockAndHistoryAudit(t *testing.T) {
	database := newTestDatabase(t)
	server := newTestServer(t, database, "acme")
	csrf, cookies := login(t, server, "customer", "pw-123456")
	ticket := createTicketViaAPI(t, server, cookies, csrf, "Status rules")
	id := strconv.FormatInt(ticket.ID, 10)

	ok := doRequest(t, server, http.MethodPost, "/api/helpdesk/tickets/"+id+"/comments", `{"body":"Opening note"}`, cookies, csrf, nil)
	if ok.Code != http.StatusCreated {
		t.Fatalf("open comment = %d %s", ok.Code, ok.Body.String())
	}
	if _, err := database.MutatePanelTicket(ticket.ID, db.TicketMutation{Actor: "operator", Start: true}); err != nil {
		t.Fatalf("start: %v", err)
	}
	if _, err := database.MutatePanelTicket(ticket.ID, db.TicketMutation{
		Actor: "operator", Fields: map[string]*string{"status": ptrString("resolved")},
	}); err != nil {
		t.Fatalf("resolve: %v", err)
	}
	resolved := doRequest(t, server, http.MethodPost, "/api/helpdesk/tickets/"+id+"/comments", `{"body":"late"}`, cookies, csrf, nil)
	if resolved.Code != http.StatusConflict {
		t.Fatalf("resolved comment = %d, want 409", resolved.Code)
	}
	if _, err := database.MutatePanelTicket(ticket.ID, db.TicketMutation{
		Actor: "admin", Admin: true, Fields: map[string]*string{"status": ptrString("closed")},
	}); err != nil {
		t.Fatalf("close: %v", err)
	}
	closed := doRequest(t, server, http.MethodPost, "/api/helpdesk/tickets/"+id+"/comments", `{"body":"closed"}`, cookies, csrf, nil)
	if closed.Code != http.StatusConflict {
		t.Fatalf("closed comment = %d, want 409", closed.Code)
	}
	history, err := database.ListTicketHistory(ticket.ID)
	if err != nil {
		t.Fatal(err)
	}
	messageEvents := 0
	for _, entry := range history {
		if entry.Field == "message" {
			messageEvents++
		}
	}
	if messageEvents != 1 {
		t.Fatalf("history message rows = %d, want only the accepted message", messageEvents)
	}
}

func TestHelpdeskChatConcurrentMessagesUniquePublicIDs(t *testing.T) {
	database := newTestDatabase(t)
	server := newTestServer(t, database, "acme", func(opts *Options) {
		opts.MessageLimit = 100
	})
	csrf, cookies := login(t, server, "customer", "pw-123456")
	ticket := createTicketViaAPI(t, server, cookies, csrf, "Concurrent")
	id := strconv.FormatInt(ticket.ID, 10)

	const writers = 5
	var wg sync.WaitGroup
	statuses := make([]int, writers)
	bodies := make([]string, writers)
	for i := 0; i < writers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			res := doRequest(t, server, http.MethodPost, "/api/helpdesk/tickets/"+id+"/comments",
				`{"body":"message `+strconv.Itoa(i)+`"}`, cookies, csrf, nil)
			statuses[i] = res.Code
			bodies[i] = res.Body.String()
		}(i)
	}
	wg.Wait()
	for i, status := range statuses {
		if status != http.StatusCreated {
			t.Fatalf("writer %d status = %d, body = %s", i, status, bodies[i])
		}
	}
	detail := doRequest(t, server, http.MethodGet, "/api/helpdesk/tickets/"+id, "", cookies, "", nil)
	if detail.Code != http.StatusOK {
		t.Fatalf("detail = %d", detail.Code)
	}
	var payload struct {
		Comments []helpdeskComment `json:"comments"`
	}
	if err := json.Unmarshal(detail.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if len(payload.Comments) != writers {
		t.Fatalf("comments = %d, want %d", len(payload.Comments), writers)
	}
	seen := map[string]bool{}
	for _, comment := range payload.Comments {
		if comment.PublicID == "" {
			t.Fatalf("comment missing public_id: %+v", comment)
		}
		if seen[comment.PublicID] {
			t.Fatalf("duplicate public_id %q", comment.PublicID)
		}
		seen[comment.PublicID] = true
	}
}

func ptrString(v string) *string { return &v }
