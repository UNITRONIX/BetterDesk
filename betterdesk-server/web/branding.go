package web

import (
	"html/template"
	"regexp"
	"strings"
)

// ConsoleBranding is the slim, console-only branding set: the four zone
// colours, three micro-texts and an optional logo. It is deliberately smaller
// than the client branding payload — the settings page edits it through the
// server API and the shell injects it into every rendered page, login included.
type ConsoleBranding struct {
	Revision     string
	Accent       string
	Sidebar      string
	Topbar       string
	Background   string
	PoweredBy    string
	LoginTagline string
	LoginFooter  string
	LogoMime     string
	LogoBytes    []byte
}

// BrandingFunc returns the current console branding. It may be nil when the
// console renders without a backing database (tests, previews).
type BrandingFunc func() ConsoleBranding

// HasLogo reports whether the operator uploaded a logo to serve.
func (b ConsoleBranding) HasLogo() bool { return len(b.LogoBytes) > 0 && b.LogoMime != "" }

var brandingHexColor = regexp.MustCompile(`(?i)^#([0-9a-f]{6}|[0-9a-f]{3})$`)

// style re-validates every colour before it reaches a style block. The values
// come from the database, so only the shape is trusted, never the input.
func (b ConsoleBranding) style() template.CSS {
	var decls []string
	add := func(name, value string) {
		if value != "" && brandingHexColor.MatchString(value) {
			decls = append(decls, name+":"+value)
		}
	}
	add("--accent-blue", b.Accent)
	add("--ux35-sidebar-bg", b.Sidebar)
	add("--ux35-topbar-bg", b.Topbar)
	add("--ux35-bg", b.Background)
	if len(decls) == 0 {
		return ""
	}
	return template.CSS(":root{" + strings.Join(decls, ";") + "}")
}

// BrandingStyle returns the :root overrides for the colours that are set; it
// renders nothing while the deployment keeps the shipped theme.
func (d *PageData) BrandingStyle() template.CSS { return d.Branding.style() }
