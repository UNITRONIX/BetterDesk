package web

// D2 — no double write.
//
// The console is two processes during the migration, and a domain written by
// both is a domain that can disagree with itself. The rule is one write owner
// per domain: the other process may read, proxy or cache, but it must not
// persist.
//
// This test reads the source of both trees and asserts the rule where it is
// mechanically checkable:
//
//   - the Go page layer (this package) never opens the database, so a page
//     cannot write a domain the API owns;
//   - every domain the Node console still writes has an explicit owner switch
//     whose default is Go, so the Node writer is a rollback path and not a
//     second writer;
//   - the two consoles use different session cookies, so neither can mint a
//     session the other would accept.
//
// What it deliberately does not do is prove the absence of a write at runtime:
// that needs a live database and is the job of the per-domain tests in the api
// and web-nodejs suites. This test is the structural half of the gate.

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// repoRootFromWeb walks up from the package directory to the repository root.
// The markers are the two trees this test compares.
//
// A deployed host does not have that layout: the console lives in its own
// directory (for example /opt/BetterDeskConsole) and the server source is a
// subdirectory of it, so there is no sibling web-nodejs/ tree. The test is a
// structural gate on the repository, so it skips instead of failing when the
// checkout it runs from cannot answer the question.
func repoRootFromWeb(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 6; i++ {
		if isDirPath(filepath.Join(dir, "web-nodejs")) && isDirPath(filepath.Join(dir, "betterdesk-server")) {
			return dir
		}
		dir = filepath.Dir(dir)
	}
	t.Skip("repository root not found from the web package directory: " +
		"this gate compares the web-nodejs and betterdesk-server trees side by side, " +
		"which a deployed console layout does not provide")
	return ""
}

func isDirPath(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.IsDir()
}

// TestPageLayerNeverOpensTheDatabase is the first half of the rule: the Go
// console's page layer renders and proxies, it does not persist. A page that
// imported the database package would be a second writer for whatever domain it
// touched, and the API package would have no way to know.
func TestPageLayerNeverOpensTheDatabase(t *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		body, err := os.ReadFile(name)
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		source := string(body)
		for _, forbidden := range []string{
			`"github.com/unitronix/betterdesk-server/db"`,
			`"github.com/unitronix/betterdesk-server/api"`,
		} {
			if strings.Contains(source, forbidden) {
				t.Errorf("%s imports %s: the page layer must not own a domain", name, forbidden)
			}
		}
	}
}

// nodeOwnedDomains are the domains the Node console still writes, each with the
// owner switch that makes Go the default writer. The switch is what turns the
// Node writer into a rollback path; without it the two processes write in
// parallel and the domain can disagree with itself.
var nodeOwnedDomains = []struct {
	domain string
	file   string
	envVar string
}{
	{"users", "services/panelUsers.js", "BACKEND_PANEL_USERS"},
	{"branding", "services/panelBranding.js", "BACKEND_PANEL_BRANDING"},
	{"tickets", "services/panelTickets.js", "BACKEND_PANEL_TICKETS"},
}

// TestNodeWritersAreBehindAnOwnerSwitch asserts that every domain the Node
// console can still write declares its owner and defaults to Go.
func TestNodeWritersAreBehindAnOwnerSwitch(t *testing.T) {
	root := repoRootFromWeb(t)
	for _, domain := range nodeOwnedDomains {
		path := filepath.Join(root, "web-nodejs", filepath.FromSlash(domain.file))
		body, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", domain.file, err)
		}
		source := string(body)

		if !strings.Contains(source, domain.envVar) {
			t.Errorf("%s: %s does not read %s, so the Node writer has no rollback switch",
				domain.file, domain.domain, domain.envVar)
		}
		// The default must be Go: the switch is a rollback path, not a choice
		// the operator has to make.
		if !strings.Contains(source, `|| OWNER_GO`) {
			t.Errorf("%s: %s does not default to the Go owner", domain.file, domain.domain)
		}
		if !strings.Contains(source, "function writesGoToGo()") {
			t.Errorf("%s: %s does not expose writesGoToGo(), so callers cannot ask who writes",
				domain.file, domain.domain)
		}
	}
}

// TestGoOwnsTheDomainsItServes asserts the other direction: a domain the Go
// console renders has a Go write route, so the page is not a read-only view of
// a Node-owned store.
func TestGoOwnsTheDomainsItServes(t *testing.T) {
	root := repoRootFromWeb(t)
	golden, err := os.ReadFile(filepath.Join(root, "betterdesk-server", "api", "testdata", "route_patterns.golden.txt"))
	if err != nil {
		t.Fatalf("read route golden: %v", err)
	}
	patterns := map[string]bool{}
	for _, line := range strings.Split(string(golden), "\n") {
		patterns[strings.TrimSpace(line)] = true
	}

	// Each entry is a domain the Go console renders plus the write routes that
	// prove Go owns it.
	domains := map[string][]string{
		"strategies": {
			"POST /api/panel/strategies",
			"PATCH /api/panel/strategies/{guid}",
			"DELETE /api/panel/strategies/{guid}",
		},
		"commercialization": {
			"POST /api/billing/packages",
			"PUT /api/billing/packages/{id}",
			"DELETE /api/billing/packages/{id}",
		},
		"cdap": {
			"POST /api/cdap/toggle",
			"POST /api/cdap/devices/{id}/command",
		},
		"chat": {
			"POST /api/chat/messages",
			"POST /api/chat/groups",
		},
		"inventory": {
			"POST /api/panel/inventory/{deviceId}/collect",
		},
	}
	for domain, routes := range domains {
		for _, route := range routes {
			if !patterns[route] {
				t.Errorf("%s: Go does not mount %q, so the page reads a store it does not own",
					domain, route)
			}
		}
	}
}

// TestConsolesUseDifferentSessionCookies is the session half of the rule. The
// Go console and the Node console each mint their own session; if they shared a
// cookie name, a session minted by one would be accepted by the other and the
// two stores would drift. The handoff statement exists precisely because they
// do not share a cookie.
func TestConsolesUseDifferentSessionCookies(t *testing.T) {
	root := repoRootFromWeb(t)

	goSession, err := os.ReadFile(filepath.Join(root, "betterdesk-server", "api", "panel_browser_session.go"))
	if err != nil {
		t.Fatalf("read panel_browser_session.go: %v", err)
	}
	goCookie := regexp.MustCompile(`browserSessionCookie\s*=\s*"([^"]+)"`).FindStringSubmatch(string(goSession))
	if goCookie == nil {
		t.Fatal("the Go console does not declare its session cookie")
	}

	nodeServer, err := os.ReadFile(filepath.Join(root, "web-nodejs", "server.js"))
	if err != nil {
		t.Fatalf("read server.js: %v", err)
	}
	nodeCookie := regexp.MustCompile(`SESSION_COOKIE\s*=\s*[^;]*?'([^']+)'`).FindStringSubmatch(string(nodeServer))
	if nodeCookie == nil {
		t.Fatal("the Node console does not declare its session cookie")
	}

	if goCookie[1] == nodeCookie[1] {
		t.Fatalf("both consoles use the session cookie %q; a session minted by one would be accepted by the other",
			goCookie[1])
	}
	// The Go console's cookie must not be one of the Node console's names.
	for _, nodeName := range []string{"bd.sid", "betterdesk.sid"} {
		if goCookie[1] == nodeName {
			t.Fatalf("the Go console reuses the Node session cookie %q", nodeName)
		}
	}
}
