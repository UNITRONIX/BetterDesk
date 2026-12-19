package web

import "net/http"

// Viewer is the signed-in console operator as seen by the page layer. The
// identity callback is supplied by the API package, which owns the session
// store and the effective permission set.
type Viewer struct {
	Username      string
	Role          string
	Permissions   map[string]bool
	SectionRead   map[string]string
	SectionAccess map[string]int
}

// Has reports whether the effective permission set contains perm.
func (v *Viewer) Has(perm string) bool {
	if v == nil || perm == "" {
		return false
	}
	return v.Permissions[perm]
}

// HasSection reports whether the viewer may open a panel section. Section read
// permissions come from the Go catalog, so the page layer never keeps its own
// copy of the RBAC vocabulary.
func (v *Viewer) HasSection(key string) bool {
	if v == nil {
		return false
	}
	if v.SectionAccess != nil {
		return v.SectionAccess[key] > 0
	}
	perm, ok := v.SectionRead[key]
	if !ok {
		return false
	}
	return perm == "" || v.Permissions[perm]
}

// IdentityFunc resolves the browser session for a page request.
type IdentityFunc func(*http.Request) (*Viewer, bool)
