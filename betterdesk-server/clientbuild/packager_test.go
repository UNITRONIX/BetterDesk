package clientbuild

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/xml"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/unitronix/betterdesk-server/crypto"
	"github.com/unitronix/betterdesk-server/db"
)

var packagerConfigRequest = ConfigRequest{
	ServerURL: "https://desk.example.com",
	APIURL:    "https://desk.example.com/api",
	RelayURL:  "https://desk.example.com:21117",
}

// Named parse types: encoding/xml does not match nested anonymous structs,
// and the top-level struct maps the document root itself.
type wxsParseRef struct {
	Id string `xml:"Id,attr"`
}

type wxsParseFeature struct {
	ComponentRefs []wxsParseRef `xml:"ComponentRef"`
}

type wxsParseProduct struct {
	Feature wxsParseFeature `xml:"Feature"`
}

type wxsParseDoc struct {
	Product wxsParseProduct `xml:"Product"`
}

func packagerManager(t *testing.T, mg *mockGitHub, store db.ClientBuildStore, releasePubB64, downloadDir string) (*Manager, *crypto.KeyPair) {
	t.Helper()
	serverPub, serverPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	key := &crypto.KeyPair{PrivateKey: serverPriv, PublicKey: serverPub}
	mgr, err := NewManager(Options{
		DataDir:          t.TempDir(),
		DownloadDir:      downloadDir,
		Store:            store,
		ServerKey:        key,
		ReleaseRepo:      testRepo,
		ReleasePublicKey: releasePubB64,
		Channel:          "stable",
		APIBase:          mg.server.URL,
		ReleaseBaseURL:   mg.server.URL + "/download",
		HTTPClient:       mg.server.Client(),
	})
	if err != nil {
		t.Fatal(err)
	}
	return mgr, key
}

func syncedPackagerManager(t *testing.T) (*Manager, *crypto.KeyPair, *db.SQLiteDB) {
	t.Helper()
	mg, _, releasePub := buildTestRelease(t, "v1.2.3", "1.2.3")
	store := testStore(t)
	downloadDir := filepath.Join(t.TempDir(), "downloads")
	mgr, key := packagerManager(t, mg, store, releasePub, downloadDir)
	if _, err := mgr.SyncBaseRelease(context.Background(), "v1.2.3", false); err != nil {
		t.Fatal(err)
	}
	return mgr, key, store
}

func readTarGzEntries(t *testing.T, path string) map[string][]byte {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	gr, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	tr := tar.NewReader(gr)
	out := map[string][]byte{}
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if hdr.Typeflag != tar.TypeReg {
			continue
		}
		body, err := io.ReadAll(tr)
		if err != nil {
			t.Fatal(err)
		}
		out[hdr.Name] = body
	}
	return out
}

func readZipEntries(t *testing.T, path string) map[string][]byte {
	t.Helper()
	r, err := zip.OpenReader(path)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	out := map[string][]byte{}
	for _, f := range r.File {
		if f.FileInfo().IsDir() {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(rc)
		rc.Close()
		if err != nil {
			t.Fatal(err)
		}
		out[f.Name] = body
	}
	return out
}

func TestBuildPackagesPortableAndZip(t *testing.T) {
	mgr, key, store := syncedPackagerManager(t)

	res, err := mgr.BuildPackages(context.Background(), PackageRequest{
		Version: "1.2.3",
		Targets: []PackageTarget{
			{OS: "linux", Arch: "x86_64", Format: "portable"},
			{OS: "windows", Arch: "x86_64", Format: "zip"},
		},
		Config: packagerConfigRequest,
	})
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	if len(res.Failures) != 0 {
		t.Fatalf("failures = %+v", res.Failures)
	}
	if len(res.Artifacts) != 2 || res.Tag != "v1.2.3" || res.Version != "1.2.3" {
		t.Fatalf("result = %+v", res)
	}

	byOS := map[string]PackageArtifact{}
	for _, a := range res.Artifacts {
		byOS[a.Target.OS] = a
		if !strings.HasPrefix(a.Path, mgr.PackagesDir()) {
			t.Fatalf("artifact %s outside package cache: %s", a.Target.OS, a.Path)
		}
		sha, size, err := hashFile(a.Path)
		if err != nil {
			t.Fatal(err)
		}
		if sha != a.SHA256 || size != a.Size {
			t.Fatalf("artifact %s hash/size mismatch", a.Target.OS)
		}
		sidecar, err := os.ReadFile(a.Path + ".sha256")
		if err != nil || !strings.HasPrefix(string(sidecar), sha) {
			t.Fatalf("artifact %s sidecar missing or wrong: %v %q", a.Target.OS, err, sidecar)
		}
		if a.GUID == "" {
			t.Fatalf("artifact %s has no GUID", a.Target.OS)
		}
		if a.DownloadPath == "" {
			t.Fatalf("artifact %s was not copied to the download dir", a.Target.OS)
		}
		if _, err := os.Stat(a.DownloadPath); err != nil {
			t.Fatalf("download copy %s: %v", a.DownloadPath, err)
		}
	}

	lin := byOS["linux"]
	if filepath.Base(lin.Path) != "BetterDesk_Helpdesk_1.2.3_linux_x86_64_portable.tar.gz" {
		t.Fatalf("linux artifact name = %s", filepath.Base(lin.Path))
	}
	entries := readTarGzEntries(t, lin.Path)
	for _, want := range []string{"betterdesk", "data/app.dll", "helpdesk/setup.sh", "helpdesk/config.b64"} {
		if _, ok := entries[want]; !ok {
			t.Fatalf("portable archive is missing %s (has %v)", want, entries)
		}
	}
	cfg, err := VerifySignedClientConfig(key.PublicKeyBase64(), strings.TrimSpace(string(entries["helpdesk/config.b64"])))
	if err != nil {
		t.Fatalf("bundled config does not verify: %v", err)
	}
	if cfg.ServerURL != packagerConfigRequest.ServerURL || cfg.APIURL != packagerConfigRequest.APIURL {
		t.Fatalf("bundled config = %+v", cfg)
	}
	if !strings.Contains(string(entries["helpdesk/setup.sh"]), "secret-tool store") {
		t.Fatal("setup.sh lost its secret-tool call")
	}

	win := byOS["windows"]
	if filepath.Base(win.Path) != "BetterDesk_Helpdesk_1.2.3_windows_x86_64_zip.zip" {
		t.Fatalf("windows artifact name = %s", filepath.Base(win.Path))
	}
	zipEntries := readZipEntries(t, win.Path)
	for _, want := range []string{"betterdesk", "data/app.dll", "helpdesk/setup.ps1", "helpdesk/config.b64"} {
		if _, ok := zipEntries[want]; !ok {
			t.Fatalf("zip archive is missing %s (has %v)", want, zipEntries)
		}
	}
	if !strings.Contains(string(zipEntries["helpdesk/setup.ps1"]), "ProtectedData") {
		t.Fatal("setup.ps1 lost its DPAPI call")
	}

	rows, err := store.ListClientBuilds(db.ClientBuildFilter{Kind: db.ClientBuildKindPackage})
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 {
		t.Fatalf("package rows = %d, want 2", len(rows))
	}
	for _, row := range rows {
		if row.Status != db.ClientBuildStatusCached || row.Tag != "v1.2.3" || row.Version != "1.2.3" {
			t.Fatalf("unexpected package row %+v", row)
		}
	}
}

func TestBuildPackagesToolchainMissing(t *testing.T) {
	mgr, _, store := syncedPackagerManager(t)
	t.Setenv("PATH", t.TempDir())

	res, err := mgr.BuildPackages(context.Background(), PackageRequest{
		Version: "1.2.3",
		Targets: []PackageTarget{
			{OS: "windows", Arch: "x86_64", Format: "msi"},
			{OS: "linux", Arch: "x86_64", Format: "deb"},
			{OS: "macos", Arch: "aarch64", Format: "portable"},
		},
		Config: packagerConfigRequest,
	})
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	if len(res.Artifacts) != 1 || res.Artifacts[0].Target.OS != "macos" {
		t.Fatalf("artifacts = %+v, want only the macos portable", res.Artifacts)
	}
	if len(res.Failures) != 2 {
		t.Fatalf("failures = %+v", res.Failures)
	}
	for _, failure := range res.Failures {
		if failure.Code != PackageFailureToolchainMissing {
			t.Fatalf("failure %+v, want toolchain_missing", failure)
		}
		if !strings.Contains(failure.Error, "toolchain missing") {
			t.Fatalf("failure message = %q", failure.Error)
		}
	}
	rows, err := store.ListClientBuilds(db.ClientBuildFilter{Kind: db.ClientBuildKindPackage})
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 {
		t.Fatalf("package rows = %d, want 1", len(rows))
	}
}

func TestBuildPackagesBaseMissing(t *testing.T) {
	mgr, _, _ := syncedPackagerManager(t)

	res, err := mgr.BuildPackages(context.Background(), PackageRequest{
		Version: "1.2.3",
		Targets: []PackageTarget{
			{OS: "macos", Arch: "x86_64", Format: "portable"},
			{OS: "windows", Arch: "aarch64", Format: "zip"},
			{OS: "linux", Arch: "aarch64", Format: "portable"},
		},
		Config: packagerConfigRequest,
	})
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	if len(res.Artifacts) != 0 || len(res.Failures) != 3 {
		t.Fatalf("result = %+v", res)
	}
	for _, failure := range res.Failures {
		if failure.Code != PackageFailureBaseMissing {
			t.Fatalf("failure %+v, want base_missing", failure)
		}
	}
}

func TestBuildPackagesCacheReuseAndConfigChange(t *testing.T) {
	mgr, _, store := syncedPackagerManager(t)
	target := PackageTarget{OS: "linux", Arch: "x86_64", Format: "portable"}

	req := PackageRequest{Version: "1.2.3", Targets: []PackageTarget{target}, Config: packagerConfigRequest}
	first, err := mgr.BuildPackages(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if len(first.Failures) != 0 || len(first.Artifacts) != 1 {
		t.Fatalf("first build = %+v", first)
	}
	info1, err := os.Stat(first.Artifacts[0].Path)
	if err != nil {
		t.Fatal(err)
	}

	second, err := mgr.BuildPackages(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if second.Artifacts[0].Path != first.Artifacts[0].Path || second.Artifacts[0].GUID != first.Artifacts[0].GUID {
		t.Fatalf("cached rebuild drifted: %+v vs %+v", second.Artifacts[0], first.Artifacts[0])
	}
	info2, err := os.Stat(second.Artifacts[0].Path)
	if err != nil {
		t.Fatal(err)
	}
	if !info1.ModTime().Equal(info2.ModTime()) {
		t.Fatal("cached artifact was rebuilt instead of reused")
	}

	other := req
	other.Config.ServerURL = "https://other.example.com"
	third, err := mgr.BuildPackages(context.Background(), other)
	if err != nil {
		t.Fatal(err)
	}
	if len(third.Failures) != 0 || third.Artifacts[0].Path == first.Artifacts[0].Path {
		t.Fatalf("changed config did not produce a new cache entry: %+v", third)
	}

	rows, err := store.ListClientBuilds(db.ClientBuildFilter{Kind: db.ClientBuildKindPackage})
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 {
		t.Fatalf("package rows = %d, want 2", len(rows))
	}
	var revoked, cached int
	for _, row := range rows {
		switch row.Status {
		case db.ClientBuildStatusRevoked:
			revoked++
			if row.Path != first.Artifacts[0].Path {
				t.Fatalf("revoked row is not the stale artifact: %+v", row)
			}
		case db.ClientBuildStatusCached:
			cached++
			if row.Path != third.Artifacts[0].Path || row.SHA256 != third.Artifacts[0].SHA256 {
				t.Fatalf("cached row is not the new artifact: %+v", row)
			}
		default:
			t.Fatalf("unexpected row status %+v", row)
		}
	}
	if revoked != 1 || cached != 1 {
		t.Fatalf("rows revoked=%d cached=%d, want 1/1", revoked, cached)
	}
}

func TestValidatePackageRequest(t *testing.T) {
	good := PackageRequest{Version: "1.2.3", Targets: []PackageTarget{{OS: "linux", Arch: "x86_64", Format: "portable"}}}
	if err := validatePackageRequest(good); err != nil {
		t.Fatalf("valid request rejected: %v", err)
	}

	cases := []struct {
		name string
		mut  func(*PackageRequest)
	}{
		{"empty version", func(r *PackageRequest) { r.Version = "" }},
		{"unsafe version", func(r *PackageRequest) { r.Version = "../etc" }},
		{"no targets", func(r *PackageRequest) { r.Targets = nil }},
		{"unknown os", func(r *PackageRequest) { r.Targets[0].OS = "plan9" }},
		{"unknown arch", func(r *PackageRequest) { r.Targets[0].Arch = "riscv" }},
		{"format not for os", func(r *PackageRequest) { r.Targets[0].Format = "msi" }},
		{"duplicate", func(r *PackageRequest) { r.Targets = append(r.Targets, r.Targets[0]) }},
	}
	for _, tc := range cases {
		req := good
		req.Targets = append([]PackageTarget(nil), good.Targets...)
		tc.mut(&req)
		if err := validatePackageRequest(req); err == nil {
			t.Fatalf("%s: request accepted", tc.name)
		}
	}
}

func TestConfigFingerprintIgnoresGeneratedAt(t *testing.T) {
	cfg := ClientConnectionConfig{
		SchemaVersion:   ClientConfigSchemaVersion,
		ServerURL:       "https://desk.example.com",
		APIURL:          "https://desk.example.com/api",
		KeyID:           "abc123",
		ServerPublicKey: "pub",
		TokenEpoch:      3,
		GeneratedAt:     "2026-01-01T00:00:00Z",
	}
	one, err := configFingerprint(cfg)
	if err != nil {
		t.Fatal(err)
	}
	cfg.GeneratedAt = "2026-12-19T00:00:00Z"
	two, err := configFingerprint(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if one != two || len(one) != 16 {
		t.Fatalf("fingerprint unstable: %q vs %q", one, two)
	}
	cfg.ServerURL = "https://other.example.com"
	three, err := configFingerprint(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if three == one {
		t.Fatal("changed config kept the fingerprint")
	}
}

func TestMsiVersion(t *testing.T) {
	cases := map[string]string{
		"1.2.3":     "1.2.3.0",
		"1.5.0-54":  "1.5.0.0",
		"10.20.30":  "10.20.30.0",
		"1.2.3.4.5": "1.2.3.0",
		"abc":       "0.0.0.0",
		"99999.1.1": "0.1.1.0",
	}
	for in, want := range cases {
		if got := msiVersion(in); got != want {
			t.Fatalf("msiVersion(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestGenerateWxs(t *testing.T) {
	stage := t.TempDir()
	writeTestFile(t, filepath.Join(stage, "betterdesk.exe"), "MZ")
	writeTestFile(t, filepath.Join(stage, "data", "app.dll"), "bytes")
	writeTestFile(t, filepath.Join(stage, "helpdesk", "config.b64"), "cfg")

	wxs, err := generateWxs(stage, PackageTarget{OS: "windows", Arch: "x86_64", Format: "msi"}, "1.2.3")
	if err != nil {
		t.Fatal(err)
	}
	content := string(wxs)
	for _, want := range []string{
		`Version="1.2.3.0"`,
		`Platform="x64"`,
		`UpgradeCode="` + msiUpgradeCode + `"`,
		`Name="helpdesk"`,
		`Source="` + filepath.ToSlash(filepath.Join(stage, "betterdesk.exe")) + `"`,
	} {
		if !strings.Contains(content, want) {
			t.Fatalf("wxs is missing %q", want)
		}
	}
	if strings.Count(content, "<File ") != 3 {
		t.Fatalf("wxs file count = %d, want 3:\n%s", strings.Count(content, "<File "), content)
	}
	if strings.Count(content, "<ComponentRef ") != 3 {
		t.Fatalf("wxs component refs = %d, want 3", strings.Count(content, "<ComponentRef "))
	}

	var parsed wxsParseDoc
	if err := xml.Unmarshal([]byte(content), &parsed); err != nil {
		t.Fatalf("wxs is not well-formed XML: %v", err)
	}
	seen := map[string]bool{}
	for _, ref := range parsed.Product.Feature.ComponentRefs {
		if seen[ref.Id] {
			t.Fatalf("duplicate component ref %s", ref.Id)
		}
		seen[ref.Id] = true
	}
	if len(seen) != 3 {
		t.Fatalf("parsed component refs = %d, want 3", len(seen))
	}

	if _, err := generateWxs(t.TempDir(), PackageTarget{OS: "windows", Arch: "x86_64", Format: "msi"}, "1.2.3"); err == nil {
		t.Fatal("empty tree accepted")
	}
}

func TestExtractTarGzGuards(t *testing.T) {
	build := func(t *testing.T, entries []tar.Header, bodies map[string]string) string {
		t.Helper()
		var buf bytes.Buffer
		gw := gzip.NewWriter(&buf)
		tw := tar.NewWriter(gw)
		for _, hdr := range entries {
			if err := tw.WriteHeader(&hdr); err != nil {
				t.Fatal(err)
			}
			if body, ok := bodies[hdr.Name+hdr.Linkname]; ok {
				if _, err := tw.Write([]byte(body)); err != nil {
					t.Fatal(err)
				}
			}
		}
		tw.Close()
		gw.Close()
		return buf.String()
	}
	writeArchiveBytes := func(t *testing.T, data string) string {
		t.Helper()
		dir := t.TempDir()
		path := filepath.Join(dir, "base.tar.gz")
		if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
		return path
	}

	t.Run("valid entries extract", func(t *testing.T) {
		archive := build(t,
			[]tar.Header{{Name: "a/b.txt", Typeflag: tar.TypeReg, Mode: 0o644, Size: 2}},
			map[string]string{"a/b.txt": "hi"})
		dest := t.TempDir()
		if err := extractTarGz(writeArchiveBytes(t, archive), dest); err != nil {
			t.Fatal(err)
		}
		body, err := os.ReadFile(filepath.Join(dest, "a", "b.txt"))
		if err != nil || string(body) != "hi" {
			t.Fatalf("extracted file = %q, %v", body, err)
		}
	})

	for _, name := range []string{"../evil.txt", "/etc/passwd", ".."} {
		t.Run("rejects "+name, func(t *testing.T) {
			archive := build(t,
				[]tar.Header{{Name: name, Typeflag: tar.TypeReg, Mode: 0o644, Size: 2}},
				map[string]string{name: "no"})
			err := extractTarGz(writeArchiveBytes(t, archive), t.TempDir())
			if err == nil || !strings.Contains(err.Error(), "unsafe path") {
				t.Fatalf("err = %v, want unsafe path rejection", err)
			}
		})
	}

	t.Run("escaping symlink is skipped", func(t *testing.T) {
		archive := build(t,
			[]tar.Header{{Name: "link", Typeflag: tar.TypeSymlink, Linkname: "../../outside", Mode: 0o777}},
			nil)
		dest := t.TempDir()
		if err := extractTarGz(writeArchiveBytes(t, archive), dest); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Readlink(filepath.Join(dest, "link")); err == nil {
			t.Fatal("escaping symlink was created")
		}
	})
}

func writeTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}
