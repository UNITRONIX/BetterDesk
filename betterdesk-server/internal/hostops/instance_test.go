package hostops

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func testAbsPath(elem ...string) string {
	if runtime.GOOS == "windows" {
		return filepath.Join(append([]string{`C:\`}, elem...)...)
	}
	return filepath.Join(append([]string{"/"}, elem...)...)
}

func testTLSPair(t *testing.T, cn string) (certPEM, keyPEM []byte) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber:          big.NewInt(time.Now().UnixNano()),
		Subject:               pkix.Name{CommonName: cn},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(24 * time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		DNSNames:              []string{cn},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	certPEM = pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM = pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER})
	return certPEM, keyPEM
}

func TestValidateInstanceConfigValues(t *testing.T) {
	valid := map[string]string{
		"PUBLIC_SERVER_ID":    "desk.example.com",
		"PUBLIC_RELAY_SERVER": "desk.example.com:21117",
		"PUBLIC_API_URL":      "https://desk.example.com/api",
		"PANEL_PUBLIC_HOST":   "203.0.113.10",
		"PANEL_PUBLIC_URL":    "",
		"PORT":                "5000",
		"HTTPS_PORT":          "5443",
		"API_PORT":            "21121",
		"GO_API_PORT":         "21114",
		"SIGNAL_PORT":         "21116",
		"RELAY_PORT":          "65535",
		"HTTPS_ENABLED":       "true",
		"HTTP_REDIRECT_HTTPS": "false",
		"SSL_CERT_PATH":       testAbsPath("opt", "betterdesk", "ssl", "betterdesk.crt"),
		"BILLING_TIMEZONE":    "Europe/Warsaw",
		"TZ":                  "UTC",
	}
	for key, value := range valid {
		if err := ValidateInstanceConfigValue(key, value); err != nil {
			t.Fatalf("valid %s=%q rejected: %v", key, value, err)
		}
	}
	validIPv6 := map[string]string{
		"PUBLIC_SERVER_ID":    "::1",
		"PUBLIC_RELAY_SERVER": "[::1]:21117",
	}
	for key, value := range validIPv6 {
		if err := ValidateInstanceConfigValue(key, value); err != nil {
			t.Fatalf("valid %s=%q rejected: %v", key, value, err)
		}
	}

	invalid := map[string][]string{
		"PORT":                {"0", "65536", "abc", "-1", "01", "21116 ", "21116\n"},
		"PUBLIC_SERVER_ID":    {"", "bad host", "host/path", "user@host", "-bad.example", "a;b"},
		"PUBLIC_RELAY_SERVER": {"host:0", "host:70000", "a:b:c", "host/path"},
		"PUBLIC_API_URL":      {"ftp://desk.example.com", "https://user:pass@desk.example.com", "https://", "not a url"},
		"SSL_CERT_PATH":       {"relative/path", "../../etc/passwd", "/opt/../etc/passwd", "/opt//x", "/tmp/a\x00b", ""},
		"HTTPS_ENABLED":       {"Y", "TRUE", "1", "yes", ""},
		"HTTPS_PORT":          {"5443x"},
		"BILLING_TIMEZONE":    {"Mars/Olympus", "../etc/passwd", "Europe/Warsaw;rm"},
		"DATABASE_URL":        {"postgres://x"},
		"DB_URL":              {"postgres://x"},
		"JWT_SECRET":          {"secret"},
		"lower_case":          {"x"},
	}
	for key, values := range invalid {
		for _, value := range values {
			if err := ValidateInstanceConfigValue(key, value); err == nil {
				t.Fatalf("invalid %s=%q accepted", key, value)
			}
		}
	}
}

func TestValidateInstanceConfigBatch(t *testing.T) {
	if err := ValidateInstanceConfig(nil); err == nil {
		t.Fatal("empty batch accepted")
	}
	if err := ValidateInstanceConfig(map[string]string{"PORT": "5000", "HTTPS_ENABLED": "true"}); err != nil {
		t.Fatalf("valid batch rejected: %v", err)
	}
	if err := ValidateInstanceConfig(map[string]string{"PORT": "5000", "UNKNOWN": "x"}); err == nil {
		t.Fatal("unknown key accepted in batch")
	}
	if err := ValidateInstanceConfig(map[string]string{"PORT": "0"}); err == nil {
		t.Fatal("out-of-range port accepted in batch")
	}
	tooMany := map[string]string{}
	for i := 0; i <= MaxInstanceConfigKeys; i++ {
		tooMany["PORT"] = "5000"
	}
	// Distinct keys are required to hit the cap; map length is what matters.
	for i := 0; i <= MaxInstanceConfigKeys; i++ {
		tooMany[string(rune('A'+i%26))+strings.Repeat("X", i/26)] = "1"
	}
	if err := ValidateInstanceConfig(tooMany); err == nil {
		t.Fatal("oversized batch accepted")
	}
}

func TestValidateTLSKeyPair(t *testing.T) {
	certPEM, keyPEM := testTLSPair(t, "desk.example.com")
	if err := ValidateTLSKeyPair(certPEM, keyPEM); err != nil {
		t.Fatalf("valid pair rejected: %v", err)
	}
	_, otherKey := testTLSPair(t, "desk.example.com")
	if err := ValidateTLSKeyPair(certPEM, otherKey); err == nil {
		t.Fatal("mismatched pair accepted")
	}
	if err := ValidateTLSKeyPair(certPEM, certPEM); err == nil {
		t.Fatal("certificate used as key accepted")
	}
	if err := ValidateTLSKeyPair(keyPEM, keyPEM); err == nil {
		t.Fatal("key used as certificate accepted")
	}
	if err := ValidateTLSKeyPair([]byte("garbage"), keyPEM); err == nil {
		t.Fatal("garbage certificate accepted")
	}
	if err := ValidateTLSKeyPair(certPEM[:len(certPEM)-20], keyPEM); err == nil {
		t.Fatal("truncated certificate accepted")
	}
	if err := ValidateTLSKeyPair(append(certPEM, []byte("trailing junk")...), keyPEM); err == nil {
		t.Fatal("trailing garbage accepted")
	}
	if err := ValidateTLSKeyPair(certPEM, keyPEM[:len(keyPEM)-20]); err == nil {
		t.Fatal("truncated key accepted")
	}
	if err := ValidateTLSKeyPair(nil, keyPEM); err == nil {
		t.Fatal("missing certificate accepted")
	}
	if err := ValidateTLSKeyPair(make([]byte, MaxTLSMaterialBytes+1), keyPEM); err == nil {
		t.Fatal("oversized certificate accepted")
	}
	// Extra non-certificate PEM block in the chain is refused.
	extra := append(append([]byte{}, certPEM...), pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: []byte("x")})...)
	if err := ValidateTLSKeyPair(extra, keyPEM); err == nil {
		t.Fatal("certificate chain with a non-certificate block accepted")
	}
}

func TestInstanceBackupPath(t *testing.T) {
	now := time.Date(2026, 12, 31, 21, 30, 0, 0, time.UTC)
	got := InstanceBackupPath("/opt/betterdesk/.env", now)
	want := "/opt/betterdesk/.env.bak-20261231-213000.000"
	if got != want {
		t.Fatalf("backup path = %q, want %q", got, want)
	}
}

func TestInstanceConfigKeysSortedAndClosed(t *testing.T) {
	keys := InstanceConfigKeys()
	if len(keys) == 0 {
		t.Fatal("no schema keys")
	}
	for i := 1; i < len(keys); i++ {
		if keys[i-1] >= keys[i] {
			t.Fatalf("keys not sorted: %v", keys)
		}
	}
	for _, forbidden := range []string{"DATABASE_URL", "DB_URL", "JWT_SECRET", "SMTP_PASS", "PANEL_TRUST_SECRET", "API_KEY"} {
		if IsInstanceConfigKey(forbidden) {
			t.Fatalf("secret-shaped key %s is in the managed schema", forbidden)
		}
	}
}
