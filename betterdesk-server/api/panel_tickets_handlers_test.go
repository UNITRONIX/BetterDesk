package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"github.com/unitronix/betterdesk-server/auth"
	"github.com/unitronix/betterdesk-server/db"
)

func TestPanelTicketLifecycle(t *testing.T) {
	_, base := panelGroupTestServer(t, 19931)

	response, body := doPanelJSON(t, http.MethodPost, base+"/api/panel/tickets", map[string]any{
		"title":       "Printer offline",
		"description": "Floor 2",
		"priority":    "high",
		"category":    "hardware",
		"assigned_to": "operator-grp",
	})
	if response.StatusCode != http.StatusCreated {
		t.Fatalf("create status = %d, body = %#v", response.StatusCode, body)
	}
	ticket, ok := body["ticket"].(map[string]any)
	if !ok {
		t.Fatalf("create response omitted ticket: %#v", body)
	}
	id := int64(ticket["id"].(float64))

	response, body = doPanelJSON(t, http.MethodGet, base+"/api/panel/tickets?priority=high&search=Printer", nil)
	if response.StatusCode != http.StatusOK {
		t.Fatalf("list status = %d, body = %#v", response.StatusCode, body)
	}
	tickets := body["tickets"].([]any)
	if len(tickets) != 1 {
		t.Fatalf("expected one matching ticket, got %#v", body["tickets"])
	}

	response, body = doPanelJSON(t, http.MethodPatch, base+"/api/panel/tickets/"+formatTicketID(id), map[string]any{
		"status": "in_progress",
	})
	if response.StatusCode != http.StatusOK || body["success"] != true {
		t.Fatalf("update status = %d, body = %#v", response.StatusCode, body)
	}

	response, body = doPanelJSON(t, http.MethodPost, base+"/api/panel/tickets/"+formatTicketID(id)+"/comments", map[string]any{
		"body": "I am investigating.",
	})
	if response.StatusCode != http.StatusCreated {
		t.Fatalf("comment status = %d, body = %#v", response.StatusCode, body)
	}

	response, body = doPanelJSON(t, http.MethodGet, base+"/api/panel/tickets/"+formatTicketID(id), nil)
	if response.StatusCode != http.StatusOK {
		t.Fatalf("detail status = %d, body = %#v", response.StatusCode, body)
	}
	detail := body["ticket"].(map[string]any)
	if detail["status"] != "in_progress" {
		t.Fatalf("expected updated status, got %#v", detail["status"])
	}
	comments := body["comments"].([]any)
	if len(comments) != 1 {
		t.Fatalf("expected one comment, got %#v", comments)
	}

	response, body = doPanelJSON(t, http.MethodDelete, base+"/api/panel/tickets/"+formatTicketID(id), nil)
	if response.StatusCode != http.StatusOK || body["success"] != true {
		t.Fatalf("delete status = %d, body = %#v", response.StatusCode, body)
	}
	response, body = doPanelJSON(t, http.MethodGet, base+"/api/panel/tickets/"+formatTicketID(id), nil)
	if response.StatusCode != http.StatusNotFound {
		t.Fatalf("expected deleted ticket to be missing, status = %d, body = %#v", response.StatusCode, body)
	}
}

func TestPanelTicketsEnforceDevicePermissions(t *testing.T) {
	srv, base := panelGroupTestServer(t, 19932)
	srv.SetPanelTrustSecret(testPanelSecret)
	if err := srv.db.CreateUser(&db.User{
		Username: "viewer-tickets", PasswordHash: "hash",
		Role: auth.RoleViewer, AuthProvider: db.AuthProviderLocal,
	}); err != nil {
		t.Fatal(err)
	}

	readPath := "/api/panel/tickets"
	readReq := panelTrustRequest(t, http.MethodGet, base+readPath, readPath,
		"viewer-tickets", auth.RoleViewer, "nonce-ticket-read-1", nil)
	readReq.RemoteAddr = "127.0.0.1:5000"
	readResp, err := http.DefaultClient.Do(readReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = readResp.Body.Close()
	if readResp.StatusCode != http.StatusOK {
		t.Fatalf("viewer read status = %d, want 200", readResp.StatusCode)
	}

	writePath := "/api/panel/tickets"
	writeReq := panelTrustRequest(t, http.MethodPost, base+writePath, writePath,
		"viewer-tickets", auth.RoleViewer, "nonce-ticket-write-1", []byte(`{"title":"not allowed"}`))
	writeReq.RemoteAddr = "127.0.0.1:5000"
	writeResp, err := http.DefaultClient.Do(writeReq)
	if err != nil {
		t.Fatal(err)
	}
	defer writeResp.Body.Close()
	var response map[string]any
	_ = json.NewDecoder(writeResp.Body).Decode(&response)
	if writeResp.StatusCode != http.StatusForbidden {
		t.Fatalf("viewer write status = %d, body = %#v", writeResp.StatusCode, response)
	}
}

func formatTicketID(id int64) string {
	return fmt.Sprintf("%d", id)
}
