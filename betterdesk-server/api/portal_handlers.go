package api

import (
	"net/http"
	"net/url"
	"os"
	"strings"

	"github.com/unitronix/betterdesk-server/internal/portalreleases"
)

// Public downloads portal API (P11). The /portal page lists installers from
// the signed Support Agent release cache; importing releases stays on the Node
// release service until the client-build phases, so this handler reads the
// same cache directory read-only.

type portalInstaller struct {
	Platform   string `json:"platform"`
	Arch       string `json:"arch"`
	URL        string `json:"url"`
	Format     string `json:"format,omitempty"`
	Release    string `json:"release,omitempty"`
	Configured bool   `json:"configured,omitempty"`
}

func requestBaseURL(r *http.Request) string {
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	if forwarded := strings.TrimSpace(strings.Split(r.Header.Get("X-Forwarded-Proto"), ",")[0]); forwarded != "" {
		scheme = strings.ToLower(forwarded)
	}
	return scheme + "://" + r.Host
}

// GET /api/portal/installers (public)
func (s *Server) handlePortalInstallers(w http.ResponseWriter, r *http.Request) {
	cached, err := portalreleases.ListCached()
	reason := ""
	if err != nil {
		reason = "cache_unreadable"
		cached = nil
	}
	latestTag := ""
	var latest *portalreleases.Release
	if len(cached) > 0 {
		latest = &cached[0]
		latestTag = latest.Tag
	}
	if latest == nil && reason == "" {
		if portalreleases.CacheDirExists() {
			reason = "release_cache_incomplete"
		} else {
			reason = "no_release_imported"
		}
	}

	base := requestBaseURL(r)
	installers := make([]portalInstaller, 0)
	configuredRoot := strings.TrimSpace(os.Getenv("BETTERDESK_PORTAL_WINDOWS_QS_DIR"))
	if latest != nil {
		for _, asset := range latest.Manifest.Assets {
			if configuredRoot != "" && asset.Platform == "windows" {
				continue
			}
			format := asset.Format
			if format == "" {
				format = "portable"
			}
			item := portalInstaller{
				Platform: asset.Platform,
				Arch:     asset.Arch,
				URL: base + "/downloads/generic-agent/" +
					url.PathEscape(latest.Tag) + "/" + url.PathEscape(asset.Name),
				Format:  format,
				Release: latest.Tag,
			}
			if latest.Manifest.Generic != nil && !*latest.Manifest.Generic {
				item.Configured = true
			}
			installers = append(installers, item)
		}
	}

	if configuredRoot != "" {
		if dir, ok := portalreleases.ConfiguredWindowsDir(); ok {
			entries, readErr := os.ReadDir(dir)
			if readErr != nil && !os.IsNotExist(readErr) {
				// Unreadable configured directory behaves like an empty one; the
				// page explains the configured_windows_qs_missing state.
				entries = nil
			}
			configuredItems := make([]portalInstaller, 0, len(entries))
			for _, entry := range entries {
				if entry.IsDir() {
					continue
				}
				arch, format, ok := portalreleases.ParseConfiguredWindowsName(entry.Name())
				if !ok {
					continue
				}
				configuredItems = append(configuredItems, portalInstaller{
					Platform: "windows",
					Arch:     arch,
					Format:   format,
					URL:      "/downloads/configured-agent/" + url.PathEscape(entry.Name()),
				})
			}
			installers = append(configuredItems, installers...)
		}
		if len(installers) > 0 {
			reason = ""
		} else {
			reason = "configured_windows_qs_missing"
		}
	}

	var releaseValue any
	if latestTag != "" {
		releaseValue = latestTag
	}
	var reasonValue any
	if reason != "" {
		reasonValue = reason
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"success":    true,
		"release":    releaseValue,
		"reason":     reasonValue,
		"installers": installers,
	})
}
