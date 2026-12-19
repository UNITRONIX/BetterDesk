package db

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

type clientBuildTokenOps interface {
	CreateDeviceToken(t *DeviceToken) error
	ValidateToken(tokenHash string) (*DeviceToken, error)
}

func runClientBuildsLifecycle(t *testing.T, store ClientBuildStore, tokens clientBuildTokenOps) {
	t.Helper()

	epoch, err := store.GetClientTokenEpoch()
	if err != nil || epoch != 0 {
		t.Fatalf("initial epoch = %d err=%v, want 0", epoch, err)
	}

	// Issue a system token and an admin token at epoch 0.
	sysToken := &DeviceToken{
		Token:     "system-token-one",
		TokenHash: HashCompanyGroupToken("system-token-one"),
		Name:      "Auto-device-1",
		PeerID:    "device-1",
		Status:    TokenStatusActive,
		CreatedBy: "system",
	}
	adminToken := &DeviceToken{
		Token:     "admin-token-one",
		TokenHash: HashCompanyGroupToken("admin-token-one"),
		Name:      "Manual",
		Status:    TokenStatusActive,
		CreatedBy: "admin",
	}
	if err := tokens.CreateDeviceToken(sysToken); err != nil {
		t.Fatal(err)
	}
	if err := tokens.CreateDeviceToken(adminToken); err != nil {
		t.Fatal(err)
	}
	if sysToken.Epoch != 0 {
		t.Fatalf("system token epoch = %d, want 0", sysToken.Epoch)
	}
	if got, err := tokens.ValidateToken(sysToken.TokenHash); err != nil || got == nil {
		t.Fatalf("fresh system token valid: %v %+v", err, got)
	}

	// Ban-style bump revokes the stale system token but not the admin token.
	next, err := store.BumpClientTokenEpoch("peer_ban:device-1", "peer banned")
	if err != nil || next != 1 {
		t.Fatalf("bump = %d err=%v, want 1", next, err)
	}
	if got, _ := tokens.ValidateToken(sysToken.TokenHash); got != nil {
		t.Fatal("stale system token still validates after epoch bump")
	}
	if got, err := tokens.ValidateToken(adminToken.TokenHash); err != nil || got == nil {
		t.Fatalf("admin token must not be revoked by bump: %v %+v", err, got)
	}
	info, err := store.GetClientTokenEpochInfo()
	if err != nil || info.Epoch != 1 || info.RefreshedBy != "peer_ban:device-1" || info.RefreshReason != "peer banned" {
		t.Fatalf("epoch info = %+v err=%v", info, err)
	}

	// Tokens issued after the bump stamp the new epoch and validate.
	fresh := &DeviceToken{
		Token:     "system-token-two",
		TokenHash: HashCompanyGroupToken("system-token-two"),
		Name:      "Auto-device-2",
		PeerID:    "device-2",
		Status:    TokenStatusActive,
		CreatedBy: "system",
	}
	if err := tokens.CreateDeviceToken(fresh); err != nil {
		t.Fatal(err)
	}
	if fresh.Epoch != 1 {
		t.Fatalf("fresh token epoch = %d, want 1", fresh.Epoch)
	}
	if got, err := tokens.ValidateToken(fresh.TokenHash); err != nil || got == nil {
		t.Fatalf("fresh system token after bump: %v %+v", err, got)
	}

	// Build registry lifecycle.
	base := &ClientBuild{
		Kind:      ClientBuildKindBase,
		Version:   "1.2.3",
		Tag:       "v1.2.3",
		OS:        "linux",
		Arch:      "x86_64",
		Format:    "tar.gz",
		Path:      "/tmp/base/betterdesk-1.2.3-linux-x86_64.tar.gz",
		SHA256:    "abc123",
		SizeBytes: 1024,
	}
	if err := store.CreateClientBuild(base); err != nil {
		t.Fatal(err)
	}
	if base.GUID == "" {
		t.Fatal("CreateClientBuild did not assign a GUID")
	}
	byTarget, err := store.GetClientBuildByTarget(ClientBuildKindBase, "v1.2.3", "1.2.3", "linux", "x86_64", "tar.gz")
	if err != nil || byTarget == nil || byTarget.GUID != base.GUID {
		t.Fatalf("GetClientBuildByTarget = %+v err=%v", byTarget, err)
	}
	if err := store.SetClientBuildStatus(base.GUID, ClientBuildStatusPublished); err != nil {
		t.Fatal(err)
	}
	published, err := store.ListClientBuilds(ClientBuildFilter{Kind: ClientBuildKindBase, Status: ClientBuildStatusPublished})
	if err != nil || len(published) != 1 || published[0].GUID != base.GUID {
		t.Fatalf("published list = %+v err=%v", published, err)
	}
	if published[0].PublishedAt == "" {
		t.Fatal("published build has no published_at")
	}
	if err := store.SetClientBuildStatus(base.GUID, ClientBuildStatusRevoked); err != nil {
		t.Fatal(err)
	}
	if err := store.SetClientBuildStatus("missing-guid", ClientBuildStatusPublished); !errors.Is(err, ErrClientBuildNotFound) {
		t.Fatalf("missing guid error = %v, want ErrClientBuildNotFound", err)
	}
	filtered, err := store.ListClientBuilds(ClientBuildFilter{OS: "windows"})
	if err != nil || len(filtered) != 0 {
		t.Fatalf("filter by os = %+v err=%v, want empty", filtered, err)
	}
}

func TestClientBuildsSQLiteLifecycle(t *testing.T) {
	database, err := OpenSQLite(filepath.Join(t.TempDir(), "client_builds.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	if err := database.Migrate(); err != nil {
		t.Fatal(err)
	}
	runClientBuildsLifecycle(t, database, database)

	// Migration is idempotent and keeps the epoch.
	if err := database.Migrate(); err != nil {
		t.Fatal(err)
	}
	epoch, err := database.GetClientTokenEpoch()
	if err != nil || epoch != 1 {
		t.Fatalf("epoch after re-migrate = %d err=%v, want 1", epoch, err)
	}
	var ledger int
	if err := database.db.QueryRow(`SELECT COUNT(*) FROM betterdesk_migrations WHERE name = ? AND status = 'complete'`, NextClientBuildsMigration).Scan(&ledger); err != nil {
		t.Fatal(err)
	}
	if ledger != 1 {
		t.Fatalf("migration ledger rows = %d, want 1", ledger)
	}
}

func TestClientBuildsPostgresLifecycle(t *testing.T) {
	dsn := os.Getenv("BETTERDESK_TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("BETTERDESK_TEST_POSTGRES_DSN is not set")
	}
	database, err := OpenPostgres(dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	if err := database.Migrate(); err != nil {
		t.Fatal(err)
	}
	runClientBuildsLifecycle(t, database, database)
}
