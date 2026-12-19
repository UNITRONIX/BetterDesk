package clientbuild

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"strings"
	"testing"

	"github.com/unitronix/betterdesk-server/crypto"
)

func testKeyPair(t *testing.T) *crypto.KeyPair {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return &crypto.KeyPair{PrivateKey: priv, PublicKey: pub}
}

func TestGenerateAndVerifyClientConfig(t *testing.T) {
	store := testStore(t)
	mgr, err := NewManager(Options{DataDir: t.TempDir(), Store: store, ServerKey: testKeyPair(t)})
	if err != nil {
		t.Fatal(err)
	}

	signed, err := mgr.GenerateClientConfig(ConfigRequest{
		ServerURL:     "https://desk.example.com",
		APIURL:        "https://desk.example.com/api",
		RelayURL:      "https://desk.example.com:21117",
		ClientRelease: "v1.2.3",
		IncomingOnly:  true,
	})
	if err != nil {
		t.Fatalf("generate: %v", err)
	}
	cfg, err := VerifySignedClientConfig(signed.ServerPublicKey, signed.Signed)
	if err != nil {
		t.Fatalf("verify: %v", err)
	}
	if cfg.ServerURL != "https://desk.example.com" || cfg.APIURL != "https://desk.example.com/api" {
		t.Fatalf("config urls = %+v", cfg)
	}
	if !cfg.IncomingOnly || cfg.ClientRelease != "v1.2.3" || cfg.TokenEpoch != 0 {
		t.Fatalf("config fields = %+v", cfg)
	}
	if len(cfg.KeyID) != 16 || cfg.SchemaVersion != ClientConfigSchemaVersion {
		t.Fatalf("config identity = %+v", cfg)
	}
	if cfg.ServerPublicKey != signed.ServerPublicKey {
		t.Fatal("public key mismatch")
	}

	// Tampering with the canonical payload must fail verification.
	raw, err := base64.StdEncoding.DecodeString(signed.Signed)
	if err != nil {
		t.Fatal(err)
	}
	raw[len(raw)-1] ^= 0x01
	if _, err := VerifySignedClientConfig(signed.ServerPublicKey, base64.StdEncoding.EncodeToString(raw)); err == nil {
		t.Fatal("tampered config verified")
	}
}

func TestGenerateClientConfigRejectsBadInput(t *testing.T) {
	store := testStore(t)
	mgr, err := NewManager(Options{DataDir: t.TempDir(), Store: store, ServerKey: testKeyPair(t)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.GenerateClientConfig(ConfigRequest{APIURL: "https://x.example/api"}); err == nil {
		t.Fatal("missing server_url accepted")
	}
	if _, err := mgr.GenerateClientConfig(ConfigRequest{ServerURL: "https://x.example", APIURL: "https://x.example/api\n"}); err == nil {
		t.Fatal("control characters accepted")
	}
	if _, err := mgr.GenerateClientConfig(ConfigRequest{ServerURL: "https://x.example a", APIURL: "https://x.example/api"}); err == nil {
		t.Fatal("whitespace accepted")
	}

	noKeyMgr, err := NewManager(Options{DataDir: t.TempDir(), Store: store})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := noKeyMgr.GenerateClientConfig(ConfigRequest{ServerURL: "https://x.example", APIURL: "https://x.example/api"}); err == nil ||
		!strings.Contains(err.Error(), "server key") {
		t.Fatalf("missing server key err = %v", err)
	}
}
