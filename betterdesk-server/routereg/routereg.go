// Package routereg records the HTTP surface of the BetterDesk server while it is
// being registered, so the route list, its authentication class and its intended
// caller become an artifact that CI can check instead of a claim in a document.
//
// The package is dependency-light and imported by both api and meshcentral: api
// imports meshcentral, so a registry inside either of them would form an import cycle.
package routereg

import (
	"net/http"
	"reflect"
	"runtime"
	"strconv"
	"strings"
)

// AuthClass is how a request must authenticate to reach a route. It describes
// the gate the middleware applies, not who is expected to call it.
type AuthClass string

const (
	// ClassPublic needs no credential at all. Every member is listed in the
	// public path table, so class and middleware cannot drift apart.
	ClassPublic AuthClass = "public"
	// ClassClient needs a RustDesk or BetterDesk client/agent credential
	// (session token, device token, client API key). Frozen: renaming,
	// re-methoding or re-classifying these routes breaks deployed clients.
	ClassClient AuthClass = "client"
	// ClassPanel needs a console operator credential plus a permission.
	ClassPanel AuthClass = "panel"
	// ClassAdmin needs an administrator (panel admin or the admin role).
	ClassAdmin AuthClass = "admin"
	// ClassInternal is machine-to-machine or loopback-only surface: live
	// WebSocket channels, the desktop client management socket, metrics.
	ClassInternal AuthClass = "internal"
)

func (c AuthClass) valid() bool {
	switch c {
	case ClassPublic, ClassClient, ClassPanel, ClassAdmin, ClassInternal:
		return true
	}
	return false
}

// Audience names the program that calls the route. Auth class alone cannot
// express the MeshCentral agent: it authenticates with binary frames on the
// WebSocket, so HTTP-wise its route looks public while being the most
// credential-sensitive surface the server has.
type Audience string

const (
	// AudOperator is a human or script driving the console.
	AudOperator Audience = "operator"
	// AudRustdeskClient is the upstream RustDesk client.
	AudRustdeskClient Audience = "rustdesk-client"
	// AudBetterdeskClient is the BetterDesk desktop client (RdClient).
	AudBetterdeskClient Audience = "betterdesk-client"
	// AudBetterdeskAgent is the BetterDesk agent (CDAP / bd-mgmt channel).
	AudBetterdeskAgent Audience = "betterdesk-agent"
	// AudMeshAgent is a MeshCentral MeshAgent. Protocol surface: no JWT, no
	// API key, no Origin header, and its patterns carry no HTTP method.
	AudMeshAgent Audience = "meshcentral-agent"
	// AudAnonymous is an unauthenticated caller (health checks, the login form,
	// pairing and enrollment bootstrap).
	AudAnonymous Audience = "anonymous"
)

func (a Audience) valid() bool {
	switch a {
	case AudOperator, AudRustdeskClient, AudBetterdeskClient, AudBetterdeskAgent,
		AudMeshAgent, AudAnonymous:
		return true
	}
	return false
}

// Entry is one recorded registration. Pattern is the ServeMux pattern verbatim:
// a route may be registered without a method prefix ("/agent.ashx"), and adding
// one would stop MeshAgents from connecting, so the distinction is preserved
// rather than normalised away.
type Entry struct {
	Pattern  string
	Method   string // empty when the pattern carries no method
	Path     string
	Class    AuthClass
	Audience Audience
	Guard    string // how the route is gated: "perm:device.view", "role:operator", "none"
	Func     string // runtime name of the handler actually mounted
	File     string
	Line     int
}

// Set wraps a ServeMux and accumulates what was registered on it.
type Set struct {
	mux         *http.ServeMux
	entries     []Entry
	classGuards map[AuthClass]func(http.HandlerFunc) http.HandlerFunc
}

// New returns a Set that registers on mux.
func New(mux *http.ServeMux) *Set {
	if mux == nil {
		panic("routereg: nil mux")
	}
	return &Set{mux: mux}
}

// Add registers handler under pattern and records it.
//
// It is the only sanctioned way to mount a route on the API listener: the pattern
// and the handler reach http.ServeMux untouched, so classification can never
// change which request reaches which handler. A malformed class, audience,
// pattern or a missing guard is a programming error and panics at startup; the
// route manifest test turns that into a build failure long before boot.
func (rs *Set) Add(class AuthClass, audience Audience, pattern, guard string, handler http.HandlerFunc) {
	if !class.valid() {
		panic("routereg: invalid auth class " + strconv.Quote(string(class)))
	}
	if !audience.valid() {
		panic("routereg: invalid audience " + strconv.Quote(string(audience)))
	}
	if !validPattern(pattern) {
		panic("routereg: invalid pattern " + strconv.Quote(pattern))
	}
	if guard == "" {
		panic("routereg: route " + pattern + ` needs a guard (use "none" when the handler scopes itself)`)
	}
	if handler == nil {
		panic("routereg: route " + pattern + " has no handler")
	}

	mounted := handler
	if guard := rs.classGuards[class]; guard != nil {
		mounted = guard(handler)
	}
	rs.mux.HandleFunc(pattern, mounted)

	method, path := splitPattern(pattern)
	file, line := registrationSite()
	rs.entries = append(rs.entries, Entry{
		Pattern:  pattern,
		Method:   method,
		Path:     path,
		Class:    class,
		Audience: audience,
		Guard:    guard,
		Func:     funcName(handler),
		File:     file,
		Line:     line,
	})
}

// Mux returns the wrapped ServeMux. It exists for the transition: the registration
// code in api/ still mounts some routes directly, and every one of them has to move
// through Add to appear in the manifest. The raw-mount gate in api/routes_ast_test.go
// is what keeps this accessor from becoming the escape hatch — a file may only call
// HandleFunc on it while it is listed there.
func (rs *Set) Mux() *http.ServeMux { return rs.mux }

func (rs *Set) UseClassGuard(class AuthClass, guard func(http.HandlerFunc) http.HandlerFunc) {
	if len(rs.entries) != 0 || !class.valid() || guard == nil {
		panic("routereg: class guards must be configured before registration")
	}
	if rs.classGuards == nil {
		rs.classGuards = make(map[AuthClass]func(http.HandlerFunc) http.HandlerFunc)
	}
	rs.classGuards[class] = guard
}

// Entries returns the registrations in the order they were added. The slice is a
// copy, so a caller cannot rewrite the recorded surface.
func (rs *Set) Entries() []Entry {
	out := make([]Entry, len(rs.entries))
	copy(out, rs.entries)
	return out
}

// validPattern accepts "GET /api/peers/{id}" as well as the method-less
// "/agent.ashx" and the catch-all "/". A pattern must always address a path.
func validPattern(pattern string) bool {
	method, path := splitPattern(pattern)
	if !strings.HasPrefix(path, "/") {
		return false
	}
	if method == "" {
		return true
	}
	for _, m := range []string{"GET", "HEAD", "POST", "PUT", "PATCH", "DELETE", "CONNECT", "OPTIONS", "TRACE"} {
		if method == m {
			return true
		}
	}
	return false
}

func splitPattern(pattern string) (method, path string) {
	if i := strings.IndexByte(pattern, ' '); i >= 0 {
		return pattern[:i], pattern[i+1:]
	}
	return "", pattern
}

// registrationSite reports the file and line that mounted the route. Call depth 2
// is deliberate: frame 0 is this function, frame 1 is Add, frame 2 is the
// registration site in api/ or meshcentral/. Filtering by package name instead
// would also skip the package's own tests, which live in this package.
func registrationSite() (string, int) {
	_, file, line, ok := runtime.Caller(2)
	if !ok {
		return "", 0
	}
	return baseName(file), line
}

func baseName(p string) string {
	if i := strings.LastIndexAny(p, `/\`); i >= 0 {
		return p[i+1:]
	}
	return p
}

// funcName resolves a handler to its compile-time function name. Wrapped
// handlers report their wrapper closure (for example
// "…api.(*Server).requirePermission.func1"), which is exactly the signal the
// manifest wants: it shows which gate is mounted, and the AST test proves the
// declared guard matches it.
func funcName(h http.HandlerFunc) string {
	rv := reflect.ValueOf(h)
	if !rv.IsValid() {
		return ""
	}
	fn := runtime.FuncForPC(rv.Pointer())
	if fn == nil {
		return ""
	}
	return fn.Name()
}
