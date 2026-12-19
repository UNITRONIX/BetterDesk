package db

import (
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func newWorkflowTicket(t *testing.T, database *SQLiteDB, title string) *PanelTicket {
	t.Helper()
	ticket := &PanelTicket{
		Title: title, Description: "body", Status: "open", Priority: "medium",
		Category: "general", CreatedBy: "customer-1", CompanyGUID: "company-1",
	}
	if err := database.CreatePanelTicket(ticket); err != nil {
		t.Fatalf("create ticket: %v", err)
	}
	return ticket
}

func TestTicketWorkflowStartFinishTime(t *testing.T) {
	path := filepath.Join(t.TempDir(), "workflow.db")
	database, err := OpenSQLite(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := database.Migrate(); err != nil {
		t.Fatal(err)
	}
	ticket := newWorkflowTicket(t, database, "VPN drops")

	base := time.Now().UTC()
	started, err := database.MutatePanelTicket(ticket.ID, TicketMutation{Actor: "lead-a", Start: true, Now: base})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	if started.Lead != "lead-a" || started.Status != "in_progress" || started.WorkStartedAt == "" {
		t.Fatalf("start result = %+v", started)
	}
	if started.AssignedTo == nil || *started.AssignedTo != "lead-a" {
		t.Fatalf("start did not self-assign: %+v", started.AssignedTo)
	}

	finished, err := database.MutatePanelTicket(ticket.ID, TicketMutation{
		Actor: "lead-a", Now: base.Add(90 * time.Second),
		Fields: map[string]*string{"status": ptr("resolved")},
	})
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if finished.HandlingMS < 89_000 || finished.HandlingMS > 91_000 {
		t.Fatalf("handling_ms = %d, want ~90000", finished.HandlingMS)
	}
	if finished.WorkStartedAt != "" {
		t.Fatalf("resolve must close the open interval, got %q", finished.WorkStartedAt)
	}
	if finished.ResolvedAt == nil {
		t.Fatalf("resolve must stamp resolved_at")
	}

	reopened, err := database.MutatePanelTicket(ticket.ID, TicketMutation{
		Actor: "lead-a", Now: base.Add(120 * time.Second),
		Fields: map[string]*string{"status": ptr("in_progress")},
	})
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	if reopened.ResolvedAt != nil || reopened.WorkStartedAt == "" {
		t.Fatalf("reopen result = %+v", reopened)
	}
	closed, err := database.MutatePanelTicket(ticket.ID, TicketMutation{
		Actor: "lead-a", Now: base.Add(180 * time.Second),
		Fields: map[string]*string{"status": ptr("closed")},
	})
	if err != nil {
		t.Fatalf("close: %v", err)
	}
	if closed.HandlingMS < 149_000 || closed.HandlingMS > 151_000 {
		t.Fatalf("handling_ms after two intervals = %d, want ~150000", closed.HandlingMS)
	}

	// Simulate a server restart: a fresh handle must see the persisted counter.
	if err := database.Close(); err != nil {
		t.Fatal(err)
	}
	reopenedDB, err := OpenSQLite(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = reopenedDB.Close() }()
	if err := reopenedDB.Migrate(); err != nil {
		t.Fatal(err)
	}
	reloaded, err := reopenedDB.GetPanelTicket(ticket.ID)
	if err != nil || reloaded == nil {
		t.Fatalf("reload: %v %+v", err, reloaded)
	}
	if reloaded.Lead != "lead-a" || reloaded.HandlingMS != closed.HandlingMS {
		t.Fatalf("workflow state lost across restart: %+v", reloaded)
	}
	if elapsed := reloaded.ElapsedMS(base.Add(3 * time.Hour)); elapsed != closed.HandlingMS {
		t.Fatalf("closed ticket elapsed = %d, want frozen %d", elapsed, closed.HandlingMS)
	}
}

func TestTicketWorkflowConcurrentTakeover(t *testing.T) {
	database, err := OpenSQLite(filepath.Join(t.TempDir(), "race.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = database.Close() }()
	if err := database.Migrate(); err != nil {
		t.Fatal(err)
	}
	ticket := newWorkflowTicket(t, database, "Race for the lead")

	const racers = 8
	var wg sync.WaitGroup
	results := make([]error, racers)
	won := make([]string, racers)
	for i := 0; i < racers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			actor := "op-" + string(rune('a'+i))
			won[i] = actor
			_, err := database.MutatePanelTicket(ticket.ID, TicketMutation{Actor: actor, Start: true, Now: time.Now()})
			results[i] = err
		}(i)
	}
	wg.Wait()

	successes := 0
	for i, err := range results {
		switch {
		case err == nil:
			successes++
			if err := ensureLead(t, database, ticket.ID, won[i]); err != nil {
				t.Fatal(err)
			}
		case errors.Is(err, ErrTicketConflict):
		default:
			t.Fatalf("racer %d got %v, want nil or conflict", i, err)
		}
	}
	if successes != 1 {
		t.Fatalf("exactly one takeover must win, got %d", successes)
	}
	stored, err := database.GetPanelTicket(ticket.ID)
	if err != nil || stored == nil {
		t.Fatal(err)
	}
	if stored.Lead == "" {
		t.Fatalf("winner did not persist the lead: %+v", stored)
	}
	if stored.Status != "in_progress" {
		t.Fatalf("status after takeover = %q", stored.Status)
	}
}

func ensureLead(t *testing.T, database *SQLiteDB, id int64, actor string) error {
	t.Helper()
	stored, err := database.GetPanelTicket(id)
	if err != nil {
		return err
	}
	if stored.Lead != actor {
		t.Fatalf("lead = %q, want the winner %q", stored.Lead, actor)
	}
	return nil
}

func TestTicketWorkflowAssignmentKeepsLead(t *testing.T) {
	database, err := OpenSQLite(filepath.Join(t.TempDir(), "assign.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = database.Close() }()
	if err := database.Migrate(); err != nil {
		t.Fatal(err)
	}
	ticket := newWorkflowTicket(t, database, "Redirect issue")
	if _, err := database.MutatePanelTicket(ticket.ID, TicketMutation{Actor: "lead-a", Start: true, Now: time.Now()}); err != nil {
		t.Fatal(err)
	}

	reassigned, err := database.MutatePanelTicket(ticket.ID, TicketMutation{
		Actor: "root", Admin: true,
		Fields: map[string]*string{"assigned_to": ptr("helper-b")},
	})
	if err != nil {
		t.Fatalf("admin reassignment: %v", err)
	}
	if reassigned.Lead != "lead-a" {
		t.Fatalf("assignment must not change the lead: %+v", reassigned)
	}
	if reassigned.AssignedTo == nil || *reassigned.AssignedTo != "helper-b" {
		t.Fatalf("assigned_to = %v", reassigned.AssignedTo)
	}
	if !containsTicketStr(reassigned.Helpers, "helper-b") {
		t.Fatalf("helpers = %v, want helper-b", reassigned.Helpers)
	}

	removed, err := database.MutatePanelTicket(ticket.ID, TicketMutation{
		Actor: "lead-a", Helper: "helper-b", RemoveHelper: true,
	})
	if err != nil {
		t.Fatalf("lead removes helper: %v", err)
	}
	if containsTicketStr(removed.Helpers, "helper-b") {
		t.Fatalf("helper not removed: %v", removed.Helpers)
	}
	if removed.Lead != "lead-a" {
		t.Fatalf("helper removal changed the lead: %+v", removed)
	}

	stranger, err := database.MutatePanelTicket(ticket.ID, TicketMutation{Actor: "outsider", Helper: "helper-c"})
	if !errors.Is(err, ErrTicketForbidden) || stranger != nil {
		t.Fatalf("non-admin non-lead helper change: %v", err)
	}
}

func TestTicketWorkflowVerificationIndependentOfStatus(t *testing.T) {
	database, err := OpenSQLite(filepath.Join(t.TempDir(), "verify.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = database.Close() }()
	if err := database.Migrate(); err != nil {
		t.Fatal(err)
	}
	ticket := newWorkflowTicket(t, database, "Unreproducible crash")
	if _, err := database.MutatePanelTicket(ticket.ID, TicketMutation{Actor: "lead-a", Start: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := database.MutatePanelTicket(ticket.ID, TicketMutation{
		Actor: "lead-a", Fields: map[string]*string{"status": ptr("resolved")},
	}); err != nil {
		t.Fatal(err)
	}
	verified, err := database.MutatePanelTicket(ticket.ID, TicketMutation{
		Actor: "writer-b", Admin: true,
		Fields: map[string]*string{"verification": ptr("not_reproduced")},
	})
	if err != nil {
		t.Fatalf("verify after resolve: %v", err)
	}
	if verified.Verification != "not_reproduced" || verified.Status != "resolved" {
		t.Fatalf("verification leaked into status handling: %+v", verified)
	}
	if verified.VerifiedBy != "writer-b" || verified.VerifiedAt == "" {
		t.Fatalf("verifier not recorded: %+v", verified)
	}
}

func TestTicketWorkflowCommentPrivacy(t *testing.T) {
	database, err := OpenSQLite(filepath.Join(t.TempDir(), "comments.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = database.Close() }()
	if err := database.Migrate(); err != nil {
		t.Fatal(err)
	}
	ticket := newWorkflowTicket(t, database, "Mailbox full")

	own, err := database.MutatePanelTicket(ticket.ID, TicketMutation{
		Actor: "customer-1",
		Comment: &PanelTicketComment{
			AuthorKind: "customer", CompanyGUID: "company-1", Body: "Still broken.",
		},
	})
	if err != nil || own == nil {
		t.Fatalf("customer comment: %v", err)
	}
	if _, err := database.MutatePanelTicket(ticket.ID, TicketMutation{
		Actor:   "customer-2",
		Comment: &PanelTicketComment{AuthorKind: "customer", CompanyGUID: "company-1", Body: "mine?"},
	}); !errors.Is(err, ErrTicketForbidden) {
		t.Fatalf("foreign customer comment: %v", err)
	}
	if _, err := database.MutatePanelTicket(ticket.ID, TicketMutation{
		Actor:   "customer-1",
		Comment: &PanelTicketComment{AuthorKind: "customer", CompanyGUID: "company-1", Body: "sneaky", IsInternal: true},
	}); !errors.Is(err, ErrTicketForbidden) {
		t.Fatalf("customer cannot file internal notes: %v", err)
	}
	if _, err := database.MutatePanelTicket(ticket.ID, TicketMutation{
		Actor:   "outsider",
		Comment: &PanelTicketComment{AuthorKind: "agent", Body: "not participating"},
	}); !errors.Is(err, ErrTicketForbidden) {
		t.Fatalf("non-participant agent comment: %v", err)
	}

	if _, err := database.MutatePanelTicket(ticket.ID, TicketMutation{Actor: "lead-a", Start: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := database.MutatePanelTicket(ticket.ID, TicketMutation{
		Actor: "lead-a", Helper: "helper-b",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := database.MutatePanelTicket(ticket.ID, TicketMutation{
		Actor:   "helper-b",
		Comment: &PanelTicketComment{AuthorKind: "agent", Body: "internal note", IsInternal: true},
	}); err != nil {
		t.Fatalf("helper agent comment: %v", err)
	}
	comments, err := database.ListPanelTicketComments(ticket.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(comments) != 2 {
		t.Fatalf("comments = %d, want the two real ones only", len(comments))
	}
	for _, comment := range comments {
		if comment.AuthorKind == "system" {
			t.Fatalf("workflow must not pollute the thread: %+v", comment)
		}
	}

	finished, err := database.MutatePanelTicket(ticket.ID, TicketMutation{
		Actor: "lead-a", Fields: map[string]*string{"status": ptr("resolved")},
	})
	if err != nil || finished == nil {
		t.Fatal(err)
	}
	if _, err := database.MutatePanelTicket(ticket.ID, TicketMutation{
		Actor:   "customer-1",
		Comment: &PanelTicketComment{AuthorKind: "customer", CompanyGUID: "company-1", Body: "late"},
	}); !errors.Is(err, ErrTicketConflict) {
		t.Fatalf("comment on resolved ticket: %v", err)
	}
}

func TestTicketWorkflowClosedIsImmutable(t *testing.T) {
	database, err := OpenSQLite(filepath.Join(t.TempDir(), "closed.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = database.Close() }()
	if err := database.Migrate(); err != nil {
		t.Fatal(err)
	}
	ticket := newWorkflowTicket(t, database, "Archive me")
	if _, err := database.MutatePanelTicket(ticket.ID, TicketMutation{Actor: "lead-a", Start: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := database.MutatePanelTicket(ticket.ID, TicketMutation{
		Actor: "lead-a", Fields: map[string]*string{"status": ptr("closed")},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := database.MutatePanelTicket(ticket.ID, TicketMutation{Actor: "lead-a", Start: true}); !errors.Is(err, ErrTicketConflict) {
		t.Fatalf("restart on closed ticket: %v", err)
	}
	if _, err := database.MutatePanelTicket(ticket.ID, TicketMutation{Actor: "lead-a", Helper: "x"}); !errors.Is(err, ErrTicketConflict) {
		t.Fatalf("helper change on closed ticket: %v", err)
	}
	if _, err := database.MutatePanelTicket(ticket.ID, TicketMutation{
		Actor: "root", Admin: true,
		Fields: map[string]*string{"status": ptr("open")},
	}); err != nil {
		t.Fatalf("admin reopen to open: %v", err)
	}
	if _, err := database.MutatePanelTicket(ticket.ID, TicketMutation{
		Actor: "root", Admin: true,
		Fields: map[string]*string{"status": ptr("in_progress")},
	}); !errors.Is(err, ErrTicketConflict) {
		t.Fatalf("direct closed->in_progress takeover must require start: %v", err)
	}

	history, err := database.ListTicketHistory(ticket.ID)
	if err != nil {
		t.Fatalf("history: %v", err)
	}
	seen := map[string]bool{}
	for _, row := range history {
		seen[row.Field] = true
	}
	for _, field := range []string{"lead", "status"} {
		if !seen[field] {
			t.Fatalf("history missing %q changes: %+v", field, history)
		}
	}
}

func ptr(value string) *string { return &value }

func containsTicketStr(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

func TestTicketChatMessagesFeedHistoryAndRespectStatus(t *testing.T) {
	database, err := OpenSQLite(filepath.Join(t.TempDir(), "chatworkflow.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = database.Close() }()
	if err := database.Migrate(); err != nil {
		t.Fatal(err)
	}
	ticket := newWorkflowTicket(t, database, "Chat audit")

	// A customer message on an open ticket is allowed and audited.
	if _, err := database.MutatePanelTicket(ticket.ID, TicketMutation{
		Actor: "customer-1",
		Comment: &PanelTicketComment{
			AuthorKind: "customer", CompanyGUID: "company-1", Body: "Hello from customer",
		},
		Now: time.Now().UTC(),
	}); err != nil {
		t.Fatalf("customer open comment: %v", err)
	}
	if _, err := database.MutatePanelTicket(ticket.ID, TicketMutation{Actor: "lead-a", Start: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := database.MutatePanelTicket(ticket.ID, TicketMutation{
		Actor: "lead-a",
		Comment: &PanelTicketComment{
			AuthorKind: "agent", Body: "internal triage", IsInternal: true,
		},
	}); err != nil {
		t.Fatalf("internal note: %v", err)
	}
	if _, err := database.MutatePanelTicket(ticket.ID, TicketMutation{
		Actor: "lead-a",
		Comment: &PanelTicketComment{AuthorKind: "agent", Body: "public answer"},
	}); err != nil {
		t.Fatalf("agent public comment: %v", err)
	}

	history, err := database.ListTicketHistory(ticket.ID)
	if err != nil {
		t.Fatal(err)
	}
	fields := map[string]int{}
	var notePublicID string
	for _, row := range history {
		fields[row.Field]++
		if row.Field == "internal_note" {
			notePublicID = row.NewValue
		}
	}
	if fields["message"] != 2 || fields["internal_note"] != 1 {
		t.Fatalf("history message fields = %+v", fields)
	}
	comments, err := database.ListPanelTicketComments(ticket.ID)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, comment := range comments {
		if comment.IsInternal && comment.PublicID == notePublicID {
			found = true
		}
	}
	if !found {
		t.Fatalf("internal note history does not point at the stored comment: %q", notePublicID)
	}

	// Resolved and closed block every writer.
	if _, err := database.MutatePanelTicket(ticket.ID, TicketMutation{
		Actor: "lead-a", Fields: map[string]*string{"status": ptr("resolved")},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := database.MutatePanelTicket(ticket.ID, TicketMutation{
		Actor: "lead-a",
		Comment: &PanelTicketComment{AuthorKind: "agent", Body: "late"},
	}); !errors.Is(err, ErrTicketConflict) {
		t.Fatalf("comment on resolved = %v, want conflict", err)
	}
	if _, err := database.MutatePanelTicket(ticket.ID, TicketMutation{
		Actor: "root", Admin: true, Fields: map[string]*string{"status": ptr("closed")},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := database.MutatePanelTicket(ticket.ID, TicketMutation{
		Actor: "customer-1",
		Comment: &PanelTicketComment{AuthorKind: "customer", CompanyGUID: "company-1", Body: "closed?"},
	}); !errors.Is(err, ErrTicketConflict) {
		t.Fatalf("comment on closed = %v, want conflict", err)
	}
}

func TestTicketChatConcurrentMessagesUniquePublicID(t *testing.T) {
	database, err := OpenSQLite(filepath.Join(t.TempDir(), "chatrace.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = database.Close() }()
	if err := database.Migrate(); err != nil {
		t.Fatal(err)
	}
	ticket := newWorkflowTicket(t, database, "Concurrent chat")
	if _, err := database.MutatePanelTicket(ticket.ID, TicketMutation{Actor: "lead-a", Start: true}); err != nil {
		t.Fatal(err)
	}

	const writers = 6
	var wg sync.WaitGroup
	errs := make([]error, writers)
	for i := 0; i < writers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, errs[i] = database.MutatePanelTicket(ticket.ID, TicketMutation{
				Actor:   "lead-a",
				Comment: &PanelTicketComment{AuthorKind: "agent", Body: "message"},
			})
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("writer %d: %v", i, err)
		}
	}
	comments, err := database.ListPanelTicketComments(ticket.ID)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, comment := range comments {
		if comment.PublicID == "" {
			t.Fatalf("comment without public_id: %+v", comment)
		}
		if seen[comment.PublicID] {
			t.Fatalf("duplicate public_id %q", comment.PublicID)
		}
		seen[comment.PublicID] = true
	}
	if len(comments) != writers {
		t.Fatalf("comments = %d, want %d", len(comments), writers)
	}
}
