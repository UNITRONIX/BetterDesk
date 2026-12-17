package webpush

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func fixedNow() time.Time { return time.Unix(1767225600, 0).UTC() }

func hkdfExtract(secret, salt []byte) ([]byte, error) {
	return hkdf.Extract(sha256.New, secret, salt)
}

func hkdfExpandBytes(prk, info []byte, length int) ([]byte, error) {
	return hkdf.Expand(sha256.New, prk, string(info), length)
}

func hkdfExpand32(prk, info []byte) ([]byte, error) {
	return hkdf.Expand(sha256.New, prk, string(info), 32)
}

func newReceiver(t *testing.T) (*ecdh.PrivateKey, string, string) {
	t.Helper()
	priv, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	auth := make([]byte, 16)
	if _, err := rand.Read(auth); err != nil {
		t.Fatal(err)
	}
	return priv, base64.RawURLEncoding.EncodeToString(priv.PublicKey().Bytes()), base64.RawURLEncoding.EncodeToString(auth)
}

// decryptAES128GCM reverses the RFC 8291 content coding for a single record.
func decryptAES128GCM(t *testing.T, body []byte, uaPriv *ecdh.PrivateKey, uaPubBytes, auth []byte) []byte {
	t.Helper()
	if len(body) < 16+4+1+65+16 {
		t.Fatalf("ciphertext too short: %d", len(body))
	}
	salt := body[:16]
	rs := binary.BigEndian.Uint32(body[16:20])
	if rs != recordSize {
		t.Fatalf("record size = %d, want %d", rs, recordSize)
	}
	keyLen := int(body[20])
	asPubBytes := body[21 : 21+keyLen]
	ciphertext := body[21+keyLen:]

	asPub, err := ecdh.P256().NewPublicKey(asPubBytes)
	if err != nil {
		t.Fatal(err)
	}
	shared, err := uaPriv.ECDH(asPub)
	if err != nil {
		t.Fatal(err)
	}
	prkKey, err := hkdfExtract(shared, auth)
	if err != nil {
		t.Fatal(err)
	}
	info := append([]byte("WebPush: info\x00"), uaPubBytes...)
	info = append(info, asPubBytes...)
	ikm, err := hkdfExpand32(prkKey, info)
	if err != nil {
		t.Fatal(err)
	}
	prk, err := hkdfExtract(ikm, salt)
	if err != nil {
		t.Fatal(err)
	}
	cek, err := hkdfExpandBytes(prk, []byte("Content-Encoding: aes128gcm\x00"), 16)
	if err != nil {
		t.Fatal(err)
	}
	nonce, err := hkdfExpandBytes(prk, []byte("Content-Encoding: nonce\x00"), 12)
	if err != nil {
		t.Fatal(err)
	}
	block, err := aes.NewCipher(cek)
	if err != nil {
		t.Fatal(err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		t.Fatal(err)
	}
	plain, err := gcm.Open(nil, nonce, ciphertext, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(plain) == 0 || plain[len(plain)-1] != 0x02 {
		t.Fatalf("missing last-record delimiter: %x", plain)
	}
	return plain[:len(plain)-1]
}

func TestEncryptPayloadRoundTrip(t *testing.T) {
	priv, pubB64, authB64 := newReceiver(t)
	pubBytes, _ := base64.RawURLEncoding.DecodeString(pubB64)
	authBytes, _ := base64.RawURLEncoding.DecodeString(authB64)

	payload := []byte(`{"type":"support_request","request_id":"r1"}`)
	encrypted, err := EncryptPayload(payload, pubB64, authB64)
	if err != nil {
		t.Fatalf("EncryptPayload: %v", err)
	}
	got := decryptAES128GCM(t, encrypted, priv, pubBytes, authBytes)
	if !bytes.Equal(got, payload) {
		t.Fatalf("decrypted = %q, want %q", got, payload)
	}

	if _, err := EncryptPayload(nil, pubB64, authB64); err == nil {
		t.Fatal("empty payload should fail")
	}
	if _, err := EncryptPayload(bytes.Repeat([]byte("x"), maxPayloadBytes+1), pubB64, authB64); err == nil {
		t.Fatal("oversized payload should fail")
	}
	if _, err := EncryptPayload(payload, "bad", authB64); err == nil {
		t.Fatal("invalid p256dh should fail")
	}
}

func TestVAPIDHeaderAndKeyRoundTrip(t *testing.T) {
	keys, privateB64, publicB64, err := GenerateVAPIDKeys()
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := ParseVAPIDKeys(privateB64)
	if err != nil {
		t.Fatal(err)
	}
	if parsed.PublicKeyBase64() != publicB64 || keys.PublicKeyBase64() != publicB64 {
		t.Fatal("public key mismatch after round trip")
	}

	header, err := BuildVAPIDHeader("https://push.example.test/send/abc", "mailto:ops@example.test", parsed, fixedNow())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(header, "vapid t=") || !strings.Contains(header, ", k="+publicB64) {
		t.Fatalf("unexpected VAPID header: %q", header)
	}
	token := strings.TrimPrefix(header[:strings.Index(header, ", k=")], "vapid t=")
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		t.Fatalf("JWT parts = %d", len(parts))
	}
	claimsJSON, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		t.Fatal(err)
	}
	var claims map[string]any
	if err := json.Unmarshal(claimsJSON, &claims); err != nil {
		t.Fatal(err)
	}
	if claims["aud"] != "https://push.example.test" || claims["sub"] != "mailto:ops@example.test" {
		t.Fatalf("unexpected claims: %v", claims)
	}
	if _, err := BuildVAPIDHeader("https://push.example.test/x", "ftp://bad", parsed, fixedNow()); err == nil {
		t.Fatal("invalid subject should fail")
	}
}

func TestSenderPostsEncryptedPayloadAndMapsGone(t *testing.T) {
	_, pubB64, authB64 := newReceiver(t)
	keys, _, _, err := GenerateVAPIDKeys()
	if err != nil {
		t.Fatal(err)
	}
	var gotAuth, gotEncoding, gotUrgency, gotTTL string
	var gotBody []byte
	status := http.StatusCreated
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotEncoding = r.Header.Get("Content-Encoding")
		gotUrgency = r.Header.Get("Urgency")
		gotTTL = r.Header.Get("TTL")
		gotBody, _ = io.ReadAll(r.Body)
		w.WriteHeader(status)
	}))
	defer server.Close()

	sender := &Sender{Keys: keys, TTL: 3600, Urgency: "high"}
	sub := Subscription{Endpoint: server.URL + "/push", Keys: Keys{P256dh: pubB64, Auth: authB64}}
	if err := sender.Send(context.Background(), sub, []byte(`{"type":"support_request"}`)); err != nil {
		t.Fatalf("Send: %v", err)
	}
	if !strings.HasPrefix(gotAuth, "vapid t=") || gotEncoding != "aes128gcm" || gotUrgency != "high" || gotTTL != "3600" {
		t.Fatalf("headers auth=%q enc=%q urgency=%q ttl=%q", gotAuth, gotEncoding, gotUrgency, gotTTL)
	}
	if len(gotBody) == 0 {
		t.Fatal("empty push body")
	}

	status = http.StatusGone
	if err := sender.Send(context.Background(), sub, []byte(`{"type":"support_request"}`)); !errors.Is(err, ErrGone) {
		t.Fatalf("410 Send error = %v, want ErrGone", err)
	}
	status = http.StatusInternalServerError
	if err := sender.Send(context.Background(), sub, []byte(`{"type":"support_request"}`)); err == nil || errors.Is(err, ErrGone) {
		t.Fatalf("500 Send error = %v, want generic error", err)
	}
	if err := sender.Send(context.Background(), Subscription{Endpoint: "ftp://x"}, []byte("x")); err == nil {
		t.Fatal("invalid endpoint should fail")
	}
}
