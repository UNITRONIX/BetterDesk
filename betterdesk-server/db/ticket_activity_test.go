package db

import (
	"testing"
	"time"
)

func TestTicketActivitySQLite(t *testing.T) {
	database := webhookTestDB(t)
	status := "in_progress"
	ticketA := &PanelTicket{Title: "Printer offline", Description: "d", Status: "open", Priority: "medium", Category: "hardware", CreatedBy: "cust-a", CompanyGUID: "comp-a"}
	if err := database.CreatePanelTicket(ticketA); err != nil {
		t.Fatal(err)
	}
	ticketB := &PanelTicket{Title: "VPN access", Description: "d", Status: "open", Priority: "low", Category: "network", CreatedBy: "cust-b", CompanyGUID: "comp-b"}
	if err := database.CreatePanelTicket(ticketB); err != nil {
		t.Fatal(err)
	}
	if _, err := database.MutatePanelTicket(ticketA.ID, TicketMutation{Actor: "op-1", Admin: true, Fields: map[string]*string{"status": &status}, Now: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
	if err := database.CreatePanelTicketComment(&PanelTicketComment{TicketID: ticketA.ID, Author: "op-1", Body: "public update", IsInternal: false, CompanyGUID: "comp-a"}); err != nil {
		t.Fatal(err)
	}
	if err := database.CreatePanelTicketComment(&PanelTicketComment{TicketID: ticketA.ID, Author: "op-1", Body: "internal note", IsInternal: true, CompanyGUID: "comp-a"}); err != nil {
		t.Fatal(err)
	}
	if err := database.CreatePanelTicketComment(&PanelTicketComment{TicketID: ticketB.ID, Author: "op-2", Body: "other company", IsInternal: false, CompanyGUID: "comp-b"}); err != nil {
		t.Fatal(err)
	}

	rows, err := database.ListTicketActivity(time.Now().UTC().Add(-time.Hour), "", 50)
	if err != nil {
		t.Fatal(err)
	}
	kinds := map[string]int{}
	for _, row := range rows {
		if row.Body == "internal note" {
			t.Fatal("internal comment leaked into activity feed")
		}
		if row.CreatedAt == "" {
			t.Fatalf("activity row without timestamp: %+v", row)
		}
		kinds[row.Kind]++
	}
	if kinds["change"] < 1 || kinds["comment"] != 2 {
		t.Fatalf("activity kinds = %+v, want >=1 change + 2 public comments (%+v)", kinds, rows)
	}

	unscoped := len(rows)
	rows, err = database.ListTicketActivity(time.Now().UTC().Add(-time.Hour), "comp-a", 50)
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		if row.CompanyGUID != "comp-a" {
			t.Fatalf("scope leak: %+v", row)
		}
	}
	if len(rows) >= unscoped || len(rows) < 2 {
		t.Fatalf("comp-a rows = %d, want a proper subset with the change + public comment (unscoped %d)", len(rows), unscoped)
	}

	rows, err = database.ListTicketActivity(time.Now().UTC().Add(time.Hour), "", 50)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 0 {
		t.Fatalf("future since returned %d rows", len(rows))
	}
}
