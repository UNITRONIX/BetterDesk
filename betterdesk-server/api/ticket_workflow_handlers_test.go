package api

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/unitronix/betterdesk-server/auth"
	"github.com/unitronix/betterdesk-server/db"
)

func doTrustJSON(t *testing.T, srv *Server, base, method, path, subject, role, nonce string, body any) (*http.Response, map[string]any) {
	t.Helper()
	srv.SetPanelTrustSecret(testPanelSecret)
	var raw []byte
	if body != nil {
		var err error
		raw, err = json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
	}
	req := panelTrustRequest(t, method, base+path, path, subject, role, nonce, raw)
	req.RemoteAddr = "127.0.0.1:5000"
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out map[string]any
	data, _ := io.ReadAll(resp.Body)
	if len(data) > 0 {
		_ = json.Unmarshal(data, &out)
	}
	if out == nil {
		out = map[string]any{}
	}
	return resp, out
}

func createTrustUser(t *testing.T, srv *Server, username, role string, ticketsLevel string) *db.User {
	t.Helper()
	user := &db.User{
		Username: username, PasswordHash: "hash", Role: role,
		AuthProvider: db.AuthProviderLocal,
	}
	if err := srv.db.CreateUser(user); err != nil {
		t.Fatal(err)
	}
	if ticketsLevel != "" {
		store, ok := srv.db.(db.PanelAccessStore)
		if !ok {
			t.Fatal("panel access store unavailable")
		}
		if err := store.SetPanelAccessPolicies("user", db.UserPolicyID(user), []db.PanelAccessPolicy{
			{ResourceKey: "tickets", AccessLevel: ticketsLevel},
		}); err != nil {
			t.Fatal(err)
		}
	}
	return user
}

func TestTicketWorkflowOperatorPermissionMatrix(t *testing.T) {
	srv, base := panelGroupTestServer(t, 19941)

	for _, seed := range []struct{ name, role, level string }{
		{"wf-writer-a", auth.RoleUser, "write"},
		{"wf-writer-b", auth.RoleUser, "write"},
		{"wf-writer-c", auth.RoleUser, "write"},
		{"wf-reader", auth.RoleUser, "read"},
		{"wf-viewer", auth.RoleViewer, ""},
		{"wf-helpdesk", auth.RoleHelpdesk, ""},
	} {
		createTrustUser(t, srv, seed.name, seed.role, seed.level)
	}

	response, body := doPanelJSON(t, http.MethodPost, base+"/api/panel/tickets", map[string]any{
		"title": "Matrix ticket", "description": "d", "priority": "low", "category": "other",
	})
	if response.StatusCode != http.StatusCreated {
		t.Fatalf("create = %d %#v", response.StatusCode, body)
	}
	id := int64(body["ticket"].(map[string]any)["id"].(float64))
	ticketPath := fmt.Sprintf("/api/panel/tickets/%d", id)

	// Read-only levels may list and read but never mutate, even when calling
	// the workflow endpoints directly.
	if resp, _ := doTrustJSON(t, srv, base, http.MethodGet, "/api/panel/tickets", "wf-reader", auth.RoleUser, "nx-read-1", nil); resp.StatusCode != http.StatusOK {
		t.Fatalf("reader list = %d", resp.StatusCode)
	}
	if resp, body := doTrustJSON(t, srv, base, http.MethodPost, ticketPath+"/start", "wf-reader", auth.RoleUser, "nx-read-2", nil); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("reader start = %d %#v", resp.StatusCode, body)
	}
	if resp, body := doTrustJSON(t, srv, base, http.MethodPatch, ticketPath, "wf-reader", auth.RoleUser, "nx-read-3", map[string]any{"priority": "critical"}); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("reader patch = %d %#v", resp.StatusCode, body)
	}
	if resp, _ := doTrustJSON(t, srv, base, http.MethodGet, ticketPath, "wf-viewer", auth.RoleViewer, "nx-view-1", nil); resp.StatusCode != http.StatusOK {
		t.Fatalf("viewer detail = %d", resp.StatusCode)
	}
	if resp, _ := doTrustJSON(t, srv, base, http.MethodPost, ticketPath+"/start", "wf-viewer", auth.RoleViewer, "nx-view-2", nil); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("viewer start = %d", resp.StatusCode)
	}
	// Helpdesk accounts have no operator console surface at all: the trust
	// bridge refuses their claims and the permission middleware would 403.
	if resp, _ := doTrustJSON(t, srv, base, http.MethodGet, "/api/panel/tickets", "wf-helpdesk", auth.RoleHelpdesk, "nx-hd-1", nil); resp.StatusCode != http.StatusUnauthorized && resp.StatusCode != http.StatusForbidden {
		t.Fatalf("helpdesk role read = %d, want rejection", resp.StatusCode)
	}

	// Writer A takes the ticket and becomes the lead with a running clock.
	resp, body := doTrustJSON(t, srv, base, http.MethodPost, ticketPath+"/start", "wf-writer-a", auth.RoleUser, "nx-wa-start", nil)
	if resp.StatusCode != http.StatusOK || body["ticket"].(map[string]any)["lead"] != "wf-writer-a" {
		t.Fatalf("writer start = %d %#v", resp.StatusCode, body)
	}

	// Writer B cannot steal the lead or reassign without being the lead.
	if resp, body := doTrustJSON(t, srv, base, http.MethodPost, ticketPath+"/start", "wf-writer-b", auth.RoleUser, "nx-wb-start", nil); resp.StatusCode != http.StatusConflict {
		t.Fatalf("second start = %d %#v, want conflict", resp.StatusCode, body)
	}
	if resp, _ := doTrustJSON(t, srv, base, http.MethodPatch, ticketPath, "wf-writer-b", auth.RoleUser, "nx-wb-patch", map[string]any{"status": "resolved"}); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("non-lead status change = %d", resp.StatusCode)
	}
	if resp, _ := doTrustJSON(t, srv, base, http.MethodPost, ticketPath+"/helpers", "wf-writer-b", auth.RoleUser, "nx-wb-helper", map[string]any{"username": "wf-writer-c"}); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("non-lead helper change = %d", resp.StatusCode)
	}

	// Admin reassignment must not move the lead; the assignee becomes a helper.
	if resp, body := doPanelJSON(t, http.MethodPatch, base+ticketPath, map[string]any{"assigned_to": "wf-writer-b"}); resp.StatusCode != http.StatusOK {
		t.Fatalf("admin reassign = %d %#v", resp.StatusCode, body)
	}
	resp, body = doTrustJSON(t, srv, base, http.MethodGet, ticketPath, "wf-writer-a", auth.RoleUser, "nx-wa-detail", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("detail = %d", resp.StatusCode)
	}
	detail := body["ticket"].(map[string]any)
	if detail["lead"] != "wf-writer-a" || detail["assigned_to"] != "wf-writer-b" {
		t.Fatalf("lead changed by assignment: %+v", detail)
	}
	helpers, _ := detail["helpers"].([]any)
	if len(helpers) != 1 || helpers[0] != "wf-writer-b" {
		t.Fatalf("helpers = %v", detail["helpers"])
	}
	capabilities := body["capabilities"].(map[string]any)
	if capabilities["start"] != true || capabilities["finish"] != true || capabilities["comment"] != true {
		t.Fatalf("lead capabilities = %v", capabilities)
	}
	if elapsed := body["time"].(map[string]any)["elapsed_ms"].(float64); elapsed < 0 {
		t.Fatalf("negative elapsed: %v", elapsed)
	}

	// The reassignee may now act as a helper but never as the lead.
	if resp, body := doTrustJSON(t, srv, base, http.MethodPost, ticketPath+"/comments", "wf-writer-b", auth.RoleUser, "nx-wb-comment", map[string]any{"body": "helping", "is_internal": true}); resp.StatusCode != http.StatusCreated {
		t.Fatalf("helper comment = %d %#v", resp.StatusCode, body)
	}
	if resp, _ := doTrustJSON(t, srv, base, http.MethodPatch, ticketPath, "wf-writer-b", auth.RoleUser, "nx-wb-resolve", map[string]any{"status": "resolved"}); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("helper may not finish the ticket")
	}

	// Deletion is limited to administrators and participants.
	if resp, _ := doTrustJSON(t, srv, base, http.MethodDelete, ticketPath, "wf-writer-c", auth.RoleUser, "nx-wc-delete", nil); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("non-participant delete = %d", resp.StatusCode)
	}

	// Operators endpoint lists only write-capable panel accounts.
	resp, body = doTrustJSON(t, srv, base, http.MethodGet, "/api/panel/tickets/operators", "wf-reader", auth.RoleUser, "nx-ops-1", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("operators = %d", resp.StatusCode)
	}
	names := map[string]bool{}
	for _, item := range body["operators"].([]any) {
		names[item.(map[string]any)["username"].(string)] = true
	}
	if !names["wf-writer-a"] || !names["wf-writer-b"] || names["wf-reader"] || names["wf-viewer"] || names["wf-helpdesk"] {
		t.Fatalf("operators list = %v", names)
	}
}

func TestTicketWorkflowRejectsOrgScopedIdentity(t *testing.T) {
	srv, base := panelGroupTestServer(t, 19942)
	createTrustUser(t, srv, "wf-orguser", auth.RoleUser, "write")
	org := &db.Organization{ID: "org-scope-1", Name: "Ticket Org", Slug: "ticket-org", CreatedAt: time.Now().UTC()}
	if err := srv.db.CreateOrganization(org); err != nil {
		t.Fatal(err)
	}
	if err := srv.db.CreateOrgUser(&db.OrgUser{
		ID: "org-user-scope-1", OrgID: org.ID, Username: "wf-orguser",
		PasswordHash: "hash", Role: db.OrgRoleUser, CreatedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatal(err)
	}
	jwt := auth.NewJWTManager("ticket-org-test-secret", time.Hour)
	srv.SetJWTManager(jwt)

	assertOrgRejection := func(path string) {
		t.Helper()
		token, err := jwt.GenerateOrgToken("wf-orguser", auth.RoleUser, "org-scope-1", time.Hour)
		if err != nil {
			t.Fatal(err)
		}
		req, err := http.NewRequest(http.MethodGet, base+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+token)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("org-scoped %s = %d, want 403", path, resp.StatusCode)
		}
	}
	assertOrgRejection("/api/panel/tickets")
	assertOrgRejection("/api/panel/tickets/operators")

	// The same account reaches the operator surface when it is not org-bound.
	srv.SetPanelTrustSecret(testPanelSecret)
	if resp, _ := doTrustJSON(t, srv, base, http.MethodGet, "/api/panel/tickets", "wf-orguser", auth.RoleUser, "nx-org-global", nil); resp.StatusCode != http.StatusOK {
		t.Fatalf("org user without an org scope = %d, want 200", resp.StatusCode)
	}
}

func TestTicketAttachmentDownloadSecurity(t *testing.T) {
	srv, base := panelGroupTestServer(t, 19943)
	createTrustUser(t, srv, "dl-reader", auth.RoleUser, "read")

	dir := t.TempDir()
	srv.cfg.HelpdeskAttachmentDir = dir

	groups, ok := srv.db.(db.CompanyGroupStore)
	if !ok {
		t.Fatal("company group store unavailable")
	}
	group := &db.CompanyGroup{GUID: "dl-company-1", Slug: "acme-dl", Name: "Acme Download"}
	if err := groups.CreateCompanyGroup(group, ""); err != nil {
		t.Fatal(err)
	}
	store := srv.PanelTicketStore()
	if store == nil {
		t.Fatal("panel ticket store unavailable")
	}
	ticket := &db.PanelTicket{
		Title: "Attachment scope", Status: "open", Priority: "medium", Category: "general",
		CreatedBy: "customer-1", CompanyGUID: group.GUID,
	}
	if err := store.CreatePanelTicket(ticket); err != nil {
		t.Fatal(err)
	}

	content := []byte("verified payload")
	sum := sha256.Sum256(content)

	place := func(t *testing.T, attachment *db.PanelTicketAttachment, body []byte) string {
		t.Helper()
		publicID := uuid.NewString()
		attachment.PublicID = publicID
		attachment.TicketID = ticket.ID
		attachment.CompanyGUID = ticket.CompanyGUID
		ext := strings.ToLower(filepath.Ext(attachment.Filename))
		if body != nil {
			folder := filepath.Join(dir, group.Slug, fmt.Sprint(ticket.ID))
			if err := os.MkdirAll(folder, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(folder, publicID+ext), body, 0o644); err != nil {
				t.Fatal(err)
			}
		}
		if err := store.CreatePanelTicketAttachment(attachment); err != nil {
			t.Fatal(err)
		}
		return publicID
	}

	goodID := place(t, &db.PanelTicketAttachment{
		Filename: "notes.txt", Mimetype: "text/plain", SizeBytes: int64(len(content)),
		StoragePath: filepath.Join("..", "..", "secrets", "trap.txt"),
		Checksum:    hex.EncodeToString(sum[:]), UploadedBy: "operator-1",
	}, content)

	downloadPath := "/api/panel/ticket-attachments/" + goodID + "/download"
	req, err := http.NewRequest(http.MethodGet, base+downloadPath, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-API-Key", testAPIKey)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	payload, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK || string(payload) != string(content) {
		t.Fatalf("download = %d body=%q", resp.StatusCode, payload)
	}
	if got := resp.Header.Get("X-Content-Type-Options"); got != "nosniff" {
		t.Fatalf("nosniff header = %q", got)
	}
	if got := resp.Header.Get("Content-Disposition"); !strings.HasPrefix(got, "attachment") {
		t.Fatalf("disposition = %q", got)
	}
	// The response must never echo the legacy storage path.
	if strings.Contains(string(payload), "secrets") {
		t.Fatal("storage path leaked")
	}

	// A read-only operator may download; a helpdesk-role account may not.
	if resp, _ := doTrustJSON(t, srv, base, http.MethodGet, downloadPath, "dl-reader", auth.RoleUser, "nx-dl-read", nil); resp.StatusCode != http.StatusOK {
		t.Fatalf("reader download = %d", resp.StatusCode)
	}
	if resp, _ := doTrustJSON(t, srv, base, http.MethodGet, downloadPath, "dl-helpdesk", auth.RoleHelpdesk, "nx-dl-hd", nil); resp.StatusCode != http.StatusForbidden && resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("helpdesk download = %d, want rejection", resp.StatusCode)
	}

	badCases := []struct {
		name    string
		row     *db.PanelTicketAttachment
		hasFile []byte
	}{
		{"checksum mismatch", &db.PanelTicketAttachment{Filename: "notes.txt", SizeBytes: int64(len(content)), Checksum: strings.Repeat("0", 64)}, content},
		{"blocked extension", &db.PanelTicketAttachment{Filename: "evil.exe", SizeBytes: int64(len(content)), Checksum: hex.EncodeToString(sum[:])}, content},
		{"missing file", &db.PanelTicketAttachment{Filename: "ghost.txt", SizeBytes: int64(len(content)), Checksum: hex.EncodeToString(sum[:])}, nil},
		{"size mismatch", &db.PanelTicketAttachment{Filename: "wrong-size.txt", SizeBytes: int64(len(content)) + 5, Checksum: hex.EncodeToString(sum[:])}, content},
	}
	for _, bad := range badCases {
		publicID := place(t, bad.row, bad.hasFile)
		path := "/api/panel/ticket-attachments/" + publicID + "/download"
		req, err := http.NewRequest(http.MethodGet, base+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("X-API-Key", testAPIKey)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusNotFound {
			t.Fatalf("%s: status = %d, want uniform 404", bad.name, resp.StatusCode)
		}
	}

	// Traversal attempts in the identifier never reach the filesystem.
	for _, probe := range []string{"..%2f..%2fsecret", "not-a-uuid", ""} {
		path := "/api/panel/ticket-attachments/" + probe + "/download"
		req, err := http.NewRequest(http.MethodGet, base+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("X-API-Key", testAPIKey)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode < 400 {
			t.Fatalf("probe %q accepted with %d", probe, resp.StatusCode)
		}
	}
}
