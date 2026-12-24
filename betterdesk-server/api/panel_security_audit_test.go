package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/unitronix/betterdesk-server/config"
	"github.com/unitronix/betterdesk-server/db"
)

func auditTestServer(t *testing.T, cfg *config.Config) *Server {
	t.Helper()
	database, err := db.OpenSQLite(t.TempDir() + "/audit.sqlite")
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })
	return &Server{cfg: cfg, db: database}
}

func runSecurityOverview(t *testing.T, s *Server, req *http.Request) map[string]any {
	t.Helper()
	rec := httptest.NewRecorder()
	s.handlePanelSecurityOverview(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	return body
}

func tlsCheck(t *testing.T, body map[string]any) map[string]any {
	t.Helper()
	checks, _ := body["checks"].([]any)
	for _, raw := range checks {
		check, _ := raw.(map[string]any)
		if check["id"] == "tls_api" {
			measured, _ := check["measured"].(map[string]any)
			return map[string]any{"pass": check["pass"], "measured": measured}
		}
	}
	t.Fatalf("tls_api check missing: %#v", body)
	return nil
}

func TestSecurityOverviewTLSLocalCertificate(t *testing.T) {
	s := auditTestServer(t, &config.Config{TLSCertFile: "/etc/cert.pem", TLSKeyFile: "/etc/key.pem", APIPort: 21114})
	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:21114/api/panel/security-audit/overview", nil)
	req.RemoteAddr = "203.0.113.10:50000"
	body := runSecurityOverview(t, s, req)
	check := tlsCheck(t, body)
	if check["pass"] != true {
		t.Fatalf("tls check should pass with local cert: %#v", check)
	}
	measured := check["measured"].(map[string]any)
	if measured["local"] != true {
		t.Fatalf("measured.local = false: %#v", measured)
	}
}

func TestSecurityOverviewTLSTrustedProxy(t *testing.T) {
	proxies, err := config.ParseTrustedProxies("127.0.0.1/32")
	if err != nil {
		t.Fatalf("parse proxies: %v", err)
	}
	s := auditTestServer(t, &config.Config{
		TrustProxy:     true,
		TrustedProxies: proxies,
		APIPort:        21114,
	})

	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:21114/api/panel/security-audit/overview", nil)
	req.RemoteAddr = "127.0.0.1:50000"
	req.Header.Set("X-Forwarded-Proto", "https, http")
	body := runSecurityOverview(t, s, req)
	check := tlsCheck(t, body)
	if check["pass"] != true {
		t.Fatalf("trusted proxy HTTPS should pass: %#v", check)
	}
	measured := check["measured"].(map[string]any)
	if measured["proxy"] != true {
		t.Fatalf("measured.proxy = false: %#v", measured)
	}
	if body["tls"].(map[string]any)["api"] != true {
		t.Fatalf("tls.api should be true: %#v", body["tls"])
	}

	// A spoofed header from an untrusted address must not satisfy the check.
	untrusted := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:21114/api/panel/security-audit/overview", nil)
	untrusted.RemoteAddr = "203.0.113.20:50000"
	untrusted.Header.Set("X-Forwarded-Proto", "https")
	untrustedCheck := tlsCheck(t, runSecurityOverview(t, s, untrusted))
	if untrustedCheck["pass"] != false {
		t.Fatalf("untrusted proxy header must not pass: %#v", untrustedCheck)
	}
}

func TestSecurityOverviewTLSPublicAPIURL(t *testing.T) {
	s := auditTestServer(t, &config.Config{PublicAPIURL: "https://desk.example.com", APIPort: 21114})
	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:21114/api/panel/security-audit/overview", nil)
	req.RemoteAddr = "203.0.113.30:50000"
	check := tlsCheck(t, runSecurityOverview(t, s, req))
	if check["pass"] != true || check["measured"].(map[string]any)["public"] != true {
		t.Fatalf("PUBLIC_API_URL https should pass: %#v", check)
	}

	plain := auditTestServer(t, &config.Config{APIPort: 21114})
	plainReq := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:21114/api/panel/security-audit/overview", nil)
	plainReq.RemoteAddr = "203.0.113.30:50000"
	if tlsCheck(t, runSecurityOverview(t, plain, plainReq))["pass"] != false {
		t.Fatal("plain HTTP without proxy/public TLS must fail the audit check")
	}
}

func TestPublicAPIURLPrefersConfiguredValue(t *testing.T) {
	s := &Server{cfg: &config.Config{
		PublicAPIURL: "https://api.example.com/",
		APIPort:      21114,
	}}
	r := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:21114/api/panel/keys", nil)
	if got := s.publicAPIURL(r); got != "https://api.example.com" {
		t.Fatalf("publicAPIURL = %q", got)
	}

	direct := &Server{cfg: &config.Config{APIPort: 21114}}
	directReq := httptest.NewRequest(http.MethodGet, "http://desk.example.com:21114/api/panel/keys", nil)
	directReq.Host = "desk.example.com:21114"
	if got := direct.publicAPIURL(directReq); got != "http://desk.example.com:21114" {
		t.Fatalf("direct publicAPIURL = %q, want direct :21114 behavior", got)
	}
}

func TestPublicHostHonorsPublicEndpoints(t *testing.T) {
	s := &Server{cfg: &config.Config{PublicServerID: "desk.example.com"}}
	r := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:21114/", nil)
	r.Host = "127.0.0.1:21114"
	if got := s.publicHost(r); got != "desk.example.com" {
		t.Fatalf("publicHost = %q", got)
	}

	panel := &Server{cfg: &config.Config{PanelPublicHost: "console.example.com"}}
	if got := panel.publicHost(r); got != "console.example.com" {
		t.Fatalf("panel publicHost = %q", got)
	}
}
