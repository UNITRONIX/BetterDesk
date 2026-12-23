package clientpanel

import (
	"errors"
	"log"
	"net/http"
	"strconv"
	"strings"

	"github.com/unitronix/betterdesk-server/db"
	"github.com/unitronix/betterdesk-server/events"
	"github.com/unitronix/betterdesk-server/ticketchat"
)

const (
	maxTicketBody        = 32 << 10
	maxTicketTitle       = 200
	maxTicketDescription = 20000
	maxTicketComment     = 5000
)

var helpdeskTicketCategories = map[string]bool{
	"general": true, "hardware": true, "software": true, "network": true, "access": true, "other": true,
}

var helpdeskTicketStatuses = map[string]bool{
	"open": true, "in_progress": true, "resolved": true, "closed": true,
}

type helpdeskPageData struct {
	Company                 string
	Username                string
	CSRF                    string
	Page                    string
	TicketID                int64
	Manager                 bool
	MaxAttachmentBytes      int64
	MaxAttachmentTotalBytes int64
	MaxAttachmentCount      int
}

type helpdeskCreateTicketBody struct {
	Title         string `json:"title"`
	Description   string `json:"description"`
	Category      string `json:"category"`
	PreferredFrom string `json:"preferred_from"`
	PreferredTo   string `json:"preferred_to"`
}

type helpdeskCommentBody struct {
	Body string `json:"body"`
}

type helpdeskTicketDetail struct {
	Success  bool              `json:"success"`
	Ticket   *db.PanelTicket   `json:"ticket"`
	Comments []helpdeskComment `json:"comments"`
}

type helpdeskComment struct {
	ID         int64  `json:"id"`
	PublicID   string `json:"public_id"`
	AuthorKind string `json:"author_kind"`
	Author     string `json:"author"`
	Body       string `json:"body"`
	CreatedAt  string `json:"created_at"`
}

// helpdeskTicketView strips operator-internal workflow fields before a ticket
// reaches the customer panel. The lead name stays: it is the customer-facing
// contact, matching the pre-workflow assigned_to exposure.
func helpdeskTicketView(tickets []*db.PanelTicket) []*db.PanelTicket {
	if tickets == nil {
		return []*db.PanelTicket{}
	}
	out := make([]*db.PanelTicket, 0, len(tickets))
	for _, ticket := range tickets {
		out = append(out, helpdeskCustomerTicketView(ticket))
	}
	return out
}

func helpdeskCustomerTicketView(ticket *db.PanelTicket) *db.PanelTicket {
	if ticket == nil {
		return nil
	}
	clone := *ticket
	clone.Helpers = nil
	clone.Verification = ""
	clone.VerifiedBy = ""
	clone.VerifiedAt = ""
	clone.WorkStartedAt = ""
	clone.HandlingMS = 0
	return &clone
}

func helpdeskPublicComments(comments []*db.PanelTicketComment) []helpdeskComment {
	out := make([]helpdeskComment, 0, len(comments))
	for _, comment := range comments {
		if comment.IsInternal {
			continue
		}
		out = append(out, helpdeskComment{
			ID: comment.ID, PublicID: comment.PublicID, AuthorKind: comment.AuthorKind,
			Author: comment.Author, Body: comment.Body, CreatedAt: comment.CreatedAt,
		})
	}
	return out
}

func parseHelpdeskTicketID(r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id < 1 {
		return 0, false
	}
	return id, true
}

// requireHelpdeskWrite authenticates a mutating request and enforces the
// customer-panel CSRF and same-origin contract.
func (s *Server) requireHelpdeskWrite(w http.ResponseWriter, r *http.Request) (*db.HelpdeskClientSession, *db.User, bool) {
	if !sameOrigin(r) {
		writeErrorJSON(w, http.StatusForbidden, "Cross-origin request rejected")
		return nil, nil, false
	}
	contentType := strings.ToLower(r.Header.Get("Content-Type"))
	if !strings.HasPrefix(contentType, "application/json") {
		writeErrorJSON(w, http.StatusUnsupportedMediaType, "Content-Type must be application/json")
		return nil, nil, false
	}
	session, user, ok := s.authenticate(r)
	if !ok {
		writeErrorJSON(w, http.StatusUnauthorized, "Authentication required")
		return nil, nil, false
	}
	if !s.csrfValid(r, session) {
		writeErrorJSON(w, http.StatusForbidden, "Invalid CSRF token")
		return nil, nil, false
	}
	return session, user, true
}

// ownedHelpdeskTicket returns the ticket only when it belongs to the signed-in
// helpdesk account. Foreign and missing ids are indistinguishable to callers.
func (s *Server) ownedHelpdeskTicket(w http.ResponseWriter, r *http.Request, username string) (*db.PanelTicket, bool) {
	id, ok := parseHelpdeskTicketID(r)
	if !ok {
		writeErrorJSON(w, http.StatusNotFound, "Ticket not found")
		return nil, false
	}
	if s.tickets == nil {
		writeErrorJSON(w, http.StatusNotFound, "Ticket not found")
		return nil, false
	}
	ticket, err := s.tickets.GetPanelTicket(id)
	if err != nil {
		log.Printf("[helpdesk-client] get ticket %d failed: %v", id, err)
		writeErrorJSON(w, http.StatusInternalServerError, "Internal server error")
		return nil, false
	}
	group, ok := s.companyGroup()
	if !ok || ticket == nil || ticket.CreatedBy != username || ticket.CompanyGUID != group.GUID {
		writeErrorJSON(w, http.StatusNotFound, "Ticket not found")
		return nil, false
	}
	return ticket, true
}

func (s *Server) handleTickets(w http.ResponseWriter, r *http.Request) {
	session, _, ok := s.authenticate(r)
	if !ok {
		writeErrorJSON(w, http.StatusUnauthorized, "Authentication required")
		return
	}
	if _, err := decodeEmptyBody(w, r, maxJSONBody); err != nil {
		writeErrorJSON(w, http.StatusBadRequest, "Invalid request")
		return
	}
	if s.tickets == nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"success": true, "company": s.company, "tickets": []any{}, "total": 0,
		})
		return
	}
	group, ok := s.companyGroup()
	if !ok {
		writeErrorJSON(w, http.StatusServiceUnavailable, "account_directory_unavailable")
		return
	}
	query := r.URL.Query()
	filter := db.PanelTicketFilter{CompanyGUID: group.GUID, CreatedBy: session.Username, Search: strings.TrimSpace(query.Get("search"))}
	if status := strings.TrimSpace(query.Get("status")); helpdeskTicketStatuses[status] {
		filter.Status = status
	}
	tickets, err := s.tickets.ListPanelTickets(filter)
	if err != nil {
		log.Printf("[helpdesk-client] list tickets failed: %v", err)
		writeErrorJSON(w, http.StatusInternalServerError, "Internal server error")
		return
	}
	tickets = helpdeskTicketView(tickets)
	writeJSON(w, http.StatusOK, map[string]any{
		"success": true, "company": s.company, "tickets": tickets, "total": len(tickets),
	})
}

func (s *Server) handleTicketCreate(w http.ResponseWriter, r *http.Request) {
	session, _, ok := s.requireHelpdeskWrite(w, r)
	if !ok {
		return
	}
	if s.tickets == nil {
		writeErrorJSON(w, http.StatusServiceUnavailable, "Ticket storage is unavailable")
		return
	}
	var body helpdeskCreateTicketBody
	if err := decodeJSON(w, r, &body, maxTicketBody); err != nil {
		writeErrorJSON(w, http.StatusBadRequest, "Invalid request")
		return
	}
	body.Title = strings.TrimSpace(body.Title)
	body.Category = strings.TrimSpace(body.Category)
	if body.Title == "" {
		writeErrorJSON(w, http.StatusBadRequest, "Subject is required")
		return
	}
	if len(body.Title) > maxTicketTitle || len(body.Description) > maxTicketDescription {
		writeErrorJSON(w, http.StatusBadRequest, "Ticket text exceeds the allowed length")
		return
	}
	if body.Category == "" {
		body.Category = "general"
	}
	if !helpdeskTicketCategories[body.Category] {
		writeErrorJSON(w, http.StatusBadRequest, "Invalid category")
		return
	}
	if !validPreferredTime(body.PreferredFrom, body.PreferredTo, s.now()) {
		writeErrorJSON(w, http.StatusBadRequest, "Preferred help time is invalid")
		return
	}
	group, ok := s.companyGroup()
	if !ok {
		writeErrorJSON(w, http.StatusServiceUnavailable, "account_directory_unavailable")
		return
	}
	due := db.DefaultPanelTicketSLA("medium", s.now())
	ticket := &db.PanelTicket{
		CompanyGUID: group.GUID, PreferredFrom: body.PreferredFrom, PreferredTo: body.PreferredTo,
		Title: body.Title, Description: body.Description, Status: "open",
		Priority: "medium", Category: body.Category, CreatedBy: session.Username,
		SLADueAt: &due,
	}
	if err := s.tickets.CreatePanelTicket(ticket); err != nil {
		log.Printf("[helpdesk-client] create ticket failed: %v", err)
		writeErrorJSON(w, http.StatusInternalServerError, "Internal server error")
		return
	}
	created, err := s.tickets.GetPanelTicket(ticket.ID)
	if err != nil || created == nil {
		if err != nil {
			log.Printf("[helpdesk-client] reload ticket %d failed: %v", ticket.ID, err)
		}
		writeErrorJSON(w, http.StatusInternalServerError, "Internal server error")
		return
	}
	if s.events != nil {
		s.events.Publish(events.Event{Type: events.EventTicketCreated, Data: map[string]string{
			"ticket_id":    strconv.FormatInt(created.ID, 10),
			"company_guid": created.CompanyGUID,
			"title":        created.Title,
			"status":       created.Status,
			"priority":     created.Priority,
			"created_by":   created.CreatedBy,
		}})
	}
	writeJSON(w, http.StatusCreated, map[string]any{"success": true, "ticket": helpdeskCustomerTicketView(created)})
}

func (s *Server) handleTicketDetail(w http.ResponseWriter, r *http.Request) {
	session, _, ok := s.authenticate(r)
	if !ok {
		writeErrorJSON(w, http.StatusUnauthorized, "Authentication required")
		return
	}
	if _, err := decodeEmptyBody(w, r, maxJSONBody); err != nil {
		writeErrorJSON(w, http.StatusBadRequest, "Invalid request")
		return
	}
	ticket, ok := s.ownedHelpdeskTicket(w, r, session.Username)
	if !ok {
		return
	}
	comments, err := s.tickets.ListPanelTicketComments(ticket.ID)
	if err != nil {
		log.Printf("[helpdesk-client] list comments failed: %v", err)
		writeErrorJSON(w, http.StatusInternalServerError, "Internal server error")
		return
	}
	writeJSON(w, http.StatusOK, helpdeskTicketDetail{
		Success: true, Ticket: helpdeskCustomerTicketView(ticket), Comments: helpdeskPublicComments(comments),
	})
}

func (s *Server) handleTicketCommentCreate(w http.ResponseWriter, r *http.Request) {
	session, _, ok := s.requireHelpdeskWrite(w, r)
	if !ok {
		return
	}
	ticket, ok := s.ownedHelpdeskTicket(w, r, session.Username)
	if !ok {
		return
	}
	var body helpdeskCommentBody
	if err := decodeJSON(w, r, &body, maxTicketBody); err != nil {
		writeErrorJSON(w, http.StatusBadRequest, "Invalid request")
		return
	}
	body.Body = strings.TrimSpace(body.Body)
	if body.Body == "" {
		writeErrorJSON(w, http.StatusBadRequest, "Message is required")
		return
	}
	if len(body.Body) > maxTicketComment {
		writeErrorJSON(w, http.StatusBadRequest, "Message exceeds the allowed length")
		return
	}
	if !validHelpdeskChatText(body.Body) {
		writeErrorJSON(w, http.StatusBadRequest, "Message contains unsupported characters")
		return
	}
	if !s.messageLimiter.allow("session:"+session.ID, s.now()) {
		writeErrorJSON(w, http.StatusTooManyRequests, "Too many messages, slow down")
		return
	}
	comment := &db.PanelTicketComment{
		CompanyGUID: ticket.CompanyGUID, AuthorKind: "customer",
		TicketID: ticket.ID, Author: session.Username, Body: body.Body, IsInternal: false,
	}
	workflow, ok := s.tickets.(db.TicketWorkflowStore)
	if !ok {
		writeErrorJSON(w, http.StatusServiceUnavailable, "Ticket workflow unavailable")
		return
	}
	if _, err := workflow.MutatePanelTicket(ticket.ID, db.TicketMutation{Actor: session.Username, Comment: comment, Now: s.now()}); err != nil {
		switch {
		case errors.Is(err, db.ErrTicketNotFound):
			writeErrorJSON(w, http.StatusNotFound, "Ticket not found")
		case errors.Is(err, db.ErrTicketForbidden):
			writeErrorJSON(w, http.StatusForbidden, "Ticket is not writable")
		default:
			writeErrorJSON(w, http.StatusConflict, "Ticket is not writable")
		}
		return
	}
	ticketchat.Publish(s.events, ticketchat.Ticket{
		ID: ticket.ID, CompanyGUID: ticket.CompanyGUID, CreatedBy: ticket.CreatedBy,
		Lead: ticket.Lead, Helpers: ticket.Helpers,
	}, ticketchat.Comment{
		ID: comment.ID, PublicID: comment.PublicID, AuthorKind: comment.AuthorKind,
		Author: comment.Author, Body: comment.Body, IsInternal: comment.IsInternal,
		CreatedAt: comment.CreatedAt,
	})
	createdComment := helpdeskComment{
		ID: comment.ID, PublicID: comment.PublicID, AuthorKind: comment.AuthorKind,
		Author: comment.Author, Body: comment.Body, CreatedAt: comment.CreatedAt,
	}
	if comments, err := s.tickets.ListPanelTicketComments(ticket.ID); err == nil {
		for _, item := range comments {
			if item.ID == comment.ID {
				createdComment.CreatedAt = item.CreatedAt
				createdComment.PublicID = item.PublicID
				createdComment.AuthorKind = item.AuthorKind
				break
			}
		}
	}
	writeJSON(w, http.StatusCreated, map[string]any{"success": true, "comment": createdComment})
}
