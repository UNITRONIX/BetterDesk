package api

import (
	"testing"

	"github.com/unitronix/betterdesk-server/db"
	"github.com/unitronix/betterdesk-server/guestaccess"
)

func TestResolvePeerTransport(t *testing.T) {
	cases := []struct {
		name     string
		forced   string
		osAgent  bool
		meshAgt  bool
		cdapConn bool
		meshConn bool
		want     string
	}{
		{"forced mesh wins over everything", "mesh", true, false, true, false, "mesh"},
		{"forced rd wins over a connected mesh agent", "rd", false, true, false, true, "rd"},
		{"forced value is case and space insensitive", " CDAP ", false, false, false, false, "cdap"},
		{"unknown forced value is ignored", "webrtc", true, false, true, false, "cdap"},
		{"connected mesh agent uses mesh", "", false, true, false, true, "mesh"},
		{"offline mesh agent falls back to rd", "", false, true, false, false, "rd"},
		{"os agent uses cdap", "", true, false, false, false, "cdap"},
		{"cdap connected peer uses cdap", "", false, false, true, false, "cdap"},
		{"plain peer uses rd", "", false, false, false, false, "rd"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := resolvePeerTransport(tc.forced, tc.osAgent, tc.meshAgt, tc.cdapConn, tc.meshConn); got != tc.want {
				t.Fatalf("resolvePeerTransport(%q, %v, %v, %v, %v) = %q, want %q",
					tc.forced, tc.osAgent, tc.meshAgt, tc.cdapConn, tc.meshConn, got, tc.want)
			}
		})
	}
}

func TestRemoteConnectionSnapshotDefaults(t *testing.T) {
	s := &Server{}
	got := s.remoteConnectionSnapshot()
	wants := map[string]any{
		"p2p_first":              true,
		"always_use_relay":       false,
		"p2p_fallback_ms":        2000,
		"same_nat_relay":         true,
		"relay_servers":          "",
		"operator_only_outbound": false,
	}
	for key, want := range wants {
		if got[key] != want {
			t.Fatalf("snapshot[%q] = %#v, want %#v", key, got[key], want)
		}
	}
}

func TestPeerViewCapabilitiesGuestAndMesh(t *testing.T) {
	snap := &peerSnapshot{
		peer:          &db.Peer{DeviceType: "os_agent"},
		transport:     "cdap",
		isOSAgent:     true,
		cdapConnected: true,
	}

	plain := peerViewCapabilities(snap, nil, false, false)
	if plain["guest_access"] != false || plain["mesh_share"] != false || plain["transport"] != "cdap" {
		t.Fatalf("operator caps wrong: %v", plain)
	}
	if ids, ok := plain["guest_peer_ids"].([]string); !ok || len(ids) != 0 {
		t.Fatalf("operator guest_peer_ids = %v, want an empty slice", plain["guest_peer_ids"])
	}

	grant := &guestaccess.Grant{PeerIDs: []string{"peer-a", "peer-b"}, ViewOnly: true}
	guest := peerViewCapabilities(snap, grant, false, false)
	if guest["guest_access"] != true || guest["guest_view_only"] != true || guest["mesh_share"] != false {
		t.Fatalf("guest caps wrong: %v", guest)
	}
	if ids, _ := guest["guest_peer_ids"].([]string); len(ids) != 2 || ids[0] != "peer-a" {
		t.Fatalf("guest_peer_ids = %v", guest["guest_peer_ids"])
	}

	mesh := peerViewCapabilities(snap, nil, true, true)
	if mesh["mesh_share"] != true || mesh["mesh_view_only"] != true || mesh["guest_access"] != false {
		t.Fatalf("mesh caps wrong: %v", mesh)
	}
	if ids, _ := mesh["guest_peer_ids"].([]string); len(ids) != 0 {
		t.Fatalf("mesh guest_peer_ids = %v, want empty", mesh["guest_peer_ids"])
	}
}
