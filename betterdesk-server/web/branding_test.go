package web

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func brandingTestHandler(t *testing.T, branding BrandingFunc) http.Handler {
	t.Helper()
	identity := func(*http.Request) (*Viewer, bool) { return testViewer(), true }
	return brandingTestHandlerAs(t, branding, identity)
}

func loginBrandingTestHandler(t *testing.T, branding BrandingFunc) http.Handler {
	t.Helper()
	anonymous := func(*http.Request) (*Viewer, bool) { return nil, false }
	return brandingTestHandlerAs(t, branding, anonymous)
}

func brandingTestHandlerAs(t *testing.T, branding BrandingFunc, identity IdentityFunc) http.Handler {
	t.Helper()
	renderer, err := New(Options{ProductVersion: "9.9.9", AppName: "BetterDesk"})
	if err != nil {
		t.Fatalf("New renderer: %v", err)
	}
	return NewHandler(http.NotFoundHandler(), nil, renderer, HandlerOptions{
		Identity: identity,
		Branding: branding,
	})
}

// TestConsoleBrandingRenders proves the operator branding reaches the shell,
// the login page and the logo URL, and that the logo response is cacheable.
func TestConsoleBrandingRenders(t *testing.T) {
	branding := ConsoleBranding{
		Revision:     "77",
		Accent:       "#123456",
		Sidebar:      "#0a0b0c",
		PoweredBy:    "Powered by ACME",
		LoginTagline: "Managed by ACME IT",
		LoginFooter:  "ACME internal use only",
		LogoMime:     "image/png",
		LogoBytes:    []byte("logo-bytes"),
	}
	handler := brandingTestHandler(t, func() ConsoleBranding { return branding })

	// The authenticated shell gets the colour overrides, the logo and the
	// attribution line.
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("shell status = %d", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{
		":root{--accent-blue:#123456",
		"--ux35-sidebar-bg:#0a0b0c",
		`src="/branding/console-logo?v=77"`,
		"Powered by ACME",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("shell is missing %q", want)
		}
	}

	// The login page carries the tagline, footer and the same overrides.
	loginHandler := loginBrandingTestHandler(t, func() ConsoleBranding { return branding })
	rec = httptest.NewRecorder()
	loginHandler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/login", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("login status = %d", rec.Code)
	}
	login := rec.Body.String()
	for _, want := range []string{
		"--accent-blue:#123456",
		`src="/branding/console-logo?v=77"`,
		"Managed by ACME IT",
		"ACME internal use only",
	} {
		if !strings.Contains(login, want) {
			t.Fatalf("login is missing %q", want)
		}
	}

	// The logo route serves the stored bytes and answers conditional requests.
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/branding/console-logo", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("logo status = %d", rec.Code)
	}
	if got := rec.Header().Get("Content-Type"); got != "image/png" {
		t.Errorf("logo content type = %q", got)
	}
	if rec.Body.String() != "logo-bytes" {
		t.Errorf("logo body = %q", rec.Body.String())
	}
	etag := rec.Header().Get("ETag")
	if etag == "" {
		t.Fatal("logo response has no ETag")
	}
	req := httptest.NewRequest(http.MethodGet, "/branding/console-logo", nil)
	req.Header.Set("If-None-Match", etag)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotModified {
		t.Errorf("conditional logo status = %d, want 304", rec.Code)
	}
}

// TestConsoleBrandingUnsetRendersShippedTheme keeps the stock look intact when
// no branding is configured.
func TestConsoleBrandingUnsetRendersShippedTheme(t *testing.T) {
	handler := loginBrandingTestHandler(t, nil)

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/login", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("login status = %d", rec.Code)
	}
	body := rec.Body.String()
	if strings.Contains(body, ":root{--accent-blue") {
		t.Error("unset branding still injected a style block")
	}
	if strings.Contains(body, "/branding/console-logo") {
		t.Error("unset branding still referenced a logo")
	}

	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/branding/console-logo", nil))
	if rec.Code != http.StatusNotFound {
		t.Errorf("logo without branding status = %d, want 404", rec.Code)
	}
}

// TestBrandingStyleRejectsNonHex guards the style block against unexpected
// database content even though writes validate colours.
func TestBrandingStyleRejectsNonHex(t *testing.T) {
	page := &PageData{Branding: ConsoleBranding{
		Accent:  "red;}</style><script>alert(1)</script>",
		Topbar:  "#abc",
		Sidebar: "#12345",
	}}
	css := string(page.BrandingStyle())
	if strings.Contains(css, "script") || strings.Contains(css, "red") {
		t.Fatalf("style block leaked unvalidated colour: %q", css)
	}
	if css != ":root{--ux35-topbar-bg:#abc}" {
		t.Fatalf("style block = %q", css)
	}
}
