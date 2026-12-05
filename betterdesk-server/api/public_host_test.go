package api

import (
	"net/http/httptest"
	"testing"

	"github.com/unitronix/betterdesk-server/config"
)

func TestPublicHostPrefersRelayOverLoopbackRequest(t *testing.T) {
	cfg := &config.Config{RelayServers: "78.31.94.73", RelayPort: 21117}
	s := &Server{cfg: cfg}
	r := httptest.NewRequest("POST", "http://127.0.0.1:21114/api/pairing/config", nil)
	r.Host = "127.0.0.1:21114"
	got := s.publicHost(r)
	if got != "78.31.94.73" {
		t.Fatalf("publicHost=%q, want 78.31.94.73", got)
	}
}
