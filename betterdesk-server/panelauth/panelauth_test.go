package panelauth

import (
	"net/http"
	"strings"
	"testing"
	"time"
)

const testSecret = "0123456789abcdef0123456789abcdef"

func TestMintAndParseRoundTrip(t *testing.T) {
	now := time.Now()
	header := Mint([]byte(testSecret), "operator1", "operator", "org-1", http.MethodGet, "/remote", now)
	if header == "" {
		t.Fatal("Mint returned an empty header with a secret configured")
	}
	claim, err := Parse(header, []byte(testSecret), http.MethodGet, "/remote", now)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if claim.Subject != "operator1" || claim.Role != "operator" || claim.OrgID != "org-1" {
		t.Fatalf("claim = %+v", claim)
	}
	if claim.Nonce == "" {
		t.Fatal("claim has no nonce")
	}
}

func TestMintWithoutSecretIsEmpty(t *testing.T) {
	if got := Mint(nil, "operator1", "operator", "", http.MethodGet, "/remote", time.Now()); got != "" {
		t.Fatalf("Mint without a secret = %q, want empty", got)
	}
}

func TestMintRejectsIncompleteIdentity(t *testing.T) {
	now := time.Now()
	if got := Mint([]byte(testSecret), "", "operator", "", http.MethodGet, "/remote", now); got != "" {
		t.Fatalf("Mint without a subject = %q, want empty", got)
	}
	if got := Mint([]byte(testSecret), "operator1", "", "", http.MethodGet, "/remote", now); got != "" {
		t.Fatalf("Mint without a role = %q, want empty", got)
	}
	if got := Mint([]byte(testSecret), "operator1", "operator", "", http.MethodGet, "remote", now); got != "" {
		t.Fatalf("Mint with a relative path = %q, want empty", got)
	}
}

// TestParseBindsMethodAndPath is the property the handoff depends on: a
// statement minted for one endpoint cannot be replayed against another.
func TestParseBindsMethodAndPath(t *testing.T) {
	now := time.Now()
	header := Mint([]byte(testSecret), "operator1", "operator", "", http.MethodGet, "/remote", now)

	if _, err := Parse(header, []byte(testSecret), http.MethodGet, "/remote/abc", now); err != ErrSignature {
		t.Fatalf("cross-path replay: want ErrSignature, got %v", err)
	}
	if _, err := Parse(header, []byte(testSecret), http.MethodPost, "/remote", now); err != ErrSignature {
		t.Fatalf("cross-method replay: want ErrSignature, got %v", err)
	}
}

func TestParseRejectsWrongSecret(t *testing.T) {
	now := time.Now()
	header := Mint([]byte(testSecret), "operator1", "operator", "", http.MethodGet, "/remote", now)
	if _, err := Parse(header, []byte("ffffffffffffffffffffffffffffffff"), http.MethodGet, "/remote", now); err != ErrSignature {
		t.Fatalf("want ErrSignature, got %v", err)
	}
}

func TestParseRejectsExpiredAndFuture(t *testing.T) {
	now := time.Now()
	header := Mint([]byte(testSecret), "operator1", "operator", "", http.MethodGet, "/remote", now)

	if _, err := Parse(header, []byte(testSecret), http.MethodGet, "/remote", now.Add(5*time.Minute)); err != ErrExpired {
		t.Fatalf("expired: want ErrExpired, got %v", err)
	}
	if _, err := Parse(header, []byte(testSecret), http.MethodGet, "/remote", now.Add(-5*time.Minute)); err != ErrExpired {
		t.Fatalf("from the future: want ErrExpired, got %v", err)
	}
}

func TestParseRejectsMalformed(t *testing.T) {
	now := time.Now()
	for _, value := range []string{"", "no-dot", ".", "abc.", ".abc", "!!!.zz"} {
		if _, err := Parse(value, []byte(testSecret), http.MethodGet, "/remote", now); err == nil {
			t.Fatalf("Parse(%q) succeeded, want an error", value)
		}
	}
}

func TestParseRejectsOverlongTTL(t *testing.T) {
	now := time.Now()
	claim := Claim{
		Subject: "operator1",
		Role:    "operator",
		Issued:  now,
		Expires: now.Add(30 * time.Minute),
		Nonce:   "n1",
	}
	header := claim.Sign([]byte(testSecret), http.MethodGet, "/remote")
	if _, err := Parse(header, []byte(testSecret), http.MethodGet, "/remote", now); err != ErrMalformed {
		t.Fatalf("want ErrMalformed, got %v", err)
	}
}

func TestNonceCacheIsSingleUse(t *testing.T) {
	cache := NewNonceCache()
	now := time.Now()
	if !cache.Use("nonce-a", now) {
		t.Fatal("first use should be fresh")
	}
	if cache.Use("nonce-a", now) {
		t.Fatal("second use must be rejected")
	}
	if !cache.Use("nonce-b", now) {
		t.Fatal("a different nonce should be fresh")
	}
}

func TestNonceCacheExpiresEntries(t *testing.T) {
	cache := NewNonceCache()
	now := time.Now()
	if !cache.Use("nonce-a", now) {
		t.Fatal("first use should be fresh")
	}
	// Past the nonce TTL the entry is swept, so the same value is fresh again.
	if !cache.Use("nonce-a", now.Add(NonceTTL+time.Second)) {
		t.Fatal("an expired nonce should be reusable")
	}
}

func TestNewNonceIsUnique(t *testing.T) {
	seen := make(map[string]bool, 256)
	for i := 0; i < 256; i++ {
		nonce := NewNonce()
		if nonce == "" {
			t.Fatal("NewNonce returned an empty string")
		}
		if seen[nonce] {
			t.Fatalf("NewNonce repeated %q", nonce)
		}
		seen[nonce] = true
	}
}

func TestHeaderNameIsStable(t *testing.T) {
	// The Node console hard-codes the same name in services/panelTrust.js.
	if Header != "X-BetterDesk-Panel" {
		t.Fatalf("Header = %q, want X-BetterDesk-Panel", Header)
	}
	if !strings.HasPrefix(Version, "v") {
		t.Fatalf("Version = %q, want a v-prefixed token", Version)
	}
}
