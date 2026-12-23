package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/unitronix/betterdesk-server/db"
)

// TestTicketsActivityAPI serves the aggregated feed over the panel route:
// seeded ticket + workflow mutation + comments (public and internal).
func TestTicketsActivityAPI(t *testing.T) {
	srv := webhookTestServer(t)
	store, ok := srv.db.(db.PanelTicketStore)
	if !ok {
		t.Fatal("panel ticket store unavailable")
	}
	ticket := &db.PanelTicket{Title: "Activity probe", Description: "d", Status: "open", Priority: "low", Category: "other", CreatedBy: "cust", CompanyGUID: "comp-a"}
	if err := store.CreatePanelTicket(ticket); err != nil {
		t.Fatal(err)
	}
	mutator, ok := srv.db.(db.TicketWorkflowStore)
	if !ok {
		t.Fatal("workflow store unavailable")
	}
	status := "in_progress"
	if _, err := mutator.MutatePanelTicket(ticket.ID, db.TicketMutation{Actor: "op", Admin: true, Fields: map[string]*string{"status": &status}, Now: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
	if err := store.CreatePanelTicketComment(&db.PanelTicketComment{TicketID: ticket.ID, Author: "op", Body: "visible", CompanyGUID: "comp-a"}); err != nil {
		t.Fatal(err)
	}
	if err := store.CreatePanelTicketComment(&db.PanelTicketComment{TicketID: ticket.ID, Author: "op", Body: "secret note", IsInternal: true, CompanyGUID: "comp-a"}); err != nil {
		t.Fatal(err)
	}

	do := func(target string) (int, map[string]any) {
		rec := httptest.NewRecorder()
		srv.handleTicketsActivity(rec, httptest.NewRequest(http.MethodGet, target, nil))
		var out map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return rec.Code, out
	}

	// Bad since is rejected.
	if code, _ := do("/api/panel/tickets/activity?since=not-a-time"); code != http.StatusBadRequest {
		t.Fatalf("bad since = %d", code)
	}

	code, body := do("/api/panel/tickets/activity")
	if code != http.StatusOK {
		t.Fatalf("list = %d %#v", code, body)
	}
	rows := body["activity"].([]any)
	if len(rows) < 2 {
		t.Fatalf("rows = %d, want changes + public comment", len(rows))
	}
	for _, raw := range rows {
		row := raw.(map[string]any)
		if row["body"] == "secret note" {
			t.Fatal("internal note leaked through the activity API")
		}
	}
	// Future window is empty; company filter and limit clamp behave.
	if code, body := do("/api/panel/tickets/activity?since=" + time.Now().UTC().Add(time.Hour).Format(time.RFC3339)); code != http.StatusOK || len(body["activity"].([]any)) != 0 {
		t.Fatalf("future since = %d %#v", code, body)
	}
	if _, body := do("/api/panel/tickets/activity?company_guid=comp-b"); len(body["activity"].([]any)) != 0 {
		t.Fatalf("cross-company rows: %#v", body)
	}
	if _, body := do("/api/panel/tickets/activity?limit=1"); len(body["activity"].([]any)) != 1 {
		t.Fatalf("limit=1 rows: %#v", body)
	}
}
