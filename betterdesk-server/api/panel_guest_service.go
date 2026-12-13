package api

// Guest Access Link service for the browser client WebSocket bridge.
//
// The bridge lives in web/wsbridge and holds only the semantics: validate at
// the upgrade, consume once per (grant, session), revalidate every 15 seconds,
// audit opened/closed. This adapter supplies the parts that need the database
// and the audit logger, so the web package keeps no db import.

import (
	"strconv"
	"time"

	"github.com/unitronix/betterdesk-server/audit"
	"github.com/unitronix/betterdesk-server/web/wsbridge"
)

// PanelGuestService returns the guest grant adapter for web/wsbridge.
func (s *Server) PanelGuestService() wsbridge.GuestService {
	return panelGuestService{srv: s}
}

// SetGuestGrantRevoked registers the console bridge's invalidation hook so
// revoking a link also closes live WebSocket sessions opened with it.
func (s *Server) SetGuestGrantRevoked(fn func(grantID string)) {
	s.guestGrantRevoked = fn
}

type panelGuestService struct {
	srv *Server
}

func (g panelGuestService) Consume(token, peerID string) (time.Time, error) {
	grant, err := g.srv.guestAccessStore().Consume(token, peerID)
	if err != nil || grant == nil {
		return time.Time{}, err
	}
	return grant.ExpiresAt, nil
}

func (g panelGuestService) Validate(token, peerID string) (time.Time, bool) {
	grant, err := g.srv.guestAccessStore().Validate(token, peerID)
	if err != nil || grant == nil {
		return time.Time{}, false
	}
	return grant.ExpiresAt, true
}

func (g panelGuestService) Record(ev wsbridge.GuestEvent) {
	if g.srv == nil || g.srv.auditLog == nil {
		return
	}
	action := audit.ActionGuestSessionOpened
	if ev.Event == "closed" {
		action = audit.ActionGuestSessionClosed
	}
	g.srv.auditLog.Log(action, ev.SourceIP, ev.PeerID, map[string]string{
		"grant_id":    ev.GrantID,
		"peer_id":     ev.PeerID,
		"session_id":  ev.SessionID,
		"transport":   ev.Transport,
		"source_ip":   ev.SourceIP,
		"duration_ms": strconv.FormatInt(ev.Duration.Milliseconds(), 10),
		"reason":      ev.Reason,
	})
}
