package api

// P11 — Go handlers for the cross-platform screen and the public downloads
// portal. The cross-platform aggregates mirror the Node console's derivation
// from GET /api/peers (platform normalization, online counts). The portal
// handler reads the shared Support Agent release cache and configured Windows
// QuickSupport directory without importing releases.

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/unitronix/betterdesk-server/auth"
	"github.com/unitronix/betterdesk-server/config"
	"github.com/unitronix/betterdesk-server/db"
	"github.com/unitronix/betterdesk-server/peer"
)

func p11Request(method, target, username, role, orgID string) *http.Request {
	req := httptest.NewRequest(method, target, nil)
	ctx := context.WithValue(req.Context(), ctxKeyUsername, username)
	ctx = context.WithValue(ctx, ctxKeyRole, role)
	if orgID != "" {
		ctx = context.WithValue(ctx, ctxKeyOrgID, orgID)
	}
	return req.WithContext(ctx)
}

func TestP11CrossPlatformAggregatesAndScope(t *testing.T) {
	database := testSetupDB(t)
	defer database.Close()
	srv := New(config.DefaultConfig(), database, peer.NewMap(), nil, "test")

	now := time.Now().UTC()
	peers := []*db.Peer{
		{ID: "P11-WIN", OS: "Windows", Version: "1.2.0", DeviceType: "desktop", LastOnline: now},
		{ID: "P11-LIN", OS: "Linux", Version: "1.2.0", DeviceType: "desktop", LastOnline: now},
		{ID: "P11-MAC", OS: "Darwin", Version: "", DeviceType: "desktop", LastOnline: now},
		{ID: "P11-OTH", OS: "FreeBSD", Version: "2.0.0", DeviceType: "desktop", LastOnline: time.Time{}},
	}
	for _, p := range peers {
		if err := database.UpsertPeer(p); err != nil {
			t.Fatalf("UpsertPeer(%s): %v", p.ID, err)
		}
	}

	gate := func(handler http.HandlerFunc) http.HandlerFunc {
		return srv.requirePermission(auth.PermDeviceView, handler)
	}

	distRec := httptest.NewRecorder()
	gate(srv.handleCrossPlatformDistribution)(distRec, p11Request(http.MethodGet, "/api/panel/cross-platform/distribution", "root", auth.RoleSuperAdmin, ""))
	if distRec.Code != http.StatusOK {
		t.Fatalf("distribution status = %d body=%s", distRec.Code, distRec.Body.String())
	}
	var dist struct {
		Total     int            `json:"total"`
		Platforms map[string]int `json:"platforms"`
		Archs     map[string]int `json:"archs"`
		Versions  map[string]int `json:"versions"`
	}
	if err := json.Unmarshal(distRec.Body.Bytes(), &dist); err != nil {
		t.Fatal(err)
	}
	if dist.Total != 4 {
		t.Errorf("distribution total = %d, want 4", dist.Total)
	}
	if dist.Platforms["windows"] != 1 || dist.Platforms["linux"] != 1 || dist.Platforms["macos"] != 1 || dist.Platforms["freebsd"] != 1 {
		t.Errorf("normalized platforms = %v", dist.Platforms)
	}
	if dist.Archs["unknown"] != 4 {
		t.Errorf("archs = %v, want unknown:4", dist.Archs)
	}
	if dist.Versions["1.2.0"] != 2 || dist.Versions["unknown"] != 1 || dist.Versions["2.0.0"] != 1 {
		t.Errorf("versions = %v", dist.Versions)
	}

	protoRec := httptest.NewRecorder()
	gate(srv.handleCrossPlatformProtocols)(protoRec, p11Request(http.MethodGet, "/api/panel/cross-platform/protocols", "root", auth.RoleSuperAdmin, ""))
	if protoRec.Code != http.StatusOK {
		t.Fatalf("protocols status = %d body=%s", protoRec.Code, protoRec.Body.String())
	}
	var protocols struct {
		TotalOnline int            `json:"totalOnline"`
		Codecs      map[string]int `json:"codecs"`
		Features    map[string]int `json:"features"`
	}
	if err := json.Unmarshal(protoRec.Body.Bytes(), &protocols); err != nil {
		t.Fatal(err)
	}
	if protocols.TotalOnline != 3 {
		t.Errorf("totalOnline = %d, want 3", protocols.TotalOnline)
	}
	if protocols.Codecs == nil || len(protocols.Codecs) != 0 || protocols.Features == nil || len(protocols.Features) != 0 {
		t.Errorf("codec/feature maps = %v / %v, want empty maps", protocols.Codecs, protocols.Features)
	}

	// /capabilities/{deviceId} delegates to GET /api/peers/{id}.
	capReq := p11Request(http.MethodGet, "/api/panel/cross-platform/capabilities/P11-WIN", "root", auth.RoleSuperAdmin, "")
	capReq.SetPathValue("deviceId", "P11-WIN")
	capRec := httptest.NewRecorder()
	gate(srv.handleCrossPlatformCapabilities)(capRec, capReq)
	if capRec.Code != http.StatusOK || !strings.Contains(capRec.Body.String(), `"id":"P11-WIN"`) {
		t.Fatalf("capabilities status=%d body=%s", capRec.Code, capRec.Body.String())
	}

	missingReq := p11Request(http.MethodGet, "/api/panel/cross-platform/capabilities/P11-NONE", "root", auth.RoleSuperAdmin, "")
	missingReq.SetPathValue("deviceId", "P11-NONE")
	missingRec := httptest.NewRecorder()
	gate(srv.handleCrossPlatformCapabilities)(missingRec, missingReq)
	if missingRec.Code != http.StatusNotFound {
		t.Fatalf("missing peer capabilities status = %d, want 404", missingRec.Code)
	}

	// Permission gate: role without device.view gets 403.
	denyRec := httptest.NewRecorder()
	gate(srv.handleCrossPlatformDistribution)(denyRec, p11Request(http.MethodGet, "/api/panel/cross-platform/distribution", "pro", auth.RolePro, ""))
	if denyRec.Code != http.StatusForbidden {
		t.Fatalf("pro role distribution status = %d, want 403", denyRec.Code)
	}

	// Non-global role with no organization scope fails closed.
	scopeRec := httptest.NewRecorder()
	srv.handleCrossPlatformDistribution(scopeRec, p11Request(http.MethodGet, "/api/panel/cross-platform/distribution", "ghost", auth.RoleOperator, ""))
	if scopeRec.Code != http.StatusForbidden {
		t.Fatalf("operator without org scope status = %d, want 403: %s", scopeRec.Code, scopeRec.Body.String())
	}
}

func writePortalRelease(t *testing.T, root, tag string, manifest map[string]any) {
	t.Helper()
	dir := filepath.Join(root, tag)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "manifest.json"), raw, 0o644); err != nil {
		t.Fatal(err)
	}
}

func portalInstallersRequest(host string) *http.Request {
	req := httptest.NewRequest(http.MethodGet, "/api/portal/installers", nil)
	req.Host = host
	req.Header.Set("X-Forwarded-Proto", "https")
	return req
}

func decodePortalResponse(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode portal response %q: %v", rec.Body.String(), err)
	}
	return out
}

func TestP11PortalInstallersEmptyStates(t *testing.T) {
	database := testSetupDB(t)
	defer database.Close()
	srv := New(config.DefaultConfig(), database, peer.NewMap(), nil, "test")

	t.Setenv("BETTERDESK_SUPPORT_RELEASE_KIND", "")
	t.Setenv("BETTERDESK_PORTAL_WINDOWS_QS_DIR", "")

	missing := filepath.Join(t.TempDir(), "absent")
	t.Setenv("BETTERDESK_SUPPORT_RELEASES_DIR", missing)
	rec := httptest.NewRecorder()
	srv.handlePortalInstallers(rec, portalInstallersRequest("console.example.test"))
	if rec.Code != http.StatusOK {
		t.Fatalf("missing cache status = %d", rec.Code)
	}
	out := decodePortalResponse(t, rec)
	if out["success"] != true || out["reason"] != "no_release_imported" || out["release"] != nil {
		t.Fatalf("missing cache payload = %v", out)
	}
	if installers, _ := out["installers"].([]any); len(installers) != 0 {
		t.Fatalf("missing cache installers = %v, want empty list", out["installers"])
	}

	emptyRoot := t.TempDir()
	t.Setenv("BETTERDESK_SUPPORT_RELEASES_DIR", emptyRoot)
	rec = httptest.NewRecorder()
	srv.handlePortalInstallers(rec, portalInstallersRequest("console.example.test"))
	out = decodePortalResponse(t, rec)
	if out["reason"] != "release_cache_incomplete" {
		t.Fatalf("empty cache reason = %v, want release_cache_incomplete", out["reason"])
	}
	// An all-invalid cache directory behaves like an incomplete cache.
	stale := filepath.Join(emptyRoot, "support-v0.0.1")
	if err := os.MkdirAll(stale, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stale, "manifest.json"), []byte("not-json"), 0o644); err != nil {
		t.Fatal(err)
	}
	rec = httptest.NewRecorder()
	srv.handlePortalInstallers(rec, portalInstallersRequest("console.example.test"))
	out = decodePortalResponse(t, rec)
	if out["reason"] != "release_cache_incomplete" {
		t.Fatalf("invalid cache reason = %v, want release_cache_incomplete", out["reason"])
	}
}

func TestP11PortalInstallersCachedReleaseAndConfiguredWindows(t *testing.T) {
	database := testSetupDB(t)
	defer database.Close()
	srv := New(config.DefaultConfig(), database, peer.NewMap(), nil, "test")

	root := t.TempDir()
	writePortalRelease(t, root, "support-v0.0.9", map[string]any{
		"schema_version": 1, "release_tag": "support-v0.0.9", "generic": true,
		"assets": []map[string]any{
			{"name": "old.exe", "platform": "windows", "arch": "x86_64", "format": "portable"},
		},
	})
	writePortalRelease(t, root, "support-v0.0.10", map[string]any{
		"schema_version": 1, "release_tag": "support-v0.0.10", "generic": false,
		"assets": []map[string]any{
			{"name": "betterdesk-agent-windows-x86_64.exe", "platform": "windows", "arch": "x86_64", "format": "portable"},
			{"name": "betterdesk-agent-linux-x86_64.AppImage", "platform": "linux", "arch": "x86_64", "format": ""},
		},
	})
	t.Setenv("BETTERDESK_SUPPORT_RELEASES_DIR", root)
	t.Setenv("BETTERDESK_SUPPORT_RELEASE_KIND", "")
	t.Setenv("BETTERDESK_PORTAL_WINDOWS_QS_DIR", "")

	rec := httptest.NewRecorder()
	srv.handlePortalInstallers(rec, portalInstallersRequest("console.example.test"))
	if rec.Code != http.StatusOK {
		t.Fatalf("cached release status = %d", rec.Code)
	}
	out := decodePortalResponse(t, rec)
	if out["success"] != true || out["release"] != "support-v0.0.10" || out["reason"] != nil {
		t.Fatalf("cached release payload = %v", out)
	}
	installers, _ := out["installers"].([]any)
	if len(installers) != 2 {
		t.Fatalf("cached installers = %v, want 2", installers)
	}
	first, _ := installers[0].(map[string]any)
	wantURL := "https://console.example.test/downloads/generic-agent/support-v0.0.10/betterdesk-agent-windows-x86_64.exe"
	if first["platform"] != "windows" || first["arch"] != "x86_64" || first["url"] != wantURL ||
		first["format"] != "portable" || first["release"] != "support-v0.0.10" || first["configured"] != true {
		t.Errorf("first installer = %v", first)
	}
	second, _ := installers[1].(map[string]any)
	if second["platform"] != "linux" || second["format"] != "portable" || second["configured"] != true {
		t.Errorf("second installer = %v", second)
	}

	// Configured Windows QuickSupport directory takes priorities over generic Windows assets.
	configuredDir := t.TempDir()
	for _, name := range []string{
		"betterdesk-support-configured-windows-x86_64.exe",
		"betterdesk-support-configured-windows-aarch64-install.exe",
		"ignore-me.txt",
	} {
		if err := os.WriteFile(filepath.Join(configuredDir, name), []byte("exe"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("BETTERDESK_PORTAL_WINDOWS_QS_DIR", configuredDir)
	rec = httptest.NewRecorder()
	srv.handlePortalInstallers(rec, portalInstallersRequest("console.example.test"))
	out = decodePortalResponse(t, rec)
	if out["reason"] != nil {
		t.Fatalf("configured window installers still report reason %v", out["reason"])
	}
	installers, _ = out["installers"].([]any)
	if len(installers) != 3 {
		t.Fatalf("configured installers = %v, want 2 configured + 1 linux", installers)
	}
	byArch := map[string]map[string]any{}
	for _, item := range installers[:2] {
		entry, _ := item.(map[string]any)
		arch := StringValue(entry["arch"])
		platform := StringValue(entry["platform"])
		if platform != "windows" {
			t.Errorf("configured item platform = %q, want windows", platform)
		}
		byArch[arch] = entry
	}
	if entry := byArch["x86_64"]; entry == nil || entry["format"] != "exe" ||
		entry["url"] != "/downloads/configured-agent/betterdesk-support-configured-windows-x86_64.exe" {
		t.Errorf("configured x86_64 item = %v", byArch["x86_64"])
	}
	if entry := byArch["aarch64"]; entry == nil || entry["format"] != "setup-exe" ||
		entry["url"] != "/downloads/configured-agent/betterdesk-support-configured-windows-aarch64-install.exe" {
		t.Errorf("configured aarch64 item = %v", byArch["aarch64"])
	}
	for _, item := range installers {
		entry, _ := item.(map[string]any)
		if entry["platform"] == "windows" && strings.Contains(StringValue(entry["url"]), "/generic-agent/") {
			t.Errorf("generic Windows asset should be filtered when configured Windows dir is set: %v", entry)
		}
	}

	// When the configured directory has no matching files and the cache is empty,
	// the page is told configured_windows_qs_missing rather than no_release_imported.
	t.Setenv("BETTERDESK_SUPPORT_RELEASES_DIR", filepath.Join(t.TempDir(), "absent"))
	t.Setenv("BETTERDESK_PORTAL_WINDOWS_QS_DIR", t.TempDir())
	rec = httptest.NewRecorder()
	srv.handlePortalInstallers(rec, portalInstallersRequest("console.example.test"))
	out = decodePortalResponse(t, rec)
	if out["reason"] != "configured_windows_qs_missing" {
		t.Fatalf("empty configured dir reason = %v, want configured_windows_qs_missing", out["reason"])
	}
	if installers, _ := out["installers"].([]any); len(installers) != 0 {
		t.Fatalf("empty configured dir installers = %v", out["installers"])
	}
}

func StringValue(value any) string {
	text, _ := value.(string)
	return text
}

func TestP11PortalInstallersIsPublicGetOnly(t *testing.T) {
	if !isPublicPath("/api/portal/installers", http.MethodGet) {
		t.Error("/api/portal/installers GET must be public")
	}
	for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodDelete, http.MethodPatch} {
		if isPublicPath("/api/portal/installers", method) {
			t.Errorf("/api/portal/installers %s must not be public", method)
		}
	}
}
