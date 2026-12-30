package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/unitronix/betterdesk-server/config"
	"github.com/unitronix/betterdesk-server/crypto/peervault"
	"github.com/unitronix/betterdesk-server/db"
	"github.com/unitronix/betterdesk-server/peer"
)

func testVaultServer(t *testing.T, database db.Database) *Server {
	t.Helper()
	cfg := config.DefaultConfig()
	cfg.OrgPeerVaultKey = "test-secret-at-least-16b"
	srv := New(cfg, database, peer.NewMap(), nil, "test")
	v, err := peervault.New(cfg.OrgPeerVaultKey)
	if err != nil {
		t.Fatal(err)
	}
	srv.peerVault = v
	return srv
}

func withAccount(r *http.Request, user *db.User, role string) *http.Request {
	ctx := context.WithValue(r.Context(), ctxKeyUsername, user.Username)
	ctx = context.WithValue(ctx, ctxKeyRole, role)
	ctx = context.WithValue(ctx, ctxKeyUser, user)
	return r.WithContext(ctx)
}

func TestSharedAddressBookPasswordsStayInProfile(t *testing.T) {
	database := testSetupDB(t)
	defer database.Close()

	org := &db.Organization{ID: "org-ab", Name: "Lab", Slug: "lab", CreatedAt: time.Now().UTC()}
	if err := database.CreateOrganization(org); err != nil {
		t.Fatal(err)
	}
	owner := &db.User{Username: "owner", PasswordHash: "x", Role: "operator"}
	other := &db.User{Username: "other", PasswordHash: "x", Role: "operator"}
	if err := database.CreateUser(owner); err != nil {
		t.Fatal(err)
	}
	if err := database.CreateUser(other); err != nil {
		t.Fatal(err)
	}
	if _, err := database.LinkUserToOrg(org.ID, owner.ID, db.OrgRoleOperator); err != nil {
		t.Fatal(err)
	}
	if err := database.SetOrgSetting(org.ID, orgSharedAddressBookEnabledKey, "true"); err != nil {
		t.Fatal(err)
	}
	if err := database.UpsertPeer(&db.Peer{ID: "123456789", Hostname: "lab-pc", Status: "ONLINE"}); err != nil {
		t.Fatal(err)
	}
	if err := database.AssignDeviceToOrg(&db.OrgDevice{OrgID: org.ID, DeviceID: "123456789"}); err != nil {
		t.Fatal(err)
	}
	if err := database.SaveAddressBook(owner.Username, "legacy", `{"peers":[{"id":"123456789","alias":"Mine","password":"personal-secret","hash":"h"}],"tags":["Desk"]}`); err != nil {
		t.Fatal(err)
	}
	orgJSON := `{"peers":[{"id":"123456789","alias":"Lab"},{"id":"NOTEXIST","alias":"Ghost","password":"nope"}],"tags":["Fleet"]}`
	if err := database.SaveOrgAddressBook(org.ID, "legacy", orgJSON, "owner"); err != nil {
		t.Fatal(err)
	}

	srv := testVaultServer(t, database)
	n, c, kid, err := srv.peerVault.Seal("org-secret")
	if err != nil {
		t.Fatal(err)
	}
	if err := database.SaveOrgPeerCredential(&db.OrgPeerCredential{
		OrgID: org.ID, PeerID: "123456789", Ciphertext: c, Nonce: n, KeyID: kid, UpdatedBy: "owner",
	}); err != nil {
		t.Fatal(err)
	}
	un, uc, uk, err := srv.peerVault.SealAAD("mine-secret", userPeerAAD(owner.ID, "123456789"))
	if err != nil {
		t.Fatal(err)
	}
	if err := database.SaveUserPeerCredential(&db.UserPeerCredential{
		UserID: owner.ID, PeerID: "123456789", Ciphertext: uc, Nonce: un, KeyID: uk,
	}); err != nil {
		t.Fatal(err)
	}

	personal := httptest.NewRequest(http.MethodPost, "/api/ab/personal", nil)
	personal = withAccount(personal, owner, "operator")
	prec := httptest.NewRecorder()
	srv.handleClientAddressBookPersonal(prec, personal)
	if prec.Code != http.StatusOK {
		t.Fatalf("personal probe status %d body %s", prec.Code, prec.Body.String())
	}
	var guidBody map[string]string
	if err := json.Unmarshal(prec.Body.Bytes(), &guidBody); err != nil {
		t.Fatal(err)
	}
	if guidBody["guid"] == "" {
		t.Fatal("missing personal guid")
	}

	profilesReq := httptest.NewRequest(http.MethodPost, "/api/ab/shared/profiles?current=1&pageSize=100", nil)
	profilesReq = withAccount(profilesReq, owner, "operator")
	profilesRec := httptest.NewRecorder()
	srv.handleAbSharedProfiles(profilesRec, profilesReq)
	if profilesRec.Code != http.StatusOK {
		t.Fatalf("profiles %d %s", profilesRec.Code, profilesRec.Body.String())
	}
	var profiles struct {
		Total int              `json:"total"`
		Data  []map[string]any `json:"data"`
	}
	if err := json.Unmarshal(profilesRec.Body.Bytes(), &profiles); err != nil {
		t.Fatal(err)
	}
	if profiles.Total != 2 {
		t.Fatalf("profiles total %d", profiles.Total)
	}
	var orgGuid, vaultGuid string
	for _, p := range profiles.Data {
		if p["rule"] != float64(abShareRead) {
			t.Fatalf("profile not read-only: %v", p["rule"])
		}
		switch p["name"] {
		case "Lab":
			orgGuid, _ = p["guid"].(string)
		case abVaultName:
			vaultGuid, _ = p["guid"].(string)
		}
	}
	if orgGuid == "" || vaultGuid == "" {
		t.Fatalf("missing profile guids: %#v", profiles.Data)
	}

	orgPeers := postPeers(t, srv, owner, "operator", orgGuid)
	if len(orgPeers) != 1 {
		t.Fatalf("org peers = %d, want 1 (unknown id dropped)", len(orgPeers))
	}
	if orgPeers[0]["password"] != "org-secret" {
		t.Fatalf("org password = %v", orgPeers[0]["password"])
	}
	if _, ok := orgPeers[0]["id"]; !ok || orgPeers[0]["id"] == "NOTEXIST" {
		t.Fatal("unknown peer leaked")
	}

	personalPeers := postPeers(t, srv, owner, "operator", guidBody["guid"])
	if len(personalPeers) != 1 {
		t.Fatalf("personal peers %d", len(personalPeers))
	}
	if _, ok := personalPeers[0]["password"]; ok {
		t.Fatal("personal book must not carry a password")
	}
	if _, ok := personalPeers[0]["hash"]; ok {
		t.Fatal("personal book must not carry a hash")
	}

	vaultPeers := postPeers(t, srv, owner, "operator", vaultGuid)
	if len(vaultPeers) != 1 || vaultPeers[0]["password"] != "mine-secret" {
		t.Fatalf("vault peers %#v", vaultPeers)
	}

	stored, err := database.GetOrgAddressBook(org.ID, "legacy")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(stored, "org-secret") || strings.Contains(stored, "mine-secret") {
		t.Fatalf("injected secret persisted in org JSON: %s", stored)
	}

	foreign := httptest.NewRequest(http.MethodPost, "/api/ab/peers?ab="+orgGuid, nil)
	foreign = withAccount(foreign, other, "operator")
	frec := httptest.NewRecorder()
	srv.handleAbPeers(frec, foreign)
	if frec.Code != http.StatusNotFound {
		t.Fatalf("foreign guid status %d", frec.Code)
	}

	proPeers := postPeers(t, srv, owner, "pro", orgGuid)
	if len(proPeers) != 0 {
		t.Fatalf("pro role saw %d org peers", len(proPeers))
	}

	listReq := httptest.NewRequest(http.MethodGet, "/api/account/peer-passwords", nil)
	listReq = withAccount(listReq, owner, "operator")
	listRec := httptest.NewRecorder()
	srv.handleListUserPeerPasswords(listRec, listReq)
	if strings.Contains(listRec.Body.String(), "mine-secret") || strings.Contains(listRec.Body.String(), `"password"`) {
		t.Fatalf("list leaked a secret: %s", listRec.Body.String())
	}

	tagsReq := httptest.NewRequest(http.MethodPost, "/api/ab/tags/"+orgGuid, nil)
	tagsReq.SetPathValue("guid", orgGuid)
	tagsReq = withAccount(tagsReq, owner, "operator")
	tagsRec := httptest.NewRecorder()
	srv.handleAbTagsByGuid(tagsRec, tagsReq)
	if tagsRec.Code != http.StatusOK {
		t.Fatalf("tags %d %s", tagsRec.Code, tagsRec.Body.String())
	}

	reject := httptest.NewRequest(http.MethodPut, "/api/ab/peer/update/"+orgGuid, strings.NewReader(`{"id":"123456789","password":"written"}`))
	reject = withAccount(reject, owner, "operator")
	rejectRec := httptest.NewRecorder()
	srv.handleRejectAbPeerUpdate(rejectRec, reject)
	if rejectRec.Code != http.StatusForbidden {
		t.Fatalf("update status %d", rejectRec.Code)
	}
	stored, _ = database.GetOrgAddressBook(org.ID, "legacy")
	if strings.Contains(stored, "written") {
		t.Fatal("peer update persisted a password")
	}
}

func postPeers(t *testing.T, srv *Server, user *db.User, role, guid string) []map[string]any {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/ab/peers?current=1&pageSize=100&ab="+guid, nil)
	req = withAccount(req, user, role)
	rec := httptest.NewRecorder()
	srv.handleAbPeers(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("peers %s status %d body %s", guid, rec.Code, rec.Body.String())
	}
	var body struct {
		Data []map[string]any `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	return body.Data
}
