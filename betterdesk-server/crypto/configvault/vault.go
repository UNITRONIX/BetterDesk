// Package configvault encrypts configuration values at rest (AES-256-GCM).
// Values are sealed per store and per key, so a ciphertext copied to another
// row or table fails to open. Never log decrypted values or key material.
package configvault

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

const (
	// ValuePrefix marks a sealed value. Anything else is plaintext.
	ValuePrefix = "enc:v1:"
	// KeySize is the AES-256 key length.
	KeySize  = 32
	keyIDLen = 8
	// EnvMasterKey overrides the key file (useful for containers and tests).
	EnvMasterKey = "BETTERDESK_MASTER_KEY"
	// EnvMasterKeyPrevious is accepted read-only for one release after a rotation.
	EnvMasterKeyPrevious = "BETTERDESK_MASTER_KEY_PREVIOUS"
	// EnvMasterKeyNext supplies the rotation target for -rotate-config-key.
	EnvMasterKeyNext = "BETTERDESK_MASTER_KEY_NEXT"
	// FileName is the on-disk key file inside the server key directory.
	FileName = "master.key"
)

// IsSealed reports whether a stored value carries the encryption envelope.
func IsSealed(value string) bool {
	return strings.HasPrefix(value, ValuePrefix)
}

// Key is a 32-byte master key with its stable short identifier.
type Key struct {
	raw []byte
	id  string
}

// NewKey validates and wraps raw key bytes.
func NewKey(raw []byte) (Key, error) {
	if len(raw) != KeySize {
		return nilKey(), fmt.Errorf("configvault: key must be %d bytes, got %d", KeySize, len(raw))
	}
	sum := sha256.Sum256(raw)
	buf := make([]byte, KeySize)
	copy(buf, raw)
	return Key{raw: buf, id: hex.EncodeToString(sum[:])[:keyIDLen]}, nil
}

func nilKey() Key { return Key{} }

// ID returns the first 8 hex characters of SHA-256(key).
func (k Key) ID() string { return k.id }

// Valid reports whether the key was initialized.
func (k Key) Valid() bool { return len(k.raw) == KeySize }

// Encode renders the key as standard base64 for master.key and env exports.
func (k Key) Encode() string { return base64.StdEncoding.EncodeToString(k.raw) }

// ParseKey accepts base64 (standard or URL, padded or not), 64 hex characters,
// or exactly 32 raw bytes.
func ParseKey(s string) (Key, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return nilKey(), errors.New("configvault: empty master key")
	}
	if raw, err := base64.StdEncoding.DecodeString(s); err == nil && len(raw) == KeySize {
		return NewKey(raw)
	}
	if raw, err := base64.RawStdEncoding.DecodeString(s); err == nil && len(raw) == KeySize {
		return NewKey(raw)
	}
	if raw, err := base64.URLEncoding.DecodeString(s); err == nil && len(raw) == KeySize {
		return NewKey(raw)
	}
	if raw, err := base64.RawURLEncoding.DecodeString(s); err == nil && len(raw) == KeySize {
		return NewKey(raw)
	}
	if len(s) == 2*KeySize {
		if raw, err := hex.DecodeString(s); err == nil {
			return NewKey(raw)
		}
	}
	if len(s) == KeySize {
		return NewKey([]byte(s))
	}
	return nilKey(), errors.New("configvault: master key must be 32 bytes encoded as base64, 64 hex characters, or a raw 32-byte string")
}

// LoadFromEnv reads EnvMasterKey. The bool reports whether it was set.
func LoadFromEnv() (Key, bool, error) {
	raw := strings.TrimSpace(os.Getenv(EnvMasterKey))
	if raw == "" {
		return nilKey(), false, nil
	}
	key, err := ParseKey(raw)
	return key, true, err
}

// LoadFile reads and validates master.key. On Unix a group/world-readable key
// file is rejected; the installer hardens the mode to 0600.
func LoadFile(path string) (Key, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nilKey(), err
	}
	if runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0 {
		return nilKey(), fmt.Errorf("configvault: %s is readable by group/others (mode %04o); run chmod 600", path, info.Mode().Perm())
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nilKey(), err
	}
	return ParseKey(string(data))
}

// Resolve loads the master key from the environment first and then keydir/master.key.
func Resolve(keydir string) (key Key, source string, err error) {
	if key, ok, err := LoadFromEnv(); ok {
		if err != nil {
			return nilKey(), "env", err
		}
		return key, "env", nil
	}
	path := filepath.Join(keydir, FileName)
	key, err = LoadFile(path)
	if err != nil {
		return nilKey(), "", err
	}
	return key, path, nil
}

// SaveFile writes a new master key atomically with mode 0600. When overwrite
// is false an existing file is never clobbered (first-run safety).
func SaveFile(path string, key Key, overwrite bool) error {
	if !key.Valid() {
		return errors.New("configvault: cannot save an invalid key")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	flags := os.O_WRONLY | os.O_CREATE | os.O_EXCL
	if overwrite {
		flags = os.O_WRONLY | os.O_CREATE | os.O_TRUNC
	}
	f, err := os.OpenFile(path, flags, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.WriteString(key.Encode() + "\n"); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Chmod(path, 0o600)
}

// GenerateKey creates a random master key.
func GenerateKey() (Key, error) {
	raw := make([]byte, KeySize)
	if _, err := io.ReadFull(rand.Reader, raw); err != nil {
		return nilKey(), err
	}
	return NewKey(raw)
}

// Codec seals and opens store values. Seal is a no-op while writes are
// disabled, which is how "off" mode keeps storing plaintext while still
// reading previously sealed rows.
type Codec struct {
	current     Key
	previous    []Key
	writeSealed bool
}

// NewCodec builds a codec that seals with current and accepts previous keys on
// reads. Writes are enabled by default.
func NewCodec(current Key, previous ...Key) *Codec {
	return &Codec{current: current, previous: previous, writeSealed: true}
}

// EnableWrites controls whether Seal encrypts new values.
func (c *Codec) EnableWrites(enabled bool) { c.writeSealed = enabled }

// WritesEnabled reports whether new values are sealed.
func (c *Codec) WritesEnabled() bool { return c.writeSealed }

// KeyID returns the id of the current key.
func (c *Codec) KeyID() string {
	if c == nil {
		return ""
	}
	return c.current.ID()
}

// AcceptsKeyID reports whether the id belongs to the current or a previous key.
func (c *Codec) AcceptsKeyID(id string) bool {
	if c == nil {
		return false
	}
	if c.current.ID() == id {
		return true
	}
	for _, k := range c.previous {
		if k.ID() == id {
			return true
		}
	}
	return false
}

func aad(store, key string) []byte {
	return []byte("betterdesk:" + store + ":" + key)
}

// Seal encrypts plaintext for the given store key. Empty values stay empty.
// A value that is already sealed with an accepted key is returned unchanged so
// migrations can be retried safely.
func (c *Codec) Seal(store, key, plaintext string) (string, error) {
	if c == nil || !c.current.Valid() {
		return "", errors.New("configvault: no master key loaded")
	}
	if !c.writeSealed || plaintext == "" {
		return plaintext, nil
	}
	if IsSealed(plaintext) {
		if _, err := c.Open(store, key, plaintext); err == nil {
			return plaintext, nil
		}
	}
	block, err := aes.NewCipher(c.current.raw)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", err
	}
	sealed := gcm.Seal(nil, nonce, []byte(plaintext), aad(store, key))
	return ValuePrefix + c.current.ID() + ":" +
		base64.RawURLEncoding.EncodeToString(nonce) + ":" +
		base64.RawURLEncoding.EncodeToString(sealed), nil
}

// Open decrypts a stored value. Plaintext passes through unchanged.
func (c *Codec) Open(store, key, value string) (string, error) {
	if !IsSealed(value) {
		return value, nil
	}
	if c == nil {
		return "", errors.New("configvault: value is encrypted but no master key is loaded")
	}
	kid, nonceB64, cipherB64, err := splitEnvelope(value)
	if err != nil {
		return "", err
	}
	nonce, err := base64.RawURLEncoding.DecodeString(nonceB64)
	if err != nil {
		return "", fmt.Errorf("configvault: bad nonce: %w", err)
	}
	ciphertext, err := base64.RawURLEncoding.DecodeString(cipherB64)
	if err != nil {
		return "", fmt.Errorf("configvault: bad ciphertext: %w", err)
	}
	var lastErr error
	for _, k := range append([]Key{c.current}, c.previous...) {
		if k.ID() != kid {
			continue
		}
		plain, err := openWithKey(k, nonce, ciphertext, aad(store, key))
		if err != nil {
			lastErr = err
			continue
		}
		return plain, nil
	}
	if lastErr != nil {
		return "", fmt.Errorf("configvault: open %s/%s: %w", store, key, lastErr)
	}
	return "", fmt.Errorf("configvault: value for %s/%s was sealed with unknown key %q", store, key, kid)
}

func openWithKey(k Key, nonce, ciphertext, aad []byte) (string, error) {
	block, err := aes.NewCipher(k.raw)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	if len(nonce) != gcm.NonceSize() {
		return "", errors.New("bad nonce size")
	}
	plain, err := gcm.Open(nil, nonce, ciphertext, aad)
	if err != nil {
		return "", err
	}
	return string(plain), nil
}

func splitEnvelope(value string) (kid, nonce, ciphertext string, err error) {
	parts := strings.SplitN(value, ":", 5)
	if len(parts) != 5 || parts[0] != "enc" || parts[1] != "v1" {
		return "", "", "", errors.New("configvault: unsupported value envelope")
	}
	if parts[2] == "" || parts[3] == "" || parts[4] == "" {
		return "", "", "", errors.New("configvault: incomplete value envelope")
	}
	return parts[2], parts[3], parts[4], nil
}
