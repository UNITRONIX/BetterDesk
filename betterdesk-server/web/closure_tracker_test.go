package web

// P0 closure tracker.
//
// The Node console lives in web-nodejs; the Go console registry in pages.go.
// This test locks the closure matrix (testdata/console_closure_matrix.json):
// every GET route in a page-mounted Node route module that renders or
// redirects must carry one classification, and every classification that
// claims Go coverage must match the Go registry/handler. A new Node page
// route added without updating the matrix fails this test.

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

type closureEntry struct {
	Path           string `json:"path"`
	Classification string `json:"classification"`
	View           string `json:"view"`
	Auth           string `json:"auth"`
	Phase          string `json:"phase"`
	Note           string `json:"note"`
}

type closureMatrix struct {
	Schema int            `json:"schema"`
	Routes []closureEntry `json:"routes"`
}

var closureClassifications = map[string]bool{
	"go":                      true,
	"node-deferred":           true,
	"node-only-to-port":       true,
	"redirect":                true,
	"permanent-node-carveout": true,
}

func loadClosureMatrix(t *testing.T) closureMatrix {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", "console_closure_matrix.json"))
	if err != nil {
		t.Fatalf("read closure matrix fixture: %v", err)
	}
	var matrix closureMatrix
	if err := json.Unmarshal(raw, &matrix); err != nil {
		t.Fatalf("parse closure matrix fixture: %v", err)
	}
	if matrix.Schema != 1 {
		t.Fatalf("closure matrix schema = %d, want 1", matrix.Schema)
	}
	if len(matrix.Routes) == 0 {
		t.Fatal("closure matrix fixture lists no routes")
	}
	return matrix
}

var (
	closureVarAssignRe = regexp.MustCompile(`([A-Za-z_][A-Za-z0-9_]*)\s*=\s*(?:lazyRoute\(|require\()\s*['"]\./([A-Za-z0-9_\-]+\.routes)(?:\.js)?['"]`)
	closureMountRe     = regexp.MustCompile(`router\.use\(\s*['"]([^'"]+)['"]\s*,\s*(?:require\(\s*['"]\./([A-Za-z0-9_\-]+\.routes)(?:\.js)?['"]\s*\)|lazyRoute\(\s*['"]\./([A-Za-z0-9_\-]+\.routes)(?:\.js)?['"]\s*\)|([A-Za-z0-9_]+))`)
	closureGetPathRe   = regexp.MustCompile(`router\.get\(\s*['"]([^'"]+)['"]`)
	closureRenderRe    = regexp.MustCompile(`res\.(?:render|redirect)\s*\(`)
	closureParamRe     = regexp.MustCompile(`:[A-Za-z0-9_]+`)
)

func normalizeRouteFile(name string) string {
	if strings.HasSuffix(name, ".js") {
		return name
	}
	return name + ".js"
}

// nodePageRouteFiles parses routes/index.js and returns the route modules
// mounted at "/". Modules mounted under /api/* only serve JSON APIs and are
// not page routes.
func nodePageRouteFiles(t *testing.T, routesDir string) []string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(routesDir, "index.js"))
	if err != nil {
		t.Fatalf("read routes/index.js: %v", err)
	}
	index := string(raw)

	variables := map[string]string{}
	for _, match := range closureVarAssignRe.FindAllStringSubmatch(index, -1) {
		variables[match[1]] = normalizeRouteFile(match[2])
	}

	seen := map[string]bool{}
	for _, match := range closureMountRe.FindAllStringSubmatch(index, -1) {
		if match[1] != "/" {
			continue
		}
		file := match[2]
		if file == "" {
			file = match[3]
		}
		if file == "" {
			file = variables[match[4]]
		}
		if file == "" {
			t.Fatalf("cannot resolve mounted page route module in %q", match[0])
		}
		seen[normalizeRouteFile(file)] = true
	}
	if len(seen) == 0 {
		t.Fatal("no page-mounted route modules found in routes/index.js")
	}
	files := make([]string, 0, len(seen))
	for file := range seen {
		files = append(files, file)
	}
	sort.Strings(files)
	return files
}

// scanNodePageRoutes finds every router.get() call in page-mounted modules
// whose handler renders a view or redirects.
func scanNodePageRoutes(t *testing.T, routesDir string) map[string]string {
	t.Helper()
	found := map[string]string{}
	for _, file := range nodePageRouteFiles(t, routesDir) {
		raw, err := os.ReadFile(filepath.Join(routesDir, file))
		if err != nil {
			t.Fatalf("read %s: %v", file, err)
		}
		src := string(raw)
		for offset := 0; offset < len(src); {
			rel := strings.Index(src[offset:], "router.get(")
			if rel < 0 {
				break
			}
			start := offset + rel
			end := matchingParenEnd(src, start+len("router.get("))
			if end < 0 {
				t.Fatalf("%s: unterminated router.get( call at offset %d", file, start)
			}
			body := src[start:end]
			if match := closureGetPathRe.FindStringSubmatch(body); match != nil {
				routePath := match[1]
				if !strings.HasPrefix(routePath, "/api/") && closureRenderRe.MatchString(body) {
					if previous, dup := found[routePath]; dup {
						t.Errorf("%s: duplicate Node page route, also in %s", routePath, previous)
					}
					found[routePath] = file
				}
			}
			offset = end
		}
	}
	return found
}

// matchingParenEnd returns the index just past the closing parenthesis that
// matches an already-consumed "(", skipping string and template literals.
func matchingParenEnd(src string, i int) int {
	depth := 1
	var quote byte
	escaped := false
	for ; i < len(src); i++ {
		c := src[i]
		if quote != 0 {
			if escaped {
				escaped = false
			} else if c == '\\' {
				escaped = true
			} else if c == quote {
				quote = 0
			}
			continue
		}
		switch c {
		case '\'', '"', '`':
			quote = c
		case '/':
			if i+1 < len(src) && src[i+1] == '/' {
				for i+2 < len(src) && src[i] != '\n' {
					i++
				}
			} else if i+1 < len(src) && src[i+1] == '*' {
				end := strings.Index(src[i+2:], "*/")
				if end < 0 {
					return -1
				}
				i += 2 + end + 1
			}
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				return i + 1
			}
		}
	}
	return -1
}

func concreteCarveoutPath(pattern string) string {
	return closureParamRe.ReplaceAllString(pattern, "sample")
}

func TestClosureTrackerClassifiesEveryNodePageRoute(t *testing.T) {
	matrix := loadClosureMatrix(t)
	routesDir := filepath.Join("..", "..", "web-nodejs", "routes")
	viewsDir := filepath.Join("..", "..", "web-nodejs", "views")

	byPath := map[string]closureEntry{}
	for _, entry := range matrix.Routes {
		if entry.Path == "" {
			t.Error("closure matrix entry with empty path")
			continue
		}
		if _, dup := byPath[entry.Path]; dup {
			t.Errorf("%s: duplicate closure matrix entry", entry.Path)
		}
		if !closureClassifications[entry.Classification] {
			t.Errorf("%s: unknown classification %q", entry.Path, entry.Classification)
		}
		byPath[entry.Path] = entry
	}

	discovered := scanNodePageRoutes(t, routesDir)
	discoveredPaths := make([]string, 0, len(discovered))
	for path := range discovered {
		discoveredPaths = append(discoveredPaths, path)
	}
	sort.Strings(discoveredPaths)
	for _, path := range discoveredPaths {
		if _, ok := byPath[path]; !ok {
			t.Errorf("unclassified Node page route %s (%s): add it to testdata/console_closure_matrix.json and classify it as go, node-deferred, node-only-to-port, redirect or permanent-node-carveout",
				path, discovered[path])
		}
	}
	for _, entry := range matrix.Routes {
		if _, ok := discovered[entry.Path]; !ok {
			t.Errorf("stale closure matrix entry %s: no matching Node page route found in web-nodejs/routes", entry.Path)
		}
		if entry.View != "" {
			if _, err := os.Stat(filepath.Join(viewsDir, entry.View)); err != nil {
				t.Errorf("%s: view %s not found: %v", entry.Path, entry.View, err)
			}
		}
		switch entry.Classification {
		case "go":
			page, registered := consolePageIndex[entry.Path]
			_, publicPage := publicPages[entry.Path]
			served := entry.Path == "/login" || publicPage || (registered && page.Template != "" && page.Deferred == "")
			if !served {
				t.Errorf("%s: classified go but the Go console does not render it (add pageDef or reclassify)", entry.Path)
			}
		case "node-deferred":
			page, registered := consolePageIndex[entry.Path]
			if !registered || page.Deferred != "node" || page.Template != "" {
				t.Errorf("%s: classified node-deferred but consolePages has no Deferred=node entry for it", entry.Path)
			}
		case "permanent-node-carveout":
			if !strings.HasPrefix(entry.Path, "/remote") {
				t.Errorf("%s: permanent-node-carveout is limited to the agreed /remote* carve-out", entry.Path)
			}
			if !nodeOwnedPath(concreteCarveoutPath(entry.Path)) {
				t.Errorf("%s: classified permanent-node-carveout but handler.go nodeOwnedPath does not route it to Node", entry.Path)
			}
		case "node-only-to-port", "redirect":
			if page, registered := consolePageIndex[entry.Path]; registered && page.Template != "" {
				t.Errorf("%s: classified %s but the Go console already renders it; flip the classification to go", entry.Path, entry.Classification)
			}
			if _, publicPage := publicPages[entry.Path]; publicPage {
				t.Errorf("%s: classified %s but the Go console serves it as a public page; flip the classification to go", entry.Path, entry.Classification)
			}
		}
	}
}

// TestClosureMatrixMatchesGoRegistry closes the other direction: every Go
// registry page must be reflected in the matrix (except pages with no Node
// route at all, such as /account).
func TestClosureMatrixMatchesGoRegistry(t *testing.T) {
	matrix := loadClosureMatrix(t)
	byPath := map[string]closureEntry{}
	for _, entry := range matrix.Routes {
		byPath[entry.Path] = entry
	}

	goOnlyPages := map[string]bool{"/account": true, "/deployment": true}
	for _, page := range consolePages {
		entry, tracked := byPath[page.Path]
		if page.Deferred == "node" {
			if !tracked || entry.Classification != "node-deferred" {
				t.Errorf("%s: Go registry marks it Deferred=node but the closure matrix does not classify it node-deferred", page.Path)
			}
			continue
		}
		if goOnlyPages[page.Path] {
			continue
		}
		if !tracked || entry.Classification != "go" {
			t.Errorf("%s: Go registry renders it but the closure matrix does not classify it go", page.Path)
		}
	}
	for path := range publicPages {
		entry, tracked := byPath[path]
		if !tracked || entry.Classification != "go" {
			t.Errorf("%s: Go public page renders it but the closure matrix does not classify it go", path)
		}
	}
}
