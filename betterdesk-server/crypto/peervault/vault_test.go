package peervault

import (
	"encoding/base64"
	"testing"
)

func TestSealOpenRoundTrip(t *testing.T) {
	v, err := New("test-secret-at-least-16b")
	if err != nil {
		t.Fatal(err)
	}
	n, c, kid, err := v.Seal("peer-password-xyz")
	if err != nil {
		t.Fatal(err)
	}
	if kid != KeyIDV1 {
		t.Fatalf("key id: %s", kid)
	}
	out, err := v.Open(n, c, kid)
	if err != nil {
		t.Fatal(err)
	}
	if out != "peer-password-xyz" {
		t.Fatalf("got %q", out)
	}
}

func TestSealAADBindsAccountAndPeer(t *testing.T) {
	v, err := New("test-secret-at-least-16b")
	if err != nil {
		t.Fatal(err)
	}
	aad := []byte("user:7|peer:123456")
	n, c, kid, err := v.SealAAD("desk-secret", aad)
	if err != nil {
		t.Fatal(err)
	}
	if kid != KeyIDUserV1 {
		t.Fatalf("key id: %s", kid)
	}
	out, err := v.OpenAAD(n, c, kid, aad)
	if err != nil || out != "desk-secret" {
		t.Fatalf("open: %q %v", out, err)
	}
	if _, err := v.OpenAAD(n, c, kid, []byte("user:8|peer:123456")); err == nil {
		t.Fatal("swapped user id must not decrypt")
	}
	if _, err := v.Open(n, c, kid); err == nil {
		t.Fatal("org Open must reject a user-vault row")
	}
}

func TestNewRejectsShortSecret(t *testing.T) {
	if _, err := New("short"); err == nil {
		t.Fatal("expected error")
	}
}

func TestTamperFails(t *testing.T) {
	v, err := New("test-secret-at-least-16b")
	if err != nil {
		t.Fatal(err)
	}
	n, c, kid, err := v.Seal("secret")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := base64.RawURLEncoding.DecodeString(c)
	if err != nil {
		t.Fatal(err)
	}
	raw[len(raw)-1] ^= 0x01
	tampered := base64.RawURLEncoding.EncodeToString(raw)
	if _, err := v.Open(n, tampered, kid); err == nil {
		t.Fatal("expected open failure")
	}
}
