package api

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/unitronix/betterdesk-server/config"
	"github.com/unitronix/betterdesk-server/crypto"
	"github.com/unitronix/betterdesk-server/crypto/instancekeys"
	"github.com/unitronix/betterdesk-server/peer"
)

// newInstanceKeyFixture builds a server with a rendezvous key and per-instance
// keys in a temp dir, which is the wiring main.go performs at startup.
func newInstanceKeyFixture(t *testing.T) (*Server, *crypto.KeyPair) {
	t.Helper()

	database := testSetupDB(t)
	t.Cleanup(func() { database.Close() })

	kp, err := crypto.GenerateKeyPair()
	if err != nil {
		t.Fatalf("server key: %v", err)
	}

	s := New(config.DefaultConfig(), database, peer.NewMap(), nil, "test")
	s.SetKeyPair(kp)
	s.SetInstanceKeyManager(instancekeys.NewManager(t.TempDir()))
	return s, kp
}

func TestQuickSupportInstanceKeysPublishesAttestedPair(t *testing.T) {
	s, rendezvous := newInstanceKeyFixture(t)

	req := httptest.NewRequest(http.MethodGet, "/api/quick-support/instance-keys", nil)
	req.Host = "desk.example.com"
	rec := httptest.NewRecorder()
	s.handleQuickSupportInstanceKey(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}

	var payload struct {
		SchemaVersion int    `json:"schema_version"`
		InstanceHost  string `json:"instance_host"`
		Profile       struct {
			PublicKey   string `json:"public_key"`
			Attestation string `json:"attestation"`
		} `json:"profile"`
		Update struct {
			PublicKey   string `json:"public_key"`
			Attestation string `json:"attestation"`
		} `json:"update"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode: %v", err)
	}

	if payload.SchemaVersion != 1 {
		t.Fatalf("schema_version = %d", payload.SchemaVersion)
	}
	if payload.InstanceHost != "desk.example.com" {
		t.Fatalf("instance_host = %q", payload.InstanceHost)
	}
	if payload.Profile.PublicKey == "" || payload.Update.PublicKey == "" {
		t.Fatal("both public keys must be published")
	}
	// One key must not authorise both purposes.
	if payload.Profile.PublicKey == payload.Update.PublicKey {
		t.Fatal("profile and update keys must differ")
	}

	// The attestation must verify with the rendezvous key the client already has.
	verify := func(kind instancekeys.Kind, keyB64, attestB64 string) {
		sig, err := base64.StdEncoding.DecodeString(attestB64)
		if err != nil {
			t.Fatalf("decode attestation: %v", err)
		}
		if !instancekeys.VerifyAttestation(
			rendezvous.PublicKey, kind, payload.InstanceHost, keyB64, sig) {
			t.Fatalf("%s attestation did not verify", kind)
		}
	}
	verify(instancekeys.KindProfile, payload.Profile.PublicKey, payload.Profile.Attestation)
	verify(instancekeys.KindUpdate, payload.Update.PublicKey, payload.Update.Attestation)
}

func TestQuickSupportInstanceKeysBindsAttestationToHost(t *testing.T) {
	s, rendezvous := newInstanceKeyFixture(t)

	fetch := func(host string) (string, string, string) {
		req := httptest.NewRequest(http.MethodGet, "/api/quick-support/instance-keys", nil)
		req.Host = host
		rec := httptest.NewRecorder()
		s.handleQuickSupportInstanceKey(rec, req)
		var payload struct {
			InstanceHost string `json:"instance_host"`
			Profile      struct {
				PublicKey   string `json:"public_key"`
				Attestation string `json:"attestation"`
			} `json:"profile"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
			t.Fatalf("decode: %v", err)
		}
		return payload.InstanceHost, payload.Profile.PublicKey, payload.Profile.Attestation
	}

	host, key, attest := fetch("desk.example.com")
	sig, err := base64.StdEncoding.DecodeString(attest)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if !instancekeys.VerifyAttestation(rendezvous.PublicKey, instancekeys.KindProfile, host, key, sig) {
		t.Fatal("valid attestation rejected")
	}
	// Replaying the statement against another host must fail, or a compromised
	// instance could vouch for an agent pointed at someone else's server.
	if instancekeys.VerifyAttestation(
		rendezvous.PublicKey, instancekeys.KindProfile, "other.example.com", key, sig) {
		t.Fatal("attestation accepted for a different host")
	}
}

func TestQuickSupportInstanceKeysReportUnavailable(t *testing.T) {
	// Without a manager the endpoint must say so rather than panic or emit empty
	// keys, which a client would otherwise pin.
	database := testSetupDB(t)
	t.Cleanup(func() { database.Close() })
	s := New(config.DefaultConfig(), database, peer.NewMap(), nil, "test")
	kp, err := crypto.GenerateKeyPair()
	if err != nil {
		t.Fatalf("server key: %v", err)
	}
	s.SetKeyPair(kp)

	req := httptest.NewRequest(http.MethodGet, "/api/quick-support/instance-keys", nil)
	req.Host = "desk.example.com"
	rec := httptest.NewRecorder()
	s.handleQuickSupportInstanceKey(rec, req)

	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", rec.Code)
	}
}

func TestRequestInstanceHostStripsPortAndLowercases(t *testing.T) {
	cases := map[string]string{
		"desk.example.com:21114": "desk.example.com",
		"Desk.Example.COM":       "desk.example.com",
		// TEST-NET-3 address (RFC 5737): a documented placeholder, never a real host.
		"203.0.113.10:21114": "203.0.113.10",
		"":                   "unknown",
	}
	for input, want := range cases {
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		req.Host = input
		if got := requestInstanceHost(req); got != want {
			t.Fatalf("requestInstanceHost(%q) = %q, want %q", input, got, want)
		}
	}
}
