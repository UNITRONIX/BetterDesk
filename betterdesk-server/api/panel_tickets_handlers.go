package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/unitronix/betterdesk-server/auth"
	"github.com/unitronix/betterdesk-server/db"
	"github.com/unitronix/betterdesk-server/routereg"
)

const panelTicketMaxBody = 1 << 20
const panelTicketMaxAttachmentBytes = 25 * 1024 * 1024

var panelTicketStatuses = map[string]bool{
	"open": true, "in_progress": true, "resolved": true, "closed": true,
}

var panelTicketPriorities = map[string]bool{
	"low": true, "medium": true, "high": true, "critical": true,
}

var panelTicketCategories = map[string]bool{
	"general": true, "hardware": true, "software": true, "network": true, "access": true, "other": true,
}

type panelTicketBody struct {
	Title       string  `json:"title"`
	Description string  `json:"description"`
	Priority    string  `json:"priority"`
	Category    string  `json:"category"`
	CreatedBy   string  `json:"created_by"`
	DeviceID    *string `json:"device_id"`
	AssignedTo  *string `json:"assigned_to"`
	SLADueAt    *string `json:"sla_due_at"`
}

type panelTicketCommentBody struct {
	Body       string `json:"body"`
	IsInternal bool   `json:"is_internal"`
}

type panelTicketAttachmentBody struct {
	Filename    string `json:"filename"`
	Mimetype    string `json:"mimetype"`
	SizeBytes   int64  `json:"size_bytes"`
	StoragePath string `json:"storage_path"`
	UploadedBy  string `json:"uploaded_by"`
}

func (s *Server) getPanelTicketStore() (db.PanelTicketStore, error) {
	if s.panelTicketStoreConfigured {
		if s.panelTicketStore == nil {
			return nil, errors.New("ticket storage is unavailable")
		}
		return s.panelTicketStore, nil
	}
	store, ok := s.db.(db.PanelTicketStore)
	if !ok {
		return nil, errors.New("the selected database does not support tickets")
	}
	return store, nil
}

func (s *Server) requirePanelTicketStore(w http.ResponseWriter) (db.PanelTicketStore, bool) {
	store, err := s.getPanelTicketStore()
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": err.Error()})
		return nil, false
	}
	return store, true
}

func (s *Server) registerPanelTicketRoutes(rs *routereg.Set) {
	read := func(handler http.HandlerFunc) http.HandlerFunc {
		return s.requirePermission(auth.PermDeviceView, handler)
	}
	write := func(handler http.HandlerFunc) http.HandlerFunc {
		return s.requirePermission(auth.PermDeviceEdit, handler)
	}
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/panel/tickets", "perm:device.view", read(s.handlePanelTicketsList))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/panel/tickets/stats", "perm:device.view", read(s.handlePanelTicketsStats))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "POST /api/panel/tickets", "perm:device.edit", write(s.handlePanelTicketsCreate))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/panel/tickets/{id}", "perm:device.view", read(s.handlePanelTicketGet))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "PATCH /api/panel/tickets/{id}", "perm:device.edit", write(s.handlePanelTicketUpdate))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "DELETE /api/panel/tickets/{id}", "perm:device.edit", write(s.handlePanelTicketDelete))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/panel/tickets/{id}/comments", "perm:device.view", read(s.handlePanelTicketCommentsList))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "POST /api/panel/tickets/{id}/comments", "perm:device.view", read(s.handlePanelTicketCommentCreate))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/panel/tickets/{id}/attachments", "perm:device.view", read(s.handlePanelTicketAttachmentsList))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "POST /api/panel/tickets/{id}/attachments", "perm:device.edit", write(s.handlePanelTicketAttachmentCreate))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/panel/ticket-attachments/{id}", "perm:device.view", read(s.handlePanelTicketAttachmentGet))
}

func parsePanelTicketID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id < 1 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid ticket id"})
		return 0, false
	}
	return id, true
}

func decodePanelTicketJSON(w http.ResponseWriter, r *http.Request, target any, maxBytes int64) error {
	r.Body = http.MaxBytesReader(w, r.Body, maxBytes)
	decoder := json.NewDecoder(r.Body)
	if err := decoder.Decode(target); err != nil {
		return err
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return errors.New("request must contain one JSON value")
	}
	return nil
}

func panelTicketCommentView(comments []*db.PanelTicketComment, role string) []*db.PanelTicketComment {
	if role != auth.RoleViewer {
		return comments
	}
	filtered := make([]*db.PanelTicketComment, 0, len(comments))
	for _, comment := range comments {
		if !comment.IsInternal {
			filtered = append(filtered, comment)
		}
	}
	return filtered
}

func panelTicketAttachmentView(attachments []*db.PanelTicketAttachment) []map[string]any {
	out := make([]map[string]any, 0, len(attachments))
	for _, attachment := range attachments {
		out = append(out, map[string]any{
			"id": attachment.ID, "filename": attachment.Filename, "mimetype": attachment.Mimetype,
			"size_bytes": attachment.SizeBytes, "uploaded_by": attachment.UploadedBy,
			"created_at": attachment.CreatedAt,
		})
	}
	return out
}

func (s *Server) handlePanelTicketsList(w http.ResponseWriter, r *http.Request) {
	store, ok := s.requirePanelTicketStore(w)
	if !ok {
		return
	}
	filter := db.PanelTicketFilter{
		Status: r.URL.Query().Get("status"), Priority: r.URL.Query().Get("priority"),
		Category: r.URL.Query().Get("category"), AssignedTo: r.URL.Query().Get("assigned_to"),
		DeviceID: r.URL.Query().Get("device_id"), Search: r.URL.Query().Get("search"),
	}
	if getRoleFromCtx(r) == auth.RoleViewer {
		filter.AssignedTo = getUsernameFromCtx(r)
		if filter.AssignedTo == "" {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "Ticket visibility cannot be determined"})
			return
		}
	}
	tickets, err := store.ListPanelTickets(filter)
	if err != nil {
		writeInternalError(w, err, "ListPanelTickets")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"tickets": tickets, "total": len(tickets)})
}

func (s *Server) handlePanelTicketsStats(w http.ResponseWriter, _ *http.Request) {
	store, ok := s.requirePanelTicketStore(w)
	if !ok {
		return
	}
	stats, err := store.GetPanelTicketStats()
	if err != nil {
		writeInternalError(w, err, "GetPanelTicketStats")
		return
	}
	writeJSON(w, http.StatusOK, stats)
}

func (s *Server) handlePanelTicketsCreate(w http.ResponseWriter, r *http.Request) {
	store, ok := s.requirePanelTicketStore(w)
	if !ok {
		return
	}
	var body panelTicketBody
	if err := decodePanelTicketJSON(w, r, &body, panelTicketMaxBody); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON"})
		return
	}
	body.Title = strings.TrimSpace(body.Title)
	if body.Title == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Title is required"})
		return
	}
	if len(body.Title) > 200 || len(body.Description) > 20000 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "ticket text exceeds the allowed length"})
		return
	}
	if body.Priority == "" {
		body.Priority = "medium"
	}
	if body.Category == "" {
		body.Category = "general"
	}
	if !panelTicketPriorities[body.Priority] {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid priority"})
		return
	}
	if !panelTicketCategories[body.Category] {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid category"})
		return
	}
	if body.SLADueAt != nil && strings.TrimSpace(*body.SLADueAt) != "" {
		if _, err := time.Parse(time.RFC3339, *body.SLADueAt); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "sla_due_at must be an RFC3339 timestamp"})
			return
		}
	}
	if body.AssignedTo != nil {
		assigned := strings.TrimSpace(*body.AssignedTo)
		if assigned == "" {
			body.AssignedTo = nil
		} else {
			body.AssignedTo = &assigned
		}
	}
	ticket := &db.PanelTicket{
		Title: body.Title, Description: body.Description, Status: "open",
		Priority: body.Priority, Category: body.Category, DeviceID: body.DeviceID,
		CreatedBy: getUsernameFromCtx(r), AssignedTo: body.AssignedTo, SLADueAt: body.SLADueAt,
	}
	// Device-token validation remains at the panel's /api/bd boundary. That
	// authenticated proxy may identify the agent in the ticket row; signed
	// panel identities cannot override their own creator field this way.
	if strings.HasPrefix(ticket.CreatedBy, "apikey:") && strings.HasPrefix(body.CreatedBy, "agent:") {
		ticket.CreatedBy = body.CreatedBy
	}
	if ticket.CreatedBy == "" {
		ticket.CreatedBy = "unknown"
	}
	if err := store.CreatePanelTicket(ticket); err != nil {
		writeInternalError(w, err, "CreatePanelTicket")
		return
	}
	created, err := store.GetPanelTicket(ticket.ID)
	if err != nil {
		writeInternalError(w, err, "GetPanelTicket")
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"success": true, "ticket": created})
}

func (s *Server) handlePanelTicketGet(w http.ResponseWriter, r *http.Request) {
	store, ok := s.requirePanelTicketStore(w)
	if !ok {
		return
	}
	id, ok := parsePanelTicketID(w, r)
	if !ok {
		return
	}
	ticket, err := store.GetPanelTicket(id)
	if err != nil {
		writeInternalError(w, err, "GetPanelTicket")
		return
	}
	if ticket == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "Ticket not found"})
		return
	}
	comments, err := store.ListPanelTicketComments(id)
	if err != nil {
		writeInternalError(w, err, "ListPanelTicketComments")
		return
	}
	attachments, err := store.ListPanelTicketAttachments(id)
	if err != nil {
		writeInternalError(w, err, "ListPanelTicketAttachments")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ticket":      ticket,
		"comments":    panelTicketCommentView(comments, getRoleFromCtx(r)),
		"attachments": panelTicketAttachmentView(attachments),
	})
}

func panelTicketPatchFields(raw map[string]json.RawMessage) (map[string]*string, error) {
	fields := make(map[string]*string)
	for _, key := range []string{"title", "description", "status", "priority", "category", "assigned_to", "sla_due_at"} {
		value, exists := raw[key]
		if !exists {
			continue
		}
		if string(value) == "null" {
			if key != "assigned_to" && key != "sla_due_at" {
				return nil, fmt.Errorf("%s cannot be null", key)
			}
			fields[key] = nil
			continue
		}
		var text string
		if err := json.Unmarshal(value, &text); err != nil {
			return nil, fmt.Errorf("%s must be a string", key)
		}
		if key == "title" {
			text = strings.TrimSpace(text)
			if text == "" {
				return nil, errors.New("title is required")
			}
			if len(text) > 200 {
				return nil, errors.New("title exceeds the allowed length")
			}
		}
		if key == "description" && len(text) > 20000 {
			return nil, errors.New("description exceeds the allowed length")
		}
		if key == "status" && !panelTicketStatuses[text] {
			return nil, errors.New("invalid status")
		}
		if key == "priority" && !panelTicketPriorities[text] {
			return nil, errors.New("invalid priority")
		}
		if key == "category" && !panelTicketCategories[text] {
			return nil, errors.New("invalid category")
		}
		if key == "sla_due_at" && strings.TrimSpace(text) != "" {
			if _, err := time.Parse(time.RFC3339, text); err != nil {
				return nil, errors.New("sla_due_at must be an RFC3339 timestamp")
			}
		}
		fields[key] = &text
	}
	return fields, nil
}

func (s *Server) handlePanelTicketUpdate(w http.ResponseWriter, r *http.Request) {
	store, ok := s.requirePanelTicketStore(w)
	if !ok {
		return
	}
	id, ok := parsePanelTicketID(w, r)
	if !ok {
		return
	}
	ticket, err := store.GetPanelTicket(id)
	if err != nil {
		writeInternalError(w, err, "GetPanelTicket")
		return
	}
	if ticket == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "Ticket not found"})
		return
	}
	var raw map[string]json.RawMessage
	if err := decodePanelTicketJSON(w, r, &raw, panelTicketMaxBody); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON"})
		return
	}
	fields, err := panelTicketPatchFields(raw)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if err := store.UpdatePanelTicket(id, fields); err != nil {
		writeInternalError(w, err, "UpdatePanelTicket")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"success": true})
}

func (s *Server) handlePanelTicketDelete(w http.ResponseWriter, r *http.Request) {
	store, ok := s.requirePanelTicketStore(w)
	if !ok {
		return
	}
	id, ok := parsePanelTicketID(w, r)
	if !ok {
		return
	}
	ticket, err := store.GetPanelTicket(id)
	if err != nil {
		writeInternalError(w, err, "GetPanelTicket")
		return
	}
	if ticket == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "Ticket not found"})
		return
	}
	if err := store.DeletePanelTicket(id); err != nil {
		writeInternalError(w, err, "DeletePanelTicket")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"success": true})
}

func (s *Server) handlePanelTicketCommentsList(w http.ResponseWriter, r *http.Request) {
	store, ok := s.requirePanelTicketStore(w)
	if !ok {
		return
	}
	id, ok := parsePanelTicketID(w, r)
	if !ok {
		return
	}
	if ticket, err := store.GetPanelTicket(id); err != nil {
		writeInternalError(w, err, "GetPanelTicket")
		return
	} else if ticket == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "Ticket not found"})
		return
	}
	comments, err := store.ListPanelTicketComments(id)
	if err != nil {
		writeInternalError(w, err, "ListPanelTicketComments")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"comments": panelTicketCommentView(comments, getRoleFromCtx(r)),
	})
}

func (s *Server) handlePanelTicketCommentCreate(w http.ResponseWriter, r *http.Request) {
	store, ok := s.requirePanelTicketStore(w)
	if !ok {
		return
	}
	id, ok := parsePanelTicketID(w, r)
	if !ok {
		return
	}
	if ticket, err := store.GetPanelTicket(id); err != nil {
		writeInternalError(w, err, "GetPanelTicket")
		return
	} else if ticket == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "Ticket not found"})
		return
	}
	var body panelTicketCommentBody
	if err := decodePanelTicketJSON(w, r, &body, panelTicketMaxBody); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON"})
		return
	}
	body.Body = strings.TrimSpace(body.Body)
	if body.Body == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "Comment body is required"})
		return
	}
	if len(body.Body) > 20000 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "comment exceeds the allowed length"})
		return
	}
	internal := body.IsInternal
	if internal {
		role := getRoleFromCtx(r)
		allowed, overridden, err := s.resolvePermission(role, auth.PermDeviceEdit)
		if err != nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "Permission service unavailable"})
			return
		}
		if overridden {
			internal = allowed
		} else {
			internal = auth.RoleHasPermission(role, auth.PermDeviceEdit)
		}
	}
	comment := &db.PanelTicketComment{
		TicketID: id, Author: getUsernameFromCtx(r), Body: body.Body, IsInternal: internal,
	}
	if comment.Author == "" {
		comment.Author = "unknown"
	}
	if err := store.CreatePanelTicketComment(comment); err != nil {
		writeInternalError(w, err, "CreatePanelTicketComment")
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"success": true,
		"comment": map[string]any{"id": comment.ID},
	})
}

func (s *Server) handlePanelTicketAttachmentsList(w http.ResponseWriter, r *http.Request) {
	store, ok := s.requirePanelTicketStore(w)
	if !ok {
		return
	}
	id, ok := parsePanelTicketID(w, r)
	if !ok {
		return
	}
	attachments, err := store.ListPanelTicketAttachments(id)
	if err != nil {
		writeInternalError(w, err, "ListPanelTicketAttachments")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"attachments": panelTicketAttachmentView(attachments)})
}

func (s *Server) handlePanelTicketAttachmentCreate(w http.ResponseWriter, r *http.Request) {
	store, ok := s.requirePanelTicketStore(w)
	if !ok {
		return
	}
	id, ok := parsePanelTicketID(w, r)
	if !ok {
		return
	}
	if ticket, err := store.GetPanelTicket(id); err != nil {
		writeInternalError(w, err, "GetPanelTicket")
		return
	} else if ticket == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "Ticket not found"})
		return
	}
	var body panelTicketAttachmentBody
	if err := decodePanelTicketJSON(w, r, &body, panelTicketMaxBody); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON"})
		return
	}
	body.Filename = strings.TrimSpace(body.Filename)
	body.StoragePath = strings.TrimSpace(body.StoragePath)
	body.UploadedBy = strings.TrimSpace(body.UploadedBy)
	if body.Filename == "" || body.StoragePath == "" || body.UploadedBy == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "filename, storage_path, and uploaded_by are required"})
		return
	}
	if body.SizeBytes < 0 || body.SizeBytes > panelTicketMaxAttachmentBytes {
		writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "attachment size is invalid"})
		return
	}
	if body.Mimetype == "" {
		body.Mimetype = "application/octet-stream"
	}
	attachment := &db.PanelTicketAttachment{
		TicketID: id, Filename: body.Filename, Mimetype: body.Mimetype,
		SizeBytes: body.SizeBytes, StoragePath: body.StoragePath, UploadedBy: body.UploadedBy,
	}
	if err := store.CreatePanelTicketAttachment(attachment); err != nil {
		writeInternalError(w, err, "CreatePanelTicketAttachment")
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"success": true,
		"attachment": map[string]any{
			"id": attachment.ID, "filename": attachment.Filename, "size_bytes": attachment.SizeBytes,
		},
	})
}

func (s *Server) handlePanelTicketAttachmentGet(w http.ResponseWriter, r *http.Request) {
	store, ok := s.requirePanelTicketStore(w)
	if !ok {
		return
	}
	id, ok := parsePanelTicketID(w, r)
	if !ok {
		return
	}
	attachment, err := store.GetPanelTicketAttachment(id)
	if err != nil {
		writeInternalError(w, err, "GetPanelTicketAttachment")
		return
	}
	if attachment == nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "Attachment not found"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"attachment": map[string]any{
			"id": attachment.ID, "ticket_id": attachment.TicketID,
			"filename": attachment.Filename, "mimetype": attachment.Mimetype,
			"size_bytes":  attachment.SizeBytes,
			"uploaded_by": attachment.UploadedBy, "created_at": attachment.CreatedAt,
		},
	})
}
