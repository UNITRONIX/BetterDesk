package api

import (
	"slices"
	"strings"
)

// The public surface of the API listener, as data instead of as one expression inside
// the middleware. authMiddleware is default-deny, so this table is the only thing that
// decides whether a request reaches a handler without a credential: a stale row keeps a
// removed endpoint reachable and a missing row breaks a client that has no credentials
// to send yet. Both directions are checked by auth_public_paths_test.go.
//
// SECURITY (audit H1/H5, 2026-11-13):
//   - `/metrics` is NOT here. It is served by metricsGuard, which enforces
//     METRICS_IP_ALLOWLIST or a valid API key. Listing it here bypassed that guard
//     entirely, so anyone on the Internet could read fleet size, relay sessions,
//     goroutines and memory.
//   - `/api/auth/ldap/verify` is NOT here either: it is a credential oracle for the
//     customer's directory. Panel-trust/loopback only.
type publicRule struct {
	// path is the request path, compared before any routing or wildcard expansion.
	path string
	// prefix matches every path under path instead of path alone. Used for surfaces
	// that are families of routes (identity pages, the agent management socket).
	prefix bool
	// methods restricts the rule; empty means any method, which is what a
	// method-agnostic bootstrap endpoint needs.
	methods []string
	// why records who would break if the row were removed, because these callers
	// have no credential and no way to report a 401 usefully.
	why string
}

var publicRoutes = []publicRule{
	// Health and public key are needed for client bootstrap. The health response is
	// deliberately minimal (status + version); the full operational payload lives on
	// /api/health/detail behind the same policy as Prometheus metrics.
	{path: "/api/health", why: "load balancers and the panel's own health probe"},
	{path: "/api/server/pubkey", why: "clients encrypt their first request before they have any identity"},

	// RustDesk client login and the session-less calls around it.
	{path: "/api/auth/login", why: "RustDesk login"},
	{path: "/api/auth/login/2fa", why: "RustDesk login second factor"},
	{path: "/api/login", why: "upstream RustDesk login alias"},
	{path: "/api/login-options", why: "client asks which login methods exist, before it has a token"},
	{path: "/api/logout", why: "ends the session the token in the body already identifies"},

	// BetterRDP connector: pairing carries an operator pairing code, and the
	// agent socket authenticates every upgrade with its pinned device signature.
	{path: "/api/betterrdp/pair", methods: []string{"POST"}, why: "BetterRDP host pairing with an operator code"},
	{path: "/ws/betterrdp/agent", methods: []string{"GET"}, why: "BetterRDP connector outbound channel; authenticates with device signature headers"},

	// Quick Support: an agent pins its instance signing key before it is configured.
	// The statement carries its own signature, attested by the rendezvous key the
	// client already trusts.
	{path: "/api/quick-support/instance-keys", why: "agent attestation before configuration"},

	// Console identity: the visitor has no session yet (forgot password, reset link,
	// invitation acceptance). Handlers rate-limit themselves.
	{path: "/api/panel/auth/", prefix: true, why: "password reset and invitations, by family"},
	{path: "/api/panel/session", methods: []string{"POST"}, why: "console sign-in mints the session"},
	{path: "/api/panel/session/totp", methods: []string{"POST"}, why: "console sign-in second factor"},

	// OIDC, in both generations: /api/oidc/* is the RustDesk client flow,
	// /api/auth/oidc/* is the console flow. Compressing them is E1 work, not E0.
	{path: "/api/oidc/auth", why: "client redirect to the identity provider"},
	{path: "/api/oidc/auth-query", why: "client polls the provider result"},
	{path: "/api/oidc/callback", why: "the provider posts back before any session exists"},
	{path: "/api/auth/oidc/status", why: "the login form renders only the OIDC button when it exists"},
	{path: "/api/auth/oidc/authorize", why: "console redirect to the identity provider"},
	{path: "/api/auth/oidc/callback", why: "console provider callback"},
	{path: "/api/auth/oidc/session", why: "console exchanges the callback for a session"},
	{path: "/api/auth/oidc/exchange", why: "console token exchange"},
	{path: "/api/auth/sso/status", why: "login form SSO discovery"},
	{path: "/api/org/login", why: "organization-scoped sign-in"},

	// Noisy client probes. Unauthenticated because the polling starts before login and
	// continues while a session is being renewed; they are also the only paths excluded
	// from the request log.
	{path: "/api/heartbeat", why: "client keep-alive"},
	{path: "/api/sysinfo", why: "client version handshake"},
	{path: "/api/sysinfo_ver", why: "client version handshake"},
	{path: "/api/telemetry/key", why: "telemetry key fetch before login"},

	// Public downloads portal: the installer metadata has no panel session.
	{path: "/api/portal/installers", methods: []string{"GET"}, why: "public /portal page lists available agent installers"},

	// Branding and downloads are read by unconfigured clients and by the login page.
	{path: "/api/branding", methods: []string{"GET"}, why: "the login page paints before it has a session"},
	{path: "/api/server-key", why: "relay traffic is encrypted with this key"},
	{path: "/api/server-key/fingerprint", why: "clients show the fingerprint to be confirmed"},
	{path: "/api/software", why: "RustDesk fetches the software list on startup"},
	{path: "/api/software/client-download-link", why: "the download page links the installer"},

	// Client audit ingest: a device posts its own events with a device token that the
	// handler validates, so the middleware gate would reject the very devices that are
	// reporting.
	{path: "/api/audit/conn", methods: []string{"POST"}, why: "device-side connection audit ingest"},
	{path: "/api/audit/file", methods: []string{"POST"}, why: "device-side file audit ingest"},
	{path: "/api/audit/alarm", methods: []string{"POST"}, why: "device-side alarm audit ingest"},

	// Device registration and enrollment: the device has no identity until it has one.
	{path: "/api/devices/register", why: "enrollment starts without credentials"},
	{path: "/api/devices/register/status", why: "the installer polls the pending request"},
	{path: "/api/devices/self/access-policy", why: "agent reads the policy applied to itself"},
	{path: "/api/devices/self/help-request", why: "agent raises a help request from its own tray"},
	{path: "/api/devices/self/totp", why: "agent enrolls its second factor"},

	// Short-code pairing: codes are one-time and rate-limited in the handler.
	{path: "/api/pairing/redeem", methods: []string{"POST"}, why: "pairing with a short code"},
	{path: "/api/pairing/config", methods: []string{"POST"}, why: "pairing offers the client config"},

	// Browser support agent page: enrollment links and device credentials are
	// validated inside the handlers; the page has no panel session.
	{path: "/api/browser-agents/enroll", methods: []string{"POST"}, why: "public support page redeems a one-time enrollment link"},
	{path: "/api/browser-agents/push/key", methods: []string{"GET"}, why: "public support page subscribes to Web Push"},
	{path: "/api/browser-agents/push/subscribe", methods: []string{"POST"}, why: "public support page registers a push subscription"},
	{path: "/api/browser-agents/push/unsubscribe", methods: []string{"POST"}, why: "public support page removes a push subscription"},
	{path: "/api/browser-agents/pending", methods: []string{"POST"}, why: "public support page polls for operator requests"},
	{path: "/api/browser-agents/pending/ack", methods: []string{"POST"}, why: "public support page acknowledges an operator request"},

	// Guest access links are the credential: the token in the body is what is validated.
	{path: "/api/guest/access-links/validate", why: "guest accepts an access link"},
	{path: "/api/guest/access-links/peers", why: "guest lists what its link permits"},

	// Live channels authenticate with a single-use ticket in the query string, because a
	// browser cannot attach headers to a WebSocket handshake. The handler validates and
	// burns the ticket itself.
	{path: "/ws/device-status", why: "browser WebSocket cannot send headers"},
	{path: "/ws/panel-events", why: "browser WebSocket cannot send headers"},
	{path: "/ws/bd-mgmt/", prefix: true, why: "desktop client management socket, device-authenticated in-handler"},
}

// isPublicPath reports whether authMiddleware must let this request through without a
// credential. It is the whole of that decision: the MeshCentral bypass in authMiddleware
// sits above the table and is deliberately not represented here, because those paths are
// gated by a binary protocol rather than by HTTP at all.
func isPublicPath(path, method string) bool {
	for _, rule := range publicRoutes {
		matched := path == rule.path
		if !matched && rule.prefix {
			matched = strings.HasPrefix(path, rule.path)
		}
		if !matched {
			continue
		}
		if len(rule.methods) == 0 || slices.Contains(rule.methods, method) {
			return true
		}
	}
	return false
}
