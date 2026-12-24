package api

import (
	"net/http"
	"runtime/debug"
	"strings"
	"time"

	"github.com/unitronix/betterdesk-server/audit"
	"github.com/unitronix/betterdesk-server/auth"
	"github.com/unitronix/betterdesk-server/routereg"
)

// Security-audit panel endpoints. The Node console computed these in its own
// route file; the Go console reads the same server state directly so the
// numbers cannot drift from the audit RBAC boundary.

func (s *Server) registerPanelSecurityAuditRoutes(rs *routereg.Set) {
	guard := func(handler http.HandlerFunc) http.HandlerFunc {
		return s.requirePermission(auth.PermAuditView, handler)
	}
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/panel/security-audit/overview", "perm:audit.view", guard(s.handlePanelSecurityOverview))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/panel/security-audit/hardening", "perm:audit.view", guard(s.handlePanelSecurityHardening))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/panel/security-audit/vulnerabilities", "perm:audit.view", guard(s.handlePanelSecurityVulnerabilities))
}

func (s *Server) handlePanelSecurityOverview(w http.ResponseWriter, r *http.Request) {
	failedLogins := 0
	configChanges := 0
	auditReachable := s.auditLog != nil
	if auditReachable {
		since := time.Now().Add(-24 * time.Hour)
		for _, event := range s.auditLog.Recent(500) {
			switch event.Action {
			case audit.ActionAuthLoginFailed:
				if event.Timestamp.After(since) {
					failedLogins++
				}
			case audit.ActionConfigChanged:
				configChanges++
			}
		}
	}

	bans := 0
	if s.blocklist != nil {
		bans = int(s.blocklist.Count())
	}

	keys, err := s.db.ListAPIKeys()
	if err != nil {
		keys = nil
	}
	oldKeys := 0
	now := time.Now()
	for _, key := range keys {
		if created, ok := parseAuditTimestamp(key.CreatedAt); ok && now.Sub(created) > 90*24*time.Hour {
			oldKeys++
		}
	}

	localTLS := s.cfg != nil && s.cfg.TLSCertFile != "" && s.cfg.TLSKeyFile != ""
	proxyTLS := r.TLS != nil
	if !proxyTLS && s.cfg != nil && s.cfg.ShouldHonorForwardedHeaders(r.RemoteAddr) {
		proto := firstHeaderValue(strings.TrimSpace(r.Header.Get("X-Forwarded-Proto")))
		proxyTLS = strings.EqualFold(proto, "https")
	}
	publicTLS := s.cfg != nil && strings.HasPrefix(strings.ToLower(strings.TrimSpace(s.cfg.PublicAPIURL)), "https://")
	tlsEnabled := localTLS || proxyTLS || publicTLS
	wss := tlsEnabled

	const loginThreshold = 10
	checks := []map[string]any{
		{"id": "tls_api", "pass": tlsEnabled, "measured": map[string]any{
			"enabled": tlsEnabled, "local": localTLS, "proxy": proxyTLS, "public": publicTLS,
		}},
		{"id": "api_key_age", "pass": oldKeys == 0, "measured": map[string]any{
			"old_keys": oldKeys, "total_keys": len(keys), "threshold_days": 90,
		}},
		{"id": "failed_logins", "pass": failedLogins < loginThreshold, "measured": map[string]any{
			"count": failedLogins, "threshold": loginThreshold, "window_hours": 24,
		}},
		{"id": "no_bans", "pass": bans == 0, "measured": map[string]any{"count": bans}},
		{"id": "audit_log", "pass": auditReachable, "measured": map[string]any{"reachable": auditReachable}},
		{"id": "blocklist", "pass": s.blocklist != nil, "measured": map[string]any{"reachable": s.blocklist != nil}},
	}

	score := 100
	if failedLogins > 20 {
		score -= 15
	} else if failedLogins > 5 {
		score -= 5
	}
	if bans > 0 {
		score -= 10
	}
	if oldKeys > 0 {
		score -= 10
	}
	if !tlsEnabled {
		score -= 10
	}
	if score < 0 {
		score = 0
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"score":  score,
		"checks": checks,
		"stats": map[string]any{
			"failed_logins": failedLogins, "bans": bans, "config_changes": configChanges,
			"api_keys": len(keys), "old_keys": oldKeys,
		},
		// Signal/relay TLS is not tracked by this endpoint; report it as
		// unknown instead of showing a false "disabled" state.
		"tls": map[string]any{"signal": nil, "relay": nil, "api": tlsEnabled, "wss": wss},
	})
}

func (s *Server) handlePanelSecurityHardening(w http.ResponseWriter, _ *http.Request) {
	priorities := []map[string]any{
		{"id": "mutual_tls", "name": "Mutual TLS Console ↔ Go Server", "category": "network", "severity": "high", "implemented": false, "description": "Replace plain HTTP localhost with mutual TLS authentication between web console and Go server."},
		{"id": "api_key_rotation", "name": "API Key Auto-Rotation", "category": "auth", "severity": "high", "implemented": false, "description": "Automatically rotate API keys every 30 days with a grace period for old keys."},
		{"id": "audit_tamper", "name": "Audit Log Tamper Detection", "category": "audit", "severity": "medium", "implemented": false, "description": "HMAC chain where each audit entry signs the previous — detects log tampering."},
		{"id": "session_timeout", "name": "Panel Idle and Absolute Session Timeout", "category": "auth", "severity": "medium", "implemented": true, "description": "Server-enforced idle timeout and absolute max age for console sessions."},
		{"id": "single_session", "name": "Concurrent Panel Session Limit per Account", "category": "auth", "severity": "high", "implemented": browserSessionMaxPerUser > 0, "description": "A new console login ends the least recently active sessions beyond the per-account cap and records IP/User-Agent for audit."},
		{"id": "ip_allowlist", "name": "IP Allowlisting", "category": "network", "severity": "medium", "implemented": false, "description": "Restrict console and API access to specific IP ranges per organization."},
		{"id": "cert_pinning", "name": "Certificate Pinning", "category": "network", "severity": "low", "implemented": false, "description": "Pin TLS certificates in desktop client to prevent MITM attacks."},
		{"id": "mem_safe_creds", "name": "Memory-Safe Credential Handling", "category": "crypto", "severity": "medium", "implemented": false, "description": "Zeroize secrets in memory after use to prevent memory dump attacks."},
		{"id": "csp_headers", "name": "CSP Headers Hardening", "category": "web", "severity": "high", "implemented": true, "description": "Content Security Policy headers to prevent XSS and code injection."},
		{"id": "rate_limit_review", "name": "Rate Limiting Review", "category": "network", "severity": "medium", "implemented": true, "description": "Review and enforce rate limiting on all public-facing endpoints."},
		{"id": "docker_scan", "name": "Docker Image Scanning", "category": "infra", "severity": "medium", "implemented": false, "description": "Automated vulnerability scanning of Docker images using Trivy in CI/CD pipeline."},
	}
	writeJSON(w, http.StatusOK, map[string]any{"priorities": priorities})
}

func (s *Server) handlePanelSecurityVulnerabilities(w http.ResponseWriter, _ *http.Request) {
	goDeps := 0
	if info, ok := debug.ReadBuildInfo(); ok {
		goDeps = len(info.Deps)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		// Scans run in CI (govulncheck / npm audit); the live server does not
		// execute dependency scanners at request time. An empty list must not
		// be presented as a clean scan.
		"scan_available":  false,
		"counts":          map[string]int{"critical": 0, "high": 0, "medium": 0, "low": 0, "total": 0},
		"vulnerabilities": []any{},
		"dependencies": map[string]any{
			"go":     map[string]any{"total": goDeps, "vulnerable": 0, "items": []any{}},
			"nodejs": map[string]any{"total": 0, "vulnerable": 0, "items": []any{}},
		},
		"last_scan": nil,
	})
}

func firstHeaderValue(raw string) string {
	if i := strings.IndexByte(raw, ','); i >= 0 {
		raw = raw[:i]
	}
	return raw
}

func parseAuditTimestamp(raw string) (time.Time, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Time{}, false
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02 15:04:05.999999999-07:00", "2006-01-02 15:04:05"} {
		if parsed, err := time.Parse(layout, raw); err == nil {
			return parsed, true
		}
	}
	return time.Time{}, false
}
