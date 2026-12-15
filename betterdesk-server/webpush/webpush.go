// Package webpush implements VAPID authentication and RFC 8291 Web Push
// message encryption (aes128gcm) without external dependencies.
package webpush

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	DefaultTTLSeconds = 86400
	DefaultSubject    = "mailto:support@betterdesk.local"
	maxPayloadBytes   = 3000
	recordSize        = 4096
)

// ErrGone is returned when the push service reports the subscription is no
// longer valid (HTTP 404 or 410) and it should be removed.
var ErrGone = errors.New("push subscription is gone")

// Subscription is the browser PushSubscription JSON shape.
type Subscription struct {
	Endpoint string `json:"endpoint"`
	Keys     Keys   `json:"keys"`
}

// Keys holds the browser's subscription key material.
type Keys struct {
	P256dh string `json:"p256dh"`
	Auth   string `json:"auth"`
}

// VAPIDKeys holds a P-256 key pair used to sign VAPID assertions.
type VAPIDKeys struct {
	Private *ecdsa.PrivateKey
	Public  []byte
}

func b64url(data []byte) string {
	return base64.RawURLEncoding.EncodeToString(data)
}

func decodeB64URL(value string) ([]byte, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return nil, fmt.Errorf("empty key")
	}
	if data, err := base64.RawURLEncoding.DecodeString(value); err == nil {
		return data, nil
	}
	return base64.URLEncoding.DecodeString(value)
}

func ecdhToECDSA(priv *ecdh.PrivateKey) (*ecdsa.PrivateKey, error) {
	raw := priv.Bytes()
	public := priv.PublicKey().Bytes()
	if len(public) != 65 || public[0] != 4 {
		return nil, fmt.Errorf("invalid P-256 public key")
	}
	d := new(big.Int).SetBytes(raw)
	x := new(big.Int).SetBytes(public[1:33])
	y := new(big.Int).SetBytes(public[33:65])
	key := &ecdsa.PrivateKey{
		PublicKey: ecdsa.PublicKey{Curve: elliptic.P256(), X: x, Y: y},
		D:         d,
	}
	if key.Curve.Params().Name != "P-256" || key.D.Sign() <= 0 {
		return nil, fmt.Errorf("invalid P-256 private key")
	}
	return key, nil
}

func ecdsaToECDH(key *ecdsa.PrivateKey) (*ecdh.PrivateKey, error) {
	if key == nil || key.D == nil || key.Curve != elliptic.P256() {
		return nil, fmt.Errorf("invalid P-256 private key")
	}
	raw := make([]byte, 32)
	key.D.FillBytes(raw)
	return ecdh.P256().NewPrivateKey(raw)
}

// GenerateVAPIDKeys creates a new P-256 key pair and returns it together with
// base64url-encoded private and public halves for server_config persistence.
func GenerateVAPIDKeys() (*VAPIDKeys, string, string, error) {
	priv, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		return nil, "", "", err
	}
	ecdsaKey, err := ecdhToECDSA(priv)
	if err != nil {
		return nil, "", "", err
	}
	public := priv.PublicKey().Bytes()
	return &VAPIDKeys{Private: ecdsaKey, Public: public}, b64url(priv.Bytes()), b64url(public), nil
}

// ParseVAPIDKeys rebuilds VAPID keys from their base64url private half.
func ParseVAPIDKeys(privateB64 string) (*VAPIDKeys, error) {
	raw, err := decodeB64URL(privateB64)
	if err != nil {
		return nil, fmt.Errorf("decode VAPID private key: %w", err)
	}
	if len(raw) != 32 {
		return nil, fmt.Errorf("invalid VAPID private key length")
	}
	priv, err := ecdh.P256().NewPrivateKey(raw)
	if err != nil {
		return nil, fmt.Errorf("invalid VAPID private key: %w", err)
	}
	ecdsaKey, err := ecdhToECDSA(priv)
	if err != nil {
		return nil, err
	}
	return &VAPIDKeys{Private: ecdsaKey, Public: priv.PublicKey().Bytes()}, nil
}

// PublicKeyBase64 returns the uncompressed P-256 public key in base64url form.
func (v *VAPIDKeys) PublicKeyBase64() string {
	if v == nil {
		return ""
	}
	return b64url(v.Public)
}

// BuildVAPIDHeader signs an ES256 JWT assertion for the push service origin.
func BuildVAPIDHeader(endpoint, subject string, keys *VAPIDKeys, now time.Time) (string, error) {
	if keys == nil || keys.Private == nil {
		return "", fmt.Errorf("VAPID keys not configured")
	}
	parsed, err := url.Parse(endpoint)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return "", fmt.Errorf("invalid push endpoint")
	}
	if subject == "" {
		subject = DefaultSubject
	}
	if !strings.HasPrefix(subject, "mailto:") && !strings.HasPrefix(subject, "https://") {
		return "", fmt.Errorf("VAPID subject must be a mailto: or https: URL")
	}
	audience := parsed.Scheme + "://" + parsed.Host
	header, err := json.Marshal(map[string]string{"typ": "JWT", "alg": "ES256"})
	if err != nil {
		return "", err
	}
	claims, err := json.Marshal(map[string]any{
		"aud": audience,
		"exp": now.Unix() + int64(12*time.Hour/time.Second),
		"sub": subject,
	})
	if err != nil {
		return "", err
	}
	signingInput := b64url(header) + "." + b64url(claims)
	digest := sha256.Sum256([]byte(signingInput))
	r, s, err := ecdsa.Sign(rand.Reader, keys.Private, digest[:])
	if err != nil {
		return "", err
	}
	sig := make([]byte, 64)
	r.FillBytes(sig[:32])
	s.FillBytes(sig[32:])
	jwt := signingInput + "." + b64url(sig)
	return "vapid t=" + jwt + ", k=" + keys.PublicKeyBase64(), nil
}

// EncryptPayload encrypts payload for a browser subscription using RFC 8291
// aes128gcm content coding.
func EncryptPayload(payload []byte, p256dh, auth string) ([]byte, error) {
	if len(payload) == 0 {
		return nil, fmt.Errorf("empty push payload")
	}
	if len(payload) > maxPayloadBytes {
		return nil, fmt.Errorf("push payload too large")
	}
	uaPublicBytes, err := decodeB64URL(p256dh)
	if err != nil {
		return nil, fmt.Errorf("decode p256dh: %w", err)
	}
	authSecret, err := decodeB64URL(auth)
	if err != nil {
		return nil, fmt.Errorf("decode auth secret: %w", err)
	}
	if len(authSecret) < 16 {
		return nil, fmt.Errorf("invalid auth secret")
	}
	uaPublic, err := ecdh.P256().NewPublicKey(uaPublicBytes)
	if err != nil {
		return nil, fmt.Errorf("invalid p256dh: %w", err)
	}
	ephemeral, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	shared, err := ephemeral.ECDH(uaPublic)
	if err != nil {
		return nil, fmt.Errorf("ECDH failed: %w", err)
	}
	asPublic := ephemeral.PublicKey().Bytes()
	prkKey, err := hkdf.Extract(sha256.New, shared, authSecret[:16])
	if err != nil {
		return nil, err
	}
	keyInfo := append([]byte("WebPush: info\x00"), uaPublicBytes...)
	keyInfo = append(keyInfo, asPublic...)
	ikm, err := hkdf.Expand(sha256.New, prkKey, string(keyInfo), 32)
	if err != nil {
		return nil, err
	}
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return nil, err
	}
	prk, err := hkdf.Extract(sha256.New, ikm, salt)
	if err != nil {
		return nil, err
	}
	cek, err := hkdf.Expand(sha256.New, prk, "Content-Encoding: aes128gcm\x00", 16)
	if err != nil {
		return nil, err
	}
	nonce, err := hkdf.Expand(sha256.New, prk, "Content-Encoding: nonce\x00", 12)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(cek)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	plaintext := make([]byte, 0, len(payload)+1)
	plaintext = append(plaintext, payload...)
	plaintext = append(plaintext, 0x02)
	ciphertext := gcm.Seal(nil, nonce, plaintext, nil)

	var out bytes.Buffer
	out.Write(salt)
	_ = binary.Write(&out, binary.BigEndian, uint32(recordSize))
	out.WriteByte(byte(len(asPublic)))
	out.Write(asPublic)
	out.Write(ciphertext)
	return out.Bytes(), nil
}

// Sender delivers encrypted Web Push notifications.
type Sender struct {
	Keys    *VAPIDKeys
	Subject string
	Client  *http.Client
	TTL     int
	Urgency string
}

func (s *Sender) httpClient() *http.Client {
	if s.Client != nil {
		return s.Client
	}
	return &http.Client{Timeout: 10 * time.Second}
}

// Send encrypts and posts payload to the subscription endpoint.
func (s *Sender) Send(ctx context.Context, sub Subscription, payload []byte) error {
	if s == nil || s.Keys == nil {
		return fmt.Errorf("web push is not configured")
	}
	endpoint := strings.TrimSpace(sub.Endpoint)
	parsed, err := url.Parse(endpoint)
	if err != nil || (parsed.Scheme != "https" && parsed.Scheme != "http") || parsed.Host == "" {
		return fmt.Errorf("invalid push endpoint")
	}
	body, err := EncryptPayload(payload, sub.Keys.P256dh, sub.Keys.Auth)
	if err != nil {
		return err
	}
	authHeader, err := BuildVAPIDHeader(endpoint, s.Subject, s.Keys, time.Now().UTC())
	if err != nil {
		return err
	}
	ttl := s.TTL
	if ttl <= 0 {
		ttl = DefaultTTLSeconds
	}
	urgency := s.Urgency
	if urgency == "" {
		urgency = "normal"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", authHeader)
	req.Header.Set("Content-Encoding", "aes128gcm")
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("TTL", fmt.Sprintf("%d", ttl))
	req.Header.Set("Urgency", urgency)
	resp, err := s.httpClient().Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusGone {
		return ErrGone
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("push service returned HTTP %d", resp.StatusCode)
	}
	return nil
}
