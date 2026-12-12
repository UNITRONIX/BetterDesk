package api

// E0 route manifest, part 1: the surface as recorded from source.
//
// The API listener's ServeMux is a local inside Start, so it cannot be asked what is
// mounted on it (http.ServeMux has no Routes method). Until every registration goes
// through routereg.Set, the only trustworthy enumeration is the AST of the packages
// that mount onto that mux. Reading source also gives something the running server
// never would: the guard literal a route was wrapped with, which is what later tests
// compare the declared auth class against.

import (
	"bytes"
	"flag"
	"go/ast"
	"go/parser"
	"go/printer"
	"go/token"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// updateGolden rewrites the checked-in manifests from the current source. Run it when
// a route was deliberately added, removed or re-method'd, then read the diff.
var updateGolden = flag.Bool("update", false, "rewrite golden route manifests from source")

const routePatternsGolden = "testdata/route_patterns.golden.txt"

// apiMuxSources are the packages whose registrations reach the API listener mux:
// api/server.go builds the only ServeMux in package api and meshcentral mounts on it
// through RegisterRoutes, so both belong to one surface.
//
// Deliberately absent: cdap, relay, signal and the pprof mux in package main each own
// a separate listener on a separate port, and web/ renders console pages on the console
// listener. Those surfaces are not described by this manifest.
var apiMuxSources = []string{
	".",
	filepath.Join("..", "meshcentral"),
}

// routeReg is one mount found in source.
type routeReg struct {
	Pkg      string // package clause of the file that mounted the route
	File     string // base name
	Line     int
	Mount    string // "mux" (raw ServeMux.HandleFunc) or "registry" (routereg.Set.Add)
	Pattern  string // the pattern literal verbatim, method prefix included when present
	Guard    string // registry mounts only
	Class    string // registry mounts only, as written ("ClassPanel")
	Audience string // registry mounts only, as written ("AudMeshAgent")
	Handler  string // handler argument as written, whitespace collapsed
	Wrapper  bool   // the handler argument is a call, i.e. something gated the route
}

// id is the "pkg/file" key the migration allowlist is written against.
func (r routeReg) id() string { return r.Pkg + "/" + r.File }

// splitPattern mirrors http.ServeMux: a leading token before the path is a method.
func splitRoutePattern(pattern string) (method, path string) {
	if i := strings.IndexByte(pattern, ' '); i >= 0 {
		return pattern[:i], pattern[i+1:]
	}
	return "", pattern
}

func collectRoutes(t *testing.T) []routeReg {
	t.Helper()
	var out []routeReg
	for _, dir := range apiMuxSources {
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatalf("read %s: %v", dir, err)
		}
		for _, e := range entries {
			name := e.Name()
			if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
				continue
			}
			path := filepath.Join(dir, name)
			fset := token.NewFileSet()
			parsed, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
			if err != nil {
				t.Fatalf("parse %s: %v", path, err)
			}
			where := func(n ast.Node) string {
				p := fset.Position(n.Pos())
				return filepath.Base(p.Filename) + ":" + strconv.Itoa(p.Line)
			}
			ast.Inspect(parsed, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				sel, ok := call.Fun.(*ast.SelectorExpr)
				if !ok {
					return true
				}
				reg := routeReg{Pkg: parsed.Name.Name, File: name, Line: fset.Position(call.Pos()).Line}
				switch sel.Sel.Name {
				case "HandleFunc":
					pattern, literal := stringArg(call.Args, 0)
					if !literal {
						// A computed pattern is invisible to every manifest gate, so it must
						// not be quietly skipped: fail until it is written as a literal.
						if isMuxHandle(call) {
							t.Errorf("%s: route pattern must be a string literal", where(call))
						}
						return true
					}
					if !isMuxHandle(call) {
						return true
					}
					if len(call.Args) != 2 {
						t.Errorf("%s: ServeMux.HandleFunc takes (pattern, handler), got %d args",
							where(call), len(call.Args))
						return true
					}
					reg.Mount, reg.Pattern = "mux", pattern
					reg.describeHandler(fset, call.Args[1])
					out = append(out, reg)
				case "Add":
					// routereg.Set.Add takes exactly five arguments and the pattern is the
					// third. Any other Add is somebody else's accumulator.
					if len(call.Args) != 5 {
						return true
					}
					pattern, ok := stringArg(call.Args, 2)
					// The path, not the pattern: "GET /api/x" is a route, "abc" is not, so a
					// method-qualified mount is recognised the same way ServeMux reads it.
					_, path := splitRoutePattern(pattern)
					if !ok || !strings.HasPrefix(path, "/") {
						return true
					}
					guard, _ := stringArg(call.Args, 3)
					reg.Mount, reg.Pattern, reg.Guard = "registry", pattern, guard
					reg.Class = identName(exprText(fset, call.Args[0]))
					reg.Audience = identName(exprText(fset, call.Args[1]))
					reg.describeHandler(fset, call.Args[4])
					out = append(out, reg)
				}
				return true
			})
		}
	}
	if len(out) == 0 {
		// A collector that silently finds nothing would make every golden test pass.
		t.Fatal("no route registrations found; the collector or the source layout is broken")
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Pattern != out[j].Pattern {
			return out[i].Pattern < out[j].Pattern
		}
		return out[i].id() < out[j].id()
	})
	return out
}

// describeHandler records how a route was mounted, not only where. The distinction is
// what the frozen surfaces are checked against: a bare handler argument means the
// handler scopes itself, a call means a wrapper gate is mounted in front of it.
func (r *routeReg) describeHandler(fset *token.FileSet, expr ast.Expr) {
	r.Handler = collapse(exprText(fset, expr))
	if runes := []rune(r.Handler); len(runes) > 120 {
		r.Handler = string(runes[:120]) + "…"
	}
	if _, isCall := expr.(*ast.CallExpr); isCall {
		r.Wrapper = true
	}
}

// exprText renders an argument the way it was written. Class and audience are package
// constants rather than literals, so their source text is the only thing the AST can
// report — and it is enough, because authClassIdent and audienceIdent below turn the
// written name back into the value the registry records at runtime.
func exprText(fset *token.FileSet, expr ast.Expr) string {
	var buf bytes.Buffer
	if err := printer.Fprint(&buf, fset, expr); err != nil {
		return "<unprintable>"
	}
	return collapse(buf.String())
}

func collapse(s string) string { return strings.Join(strings.Fields(s), " ") }

// authClassIdent and audienceIdent map the constant names used at a registration site
// to the values routereg records. An identifier outside these tables is a new class or
// audience nobody thought about, so the frozen-surface tests refuse to guess it.
var (
	authClassIdent = map[string]string{
		"ClassPublic": "public", "ClassClient": "client", "ClassPanel": "panel",
		"ClassAdmin": "admin", "ClassInternal": "internal",
	}
	audienceIdent = map[string]string{
		"AudOperator": "operator", "AudRustdeskClient": "rustdesk-client",
		"AudBetterdeskClient": "betterdesk-client", "AudBetterdeskAgent": "betterdesk-agent",
		"AudMeshAgent": "meshcentral-agent", "AudAnonymous": "anonymous",
	}
)

// identName strips the package qualifier a registration site writes, so
// "routereg.ClassPanel" becomes the ClassPanel key the tables below are indexed by.
func identName(s string) string {
	if i := strings.LastIndexByte(s, '.'); i >= 0 {
		return s[i+1:]
	}
	return s
}

// isMuxHandle distinguishes ServeMux.HandleFunc from the many other HandleFunc helpers
// in this package (none today) by the type of the receiver expression: an identifier
// that came from http.NewServeMux, or a field/param named mux.
func isMuxHandle(call *ast.CallExpr) bool {
	recv, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	switch x := recv.X.(type) {
	case *ast.Ident:
		return x.Name == "mux"
	case *ast.SelectorExpr:
		return x.Sel.Name == "mux"
	default:
		return false
	}
}

func stringArg(args []ast.Expr, idx int) (string, bool) {
	if idx >= len(args) {
		return "", false
	}
	lit, ok := args[idx].(*ast.BasicLit)
	if !ok || lit.Kind != token.STRING {
		return "", false
	}
	if lit.Value == "" {
		return "", false
	}
	if lit.Value[0] == '`' {
		return strings.Trim(lit.Value, "`"), true
	}
	s, err := strconv.Unquote(lit.Value)
	if err != nil {
		return "", false
	}
	return s, true
}

// TestRoutePatternSnapshot pins the exact set of patterns mounted on the API listener.
// It is the strongest no-behaviour-change proof available for E0: the migration to
// routereg.Set may rewrite how a route is mounted, never which pattern serves it.
// It stays in the repository after E0 for the same reason.
func TestRoutePatternSnapshot(t *testing.T) {
	regs := collectRoutes(t)

	seen := map[string]routeReg{}
	for _, r := range regs {
		if prev, dup := seen[r.Pattern]; dup {
			// http.ServeMux panics on a duplicate pattern, so two entries here mean the
			// registrations are on muxes this test wrongly considers one surface.
			t.Errorf("pattern %q registered twice: %s and %s", r.Pattern, prev.id(), r.id())
		}
		seen[r.Pattern] = r
	}

	got := make([]string, 0, len(regs))
	for _, r := range regs {
		got = append(got, r.Pattern)
	}

	if *updateGolden {
		writeGolden(t, routePatternsGolden, got)
		t.Logf("wrote %s with %d patterns", routePatternsGolden, len(got))
		return
	}

	want := readGolden(t, routePatternsGolden)
	if !reflect.DeepEqual(got, want) {
		missing, added := diffPatterns(want, got)
		t.Fatalf("API listener route patterns drifted from %s (%d recorded, %d in source)\n"+
			"removed: %s\nadded:   %s",
			routePatternsGolden, len(want), len(got), joinOrNone(missing), joinOrNone(added))
	}
}

// TestNoRawMuxHandleFunc is the gate that makes the migration finish: routes may only
// be mounted through routereg.Set, which is what forces a class, an audience and a
// guard to be written down. unmigratedFiles is the shrinking list of exceptions.
func TestNoRawMuxHandleFunc(t *testing.T) {
	raw := map[string]int{}
	for _, r := range collectRoutes(t) {
		if r.Mount == "mux" {
			raw[r.id()]++
		}
	}

	for _, id := range sortedKeys(raw) {
		if !unmigratedRouteFiles[id] {
			t.Errorf("%s mounts %d route(s) with raw ServeMux.HandleFunc; mount them with "+
				"routereg.Set.Add so the manifest records a class, an audience and a guard",
				id, raw[id])
		}
	}
	// An entry whose routes have been migrated is a gate that no longer guards.
	for _, id := range sortedBoolKeys(unmigratedRouteFiles) {
		if raw[id] == 0 {
			t.Errorf("%s is listed as unmigrated but mounts no raw routes; drop it from "+
				"unmigratedRouteFiles", id)
		}
	}
}

// unmigratedRouteFiles lists the files still allowed to call ServeMux.HandleFunc
// directly. The migration filled it down to nothing: every mount on the API listener now
// goes through routereg.Set.Add, so the map is empty and stays the escape hatch for a
// file somebody has not converted yet. Adding an entry here is a decision, and it shows
// up in review.
var unmigratedRouteFiles = map[string]bool{}

func readGolden(t *testing.T, rel string) []string {
	t.Helper()
	data, err := os.ReadFile(rel)
	if err != nil {
		t.Fatalf("read golden %s: %v (run `go test ./api -update` to rewrite the checked-in "+
			"manifests from source, then read the diff)", rel, err)
	}
	lines := strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
	out := make([]string, 0, len(lines))
	for _, l := range lines {
		if l != "" {
			out = append(out, l)
		}
	}
	return out
}

func writeGolden(t *testing.T, rel string, lines []string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(rel), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(rel), err)
	}
	body := strings.Join(lines, "\n") + "\n"
	if err := os.WriteFile(rel, []byte(body), 0o644); err != nil {
		t.Fatalf("write %s: %v", rel, err)
	}
}

// diffPatterns returns what the golden has that source lost, and what source added.
func diffPatterns(want, got []string) (missing, added []string) {
	inGot := map[string]bool{}
	for _, g := range got {
		inGot[g] = true
	}
	inWant := map[string]bool{}
	for _, w := range want {
		inWant[w] = true
	}
	for _, w := range want {
		if !inGot[w] {
			missing = append(missing, w)
		}
	}
	for _, g := range got {
		if !inWant[g] {
			added = append(added, g)
		}
	}
	return missing, added
}

func joinOrNone(xs []string) string {
	if len(xs) == 0 {
		return "(none)"
	}
	if len(xs) > 12 {
		xs = append(xs[:12:12], "…")
	}
	return strings.Join(xs, ", ")
}

func sortedKeys(m map[string]int) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func sortedBoolKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
