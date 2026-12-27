package cluster

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/unitronix/betterdesk-server/crypto"
)

const opKeyStem = "instance-op"

// OpIdentity is the per-instance operational Ed25519 key. It authenticates
// internal cluster calls and management requests and is independent of the
// shared rendezvous key pinned by clients, so one instance can be revoked
// without rotating the cluster identity.
type OpIdentity struct {
	KeyPair     *crypto.KeyPair
	PublicKey   string
	Fingerprint string
}

// EnsureOpIdentity loads or creates the instance operational key beside the
// server key.
func EnsureOpIdentity(keyFile string) (*OpIdentity, error) {
	if err := os.MkdirAll(keyDir(keyFile), 0o700); err != nil {
		return nil, fmt.Errorf("cluster: create key directory: %w", err)
	}
	kp, err := crypto.LoadOrGenerateKeyPair(filepath.Join(keyDir(keyFile), opKeyStem))
	if err != nil {
		return nil, fmt.Errorf("cluster: operational key: %w", err)
	}
	return newOpIdentity(kp), nil
}

// LoadOpIdentity reads an existing operational key without creating files.
func LoadOpIdentity(keyFile string) (*OpIdentity, error) {
	kp, err := crypto.LoadKeyPair(filepath.Join(keyDir(keyFile), opKeyStem))
	if err != nil {
		return nil, fmt.Errorf("cluster: operational key: %w", err)
	}
	return newOpIdentity(kp), nil
}

func newOpIdentity(kp *crypto.KeyPair) *OpIdentity {
	pub := kp.PublicKeyBase64()
	sum := sha256.Sum256(kp.PublicKey)
	return &OpIdentity{
		KeyPair:     kp,
		PublicKey:   pub,
		Fingerprint: hex.EncodeToString(sum[:8]),
	}
}

// FingerprintPublicKey returns a stable short fingerprint for display.
func FingerprintPublicKey(pubB64 string) string {
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(pubB64))
	if err != nil || len(raw) == 0 {
		return ""
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:8])
}

// RequestSigningString builds the canonical string signed for an internal
// request. The body hash binds the payload; timestamp and nonce stop replay.
func RequestSigningString(method, path, timestamp, nonce string, body []byte) string {
	bodySum := sha256.Sum256(body)
	return strings.Join([]string{
		strings.ToUpper(method),
		path,
		timestamp,
		nonce,
		hex.EncodeToString(bodySum[:]),
	}, "\n")
}

// SignRequest returns a base64 Ed25519 signature over the canonical request.
func (o *OpIdentity) SignRequest(method, path, timestamp, nonce string, body []byte) (string, error) {
	if o == nil || o.KeyPair == nil {
		return "", errors.New("cluster: operational key not loaded")
	}
	sig := ed25519.Sign(o.KeyPair.PrivateKey, []byte(RequestSigningString(method, path, timestamp, nonce, body)))
	return base64.StdEncoding.EncodeToString(sig), nil
}

// VerifySignedRequest checks a request signature against a registered public
// key. Callers must still verify the instance status and nonce freshness.
func VerifySignedRequest(pubB64, method, path, timestamp, nonce string, body []byte, sigB64 string) error {
	rawPub, err := base64.StdEncoding.DecodeString(strings.TrimSpace(pubB64))
	if err != nil || len(rawPub) != ed25519.PublicKeySize {
		return errors.New("cluster: invalid instance public key")
	}
	sig, err := base64.StdEncoding.DecodeString(strings.TrimSpace(sigB64))
	if err != nil || len(sig) != ed25519.SignatureSize {
		return errors.New("cluster: invalid request signature encoding")
	}
	if !ed25519.Verify(ed25519.PublicKey(rawPub), []byte(RequestSigningString(method, path, timestamp, nonce, body)), sig) {
		return errors.New("cluster: request signature verification failed")
	}
	return nil
}

// FreshTimestamp reports whether unixSeconds is within window of now.
func FreshTimestamp(unixSeconds string, now time.Time, window time.Duration) bool {
	sec, err := strconv.ParseInt(strings.TrimSpace(unixSeconds), 10, 64)
	if err != nil {
		return false
	}
	diff := now.Sub(time.Unix(sec, 0))
	if diff < 0 {
		diff = -diff
	}
	return diff <= window
}
