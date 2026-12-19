// Package clientbuild assembles BetterDesk helpdesk client packages on the
// server side. Base binaries are imported once per upstream release from
// signed GitHub releases, the connection config is generated and signed with
// the server key, and per-platform installers are packaged from the cached
// base binaries. Private key material never leaves the process.
package clientbuild

import (
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/unitronix/betterdesk-server/crypto"
	"github.com/unitronix/betterdesk-server/crypto/instancekeys"
	"github.com/unitronix/betterdesk-server/db"
)

const (
	defaultReleaseRepo      = "UNITRONIX/BetterDesk-Client"
	defaultReleasePublicKey = "gH5LBsX5/hCkH7Kt1dn4AUYX2mC0sVJjMIVa3Uq25eU="
	defaultChannel          = "stable"
	defaultAPIBase          = "https://api.github.com"

	// Env overrides mirror the client repository names so operators rotate
	// both sides with the same variables.
	envReleaseRepo      = "BETTERDESK_CLIENT_RELEASE_REPO"
	envReleasePublicKey = "BETTERDESK_CLIENT_RELEASE_PUBLIC_KEY"
	envChannel          = "BETTERDESK_CLIENT_RELEASE_CHANNEL"

	repoPattern = `^[A-Za-z0-9._-]+/[A-Za-z0-9._-]+$`
)

var stableTagPattern = regexp.MustCompile(`^v\d+\.\d+\.\d+$`)

// Options configures a Manager. Zero values fall back to sensible defaults
// resolved by NewManager.
type Options struct {
	DataDir          string
	DownloadDir      string
	Store            db.ClientBuildStore
	InstanceKeys     *instancekeys.Manager
	ServerKey        *crypto.KeyPair
	ReleaseRepo      string
	ReleasePublicKey string
	Channel          string
	// APIBase overrides the GitHub API root; ReleaseBaseURL overrides the
	// canonical release download base. Both exist for tests (httptest) and
	// air-gapped mirrors; production keeps the defaults.
	APIBase        string
	ReleaseBaseURL string
	HTTPClient     *http.Client
}

// Manager serializes base-release sync and package builds ("one at a time")
// and exposes progress for the panel UI.
type Manager struct {
	opts Options

	mu         sync.Mutex // serializes sync/build operations
	stateMu    sync.Mutex
	syncing    bool
	currentTag string
}

func NewManager(opts Options) (*Manager, error) {
	if strings.TrimSpace(opts.DataDir) == "" {
		return nil, errors.New("clientbuild: DataDir is required")
	}
	if opts.Store == nil {
		return nil, errors.New("clientbuild: Store is required")
	}
	if opts.ReleaseRepo == "" {
		opts.ReleaseRepo = strings.TrimSpace(os.Getenv(envReleaseRepo))
	}
	if opts.ReleaseRepo == "" {
		opts.ReleaseRepo = defaultReleaseRepo
	}
	if !regexp.MustCompile(repoPattern).MatchString(opts.ReleaseRepo) {
		return nil, fmt.Errorf("clientbuild: invalid release repo %q", opts.ReleaseRepo)
	}
	if opts.ReleasePublicKey == "" {
		opts.ReleasePublicKey = strings.TrimSpace(os.Getenv(envReleasePublicKey))
	}
	if opts.ReleasePublicKey == "" {
		opts.ReleasePublicKey = defaultReleasePublicKey
	}
	pub, err := base64.StdEncoding.DecodeString(opts.ReleasePublicKey)
	if err != nil || len(pub) != 32 {
		return nil, errors.New("clientbuild: release public key must be base64 of 32 bytes")
	}
	if opts.Channel == "" {
		opts.Channel = strings.TrimSpace(os.Getenv(envChannel))
	}
	if opts.Channel == "" {
		opts.Channel = defaultChannel
	}
	if opts.Channel != "stable" && opts.Channel != "dev" {
		return nil, fmt.Errorf("clientbuild: channel must be stable or dev, got %q", opts.Channel)
	}
	if opts.APIBase == "" {
		opts.APIBase = defaultAPIBase
	}
	if opts.ReleaseBaseURL == "" {
		opts.ReleaseBaseURL = "https://github.com/" + opts.ReleaseRepo + "/releases/download"
	}
	return &Manager{opts: opts}, nil
}

// BaseDir returns the root of the local base-binary cache.
func (m *Manager) BaseDir() string {
	return filepath.Join(m.opts.DataDir, "clientbuild", "base")
}

// PackagesDir returns the root of the assembled package cache.
func (m *Manager) PackagesDir() string {
	return filepath.Join(m.opts.DataDir, "clientbuild", "packages")
}

// Status reports progress for the panel UI.
func (m *Manager) Status() map[string]any {
	m.stateMu.Lock()
	defer m.stateMu.Unlock()
	return map[string]any{
		"syncing":     m.syncing,
		"current_tag": m.currentTag,
	}
}

func (m *Manager) setSyncing(syncing bool, tag string) {
	m.stateMu.Lock()
	defer m.stateMu.Unlock()
	m.syncing = syncing
	m.currentTag = tag
}

// BaseReleaseInfo groups the cached base binaries of one upstream release.
type BaseReleaseInfo struct {
	Tag      string            `json:"tag"`
	Version  string            `json:"version"`
	CacheDir string            `json:"cache_dir"`
	Cached   bool              `json:"cached"`
	Builds   []*db.ClientBuild `json:"builds"`
}

// ListBaseReleases groups stored base builds by release tag.
func (m *Manager) ListBaseReleases() ([]BaseReleaseInfo, error) {
	builds, err := m.opts.Store.ListClientBuilds(db.ClientBuildFilter{Kind: db.ClientBuildKindBase})
	if err != nil {
		return nil, err
	}
	byTag := map[string]*BaseReleaseInfo{}
	var order []string
	for _, b := range builds {
		info, ok := byTag[b.Tag]
		if !ok {
			info = &BaseReleaseInfo{
				Tag:      b.Tag,
				Version:  b.Version,
				CacheDir: filepath.Join(m.BaseDir(), b.Tag),
			}
			byTag[b.Tag] = info
			order = append(order, b.Tag)
		}
		info.Builds = append(info.Builds, b)
	}
	var out []BaseReleaseInfo
	for _, tag := range order {
		info := byTag[tag]
		if _, err := os.Stat(info.CacheDir); err == nil {
			info.Cached = true
		}
		out = append(out, *info)
	}
	return out, nil
}

func utcNow() string {
	return time.Now().UTC().Format(time.RFC3339)
}
