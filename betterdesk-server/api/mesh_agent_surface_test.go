package api

// E0 route manifest, part 2: the MeshCentral agent surface is frozen.
//
// A MeshAgent sends no JWT, no API key and no Origin header, authenticates with binary
// frames on the WebSocket, and is mounted on a pattern with no HTTP method prefix. Each
// of those three facts is load-bearing: normalising the path, adding a method prefix, or
// putting the socket behind an HTTP credential disconnects every deployed agent, and
// nothing on the client side would report it.
//
// This test lands before any registration is migrated to routereg.Set, so the migration
// is measured against the frozen shape instead of against itself.

import (
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/unitronix/betterdesk-server/config"
)

const meshAgentRoutesGolden = "testdata/mesh_agent_routes.golden.txt"

// meshAgentRoute is one row of the golden: pattern, then the class, audience and guard
// the registration must carry once it moves to the registry.
type meshAgentRoute struct {
	pattern, class, audience, guard string
}

func readMeshAgentGolden(t *testing.T) []meshAgentRoute {
	t.Helper()
	data, err := os.ReadFile(meshAgentRoutesGolden)
	if err != nil {
		t.Fatalf("read %s: %v", meshAgentRoutesGolden, err)
	}
	var out []meshAgentRoute
	for _, line := range strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n") {
		if line == "" {
			continue
		}
		cols := strings.Split(line, "\t")
		if len(cols) != 4 {
			t.Errorf("%s: want pattern/class/audience/guard, got %q", meshAgentRoutesGolden, line)
			continue
		}
		out = append(out, meshAgentRoute{cols[0], cols[1], cols[2], cols[3]})
	}
	if len(out) == 0 {
		t.Fatalf("%s is empty", meshAgentRoutesGolden)
	}
	return out
}

// TestMeshAgentSurfaceFrozen is the agent half of "the panel may be refactored, the
// clients may not". Every row must still be mounted, still method-less, and still
// reached by its bare protocol handler. Once a route moves to routereg.Set its declared
// class, audience and guard are checked against the golden too, so re-classifying the
// agent socket as an ordinary panel route fails CI rather than failing in the field.
func TestMeshAgentSurfaceFrozen(t *testing.T) {
	regs := collectRoutes(t)
	byPattern := make(map[string]routeReg, len(regs))
	byPath := make(map[string]routeReg, len(regs))
	for _, r := range regs {
		byPattern[r.Pattern] = r
		_, path := splitRoutePattern(r.Pattern)
		if _, seen := byPath[path]; !seen {
			byPath[path] = r
		}
	}

	for _, want := range readMeshAgentGolden(t) {
		got, mounted := byPattern[want.pattern]
		if !mounted {
			// Distinguish the two ways an agent path stops working: gone, or reshaped by
			// a method prefix. The second looks unchanged in a path-only review.
			if reshaped, found := byPath[want.pattern]; found {
				t.Errorf("agent route %q is mounted as %q: a method prefix stops MeshAgents "+
					"matching, they request this socket with arbitrary methods",
					want.pattern, reshaped.Pattern)
				continue
			}
			t.Errorf("%q is no longer mounted on the API listener: every deployed MeshAgent "+
				"stops connecting. Restore the registration or update the golden deliberately.",
				want.pattern)
			continue
		}
		if method, path := splitRoutePattern(got.Pattern); method != "" || path != want.pattern {
			t.Errorf("agent route %q gained a method prefix (%q): MeshAgents send requests with "+
				"arbitrary methods and would stop matching", want.pattern, got.Pattern)
		}
		if got.Wrapper {
			t.Errorf("agent route %q is mounted through a wrapper (%s): the agent sends no HTTP "+
				"credential, so any gate mounted here disconnects it", want.pattern, got.Handler)
		}
		if got.Mount != "registry" {
			continue // still a raw mount; nothing declared to compare yet
		}
		if class := authClassIdent[got.Class]; class != want.class {
			t.Errorf("agent route %q declared class %q (%s), golden wants %q",
				want.pattern, got.Class, class, want.class)
		}
		if aud := audienceIdent[got.Audience]; aud != want.audience {
			t.Errorf("agent route %q declared audience %q (%s), golden wants %q",
				want.pattern, got.Audience, aud, want.audience)
		}
		if got.Guard != want.guard {
			t.Errorf("agent route %q declared guard %q, golden wants %q",
				want.pattern, got.Guard, want.guard)
		}
	}
}

// TestMeshAgentPathsBypassHTTPAuth proves the freeze behaviourally rather than by
// string match: the real authMiddleware must hand an unauthenticated request to the
// handler for every agent path and every method, because the credential arrives later,
// inside the WebSocket handshake.
func TestMeshAgentPathsBypassHTTPAuth(t *testing.T) {
	s := &Server{cfg: &config.Config{}}
	for _, route := range readMeshAgentGolden(t) {
		if route.class == "panel" {
			// /control.ashx is the operator surface: it authenticates with an operator
			// JWT inside handleControlWS, so an anonymous request must not be assumed
			// authorised just because the HTTP gate steps aside.
			continue
		}
		for _, method := range []string{
			http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch,
			http.MethodDelete, http.MethodOptions, http.MethodHead,
		} {
			if !reachesHandler(s, method, route.pattern) {
				t.Errorf("%s %s is gated by authMiddleware: the agent has no HTTP credential to "+
					"satisfy, so this disconnects MeshAgents", method, route.pattern)
			}
		}
	}
}

// TestAuthenticatedRoutesStayGated is the control for the test above. Without it, the
// bypass assertion passes just as happily when auth is switched off entirely.
func TestAuthenticatedRoutesStayGated(t *testing.T) {
	s := &Server{cfg: &config.Config{}}
	for _, path := range []string{"/api/peers", "/api/users", "/api/devices", "/api/panel/users"} {
		if reachesHandler(s, http.MethodGet, path) {
			t.Errorf("GET %s reached the handler with no credential: default-deny is broken", path)
		}
	}
}

// TestNoUnaccountedRootSurface catches a new route mounted outside the /api and /ws
// families, and catches a mesh path that was moved rather than removed. Root-level
// patterns are where protocol surfaces appear, and they are the ones the auth middleware
// cannot see.
func TestNoUnaccountedRootSurface(t *testing.T) {
	agent := map[string]bool{}
	for _, g := range readMeshAgentGolden(t) {
		agent[g.pattern] = true
	}
	allowed := map[string]bool{"/": true, "/metrics": true}

	for _, r := range collectRoutes(t) {
		_, path := splitRoutePattern(r.Pattern)
		if strings.HasPrefix(path, "/api/") || strings.HasPrefix(path, "/ws/") || allowed[path] || agent[path] {
			continue
		}
		t.Errorf("%s mounts %q outside /api/, /ws/ and the frozen agent surface; add it to "+
			"mesh_agent_routes.golden.txt or the manifest with a deliberate class", r.id(), r.Pattern)
	}
}

func reachesHandler(s *Server, method, path string) bool {
	reached := false
	handler := s.authMiddleware(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		reached = true
	}))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(method, path, nil))
	return reached
}
