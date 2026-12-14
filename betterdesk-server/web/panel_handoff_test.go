package web

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/unitronix/betterdesk-server/panelauth"
)

const testHandoffSecret = "0123456789abcdef0123456789abcdef"

// TestAttachPanelHandoffMintsStatement proves the Go console signs a statement
// the Node console can verify, bound to the request's method and path.
func TestAttachPanelHandoffMintsStatement(t *testing.T) {
	t.Setenv(panelauth.SecretEnv, testHandoffSecret)

	req := httptest.NewRequest(http.MethodGet, "/remote", nil)
	attachPanelHandoff(req, &Viewer{Username: "operator1", Role: "operator"})

	header := req.Header.Get(panelauth.Header)
	if header == "" {
		t.Fatal("no handoff header was attached")
	}
	claim, err := panelauth.Parse(header, []byte(testHandoffSecret), http.MethodGet, "/remote", time.Now())
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if claim.Subject != "operator1" || claim.Role != "operator" {
		t.Fatalf("claim = %+v", claim)
	}
}

// TestAttachPanelHandoffIsInertWithoutSecret proves the handoff is off by
// default: no secret, no header, no behaviour change.
func TestAttachPanelHandoffIsInertWithoutSecret(t *testing.T) {
	t.Setenv(panelauth.SecretEnv, "")

	req := httptest.NewRequest(http.MethodGet, "/remote", nil)
	attachPanelHandoff(req, &Viewer{Username: "operator1", Role: "operator"})
	if got := req.Header.Get(panelauth.Header); got != "" {
		t.Fatalf("header = %q, want none without a secret", got)
	}
}

// TestAttachPanelHandoffSkipsAnonymous proves an unauthenticated request never
// carries an identity.
func TestAttachPanelHandoffSkipsAnonymous(t *testing.T) {
	t.Setenv(panelauth.SecretEnv, testHandoffSecret)

	req := httptest.NewRequest(http.MethodGet, "/remote", nil)
	attachPanelHandoff(req, nil)
	if got := req.Header.Get(panelauth.Header); got != "" {
		t.Fatalf("header = %q, want none for an anonymous request", got)
	}
}
