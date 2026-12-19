package clientpanel

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/unitronix/betterdesk-server/db"
)

func TestCompanyDownloadPageAndFiles(t *testing.T) {
	database := newTestDatabase(t)
	const (
		tokenAcme   = "acme-download-token-0123456789abcdef"
		tokenGlobex = "globex-download-token-0123456789abcdef"
	)
	acme, err := database.GetCompanyGroupBySlug("acme")
	if err != nil {
		t.Fatal(err)
	}
	acme.Name, acme.SeatLimit = "Acme Ltd", 4
	if err := database.UpdateCompanyGroup(acme); err != nil {
		t.Fatal(err)
	}
	if err := database.SetCompanyGroupToken(acme.GUID, db.HashCompanyGroupToken(tokenAcme)); err != nil {
		t.Fatal(err)
	}
	globex := &db.CompanyGroup{Slug: "globex", Name: "Globex Secret Corp", SeatLimit: 4}
	if err := database.CreateCompanyGroup(globex, db.HashCompanyGroupToken(tokenGlobex)); err != nil {
		t.Fatal(err)
	}

	root := t.TempDir()
	dir := filepath.Join(root, "downloads")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	payload := []byte("generic installer bytes - no company secrets")
	if err := os.WriteFile(filepath.Join(dir, "betterdesk-setup.exe"), payload, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".secret"), []byte("hidden"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "nested"), 0o755); err != nil {
		t.Fatal(err)
	}
	outsideSecret := []byte("outside secret")
	if err := os.WriteFile(filepath.Join(root, "outside.txt"), outsideSecret, 0o644); err != nil {
		t.Fatal(err)
	}

	server := newTestServer(t, database, "acme", func(opts *Options) {
		opts.Companies = database
		opts.DownloadDir = dir
		opts.APIURL = "https://api.example.test"
	})

	page := doRequest(t, server, http.MethodGet, "/company/acme/download/"+tokenAcme, "", nil, "", nil)
	if page.Code != http.StatusOK {
		t.Fatalf("download page status = %d body=%s", page.Code, page.Body.String())
	}
	html := page.Body.String()
	for _, want := range []string{
		"Acme Ltd",
		"betterdesk-setup.exe",
		"/company/acme/download/" + tokenAcme + "/file/betterdesk-setup.exe",
		"betterdesk://enroll?company_token=" + tokenAcme,
		"server=https%3A%2F%2Fapi.example.test"} {
		if !strings.Contains(html, want) {
			t.Errorf("download page missing %q", want)
		}
	}
	for _, forbidden := range []string{"Globex", "Secret Corp", tokenGlobex, ".secret", "nested", "token_hash"} {
		if strings.Contains(html, forbidden) {
			t.Errorf("download page leaked %q", forbidden)
		}
	}
	if page.Header().Get("X-Robots-Tag") != "noindex, nofollow" {
		t.Errorf("X-Robots-Tag = %q", page.Header().Get("X-Robots-Tag"))
	}
	if !strings.Contains(page.Header().Get("Content-Security-Policy"), "default-src 'self'") {
		t.Errorf("CSP header missing: %q", page.Header().Get("Content-Security-Policy"))
	}
	if strings.Contains(html, "<script") || strings.Contains(html, "style=") {
		t.Errorf("download page must not use inline script/style under CSP: %s", html)
	}

	file := doRequest(t, server, http.MethodGet, "/company/acme/download/"+tokenAcme+"/file/betterdesk-setup.exe", "", nil, "", nil)
	if file.Code != http.StatusOK || string(file.Body.Bytes()) != string(payload) {
		t.Fatalf("file download = %d body=%q", file.Code, file.Body.String())
	}
	if file.Header().Get("Content-Type") != "application/octet-stream" {
		t.Errorf("file content type = %q", file.Header().Get("Content-Type"))
	}
	if disposition := file.Header().Get("Content-Disposition"); !strings.Contains(disposition, "attachment") || !strings.Contains(disposition, "betterdesk-setup.exe") {
		t.Errorf("content disposition = %q", disposition)
	}
	if file.Header().Get("X-Robots-Tag") != "noindex, nofollow" {
		t.Errorf("file X-Robots-Tag = %q", file.Header().Get("X-Robots-Tag"))
	}

	for _, target := range []string{
		"/company/acme/download/" + tokenAcme + "/file/.secret",
		"/company/acme/download/" + tokenAcme + "/file/nested",
		"/company/acme/download/" + tokenAcme + "/file/..%2Foutside.txt",
		"/company/acme/download/" + tokenAcme + "/file/%2e%2e%2foutside.txt",
	} {
		res := doRequest(t, server, http.MethodGet, target, "", nil, "", nil)
		if res.Code == http.StatusOK {
			t.Fatalf("unsafe file path %q returned 200", target)
		}
		if strings.Contains(res.Body.String(), "outside secret") || strings.Contains(res.Body.String(), "hidden") {
			t.Fatalf("unsafe file path %q leaked file content", target)
		}
	}

	// Invalid, wrong-company and revoked links all return the exact same 404.
	notFoundBodies := []string{}
	targets := []string{
		"/company/acme/download/" + strings.Repeat("z", 40),
		"/company/globex/download/" + tokenAcme,
	}
	// Revoke Acme's token; the former valid link must now be indistinguishable.
	if err := database.SetCompanyGroupToken(acme.GUID, ""); err != nil {
		t.Fatal(err)
	}
	targets = append(targets, "/company/acme/download/"+tokenAcme)
	for _, target := range targets {
		res := doRequest(t, server, http.MethodGet, target, "", nil, "", nil)
		if res.Code != http.StatusNotFound {
			t.Fatalf("%s status = %d, want 404", target, res.Code)
		}
		body := res.Body.String()
		if strings.Contains(body, "Acme") || strings.Contains(body, "Globex") {
			t.Fatalf("%s leaked a company name: %q", target, body)
		}
		notFoundBodies = append(notFoundBodies, body)
	}
	for _, body := range notFoundBodies[1:] {
		if body != notFoundBodies[0] {
			t.Fatalf("not-found responses differ: %q vs %q", notFoundBodies[0], body)
		}
	}

	// Revoked token cannot download files either.
	res := doRequest(t, server, http.MethodGet, "/company/acme/download/"+tokenAcme+"/file/betterdesk-setup.exe", "", nil, "", nil)
	if res.Code != http.StatusNotFound || strings.Contains(res.Body.String(), "installer bytes") {
		t.Fatalf("revoked file download = %d body=%q", res.Code, res.Body.String())
	}
}

func TestCompanyDownloadDisabledWithoutCompanyStore(t *testing.T) {
	database := newTestDatabase(t)
	server := newTestServer(t, database, "acme")
	res := doRequest(t, server, http.MethodGet, "/company/acme/download/acme-download-token-0123456789abcdef", "", nil, "", nil)
	if res.Code != http.StatusNotFound {
		t.Fatalf("download page without company store status = %d, want 404", res.Code)
	}
}
