package api

// routes_openapi.go renders the route manifest as an OpenAPI 3.1 document.
//
// Nothing embeds it and nothing serves it: the binary deliberately does not publish its own
// manifest, and a spec that only CI reads cannot drift into a description of a surface that
// no longer exists. BuildOpenAPI is a function rather than a test helper so the document can
// later be produced from a running server (E1) without going through a test binary.
//
// What the manifest knows, the document says: method, path, path parameters, auth class,
// audience and the guard that gates the route. What it does not know — request and response
// bodies — is left out rather than invented, which is why every operation answers "default".

import (
	"strings"

	"github.com/unitronix/betterdesk-server/routereg"
)

// BuildOpenAPI returns the document as plain maps so key order comes from encoding/json,
// which sorts them: the same surface always serialises to the same bytes.
func BuildOpenAPI(version string, entries []routereg.Entry) map[string]any {
	paths := map[string]any{}
	methodAgnostic := []map[string]any{}

	for _, e := range entries {
		op := map[string]any{
			"operationId":           operationID(e),
			"tags":                  []string{openAPITag(e.Path)},
			"security":              securityFor(e.Class),
			"x-betterdesk-class":    string(e.Class),
			"x-betterdesk-audience": string(e.Audience),
			"x-betterdesk-guard":    e.Guard,
			"responses": map[string]any{
				"default": map[string]any{
					"description": "The E0 seed documents the surface, its class and its guard; payload shapes are not derived from the manifest.",
				},
			},
		}
		if params := pathParameters(e.Path); len(params) > 0 {
			op["parameters"] = params
		}

		// A pattern with no method is a route ServeMux matches on path alone. Naming a
		// method for it here would publish a surface the server does not have, so it is
		// listed as what it is instead.
		if e.Method == "" {
			methodAgnostic = append(methodAgnostic, map[string]any{
				"pattern":  e.Pattern,
				"class":    string(e.Class),
				"audience": string(e.Audience),
				"guard":    e.Guard,
			})
			continue
		}

		path, ok := paths[e.Path].(map[string]any)
		if !ok {
			path = map[string]any{}
			paths[e.Path] = path
		}
		path[strings.ToLower(e.Method)] = op
	}

	return map[string]any{
		"openapi": "3.1.0",
		"info": map[string]any{
			"title":   "BetterDesk API",
			"version": version,
			"description": "Generated from the route registry, so it describes what the server actually mounts. " +
				"x-betterdesk-guard is the authoritative gate for an operation; the security field names the " +
				"credential transports authenticateRequest accepts for that class, not the permission checked " +
				"afterwards. Deployed RustDesk and BetterDesk clients and MeshAgents are pinned by CI " +
				"(testdata/client_compat_routes.golden.txt, testdata/mesh_agent_routes.golden.txt): a rename here " +
				"means a compatibility alias, not an update.",
		},
		"paths":                        paths,
		"components":                   map[string]any{"securitySchemes": securitySchemes()},
		"x-betterdesk-route-count":     len(entries),
		"x-betterdesk-method-agnostic": methodAgnostic,
	}
}

// operationID is stable and unique because the manifest test proves (Method, Path) is unique.
func operationID(e routereg.Entry) string {
	var b strings.Builder
	b.WriteString(strings.ToLower(e.Method))
	b.WriteByte('_')
	for _, r := range e.Path {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
		case r >= 'A' && r <= 'Z':
			b.WriteRune(r + ('a' - 'A'))
		case r == '{':
			b.WriteByte('_')
		case r == '}':
			// the closing brace repeats what the opening one already separated
		default:
			b.WriteByte('_')
		}
	}
	return strings.Trim(strings.ReplaceAll(b.String(), "__", "_"), "_")
}

// openAPITag groups by the second path segment: /api/panel/... is the console, /api/keys/...
// is keys. Root-level paths keep their own name so the agent surface is not filed under API.
func openAPITag(path string) string {
	segs := strings.Split(strings.Trim(path, "/"), "/")
	if len(segs) >= 2 && segs[0] == "api" {
		return segs[1]
	}
	if segs[0] == "" {
		return "root"
	}
	return segs[0]
}

// pathParameters reads the placeholders out of the ServeMux pattern. It is a fact about the
// route, not a guess about the handler.
func pathParameters(path string) []map[string]any {
	var out []map[string]any
	for len(path) > 0 {
		i := strings.IndexByte(path, '{')
		if i < 0 {
			break
		}
		path = path[i+1:]
		j := strings.IndexByte(path, '}')
		if j < 0 {
			break
		}
		out = append(out, map[string]any{
			"name":     path[:j],
			"in":       "path",
			"required": true,
			"schema":   map[string]any{"type": "string"},
		})
		path = path[j+1:]
	}
	return out
}

// securityFor names the credentials authenticateRequest will accept for a route of this
// class. It is the same order for every route because the middleware does not branch on the
// route class: the guard, applied after authentication, is what differs.
func securityFor(class routereg.AuthClass) []map[string][]string {
	switch class {
	case routereg.ClassPublic:
		// Empty, not absent: the public path table is cross-checked against this class, so
		// "no credential" is an asserted fact rather than an omission.
		return []map[string][]string{}
	case routereg.ClassClient:
		return []map[string][]string{{"clientCredential": {}}}
	case routereg.ClassPanel, routereg.ClassAdmin:
		return []map[string][]string{
			{"operatorCredential": {}},
			{"apiKey": {}},
			{"consoleSession": {}},
		}
	default:
		return []map[string][]string{{"clientCredential": {}}, {"apiKey": {}}}
	}
}

func securitySchemes() map[string]any {
	return map[string]any{
		"operatorCredential": map[string]any{
			"type":        "http",
			"scheme":      "bearer",
			"description": "JWT for a console account. A 2FA-pending token is not accepted.",
		},
		"clientCredential": map[string]any{
			"type":        "http",
			"scheme":      "bearer",
			"description": "Opaque RustDesk or BetterDesk client/agent session token.",
		},
		"apiKey": map[string]any{
			"type":   "apiKey",
			"in":     "header",
			"name":   "X-API-Key",
			"format": "string",
			"description": "Hashed at rest, scoped to a role. Never accepted as a query parameter: " +
				"the transport would leak keys into access logs and proxies (BD-2026-005).",
		},
		"consoleSession": map[string]any{
			"type": "apiKey",
			"in":   "cookie",
			"name": "bd_console_session",
			"description": "The Go-hosted console session. Mutating requests must also present the paired " +
				"bd_console_csrf token, and a request that fails that check is rejected before the handler runs.",
		},
	}
}
