package clientpanel

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/unitronix/betterdesk-server/db"
)

func createTicketViaAPI(t *testing.T, handler http.Handler, cookies []*http.Cookie, csrf string, title string) *db.PanelTicket {
	t.Helper()
	res := doRequest(t, handler, http.MethodPost, "/api/helpdesk/tickets",
		`{"title":"`+title+`","description":"Details here","category":"network"}`, cookies, csrf, nil)
	if res.Code != http.StatusCreated {
		t.Fatalf("create ticket status = %d, body = %s", res.Code, res.Body.String())
	}
	var payload struct {
		Success bool            `json:"success"`
		Ticket  *db.PanelTicket `json:"ticket"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode create response: %v", err)
	}
	if !payload.Success || payload.Ticket == nil || payload.Ticket.ID < 1 {
		t.Fatalf("unexpected create payload: %+v", payload)
	}
	return payload.Ticket
}

func TestTicketCreateDefaultsAndOwnership(t *testing.T) {
	database := newTestDatabase(t)
	fixedNow := time.Now().UTC().Add(time.Hour).Truncate(time.Second)
	server := newTestServer(t, database, "acme", func(opts *Options) {
		opts.Now = func() time.Time { return fixedNow }
	})

	csrf, cookies := login(t, server, "customer", "pw-123456")
	ticket := createTicketViaAPI(t, server, cookies, csrf, "VPN drops on reconnect")
	if ticket.Status != "open" || ticket.Priority != "medium" || ticket.Category != "network" {
		t.Fatalf("unexpected defaults: %+v", ticket)
	}
	if ticket.CreatedBy != "customer" {
		t.Fatalf("created_by = %q, want customer", ticket.CreatedBy)
	}
	wantSLA := fixedNow.Add(24 * time.Hour).UTC().Format(time.RFC3339)
	if ticket.SLADueAt == nil || *ticket.SLADueAt != wantSLA {
		t.Fatalf("default medium SLA = %v, want %s", ticket.SLADueAt, wantSLA)
	}

	// The owner sees it in the list.
	var listPayload struct {
		Tickets []*db.PanelTicket `json:"tickets"`
	}
	res := doRequest(t, server, http.MethodGet, "/api/helpdesk/tickets", "", cookies, "", nil)
	if res.Code != http.StatusOK {
		t.Fatalf("list status = %d", res.Code)
	}
	if err := json.Unmarshal(res.Body.Bytes(), &listPayload); err != nil {
		t.Fatalf("decode list: %v", err)
	}
	if len(listPayload.Tickets) != 1 || listPayload.Tickets[0].ID != ticket.ID {
		t.Fatalf("owner list = %+v", listPayload.Tickets)
	}

	// Status filter narrows results.
	res = doRequest(t, server, http.MethodGet, "/api/helpdesk/tickets?status=open", "", cookies, "", nil)
	if res.Code != http.StatusOK {
		t.Fatalf("filtered list status = %d", res.Code)
	}
	if err := json.Unmarshal(res.Body.Bytes(), &listPayload); err != nil {
		t.Fatalf("decode filtered list: %v", err)
	}
	if len(listPayload.Tickets) != 1 {
		t.Fatalf("status=open list = %d, want 1", len(listPayload.Tickets))
	}

	// Another helpdesk account of the same listener cannot see it.
	_, otherCookies := login(t, server, "customer2", "pw-123456")
	res = doRequest(t, server, http.MethodGet, "/api/helpdesk/tickets", "", otherCookies, "", nil)
	if res.Code != http.StatusOK {
		t.Fatalf("other list status = %d", res.Code)
	}
	if err := json.Unmarshal(res.Body.Bytes(), &listPayload); err != nil {
		t.Fatalf("decode other list: %v", err)
	}
	if len(listPayload.Tickets) != 0 {
		t.Fatalf("other customer saw tickets: %+v", listPayload.Tickets)
	}
	id := strconv.FormatInt(ticket.ID, 10)
	foreign := doRequest(t, server, http.MethodGet, "/api/helpdesk/tickets/"+id, "", otherCookies, "", nil)
	missing := doRequest(t, server, http.MethodGet, "/api/helpdesk/tickets/999999", "", otherCookies, "", nil)
	if foreign.Code != http.StatusNotFound || missing.Code != http.StatusNotFound || foreign.Body.String() != missing.Body.String() {
		t.Fatalf("foreign/missing responses differ: %d %q vs %d %q", foreign.Code, foreign.Body.String(), missing.Code, missing.Body.String())
	}

	// Owner detail includes the ticket.
	own := doRequest(t, server, http.MethodGet, "/api/helpdesk/tickets/"+id, "", cookies, "", nil)
	if own.Code != http.StatusOK {
		t.Fatalf("own detail status = %d, body = %s", own.Code, own.Body.String())
	}
}

func TestTicketCreateValidationAndCSRF(t *testing.T) {
	database := newTestDatabase(t)
	server := newTestServer(t, database, "acme")
	csrf, cookies := login(t, server, "customer", "pw-123456")

	cases := []struct {
		body string
		want int
	}{
		{`{"title":"","description":"x"}`, http.StatusBadRequest},
		{`{"title":"Valid","category":"nope"}`, http.StatusBadRequest},
		{`{"title":"Valid","description":"x","category":"general"} extra`, http.StatusBadRequest},
	}
	for _, tc := range cases {
		res := doRequest(t, server, http.MethodPost, "/api/helpdesk/tickets", tc.body, cookies, csrf, nil)
		if res.Code != tc.want {
			t.Fatalf("body %q: status = %d, want %d", tc.body, res.Code, tc.want)
		}
	}

	noCSRF := doRequest(t, server, http.MethodPost, "/api/helpdesk/tickets",
		`{"title":"No token"}`, cookies, "", nil)
	if noCSRF.Code != http.StatusForbidden {
		t.Fatalf("missing CSRF status = %d", noCSRF.Code)
	}
	crossOrigin := doRequest(t, server, http.MethodPost, "/api/helpdesk/tickets",
		`{"title":"Evil"}`, cookies, csrf, map[string]string{"Origin": "https://evil.example"})
	if crossOrigin.Code != http.StatusForbidden {
		t.Fatalf("cross-origin status = %d", crossOrigin.Code)
	}
	anonymous := doRequest(t, server, http.MethodPost, "/api/helpdesk/tickets",
		`{"title":"Anon"}`, nil, csrf, nil)
	if anonymous.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous create status = %d", anonymous.Code)
	}
}

func TestTicketCommentsHideInternalNotes(t *testing.T) {
	database := newTestDatabase(t)
	server := newTestServer(t, database, "acme")
	csrf, cookies := login(t, server, "customer", "pw-123456")
	ticket := createTicketViaAPI(t, server, cookies, csrf, "Swap keyboard")
	id := strconv.FormatInt(ticket.ID, 10)

	reply := doRequest(t, server, http.MethodPost, "/api/helpdesk/tickets/"+id+"/comments",
		`{"body":"Any update?"}`, cookies, csrf, nil)
	if reply.Code != http.StatusCreated {
		t.Fatalf("comment status = %d, body = %s", reply.Code, reply.Body.String())
	}

	// Support writes a public answer and an internal note straight into the store.
	if err := database.CreatePanelTicketComment(&db.PanelTicketComment{
		TicketID: ticket.ID, Author: "operator", Body: "We are shipping a replacement.",
	}); err != nil {
		t.Fatalf("create public comment: %v", err)
	}
	if err := database.CreatePanelTicketComment(&db.PanelTicketComment{
		TicketID: ticket.ID, Author: "operator", Body: "INTERNAL: customer seems confused",
		IsInternal: true,
	}); err != nil {
		t.Fatalf("create internal comment: %v", err)
	}

	detail := doRequest(t, server, http.MethodGet, "/api/helpdesk/tickets/"+id, "", cookies, "", nil)
	if detail.Code != http.StatusOK {
		t.Fatalf("detail status = %d", detail.Code)
	}
	var payload struct {
		Comments []helpdeskComment `json:"comments"`
	}
	if err := json.Unmarshal(detail.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode detail: %v", err)
	}
	if len(payload.Comments) != 2 {
		t.Fatalf("public comments = %d, want 2: %+v", len(payload.Comments), payload.Comments)
	}
	for _, comment := range payload.Comments {
		if comment.Body == "INTERNAL: customer seems confused" {
			t.Fatal("internal note leaked to the customer panel")
		}
	}

	// Another customer cannot post to someone else's ticket.
	otherCSRF, otherCookies := login(t, server, "customer2", "pw-123456")
	foreign := doRequest(t, server, http.MethodPost, "/api/helpdesk/tickets/"+id+"/comments",
		`{"body":"hijack"}`, otherCookies, otherCSRF, nil)
	if foreign.Code != http.StatusNotFound {
		t.Fatalf("foreign comment status = %d", foreign.Code)
	}
}

func TestHelpdeskPagesRenderShell(t *testing.T) {
	database := newTestDatabase(t)
	server := newTestServer(t, database, "acme")
	_, cookies := login(t, server, "customer", "pw-123456")

	pages := []struct {
		path   string
		marker string
	}{
		{"/", `data-page="overview"`},
		{"/tickets", `data-page="tickets"`},
		{"/tickets/new", `data-page="ticket-new"`},
		{"/tickets/42", `data-ticket-id="42"`},
	}
	for _, tc := range pages {
		res := doRequest(t, server, http.MethodGet, tc.path, "", cookies, "", nil)
		if res.Code != http.StatusOK {
			t.Fatalf("%s status = %d", tc.path, res.Code)
		}
		body := res.Body.String()
		if !strings.Contains(body, tc.marker) || !strings.Contains(body, `href="/tickets"`) {
			t.Fatalf("%s missing shell marker %q", tc.path, tc.marker)
		}
	}
	if res := doRequest(t, server, http.MethodGet, "/tickets/new", "", nil, "", nil); res.Code != http.StatusSeeOther {
		t.Fatalf("anonymous new ticket page status = %d", res.Code)
	}
}

func TestTicketCustomerViewHidesOperatorWorkflowState(t *testing.T) {
	database := newTestDatabase(t)
	server := newTestServer(t, database, "acme")
	csrf, cookies := login(t, server, "customer", "pw-123456")
	ticket := createTicketViaAPI(t, server, cookies, csrf, "Monitor flicker")
	id := strconv.FormatInt(ticket.ID, 10)

	if _, err := database.MutatePanelTicket(ticket.ID, db.TicketMutation{
		Actor: "operator", Start: true, Helper: "assistant",
		Fields: map[string]*string{"verification": sp("confirmed")},
	}); err != nil {
		t.Fatalf("start workflow: %v", err)
	}

	detail := doRequest(t, server, http.MethodGet, "/api/helpdesk/tickets/"+id, "", cookies, "", nil)
	if detail.Code != http.StatusOK {
		t.Fatalf("detail status = %d", detail.Code)
	}
	var payload struct {
		Ticket map[string]any `json:"ticket"`
	}
	if err := json.Unmarshal(detail.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"verification", "verified_by", "work_started_at"} {
		if value, present := payload.Ticket[field]; present && value != "" && value != nil {
			t.Fatalf("operator field %q leaked to customer: %v", field, value)
		}
	}
	if helpers, ok := payload.Ticket["helpers"].([]any); ok && len(helpers) != 0 {
		t.Fatalf("helper roster leaked: %v", helpers)
	}
	if ms, ok := payload.Ticket["handling_ms"].(float64); ok && ms != 0 {
		t.Fatalf("handling time leaked: %v", ms)
	}

	// Closing the ticket stops the customer thread through the shared workflow.
	if _, err := database.MutatePanelTicket(ticket.ID, db.TicketMutation{
		Actor: "operator", Fields: map[string]*string{"status": sp("resolved")},
	}); err != nil {
		t.Fatalf("resolve: %v", err)
	}
	late := doRequest(t, server, http.MethodPost, "/api/helpdesk/tickets/"+id+"/comments",
		`{"body":"still broken"}`, cookies, csrf, nil)
	if late.Code != http.StatusConflict {
		t.Fatalf("comment on resolved ticket = %d, want 409", late.Code)
	}
}

func sp(value string) *string { return &value }
