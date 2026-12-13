package instancekeys

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func newManager(t *testing.T) (*Manager, string) {
	t.Helper()
	dir := t.TempDir()
	return NewManager(dir), dir
}

func TestLoadCreatesBothKindsAndDistinctKeys(t *testing.T) {
	m, dir := newManager(t)
	set, err := m.Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if set.Profile == nil || set.Update == nil {
		t.Fatal("both key pairs must be loaded")
	}
	if set.Profile.PublicKeyBase64() == "" || set.Update.PublicKeyBase64() == "" {
		t.Fatal("public keys must be readable")
	}
	// One key must not authorise both purposes.
	if bytes.Equal(set.Profile.PublicKey, set.Update.PublicKey) {
		t.Fatal("profile and update keys must be independent")
	}
	for _, name := range []string{
		"instance-profile-signing.key",
		"instance-profile-signing.pub",
		"instance-update-signing.key",
		"instance-update-signing.pub",
	} {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Fatalf("missing %s: %v", name, err)
		}
	}
}

func TestLoadIsStableAcrossRestarts(t *testing.T) {
	// A restart must reuse the keys; regenerating them would silently invalidate
	// every agent that already pinned the previous key.
	dir := t.TempDir()
	first, err := NewManager(dir).Load()
	if err != nil {
		t.Fatalf("first Load: %v", err)
	}

	second, err := NewManager(dir).Load()
	if err != nil {
		t.Fatalf("second Load: %v", err)
	}
	if !bytes.Equal(first.Profile.PublicKey, second.Profile.PublicKey) {
		t.Fatal("profile key rotated on restart")
	}
	if !bytes.Equal(first.Update.PublicKey, second.Update.PublicKey) {
		t.Fatal("update key rotated on restart")
	}
}

func TestPrivateKeyIsNotWorldReadable(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX mode bits are not enforced the same way on Windows")
	}
	m, dir := newManager(t)
	if _, err := m.Load(); err != nil {
		t.Fatalf("Load: %v", err)
	}
	info, err := os.Stat(filepath.Join(dir, "instance-profile-signing.key"))
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if mode := info.Mode().Perm(); mode != 0o600 {
		t.Fatalf("private key mode = %o, want 600", mode)
	}
}

func TestPublicFileMismatchIsRefused(t *testing.T) {
	// A mismatched .pub means a partial restore or tampering. Silently accepting
	// it would publish a key that does not match what the server signs with.
	m, dir := newManager(t)
	if _, err := m.Load(); err != nil {
		t.Fatalf("Load: %v", err)
	}

	otherPub := make(ed25519.PublicKey, ed25519.PublicKeySize)
	if _, err := rand.Read(otherPub); err != nil {
		t.Fatalf("rand: %v", err)
	}
	pubPath := filepath.Join(dir, "instance-profile-signing.pub")
	if err := os.WriteFile(pubPath, []byte(base64.StdEncoding.EncodeToString(otherPub)+"\n"), 0o600); err != nil {
		t.Fatalf("write pub: %v", err)
	}

	if _, err := NewManager(dir).Load(); err == nil {
		t.Fatal("mismatched public key file must be refused")
	}
}

func TestCorruptPrivateKeyIsRefused(t *testing.T) {
	m, dir := newManager(t)
	if _, err := m.Load(); err != nil {
		t.Fatalf("Load: %v", err)
	}
	privPath := filepath.Join(dir, "instance-update-signing.key")
	if err := os.WriteFile(privPath, []byte("not-base64!!\n"), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	if _, err := NewManager(dir).Load(); err == nil {
		t.Fatal("corrupt private key must be refused")
	}
}

func TestSignatureVerifiesWithPublishedKey(t *testing.T) {
	m, _ := newManager(t)
	set, err := m.Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	msg := []byte("custom.txt payload")
	sig, err := set.Profile.Sign(msg)
	if err != nil {
		t.Fatalf("Sign: %v", err)
	}
	if !ed25519.Verify(set.Profile.PublicKey, msg, sig) {
		t.Fatal("signature does not verify with the published key")
	}
	// The update key must not validate a profile signature.
	if ed25519.Verify(set.Update.PublicKey, msg, sig) {
		t.Fatal("update key validated a profile signature")
	}
}

func TestSignWithoutKeysFails(t *testing.T) {
	var pair *Pair
	if _, err := pair.Sign([]byte("x")); err == nil {
		t.Fatal("signing without a loaded pair must fail")
	}
}

func TestAttestationBindsHostAndKey(t *testing.T) {
	m, _ := newManager(t)
	set, err := m.Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	rendezvousPub, rendezvousPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate: %v", err)
	}

	key := set.Profile.PublicKeyBase64()
	msg := AttestationContext(KindProfile, "desk.example.com", key)
	sig := ed25519.Sign(rendezvousPriv, msg)

	if !VerifyAttestation(rendezvousPub, KindProfile, "desk.example.com", key, sig) {
		t.Fatal("valid attestation rejected")
	}
	// Bound to the host: another instance cannot replay it.
	if VerifyAttestation(rendezvousPub, KindProfile, "other.example.com", key, sig) {
		t.Fatal("attestation accepted for a different host")
	}
	// Bound to the key: it cannot vouch for different key material.
	otherKey := set.Update.PublicKeyBase64()
	if VerifyAttestation(rendezvousPub, KindProfile, "desk.example.com", otherKey, sig) {
		t.Fatal("attestation accepted for a different key")
	}
	// Domain separated: a profile attestation is not an update attestation.
	if VerifyAttestation(rendezvousPub, KindUpdate, "desk.example.com", key, sig) {
		t.Fatal("profile attestation accepted as an update attestation")
	}
}

func TestVerifyAttestationRejectsBadInput(t *testing.T) {
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate: %v", err)
	}
	if VerifyAttestation(pub, KindProfile, "host", "key", nil) {
		t.Fatal("nil signature accepted")
	}
	if VerifyAttestation(nil, KindProfile, "host", "key", make([]byte, ed25519.SignatureSize)) {
		t.Fatal("nil public key accepted")
	}
}

func TestEmptyDataDirIsRejected(t *testing.T) {
	if _, err := NewManager("").Load(); err == nil {
		t.Fatal("empty data directory must not be used")
	}
}

func TestDirIsReported(t *testing.T) {
	m, dir := newManager(t)
	if m.Dir() != dir {
		t.Fatalf("Dir() = %q, want %q", m.Dir(), dir)
	}
}
