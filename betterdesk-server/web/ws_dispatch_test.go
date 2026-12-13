package web

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/unitronix/betterdesk-server/web/wsbridge"
)

func newBridgeTestHandler(t *testing.T, node http.Handler, bridge *wsbridge.Bridge) http.Handler {
	t.Helper()
	renderer, err := New(Options{ProductVersion: "9.9.9", AppName: "BetterDesk"})
	if err != nil {
		t.Fatalf("New renderer: %v", err)
	}
	return NewHandler(http.NotFoundHandler(), node, renderer, HandlerOptions{Bridge: bridge})
}

func TestWebSocketBridgeDispatch(t *testing.T) {
	// A bridge without a principal resolver answers 503, which proves the
	// request reached it instead of the page router.
	handler := newBridgeTestHandler(t, nil, wsbridge.New(wsbridge.Options{}))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/ws/rendezvous", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503 from the bridge", rec.Code)
	}

	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/ws/relay", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST status = %d, want 405", rec.Code)
	}
}

func TestWebSocketBridgeNodeProxyWins(t *testing.T) {
	// PANEL_UI=node keeps the Node console as the only owner of /ws/*.
	node := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTeapot)
	})
	handler := newBridgeTestHandler(t, node, wsbridge.New(wsbridge.Options{}))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/ws/rendezvous", nil))
	if rec.Code != http.StatusTeapot {
		t.Fatalf("status = %d, want the Node proxy to answer", rec.Code)
	}
}
