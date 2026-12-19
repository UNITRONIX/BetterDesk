package clientbuild

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/unitronix/betterdesk-server/db"
)

const testRepo = "UNITRONIX/BetterDesk-Client"

type mockGitHub struct {
	server        *httptest.Server
	files         map[string][]byte // release asset name → bytes
	assetRequests atomic.Int64
}

func newMockGitHub(t *testing.T, tag string, assets map[string][]byte) *mockGitHub {
	t.Helper()
	mg := &mockGitHub{files: assets}
	listAssets := func() []ghAsset {
		out := make([]ghAsset, 0, len(mg.files))
		for name, body := range mg.files {
			out = append(out, ghAsset{ID: int64(len(name)), Name: name, Size: int64(len(body))})
		}
		return out
	}

	mg.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/" + testRepo + "/releases":
			writeJSON(w, []ghRelease{{TagName: tag, Assets: listAssets()}})
		case "/repos/" + testRepo + "/releases/tags/" + tag:
			writeJSON(w, ghRelease{TagName: tag, Assets: listAssets()})
		default:
			prefix := "/download/" + tag + "/"
			if !strings.HasPrefix(r.URL.Path, prefix) {
				http.NotFound(w, r)
				return
			}
			body, ok := mg.files[strings.TrimPrefix(r.URL.Path, prefix)]
			if !ok {
				http.NotFound(w, r)
				return
			}
			mg.assetRequests.Add(1)
			w.Header().Set("Content-Type", "application/octet-stream")
			_, _ = w.Write(body)
		}
	}))
	t.Cleanup(mg.server.Close)
	return mg
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// makePortableArchive builds a deterministic fake portable client tree so
// packager tests can extract it like a real upstream tar.gz.
func makePortableArchive(t *testing.T) []byte {
	t.Helper()
	entries := [][2]string{
		{"betterdesk", "#!/bin/sh\n# fake client binary\n"},
		{"data/app.dll", "fake-binary-bytes"},
	}
	var buf bytes.Buffer
	gw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gw)
	for _, e := range entries {
		hdr := &tar.Header{
			Name:     e[0],
			Typeflag: tar.TypeReg,
			Mode:     0o755,
			Size:     int64(len(e[1])),
			ModTime:  time.Unix(0, 0).UTC(),
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(e[1])); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// buildTestRelease assembles a fake upstream release: installable feed artifacts,
// a signed feed + signature, a desktop manifest and unsigned portable archives.
func buildTestRelease(t *testing.T, tag, version string) (*mockGitHub, ed25519.PrivateKey, string) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pubB64 := base64.StdEncoding.EncodeToString(pub)

	installables := map[string][2]string{
		"betterdesk-" + version + "-x86_64.exe":       {"windows", "exe"},
		"betterdesk-" + version + "-x86_64.msi":       {"windows", "msi"},
		"betterdesk-" + version + "-macos-x86_64.dmg": {"macos", "dmg"},
		"betterdesk-" + version + "-linux-x86_64.deb": {"linux", "deb"},
	}
	portables := []string{
		"betterdesk-" + version + "-windows-x86_64.tar.gz",
		"betterdesk-" + version + "-linux-x86_64-portable.tar.gz",
		"betterdesk-" + version + "-macos-aarch64.tar.gz",
	}

	assets := map[string][]byte{}
	feedArtifacts := []map[string]any{}
	manifestAssets := []map[string]any{}
	for name, pf := range installables {
		body := []byte("installer-bytes-" + name)
		assets[name] = body
		feedArtifacts = append(feedArtifacts, map[string]any{
			"platform": pf[0], "arch": "x86_64", "format": pf[1],
			"url": "", "file_name": name, "size": len(body), "sha256": sha256Hex(body),
		})
		manifestAssets = append(manifestAssets, map[string]any{"name": name, "sha256": sha256Hex(body), "size": len(body)})
	}
	for _, name := range portables {
		body := makePortableArchive(t)
		assets[name] = body
		manifestAssets = append(manifestAssets, map[string]any{"name": name, "sha256": sha256Hex(body), "size": int64(len(body))})
	}

	mg := newMockGitHub(t, tag, assets)
	base := mg.server.URL + "/download"
	for _, a := range feedArtifacts {
		a["url"] = base + "/" + tag + "/" + a["file_name"].(string)
	}

	metaRaw, err := json.Marshal(map[string]any{
		"schema_version":   1,
		"app":              feedAppName,
		"package_id":       feedPackageID,
		"version":          version,
		"release_id":       tag,
		"published_at":     "2026-01-01T00:00:00Z",
		"signature_key_id": feedSignatureKeyID,
		"artifacts":        feedArtifacts,
	})
	if err != nil {
		t.Fatal(err)
	}
	sigRaw, err := json.Marshal(map[string]any{
		"schema_version": 1,
		"algorithm":      "ed25519",
		"key_id":         feedSignatureKeyID,
		"signature":      base64.StdEncoding.EncodeToString(ed25519.Sign(priv, feedSignaturePayload(metaRaw))),
	})
	if err != nil {
		t.Fatal(err)
	}
	manifestRaw, err := json.Marshal(map[string]any{
		"schema_version": 1,
		"product":        "betterdesk-desktop",
		"sku":            "betterdesk-desktop",
		"variant":        "clean",
		"version":        version,
		"assets":         manifestAssets,
	})
	if err != nil {
		t.Fatal(err)
	}
	assets["stable.json"] = metaRaw
	assets["stable.json.sig"] = sigRaw
	assets[desktopManifestName] = manifestRaw
	return mg, priv, pubB64
}

func feedSignaturePayload(metaRaw []byte) []byte {
	payload := make([]byte, 0, len(feedSignatureContext)+len(metaRaw))
	payload = append(payload, feedSignatureContext...)
	payload = append(payload, metaRaw...)
	return payload
}

func resignFeed(t *testing.T, priv ed25519.PrivateKey, mg *mockGitHub, metaRaw []byte) {
	t.Helper()
	sigRaw, err := json.Marshal(map[string]any{
		"schema_version": 1,
		"algorithm":      "ed25519",
		"key_id":         feedSignatureKeyID,
		"signature":      base64.StdEncoding.EncodeToString(ed25519.Sign(priv, feedSignaturePayload(metaRaw))),
	})
	if err != nil {
		t.Fatal(err)
	}
	mg.files["stable.json"] = metaRaw
	mg.files["stable.json.sig"] = sigRaw
}

func testStore(t *testing.T) *db.SQLiteDB {
	t.Helper()
	database, err := db.OpenSQLite(filepath.Join(t.TempDir(), "clientbuild.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	if err := database.Migrate(); err != nil {
		t.Fatal(err)
	}
	return database
}

func testManager(t *testing.T, mg *mockGitHub, store db.ClientBuildStore, pubB64 string) *Manager {
	t.Helper()
	mgr, err := NewManager(Options{
		DataDir:          t.TempDir(),
		Store:            store,
		ReleaseRepo:      testRepo,
		ReleasePublicKey: pubB64,
		Channel:          "stable",
		APIBase:          mg.server.URL,
		ReleaseBaseURL:   mg.server.URL + "/download",
		HTTPClient:       mg.server.Client(),
	})
	if err != nil {
		t.Fatal(err)
	}
	return mgr
}

func TestSyncBaseReleaseHappyPath(t *testing.T) {
	mg, _, pubB64 := buildTestRelease(t, "v1.2.3", "1.2.3")
	store := testStore(t)
	mgr := testManager(t, mg, store, pubB64)

	res, err := mgr.SyncBaseRelease(context.Background(), "", false)
	if err != nil {
		t.Fatalf("sync: %v", err)
	}
	if res.Tag != "v1.2.3" || res.Version != "1.2.3" || res.ReleaseID != "v1.2.3" {
		t.Fatalf("result identity = %+v", res)
	}
	if len(res.Artifacts) != 7 {
		t.Fatalf("artifacts = %d, want 7", len(res.Artifacts))
	}
	signedCount := 0
	for _, a := range res.Artifacts {
		if a.Signed {
			signedCount++
		}
		if a.GUID == "" {
			t.Fatalf("artifact %s has no GUID", a.Name)
		}
		body, err := os.ReadFile(a.Path)
		if err != nil {
			t.Fatalf("cached artifact %s: %v", a.Name, err)
		}
		if got := sha256Hex(body); got != a.SHA256 {
			t.Fatalf("artifact %s sha mismatch on disk: %s != %s", a.Name, got, a.SHA256)
		}
		if int64(len(body)) != a.Size {
			t.Fatalf("artifact %s size mismatch", a.Name)
		}
	}
	if signedCount != 4 {
		t.Fatalf("signed artifacts = %d, want 4 (feed formats only)", signedCount)
	}

	builds, err := store.ListClientBuilds(db.ClientBuildFilter{Kind: db.ClientBuildKindBase})
	if err != nil {
		t.Fatal(err)
	}
	if len(builds) != 7 {
		t.Fatalf("store rows = %d, want 7", len(builds))
	}
	for _, b := range builds {
		if b.Status != db.ClientBuildStatusCached || b.Tag != "v1.2.3" || b.Version != "1.2.3" {
			t.Fatalf("unexpected row %+v", b)
		}
	}

	byName := map[string]SyncedArtifact{}
	for _, a := range res.Artifacts {
		byName[a.Name] = a
	}
	lin := byName["betterdesk-1.2.3-linux-x86_64-portable.tar.gz"]
	if lin.OS != "linux" || lin.Arch != "x86_64" || lin.Format != "portable" || lin.Signed {
		t.Fatalf("linux portable = %+v", lin)
	}
	mac := byName["betterdesk-1.2.3-macos-aarch64.tar.gz"]
	if mac.OS != "macos" || mac.Arch != "aarch64" || mac.Format != "portable" || mac.Signed {
		t.Fatalf("macos portable = %+v", mac)
	}
	win := byName["betterdesk-1.2.3-windows-x86_64.tar.gz"]
	if win.OS != "windows" || win.Arch != "x86_64" || win.Format != "portable" || win.Signed {
		t.Fatalf("windows portable = %+v", win)
	}

	// A second sync without force serves from cache without re-downloading assets.
	before := mg.assetRequests.Load()
	res2, err := mgr.SyncBaseRelease(context.Background(), "", false)
	if err != nil {
		t.Fatalf("cached sync: %v", err)
	}
	if mg.assetRequests.Load() != before {
		t.Fatalf("cached sync re-downloaded assets (%d → %d)", before, mg.assetRequests.Load())
	}
	if res2.SyncedAt != res.SyncedAt || len(res2.Artifacts) != len(res.Artifacts) {
		t.Fatalf("cached sync result differs: %+v", res2)
	}
	for i := range res2.Artifacts {
		if res2.Artifacts[i].GUID != res.Artifacts[i].GUID {
			t.Fatalf("cached sync GUID drift: %+v vs %+v", res2.Artifacts[i], res.Artifacts[i])
		}
	}

	// Forced sync re-downloads and stays idempotent in the store.
	if _, err := mgr.SyncBaseRelease(context.Background(), "v1.2.3", true); err != nil {
		t.Fatalf("forced sync: %v", err)
	}
	if mg.assetRequests.Load() <= before {
		t.Fatal("forced sync did not re-download")
	}
	builds2, err := store.ListClientBuilds(db.ClientBuildFilter{Kind: db.ClientBuildKindBase})
	if err != nil {
		t.Fatal(err)
	}
	if len(builds2) != 7 {
		t.Fatalf("store rows after force = %d, want 7 (no duplicates)", len(builds2))
	}

	infos, err := mgr.ListBaseReleases()
	if err != nil {
		t.Fatal(err)
	}
	if len(infos) != 1 || infos[0].Tag != "v1.2.3" || len(infos[0].Builds) != 7 || !infos[0].Cached {
		t.Fatalf("ListBaseReleases = %+v", infos)
	}
}

func TestSyncBaseReleaseRejectsBadSignature(t *testing.T) {
	mg, _, pubB64 := buildTestRelease(t, "v1.2.3", "1.2.3")
	store := testStore(t)
	mgr := testManager(t, mg, store, pubB64)

	// Tamper with the served feed bytes; the signature no longer covers them.
	tampered := append([]byte(nil), mg.files["stable.json"]...)
	tampered[len(tampered)-2] ^= 0x01
	mg.files["stable.json"] = tampered

	_, err := mgr.SyncBaseRelease(context.Background(), "v1.2.3", false)
	if err == nil || !strings.Contains(err.Error(), "signature verification failed") {
		t.Fatalf("tampered feed err = %v, want signature failure", err)
	}
}

func TestSyncBaseReleaseRejectsFeedURLMismatch(t *testing.T) {
	mg, priv, pubB64 := buildTestRelease(t, "v1.2.3", "1.2.3")
	store := testStore(t)
	mgr := testManager(t, mg, store, pubB64)

	var meta feedMetadata
	if err := json.Unmarshal(mg.files["stable.json"], &meta); err != nil {
		t.Fatal(err)
	}
	meta.Artifacts[0].URL = "https://evil.example.com/" + meta.Artifacts[0].FileName
	raw, err := json.Marshal(meta)
	if err != nil {
		t.Fatal(err)
	}
	// Re-sign so only the URL check can fail.
	resignFeed(t, priv, mg, raw)

	_, err = mgr.SyncBaseRelease(context.Background(), "v1.2.3", false)
	if err == nil || !strings.Contains(err.Error(), "feed artifact url mismatch") {
		t.Fatalf("url mismatch err = %v, want url mismatch", err)
	}
}

func TestSyncBaseReleaseRejectsCorruptAsset(t *testing.T) {
	mg, _, pubB64 := buildTestRelease(t, "v1.2.3", "1.2.3")
	store := testStore(t)
	mgr := testManager(t, mg, store, pubB64)

	name := "betterdesk-1.2.3-x86_64.exe"
	orig := mg.files[name]
	// Keep the size identical so only the sha256 check can fail.
	corrupt := append([]byte("corrupt"), make([]byte, len(orig)-len("corrupt"))...)
	mg.files[name] = corrupt

	_, err := mgr.SyncBaseRelease(context.Background(), "v1.2.3", false)
	if err == nil || !strings.Contains(err.Error(), "sha256 mismatch") {
		t.Fatalf("corrupt asset err = %v, want sha256 mismatch", err)
	}
}

func TestSyncBaseReleaseRejectsManifestFeedConflict(t *testing.T) {
	mg, _, pubB64 := buildTestRelease(t, "v1.2.3", "1.2.3")
	store := testStore(t)
	mgr := testManager(t, mg, store, pubB64)

	var manifest desktopManifest
	if err := json.Unmarshal(mg.files[desktopManifestName], &manifest); err != nil {
		t.Fatal(err)
	}
	manifest.Assets[0].SHA256 = strings.Repeat("ab", 32)
	raw, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	mg.files[desktopManifestName] = raw

	_, err = mgr.SyncBaseRelease(context.Background(), "v1.2.3", false)
	if err == nil || !strings.Contains(err.Error(), "disagree") {
		t.Fatalf("conflict err = %v, want feed/manifest disagreement", err)
	}
}

func TestSyncBaseReleaseRejectsUnknownTag(t *testing.T) {
	mg, _, pubB64 := buildTestRelease(t, "v1.2.3", "1.2.3")
	store := testStore(t)
	mgr := testManager(t, mg, store, pubB64)

	if _, err := mgr.SyncBaseRelease(context.Background(), "not-a-tag", false); err == nil {
		t.Fatal("expected error for invalid tag")
	}
	if _, err := mgr.SyncBaseRelease(context.Background(), "v1.3.0-rc1", false); err == nil {
		t.Fatal("expected error for prerelease-style tag")
	}
}

func TestClassifyDesktopAsset(t *testing.T) {
	cases := []struct {
		name             string
		os, arch, format string
		ok               bool
	}{
		{"betterdesk-1.2.3-x86_64.exe", "windows", "x86_64", "exe", true},
		{"betterdesk-1.2.3-x86_64.msi", "windows", "x86_64", "msi", true},
		{"betterdesk-1.2.3-x86_64.AppImage", "linux", "x86_64", "appimage", true},
		{"betterdesk-1.2.3-windows-x86_64.tar.gz", "windows", "x86_64", "portable", true},
		{"betterdesk-1.2.3-linux-aarch64.deb", "linux", "aarch64", "deb", true},
		{"betterdesk-1.2.3-linux-aarch64.rpm", "linux", "aarch64", "rpm", true},
		{"betterdesk-1.2.3-linux-aarch64-suse.rpm", "linux", "aarch64", "suse", true},
		{"betterdesk-1.2.3-linux-aarch64-portable.tar.gz", "linux", "aarch64", "portable", true},
		{"betterdesk-1.2.3-linux-x86_64.AppImage", "linux", "x86_64", "appimage", true},
		{"betterdesk-1.2.3-macos-x86_64.dmg", "macos", "x86_64", "dmg", true},
		{"betterdesk-1.2.3-macos-aarch64.tar.gz", "macos", "aarch64", "portable", true},
		{"betterdesk-1.2.3-dev-x86_64.exe", "windows", "x86_64", "exe", true},
		{"betterdesk-support-generic-linux-x86_64.tar.gz", "", "", "", false},
		{"betterdesk-template-x86_64.msi", "", "", "", false},
		{"betterdesk-desktop-manifest.json", "", "", "", false},
		{"stable.json", "", "", "", false},
		{"../betterdesk-1.2.3-x86_64.exe", "", "", "", false},
	}
	for _, c := range cases {
		gotOS, gotArch, gotFormat, ok := classifyDesktopAsset(c.name)
		if ok != c.ok {
			t.Errorf("classify(%q) ok = %v, want %v", c.name, ok, c.ok)
			continue
		}
		if ok && (gotOS != c.os || gotArch != c.arch || gotFormat != c.format) {
			t.Errorf("classify(%q) = %s/%s/%s, want %s/%s/%s", c.name, gotOS, gotArch, gotFormat, c.os, c.arch, c.format)
		}
	}
}
