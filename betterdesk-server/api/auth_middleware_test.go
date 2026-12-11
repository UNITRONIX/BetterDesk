package api

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/unitronix/betterdesk-server/config"
	"github.com/unitronix/betterdesk-server/peer"
)

func TestAuthMiddlewarePublicBootstrapEndpoints(t *testing.T) {
	server := New(config.DefaultConfig(), nil, peer.NewMap(), nil, "test")
	handler := server.authMiddleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))

	tests := []struct {
		name   string
		method string
		path   string
		status int
	}{
		{name: "telemetry key", method: http.MethodGet, path: "/api/telemetry/key", status: http.StatusNoContent},
		{name: "branding read", method: http.MethodGet, path: "/api/branding", status: http.StatusNoContent},
		{name: "branding write", method: http.MethodPost, path: "/api/branding", status: http.StatusUnauthorized},
		{name: "protected peers", method: http.MethodGet, path: "/api/peers", status: http.StatusUnauthorized},
		// An agent pins its instance signing key before it has credentials, and the
		// response is self-authenticating (public keys plus a rendezvous-key
		// attestation). Leaving it off this allowlist made the whole Quick Support
		// pinning flow unreachable in a real deployment while unit tests passed.
		{name: "quick support instance keys", method: http.MethodGet, path: "/api/quick-support/instance-keys", status: http.StatusNoContent},
		// Signing is a privileged operation and must stay authenticated.
		{name: "quick support sign requires auth", method: http.MethodPost, path: "/api/quick-support/sign", status: http.StatusUnauthorized},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			request := httptest.NewRequest(test.method, test.path, nil)
			recorder := httptest.NewRecorder()

			handler.ServeHTTP(recorder, request)

			if recorder.Code != test.status {
				t.Fatalf("status = %d, want %d", recorder.Code, test.status)
			}
		})
	}
}
