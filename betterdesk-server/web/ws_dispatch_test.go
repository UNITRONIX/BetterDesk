package web

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func newDispatchTestHandler(t *testing.T, node http.Handler, proxyPages bool) http.Handler {
	t.Helper()
	renderer, err := New(Options{ProductVersion: "9.9.9", AppName: "BetterDesk"})
	if err != nil {
		t.Fatalf("New renderer: %v", err)
	}
	return NewHandler(http.NotFoundHandler(), node, renderer, HandlerOptions{ProxyPages: proxyPages})
}

// TestNodeOwnedPathsStayOnNode proves the browser client and every WebSocket
// path reach the Node console even when PANEL_UI=go serves the panel pages.
func TestNodeOwnedPathsStayOnNode(t *testing.T) {
	node := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTeapot)
	})
	handler := newDispatchTestHandler(t, node, false)

	for _, path := range []string{
		"/remote",
		"/remote/",
		"/remote/login",
		"/remote/guest",
		"/remote/abc123",
		"/remote-cdap/abc123",
		"/remote-desktop/abc123",
		"/remote-dashboard",
		"/api/remote/sessions",
		"/api/remote/session/abc123",
		"/ws/rendezvous",
		"/ws/relay",
		"/ws/chat/abc123",
		"/ws/device-status",
		"/meshrelay.ashx",
		"/agent.ashx",
		"/control.ashx",
	} {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusTeapot {
			t.Fatalf("%s status = %d, want the Node proxy to answer", path, rec.Code)
		}
	}
}

// TestGoAPIPathsAreNotCarvedOut proves the carve-out does not swallow the Go
// API: /api/remote-targets shares a prefix with /api/remote/ but belongs to Go.
func TestGoAPIPathsAreNotCarvedOut(t *testing.T) {
	node := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTeapot)
	})
	handler := newDispatchTestHandler(t, node, false)

	for _, path := range []string{"/api/remote-targets", "/api/remote-targets/abc123"} {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code == http.StatusTeapot {
			t.Fatalf("%s reached the Node proxy, want the Go API", path)
		}
	}
}

// TestPanelUINodeProxiesRemainingPages proves PANEL_UI=node still hands every
// other page to Node, so the operator keeps one URL during the migration.
func TestPanelUINodeProxiesRemainingPages(t *testing.T) {
	node := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTeapot)
	})
	handler := newDispatchTestHandler(t, node, true)

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/devices", nil))
	if rec.Code != http.StatusTeapot {
		t.Fatalf("/devices status = %d, want the Node proxy to answer", rec.Code)
	}
}

// TestPanelUIGoServesPagesLocally proves PANEL_UI=go renders the panel itself
// and never falls through to Node for a page it owns.
func TestPanelUIGoServesPagesLocally(t *testing.T) {
	node := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTeapot)
	})
	handler := newDispatchTestHandler(t, node, false)

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/login", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("/login status = %d, want 200 from the Go console", rec.Code)
	}
}

// TestNodeOwnedPathsWithoutNodeFailLoudly proves a missing PANEL_NODE_URL is
// reported instead of silently 404ing the browser client.
func TestNodeOwnedPathsWithoutNodeFailLoudly(t *testing.T) {
	handler := newDispatchTestHandler(t, nil, false)

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/remote", nil))
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("/remote status = %d, want 502 when Node is not configured", rec.Code)
	}
}

// TestRemotePagesAreRateLimited proves the browser client keeps the Node
// equivalent per-IP page budget in front of the proxy.
func TestRemotePagesAreRateLimited(t *testing.T) {
	t.Setenv("RDCLIENT_PAGE_RATE_LIMIT_MAX", "2")
	node := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	handler := newDispatchTestHandler(t, node, false)

	for i := 0; i < 2; i++ {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/remote", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("request %d status = %d, want 200", i+1, rec.Code)
		}
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/remote", nil))
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("third request status = %d, want 429", rec.Code)
	}
}
