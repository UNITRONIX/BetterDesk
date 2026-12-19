package clientbuild

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/unitronix/betterdesk-server/crypto/instancekeys"
	"github.com/unitronix/betterdesk-server/db"
)

func publishTestManager(t *testing.T, store db.ClientBuildStore) *Manager {
	t.Helper()
	mgr, err := NewManager(Options{
		DataDir:      t.TempDir(),
		Store:        store,
		InstanceKeys: instancekeys.NewManager(t.TempDir()),
		Channel:      "stable",
	})
	if err != nil {
		t.Fatal(err)
	}
	return mgr
}

func seedPackageBuild(t *testing.T, store db.ClientBuildStore, mgr *Manager, version, id, osName, arch, format, content string) *db.ClientBuild {
	t.Helper()
	dir := filepath.Join(mgr.PublishDir(), "..", "packages", version)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, id+"."+format)
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	b := &db.ClientBuild{
		GUID:      "guid-" + id,
		Kind:      db.ClientBuildKindPackage,
		Version:   version,
		Tag:       "v" + version,
		OS:        osName,
		Arch:      arch,
		Format:    format,
		Path:      path,
		SHA256:    id + "-sha256",
		SizeBytes: info.Size(),
		Status:    db.ClientBuildStatusCached,
	}
	if err := store.CreateClientBuild(b); err != nil {
		t.Fatal(err)
	}
	return b
}

func TestPublishUpdateRoundTrip(t *testing.T) {
	store := testStore(t)
	mgr := publishTestManager(t, store)

	seedPackageBuild(t, store, mgr, "1.2.3", "linux-amd64-deb", "linux", "amd64", "deb", "linux-bytes")
	seedPackageBuild(t, store, mgr, "1.2.3", "windows-amd64-msi", "windows", "amd64", "msi", "msi-bytes")

	info, err := mgr.PublishUpdate("1.2.3")
	if err != nil {
		t.Fatalf("PublishUpdate: %v", err)
	}
	if info.Version != "1.2.3" {
		t.Fatalf("version = %q", info.Version)
	}
	if len(info.Assets) != 2 {
		t.Fatalf("assets = %d, want 2", len(info.Assets))
	}
	// Assets are sorted by os/arch/format: linux before windows.
	if info.Assets[0].OS != "linux" || info.Assets[1].OS != "windows" {
		t.Fatalf("assets not sorted: %+v", info.Assets)
	}
	if info.Assets[0].SHA256 != "linux-amd64-deb-sha256" || info.Assets[1].Size != int64(len("msi-bytes")) {
		t.Fatalf("asset detail = %+v", info.Assets)
	}

	var manifest map[string]any
	if err := json.Unmarshal(info.Manifest, &manifest); err != nil {
		t.Fatalf("manifest is not JSON: %v", err)
	}
	if manifest["schema_version"] != float64(1) || manifest["version"] != "1.2.3" || manifest["channel"] != "stable" {
		t.Fatalf("manifest = %s", info.Manifest)
	}
	assets, ok := manifest["assets"].([]any)
	if !ok || len(assets) != 2 {
		t.Fatalf("manifest assets = %v", manifest["assets"])
	}

	// The signature is base64(sig || manifest) signed with the instance update key.
	set, err := mgr.opts.InstanceKeys.Load()
	if err != nil {
		t.Fatal(err)
	}
	if info.PublicKey != set.Update.PublicKeyBase64() {
		t.Fatalf("public key mismatch: %s vs %s", info.PublicKey, set.Update.PublicKeyBase64())
	}
	combined, err := base64.StdEncoding.DecodeString(info.Signature)
	if err != nil {
		t.Fatalf("signature is not base64: %v", err)
	}
	sig, manifestTail := combined[:ed25519.SignatureSize], combined[ed25519.SignatureSize:]
	if !bytes.Equal(manifestTail, info.Manifest) {
		t.Fatal("signature does not cover the canonical manifest")
	}
	if !ed25519.Verify(set.Update.PublicKey, manifestTail, sig) {
		t.Fatal("manifest signature does not verify with the instance update key")
	}

	// Both builds are marked published with a timestamp.
	builds, err := store.ListClientBuilds(db.ClientBuildFilter{Kind: db.ClientBuildKindPackage, Version: "1.2.3"})
	if err != nil {
		t.Fatal(err)
	}
	for _, b := range builds {
		if b.Status != db.ClientBuildStatusPublished || b.PublishedAt == "" {
			t.Fatalf("build %s status = %q published_at = %q", b.GUID, b.Status, b.PublishedAt)
		}
	}

	// The current pointer and versioned manifest file are on disk.
	current, err := os.ReadFile(filepath.Join(mgr.PublishDir(), "current"))
	if err != nil || string(current) != "1.2.3\n" {
		t.Fatalf("current = %q err = %v", current, err)
	}

	got, err := mgr.PublishedUpdate()
	if err != nil {
		t.Fatalf("PublishedUpdate: %v", err)
	}
	if got == nil || got.Version != "1.2.3" || string(got.Manifest) != string(info.Manifest) || got.Signature != info.Signature {
		t.Fatalf("PublishedUpdate = %+v", got)
	}
}

func TestPublishUpdateRepublishSwitchesCurrent(t *testing.T) {
	store := testStore(t)
	mgr := publishTestManager(t, store)

	seedPackageBuild(t, store, mgr, "1.2.3", "a", "linux", "amd64", "deb", "x")
	seedPackageBuild(t, store, mgr, "1.2.4", "b", "linux", "amd64", "deb", "y")

	if _, err := mgr.PublishUpdate("1.2.3"); err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.PublishUpdate("1.2.4"); err != nil {
		t.Fatal(err)
	}
	current, err := os.ReadFile(filepath.Join(mgr.PublishDir(), "current"))
	if err != nil || string(current) != "1.2.4\n" {
		t.Fatalf("current = %q err = %v", current, err)
	}
	if _, err := os.Stat(filepath.Join(mgr.PublishDir(), "1.2.3.json")); err != nil {
		t.Fatalf("previous manifest was removed: %v", err)
	}
	got, err := mgr.PublishedUpdate()
	if err != nil || got == nil || got.Version != "1.2.4" {
		t.Fatalf("PublishedUpdate = %+v err = %v", got, err)
	}
}

func TestPublishUpdateSkipsRevoked(t *testing.T) {
	store := testStore(t)
	mgr := publishTestManager(t, store)

	seedPackageBuild(t, store, mgr, "1.2.3", "live", "linux", "amd64", "deb", "x")
	revoked := seedPackageBuild(t, store, mgr, "1.2.3", "dead", "windows", "amd64", "msi", "y")
	if err := store.SetClientBuildStatus(revoked.GUID, db.ClientBuildStatusRevoked); err != nil {
		t.Fatal(err)
	}

	info, err := mgr.PublishUpdate("1.2.3")
	if err != nil {
		t.Fatalf("PublishUpdate: %v", err)
	}
	if len(info.Assets) != 1 || info.Assets[0].Name != "live.deb" {
		t.Fatalf("assets = %+v", info.Assets)
	}
}

func TestPublishUpdateErrors(t *testing.T) {
	store := testStore(t)
	mgr := publishTestManager(t, store)

	if _, err := mgr.PublishUpdate("../evil"); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("invalid version err = %v", err)
	}
	if _, err := mgr.PublishUpdate("9.9.9"); !errors.Is(err, ErrNoPackages) {
		t.Fatalf("no packages err = %v", err)
	}

	// A cached package whose file vanished from disk fails the publish.
	b := seedPackageBuild(t, store, mgr, "1.2.3", "gone", "linux", "amd64", "deb", "x")
	if err := os.Remove(b.Path); err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.PublishUpdate("1.2.3"); err == nil {
		t.Fatal("publish succeeded with a missing package file")
	}

	// Without instance keys the manifest cannot be signed.
	noKeys, err := NewManager(Options{DataDir: t.TempDir(), Store: store})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := noKeys.PublishUpdate("1.2.3"); !errors.Is(err, ErrInstanceKeys) {
		t.Fatalf("missing keys err = %v", err)
	}
}

func TestPublishedUpdateWithoutCurrent(t *testing.T) {
	store := testStore(t)
	mgr := publishTestManager(t, store)
	got, err := mgr.PublishedUpdate()
	if err != nil || got != nil {
		t.Fatalf("PublishedUpdate = %+v err = %v", got, err)
	}
}

func TestPackageSignatureContextIsDomainSeparated(t *testing.T) {
	ctx := PackageSignatureContext("1.2.3", "pkg.msi", "abc")
	want := "BetterDesk helpdesk package v1\n1.2.3\npkg.msi\nabc"
	if string(ctx) != want {
		t.Fatalf("context = %q", ctx)
	}
}