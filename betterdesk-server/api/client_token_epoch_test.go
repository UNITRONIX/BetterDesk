package api

import (
	"crypto/rand"
	"encoding/base64"
	"net/http"
	"testing"

	"github.com/unitronix/betterdesk-server/config"
	"github.com/unitronix/betterdesk-server/db"
	"github.com/unitronix/betterdesk-server/peer"
)

// epochTokenFixture creates a managed-mode server with one active
// system-issued enrollment token, mirroring enrollmentTokenFixture but with
// CreatedBy "system" so an epoch bump can revoke it.
func epochTokenFixture(t *testing.T) (*Server, string) {
	t.Helper()
	database := testSetupDB(t)
	t.Cleanup(func() { database.Close() })

	cfg := config.DefaultConfig()
	cfg.EnrollmentMode = config.EnrollmentModeManaged
	srv := New(cfg, database, peer.NewMap(), nil, "test")

	raw := make([]byte, 24)
	if _, err := rand.Read(raw); err != nil {
		t.Fatal(err)
	}
	tokenValue := base64.RawURLEncoding.EncodeToString(raw)
	token := &db.DeviceToken{
		Token:     tokenValue,
		TokenHash: hashToken(tokenValue),
		Name:      "test epoch token",
		Status:    db.TokenStatusActive,
		CreatedBy: "system",
	}
	if err := database.CreateDeviceToken(token); err != nil {
		t.Fatalf("CreateDeviceToken: %v", err)
	}
	return srv, tokenValue
}

// The registration chokepoint (admitByEnrollmentToken) must refuse a
// system token revoked by a token-epoch bump, even though its status row
// still says active in a raced write.
func TestStaleSystemTokenCannotEnroll(t *testing.T) {
	srv, token := epochTokenFixture(t)

	store, ok := srv.db.(db.ClientBuildStore)
	if !ok {
		t.Fatal("test database does not implement ClientBuildStore")
	}
	if _, err := store.BumpClientTokenEpoch("operator_refresh", "leaked token"); err != nil {
		t.Fatal(err)
	}

	rec := registerWithToken(t, srv, "BD-EPOCH-STALE", token)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403: %s", rec.Code, rec.Body.String())
	}
	if pending, _ := srv.db.GetConfig(pendingDevicePrefix + "BD-EPOCH-STALE"); pending != "" {
		t.Fatal("a stale token must not queue the device for approval")
	}
	if row, _ := srv.db.GetPeer("BD-EPOCH-STALE"); row != nil {
		t.Fatal("a stale token must not create a peer row")
	}
}

// The same token still enrolls when the epoch never moved — the bump, not the
// token itself, is what broke admission.
func TestFreshEpochSystemTokenEnrolls(t *testing.T) {
	srv, token := epochTokenFixture(t)

	rec := registerWithToken(t, srv, "BD-EPOCH-FRESH", token)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
}

// hasBoundActiveDeviceToken (device self-service chokepoint) stops trusting a
// bound system token once the epoch moves past its stamp; operator-issued
// tokens are untouched by the bump.
func TestBoundDeviceTokenEpochChokepoint(t *testing.T) {
	srv, _ := epochTokenFixture(t)
	if err := srv.db.UpsertPeer(&db.Peer{ID: "BD-SELF-SERVICE", Status: "ONLINE"}); err != nil {
		t.Fatal(err)
	}

	bound := &db.DeviceToken{
		Token:     "bound-device-token",
		TokenHash: hashToken("bound-device-token"),
		Name:      "Auto-BD-SELF-SERVICE",
		PeerID:    "BD-SELF-SERVICE",
		Status:    db.TokenStatusActive,
		CreatedBy: "system",
	}
	if err := srv.db.CreateDeviceToken(bound); err != nil {
		t.Fatal(err)
	}
	admin := &db.DeviceToken{
		Token:     "admin-device-token",
		TokenHash: hashToken("admin-device-token"),
		Name:      "Manual",
		PeerID:    "BD-SELF-SERVICE",
		Status:    db.TokenStatusActive,
		CreatedBy: "admin",
	}
	if err := srv.db.CreateDeviceToken(admin); err != nil {
		t.Fatal(err)
	}

	if !srv.hasBoundActiveDeviceToken("BD-SELF-SERVICE", "bound-device-token") {
		t.Fatal("fresh bound token must be trusted")
	}

	store, _ := srv.db.(db.ClientBuildStore)
	if _, err := store.BumpClientTokenEpoch("peer_ban:BD-SELF-SERVICE", "stolen client"); err != nil {
		t.Fatal(err)
	}

	if srv.hasBoundActiveDeviceToken("BD-SELF-SERVICE", "bound-device-token") {
		t.Fatal("stale bound system token must not authorize self-service")
	}
	if !srv.hasBoundActiveDeviceToken("BD-SELF-SERVICE", "admin-device-token") {
		t.Fatal("operator-issued token must survive the epoch bump")
	}
}

// The hasEnrollmentCredential chokepoint rejects a stale token outright.
func TestHasEnrollmentCredentialRejectsStaleToken(t *testing.T) {
	srv, token := epochTokenFixture(t)

	if !srv.hasEnrollmentCredential("BD-CRED", []string{token}, false) {
		t.Fatal("unbound fresh token must be accepted for first enrollment")
	}
	store, _ := srv.db.(db.ClientBuildStore)
	if _, err := store.BumpClientTokenEpoch("operator_refresh", "rotation"); err != nil {
		t.Fatal(err)
	}
	if srv.hasEnrollmentCredential("BD-CRED", []string{token}, false) {
		t.Fatal("stale system token must be rejected after the bump")
	}
}

// Tokens issued during enrollment stamp the epoch that was current at issue
// time, so they survive until the next bump.
func TestIssuedDeviceTokenStampsCurrentEpoch(t *testing.T) {
	srv, _ := epochTokenFixture(t)

	store, _ := srv.db.(db.ClientBuildStore)
	if _, err := store.BumpClientTokenEpoch("operator_refresh", "pre-issue"); err != nil {
		t.Fatal(err)
	}

	plain, err := srv.issueEnrollmentDeviceToken("BD-STAMP")
	if err != nil {
		t.Fatal(err)
	}
	row, err := srv.db.GetDeviceTokenByPeerID("BD-STAMP")
	if err != nil || row == nil {
		t.Fatalf("issued token lookup: %v %+v", err, row)
	}
	if row.CreatedBy != "system" {
		t.Fatalf("created_by = %q, want system", row.CreatedBy)
	}
	if row.Epoch != 1 {
		t.Fatalf("epoch = %d, want 1", row.Epoch)
	}
	if plain == "" || plain == "bound-device-token" {
		t.Fatalf("issued token unusable")
	}

	// A second bump revokes it like every other stale system token.
	if _, err := store.BumpClientTokenEpoch("operator_refresh", "post-issue"); err != nil {
		t.Fatal(err)
	}
	if tok, _ := srv.db.ValidateToken(hashToken(plain)); tok != nil {
		t.Fatal("issued token survived a later bump")
	}
}