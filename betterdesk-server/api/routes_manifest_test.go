package api

// E0 step 8: the manifest gates.
//
// Two independent derivations of the same fact have to agree. buildManifest asks the
// registry what it mounted while package api initialises the real listener; collectRoutes
// reads the source with go/ast and never runs it. A route that exists in one and not the
// other is either a mount nobody declared or a declaration nobody mounted, and both are
// invisible to every other test in this repository.
//
// The ceilings and the frozen lists are here because E1 rewrites handlers: without a
// number that refuses to grow, an anonymous entry point added in passing reads like
// progress.

import (
	"fmt"
	"net/http"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/unitronix/betterdesk-server/config"
	"github.com/unitronix/betterdesk-server/routereg"
)

// buildManifest mounts the API surface the way Start does, against a Server that is never
// started. Registration only wraps handlers, so no database, listener or gateway is
// touched; the MeshCentral gateway is the one conditional block and it owns five routes
// that TestMeshAgentSurfaceFrozen freezes on its own.
func buildManifest(t *testing.T) []routereg.Entry {
	t.Helper()
	rs := routereg.New(http.NewServeMux())
	(&Server{cfg: &config.Config{}}).registerAPIRoutes(rs)
	es := rs.Entries()
	if len(es) < 380 {
		t.Fatalf("the registry recorded %d entries, the API listener mounts 395: registration "+
			"failed quietly instead of panicking", len(es))
	}
	return es
}

var (
	knownClasses = map[string]bool{
		"public": true, "client": true, "panel": true, "admin": true, "internal": true,
	}
	knownAudiences = map[string]bool{
		"operator": true, "anonymous": true, "rustdesk-client": true,
		"betterdesk-client": true, "betterdesk-agent": true, "meshcentral-agent": true,
	}
)

// bareAuthRoutes are the routes that reach a handler with nothing but a valid session in
// front of them. That is a decision to review, not a state to reach by accident: the list
// is checked in both directions, so a new session-only route fails until somebody writes
// it here and a removed one fails until it is deleted.
var bareAuthRoutes = map[string]bool{
	"GET /api/auth/me":                       true,
	"POST /api/auth/ldap/verify":             true,
	"GET /api/org":                           true,
	"GET /api/panel/account":                 true,
	"POST /api/panel/account/password":       true,
	"POST /api/panel/account/totp/setup":     true,
	"POST /api/panel/account/totp/enable":    true,
	"POST /api/panel/account/totp/disable":   true,
	"POST /api/panel/account/recovery-codes": true,
	"POST /api/panel/session/logout":         true,
	"POST /api/panel/session/reauth":         true,
	"GET /api/panel/session":                 true,
	"PUT /api/panel/nav/prefs":               true,
	"POST /api/panel/notices/{key}/ack":      true,
	"GET /api/panel/catalog":                 true,
	"GET /api/panel/access/effective":        true,
	"POST /api/panel/ws-ticket":              true,
	"POST /api/panel/ws-publish":             true,
	"GET /api/cdap/status":                   true,
	"GET /api/cdap/devices":                  true,
	"GET /api/cdap/devices/{id}":             true,
	"GET /api/cdap/devices/{id}/manifest":    true,
	"GET /api/cdap/devices/{id}/state":       true,
	"GET /api/cdap/alerts":                   true,
	"GET /api/mesh/share/validate":           true,
	"GET /api/bd/mgmt/{device_id}/status":    true,
	"GET /api/bd/mgmt/connected":             true,
	"GET /api/plugins/{rest...}":             true,
	"POST /api/plugins/{rest...}":            true,
	"PUT /api/plugins/{rest...}":             true,
	"PATCH /api/plugins/{rest...}":           true,
	"DELETE /api/plugins/{rest...}":          true,
}

func TestRouteManifestIntegrity(t *testing.T) {
	entries := buildManifest(t)
	if len(entries) != 521 {
		// 425 registrations on the API listener minus the five the MeshCentral gateway
		// owns, which need a started gateway and are frozen in mesh_agent_surface_test.go.
		// 390 + 6 host-operations routes (strangler stage P1/H0, 2026-12-12)
		// + POST /api/panel/session/totp/skip (OIDC optional 2FA, 2026-12-13)
		// + POST /api/keys/{id}/bind (API key peer binding, GHSA-cqpx-jpq3-cg4w, 2026-12-13)
		// + GET/POST /api/panel/branding and GET/PUT /api/panel/settings/branding
		//   (console parity stage P6, 2026-12-13).
		// + GET /api/devices/{id}/connect-password and the three
		//   /api/panel/billing/* viewer aliases (browser client parity stage A4,
		//   2026-12-13).
		// + 3 settings registry routes (configuration centralization phase 1, 2026-12-13).
		// + POST /api/users/{id}/reset-password (panel users parity, 2026-12-14).
		// + 8 /api/panel/strategies* and /api/panel/user-groups routes
		//   (console migration phase C1, 2026-12-14).
		// + POST /api/cdap/toggle (console migration phase C1, 2026-12-14).
		// + 12 /api/browser-agents routes (browser support agent phase B1/B2/B3, 2026-12-15).
		// + 6 /api/panel/company-groups routes (company groups, Next 4.0 package 4, 2026-12-19).
		// + 5 /api/panel/client-builds routes (hybrid client builds, Next 4.0 package 5, 2026-12-19).
		// + 5 /api/panel/helpdesk-accounts routes (Next 4.0 package 6, 2026-12-19).
		// + 4 ticket workflow routes: operators list, start, helpers and the
		//   UUID attachment download (Next 4.0 package 7, 2026-12-19).
		// + GET /api/system/updater/status and POST /api/system/updater/{install,rollback}
		//   (hostd delivery stage H1, 2026-12-22).
		// + 7 /api/panel/webhooks* routes and GET /api/panel/tickets/activity
		//   (webhooks stage, 2026-12-23).
		// + GET /api/panel/plugins and the five /api/plugins/{rest...} service proxy
		//   routes (plugin system v1, 2026-12-24).
		// + 4 BetterRDP connector routes: POST /api/betterrdp/pair, GET /ws/betterrdp/agent,
		//   GET /api/betterrdp/devices/{id}/info and GET /api/betterrdp/devices/{id}/session
		//   (BetterRDP integration stage 1, 2026-12-24).
		// + GET/PUT/DELETE /api/account/betterrdp-credentials/{deviceId}
		//   (BetterRDP per-account vault credentials).
		// + 24 /api/panel/scaling/* routes (cluster scaling, instances and relay
		//   inventory, issue #597).
		// + POST /api/panel/access/migration/ack (one-time migration notice ack).
		// + 7 Deployment Center P1 routes: deployment state, draft PUT/DELETE,
		//   wizard complete, session reauth, nav prefs and notice ack.
		// + 3 managed-instance P9 routes: capabilities, dry-run plan and
		//   elevated/audited apply.
		// + 4 P11 routes: 3 cross-platform panel aggregates/capabilities and the
		//   public /api/portal/installers listing.
		// + 3 P12 inventory panel routes: list, detail and collect-now.
		t.Errorf("the registry recorded %d routes, package api mounts 521 of them", len(entries))
	}
	seen := map[string]routereg.Entry{}
	for _, e := range entries {
		if !knownClasses[string(e.Class)] {
			t.Errorf("%s: class %q is not one the registry defines", e.Pattern, e.Class)
		}
		if !knownAudiences[string(e.Audience)] {
			t.Errorf("%s: audience %q is not one the registry defines", e.Pattern, e.Audience)
		}
		if e.Guard == "" {
			t.Errorf("%s: an empty guard means Add was called without saying how the route is "+
				"gated; use \"none\" when only authMiddleware stands in front of it", e.Pattern)
		}
		// The pattern is what ServeMux was handed, and the split must be the one it made.
		method, path := splitRoutePattern(e.Pattern)
		if method != e.Method || path != e.Path {
			t.Errorf("%s: recorded method %q path %q, the pattern splits into %q %q",
				e.Pattern, e.Method, e.Path, method, path)
		}
		if !strings.HasPrefix(path, "/") {
			t.Errorf("%s: a route path must start with /", e.Pattern)
		}
		if prev, dup := seen[e.Pattern]; dup {
			t.Errorf("%s is mounted twice (%s and %s)", e.Pattern, prev.File, e.File)
		}
		seen[e.Pattern] = e

		if e.Class == routereg.ClassPublic &&
			(strings.HasPrefix(e.Guard, "perm:") || strings.HasPrefix(e.Guard, "role:") ||
				strings.Contains(e.Guard, "panel-admin")) {
			t.Errorf("%s is class public but gated by %q: an allowlist entry bypasses the "+
				"permission the handler expects (audit H1/H5)", e.Pattern, e.Guard)
		}
		if isClientAudience(e.Audience) && e.Class == routereg.ClassPanel {
			t.Errorf("%s is called by %s but classed panel: panel is the class a later stage "+
				"is allowed to rename, and a deployed client cannot follow it there",
				e.Pattern, e.Audience)
		}
	}

	var bare []string
	for _, e := range entries {
		if e.Guard == "none" && e.Class == routereg.ClassPanel {
			bare = append(bare, e.Pattern)
		}
	}
	sort.Strings(bare)
	var missing, extra []string
	for _, p := range bare {
		if !bareAuthRoutes[p] {
			missing = append(missing, p)
		}
	}
	for p := range bareAuthRoutes {
		if _, ok := seen[p]; !ok {
			extra = append(extra, p)
		}
	}
	if len(missing) > 0 {
		t.Errorf("%d session-only routes are not in bareAuthRoutes (first few: %s): a route with "+
			"no guard of its own is reachable by any signed-in role, so it needs a decision, "+
			"not a default", len(missing), strings.Join(missing[:min(6, len(missing))], ", "))
	}
	if len(extra) > 0 {
		sort.Strings(extra)
		t.Errorf("bareAuthRoutes lists %d routes that are no longer session-only (first few: %s): "+
			"they either gained a guard or left the surface", len(extra), strings.Join(extra[:min(6, len(extra))], ", "))
	}
	t.Logf("%d routes recorded, %d of them session-only", len(entries), len(bare))
}

// isClientAudience is the compatibility dimension: something shipped that calls these
// paths and cannot be upgraded by this repository.
func isClientAudience(a routereg.Audience) bool {
	switch a {
	case routereg.AudRustdeskClient, routereg.AudBetterdeskClient,
		routereg.AudBetterdeskAgent, routereg.AudMeshAgent:
		return true
	}
	return false
}

// TestManifestGuardsMatchAST makes the two derivations one fact: the runtime manifest is
// what the server serves, the AST walk is what a reviewer reads in a diff. The guard column
// is the part nobody can see at request time, so it is compared as text.
func TestManifestGuardsMatchAST(t *testing.T) {
	runtime := map[string]string{}
	for _, e := range buildManifest(t) {
		runtime[e.Pattern] = fmt.Sprintf("%s|%s|%s", e.Class, e.Audience, e.Guard)
	}

	ast := map[string]string{}
	for _, r := range collectRoutes(t) {
		if r.Mount != "registry" {
			t.Errorf("%s/%s:%d still mounts on the raw ServeMux", r.Pkg, r.File, r.Line)
			continue
		}
		// The gateway's five routes belong to a Server that has to be started with a
		// MeshCentral instance, so they are frozen against their own golden file instead.
		if r.Pkg != "api" {
			continue
		}
		class, ok := authClassIdent[r.Class]
		if !ok {
			t.Errorf("%s/%s:%d declares class %q, which the mapping does not know",
				r.Pkg, r.File, r.Line, r.Class)
			continue
		}
		aud, ok := audienceIdent[r.Audience]
		if !ok {
			t.Errorf("%s/%s:%d declares audience %q, which the mapping does not know",
				r.Pkg, r.File, r.Line, r.Audience)
			continue
		}
		ast[r.Pattern] = fmt.Sprintf("%s|%s|%s", class, aud, r.Guard)
	}

	if len(ast) != len(runtime) {
		t.Errorf("the source declares %d routes on the API listener, the registry recorded %d",
			len(ast), len(runtime))
	}
	for p, want := range ast {
		got, ok := runtime[p]
		if !ok {
			t.Errorf("%s is declared in source but absent from the manifest", p)
			continue
		}
		if got != want {
			t.Errorf("%s: source declares %s, the manifest records %s", p, want, got)
		}
	}
	for p := range runtime {
		if _, ok := ast[p]; !ok {
			t.Errorf("%s is served but no source registration declares it", p)
		}
	}
}

const clientCompatGolden = "testdata/client_compat_routes.golden.txt"

// TestClientCompatSurfaceFrozen pins the calls a deployed client makes, by audience
// rather than by class: an admin-grade route under /api/device-group is still RustDesk's
// own console and renaming it disconnects somebody's fleet.
func TestClientCompatSurfaceFrozen(t *testing.T) {
	var got []string
	for _, r := range collectRoutes(t) {
		aud, ok := audienceIdent[r.Audience]
		if !ok || r.Mount != "registry" {
			continue
		}
		if !knownAudiences[aud] || aud == "operator" || aud == "anonymous" {
			continue
		}
		class := authClassIdent[r.Class]
		got = append(got, fmt.Sprintf("%s\t%s\t%s\t%s", r.Pattern, class, aud, r.Guard))
	}
	sort.Strings(got)
	if len(got) < 60 {
		t.Fatalf("only %d client-surface routes found; the collector or the audience table is broken", len(got))
	}

	if *updateGolden {
		writeGolden(t, clientCompatGolden, got)
		t.Logf("rewrote %s: %d routes", clientCompatGolden, len(got))
		return
	}
	want := readGolden(t, clientCompatGolden)
	if !reflect.DeepEqual(want, got) {
		missing, added := diffPatterns(want, got)
		t.Errorf("the client compatibility surface drifted from %s (%d recorded, %d in source)\n"+
			"removed: %s\nadded:   %s\n"+
			"Old clients cannot be upgraded by this repository, so a "+
			"rename here needs a compatibility alias, not an update flag.",
			clientCompatGolden, len(want), len(got), joinOrNone(missing), joinOrNone(added))
	}
	t.Logf("frozen client surface: %d routes", len(got))
}

func TestPublicRouteCounts(t *testing.T) {
	entries := buildManifest(t)
	var anon, sessionOnly, adminGrade int
	byClass := map[routereg.AuthClass]int{}
	byAudience := map[routereg.Audience]int{}
	for _, e := range entries {
		byClass[e.Class]++
		byAudience[e.Audience]++
		switch {
		case e.Class == routereg.ClassPublic && e.Audience == routereg.AudAnonymous:
			anon++
		case e.Guard == "none" && e.Class == routereg.ClassPanel:
			sessionOnly++
		}
		if e.Class == routereg.ClassAdmin {
			adminGrade++
		}
	}
	// Ceilings, not counts: hitting one is allowed, passing it has to be argued about.
	if anon > 5 {
		t.Errorf("%d routes are reachable with no credential at all, the ceiling is 5. "+
			"auth_public_paths.go is the only place that decides this, and a new anonymous "+
			"entry point needs its why field filled in.", anon)
	}
	if sessionOnly > len(bareAuthRoutes) {
		t.Errorf("%d panel routes have no guard of their own, the ceiling is %d. Every one of "+
			"them is reachable by the lowest-privileged signed-in role.", sessionOnly, len(bareAuthRoutes))
	}
	if adminGrade > 29 {
		t.Errorf("%d routes are classed admin, the ceiling is 29: admin is the class that "+
			"multiplies blast radius when a token leaks, so it should shrink, not grow.", adminGrade)
	}
	t.Logf("anonymous %d/5, session-only %d/%d, admin %d/29",
		anon, sessionOnly, len(bareAuthRoutes), adminGrade)
	// The histogram is what the docs quote, so the gate that owns it prints it. fmt sorts map
	// keys, so the line is stable between runs.
	t.Logf("by class %v", byClass)
	t.Logf("by audience %v", byAudience)
}
