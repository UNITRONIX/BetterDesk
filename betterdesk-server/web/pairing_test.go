package web

import (
	"html"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func pairingTestHandler(t *testing.T, opts HandlerOptions) http.Handler {
	t.Helper()
	renderer, err := New(Options{ProductVersion: "9.9.9", AppName: "BetterDesk"})
	if err != nil {
		t.Fatalf("New renderer: %v", err)
	}
	opts.Identity = func(*http.Request) (*Viewer, bool) { return testViewer(), true }
	return NewHandler(http.NotFoundHandler(), nil, renderer, opts)
}

func TestPairingPageAlwaysShowsBetterRdpGuidance(t *testing.T) {
	handler := pairingTestHandler(t, HandlerOptions{})
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/pairing?lang=en", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{
		`id="pairing-betterrdp-info"`,
		`data-betterrdp-state="disabled"`,
		"BetterRDP integration is disabled",
		"Before you pair",
		"How pairing works",
		"https://github.com/UNITRONIX/BetterRDP",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("pairing body is missing %q", want)
		}
	}
	if strings.Contains(body, `id="pairing-betterrdp-url"`) {
		t.Fatal("disabled integration rendered a host API address")
	}
}

func TestPairingPageShowsBetterRdpAddressWhenEnabled(t *testing.T) {
	handler := pairingTestHandler(t, HandlerOptions{
		BetterRdpEnabled: true,
		PublicAPIURL:     "http://78.31.94.73:21114",
	})
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/pairing?lang=en", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{
		`data-betterrdp-state="enabled"`,
		"BetterRDP integration is enabled on this server.",
		`id="pairing-betterrdp-url">http://78.31.94.73:21114</strong>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("pairing body is missing %q", want)
		}
	}
}

func TestPairingPageDerivesApiAddressAndReportsMisconfiguration(t *testing.T) {
	handler := pairingTestHandler(t, HandlerOptions{BetterRdpEnabled: true, APIPort: 21114})
	req := httptest.NewRequest(http.MethodGet, "/pairing?lang=en", nil)
	req.Host = "desk.example.com:5443"
	req.Header.Set("X-Forwarded-Proto", "https")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, `data-betterrdp-state="enabled"`) ||
		!strings.Contains(body, `id="pairing-betterrdp-url">https://desk.example.com:21114</strong>`) {
		t.Fatalf("derived address missing from pairing page: %s", body)
	}

	noHostHandler := pairingTestHandler(t, HandlerOptions{BetterRdpEnabled: true})
	noHostReq := httptest.NewRequest(http.MethodGet, "/pairing?lang=en", nil)
	noHostReq.Host = ""
	rec = httptest.NewRecorder()
	noHostHandler.ServeHTTP(rec, noHostReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	body = rec.Body.String()
	if !strings.Contains(body, `data-betterrdp-state="misconfigured"`) ||
		!strings.Contains(body, "host API address could not be determined") {
		t.Fatalf("misconfigured state missing from pairing page: %s", body)
	}
	if strings.Contains(body, `id="pairing-betterrdp-url"`) {
		t.Fatal("misconfigured integration rendered a host API address")
	}
}

func TestPairingPageEscapesBetterRdpAddressAndTranslatesPolish(t *testing.T) {
	handler := pairingTestHandler(t, HandlerOptions{
		BetterRdpEnabled: true,
		PublicAPIURL:     `http://x.test/"><script>alert(1)</script>`,
	})
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/pairing?lang=pl", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	body := html.UnescapeString(rec.Body.String())
	if !strings.Contains(body, "Połączenie BetterRDP") || !strings.Contains(body, "Jak przebiega parowanie") {
		t.Fatal("Polish BetterRDP guidance is missing")
	}
	if strings.Contains(rec.Body.String(), `<script>alert(1)</script>`) {
		t.Fatal("BetterRDP API address was rendered without escaping")
	}
	if !strings.Contains(rec.Body.String(), "&lt;script&gt;alert(1)&lt;/script&gt;") {
		t.Fatal("escaped BetterRDP API address is missing")
	}
}
