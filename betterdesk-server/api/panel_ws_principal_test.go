package api

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/unitronix/betterdesk-server/guestaccess"
)

func TestPanelRemoteWSPrincipalGuestPaths(t *testing.T) {
	database := testSetupDB(t)
	t.Cleanup(func() { database.Close() })
	s := &Server{db: database}

	store := guestaccess.Store{DB: database}
	token, grant, err := store.Create([]string{"peer-1"}, "tester", 30, true, "lab", 2)
	if err != nil {
		t.Fatalf("create grant: %v", err)
	}

	cases := []struct {
		name       string
		url        string
		wantStatus int
	}{
		{"anonymous", "/ws/rendezvous", http.StatusUnauthorized},
		{"unknown token", "/ws/rendezvous?guest=nope&peer_id=peer-1&guest_session=s1", http.StatusForbidden},
		{"peer outside allowlist", "/ws/rendezvous?guest=" + token + "&peer_id=peer-2&guest_session=s1", http.StatusForbidden},
		{"malformed peer", "/ws/rendezvous?guest=" + token + "&peer_id=ab&guest_session=s1", http.StatusForbidden},
		{"missing session", "/ws/rendezvous?guest=" + token + "&peer_id=peer-1", http.StatusForbidden},
		{"valid query token", "/ws/rendezvous?guest=" + token + "&peer_id=peer-1&guest_session=s1", 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, tc.url, nil)
			principal, status := s.PanelRemoteWSPrincipal(r, r.URL.Query().Get("peer_id"))
			if status != tc.wantStatus {
				t.Fatalf("status = %d, want %d", status, tc.wantStatus)
			}
			if status != 0 {
				return
			}
			if principal == nil || !principal.Guest {
				t.Fatalf("principal = %+v, want a guest", principal)
			}
			if principal.GrantID != grant.ID || principal.Token != token || principal.SessionID != "s1" {
				t.Fatalf("principal = %+v", principal)
			}
			if principal.ExpiresAt.IsZero() {
				t.Fatal("guest principal carries no expiry")
			}
		})
	}

	t.Run("cookie token", func(t *testing.T) {
		r := httptest.NewRequest(http.MethodGet, "/ws/rendezvous?peer_id=peer-1&guest_session=s2", nil)
		r.AddCookie(&http.Cookie{Name: "bd.guest", Value: token})
		principal, status := s.PanelRemoteWSPrincipal(r, "peer-1")
		if status != 0 || principal == nil || !principal.Guest {
			t.Fatalf("status = %d principal = %+v", status, principal)
		}
	})
}

func TestPanelRemoteWSPrincipalNilServer(t *testing.T) {
	var s *Server
	r := httptest.NewRequest(http.MethodGet, "/ws/rendezvous", nil)
	if _, status := s.PanelRemoteWSPrincipal(r, ""); status != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", status)
	}
}
