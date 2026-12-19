package db

import (
	"path/filepath"
	"testing"
	"time"
)

func TestPanelTicketFilterCreatedByAndStats(t *testing.T) {
	database, err := OpenSQLite(filepath.Join(t.TempDir(), "tickets.db"))
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })
	if err := database.Migrate(); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	past := time.Now().UTC().Add(-time.Hour).Format(time.RFC3339)
	future := time.Now().UTC().Add(time.Hour).Format(time.RFC3339)
	assigned := "operator"
	seed := []*PanelTicket{
		{Title: "Portal open", Status: "open", Priority: "medium", Category: "general", CreatedBy: "alice", SLADueAt: &future},
		{Title: "Portal overdue", Status: "in_progress", Priority: "high", Category: "network", CreatedBy: "alice", SLADueAt: &past, AssignedTo: &assigned},
		{Title: "Operator ticket", Status: "open", Priority: "low", Category: "other", CreatedBy: "bob", SLADueAt: &future},
	}
	for _, ticket := range seed {
		if err := database.CreatePanelTicket(ticket); err != nil {
			t.Fatalf("create %q: %v", ticket.Title, err)
		}
	}

	aliceTickets, err := database.ListPanelTickets(PanelTicketFilter{CreatedBy: "alice"})
	if err != nil {
		t.Fatalf("list by creator: %v", err)
	}
	if len(aliceTickets) != 2 {
		t.Fatalf("alice tickets = %d, want 2", len(aliceTickets))
	}
	for _, ticket := range aliceTickets {
		if ticket.CreatedBy != "alice" {
			t.Fatalf("filter leaked ticket from %q", ticket.CreatedBy)
		}
	}

	stats, err := database.GetPanelTicketStats()
	if err != nil {
		t.Fatalf("stats: %v", err)
	}
	if stats["total"] != 3 || stats["open"] != 2 || stats["in_progress"] != 1 {
		t.Fatalf("status stats = %+v", stats)
	}
	if stats["unassigned"] != 2 {
		t.Fatalf("unassigned = %d, want 2", stats["unassigned"])
	}
	if stats["overdue"] != 1 {
		t.Fatalf("overdue = %d, want 1", stats["overdue"])
	}
}

func TestDefaultPanelTicketSLA(t *testing.T) {
	now := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	cases := map[string]string{
		"critical": "2026-03-01T16:00:00Z",
		"high":     "2026-03-01T20:00:00Z",
		"medium":   "2026-03-02T12:00:00Z",
		"low":      "2026-03-04T12:00:00Z",
		"unknown":  "2026-03-02T12:00:00Z",
	}
	for priority, want := range cases {
		if got := DefaultPanelTicketSLA(priority, now); got != want {
			t.Fatalf("SLA(%q) = %q, want %q", priority, got, want)
		}
	}
}
