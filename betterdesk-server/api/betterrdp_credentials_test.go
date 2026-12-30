package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/unitronix/betterdesk-server/db"
)

func betterRdpCredentialRequest(t *testing.T, method, deviceID string, body any, user *db.User, role string) *http.Request {
	t.Helper()
	var reader *strings.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		reader = strings.NewReader(string(raw))
	} else {
		reader = strings.NewReader("")
	}
	req := httptest.NewRequest(method, "/api/account/betterrdp-credentials/"+deviceID, reader)
	req.RemoteAddr = "203.0.113.7:12345"
	req.SetPathValue("deviceId", deviceID)
	if user != nil {
		req = withAccount(req, user, role)
	}
	return req
}

func TestBetterRdpCredentialRoundTrip(t *testing.T) {
	database := testSetupDB(t)
	defer database.Close()

	user := &db.User{Username: "operator1", PasswordHash: "x", Role: "operator"}
	if err := database.CreateUser(user); err != nil {
		t.Fatal(err)
	}
	other := &db.User{Username: "operator2", PasswordHash: "x", Role: "operator"}
	if err := database.CreateUser(other); err != nil {
		t.Fatal(err)
	}
	deviceID := "BRDP-VAULT01"
	if err := database.UpsertPeer(&db.Peer{ID: deviceID, DeviceType: "betterrdp", Hostname: "lab-win", Status: "ONLINE"}); err != nil {
		t.Fatal(err)
	}
	if err := database.CreateOrganization(&db.Organization{
		ID: "org-brdp", Name: "BRDP Lab", Slug: "brdp-lab", CreatedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := database.LinkUserToOrg("org-brdp", user.ID, db.OrgRoleOperator); err != nil {
		t.Fatal(err)
	}
	if _, err := database.LinkUserToOrg("org-brdp", other.ID, db.OrgRoleOperator); err != nil {
		t.Fatal(err)
	}
	if err := database.AssignDeviceToOrg(&db.OrgDevice{OrgID: "org-brdp", DeviceID: deviceID}); err != nil {
		t.Fatal(err)
	}

	srv := testVaultServer(t, database)
	srv.cfg.BetterRdpEnabled = true

	// Nothing saved yet.
	rec := httptest.NewRecorder()
	srv.handleGetBetterRdpCredential(rec, betterRdpCredentialRequest(t, http.MethodGet, deviceID, nil, user, "operator"))
	if rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), `"saved":false`) {
		t.Fatalf("empty get status %d body %s", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("Cache-Control = %q, want no-store", rec.Header().Get("Cache-Control"))
	}

	rec = httptest.NewRecorder()
	srv.handlePutBetterRdpCredential(rec, betterRdpCredentialRequest(t, http.MethodPut, deviceID, map[string]string{
		"username": `LAB\alice`,
		"password": "s3cret-password",
	}, user, "operator"))
	if rec.Code != http.StatusOK {
		t.Fatalf("put status %d body %s", rec.Code, rec.Body.String())
	}

	row, err := database.GetUserBetterRdpCredential(user.ID, deviceID)
	if err != nil || row == nil {
		t.Fatalf("stored row: %v, %v", row, err)
	}
	if row.Ciphertext == "" || row.Nonce == "" || row.KeyID == "" {
		t.Fatalf("incomplete ciphertext row: %+v", row)
	}
	if strings.Contains(row.Ciphertext, "s3cret-password") || strings.Contains(row.Ciphertext, "alice") {
		t.Fatalf("plaintext leaked into ciphertext: %q", row.Ciphertext)
	}
	if _, err := srv.peerVault.OpenAAD(row.Nonce, row.Ciphertext, row.KeyID, betterRdpCredentialAAD(other.ID, deviceID)); err == nil {
		t.Fatal("credential opened with a different account's AAD")
	}
	if _, err := srv.peerVault.OpenAAD(row.Nonce, row.Ciphertext, row.KeyID, betterRdpCredentialAAD(user.ID, "BRDP-OTHER")); err == nil {
		t.Fatal("credential opened with a different device's AAD")
	}

	// Another account does not see or inherit the first account's secret.
	rec = httptest.NewRecorder()
	srv.handleGetBetterRdpCredential(rec, betterRdpCredentialRequest(t, http.MethodGet, deviceID, nil, other, "operator"))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("other account get status %d body %s", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	srv.handleGetBetterRdpCredential(rec, betterRdpCredentialRequest(t, http.MethodGet, deviceID, nil, user, "operator"))
	if rec.Code != http.StatusOK {
		t.Fatalf("get status %d body %s", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("get Cache-Control = %q", rec.Header().Get("Cache-Control"))
	}
	var got struct {
		Saved    bool   `json:"saved"`
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if !got.Saved || got.Username != `LAB\alice` || got.Password != "s3cret-password" {
		t.Fatalf("unexpected get payload: %s", rec.Body.String())
	}

	// Updating replaces the previous credential; clearing removes it.
	rec = httptest.NewRecorder()
	srv.handlePutBetterRdpCredential(rec, betterRdpCredentialRequest(t, http.MethodPut, deviceID, map[string]string{
		"username": "bob",
		"password": "new-password",
	}, user, "operator"))
	if rec.Code != http.StatusOK {
		t.Fatalf("second put status %d body %s", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	srv.handleGetBetterRdpCredential(rec, betterRdpCredentialRequest(t, http.MethodGet, deviceID, nil, user, "operator"))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"username":"bob"`) ||
		!strings.Contains(rec.Body.String(), `"password":"new-password"`) {
		t.Fatalf("updated get status %d body %s", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	srv.handleDeleteBetterRdpCredential(rec, betterRdpCredentialRequest(t, http.MethodDelete, deviceID, nil, user, "operator"))
	if rec.Code != http.StatusOK {
		t.Fatalf("delete status %d body %s", rec.Code, rec.Body.String())
	}
	row, err = database.GetUserBetterRdpCredential(user.ID, deviceID)
	if err != nil || row != nil {
		t.Fatalf("row after delete: %+v, %v", row, err)
	}
}

func TestBetterRdpCredentialAccessRules(t *testing.T) {
	database := testSetupDB(t)
	defer database.Close()

	user := &db.User{Username: "operator1", PasswordHash: "x", Role: "operator"}
	if err := database.CreateUser(user); err != nil {
		t.Fatal(err)
	}
	deviceID := "BRDP-ACCESS01"
	if err := database.UpsertPeer(&db.Peer{ID: deviceID, DeviceType: "betterrdp", Hostname: "lab-win", Status: "ONLINE"}); err != nil {
		t.Fatal(err)
	}
	srv := testVaultServer(t, database)
	srv.cfg.BetterRdpEnabled = true

	// API keys are not accounts and cannot reach the private vault.
	req := httptest.NewRequest(http.MethodGet, "/api/account/betterrdp-credentials/"+deviceID, nil)
	req.SetPathValue("deviceId", deviceID)
	req = req.WithContext(context.WithValue(req.Context(), ctxKeyUsername, "apikey:test"))
	rec := httptest.NewRecorder()
	srv.handleGetBetterRdpCredential(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("api key get status %d body %s", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("rejected response Cache-Control = %q", rec.Header().Get("Cache-Control"))
	}

	// Org-scoped operators only reach devices assigned to their organization.
	orgReq := betterRdpCredentialRequest(t, http.MethodPut, deviceID, map[string]string{
		"username": "alice", "password": "secret",
	}, user, "operator")
	orgReq = orgReq.WithContext(context.WithValue(orgReq.Context(), ctxKeyOrgID, "org-without-device"))
	rec = httptest.NewRecorder()
	srv.handlePutBetterRdpCredential(rec, orgReq)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("out-of-org put status %d body %s", rec.Code, rec.Body.String())
	}

	// Only paired BetterRDP devices have BetterRDP credentials.
	otherDevice := "RUSTDESK-PEER"
	if err := database.UpsertPeer(&db.Peer{ID: otherDevice, DeviceType: "rustdesk", Status: "ONLINE"}); err != nil {
		t.Fatal(err)
	}
	rec = httptest.NewRecorder()
	srv.handleGetBetterRdpCredential(rec, betterRdpCredentialRequest(t, http.MethodGet, otherDevice, nil, user, "operator"))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("non-betterrdp get status %d body %s", rec.Code, rec.Body.String())
	}

	// Banned devices cannot be read or written.
	if err := database.BanPeer(deviceID, "test"); err != nil {
		t.Fatal(err)
	}
	rec = httptest.NewRecorder()
	srv.handlePutBetterRdpCredential(rec, betterRdpCredentialRequest(t, http.MethodPut, deviceID, map[string]string{
		"username": "alice", "password": "secret",
	}, user, "operator"))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("banned device put status %d body %s", rec.Code, rec.Body.String())
	}

	if err := database.UnbanPeer(deviceID); err != nil {
		t.Fatal(err)
	}
	srv.cfg.BetterRdpEnabled = false
	rec = httptest.NewRecorder()
	srv.handleGetBetterRdpCredential(rec, betterRdpCredentialRequest(t, http.MethodGet, deviceID, nil, user, "operator"))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("disabled feature get status %d body %s", rec.Code, rec.Body.String())
	}
}

func TestRevokeBetterRdpAccessClosesHubAndClearsCredentials(t *testing.T) {
	database := testSetupDB(t)
	defer database.Close()

	user := &db.User{Username: "operator1", PasswordHash: "x", Role: "operator"}
	if err := database.CreateUser(user); err != nil {
		t.Fatal(err)
	}
	deviceID := "BRDP-REVOKE01"
	if err := database.UpsertPeer(&db.Peer{ID: deviceID, DeviceType: "betterrdp", Hostname: "lab-win", Status: "ONLINE"}); err != nil {
		t.Fatal(err)
	}
	vaultSrv := testVaultServer(t, database)
	n, c, kid, err := vaultSrv.peerVault.SealAAD(`{"version":1,"username":"alice","password":"secret"}`,
		betterRdpCredentialAAD(user.ID, deviceID))
	if err != nil {
		t.Fatal(err)
	}
	if err := database.SaveUserBetterRdpCredential(&db.UserBetterRdpCredential{
		UserID: user.ID, DeviceID: deviceID, Ciphertext: c, Nonce: n, KeyID: kid,
	}); err != nil {
		t.Fatal(err)
	}

	agentCtx, agentCancel := context.WithCancel(context.Background())
	viewerCtx, viewerCancel := context.WithCancel(context.Background())
	agent, _ := betterRdpHubState.registerAgent(deviceID, nil, agentCtx, agentCancel)
	_, _, ok := betterRdpHubState.registerViewer(deviceID, nil, viewerCtx, viewerCancel)
	if !ok {
		t.Fatal("viewer registration failed")
	}
	defer func() {
		betterRdpHubState.revokeDevice(deviceID)
		if current := betterRdpHubState.agentFor(deviceID); current == agent {
			betterRdpHubState.unregisterAgent(agent)
		}
	}()

	if !betterRdpHubState.connected(deviceID) || betterRdpHubState.sessionCount(deviceID) != 1 {
		t.Fatal("hub did not record agent and viewer")
	}

	vaultSrv.revokeBetterRdpAccess(deviceID)

	if betterRdpHubState.connected(deviceID) {
		t.Fatal("agent channel still registered after revoke")
	}
	if betterRdpHubState.sessionCount(deviceID) != 0 {
		t.Fatal("viewer channel still registered after revoke")
	}
	if agentCtx.Err() == nil || viewerCtx.Err() == nil {
		t.Fatal("revoke did not cancel agent and viewer contexts")
	}
	row, err := database.GetUserBetterRdpCredential(user.ID, deviceID)
	if err != nil || row != nil {
		t.Fatalf("saved credential survived device removal: %+v, %v", row, err)
	}
}
