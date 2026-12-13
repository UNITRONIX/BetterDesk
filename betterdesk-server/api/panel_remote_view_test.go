package api

import "testing"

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
