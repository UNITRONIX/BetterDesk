// Package portalreleases reads the signed Support Agent release cache that
// the public /portal page and /api/portal/installers serve. Importing releases
// stays with the Node release service until the client-build phases; this
// package only resolves the same cache directory read-only, with the same
// path confinement and configured-Windows manifest validation.
package portalreleases

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

const (
	defaultRepo             = "UNITRONIX/BetterDesk-Client"
	defaultReleasePublicKey = "eXGPOvUvFfz1FGGbYogKfYEEWVWzeJEKpmI1ngAU490="
	defaultDataDir          = "web-nodejs/data"
)

// Asset is one file listed in a signed release manifest.
type Asset struct {
	Name     string `json:"name"`
	Platform string `json:"platform"`
	Arch     string `json:"arch"`
	Format   string `json:"format"`
	SHA256   string `json:"sha256"`
	Size     int64  `json:"size"`
}

// Manifest is the stored release description (manifest.json).
type Manifest struct {
	SchemaVersion  int     `json:"schema_version"`
	SKU            string  `json:"sku"`
	Generic        *bool   `json:"generic"`
	ExternalConfig *bool   `json:"external_config"`
	Assets         []Asset `json:"assets"`
	ReleaseTag     string  `json:"release_tag"`
	ImportedAt     string  `json:"imported_at"`
}

// Release is one cached release directory.
type Release struct {
	Tag        string   `json:"tag"`
	ImportedAt string   `json:"imported_at"`
	Manifest   Manifest `json:"manifest"`
}

// ErrInvalidName reports a tag or asset name that is not a safe path segment.
var ErrInvalidName = errors.New("portalreleases: invalid name")

var (
	safeNamePattern   = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)
	configuredPattern = regexp.MustCompile(`^betterdesk-support-configured-windows-(x86_64|aarch64)(-install)?\.exe$`)
)

// ConfiguredWindowsMode mirrors BETTERDESK_SUPPORT_RELEASE_KIND=configured-windows.
func ConfiguredWindowsMode() bool {
	return strings.EqualFold(strings.TrimSpace(os.Getenv("BETTERDESK_SUPPORT_RELEASE_KIND")), "configured-windows")
}

// ReleasePublicKeyText mirrors the Node release service's key resolution.
func ReleasePublicKeyText() string {
	if value := strings.TrimSpace(os.Getenv("BETTERDESK_SUPPORT_RELEASE_PUBLIC_KEY")); value != "" {
		return value
	}
	if ConfiguredWindowsMode() {
		return ""
	}
	return defaultReleasePublicKey
}

// DataDir resolves the shared console data directory the release cache lives in.
func DataDir() string {
	for _, key := range []string{"DATA_DIR", "CONSOLE_DATA_DIR"} {
		if value := strings.TrimSpace(os.Getenv(key)); value != "" {
			return value
		}
	}
	if _, err := os.Stat("/.dockerenv"); err == nil {
		return "/app/data"
	}
	for _, candidate := range []string{defaultDataDir, filepath.Join("..", defaultDataDir)} {
		if info, err := os.Stat(candidate); err == nil && info.IsDir() {
			return candidate
		}
	}
	return defaultDataDir
}

// Root returns the directory holding cached release folders.
func Root() string {
	if override := strings.TrimSpace(os.Getenv("BETTERDESK_SUPPORT_RELEASES_DIR")); override != "" {
		return override
	}
	modules := filepath.Join(DataDir(), "modules")
	if !ConfiguredWindowsMode() {
		return filepath.Join(modules, "betterdesk-support-releases")
	}
	repo := strings.TrimSpace(os.Getenv("BETTERDESK_SUPPORT_RELEASE_REPO"))
	source := repo + "\n" + ReleasePublicKeyText()
	sum := sha256.Sum256([]byte(source))
	return filepath.Join(modules, "betterdesk-support-qs-releases", hex.EncodeToString(sum[:]))
}

// CacheDirExists reports whether the release cache directory exists.
func CacheDirExists() bool {
	info, err := os.Stat(Root())
	return err == nil && info.IsDir()
}

// SafeName returns name when it is a safe single path segment, else ErrInvalidName.
func SafeName(name string) (string, error) {
	if name == "" || name == "." || name == ".." || !safeNamePattern.MatchString(name) {
		return "", ErrInvalidName
	}
	return name, nil
}

func validConfiguredWindowsAssets(assets []Asset) bool {
	names := make(map[string]bool, len(assets))
	for _, asset := range assets {
		names[asset.Name] = true
	}
	if len(names) != len(assets) {
		return false
	}
	for _, asset := range assets {
		match := configuredPattern.FindStringSubmatch(asset.Name)
		if match == nil || asset.Platform != "windows" || asset.Arch != match[1] {
			return false
		}
		wantFormat := "exe"
		counterpart := asset.Name
		if match[2] != "" {
			wantFormat = "setup-exe"
			counterpart = strings.TrimSuffix(asset.Name, "-install.exe") + ".exe"
		} else {
			counterpart = strings.TrimSuffix(asset.Name, ".exe") + "-install.exe"
		}
		if asset.Format != wantFormat || !names[counterpart] {
			return false
		}
	}
	return true
}

// ListCached returns the valid cached releases sorted newest-first. A missing
// cache directory yields an empty list; a read error is returned so the caller
// can distinguish an unreadable cache.
func ListCached() ([]Release, error) {
	root := Root()
	entries, err := os.ReadDir(root)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	releases := make([]Release, 0, len(entries))
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(root, entry.Name(), "manifest.json"))
		if err != nil {
			continue
		}
		var manifest Manifest
		if err := json.Unmarshal(raw, &manifest); err != nil {
			continue
		}
		if ConfiguredWindowsMode() {
			if entry.Name() != manifest.ReleaseTag || manifest.Generic == nil || *manifest.Generic ||
				len(manifest.Assets) == 0 || !validConfiguredWindowsAssets(manifest.Assets) {
				continue
			}
		}
		releases = append(releases, Release{
			Tag:        entry.Name(),
			ImportedAt: manifest.ImportedAt,
			Manifest:   manifest,
		})
	}
	sort.SliceStable(releases, func(i, j int) bool {
		return compareTags(releases[i].Tag, releases[j].Tag) > 0
	})
	return releases, nil
}

// ResolveAsset returns the absolute path of one cached release asset, confined
// to the release cache root.
func ResolveAsset(tag, name string) (string, error) {
	safeTag, err := SafeName(tag)
	if err != nil {
		return "", err
	}
	safeAsset, err := SafeName(name)
	if err != nil {
		return "", err
	}
	root := Root()
	candidate := filepath.Join(root, safeTag, safeAsset)
	rel, err := filepath.Rel(root, candidate)
	if err != nil || strings.HasPrefix(rel, "..") || filepath.IsAbs(rel) {
		return "", ErrInvalidName
	}
	info, err := os.Lstat(candidate)
	if err != nil || !info.Mode().IsRegular() {
		return "", os.ErrNotExist
	}
	return candidate, nil
}

// ConfiguredWindowsDir returns BETTERDESK_PORTAL_WINDOWS_QS_DIR and whether it
// is usable (an absolute path).
func ConfiguredWindowsDir() (string, bool) {
	root := strings.TrimSpace(os.Getenv("BETTERDESK_PORTAL_WINDOWS_QS_DIR"))
	if root == "" || !filepath.IsAbs(root) {
		return root, false
	}
	return root, true
}

// ParseConfiguredWindowsName matches a configured QuickSupport EXE name and
// returns its architecture and format.
func ParseConfiguredWindowsName(name string) (arch, format string, ok bool) {
	match := configuredPattern.FindStringSubmatch(name)
	if match == nil {
		return "", "", false
	}
	arch = match[1]
	format = "exe"
	if match[2] != "" {
		format = "setup-exe"
	}
	return arch, format, true
}

// compareTags applies a natural numeric comparison so support-v0.0.10 sorts
// above support-v0.0.9, matching the Node localeCompare numeric ordering.
func compareTags(a, b string) int {
	ai, bi := 0, 0
	for ai < len(a) && bi < len(b) {
		ac, bc := a[ai], b[bi]
		if isDigit(ac) && isDigit(bc) {
			aStart, bStart := ai, bi
			for ai < len(a) && isDigit(a[ai]) {
				ai++
			}
			for bi < len(b) && isDigit(b[bi]) {
				bi++
			}
			aNum, _ := strconv.ParseUint(a[aStart:ai], 10, 64)
			bNum, _ := strconv.ParseUint(b[bStart:bi], 10, 64)
			if aNum != bNum {
				if aNum < bNum {
					return -1
				}
				return 1
			}
			continue
		}
		if ac != bc {
			if ac < bc {
				return -1
			}
			return 1
		}
		ai++
		bi++
	}
	switch {
	case len(a)-ai < len(b)-bi:
		return -1
	case len(a)-ai > len(b)-bi:
		return 1
	}
	return 0
}

func isDigit(c byte) bool { return c >= '0' && c <= '9' }
