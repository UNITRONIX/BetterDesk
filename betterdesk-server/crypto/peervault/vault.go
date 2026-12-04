// Package peervault encrypts recoverable org peer passwords at rest (AES-256-GCM).
// Used for centrally managed unattended presets (#367). Never log plaintext.
package peervault

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha512"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
)

const KeyIDV1 = "v1"

// KeyIDUserV1 marks ciphertext sealed for one account and one peer.
// It is not accepted by Open, so an org row cannot be swapped onto a user row.
const KeyIDUserV1 = "v1-user"

// Vault seals/opens peer credential plaintext with a server-side key.
type Vault struct {
	key   []byte
	keyID string
}

// New derives a 32-byte AES key from secret (SHA-512, first 32 bytes).
func New(secret string) (*Vault, error) {
	if len(secret) < 16 {
		return nil, errors.New("peervault: secret too short (min 16)")
	}
	sum := sha512.Sum512([]byte(secret))
	return &Vault{key: sum[0:32], keyID: KeyIDV1}, nil
}

// Seal encrypts plaintext; returns base64 nonce and ciphertext (separate columns).
func (v *Vault) Seal(plaintext string) (nonceB64, cipherB64, keyID string, err error) {
	return v.seal(plaintext, nil, KeyIDV1)
}

// SealAAD encrypts plaintext bound to aad (account id and peer id).
func (v *Vault) SealAAD(plaintext string, aad []byte) (nonceB64, cipherB64, keyID string, err error) {
	return v.seal(plaintext, aad, KeyIDUserV1)
}

func (v *Vault) seal(plaintext string, aad []byte, keyID string) (nonceB64, cipherB64, outKeyID string, err error) {
	if v == nil || len(v.key) == 0 {
		return "", "", "", errors.New("peervault: nil vault")
	}
	block, err := aes.NewCipher(v.key)
	if err != nil {
		return "", "", "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", "", "", err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", "", "", err
	}
	sealed := gcm.Seal(nil, nonce, []byte(plaintext), aad)
	return base64.RawURLEncoding.EncodeToString(nonce),
		base64.RawURLEncoding.EncodeToString(sealed),
		keyID,
		nil
}

// Open decrypts a row stored by Seal.
func (v *Vault) Open(nonceB64, cipherB64, keyID string) (string, error) {
	if v == nil || len(v.key) == 0 {
		return "", errors.New("peervault: nil vault")
	}
	if keyID != "" && keyID != v.keyID {
		return "", fmt.Errorf("peervault: unsupported key id %q", keyID)
	}
	return v.open(nonceB64, cipherB64, nil)
}

// OpenAAD decrypts a row stored by SealAAD. A different aad fails closed.
func (v *Vault) OpenAAD(nonceB64, cipherB64, keyID string, aad []byte) (string, error) {
	if v == nil || len(v.key) == 0 {
		return "", errors.New("peervault: nil vault")
	}
	if keyID != KeyIDUserV1 {
		return "", fmt.Errorf("peervault: unsupported key id %q", keyID)
	}
	return v.open(nonceB64, cipherB64, aad)
}

func (v *Vault) open(nonceB64, cipherB64 string, aad []byte) (string, error) {
	if v == nil || len(v.key) == 0 {
		return "", errors.New("peervault: nil vault")
	}
	nonce, err := base64.RawURLEncoding.DecodeString(nonceB64)
	if err != nil {
		return "", fmt.Errorf("peervault: nonce: %w", err)
	}
	ciphertext, err := base64.RawURLEncoding.DecodeString(cipherB64)
	if err != nil {
		return "", fmt.Errorf("peervault: ciphertext: %w", err)
	}
	block, err := aes.NewCipher(v.key)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	if len(nonce) != gcm.NonceSize() {
		return "", errors.New("peervault: bad nonce size")
	}
	plain, err := gcm.Open(nil, nonce, ciphertext, aad)
	if err != nil {
		return "", fmt.Errorf("peervault: open: %w", err)
	}
	return string(plain), nil
}
