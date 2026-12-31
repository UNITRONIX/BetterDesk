package web

import (
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

// rdPageLimiter is the browser client page limiter, mirroring the Node console's
// rdClientPageLimiter: RDCLIENT_PAGE_RATE_LIMIT_MAX requests per client IP per
// minute (default 120) across /remote, /remote/login, /remote/guest and the
// viewer aliases. It protects page renders, not API calls.
type rdPageLimiter struct {
	mu      sync.Mutex
	limit   int
	window  time.Duration
	entries map[string]*ipWindow
	swept   time.Time
}

type ipWindow struct {
	count int
	reset time.Time
}

func newRDClientPageLimiter() *rdPageLimiter {
	return newPageLimiter("RDCLIENT_PAGE_RATE_LIMIT_MAX", 120)
}

// newFileAccessLimiter mirrors the Node console's fileAccessLimiter for the
// public /downloads routes (FILE_ACCESS_RATE_LIMIT_MAX per IP per minute).
func newFileAccessLimiter() *rdPageLimiter {
	return newPageLimiter("FILE_ACCESS_RATE_LIMIT_MAX", 120)
}

func newPageLimiter(envName string, defaultLimit int) *rdPageLimiter {
	limit := defaultLimit
	if raw := strings.TrimSpace(os.Getenv(envName)); raw != "" {
		if parsed, err := strconv.Atoi(raw); err == nil && parsed > 0 {
			limit = parsed
		}
	}
	return &rdPageLimiter{limit: limit, window: time.Minute, entries: map[string]*ipWindow{}}
}

// allow records one request for ip and reports whether it fits the window.
func (l *rdPageLimiter) allow(ip string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	// Expired entries are removed opportunistically; the map would otherwise
	// grow with every address that ever loaded the viewer.
	if now.Sub(l.swept) >= l.window {
		for key, entry := range l.entries {
			if !entry.reset.After(now) {
				delete(l.entries, key)
			}
		}
		l.swept = now
	}
	entry, ok := l.entries[ip]
	if !ok || !entry.reset.After(now) {
		l.entries[ip] = &ipWindow{count: 1, reset: now.Add(l.window)}
		return true
	}
	entry.count++
	return entry.count <= l.limit
}

// remotePagePath reports whether the request targets one of the rate-limited
// browser client pages. /remote-dashboard is excluded because Node never
// limited its permanent redirect.
func remotePagePath(path string) bool {
	switch path {
	case "/remote", "/remote/", "/remote/login", "/remote/login/", "/remote/guest", "/remote/guest/":
		return true
	}
	if strings.HasPrefix(path, "/remote/") || strings.HasPrefix(path, "/remote-cdap/") ||
		strings.HasPrefix(path, "/remote-desktop/") {
		return true
	}
	return false
}

// clientIP mirrors Express's req.ip under the console's default trust proxy
// setting: the socket peer unless TRUST_PROXY says a proxy is in front.
func clientIP(r *http.Request) string {
	if trustProxyEnabled() {
		if forwarded := r.Header.Get("X-Forwarded-For"); forwarded != "" {
			first := strings.TrimSpace(strings.Split(forwarded, ",")[0])
			if first != "" {
				return first
			}
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func trustProxyEnabled() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("TRUST_PROXY"))) {
	case "", "0", "false", "off", "no":
		return false
	}
	return true
}

// writeRateLimited answers like the Node limiter: status 429 with the JSON
// message the page scripts already tolerate.
func writeRateLimited(w http.ResponseWriter) {
	writeRateLimitedMessage(w, "Too many remote page requests. Please slow down.")
}

func writeRateLimitedMessage(w http.ResponseWriter, message string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusTooManyRequests)
	_, _ = w.Write([]byte(`{"success":false,"error":"` + message + `"}`))
}
