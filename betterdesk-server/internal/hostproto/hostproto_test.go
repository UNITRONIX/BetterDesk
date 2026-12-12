package hostproto

import (
	"encoding/json"
	"testing"
	"time"
)

func testKey() []byte {
	key := make([]byte, 32)
	for i := range key {
		key[i] = byte(i)
	}
	return key
}

func TestSignVerifyRoundTrip(t *testing.T) {
	key := testKey()
	canonical, err := CanonicalRequest("id1", "restart", time.Now().UnixMilli(), "n1", json.RawMessage(`{"service":"betterdesk-server"}`))
	if err != nil {
		t.Fatal(err)
	}
	sig := Sign(key, canonical)
	if !Verify(key, canonical, sig) {
		t.Fatal("valid signature rejected")
	}
	if !Verify(key, canonical, upper(sig)) {
		t.Fatal("uppercase signature should verify")
	}
	if Verify(key, canonical+"x", sig) {
		t.Fatal("tampered canonical accepted")
	}
	other := make([]byte, 32)
	copy(other, key)
	other[0] ^= 0xff
	if Verify(other, canonical, sig) {
		t.Fatal("wrong key accepted")
	}
}

func upper(s string) string {
	out := []byte(s)
	for i, c := range out {
		if c >= 'a' && c <= 'f' {
			out[i] = c - 32
		}
	}
	return string(out)
}

func TestCanonicalPayloadOrderIndependent(t *testing.T) {
	a, err := CanonicalRequest("id", "act", 5, "n", json.RawMessage(`{"b":1,"a":{"y":2,"x":[3,1]}}`))
	if err != nil {
		t.Fatal(err)
	}
	b, err := CanonicalRequest("id", "act", 5, "n", json.RawMessage(`{"a": {"x": [3, 1], "y": 2}, "b": 1}`))
	if err != nil {
		t.Fatal(err)
	}
	if a != b {
		t.Fatalf("key order changed the canonical request:\n%s\n%s", a, b)
	}
	// Different scalar encoding (1 vs 1.0) must not collide silently either:
	// json.Number keeps the original literal.
	c, err := CanonicalRequest("id", "act", 5, "n", json.RawMessage(`{"b":1.0}`))
	if err != nil {
		t.Fatal(err)
	}
	d, err := CanonicalRequest("id", "act", 5, "n", json.RawMessage(`{"b":1}`))
	if err != nil {
		t.Fatal(err)
	}
	if c == d {
		t.Fatal("1 and 1.0 must serialize distinctly")
	}
}

func TestCanonicalRequestBindsAllFields(t *testing.T) {
	base, err := CanonicalRequest("id", "act", 5, "n", nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, alt := range []struct{ id, action, nonce string }{
		{"other", "act", "n"}, {"id", "other", "n"}, {"id", "act", "other"},
	} {
		v, err := CanonicalRequest(alt.id, alt.action, 5, alt.nonce, nil)
		if err != nil {
			t.Fatal(err)
		}
		if v == base {
			t.Fatalf("field change ignored: %+v", alt)
		}
	}
}

func TestCheckTimestamp(t *testing.T) {
	now := time.Now()
	fresh := now.Add(-59 * time.Second).UnixMilli()
	old := now.Add(-61 * time.Second).UnixMilli()
	future := now.Add(61 * time.Second).UnixMilli()
	if err := CheckTimestamp(fresh, now); err != nil {
		t.Fatalf("inside window refused: %v", err)
	}
	if err := CheckTimestamp(old, now); err == nil {
		t.Fatal("stale timestamp accepted")
	}
	if err := CheckTimestamp(future, now); err == nil {
		t.Fatal("future timestamp accepted")
	}
}

func TestValidateEnvelopeShape(t *testing.T) {
	good := Envelope{Proto: ProtocolVersion, ID: "i", TS: 1, Nonce: "n", Action: "a"}
	if err := ValidateEnvelopeShape(&good); err != nil {
		t.Fatalf("valid envelope refused: %v", err)
	}
	bad := []Envelope{
		{Proto: 99, ID: "i", TS: 1, Nonce: "n", Action: "a"},
		{Proto: ProtocolVersion, ID: "", TS: 1, Nonce: "n", Action: "a"},
		{Proto: ProtocolVersion, ID: "i", TS: 0, Nonce: "n", Action: "a"},
		{Proto: ProtocolVersion, ID: "i", TS: 1, Nonce: "", Action: "a"},
		{Proto: ProtocolVersion, ID: "i", TS: 1, Nonce: "n", Action: ""},
	}
	for i := range bad {
		if err := ValidateEnvelopeShape(&bad[i]); err == nil {
			t.Fatalf("case %d accepted", i)
		}
	}
}

func TestDecodeEnvelopeLimits(t *testing.T) {
	huge := make([]byte, MaxPayloadBytes+1)
	huge[0] = '{'
	huge[len(huge)-1] = '}'
	if _, err := DecodeEnvelope(huge); err != ErrTooLarge {
		t.Fatalf("oversized envelope error = %v, want ErrTooLarge", err)
	}
	if _, err := DecodeEnvelope([]byte("not json")); err != ErrBadJSON {
		t.Fatalf("garbage error = %v, want ErrBadJSON", err)
	}
	good, err := json.Marshal(Envelope{Proto: ProtocolVersion, ID: "i", TS: 1, Nonce: "n", Action: "a"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := DecodeEnvelope(good); err != nil {
		t.Fatalf("valid envelope refused: %v", err)
	}
}

func TestNonceSet(t *testing.T) {
	n := NewNonceSet(2)
	if !n.Add("a") {
		t.Fatal("first use refused")
	}
	if n.Add("a") {
		t.Fatal("replay accepted")
	}
	if !n.Add("b") {
		t.Fatal("second nonce refused")
	}
	if !n.Add("c") { // evicts "a"
		t.Fatal("third nonce refused at the bound")
	}
	if !n.Add("a") {
		t.Fatal("evicted nonce still blocked after wrap-around")
	}
}
