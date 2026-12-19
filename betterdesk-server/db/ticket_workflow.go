package db

import (
	"encoding/json"
	"errors"
	"sort"
	"time"

	"github.com/google/uuid"
)

var (
	ErrTicketNotFound  = errors.New("ticket not found")
	ErrTicketConflict  = errors.New("ticket workflow conflict")
	ErrTicketForbidden = errors.New("ticket participation required")
)

var ticketWorkflowColumns = []struct{ name, definition string }{
	{"lead", "TEXT NOT NULL DEFAULT ''"},
	{"started_at", "TEXT NOT NULL DEFAULT ''"},
	{"work_started_at", "TEXT NOT NULL DEFAULT ''"},
	{"handling_ms", "BIGINT NOT NULL DEFAULT 0"},
	{"verification", "TEXT NOT NULL DEFAULT 'unverified'"},
	{"verified_by", "TEXT NOT NULL DEFAULT ''"},
	{"verified_at", "TEXT NOT NULL DEFAULT ''"},
	{"helpers", "TEXT NOT NULL DEFAULT '[]'"},
}

const ticketHistoryDDL = `CREATE TABLE IF NOT EXISTS ticket_history (
 public_id TEXT PRIMARY KEY,
 ticket_id BIGINT NOT NULL REFERENCES tickets(id) ON DELETE CASCADE,
 actor TEXT NOT NULL,
 field TEXT NOT NULL,
 old_value TEXT NOT NULL,
 new_value TEXT NOT NULL,
 created_at TEXT NOT NULL
)`

type TicketHistory struct {
	PublicID  string `json:"public_id"`
	TicketID  int64  `json:"ticket_id"`
	Actor     string `json:"actor"`
	Field     string `json:"field"`
	OldValue  string `json:"old_value"`
	NewValue  string `json:"new_value"`
	CreatedAt string `json:"created_at"`
}

type TicketMutation struct {
	Actor        string
	Admin        bool
	Start        bool
	Fields       map[string]*string
	Helper       string
	RemoveHelper bool
	Comment      *PanelTicketComment
	Now          time.Time
}

type TicketWorkflowStore interface {
	MutatePanelTicket(id int64, mutation TicketMutation) (*PanelTicket, error)
	ListTicketHistory(id int64) ([]*TicketHistory, error)
}

type ticketTransaction struct {
	row  func(string, ...any) panelTicketScanner
	exec func(string, ...any) error
}

func mutateTicket(tx ticketTransaction, ticket *PanelTicket, m TicketMutation) (*PanelTicket, error) {
	if ticket == nil {
		return nil, ErrTicketNotFound
	}
	if m.Actor == "" {
		return nil, ErrTicketForbidden
	}
	now := m.Now.UTC()
	if now.IsZero() {
		now = time.Now().UTC()
	}
	stamp := now.Format(time.RFC3339Nano)
	changes := []TicketHistory{}
	record := func(field, old, next string) {
		if old != next {
			changes = append(changes, TicketHistory{PublicID: uuid.NewString(), TicketID: ticket.ID, Actor: m.Actor, Field: field, OldValue: old, NewValue: next, CreatedAt: stamp})
		}
	}
	status := ticket.Status
	if value, ok := m.Fields["status"]; ok && value != nil {
		status = *value
	}
	if m.Start || status == "in_progress" && ticket.Status != "in_progress" {
		if ticket.Status == "closed" || ticket.Lead != "" && ticket.Lead != m.Actor {
			return nil, ErrTicketConflict
		}
		if ticket.Lead == "" {
			record("lead", "", m.Actor)
			ticket.Lead = m.Actor
			ticket.StartedAt = stamp
			record("assigned_to", stringValue(ticket.AssignedTo), m.Actor)
			ticket.AssignedTo = &ticket.Lead
		}
		if ticket.WorkStartedAt == "" {
			ticket.WorkStartedAt = stamp
		}
		status = "in_progress"
	}
	if status != ticket.Status {
		if !m.Admin && ticket.Lead != m.Actor {
			return nil, ErrTicketForbidden
		}
		if status == "resolved" && ticket.Lead == "" {
			return nil, ErrTicketConflict
		}
		if ticket.WorkStartedAt != "" && status != "in_progress" {
			ticket.HandlingMS = ticket.ElapsedMS(now)
			ticket.WorkStartedAt = ""
		}
		record("status", ticket.Status, status)
		ticket.Status = status
		if status == "resolved" {
			ticket.ResolvedAt = &stamp
		}
		if status == "closed" {
			ticket.ClosedAt = &stamp
		}
		if status == "open" || status == "in_progress" {
			ticket.ResolvedAt = nil
			ticket.ClosedAt = nil
		}
	}
	assign := func(username string, remove bool) error {
		if ticket.Status != "open" && ticket.Status != "in_progress" {
			return ErrTicketConflict
		}
		if !m.Admin && ticket.Lead != m.Actor {
			return ErrTicketForbidden
		}
		if username == "" || username == ticket.Lead {
			return nil
		}
		helpers := make([]string, 0, len(ticket.Helpers)+1)
		found := false
		for _, name := range ticket.Helpers {
			if name == username {
				found = true
				if remove {
					continue
				}
			}
			helpers = append(helpers, name)
		}
		if remove && found {
			record("helper_removed", username, "")
		}
		if !remove && !found {
			helpers = append(helpers, username)
			record("helper_added", "", username)
		}
		ticket.Helpers = helpers
		return nil
	}
	if m.Helper != "" {
		if err := assign(m.Helper, m.RemoveHelper); err != nil {
			return nil, err
		}
	}
	if value, ok := m.Fields["assigned_to"]; ok && stringValue(value) != stringValue(ticket.AssignedTo) {
		if err := assign(stringValue(ticket.AssignedTo), true); err != nil {
			return nil, err
		}
		if err := assign(stringValue(value), false); err != nil {
			return nil, err
		}
		record("assigned_to", stringValue(ticket.AssignedTo), stringValue(value))
		ticket.AssignedTo = value
	}
	for _, field := range []string{"title", "description", "priority", "category", "sla_due_at", "verification"} {
		value, ok := m.Fields[field]
		if !ok {
			continue
		}
		next := stringValue(value)
		var old string
		switch field {
		case "title":
			old = ticket.Title
			ticket.Title = next
		case "description":
			old = ticket.Description
			ticket.Description = next
		case "priority":
			old = ticket.Priority
			ticket.Priority = next
		case "category":
			old = ticket.Category
			ticket.Category = next
		case "sla_due_at":
			old = stringValue(ticket.SLADueAt)
			ticket.SLADueAt = value
		case "verification":
			old = ticket.Verification
			ticket.Verification = next
			if old != next {
				ticket.VerifiedBy = m.Actor
				ticket.VerifiedAt = stamp
			}
		}
		record(field, old, next)
	}
	if m.Comment != nil {
		c := m.Comment
		if ticket.Status == "closed" || ticket.Status == "resolved" {
			return nil, ErrTicketConflict
		}
		if c.AuthorKind == "customer" {
			if ticket.CreatedBy != m.Actor || c.CompanyGUID != ticket.CompanyGUID || c.IsInternal {
				return nil, ErrTicketForbidden
			}
		} else if ticket.Status != "in_progress" || !ticket.IsParticipant(m.Actor) {
			return nil, ErrTicketForbidden
		}
		c.TicketID = ticket.ID
		c.Author = m.Actor
		c.CompanyGUID = ticket.CompanyGUID
		c.PublicID = uuid.NewString()
		c.CreatedAt = stamp
		if err := tx.row(`INSERT INTO ticket_comments (ticket_id,author,body,is_internal,public_id,author_kind,company_guid,created_at) VALUES (?,?,?,?,?,?,?,?) RETURNING id`, ticket.ID, c.Author, c.Body, c.IsInternal, c.PublicID, c.AuthorKind, c.CompanyGUID, stamp).Scan(&c.ID); err != nil {
			return nil, err
		}
		// Messages are part of the immutable audit trail. Only the comment
		// public id is recorded; body text stays in ticket_comments.
		field := "message"
		if c.IsInternal {
			field = "internal_note"
		}
		changes = append(changes, TicketHistory{
			PublicID: uuid.NewString(), TicketID: ticket.ID, Actor: m.Actor,
			Field: field, OldValue: c.AuthorKind, NewValue: c.PublicID, CreatedAt: stamp,
		})
	}
	for _, change := range changes {
		if err := tx.exec(`INSERT INTO ticket_history (public_id,ticket_id,actor,field,old_value,new_value,created_at) VALUES (?,?,?,?,?,?,?)`, change.PublicID, ticket.ID, m.Actor, change.Field, change.OldValue, change.NewValue, stamp); err != nil {
			return nil, err
		}
	}
	sort.Strings(ticket.Helpers)
	helpers, err := json.Marshal(ticket.Helpers)
	if err != nil {
		return nil, err
	}
	if err := tx.exec(`UPDATE tickets SET title=?,description=?,status=?,priority=?,category=?,assigned_to=?,sla_due_at=?,resolved_at=?,closed_at=?,lead=?,started_at=?,work_started_at=?,handling_ms=?,verification=?,verified_by=?,verified_at=?,helpers=?,updated_at=? WHERE id=?`, ticket.Title, ticket.Description, ticket.Status, ticket.Priority, ticket.Category, ticket.AssignedTo, ticket.SLADueAt, ticket.ResolvedAt, ticket.ClosedAt, ticket.Lead, ticket.StartedAt, ticket.WorkStartedAt, ticket.HandlingMS, ticket.Verification, ticket.VerifiedBy, ticket.VerifiedAt, string(helpers), stamp, ticket.ID); err != nil {
		return nil, err
	}
	ticket.UpdatedAt = stamp
	return ticket, nil
}

func stringValue(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}
