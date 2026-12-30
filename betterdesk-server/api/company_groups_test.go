package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/unitronix/betterdesk-server/audit"
	"github.com/unitronix/betterdesk-server/auth"
	"github.com/unitronix/betterdesk-server/config"
	"github.com/unitronix/betterdesk-server/db"
	"github.com/unitronix/betterdesk-server/peer"
)

func newCompanyTestServer(t *testing.T, configure func(*config.Config)) (*Server, db.Database) {
	t.Helper()
	database := testSetupDB(t)
	t.Cleanup(func() { database.Close() })
	cfg := config.DefaultConfig()
	if configure != nil {
		configure(cfg)
	}
	srv := New(cfg, database, peer.NewMap(), nil, "test")
	srv.SetAuditLogger(audit.NewLogger(""))
	return srv, database
}

func invokeCompanyHandler(t *testing.T, handler http.HandlerFunc, method, target string, body any, pathValues map[string]string) (*httptest.ResponseRecorder, map[string]any, string) {
	t.Helper()
	var reader *bytes.Reader
	if body == nil {
		reader = bytes.NewReader(nil)
	} else {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		reader = bytes.NewReader(raw)
	}
	req := httptest.NewRequest(method, target, reader)
	req.Header.Set("Content-Type", "application/json")
	ctx := context.WithValue(req.Context(), ctxKeyUsername, "admin")
	ctx = context.WithValue(ctx, ctxKeyRole, auth.RoleSuperAdmin)
	req = req.WithContext(ctx)
	for key, value := range pathValues {
		req.SetPathValue(key, value)
	}
	rec := httptest.NewRecorder()
	handler(rec, req)
	var parsed map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &parsed)
	return rec, parsed, rec.Body.String()
}

func createGroupThroughAPI(t *testing.T, srv *Server, name, slug string, seatLimit int, orgID string) (guid, token string, parsed map[string]any) {
	t.Helper()
	body := map[string]any{"name": name, "slug": slug, "seat_limit": seatLimit}
	if orgID != "" {
		body["organization_id"] = orgID
	}
	rec, parsed, raw := invokeCompanyHandler(t, srv.handlePanelCompanyGroupCreate, http.MethodPost, "/api/panel/company-groups", body, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create company group status = %d body=%s", rec.Code, raw)
	}
	group, _ := parsed["group"].(map[string]any)
	guid, _ = group["guid"].(string)
	token, _ = parsed["download_token"].(string)
	if guid == "" || token == "" {
		t.Fatalf("create company group response missing guid/token: %s", raw)
	}
	return guid, token, parsed
}

func postCompanyEnrollment(t *testing.T, srv *Server, body map[string]any, headers map[string]string) (*httptest.ResponseRecorder, EnrollmentResponse) {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/devices/register", bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	for key, value := range headers {
		req.Header.Set(key, value)
	}
	rec := httptest.NewRecorder()
	srv.handleDeviceRegister(rec, req)
	var resp EnrollmentResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	return rec, resp
}

func TestCompanyGroupAdminLifecycleAndSecretHandling(t *testing.T) {
	srv, database := newCompanyTestServer(t, func(cfg *config.Config) {
		cfg.HelpdeskClientPublicURL = "https://helpdesk.example.test/"
	})
	store := database.(db.CompanyGroupStore)

	// Creating an organization also creates its linked company group and token.
	rec, orgBody, orgRaw := invokeCompanyHandler(t, srv.handleCreateOrg, http.MethodPost, "/api/org", map[string]any{
		"name": "Acme Corp", "slug": "acme-corp", "settings": `{"seat_limit":7}`,
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create org status = %d body=%s", rec.Code, orgRaw)
	}
	orgID, _ := orgBody["id"].(string)
	groupGUID, _ := orgBody["company_group_guid"].(string)
	token, _ := orgBody["company_download_token"].(string)
	downloadPath, _ := orgBody["company_download_path"].(string)
	downloadURL, _ := orgBody["company_download_url"].(string)
	if orgID == "" || groupGUID == "" || token == "" {
		t.Fatalf("org create response missing company group fields: %s", orgRaw)
	}
	if len(token) < 32 {
		t.Fatalf("download token too short: %q", token)
	}
	wantPath := "/company/acme-corp/download/" + token
	if downloadPath != wantPath {
		t.Fatalf("download_path = %q, want %q", downloadPath, wantPath)
	}
	if downloadURL != "https://helpdesk.example.test"+wantPath {
		t.Fatalf("download_url = %q", downloadURL)
	}
	if strings.Contains(orgRaw, "token_hash") || strings.Contains(orgRaw, db.HashCompanyGroupToken(token)) {
		t.Fatalf("org create response leaked token hash: %s", orgRaw)
	}

	stored, err := store.GetCompanyGroup(groupGUID)
	if err != nil || stored == nil {
		t.Fatalf("stored company group: %v %+v", err, stored)
	}
	if stored.TokenHash != db.HashCompanyGroupToken(token) || stored.TokenHash == token {
		t.Fatalf("stored token must be a hash, got %q", stored.TokenHash)
	}
	if stored.SeatLimit != 7 || stored.OrganizationID != orgID || stored.Slug != "acme-corp" {
		t.Fatalf("stored company group = %+v", stored)
	}
	linkedGroup, _ := database.GetDeviceGroup(groupGUID)
	if linkedGroup == nil || linkedGroup.SourceType != "company" || linkedGroup.TeamID != orgID {
		t.Fatalf("linked device group = %+v", linkedGroup)
	}

	// List must not reveal the token or its hash.
	rec, listBody, listRaw := invokeCompanyHandler(t, srv.handlePanelCompanyGroupsList, http.MethodGet, "/api/panel/company-groups", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("list status = %d body=%s", rec.Code, listRaw)
	}
	if strings.Contains(listRaw, "token_hash") || strings.Contains(listRaw, token) || strings.Contains(listRaw, stored.TokenHash) {
		t.Fatalf("list response leaked token material: %s", listRaw)
	}
	if groups, _ := listBody["groups"].([]any); len(groups) != 1 {
		t.Fatalf("list groups = %v, want 1", listBody["groups"])
	}

	// Duplicate slug conflicts.
	rec, _, _ = invokeCompanyHandler(t, srv.handlePanelCompanyGroupCreate, http.MethodPost, "/api/panel/company-groups", map[string]any{
		"name": "Duplicate", "slug": "acme-corp",
	}, nil)
	if rec.Code != http.StatusConflict {
		t.Fatalf("duplicate slug status = %d, want 409", rec.Code)
	}

	// Update group settings.
	rec, updated, raw := invokeCompanyHandler(t, srv.handlePanelCompanyGroupUpdate, http.MethodPut, "/api/panel/company-groups/"+groupGUID, map[string]any{
		"name": "Acme Renamed", "seat_limit": 1, "note": "updated",
	}, map[string]string{"guid": groupGUID})
	if rec.Code != http.StatusOK {
		t.Fatalf("update status = %d body=%s", rec.Code, raw)
	}
	updatedGroup, _ := updated["group"].(map[string]any)
	if updatedGroup["name"] != "Acme Renamed" || updatedGroup["seat_limit"].(float64) != 1 {
		t.Fatalf("updated group = %v", updatedGroup)
	}
	linkedGroup, _ = database.GetDeviceGroup(groupGUID)
	if linkedGroup == nil || linkedGroup.Name != "Acme Renamed" {
		t.Fatalf("generic device group not synced: %+v", linkedGroup)
	}

	// The generic device-group form cannot convert a company group to manual/tag.
	rec, saveBody, saveRaw := invokeCompanyHandler(t, srv.handlePanelDeviceGroupsSave, http.MethodPost, "/api/panel/device-groups", map[string]any{
		"guid": groupGUID, "name": "Acme Via Generic", "source_type": "tag", "tag_filter": "x", "team_id": "other-org",
	}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("generic save status = %d body=%s", rec.Code, saveRaw)
	}
	if saveBody["source_type"] != "company" {
		t.Fatalf("generic save changed company source_type: %v", saveBody)
	}
	stillCompany, _ := database.GetDeviceGroup(groupGUID)
	if stillCompany == nil || stillCompany.SourceType != "company" || stillCompany.TeamID != orgID {
		t.Fatalf("company device group was converted: %+v", stillCompany)
	}
	if group, _ := store.GetCompanyGroup(groupGUID); group == nil || group.Name != "Acme Via Generic" || group.OrganizationID != orgID {
		t.Fatalf("company group metadata not synced: %+v", group)
	}

	// Generic creation must not create a company group.
	rec, createdBody, raw := invokeCompanyHandler(t, srv.handlePanelDeviceGroupsSave, http.MethodPost, "/api/panel/device-groups", map[string]any{
		"name": "Generic", "source_type": "company",
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("generic create status = %d body=%s", rec.Code, raw)
	}
	genericGUID, _ := createdBody["guid"].(string)
	if genericGUID == "" || createdBody["source_type"] == "company" {
		t.Fatalf("generic create response = %v", createdBody)
	}
	if genericCompany, _ := store.GetCompanyGroup(genericGUID); genericCompany != nil {
		t.Fatalf("generic create produced a company group: %+v", genericCompany)
	}

	// Seat limit is enforced when editing company group membership manually.
	rec, _, raw = invokeCompanyHandler(t, srv.handlePanelDeviceGroupPeersPut, http.MethodPut, "/api/panel/device-groups/"+groupGUID+"/peers", map[string]any{
		"peers": []string{"peer-1", "peer-2"},
	}, map[string]string{"guid": groupGUID})
	if rec.Code != http.StatusConflict || !strings.Contains(raw, "seat_limit_exceeded") {
		t.Fatalf("over-limit peers status = %d body=%s", rec.Code, raw)
	}
	rec, _, raw = invokeCompanyHandler(t, srv.handlePanelDeviceGroupPeersPut, http.MethodPut, "/api/panel/device-groups/"+groupGUID+"/peers", map[string]any{
		"peers": []string{"peer-1"},
	}, map[string]string{"guid": groupGUID})
	if rec.Code != http.StatusOK {
		t.Fatalf("within-limit peers status = %d body=%s", rec.Code, raw)
	}
	if orgDevices, _ := database.ListOrgDevices(orgID); len(orgDevices) != 1 || orgDevices[0].DeviceID != "peer-1" {
		t.Fatalf("org devices after membership edit = %+v", orgDevices)
	}

	// Rotate the token: the old token stops resolving, the new one works.
	rec, rotated, raw := invokeCompanyHandler(t, srv.handlePanelCompanyGroupRotateToken, http.MethodPost, "/api/panel/company-groups/"+groupGUID+"/rotate-token", map[string]any{}, map[string]string{"guid": groupGUID})
	if rec.Code != http.StatusOK {
		t.Fatalf("rotate status = %d body=%s", rec.Code, raw)
	}
	newToken, _ := rotated["download_token"].(string)
	if newToken == "" || newToken == token {
		t.Fatalf("rotated token = %q (old %q)", newToken, token)
	}
	if found, _ := store.GetCompanyGroupByTokenHash(db.HashCompanyGroupToken(token)); found != nil {
		t.Fatal("old token still resolves after rotation")
	}
	if found, _ := store.GetCompanyGroupByTokenHash(db.HashCompanyGroupToken(newToken)); found == nil {
		t.Fatal("new token does not resolve after rotation")
	}

	// Revoke the token.
	rec, revokedBody, raw := invokeCompanyHandler(t, srv.handlePanelCompanyGroupRevokeToken, http.MethodPost, "/api/panel/company-groups/"+groupGUID+"/revoke-token", map[string]any{}, map[string]string{"guid": groupGUID})
	if rec.Code != http.StatusOK {
		t.Fatalf("revoke status = %d body=%s", rec.Code, raw)
	}
	revokedGroup, _ := revokedBody["group"].(map[string]any)
	if revokedGroup["token_active"] != false {
		t.Fatalf("revoked group = %v", revokedGroup)
	}
	if found, _ := store.GetCompanyGroupByTokenHash(db.HashCompanyGroupToken(newToken)); found != nil {
		t.Fatal("revoked token still resolves")
	}

	// Audit entries exist and never contain token material.
	actions := []string{"company_group_created", "company_group_updated", "company_group_token_rotated", "company_group_token_revoked"}
	for _, action := range actions {
		events := srv.auditLog.RecentByAction(audit.Action(action), 20)
		if len(events) == 0 {
			t.Errorf("missing audit action %s", action)
		}
		for _, event := range events {
			encoded, _ := json.Marshal(event.Details)
			text := string(encoded)
			for _, secret := range []string{token, newToken, stored.TokenHash} {
				if strings.Contains(text, secret) {
					t.Fatalf("audit %s leaked token material: %s", action, text)
				}
			}
		}
	}

	// Delete removes both the company group and the linked device group.
	rec, _, raw = invokeCompanyHandler(t, srv.handlePanelCompanyGroupDelete, http.MethodDelete, "/api/panel/company-groups/"+groupGUID, nil, map[string]string{"guid": groupGUID})
	if rec.Code != http.StatusOK {
		t.Fatalf("delete status = %d body=%s", rec.Code, raw)
	}
	if group, _ := store.GetCompanyGroup(groupGUID); group != nil {
		t.Fatal("company group still exists after delete")
	}
	if group, _ := database.GetDeviceGroup(groupGUID); group != nil {
		t.Fatal("device group still exists after delete")
	}
}

func TestCompanyEnrollmentAssignsGroupAndRejectsInvalidOrForeign(t *testing.T) {
	srv, database := newCompanyTestServer(t, func(cfg *config.Config) {
		cfg.EnrollmentMode = "open"
	})
	store := database.(db.CompanyGroupStore)

	groupA, tokenA, _ := createGroupThroughAPI(t, srv, "Company A", "company-a", 5, "")
	groupB, tokenB, _ := createGroupThroughAPI(t, srv, "Company B", "company-b", 5, "")

	// Valid token enrolls and assigns the device server-side. Body fields trying
	// to choose a different group are ignored.
	rec, resp := postCompanyEnrollment(t, srv, map[string]any{
		"device_id":          "COMPANY-DEV-1",
		"uuid":               "company-machine-1",
		"hostname":           "host-a",
		"platform":           "windows",
		"company_token":      tokenA,
		"company_group_guid": groupB,
		"company_group_slug": "company-b",
	}, nil)
	if rec.Code != http.StatusOK || resp.Status != "approved" || resp.DeviceToken == "" {
		t.Fatalf("valid company enrollment = %d %+v body=%s", rec.Code, resp, rec.Body.String())
	}
	if owned, _ := store.GetCompanyGroupForDevice("COMPANY-DEV-1"); owned == nil || owned.GUID != groupA {
		t.Fatalf("device group assignment = %+v, want %s", owned, groupA)
	}
	if ownedB, _ := store.GetCompanyGroupForDevice("COMPANY-DEV-1"); ownedB != nil && ownedB.GUID == groupB {
		t.Fatal("device assigned to the body-specified foreign group")
	}
	if strings.Contains(rec.Body.String(), tokenA) || strings.Contains(rec.Body.String(), db.HashCompanyGroupToken(tokenA)) {
		t.Fatalf("enrollment response leaked the company token: %s", rec.Body.String())
	}

	// The same device can re-register while already a member, even when seats fill.
	rec, resp = postCompanyEnrollment(t, srv, map[string]any{
		"device_id": "COMPANY-DEV-1", "uuid": "company-machine-1", "company_token": tokenA,
	}, nil)
	if rec.Code != http.StatusOK || resp.Status != "approved" {
		t.Fatalf("member re-enrollment = %d %+v", rec.Code, resp)
	}
	if count, _ := store.CountCompanyGroupDevices(groupA); count != 1 {
		t.Fatalf("member count = %d, want 1", count)
	}

	// A device attached to Company A cannot be moved to Company B by presenting
	// Company B's download link.
	rec, resp = postCompanyEnrollment(t, srv, map[string]any{
		"device_id": "COMPANY-DEV-1", "uuid": "company-machine-1", "company_token": tokenB,
	}, nil)
	if rec.Code != http.StatusForbidden || resp.Status != "rejected" || resp.Error != "company_token_rejected" {
		t.Fatalf("foreign company enrollment = %d %+v", rec.Code, resp)
	}
	if owned, _ := store.GetCompanyGroupForDevice("COMPANY-DEV-1"); owned == nil || owned.GUID != groupA {
		t.Fatalf("device membership changed after foreign attempt: %+v", owned)
	}

	// Invalid and revoked tokens are rejected with the same generic response,
	// even in open enrollment mode (no fallback queue or auto-approval).
	recInvalid, respInvalid := postCompanyEnrollment(t, srv, map[string]any{
		"device_id": "COMPANY-DEV-2", "uuid": "company-machine-2", "company_token": strings.Repeat("x", 43),
	}, nil)
	if recInvalid.Code != http.StatusForbidden || respInvalid.Error != "company_token_rejected" {
		t.Fatalf("invalid token response = %d %+v", recInvalid.Code, respInvalid)
	}
	if peerRow, _ := database.GetPeer("COMPANY-DEV-2"); peerRow != nil {
		t.Fatal("invalid token created a peer")
	}
	if pending, _ := database.GetConfig(pendingDevicePrefix + "COMPANY-DEV-2"); pending != "" {
		t.Fatal("invalid token queued a pending device")
	}

	rec, _, raw := invokeCompanyHandler(t, srv.handlePanelCompanyGroupRevokeToken, http.MethodPost, "/api/panel/company-groups/"+groupB+"/revoke-token", map[string]any{}, map[string]string{"guid": groupB})
	if rec.Code != http.StatusOK {
		t.Fatalf("revoke status = %d body=%s", rec.Code, raw)
	}
	recRevoked, respRevoked := postCompanyEnrollment(t, srv, map[string]any{
		"device_id": "COMPANY-DEV-2", "uuid": "company-machine-2", "company_token": tokenB,
	}, nil)
	if recRevoked.Code != http.StatusForbidden || respRevoked.Error != "company_token_rejected" {
		t.Fatalf("revoked token response = %d %+v", recRevoked.Code, respRevoked)
	}
	if respInvalid.Error != respRevoked.Error || respInvalid.Message != respRevoked.Message || recInvalid.Code != recRevoked.Code {
		t.Fatalf("invalid/revoked rejections differ: %+v vs %+v", respInvalid, respRevoked)
	}

	// Rotation invalidates the old link and accepts the new one. Header delivery
	// works as well as the JSON body field.
	rec, rotated, raw := invokeCompanyHandler(t, srv.handlePanelCompanyGroupRotateToken, http.MethodPost, "/api/panel/company-groups/"+groupA+"/rotate-token", map[string]any{}, map[string]string{"guid": groupA})
	if rec.Code != http.StatusOK {
		t.Fatalf("rotate status = %d body=%s", rec.Code, raw)
	}
	rotatedToken, _ := rotated["download_token"].(string)
	rec, resp = postCompanyEnrollment(t, srv, map[string]any{
		"device_id": "COMPANY-DEV-3", "uuid": "company-machine-3", "company_token": tokenA,
	}, nil)
	if rec.Code != http.StatusForbidden || resp.Error != "company_token_rejected" {
		t.Fatalf("old token after rotation = %d %+v", rec.Code, resp)
	}
	rec, resp = postCompanyEnrollment(t, srv, map[string]any{
		"device_id": "COMPANY-DEV-3", "uuid": "company-machine-3",
	}, map[string]string{"X-BD-Company-Token": rotatedToken})
	if rec.Code != http.StatusOK || resp.Status != "approved" {
		t.Fatalf("new token via header = %d %+v body=%s", rec.Code, resp, rec.Body.String())
	}
	if owned, _ := store.GetCompanyGroupForDevice("COMPANY-DEV-3"); owned == nil || owned.GUID != groupA {
		t.Fatalf("header token assignment = %+v", owned)
	}
}

func TestCompanyEnrollmentSeatLimitQueuesPendingAndApprovalAssigns(t *testing.T) {
	srv, database := newCompanyTestServer(t, func(cfg *config.Config) {
		cfg.EnrollmentMode = "open"
	})
	store := database.(db.CompanyGroupStore)
	groupGUID, token, _ := createGroupThroughAPI(t, srv, "Limited", "limited", 1, "")

	rec, resp := postCompanyEnrollment(t, srv, map[string]any{
		"device_id": "SEAT-DEV-1", "uuid": "seat-machine-1", "company_token": token,
	}, nil)
	if rec.Code != http.StatusOK || resp.Status != "approved" {
		t.Fatalf("first seat enrollment = %d %+v", rec.Code, resp)
	}
	if owned, _ := store.GetCompanyGroupForDevice("SEAT-DEV-1"); owned == nil || owned.GUID != groupGUID {
		t.Fatalf("first seat assignment = %+v", owned)
	}

	// Second device exceeds the seat limit: no peer, no token, generic pending.
	rec, resp = postCompanyEnrollment(t, srv, map[string]any{
		"device_id": "SEAT-DEV-2", "uuid": "seat-machine-2", "hostname": "over-limit", "platform": "windows", "company_token": token,
	}, nil)
	if rec.Code != http.StatusAccepted || resp.Status != "pending" || resp.DeviceToken != "" {
		t.Fatalf("over-limit enrollment = %d %+v body=%s", rec.Code, resp, rec.Body.String())
	}
	if peerRow, _ := database.GetPeer("SEAT-DEV-2"); peerRow != nil {
		t.Fatal("over-limit enrollment created a peer")
	}
	if owned, _ := store.GetCompanyGroupForDevice("SEAT-DEV-2"); owned != nil {
		t.Fatalf("over-limit device was assigned to group: %+v", owned)
	}
	pendingRaw, _ := database.GetConfig(pendingDevicePrefix + "SEAT-DEV-2")
	if pendingRaw == "" || strings.Contains(pendingRaw, token) {
		t.Fatalf("pending metadata missing group or leaked raw token: %s", pendingRaw)
	}
	meta := parsePendingEnrollmentMeta(pendingRaw)
	if meta.CompanyGroupGUID != groupGUID || meta.CompanyGroupSlug != "limited" {
		t.Fatalf("pending company metadata = %+v", meta)
	}

	// Status poll stays pending while waiting for approval.
	statusReq := httptest.NewRequest(http.MethodGet, "/api/devices/register/status?device_id=SEAT-DEV-2", nil)
	statusRec := httptest.NewRecorder()
	srv.handleDeviceRegisterStatus(statusRec, statusReq)
	var statusResp EnrollmentResponse
	_ = json.Unmarshal(statusRec.Body.Bytes(), &statusResp)
	if statusRec.Code != http.StatusOK || statusResp.Status != "pending" {
		t.Fatalf("pending status = %d %+v", statusRec.Code, statusResp)
	}

	// Admin approval assigns the over-limit device and records the overage audit.
	rec, approved, raw := invokeCompanyHandler(t, srv.handleApproveDevice, http.MethodPost, "/api/enrollment/approve/SEAT-DEV-2", map[string]any{}, map[string]string{"id": "SEAT-DEV-2"})
	if rec.Code != http.StatusOK || approved["success"] != true {
		t.Fatalf("approve status = %d body=%s", rec.Code, raw)
	}
	if approved["company_group_guid"] != groupGUID {
		t.Fatalf("approve response missing company group: %v", approved)
	}
	if peerRow, _ := database.GetPeer("SEAT-DEV-2"); peerRow == nil {
		t.Fatal("approval did not create the peer")
	}
	if owned, _ := store.GetCompanyGroupForDevice("SEAT-DEV-2"); owned == nil || owned.GUID != groupGUID {
		t.Fatalf("approval did not assign company group: %+v", owned)
	}
	if count, _ := store.CountCompanyGroupDevices(groupGUID); count != 2 {
		t.Fatalf("company group count after overage approval = %d, want 2", count)
	}
	decisionRaw, _ := database.GetConfig(enrollmentDecisionPrefix + "SEAT-DEV-2")
	if decisionRaw == "" || strings.Contains(decisionRaw, token) {
		t.Fatalf("decision record = %q", decisionRaw)
	}
	var decision enrollmentDecision
	if json.Unmarshal([]byte(decisionRaw), &decision) != nil || decision.CompanyGroupGUID != groupGUID || decision.Status != "approved" {
		t.Fatalf("decision = %+v", decision)
	}
	approvals := srv.auditLog.RecentByAction("device_approved", 10)
	if len(approvals) == 0 {
		t.Fatal("missing device_approved audit event")
	}
	details := approvals[0].Details
	if details["company_group_guid"] != groupGUID || details["over_limit"] != "true" || details["seat_limit"] != "1" {
		t.Fatalf("approval audit details = %+v", details)
	}
	if strings.Contains(details["company_group_slug"], token) {
		t.Fatalf("approval audit leaked token: %+v", details)
	}

	// An existing peer that is not yet a member also waits for approval when
	// the company is full and reports pending even though a peer row exists.
	if err := database.UpsertPeer(&db.Peer{ID: "SEAT-EXISTING", UUID: "existing-machine", Hostname: "existing"}); err != nil {
		t.Fatal(err)
	}
	rec, resp = postCompanyEnrollment(t, srv, map[string]any{
		"device_id": "SEAT-EXISTING", "uuid": "existing-machine", "company_token": token,
	}, nil)
	if rec.Code != http.StatusAccepted || resp.Status != "pending" {
		t.Fatalf("existing over-limit enrollment = %d %+v", rec.Code, resp)
	}
	statusReq = httptest.NewRequest(http.MethodGet, "/api/devices/register/status?device_id=SEAT-EXISTING", nil)
	statusRec = httptest.NewRecorder()
	srv.handleDeviceRegisterStatus(statusRec, statusReq)
	_ = json.Unmarshal(statusRec.Body.Bytes(), &statusResp)
	if statusRec.Code != http.StatusOK || statusResp.Status != "pending" {
		t.Fatalf("existing peer pending status = %d %+v", statusRec.Code, statusResp)
	}
}

func TestOrganizationCompaniesGroupSyncAndLimits(t *testing.T) {
	srv, database := newCompanyTestServer(t, nil)
	store := database.(db.CompanyGroupStore)

	rec, orgBody, raw := invokeCompanyHandler(t, srv.handleCreateOrg, http.MethodPost, "/api/org", map[string]any{
		"name": "Branch", "slug": "branch-co", "settings": `{"seat_limit":1}`,
	}, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create org = %d body=%s", rec.Code, raw)
	}
	orgID, _ := orgBody["id"].(string)
	groupGUID, _ := orgBody["company_group_guid"].(string)
	if orgID == "" || groupGUID == "" {
		t.Fatalf("org create missing company group: %s", raw)
	}

	// First device assignment fits the seat limit and mirrors group membership.
	rec, _, raw = invokeCompanyHandler(t, srv.handleAssignOrgDevice, http.MethodPost, "/api/org/"+orgID+"/devices", map[string]any{
		"device_id": "ORG-DEV-1", "department": "Support",
	}, map[string]string{"id": orgID})
	if rec.Code != http.StatusCreated {
		t.Fatalf("assign first org device = %d body=%s", rec.Code, raw)
	}
	if owned, _ := store.GetCompanyGroupForDevice("ORG-DEV-1"); owned == nil || owned.GUID != groupGUID {
		t.Fatalf("org device membership = %+v", owned)
	}

	// Second assignment is blocked by the company seat limit before touching org_devices.
	rec, _, raw = invokeCompanyHandler(t, srv.handleAssignOrgDevice, http.MethodPost, "/api/org/"+orgID+"/devices", map[string]any{
		"device_id": "ORG-DEV-2",
	}, map[string]string{"id": orgID})
	if rec.Code != http.StatusConflict || !strings.Contains(raw, "seat_limit_exceeded") {
		t.Fatalf("assign over limit = %d body=%s", rec.Code, raw)
	}
	if owned, _ := store.GetCompanyGroupForDevice("ORG-DEV-2"); owned != nil {
		t.Fatal("over-limit org device was added to company group")
	}
	if devices, _ := database.ListOrgDevices(orgID); len(devices) != 1 {
		t.Fatalf("org devices after rejected assign = %+v", devices)
	}

	// Unassign mirrors group membership removal.
	rec, _, raw = invokeCompanyHandler(t, srv.handleUnassignOrgDevice, http.MethodDelete, "/api/org/"+orgID+"/devices/ORG-DEV-1", nil, map[string]string{"id": orgID, "did": "ORG-DEV-1"})
	if rec.Code != http.StatusNoContent {
		t.Fatalf("unassign org device = %d body=%s", rec.Code, raw)
	}
	if owned, _ := store.GetCompanyGroupForDevice("ORG-DEV-1"); owned != nil {
		t.Fatalf("org device still in company group after unassign: %+v", owned)
	}

	// Renaming the organization updates the linked company group.
	rec, _, raw = invokeCompanyHandler(t, srv.handleUpdateOrg, http.MethodPut, "/api/org/"+orgID, map[string]any{
		"name": "Branch Renamed",
	}, map[string]string{"id": orgID})
	if rec.Code != http.StatusOK {
		t.Fatalf("update org = %d body=%s", rec.Code, raw)
	}
	group, _ := store.GetCompanyGroup(groupGUID)
	if group == nil || group.Name != "Branch Renamed" {
		t.Fatalf("company group after org rename = %+v", group)
	}

	// Deleting the organization keeps the company group but unlinks it.
	rec, _, raw = invokeCompanyHandler(t, srv.handleDeleteOrg, http.MethodDelete, "/api/org/"+orgID, nil, map[string]string{"id": orgID})
	if rec.Code != http.StatusNoContent {
		t.Fatalf("delete org = %d body=%s", rec.Code, raw)
	}
	group, _ = store.GetCompanyGroup(groupGUID)
	if group == nil || group.OrganizationID != "" {
		t.Fatalf("company group after org delete = %+v", group)
	}
}

func TestCompanyDownloadTokenHeaderRejectedShape(t *testing.T) {
	srv, database := newCompanyTestServer(t, func(cfg *config.Config) { cfg.EnrollmentMode = "open" })
	_ = database
	rec, resp := postCompanyEnrollment(t, srv, map[string]any{
		"device_id": "BAD-TOKEN-SHAPE", "uuid": "bad-shape-machine",
	}, map[string]string{"X-BD-Company-Token": url.QueryEscape("short token with spaces")})
	if rec.Code != http.StatusForbidden || resp.Error != "company_token_rejected" {
		t.Fatalf("malformed header token = %d %+v", rec.Code, resp)
	}
}
