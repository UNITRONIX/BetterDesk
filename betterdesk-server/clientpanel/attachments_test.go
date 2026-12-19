package clientpanel

import (
	"bytes"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func uploadTestAttachment(t *testing.T, s *Server, id int64, cookies []*http.Cookie, csrf, name string, data []byte) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	writer := multipart.NewWriter(&buf)
	file, err := writer.CreateFormFile("files", name)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest("POST", "/api/helpdesk/tickets/"+strconv.FormatInt(id, 10)+"/attachments", &buf)
	r.Header.Set("Content-Type", writer.FormDataContentType())
	r.Header.Set("X-CSRF-Token", csrf)
	for _, cookie := range cookies {
		r.AddCookie(cookie)
	}
	res := httptest.NewRecorder()
	s.ServeHTTP(res, r)
	return res
}
func TestAttachmentLimitsIsolationAndDownload(t *testing.T) {
	database := newTestDatabase(t)
	root := t.TempDir()
	s := newTestServer(t, database, "acme", func(o *Options) {
		o.AttachmentDir = root
		o.AttachmentMaxBytes = 1024
		o.AttachmentMaxTotalBytes = 1500
		o.AttachmentMaxCount = 1
	})
	csrf, cookies := login(t, s, "customer", "pw-123456")
	ticket := createTicketViaAPI(t, s, cookies, csrf, "Attachment")
	for _, name := range []string{"unsafe.svg", "unsafe.exe", "unsafe.png"} {
		res := uploadTestAttachment(t, s, ticket.ID, cookies, csrf, name, []byte("<svg onload='alert(1)'></svg>"))
		if res.Code != 400 {
			t.Fatalf("bad type %s: %d %s", name, res.Code, res.Body.String())
		}
	}
	if res := uploadTestAttachment(t, s, ticket.ID, cookies, csrf, "large.txt", bytes.Repeat([]byte("x"), 1025)); res.Code != 413 {
		t.Fatalf("large: %d", res.Code)
	}
	if res := uploadTestAttachment(t, s, ticket.ID, cookies, "", "note.txt", []byte("note")); res.Code != 403 {
		t.Fatalf("csrf: %d", res.Code)
	}
	res := uploadTestAttachment(t, s, ticket.ID, cookies, csrf, "../../note.txt", []byte("diagnostic note"))
	if res.Code != 201 {
		t.Fatalf("upload: %d %s", res.Code, res.Body.String())
	}
	if strings.Contains(res.Body.String(), "storage_path") || strings.Contains(res.Body.String(), `"id":`) {
		t.Fatal("attachment exposed internal identifiers")
	}
	var payload struct {
		Attachment publicAttachment `json:"attachment"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	items, err := database.ListPanelTicketAttachments(ticket.ID)
	if err != nil || len(items) != 1 {
		t.Fatalf("stored files: %v %v", items, err)
	}
	info, err := os.Stat(filepath.Join(root, items[0].StoragePath))
	if err != nil {
		t.Fatal(err)
	}
	if info.Size() != 15 {
		t.Fatalf("file size: %d", info.Size())
	}
	if res := uploadTestAttachment(t, s, ticket.ID, cookies, csrf, "extra.txt", []byte("extra")); res.Code != 413 {
		t.Fatalf("count: %d", res.Code)
	}
	url := "/api/helpdesk/attachments/" + payload.Attachment.PublicID
	own := doRequest(t, s, "GET", url, "", cookies, "", nil)
	if own.Code != 200 || own.Body.String() != "diagnostic note" || !strings.HasPrefix(own.Header().Get("Content-Disposition"), "attachment") || own.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("download: %d %s", own.Code, own.Body.String())
	}
	_, other := login(t, s, "customer2", "pw-123456")
	foreign := doRequest(t, s, "GET", url, "", other, "", nil)
	missing := doRequest(t, s, "GET", "/api/helpdesk/attachments/11111111-1111-4111-8111-111111111111", "", other, "", nil)
	if foreign.Code != 404 || foreign.Body.String() != missing.Body.String() {
		t.Fatal("attachment IDOR")
	}
	if numeric := doRequest(t, s, "GET", "/api/helpdesk/attachments/1", "", cookies, "", nil); numeric.Code != 404 {
		t.Fatal("sequential attachment id accepted")
	}
	f, err := os.Open(filepath.Join(root, items[0].StoragePath))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	data, _ := io.ReadAll(f)
	if string(data) != "diagnostic note" {
		t.Fatal("file bytes corrupted")
	}
}
