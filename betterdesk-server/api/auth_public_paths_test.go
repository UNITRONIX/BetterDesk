package api

// E0 route manifest, part 3: the public allowlist became a table. That is the one change
// in E0 that could alter an authentication decision, so it is pinned twice: against the
// expression it replaced, copied verbatim below, and against the route manifest, in both
// directions.
//
// The legacy copy stays in this file after the table becomes the only implementation.
// It is the contract, not a migration helper — an edit that widens the public surface
// fails here before it ships.

import (
	"net/http"
	"sort"
	"strings"
	"testing"
)

// legacyIsPublicPath is authMiddleware's condition as of the commit before the table
// (order and operator precedence preserved, r.Method replaced by the method argument).
func legacyIsPublicPath(path, method string) bool {
	if path == "/api/health" ||
		path == "/api/auth/login" || path == "/api/auth/login/2fa" ||
		(path == "/api/panel/session" && method == http.MethodPost) ||
		(path == "/api/panel/session/totp" && method == http.MethodPost) ||
		strings.HasPrefix(path, "/api/panel/auth/") ||
		path == "/api/server/pubkey" ||
		path == "/api/quick-support/instance-keys" ||
		path == "/api/login" || path == "/api/login-options" || path == "/api/logout" ||
		path == "/api/oidc/auth" || path == "/api/oidc/auth-query" || path == "/api/oidc/callback" ||
		path == "/api/heartbeat" || path == "/api/sysinfo" || path == "/api/sysinfo_ver" ||
		path == "/api/telemetry/key" ||
		(path == "/api/branding" && method == http.MethodGet) ||
		path == "/api/server-key" || path == "/api/server-key/fingerprint" ||
		path == "/api/software" || path == "/api/software/client-download-link" ||
		path == "/api/audit/conn" && method == http.MethodPost ||
		path == "/api/audit/file" && method == http.MethodPost ||
		path == "/api/audit/alarm" && method == http.MethodPost ||
		path == "/api/org/login" ||
		path == "/api/auth/oidc/status" || path == "/api/auth/oidc/authorize" || path == "/api/auth/oidc/callback" ||
		path == "/api/auth/oidc/session" || path == "/api/auth/oidc/exchange" || path == "/api/auth/sso/status" ||
		strings.HasPrefix(path, "/ws/bd-mgmt/") ||
		path == "/ws/device-status" || path == "/ws/panel-events" ||
		path == "/api/devices/register" || path == "/api/devices/register/status" ||
		path == "/api/devices/self/access-policy" || path == "/api/devices/self/help-request" ||
		path == "/api/devices/self/totp" ||
		(path == "/api/pairing/redeem" && method == http.MethodPost) ||
		(path == "/api/pairing/config" && method == http.MethodPost) ||
		(path == "/api/betterrdp/pair" && method == http.MethodPost) ||
		(path == "/ws/betterrdp/agent" && method == http.MethodGet) ||
		(path == "/api/browser-agents/enroll" && method == http.MethodPost) ||
		(path == "/api/browser-agents/push/key" && method == http.MethodGet) ||
		(path == "/api/browser-agents/push/subscribe" && method == http.MethodPost) ||
		(path == "/api/browser-agents/push/unsubscribe" && method == http.MethodPost) ||
		(path == "/api/browser-agents/pending" && method == http.MethodPost) ||
		(path == "/api/browser-agents/pending/ack" && method == http.MethodPost) ||
		(path == "/api/portal/installers" && method == http.MethodGet) ||
		path == "/api/guest/access-links/validate" ||
		path == "/api/guest/access-links/peers" {
		return true
	}
	return false
}

var probeMethods = []string{
	http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut, http.MethodPatch,
	http.MethodDelete, http.MethodConnect, http.MethodOptions, http.MethodTrace, "FETCH", "",
}

// TestPublicPathTableMatchesLegacy is the differential test: over every mounted path and
// every near-miss shape, the table must decide exactly what the old expression decided.
func TestPublicPathTableMatchesLegacy(t *testing.T) {
	paths := publicPathCorpus(t)
	checked := 0
	for _, path := range paths {
		for _, method := range probeMethods {
			want, got := legacyIsPublicPath(path, method), isPublicPath(path, method)
			checked++
			if want != got {
				t.Errorf("isPublicPath(%q, %q) = %v, the allowlist this replaced said %v",
					path, method, got, want)
			}
		}
	}
	if len(paths) < 300 || checked < 3000 {
		t.Fatalf("corpus too small to prove anything: %d paths, %d comparisons", len(paths), checked)
	}
	t.Logf("compared %d paths x %d methods against the legacy expression", len(paths), len(probeMethods))
}

// publicPathCorpus covers every path the API listener serves, plus the shapes a prefix
// rule can get wrong: the boundary itself, one character more, a child segment, a trailing
// slash, and a truncated parent.
func publicPathCorpus(t *testing.T) []string {
	t.Helper()
	seen := map[string]bool{}
	var out []string
	add := func(p string) {
		if p == "" || seen[p] {
			return
		}
		seen[p] = true
		out = append(out, p)
	}
	for _, r := range collectRoutes(t) {
		_, path := splitRoutePattern(r.Pattern)
		add(path)
		add(path + "/")
		add(path + "/sub")
		if i := strings.LastIndexByte(path, '/'); i > 0 {
			add(path[:i])
		}
	}
	for _, rule := range publicRoutes {
		add(rule.path)
		add(rule.path + "/")
		add(rule.path + "x")
		add(rule.path + "/child")
		if trimmed := strings.TrimSuffix(rule.path, "/"); trimmed != rule.path {
			add(trimmed)
			add(trimmed + "s")
		}
		if i := strings.LastIndexByte(rule.path, '/'); i > 0 {
			add(rule.path[:i])
		}
	}
	// Hand-written near-misses, including the two paths the audit notes forbid.
	for _, p := range []string{
		"/", "/metrics", "/api/auth/ldap/verify", "/api/panel/auth", "/api/panel/authorize/",
		"/api/panel/session", "/api/panel/session/logout", "/api/branding", "/api/branding/profile",
		"/api/audit/conn/extra", "/api/software-mirror", "/ws/bd-mgmt", "/ws/bd-mgmt-x/dev1",
		"/ws/bd-mgmt/dev1", "/api/login-legacy", "/api/currentUser", "/api/health/detail",
		"/API/health", "/api//health", "/api/peers", "/api/strategies",
	} {
		add(p)
	}
	sort.Strings(out)
	return out
}

// TestPublicRulesCoverMountedRoutes is the other direction: a rule that matches nothing
// mounted is a hole left behind by a removed endpoint, and it will outlive the handler
// because nothing else references it.
func TestPublicRulesCoverMountedRoutes(t *testing.T) {
	mounted := map[string]bool{}
	for _, r := range collectRoutes(t) {
		_, path := splitRoutePattern(r.Pattern)
		mounted[path] = true
	}
	for _, rule := range publicRoutes {
		if mounted[rule.path] {
			continue
		}
		found := false
		if rule.prefix {
			for path := range mounted {
				if strings.HasPrefix(path, rule.path) {
					found = true
					break
				}
			}
		}
		if !found {
			t.Errorf("public rule %q (prefix=%v) matches no mounted route: %q — drop it, "+
				"it admits anonymous traffic that can only reach the 404 catch-all",
				rule.path, rule.prefix, rule.why)
		}
	}
}

// TestForbiddenPathsStayGated records the two audit findings as assertions rather than as
// a comment that a later edit can paste over.
func TestForbiddenPathsStayGated(t *testing.T) {
	for _, tc := range []struct{ path, method string }{
		{"/metrics", http.MethodGet},
		{"/api/auth/ldap/verify", http.MethodPost},
		{"/api/health/detail", http.MethodGet},
		{"/api/currentUser", http.MethodGet},
		{"/api/panel/session", http.MethodGet},
		{"/api/branding", http.MethodPut},
		{"/api/audit/conn", http.MethodGet},
	} {
		if isPublicPath(tc.path, tc.method) {
			t.Errorf("%s %s is public: it is gated by its own guard, and listing it in the "+
				"allowlist bypasses that guard (audit H1/H5)", tc.method, tc.path)
		}
		if legacyIsPublicPath(tc.path, tc.method) {
			t.Errorf("the legacy expression considers %s %s public; the corpus above assumes "+
				"it is gated, so one of the two is out of date", tc.method, tc.path)
		}
	}
}
