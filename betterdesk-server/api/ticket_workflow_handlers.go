package api

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/unitronix/betterdesk-server/auth"
	"github.com/unitronix/betterdesk-server/db"
	"github.com/unitronix/betterdesk-server/events"
	"github.com/unitronix/betterdesk-server/ticketchat"
)

func (s *Server) requireTicketPermission(permission string, next http.HandlerFunc) http.HandlerFunc {
	return s.requirePermission(permission, func(w http.ResponseWriter, r *http.Request) {
		if getOrgIDFromCtx(r) != "" || !auth.IsPanelAccountRole(getRoleFromCtx(r)) {
			writeJSON(w, 403, map[string]string{"error": "Operator console account required"})
			return
		}
		next(w, r)
	})
}

func (s *Server) ticketWriter(user *db.User) (bool, error) {
	if user == nil || !auth.IsPanelAccountRole(user.Role) {
		return false, nil
	}
	if auth.IsSuperAdminRole(user.Role) {
		return true, nil
	}
	if user.Role == auth.RoleUser {
		levels, _, err := s.userPanelAccess(user)
		if err != nil || levels["tickets"] < 2 {
			return false, err
		}
		granted, err := s.resolvePanelRolePermission(auth.RoleUser, auth.PermHelpdeskWrite)
		return granted, err
	}
	allowed, overridden, err := s.resolvePermission(user.Role, auth.PermHelpdeskWrite)
	if err != nil || overridden {
		return allowed, err
	}
	return auth.RoleHasPermission(user.Role, auth.PermHelpdeskWrite), nil
}

func (s *Server) validTicketAssignee(w http.ResponseWriter, username string) bool {
	if username == "" {
		return true
	}
	user, err := s.db.GetUser(username)
	if err != nil {
		writeJSON(w, 503, map[string]string{"error": "Permission service unavailable"})
		return false
	}
	allowed, err := s.ticketWriter(user)
	if err != nil {
		writeJSON(w, 503, map[string]string{"error": "Permission service unavailable"})
		return false
	}
	if !allowed {
		writeJSON(w, 400, map[string]string{"error": "Assignee must have helpdesk write access"})
		return false
	}
	return true
}

func (s *Server) handleTicketOperators(w http.ResponseWriter, r *http.Request) {
	users, err := s.db.ListUsers()
	if err != nil {
		writeJSON(w, 503, map[string]string{"error": "Operator directory unavailable"})
		return
	}
	out := []map[string]string{}
	for _, user := range users {
		allowed, err := s.ticketWriter(user)
		if err != nil {
			writeJSON(w, 503, map[string]string{"error": "Permission service unavailable"})
			return
		}
		if allowed {
			out = append(out, map[string]string{"username": user.Username})
		}
	}
	writeJSON(w, 200, map[string]any{"operators": out})
}

func (s *Server) mutateTicket(w http.ResponseWriter, r *http.Request, id int64, m db.TicketMutation) bool {
	store, ok := s.requirePanelTicketStore(w)
	if !ok {
		return false
	}
	workflow, ok := store.(db.TicketWorkflowStore)
	if !ok {
		writeJSON(w, 503, map[string]string{"error": "Ticket workflow unavailable"})
		return false
	}
	m.Actor = getUsernameFromCtx(r)
	m.Admin = auth.IsSuperAdminRole(getRoleFromCtx(r))
	ticket, err := workflow.MutatePanelTicket(id, m)
	if err != nil {
		status := 500
		message := "Internal server error"
		switch {
		case errors.Is(err, db.ErrTicketNotFound):
			status = 404
			message = "Ticket not found"
		case errors.Is(err, db.ErrTicketForbidden):
			status = 403
			message = "Ticket participation required"
		case errors.Is(err, db.ErrTicketConflict):
			status = 409
			message = "Ticket workflow conflict"
		}
		writeJSON(w, status, map[string]string{"error": message})
		return false
	}
	if m.Comment != nil {
		ticketchat.Publish(s.eventBus, ticketchat.Ticket{
			ID: ticket.ID, CompanyGUID: ticket.CompanyGUID, CreatedBy: ticket.CreatedBy,
			Lead: ticket.Lead, Helpers: ticket.Helpers,
		}, ticketchat.Comment{
			ID: m.Comment.ID, PublicID: m.Comment.PublicID, AuthorKind: m.Comment.AuthorKind,
			Author: m.Comment.Author, Body: m.Comment.Body, IsInternal: m.Comment.IsInternal,
			CreatedAt: m.Comment.CreatedAt,
		})
		writeJSON(w, 201, map[string]any{"success": true, "comment": m.Comment})
		return true
	}
	// Webhook emissions live strictly on this post-commit path: the 404/403/409
	// branches above return before any event exists, so a conflict never
	// announces a mutation that did not persist.
	s.publishTicketChange(ticket, m)
	writeJSON(w, 200, map[string]any{"success": true, "ticket": ticket})
	return true
}

// publishTicketChange maps a committed TicketMutation onto the ticket_* bus
// events consumed by the webhook bridge (and any future notifier).
func (s *Server) publishTicketChange(ticket *db.PanelTicket, m db.TicketMutation) {
	if s.eventBus == nil || ticket == nil {
		return
	}
	base := map[string]string{
		"ticket_id":    strconv.FormatInt(ticket.ID, 10),
		"company_guid": ticket.CompanyGUID,
		"title":        ticket.Title,
		"status":       ticket.Status,
		"actor":        m.Actor,
	}
	if field := m.Fields["assigned_to"]; field != nil {
		data := cloneStringMap(base)
		data["assigned_to"] = *field
		s.eventBus.Publish(events.Event{Type: events.EventTicketAssigned, Data: data})
	} else if field := m.Fields["lead"]; field != nil {
		data := cloneStringMap(base)
		data["lead"] = *field
		s.eventBus.Publish(events.Event{Type: events.EventTicketAssigned, Data: data})
	} else if m.Start || m.Helper != "" || m.RemoveHelper {
		data := cloneStringMap(base)
		data["lead"] = ticket.Lead
		s.eventBus.Publish(events.Event{Type: events.EventTicketAssigned, Data: data})
	}
	if m.Fields != nil {
		if _, ok := m.Fields["status"]; ok {
			data := cloneStringMap(base)
			s.eventBus.Publish(events.Event{Type: events.EventTicketStatus, Data: data})
		}
	}
}

func cloneStringMap(in map[string]string) map[string]string {
	out := make(map[string]string, len(in)+2)
	for k, v := range in {
		out[k] = v
	}
	return out
}
func (s *Server) handleTicketStart(w http.ResponseWriter, r *http.Request) {
	id, ok := parsePanelTicketID(w, r)
	if !ok {
		return
	}
	s.mutateTicket(w, r, id, db.TicketMutation{Start: true})
}
func (s *Server) handleTicketHelper(w http.ResponseWriter, r *http.Request) {
	id, ok := parsePanelTicketID(w, r)
	if !ok {
		return
	}
	var body struct {
		Username string `json:"username"`
		Remove   bool   `json:"remove"`
	}
	if err := decodeHelpdeskAccountBody(w, r, &body); err != nil || strings.TrimSpace(body.Username) == "" || len(body.Username) > 128 {
		writeJSON(w, 400, map[string]string{"error": "Invalid helper"})
		return
	}
	body.Username = strings.TrimSpace(body.Username)
	if !body.Remove && !s.validTicketAssignee(w, body.Username) {
		return
	}
	s.mutateTicket(w, r, id, db.TicketMutation{Helper: body.Username, RemoveHelper: body.Remove})
}

func (s *Server) enrichTickets(tickets []*db.PanelTicket) {
	groups, ok := s.db.(db.CompanyGroupStore)
	names := map[string]string{}
	if ok {
		if companies, err := groups.ListCompanyGroups(); err == nil {
			for _, company := range companies {
				names[company.GUID] = company.Name
			}
		}
	}
	for _, ticket := range tickets {
		ticket.CompanyName = names[ticket.CompanyGUID]
		ticket.ReporterName = ticket.CreatedBy
	}
}

func (s *Server) ticketCapabilities(r *http.Request, t *db.PanelTicket) map[string]bool {
	self := getUsernameFromCtx(r)
	user, _ := s.db.GetUser(self)
	writer, _ := s.ticketWriter(user)
	// API-key identities can read metadata, but cannot become a ticket lead.
	participant := writer && t.IsParticipant(self)
	active := t.Status == "open" || t.Status == "in_progress"
	owner := auth.IsSuperAdminRole(getRoleFromCtx(r)) || (t.Lead != "" && t.Lead == self)
	return map[string]bool{
		"write":   writer,
		"start":   writer && t.Status != "closed" && (t.Lead == "" || t.Lead == self),
		"assign":  writer && active && owner,
		"comment": participant && t.Status == "in_progress",
		"finish":  writer && owner && t.Status == "in_progress",
		"status":  writer && owner,
	}
}

func (s *Server) handleTicketAttachmentDownload(w http.ResponseWriter, r *http.Request) {
	missing := func() { writeJSON(w, 404, map[string]string{"error": "Attachment not found"}) }
	id := r.PathValue("public_id")
	if uuid.Validate(id) != nil || s.cfg == nil || s.cfg.HelpdeskAttachmentDir == "" {
		missing()
		return
	}
	store, ok := s.requirePanelTicketStore(w)
	if !ok {
		return
	}
	a, err := store.GetPanelTicketAttachmentByPublicID(id)
	if err != nil || a == nil || a.PublicID != id {
		missing()
		return
	}
	ticket, err := store.GetPanelTicket(a.TicketID)
	if err != nil || ticket == nil || ticket.CompanyGUID == "" || a.CompanyGUID != ticket.CompanyGUID {
		missing()
		return
	}
	groups, ok := s.db.(db.CompanyGroupStore)
	if !ok {
		missing()
		return
	}
	group, err := groups.GetCompanyGroup(ticket.CompanyGUID)
	if err != nil || group == nil || group.Slug == "" {
		missing()
		return
	}
	ext := strings.ToLower(filepath.Ext(a.Filename))
	types := map[string]string{".png": "image/png", ".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".webp": "image/webp", ".pdf": "application/pdf", ".txt": "text/plain", ".csv": "text/plain", ".zip": "application/zip"}
	kind, ok := types[ext]
	if !ok || len(a.Checksum) != 64 {
		missing()
		return
	}
	root, err := os.OpenRoot(s.cfg.HelpdeskAttachmentDir)
	if err != nil {
		missing()
		return
	}
	defer root.Close()
	// Derive the path from trusted scope and UUID, never legacy storage_path.
	file, err := root.Open(filepath.Join(group.Slug, strconv.FormatInt(ticket.ID, 10), id+ext))
	if err != nil {
		missing()
		return
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() != a.SizeBytes || info.Size() > s.cfg.HelpdeskAttachmentMaxBytes {
		missing()
		return
	}
	hash := sha256.New()
	if _, err := io.Copy(hash, io.LimitReader(file, a.SizeBytes+1)); err != nil || hex.EncodeToString(hash.Sum(nil)) != a.Checksum {
		missing()
		return
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		missing()
		return
	}
	w.Header().Set("Content-Type", kind)
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": a.Filename}))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "private, no-store")
	http.ServeContent(w, r, a.Filename, info.ModTime(), file)
}

func ticketElapsedView(t *db.PanelTicket) map[string]any {
	return map[string]any{"elapsed_ms": t.ElapsedMS(time.Now()), "server_now": time.Now().UTC().Format(time.RFC3339Nano)}
}
