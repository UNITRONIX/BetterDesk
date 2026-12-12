package routereg

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestAddRegistersVerbatimOnMux(t *testing.T) {
	mux := http.NewServeMux()
	rs := New(mux)

	calls := map[string]int{}
	rs.Add(ClassPanel, AudOperator, "GET /api/peers/{id}", "perm:device.view",
		func(w http.ResponseWriter, r *http.Request) { calls["panel"]++ })
	// A method-less pattern must stay method-less: MeshAgents are registered this
	// way and a "GET " prefix would stop them connecting.
	rs.Add(ClassPublic, AudMeshAgent, "/agent.ashx", "mesh-binary-auth",
		func(w http.ResponseWriter, r *http.Request) { calls["agent"]++ })
	rs.Add(ClassInternal, AudOperator, "/", "none",
		func(w http.ResponseWriter, r *http.Request) { calls["root"]++ })

	for _, tc := range []struct {
		method, path, want string
	}{
		{"GET", "/api/peers/42", "panel"},
		{"POST", "/api/peers/42", "root"}, // method no longer matches the panel route
		{"PUT", "/agent.ashx", "agent"},   // any method reaches the agent socket
		{"DELETE", "/meshrelay.ashx", "root"},
		{"GET", "/nothing", "root"},
	} {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(tc.method, tc.path, nil))
		if calls[tc.want] == 0 {
			t.Fatalf("%s %s did not reach %q handler: %v", tc.method, tc.path, tc.want, calls)
		}
	}

	entries := rs.Entries()
	if len(entries) != 3 {
		t.Fatalf("got %d entries, want 3", len(entries))
	}
	if entries[0].Pattern != "GET /api/peers/{id}" {
		t.Errorf("pattern rewritten: %q", entries[0].Pattern)
	}
	if entries[1].Method != "" || entries[1].Path != "/agent.ashx" {
		t.Errorf("method-less pattern split wrong: %+v", entries[1])
	}
}

func TestSplitPatternAndRecordedFields(t *testing.T) {
	mux := http.NewServeMux()
	rs := New(mux)
	rs.Add(ClassAdmin, AudOperator, "POST /api/tokens/generate-bulk", "role:admin", http.NotFound)

	entries := rs.Entries()
	if len(entries) != 1 {
		t.Fatalf("got %d entries, want 1", len(entries))
	}
	e := entries[0]
	if e.Method != "POST" || e.Path != "/api/tokens/generate-bulk" {
		t.Errorf("split wrong: method=%q path=%q", e.Method, e.Path)
	}
	if e.Class != ClassAdmin || e.Audience != AudOperator || e.Guard != "role:admin" {
		t.Errorf("fields not recorded: %+v", e)
	}
	if e.File != "routereg_test.go" || e.Line == 0 {
		t.Errorf("registration site should point at this file, got %s:%d", e.File, e.Line)
	}
	if !strings.Contains(e.Func, "routereg") && e.Func != "net/http.NotFound" {
		t.Errorf("unexpected func name %q", e.Func)
	}
}

func TestEntriesReturnsCopy(t *testing.T) {
	rs := New(http.NewServeMux())
	rs.Add(ClassPublic, AudAnonymous, "GET /api/health", "none", http.NotFound)

	got := rs.Entries()
	got[0].Class = ClassAdmin
	got[0].Path = "/tampered"

	if again := rs.Entries(); again[0].Class != ClassPublic || again[0].Path != "/api/health" {
		t.Errorf("Entries() leaked internal state: %+v", again[0])
	}
}

func TestAddRejectsBadInput(t *testing.T) {
	for _, tc := range []struct {
		name              string
		class             AuthClass
		audience          Audience
		pattern, guard    string
		handler           http.HandlerFunc
		wantPanicContains string
	}{
		{"unknown class", "session", AudOperator, "GET /x", "none", http.NotFound, "invalid auth class"},
		{"empty class", "", AudOperator, "GET /x", "none", http.NotFound, "invalid auth class"},
		{"unknown audience", ClassPanel, "browser", "GET /x", "none", http.NotFound, "invalid audience"},
		{"no path", ClassPanel, AudOperator, "GET", "none", http.NotFound, "invalid pattern"},
		{"unknown method prefix", ClassPanel, AudOperator, "FETCH /x", "none", http.NotFound, "invalid pattern"},
		{"empty pattern", ClassPanel, AudOperator, "", "none", http.NotFound, "invalid pattern"},
		{"missing guard", ClassPanel, AudOperator, "GET /x", "", http.NotFound, "needs a guard"},
		{"nil handler", ClassPanel, AudOperator, "GET /x", "none", nil, "has no handler"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			defer func() {
				rec := recover()
				if rec == nil {
					t.Fatalf("Add(%v,%v,%q,%q) did not panic", tc.class, tc.audience, tc.pattern, tc.guard)
				}
				if msg, ok := rec.(string); !ok || !strings.Contains(msg, tc.wantPanicContains) {
					t.Fatalf("panic %v does not mention %q", rec, tc.wantPanicContains)
				}
			}()
			New(http.NewServeMux()).Add(tc.class, tc.audience, tc.pattern, tc.guard, tc.handler)
		})
	}
}

func TestNewRejectsNilMux(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("New(nil) did not panic")
		}
	}()
	New(nil)
}

// A duplicate pattern must panic through from the mux, so the manifest can rely
// on (method, path) being unique without checking it itself.
func TestDuplicatePatternPanicsFromMux(t *testing.T) {
	rs := New(http.NewServeMux())
	rs.Add(ClassPanel, AudOperator, "GET /api/dup", "none", http.NotFound)
	defer func() {
		if recover() == nil {
			t.Fatal("duplicate pattern did not panic")
		}
	}()
	rs.Add(ClassAdmin, AudOperator, "GET /api/dup", "role:admin", http.NotFound)
}

func TestValidClassAndAudienceSets(t *testing.T) {
	for _, c := range []AuthClass{ClassPublic, ClassClient, ClassPanel, ClassAdmin, ClassInternal} {
		if !c.valid() {
			t.Errorf("class %q rejected", c)
		}
	}
	for _, a := range []Audience{AudOperator, AudRustdeskClient, AudBetterdeskClient,
		AudBetterdeskAgent, AudMeshAgent, AudAnonymous} {
		if !a.valid() {
			t.Errorf("audience %q rejected", a)
		}
	}
}
