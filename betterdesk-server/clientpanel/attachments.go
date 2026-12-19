package clientpanel

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode"

	"github.com/google/uuid"
	"github.com/unitronix/betterdesk-server/db"
)

var attachmentTypes = map[string]string{
	".png": "image/png", ".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".webp": "image/webp",
	".pdf": "application/pdf", ".txt": "text/plain", ".csv": "text/plain", ".zip": "application/zip",
}

type publicAttachment struct {
	PublicID  string `json:"public_id"`
	Filename  string `json:"filename"`
	SizeBytes int64  `json:"size_bytes"`
}

func attachmentView(a *db.PanelTicketAttachment) publicAttachment {
	return publicAttachment{PublicID: a.PublicID, Filename: a.Filename, SizeBytes: a.SizeBytes}
}
func (s *Server) handleAttachments(w http.ResponseWriter, r *http.Request) {
	session, _, ok := s.authenticate(r)
	if !ok {
		writeErrorJSON(w, http.StatusUnauthorized, "Authentication required")
		return
	}
	ticket, ok := s.ownedHelpdeskTicket(w, r, session.Username)
	if !ok {
		return
	}
	items, err := s.tickets.ListPanelTicketAttachments(ticket.ID)
	if err != nil {
		writeErrorJSON(w, http.StatusInternalServerError, "Internal server error")
		return
	}
	out := []publicAttachment{}
	for _, item := range items {
		out = append(out, attachmentView(item))
	}
	writeJSON(w, http.StatusOK, map[string]any{"success": true, "attachments": out})
}
func (s *Server) handleAttachmentCreate(w http.ResponseWriter, r *http.Request) {
	if !sameOrigin(r) {
		writeErrorJSON(w, http.StatusForbidden, "Cross-origin request rejected")
		return
	}
	session, _, ok := s.authenticate(r)
	if !ok {
		writeErrorJSON(w, http.StatusUnauthorized, "Authentication required")
		return
	}
	if !s.csrfValid(r, session) {
		writeErrorJSON(w, http.StatusForbidden, "Invalid CSRF token")
		return
	}
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "multipart/form-data" {
		writeErrorJSON(w, http.StatusUnsupportedMediaType, "Content-Type must be multipart/form-data")
		return
	}
	ticket, ok := s.ownedHelpdeskTicket(w, r, session.Username)
	if !ok {
		return
	}
	if s.attachmentDir == "" {
		writeErrorJSON(w, http.StatusServiceUnavailable, "Attachment storage is unavailable")
		return
	}
	if !s.uploadLimiter.allow("session:"+session.ID, s.now()) || !s.uploadLimiter.allow("ip:"+s.clientIP(r), s.now()) {
		writeErrorJSON(w, http.StatusTooManyRequests, "Too many requests")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, s.attachmentMaxTotalBytes+(64<<10))
	if err := r.ParseMultipartForm(4 << 20); err != nil {
		if r.MultipartForm != nil {
			_ = r.MultipartForm.RemoveAll()
		}
		writeErrorJSON(w, http.StatusRequestEntityTooLarge, "Attachment limits exceeded")
		return
	}
	defer r.MultipartForm.RemoveAll()
	files := r.MultipartForm.File["files"]
	if len(files) != 1 {
		writeErrorJSON(w, http.StatusBadRequest, "Upload one file per request")
		return
	}
	header := files[0]
	if header.Size > s.attachmentMaxBytes {
		writeErrorJSON(w, http.StatusRequestEntityTooLarge, "Attachment limits exceeded")
		return
	}
	name := filepath.Base(strings.ReplaceAll(header.Filename, "\\", "/"))
	name = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, name)
	if name == "" || name == "." || len(name) > 200 {
		writeErrorJSON(w, http.StatusBadRequest, "Invalid filename")
		return
	}
	ext := strings.ToLower(filepath.Ext(name))
	expected, allowed := attachmentTypes[ext]
	if !allowed {
		writeErrorJSON(w, http.StatusBadRequest, "Attachment type is not allowed")
		return
	}
	input, err := header.Open()
	if err != nil {
		writeErrorJSON(w, http.StatusBadRequest, "Invalid attachment")
		return
	}
	defer input.Close()
	data, err := io.ReadAll(io.LimitReader(input, s.attachmentMaxBytes+1))
	if err != nil {
		writeErrorJSON(w, http.StatusBadRequest, "Invalid attachment")
		return
	}
	if int64(len(data)) > s.attachmentMaxBytes {
		writeErrorJSON(w, http.StatusRequestEntityTooLarge, "Attachment limits exceeded")
		return
	}
	contentType, _, _ := mime.ParseMediaType(http.DetectContentType(data))
	if contentType != expected {
		writeErrorJSON(w, http.StatusBadRequest, "Attachment type is not allowed")
		return
	}
	s.attachmentMu.Lock()
	defer s.attachmentMu.Unlock()
	items, err := s.tickets.ListPanelTicketAttachments(ticket.ID)
	if err != nil {
		writeErrorJSON(w, http.StatusInternalServerError, "Internal server error")
		return
	}
	total := int64(len(data))
	for _, item := range items {
		total += item.SizeBytes
	}
	if len(items) >= s.attachmentMaxCount || total > s.attachmentMaxTotalBytes {
		writeErrorJSON(w, http.StatusRequestEntityTooLarge, "Attachment limits exceeded")
		return
	}
	if err := os.MkdirAll(s.attachmentDir, 0700); err != nil {
		writeErrorJSON(w, http.StatusInternalServerError, "Internal server error")
		return
	}
	root, err := os.OpenRoot(s.attachmentDir)
	if err != nil {
		writeErrorJSON(w, http.StatusInternalServerError, "Internal server error")
		return
	}
	defer root.Close()
	dir := filepath.Join(s.company, strconv.FormatInt(ticket.ID, 10))
	if err := root.MkdirAll(dir, 0700); err != nil {
		writeErrorJSON(w, http.StatusInternalServerError, "Internal server error")
		return
	}
	id := uuid.New().String()
	path := filepath.Join(dir, id+ext)
	file, err := root.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		writeErrorJSON(w, http.StatusInternalServerError, "Internal server error")
		return
	}
	_, writeErr := file.Write(data)
	closeErr := file.Close()
	if writeErr != nil || closeErr != nil {
		_ = root.Remove(path)
		writeErrorJSON(w, http.StatusInternalServerError, "Internal server error")
		return
	}
	sum := sha256.Sum256(data)
	a := &db.PanelTicketAttachment{PublicID: id, CompanyGUID: ticket.CompanyGUID, TicketID: ticket.ID, Filename: name, Mimetype: expected, SizeBytes: int64(len(data)), StoragePath: path, UploadedBy: session.Username, Checksum: hex.EncodeToString(sum[:])}
	if err := s.tickets.CreatePanelTicketAttachment(a); err != nil {
		_ = root.Remove(path)
		writeErrorJSON(w, http.StatusInternalServerError, "Internal server error")
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"success": true, "attachment": attachmentView(a)})
}
func (s *Server) handleAttachmentDownload(w http.ResponseWriter, r *http.Request) {
	session, _, ok := s.authenticate(r)
	if !ok {
		writeErrorJSON(w, http.StatusUnauthorized, "Authentication required")
		return
	}
	id := r.PathValue("public_id")
	if uuid.Validate(id) != nil || s.tickets == nil || s.attachmentDir == "" {
		writeErrorJSON(w, http.StatusNotFound, "Attachment not found")
		return
	}
	a, err := s.tickets.GetPanelTicketAttachmentByPublicID(id)
	if err != nil || a == nil {
		writeErrorJSON(w, http.StatusNotFound, "Attachment not found")
		return
	}
	ticket, err := s.tickets.GetPanelTicket(a.TicketID)
	group, ok := s.companyGroup()
	if err != nil || !ok || ticket == nil || ticket.CreatedBy != session.Username || ticket.CompanyGUID != group.GUID || a.CompanyGUID != group.GUID {
		writeErrorJSON(w, http.StatusNotFound, "Attachment not found")
		return
	}
	ext := strings.ToLower(filepath.Ext(a.Filename))
	contentType, allowed := attachmentTypes[ext]
	if !allowed {
		writeErrorJSON(w, http.StatusNotFound, "Attachment not found")
		return
	}
	root, err := os.OpenRoot(s.attachmentDir)
	if err != nil {
		writeErrorJSON(w, http.StatusNotFound, "Attachment not found")
		return
	}
	defer root.Close()
	file, err := root.Open(filepath.Join(s.company, strconv.FormatInt(ticket.ID, 10), a.PublicID+ext))
	if err != nil {
		writeErrorJSON(w, http.StatusNotFound, "Attachment not found")
		return
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		writeErrorJSON(w, http.StatusNotFound, "Attachment not found")
		return
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": a.Filename}))
	http.ServeContent(w, r, a.Filename, info.ModTime(), file)
}
