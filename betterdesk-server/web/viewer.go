package web

import "net/http"

// ConsoleNotice is the one-time console banner shown until the signed-in
// account acknowledges it. The API package decides whether it is active.
type ConsoleNotice struct {
	Key       string
	TitleKey  string
	BodyKey   string
	ActionKey string
	Href      string
}

// Viewer is the signed-in console operator as seen by the page layer. The
// identity callback is supplied by the API package, which owns the session
// store and the effective permission set.
type Viewer struct {
	Username      string
	Role          string
	Permissions   map[string]bool
	SectionRead   map[string]string
	SectionAccess map[string]int

	// HiddenPages holds panel page paths hidden from this account's sidebar.
	// Hiding is presentation-only: direct URLs and permissions are unchanged.
	HiddenPages map[string]bool
	// UnconfiguredPages holds panel page paths whose feature has a solid
	// server-side signal that nothing is configured. Unknown stays unmarked.
	UnconfiguredPages map[string]bool
	// Notice is the active one-time banner for this account, if any.
	Notice *ConsoleNotice
	// FirstStart drives the dashboard onboarding card and the auto-open trigger
	// for the first-start wizard. Nil when the viewer cannot open settings.
	FirstStart *FirstStartState
}

// FirstStartState is the per-account view of the first-start onboarding state:
// completion is per instance, the snooze flag is per account.
type FirstStartState struct {
	Visible   bool `json:"visible"`
	Fresh     bool `json:"fresh"`
	Completed bool `json:"completed"`
	Snoozed   bool `json:"snoozed"`
	AutoOpen  bool `json:"auto_open"`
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
