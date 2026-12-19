package api

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/unitronix/betterdesk-server/clientbuild"
	"github.com/unitronix/betterdesk-server/config"
	"github.com/unitronix/betterdesk-server/crypto/instancekeys"
	"github.com/unitronix/betterdesk-server/db"
	"github.com/unitronix/betterdesk-server/peer"
)

// clientBuildTestServer starts an API server with (optionally) the hybrid
// client-build manager attached, on a dedicated port with the admin test key.
func clientBuildTestServer(t *testing.T, port int, withManager bool) (*Server, db.Database, string) {
	t.Helper()
	cfg := config.DefaultConfig()
	database := testSetupDB(t)
	t.Cleanup(func() { database.Close() })

	cfg.APIPort = port
	srv := New(cfg, database, peer.NewMap(), nil, "1.0.0-test")
	if withManager {
		store, ok := database.(db.ClientBuildStore)
		if !ok {
			t.Fatal("test database does not implement ClientBuildStore")
		}
		keys := instancekeys.NewManager(t.TempDir())
		srv.SetInstanceKeyManager(keys)
		mgr, err := clientbuild.NewManager(clientbuild.Options{
			DataDir:      t.TempDir(),
			Store:        store,
			InstanceKeys: keys,
			Channel:      "stable",
		})
		if err != nil {
			t.Fatal(err)
		}
		srv.SetClientBuildManager(mgr)
	}
	if err := srv.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { srv.Stop() })
	time.Sleep(120 * time.Millisecond)
	return srv, database, fmt.Sprintf("http://127.0.0.1:%d", port)
}

// seedClientBuildPackage writes a fake installer package on disk and records
// it in the store so publish flows have something to offer.
func seedClientBuildPackage(t *testing.T, database db.Database, id, version, osName, arch, format string) {
	t.Helper()
	store, ok := database.(db.ClientBuildStore)
	if !ok {
		t.Fatal("test database does not implement ClientBuildStore")
	}
	dir := filepath.Join(t.TempDir(), "packages")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, id+"."+format)
	content := "package-" + id
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := store.CreateClientBuild(&db.ClientBuild{
		GUID:      "cb-" + id,
		Kind:      db.ClientBuildKindPackage,
		Version:   version,
		Tag:       "v" + version,
		OS:        osName,
		Arch:      arch,
		Format:    format,
		Path:      path,
		SHA256:    id + "-sha",
		SizeBytes: int64(len(content)),
		Status:    db.ClientBuildStatusCached,
	}); err != nil {
		t.Fatal(err)
	}
}

func TestClientBuildRoutesAnswer503WithoutManager(t *testing.T) {
	_, _, base := clientBuildTestServer(t, 19901, false)

	resp, body := doPanelJSON(t, http.MethodGet, base+"/api/panel/client-builds", nil)
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("status %d, want 503 (%v)", resp.StatusCode, body)
	}
	if _, ok := body["error"].(string); !ok {
		t.Fatalf("body has no error field: %v", body)
	}
}

func TestClientBuildListShape(t *testing.T) {
	_, _, base := clientBuildTestServer(t, 19902, true)

	resp, body := doPanelJSON(t, http.MethodGet, base+"/api/panel/client-builds", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status %d (%v)", resp.StatusCode, body)
	}
	for _, key := range []string{"base_releases", "packages", "token_epoch", "toolchain", "sync", "published_update", "download_dir"} {
		if _, ok := body[key]; !ok {
			t.Errorf("list response misses %q", key)
		}
	}
	epoch, _ := body["token_epoch"].(map[string]any)
	if v, _ := epoch["epoch"].(float64); v != 0 {
		t.Errorf("initial epoch = %v, want 0", epoch["epoch"])
	}
	if body["published_update"] != nil {
		t.Errorf("published_update = %v, want null", body["published_update"])
	}
}

func TestClientBuildSyncInvalidTagIs400(t *testing.T) {
	_, _, base := clientBuildTestServer(t, 19903, true)

	resp, body := doPanelJSON(t, http.MethodPost, base+"/api/panel/client-builds/sync", map[string]any{
		"tag": "not-a-tag",
	})
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("status %d, want 400 (%v)", resp.StatusCode, body)
	}
}

func TestClientBuildPackagesRequiresConfig(t *testing.T) {
	_, _, base := clientBuildTestServer(t, 19904, true)

	resp, body := doPanelJSON(t, http.MethodPost, base+"/api/panel/client-builds/packages", map[string]any{
		"version": "1.2.3",
		"targets": []string{"windows-amd64-msi"},
	})
	// DefaultConfig leaves HELPDESK_CLIENT_API_URL empty, so without an
	// explicit config the handler must refuse instead of baking a blank one.
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("status %d, want 400 (%v)", resp.StatusCode, body)
	}
}

func TestClientBuildPublishNoPackagesIs404(t *testing.T) {
	_, _, base := clientBuildTestServer(t, 19905, true)

	resp, body := doPanelJSON(t, http.MethodPost, base+"/api/panel/client-builds/publish", map[string]any{
		"version": "9.9.9",
	})
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("status %d, want 404 (%v)", resp.StatusCode, body)
	}
}

func TestClientBuildPublishThenSoftwareSurface(t *testing.T) {
	_, database, base := clientBuildTestServer(t, 19906, true)

	// Nothing published yet: the client surface keeps its empty object.
	resp, body := doPanelJSON(t, http.MethodGet, base+"/api/software", nil)
	if resp.StatusCode != http.StatusOK || len(body) != 0 {
		t.Fatalf("software before publish = %d %v", resp.StatusCode, body)
	}
	resp, body = doPanelJSON(t, http.MethodGet, base+"/api/software/client-download-link", nil)
	if resp.StatusCode != http.StatusOK || len(body) != 0 {
		t.Fatalf("download link before publish = %d %v", resp.StatusCode, body)
	}

	seedClientBuildPackage(t, database, "win-amd64", "1.2.3", "windows", "amd64", "msi")
	resp, body = doPanelJSON(t, http.MethodPost, base+"/api/panel/client-builds/publish", map[string]any{
		"version": "1.2.3",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("publish status %d (%v)", resp.StatusCode, body)
	}
	if body["version"] != "1.2.3" {
		t.Fatalf("publish body = %v", body)
	}

	// The client software probe now carries the signed manifest.
	var sw struct {
		Version   string          `json:"version"`
		Manifest  json.RawMessage `json:"manifest"`
		Signature string          `json:"signature"`
		PublicKey string          `json:"public_key"`
	}
	rawResp, err := http.Get(base + "/api/software")
	if err != nil {
		t.Fatal(err)
	}
	defer rawResp.Body.Close()
	if rawResp.StatusCode != http.StatusOK {
		t.Fatalf("software status %d", rawResp.StatusCode)
	}
	if err := json.NewDecoder(rawResp.Body).Decode(&sw); err != nil {
		t.Fatal(err)
	}
	if sw.Version != "1.2.3" {
		t.Fatalf("software version = %v", sw.Version)
	}
	combined, err := base64.StdEncoding.DecodeString(sw.Signature)
	if err != nil || len(combined) <= 64 {
		t.Fatalf("signature unusable: %v (%d bytes)", err, len(combined))
	}
	if !bytes.Equal(combined[64:], sw.Manifest) {
		t.Fatal("signature does not cover the returned manifest")
	}
	if sw.PublicKey == "" {
		t.Fatal("software response misses public_key")
	}
	var manifest map[string]any
	if err := json.Unmarshal(sw.Manifest, &manifest); err != nil {
		t.Fatalf("manifest is not JSON: %v", err)
	}
	if manifest["version"] != "1.2.3" {
		t.Fatalf("manifest = %s", sw.Manifest)
	}

	// The download link anchors name/sha256/signature for one package.
	resp, body = doPanelJSON(t, http.MethodGet, base+"/api/software/client-download-link", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("download link status %d (%v)", resp.StatusCode, body)
	}
	if body["name"] != "win-amd64.msi" || body["sha256"] != "win-amd64-sha" {
		t.Fatalf("download link body = %v", body)
	}
	if linkSig, _ := body["signature"].(string); linkSig == "" {
		t.Fatal("download link misses signature")
	}
}

func TestClientBuildRefreshTokensBumpsEpoch(t *testing.T) {
	_, _, base := clientBuildTestServer(t, 19907, true)

	resp, body := doPanelJSON(t, http.MethodPost, base+"/api/panel/client-builds/refresh-tokens", map[string]any{
		"reason": "leaked token",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status %d (%v)", resp.StatusCode, body)
	}
	if revoked, _ := body["revoked"].(bool); !revoked {
		t.Errorf("revoked = %v", body["revoked"])
	}
	if reason, _ := body["reason"].(string); reason != "leaked token" {
		t.Errorf("reason = %v", body["reason"])
	}

	resp, body = doPanelJSON(t, http.MethodGet, base+"/api/panel/client-builds", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list status %d (%v)", resp.StatusCode, body)
	}
	epoch, _ := body["token_epoch"].(map[string]any)
	if v, _ := epoch["epoch"].(float64); v < 1 {
		t.Fatalf("epoch = %v, want >= 1", epoch["epoch"])
	}
	if by, _ := epoch["refreshed_by"].(string); by != "operator_refresh" {
		t.Fatalf("refreshed_by = %v", epoch["refreshed_by"])
	}
}

func TestBanPeerBumpsClientTokenEpoch(t *testing.T) {
	_, database, base := clientBuildTestServer(t, 19908, true)
	if err := database.UpsertPeer(&db.Peer{ID: "BANEPOCH1", Status: "ONLINE"}); err != nil {
		t.Fatal(err)
	}

	resp, body := doPanelJSON(t, http.MethodPost, base+"/api/peers/BANEPOCH1/ban", map[string]any{
		"reason": "stolen client",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("ban status %d (%v)", resp.StatusCode, body)
	}
	if body["status"] != "banned" {
		t.Fatalf("ban body = %v", body)
	}
	epoch, _ := body["token_epoch"].(float64)
	if epoch < 1 {
		t.Fatalf("token_epoch = %v, want >= 1", body["token_epoch"])
	}

	store, _ := database.(db.ClientBuildStore)
	info, err := store.GetClientTokenEpochInfo()
	if err != nil {
		t.Fatal(err)
	}
	if info.RefreshedBy != "peer_ban:BANEPOCH1" || info.RefreshReason != "stolen client" {
		t.Fatalf("epoch info = %+v", info)
	}
}