package clientbuild

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/unitronix/betterdesk-server/db"
)

// Update manifest persistence lives under <DataDir>/clientbuild/publish:
// one file per published version plus a "current" pointer the client-facing
// /api/software surface reads. The manifest itself is signed with this
// instance's update key (crypto/instancekeys KindUpdate); the rendezvous-key
// attestation is added by the API layer at serve time because it binds to the
// request host.

var (
	// ErrNoPackages means the requested version has no publishable packages.
	ErrNoPackages = errors.New("clientbuild: no cached packages")
	// ErrInstanceKeys means this server cannot sign update manifests.
	ErrInstanceKeys = errors.New("clientbuild: instance keys unavailable")
)

// UpdateManifestAsset is one published package inside the update manifest.
type UpdateManifestAsset struct {
	Name   string `json:"name"`
	OS     string `json:"os"`
	Arch   string `json:"arch"`
	Format string `json:"format"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
}

// UpdateManifestInfo is the persisted, signed update manifest.
type UpdateManifestInfo struct {
	Version     string               `json:"version"`
	PublishedAt string               `json:"published_at"`
	Manifest    json.RawMessage      `json:"manifest"`
	Signature   string               `json:"signature"`
	PublicKey   string               `json:"public_key"`
	Assets      []UpdateManifestAsset `json:"assets"`
}

// PublishDir returns the root of the published update manifests.
func (m *Manager) PublishDir() string {
	return filepath.Join(m.opts.DataDir, "clientbuild", "publish")
}

// PublishUpdate marks every cached package of one version as published and
// writes its signed update manifest. Clients only ever install from this
// server (section 10.6), so the manifest signature is the instance update key.
func (m *Manager) PublishUpdate(version string) (*UpdateManifestInfo, error) {
	version = strings.TrimSpace(version)
	if !packageVersionRegexp.MatchString(version) {
		return nil, fmt.Errorf("%w: package version %q is invalid", ErrInvalidRequest, version)
	}
	if m.opts.InstanceKeys == nil {
		return nil, fmt.Errorf("%w: instance keys are required to publish updates", ErrInstanceKeys)
	}

	builds, err := m.opts.Store.ListClientBuilds(db.ClientBuildFilter{Kind: db.ClientBuildKindPackage, Version: version})
	if err != nil {
		return nil, err
	}
	live := make([]*db.ClientBuild, 0, len(builds))
	for _, b := range builds {
		if b.Status != db.ClientBuildStatusRevoked {
			live = append(live, b)
		}
	}
	if len(live) == 0 {
		return nil, fmt.Errorf("%w for version %s", ErrNoPackages, version)
	}
	sort.Slice(live, func(i, j int) bool {
		a, b := live[i], live[j]
		if a.OS != b.OS {
			return a.OS < b.OS
		}
		if a.Arch != b.Arch {
			return a.Arch < b.Arch
		}
		return a.Format < b.Format
	})

	assets := make([]UpdateManifestAsset, 0, len(live))
	assetMaps := make([]map[string]any, 0, len(live))
	for _, b := range live {
		if _, err := os.Stat(b.Path); err != nil {
			return nil, fmt.Errorf("clientbuild: package %s (%s/%s/%s) is no longer on disk: %w", b.GUID, b.OS, b.Arch, b.Format, err)
		}
		asset := UpdateManifestAsset{Name: filepath.Base(b.Path), OS: b.OS, Arch: b.Arch, Format: b.Format, Size: b.SizeBytes, SHA256: b.SHA256}
		assets = append(assets, asset)
		assetMaps = append(assetMaps, map[string]any{
			"name":   asset.Name,
			"os":     asset.OS,
			"arch":   asset.Arch,
			"format": asset.Format,
			"size":   asset.Size,
			"sha256": asset.SHA256,
		})
	}

	publishedAt := utcNow()
	manifest, err := canonicalJSON(map[string]any{
		"schema_version": 1,
		"product":        packageName,
		"version":        version,
		"channel":        m.opts.Channel,
		"published_at":   publishedAt,
		"assets":         assetMaps,
	})
	if err != nil {
		return nil, err
	}

	set, err := m.opts.InstanceKeys.Load()
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInstanceKeys, err)
	}
	sig, err := set.Update.Sign(manifest)
	if err != nil {
		return nil, fmt.Errorf("clientbuild: update manifest signing failed: %w", err)
	}
	combined := make([]byte, 0, len(sig)+len(manifest))
	combined = append(combined, sig...)
	combined = append(combined, manifest...)

	for _, b := range live {
		if err := m.opts.Store.SetClientBuildStatus(b.GUID, db.ClientBuildStatusPublished); err != nil {
			return nil, err
		}
	}

	info := &UpdateManifestInfo{
		Version:     version,
		PublishedAt: publishedAt,
		Manifest:    json.RawMessage(append([]byte(nil), manifest...)),
		Signature:   base64.StdEncoding.EncodeToString(combined),
		PublicKey:   set.Update.PublicKeyBase64(),
		Assets:      assets,
	}
	if err := m.writePublishedManifest(info); err != nil {
		return nil, err
	}
	return info, nil
}

func (m *Manager) writePublishedManifest(info *UpdateManifestInfo) error {
	dir := m.PublishDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	raw, err := json.Marshal(info)
	if err != nil {
		return err
	}
	manifestPath := filepath.Join(dir, info.Version+".json")
	tmp := manifestPath + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmp, manifestPath); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "current"), []byte(info.Version+"\n"), 0o644)
}

// PublishedUpdate returns the manifest currently offered to clients, or nil
// when nothing has been published yet.
func (m *Manager) PublishedUpdate() (*UpdateManifestInfo, error) {
	currentPath := filepath.Join(m.PublishDir(), "current")
	rawVersion, err := os.ReadFile(currentPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	version := strings.TrimSpace(string(rawVersion))
	if version == "" {
		return nil, nil
	}
	manifestPath := filepath.Join(m.PublishDir(), version+".json")
	raw, err := os.ReadFile(manifestPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	info := &UpdateManifestInfo{}
	if err := json.Unmarshal(raw, info); err != nil {
		return nil, fmt.Errorf("clientbuild: published manifest %s parse: %w", manifestPath, err)
	}
	return info, nil
}

// PackageSignatureContext returns the domain-separated bytes the instance
// update key signs for a single published package, so a client can verify one
// download link without fetching the whole manifest.
func PackageSignatureContext(version, name, sha256 string) []byte {
	return []byte("BetterDesk helpdesk package v1\n" + version + "\n" + name + "\n" + sha256)
}