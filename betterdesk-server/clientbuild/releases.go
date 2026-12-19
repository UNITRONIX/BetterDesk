package clientbuild

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/unitronix/betterdesk-server/db"
)

const (
	feedAppName          = "betterdesk-client"
	feedPackageID        = "betterdesk-desktop"
	feedSignatureKeyID   = "2026-ed25519-betterdesk-client"
	feedSignatureContext = "BetterDesk client update metadata v1\n"
	desktopManifestName  = "betterdesk-desktop-manifest.json"
	syncMarkerName       = ".sync.json"

	httpUserAgent   = "BetterDesk-Server-ClientBuilds"
	maxAssetBytes   = 2 << 30 // 2 GiB per asset, mirrors the Node support-import cap
	maxMetadataSize = 4 << 20
	maxJSONSize     = 8 << 20
	maxRedirects    = 3
)

// Literal host allowlist for redirects (parity with genericAgentReleaseService.js
// so CodeQL sees untainted hostnames after the lookup).
var allowedFetchHosts = map[string]bool{
	"api.github.com":                       true,
	"github.com":                           true,
	"objects.githubusercontent.com":        true,
	"release-assets.githubusercontent.com": true,
	"raw.githubusercontent.com":            true,
}

// ErrInvalidTag marks a requested release tag that never could have existed
// (bad shape), so API handlers can answer 400 instead of 502.
var ErrInvalidTag = errors.New("clientbuild: invalid release tag")

var (
	safeAssetNamePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

	// Desktop asset naming mirrors scripts/generate_release_download_table.py in the
	// client repository. Windows installers carry no OS token; AppImage follows the
	// same shape but is a Linux artifact (build_update_feed.py ARTIFACT_PATTERNS).
	reWinInstaller = regexp.MustCompile(`^betterdesk-(\d[\w.-]*?)-(x86_64|aarch64)\.(exe|msi|AppImage)$`)
	reWinPortable  = regexp.MustCompile(`^betterdesk-(\d[\w.-]*?)-windows-(x86_64|aarch64)\.tar\.gz$`)
	reLinuxPkg     = regexp.MustCompile(`^betterdesk-(\d[\w.-]*?)-linux-(x86_64|aarch64)(?:-(suse))?(\.deb|\.rpm|\.AppImage|-portable\.tar\.gz)$`)
	reMacPkg       = regexp.MustCompile(`^betterdesk-(\d[\w.-]*?)-macos-(x86_64|aarch64)\.(dmg|tar\.gz)$`)
)

// classifyDesktopAsset maps an upstream desktop asset name to (os, arch, format).
func classifyDesktopAsset(name string) (assetOS, arch, format string, ok bool) {
	if !safeAssetNamePattern.MatchString(name) {
		return "", "", "", false
	}
	if strings.HasPrefix(name, "betterdesk-support-") || strings.Contains(name, "template") {
		return "", "", "", false
	}
	if m := reWinInstaller.FindStringSubmatch(name); m != nil {
		ext := strings.ToLower(m[3])
		if ext == "appimage" {
			return "linux", m[2], "appimage", true
		}
		return "windows", m[2], ext, true
	}
	if m := reWinPortable.FindStringSubmatch(name); m != nil {
		return "windows", m[2], "portable", true
	}
	if m := reLinuxPkg.FindStringSubmatch(name); m != nil {
		switch ext := m[4]; {
		case ext == ".deb":
			return "linux", m[2], "deb", true
		case ext == ".rpm" && m[3] != "":
			return "linux", m[2], "suse", true
		case ext == ".rpm":
			return "linux", m[2], "rpm", true
		case ext == ".AppImage":
			return "linux", m[2], "appimage", true
		case ext == "-portable.tar.gz":
			return "linux", m[2], "portable", true
		}
		return "", "", "", false
	}
	if m := reMacPkg.FindStringSubmatch(name); m != nil {
		if m[3] == "dmg" {
			return "macos", m[2], "dmg", true
		}
		return "macos", m[2], "portable", true
	}
	return "", "", "", false
}

type feedArtifact struct {
	Platform string `json:"platform"`
	Arch     string `json:"arch"`
	Format   string `json:"format"`
	URL      string `json:"url"`
	FileName string `json:"file_name"`
	Size     int64  `json:"size"`
	SHA256   string `json:"sha256"`
}

type feedMetadata struct {
	SchemaVersion  int            `json:"schema_version"`
	App            string         `json:"app"`
	PackageID      string         `json:"package_id"`
	Version        string         `json:"version"`
	ReleaseID      string         `json:"release_id"`
	PublishedAt    string         `json:"published_at"`
	SignatureKeyID string         `json:"signature_key_id"`
	Artifacts      []feedArtifact `json:"artifacts"`
}

type feedSignatureFile struct {
	SchemaVersion int    `json:"schema_version"`
	Algorithm     string `json:"algorithm"`
	KeyID         string `json:"key_id"`
	Signature     string `json:"signature"`
}

type manifestAsset struct {
	Name   string `json:"name"`
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
}

type desktopManifest struct {
	SchemaVersion int             `json:"schema_version"`
	Product       string          `json:"product"`
	SKU           string          `json:"sku"`
	Variant       string          `json:"variant"`
	Version       string          `json:"version"`
	Assets        []manifestAsset `json:"assets"`
}

type ghAsset struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
	Size int64  `json:"size"`
}

type ghRelease struct {
	TagName    string    `json:"tag_name"`
	Draft      bool      `json:"draft"`
	Prerelease bool      `json:"prerelease"`
	Assets     []ghAsset `json:"assets"`
}

// SyncedArtifact is one verified base binary cached locally.
type SyncedArtifact struct {
	Name   string `json:"name"`
	OS     string `json:"os"`
	Arch   string `json:"arch"`
	Format string `json:"format"`
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
	// Signed is true when the artifact was covered by the Ed25519-signed appcast
	// feed. tar.gz portables sit outside the upstream feed patterns and are only
	// covered by the unsigned desktop manifest (documented limitation).
	Signed bool   `json:"signed"`
	GUID   string `json:"guid,omitempty"`
}

// SyncResult describes one completed base-release import.
type SyncResult struct {
	Tag         string           `json:"tag"`
	Version     string           `json:"version"`
	ReleaseID   string           `json:"release_id"`
	PublishedAt string           `json:"published_at"`
	Channel     string           `json:"channel"`
	CacheDir    string           `json:"cache_dir"`
	SyncedAt    string           `json:"synced_at"`
	Artifacts   []SyncedArtifact `json:"artifacts"`
	Skipped     []string         `json:"skipped,omitempty"`
}

type expectedArtifact struct {
	Name   string
	OS     string
	Arch   string
	Format string
	SHA256 string
	Size   int64
	Signed bool
}

func (m *Manager) httpClient() *http.Client {
	if m.opts.HTTPClient != nil {
		return m.opts.HTTPClient
	}
	return &http.Client{
		Timeout: 5 * time.Minute,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) > maxRedirects {
				return errors.New("clientbuild: redirect limit exceeded")
			}
			if req.URL.Scheme != "https" {
				return errors.New("clientbuild: redirect to a non-HTTPS host blocked")
			}
			if !allowedFetchHosts[strings.ToLower(req.URL.Hostname())] {
				return errors.New("clientbuild: redirect host not in the GitHub allowlist")
			}
			return nil
		},
	}
}

func (m *Manager) fetchJSON(ctx context.Context, rawURL, accept string, limit int64, dest any) error {
	data, err := m.fetchBytes(ctx, rawURL, accept, limit)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(data, dest); err != nil {
		return fmt.Errorf("clientbuild: parse JSON from %s: %w", rawURL, err)
	}
	return nil
}

func (m *Manager) fetchBytes(ctx context.Context, rawURL, accept string, limit int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", httpUserAgent)
	req.Header.Set("Accept", accept)
	resp, err := m.httpClient().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("clientbuild: GET %s: unexpected status %d", rawURL, resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("clientbuild: response from %s exceeds the size limit", rawURL)
	}
	return data, nil
}

func (m *Manager) discoverStableTag(ctx context.Context) (string, error) {
	url := fmt.Sprintf("%s/repos/%s/releases?per_page=30", m.opts.APIBase, m.opts.ReleaseRepo)
	var releases []ghRelease
	if err := m.fetchJSON(ctx, url, "application/vnd.github+json", maxJSONSize, &releases); err != nil {
		return "", err
	}
	for _, r := range releases {
		if r.Draft || r.Prerelease {
			continue
		}
		if stableTagPattern.MatchString(r.TagName) {
			return r.TagName, nil
		}
	}
	return "", errors.New("clientbuild: no stable v* release found")
}

func (m *Manager) fetchReleaseByTag(ctx context.Context, tag string) (*ghRelease, error) {
	url := fmt.Sprintf("%s/repos/%s/releases/tags/%s", m.opts.APIBase, m.opts.ReleaseRepo, tag)
	release := &ghRelease{}
	if err := m.fetchJSON(ctx, url, "application/vnd.github+json", maxJSONSize, release); err != nil {
		return nil, err
	}
	if release.TagName != tag {
		return nil, fmt.Errorf("clientbuild: release tag mismatch: want %s got %s", tag, release.TagName)
	}
	return release, nil
}

func (m *Manager) assetURL(tag, name string) string {
	return fmt.Sprintf("%s/%s/%s", m.opts.ReleaseBaseURL, tag, name)
}

// verifyFeedSignature replicates the client repository's verification rules:
// Ed25519 over the literal context string followed by the exact feed file bytes.
func verifyFeedSignature(publicKeyB64 string, metadata, sigFile []byte) error {
	pub, err := base64.StdEncoding.DecodeString(publicKeyB64)
	if err != nil || len(pub) != ed25519.PublicKeySize {
		return errors.New("clientbuild: release public key must be base64 of 32 bytes")
	}
	var sig feedSignatureFile
	if err := json.Unmarshal(sigFile, &sig); err != nil {
		return fmt.Errorf("clientbuild: feed signature parse: %w", err)
	}
	if sig.SchemaVersion != 1 {
		return fmt.Errorf("clientbuild: unsupported feed signature schema %d", sig.SchemaVersion)
	}
	if sig.Algorithm != "ed25519" {
		return fmt.Errorf("clientbuild: unsupported feed signature algorithm %q", sig.Algorithm)
	}
	if sig.KeyID != feedSignatureKeyID {
		return fmt.Errorf("clientbuild: unexpected feed signature key id %q", sig.KeyID)
	}
	rawSig, err := base64.StdEncoding.DecodeString(sig.Signature)
	if err != nil {
		return fmt.Errorf("clientbuild: feed signature is not base64: %w", err)
	}
	payload := make([]byte, 0, len(feedSignatureContext)+len(metadata))
	payload = append(payload, feedSignatureContext...)
	payload = append(payload, metadata...)
	if !ed25519.Verify(ed25519.PublicKey(pub), payload, rawSig) {
		return errors.New("clientbuild: feed signature verification failed")
	}
	return nil
}

func parseFeedMetadata(raw []byte, tag, version string) (*feedMetadata, error) {
	var meta feedMetadata
	if err := json.Unmarshal(raw, &meta); err != nil {
		return nil, fmt.Errorf("clientbuild: feed metadata parse: %w", err)
	}
	if meta.SchemaVersion != 1 {
		return nil, fmt.Errorf("clientbuild: unsupported feed schema %d", meta.SchemaVersion)
	}
	if meta.App != feedAppName {
		return nil, fmt.Errorf("clientbuild: unexpected feed app %q", meta.App)
	}
	if meta.PackageID != feedPackageID {
		return nil, fmt.Errorf("clientbuild: unexpected feed package id %q", meta.PackageID)
	}
	if meta.ReleaseID != tag {
		return nil, fmt.Errorf("clientbuild: feed release id %q does not match tag %q", meta.ReleaseID, tag)
	}
	if meta.Version != version {
		return nil, fmt.Errorf("clientbuild: feed version %q does not match tag %q", meta.Version, tag)
	}
	if meta.SignatureKeyID != feedSignatureKeyID {
		return nil, fmt.Errorf("clientbuild: unexpected feed signature key id %q", meta.SignatureKeyID)
	}
	if len(meta.Artifacts) == 0 {
		return nil, errors.New("clientbuild: feed contains no artifacts")
	}
	return &meta, nil
}

func parseDesktopManifest(raw []byte, version string) (*desktopManifest, error) {
	var manifest desktopManifest
	if err := json.Unmarshal(raw, &manifest); err != nil {
		return nil, fmt.Errorf("clientbuild: desktop manifest parse: %w", err)
	}
	if manifest.SchemaVersion != 1 {
		return nil, fmt.Errorf("clientbuild: unsupported desktop manifest schema %d", manifest.SchemaVersion)
	}
	if manifest.Variant != "clean" {
		return nil, fmt.Errorf("clientbuild: unexpected desktop manifest variant %q", manifest.Variant)
	}
	if manifest.Version != version {
		return nil, fmt.Errorf("clientbuild: desktop manifest version %q does not match release version %q", manifest.Version, version)
	}
	return &manifest, nil
}

// SyncBaseRelease imports (and verifies) the base binaries of one upstream
// release into <DataDir>/clientbuild/base/<tag>/ and registers them in the
// client_builds table. An empty tag resolves to the newest stable release.
func (m *Manager) SyncBaseRelease(ctx context.Context, tag string, force bool) (*SyncResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	tag = strings.TrimSpace(tag)
	if tag == "" {
		resolved, err := m.discoverStableTag(ctx)
		if err != nil {
			return nil, err
		}
		tag = resolved
	}
	if !stableTagPattern.MatchString(tag) {
		return nil, fmt.Errorf("%w: %q must be a stable vMAJOR.MINOR.PATCH tag", ErrInvalidTag, tag)
	}
	version := strings.TrimPrefix(tag, "v")
	m.setSyncing(true, tag)
	defer m.setSyncing(false, "")

	cacheDir := filepath.Join(m.BaseDir(), tag)
	markerPath := filepath.Join(cacheDir, syncMarkerName)
	if !force {
		if cached, err := readSyncMarker(markerPath); err == nil && cached.Tag == tag && markerArtifactsPresent(cached) {
			if err := m.registerBaseBuilds(cached); err != nil {
				return nil, err
			}
			return cached, nil
		}
	}

	release, err := m.fetchReleaseByTag(ctx, tag)
	if err != nil {
		return nil, err
	}
	assetsByName := make(map[string]ghAsset, len(release.Assets))
	for _, a := range release.Assets {
		if safeAssetNamePattern.MatchString(a.Name) {
			assetsByName[a.Name] = a
		}
	}

	feedName := m.opts.Channel + ".json"
	sigName := feedName + ".sig"
	for _, required := range []string{feedName, sigName, desktopManifestName} {
		if _, ok := assetsByName[required]; !ok {
			return nil, fmt.Errorf("clientbuild: release %s is missing the %s asset", tag, required)
		}
	}
	feedRaw, err := m.fetchAsset(ctx, tag, feedName, maxMetadataSize)
	if err != nil {
		return nil, err
	}
	sigRaw, err := m.fetchAsset(ctx, tag, sigName, maxMetadataSize)
	if err != nil {
		return nil, err
	}
	manifestRaw, err := m.fetchAsset(ctx, tag, desktopManifestName, maxMetadataSize)
	if err != nil {
		return nil, err
	}
	if err := verifyFeedSignature(m.opts.ReleasePublicKey, feedRaw, sigRaw); err != nil {
		return nil, err
	}
	meta, err := parseFeedMetadata(feedRaw, tag, version)
	if err != nil {
		return nil, err
	}
	manifest, err := parseDesktopManifest(manifestRaw, version)
	if err != nil {
		return nil, err
	}

	expected, feedByFile, err := m.buildExpectations(meta, manifest, tag, assetsByName)
	if err != nil {
		return nil, err
	}
	var skipped []string
	for _, ma := range manifest.Assets {
		if _, ok := assetsByName[ma.Name]; !ok {
			continue
		}
		if _, covered := feedByFile[ma.Name]; covered {
			continue
		}
		if _, _, _, ok := classifyDesktopAsset(ma.Name); !ok {
			skipped = append(skipped, ma.Name)
		}
	}

	if err := os.MkdirAll(cacheDir, 0o755); err != nil {
		return nil, err
	}
	artifacts := make([]SyncedArtifact, 0, len(expected))
	for _, exp := range expected {
		path, err := m.downloadVerified(ctx, tag, cacheDir, exp)
		if err != nil {
			return nil, err
		}
		artifacts = append(artifacts, SyncedArtifact{
			Name:   exp.Name,
			OS:     exp.OS,
			Arch:   exp.Arch,
			Format: exp.Format,
			Path:   path,
			SHA256: exp.SHA256,
			Size:   exp.Size,
			Signed: exp.Signed,
		})
	}

	result := &SyncResult{
		Tag:         tag,
		Version:     version,
		ReleaseID:   release.TagName,
		PublishedAt: meta.PublishedAt,
		Channel:     m.opts.Channel,
		CacheDir:    cacheDir,
		SyncedAt:    utcNow(),
		Artifacts:   artifacts,
		Skipped:     skipped,
	}
	if err := writeSyncMarker(markerPath, result); err != nil {
		return nil, err
	}
	if err := m.registerBaseBuilds(result); err != nil {
		return nil, err
	}
	return result, nil
}

// buildExpectations merges the signed feed (hard trust anchor) with the desktop
// manifest (supplements unsigned tar.gz portables) into a deduplicated download list.
func (m *Manager) buildExpectations(meta *feedMetadata, manifest *desktopManifest, tag string, assetsByName map[string]ghAsset) ([]expectedArtifact, map[string]feedArtifact, error) {
	expected := make([]expectedArtifact, 0, len(meta.Artifacts))
	feedByFile := make(map[string]feedArtifact, len(meta.Artifacts))
	seen := make(map[string]bool, len(meta.Artifacts)+len(manifest.Assets))

	for _, art := range meta.Artifacts {
		if !safeAssetNamePattern.MatchString(art.FileName) {
			return nil, nil, fmt.Errorf("clientbuild: unsafe feed artifact name %q", art.FileName)
		}
		wantURL := m.assetURL(tag, art.FileName)
		if art.URL != wantURL {
			return nil, nil, fmt.Errorf("clientbuild: feed artifact url mismatch for %s", art.FileName)
		}
		if art.Size <= 0 {
			return nil, nil, fmt.Errorf("clientbuild: feed artifact %s has invalid size %d", art.FileName, art.Size)
		}
		if asset, ok := assetsByName[art.FileName]; ok && asset.Size != 0 && asset.Size != art.Size {
			return nil, nil, fmt.Errorf("clientbuild: feed size for %s disagrees with the release asset listing", art.FileName)
		}
		if seen[art.FileName] {
			return nil, nil, fmt.Errorf("clientbuild: duplicate feed artifact %s", art.FileName)
		}
		seen[art.FileName] = true
		feedByFile[art.FileName] = art
		expected = append(expected, expectedArtifact{
			Name: art.FileName, OS: art.Platform, Arch: art.Arch, Format: art.Format,
			SHA256: strings.ToLower(art.SHA256), Size: art.Size, Signed: true,
		})
	}

	for _, ma := range manifest.Assets {
		if ma.Name == desktopManifestName || !safeAssetNamePattern.MatchString(ma.Name) {
			continue
		}
		if feedArt, ok := feedByFile[ma.Name]; ok {
			if !strings.EqualFold(feedArt.SHA256, ma.SHA256) || feedArt.Size != ma.Size {
				return nil, nil, fmt.Errorf("clientbuild: signed feed and desktop manifest disagree on %s", ma.Name)
			}
			continue
		}
		if seen[ma.Name] {
			continue
		}
		if _, ok := assetsByName[ma.Name]; !ok {
			continue
		}
		assetOS, arch, format, ok := classifyDesktopAsset(ma.Name)
		if !ok {
			continue
		}
		if ma.Size <= 0 {
			return nil, nil, fmt.Errorf("clientbuild: manifest asset %s has invalid size %d", ma.Name, ma.Size)
		}
		seen[ma.Name] = true
		expected = append(expected, expectedArtifact{
			Name: ma.Name, OS: assetOS, Arch: arch, Format: format,
			SHA256: strings.ToLower(ma.SHA256), Size: ma.Size, Signed: false,
		})
	}
	return expected, feedByFile, nil
}

// fetchAsset streams a release asset to memory with a strict size cap; used for
// the feed/manifest metadata files only.
func (m *Manager) fetchAsset(ctx context.Context, tag, name string, limit int64) ([]byte, error) {
	return m.fetchBytes(ctx, m.assetURL(tag, name), "application/octet-stream", limit)
}

// downloadVerified streams one asset to a staging file, verifies size and
// SHA-256 against the expectation, then renames it into the cache.
func (m *Manager) downloadVerified(ctx context.Context, tag, cacheDir string, exp expectedArtifact) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, m.assetURL(tag, exp.Name), nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", httpUserAgent)
	req.Header.Set("Accept", "application/octet-stream")
	resp, err := m.httpClient().Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("clientbuild: download %s: unexpected status %d", exp.Name, resp.StatusCode)
	}

	part := filepath.Join(cacheDir, exp.Name+".part")
	final := filepath.Join(cacheDir, exp.Name)
	_ = os.Remove(part)
	f, err := os.Create(part)
	if err != nil {
		return "", err
	}
	hasher := sha256.New()
	written, err := io.Copy(io.MultiWriter(f, hasher), io.LimitReader(resp.Body, maxAssetBytes+1))
	closeErr := f.Close()
	if err != nil {
		_ = os.Remove(part)
		return "", err
	}
	if closeErr != nil {
		_ = os.Remove(part)
		return "", closeErr
	}
	if written > maxAssetBytes {
		_ = os.Remove(part)
		return "", fmt.Errorf("clientbuild: asset %s exceeds the size limit", exp.Name)
	}
	if written != exp.Size {
		_ = os.Remove(part)
		return "", fmt.Errorf("clientbuild: asset %s size mismatch: want %d got %d", exp.Name, exp.Size, written)
	}
	if got := hex.EncodeToString(hasher.Sum(nil)); got != exp.SHA256 {
		_ = os.Remove(part)
		return "", fmt.Errorf("clientbuild: asset %s sha256 mismatch: want %s got %s", exp.Name, exp.SHA256, got)
	}
	if err := os.Rename(part, final); err != nil {
		_ = os.Remove(part)
		return "", err
	}
	return final, nil
}

func readSyncMarker(path string) (*SyncResult, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	res := &SyncResult{}
	if err := json.Unmarshal(raw, res); err != nil {
		return nil, err
	}
	return res, nil
}

func writeSyncMarker(path string, res *SyncResult) error {
	raw, err := json.MarshalIndent(res, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func markerArtifactsPresent(res *SyncResult) bool {
	if len(res.Artifacts) == 0 {
		return false
	}
	for _, a := range res.Artifacts {
		info, err := os.Stat(a.Path)
		if err != nil || info.Size() != a.Size {
			return false
		}
	}
	return true
}

func (m *Manager) registerBaseBuilds(res *SyncResult) error {
	for i := range res.Artifacts {
		a := &res.Artifacts[i]
		existing, err := m.opts.Store.GetClientBuildByTarget(db.ClientBuildKindBase, res.Tag, res.Version, a.OS, a.Arch, a.Format)
		if err != nil {
			return err
		}
		if existing != nil {
			a.GUID = existing.GUID
			continue
		}
		build := &db.ClientBuild{
			Kind:      db.ClientBuildKindBase,
			Version:   res.Version,
			Tag:       res.Tag,
			OS:        a.OS,
			Arch:      a.Arch,
			Format:    a.Format,
			Path:      a.Path,
			SHA256:    a.SHA256,
			SizeBytes: a.Size,
			Status:    db.ClientBuildStatusCached,
		}
		if err := m.opts.Store.CreateClientBuild(build); err != nil {
			return err
		}
		a.GUID = build.GUID
	}
	return nil
}
