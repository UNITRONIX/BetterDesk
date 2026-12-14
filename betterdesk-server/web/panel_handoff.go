package web

// Panel handoff: the Go console owns the panel session, but the browser client
// (/remote) and every WebSocket path stay on the Node console. A request Go
// proxies to Node therefore arrives with a Go session cookie Node cannot read.
//
// This file mints the signed statement that closes that gap. It reuses the
// shared panelauth format — the same one the Node console signs for Go — so
// there is one crypto implementation, not two. Node verifies it in
// middleware/panelHandoff.js and mints its own session from it.
//
// The statement is bound to the method and path, lives at most two minutes and
// is single-use. With no PANEL_TRUST_SECRET configured the handoff is off and
// the proxy behaves exactly as it did before.

import (
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/unitronix/betterdesk-server/panelauth"
)

// panelHandoffSecret returns the shared secret, or nil when unset.
func panelHandoffSecret() []byte {
	trimmed := strings.TrimSpace(os.Getenv(panelauth.SecretEnv))
	if trimmed == "" {
		return nil
	}
	return []byte(trimmed)
}

// attachPanelHandoff adds the signed statement for this request when a viewer
// is signed in and the bridge is configured. It is a no-op otherwise, so the
// proxy can call it unconditionally.
func attachPanelHandoff(r *http.Request, viewer *Viewer) {
	if viewer == nil || viewer.Username == "" || viewer.Role == "" {
		return
	}
	secret := panelHandoffSecret()
	if len(secret) == 0 {
		return
	}
	value := panelauth.Mint(secret, viewer.Username, viewer.Role, "", r.Method, r.URL.EscapedPath(), time.Now())
	if value == "" {
		return
	}
	r.Header.Set(panelauth.Header, value)
}
