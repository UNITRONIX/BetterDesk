package api

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/unitronix/betterdesk-server/crypto/instancekeys"
)

// signRequest posts a profile payload to the signing handler.
func signRequest(t *testing.T, s *Server, host string, payload map[string]any) *httptest.ResponseRecorder {
	t.Helper()
	body, err := json.Marshal(map[string]any{"payload": payload})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/quick-support/sign", bytes.NewReader(body))
	req.Host = host
	rec := httptest.NewRecorder()
	s.handleQuickSupportSign(rec, req)
	return rec
}

func TestQuickSupportSignProducesVerifiableProfile(t *testing.T) {
	s, rendezvous := newInstanceKeyFixture(t)

	payload := map[string]any{
		"conn-type":        "incoming",
		"disable-settings": "Y",
		"override-settings": map[string]any{
			"custom-rendezvous-server": "desk.example.com",
			"api-server":               "https://desk.example.com",
		},
	}
	rec := signRequest(t, s, "desk.example.com", payload)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}

	var out struct {
		Signed      string `json:"signed"`
		PublicKey   string `json:"public_key"`
		Attestation string `json:"attestation"`
		Instance    string `json:"instance_host"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode: %v", err)
	}

	combined, err := base64.StdEncoding.DecodeString(out.Signed)
	if err != nil {
		t.Fatalf("decode signed: %v", err)
	}
	if len(combined) <= ed25519.SignatureSize {
		t.Fatalf("signed blob too short: %d", len(combined))
	}
	sig := combined[:ed25519.SignatureSize]
	message := combined[ed25519.SignatureSize:]

	publicKey, err := base64.StdEncoding.DecodeString(out.PublicKey)
	if err != nil {
		t.Fatalf("decode public key: %v", err)
	}
	// This is exactly what a release client does with custom.txt.
	if !ed25519.Verify(publicKey, message, sig) {
		t.Fatal("client-side verification would fail")
	}

	// The signed bytes must still say incoming-only.
	var decoded map[string]any
	if err := json.Unmarshal(message, &decoded); err != nil {
		t.Fatalf("decode message: %v", err)
	}
	if decoded["conn-type"] != "incoming" {
		t.Fatalf("conn-type = %v", decoded["conn-type"])
	}

	// The attestation lets the agent verify this key came from this server.
	attest, err := base64.StdEncoding.DecodeString(out.Attestation)
	if err != nil {
		t.Fatalf("decode attestation: %v", err)
	}
	if !instancekeys.VerifyAttestation(
		rendezvous.PublicKey, instancekeys.KindProfile, out.Instance, out.PublicKey, attest) {
		t.Fatal("attestation did not verify against the rendezvous key")
	}
}

func TestQuickSupportSignIsStableAcrossKeyOrder(t *testing.T) {
	// The same payload must produce the same signed bytes, so a profile that did
	// not change does not look changed to an agent's revision check.
	s, _ := newInstanceKeyFixture(t)

	first := map[string]any{"b": "2", "a": "1", "conn-type": "incoming"}
	second := map[string]any{"conn-type": "incoming", "a": "1", "b": "2"}

	recA := signRequest(t, s, "desk.example.com", first)
	recB := signRequest(t, s, "desk.example.com", second)
	if recA.Code != http.StatusOK || recB.Code != http.StatusOK {
		t.Fatalf("statuses = %d, %d", recA.Code, recB.Code)
	}

	var a, b struct {
		Signed string `json:"signed"`
	}
	if err := json.Unmarshal(recA.Body.Bytes(), &a); err != nil {
		t.Fatalf("decode a: %v", err)
	}
	if err := json.Unmarshal(recB.Body.Bytes(), &b); err != nil {
		t.Fatalf("decode b: %v", err)
	}
	if a.Signed != b.Signed {
		t.Fatal("key order changed the signed output")
	}
}

func TestQuickSupportSignRejectsMissingPayload(t *testing.T) {
	s, _ := newInstanceKeyFixture(t)

	req := httptest.NewRequest(http.MethodPost, "/api/quick-support/sign", bytes.NewReader([]byte(`{}`)))
	req.Host = "desk.example.com"
	rec := httptest.NewRecorder()
	s.handleQuickSupportSign(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
}

func TestQuickSupportSignReportsUnavailableKeys(t *testing.T) {
	s, _ := newInstanceKeyFixture(t)
	s.SetInstanceKeyManager(nil)

	rec := signRequest(t, s, "desk.example.com", map[string]any{"conn-type": "incoming"})
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", rec.Code)
	}
}

func TestCanonicalJSONSortsKeys(t *testing.T) {
	out, err := canonicalJSON(map[string]any{"z": "1", "a": map[string]any{"y": "2", "b": "3"}})
	if err != nil {
		t.Fatalf("canonicalJSON: %v", err)
	}
	want := `{"a":{"b":"3","y":"2"},"z":"1"}`
	if string(out) != want {
		t.Fatalf("canonical = %s, want %s", out, want)
	}
}

func TestQuickSupportSignBindsAttestationToPayloadHost(t *testing.T) {
	s, rendezvous := newInstanceKeyFixture(t)

	payload := map[string]any{
		"conn-type": "incoming",
		"override-settings": map[string]any{
			"custom-rendezvous-server": "Desk.Example.com",
			"api-server":               "https://desk.example.com",
		},
	}
	// The console reaches Go on an internal address in Docker; the attestation
	// must still be bound to the public host carried by the profile.
	rec := signRequest(t, s, "betterdesk-server:21114", payload)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var out struct {
		PublicKey   string `json:"public_key"`
		Attestation string `json:"attestation"`
		Instance    string `json:"instance_host"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if out.Instance != "desk.example.com" {
		t.Fatalf("instance_host = %q, want public payload host", out.Instance)
	}
	attest, err := base64.StdEncoding.DecodeString(out.Attestation)
	if err != nil {
		t.Fatalf("decode attestation: %v", err)
	}
	if !instancekeys.VerifyAttestation(
		rendezvous.PublicKey, instancekeys.KindProfile, out.Instance, out.PublicKey, attest) {
		t.Fatal("attestation for payload host did not verify")
	}
}
