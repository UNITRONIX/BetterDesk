// Package instancekeys manages the per-instance signing keys that authorise
// Quick Support agents built by one BetterDesk server.
//
// Why per instance, and why generated here
// ----------------------------------------
// A Quick Support agent must trust exactly one server: the one that built it.
// A signing key bundled with the client — or baked into a shared release — would
// let any operator of that release mint an agent another instance would accept.
// So each instance owns its own pair, generated on first use, stored beside the
// server key with 0600 permissions, and never written into a repository.
//
// Two independent keys:
//
//	profile  — signs the custom.txt an agent reads at startup
//	update   — signs the update manifest the agent installs from
//
// They are separate so a bug in profile signing cannot reach the update trust
// root. Both are attested by the server's rendezvous key, which clients already
// know from their connection profile, so an agent can bootstrap trust without a
// second out-of-band secret.
package instancekeys

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// Kind identifies which signature a key pair is used for.
type Kind string

const (
	// KindProfile signs the Quick Support connection profile (custom.txt).
	KindProfile Kind = "profile"
	// KindUpdate signs the update manifest an agent installs from.
	KindUpdate Kind = "update"
)

// Domain separation strings. A signature made for one purpose must never verify
// for another, even with the same key material.
const (
	profileAttestationContext = "betterdesk-qs-profile-key-v1"
	updateAttestationContext  = "betterdesk-qs-update-key-v1"
)

// Pair is one instance signing key pair.
type Pair struct {
	Kind       Kind
	PublicKey  ed25519.PublicKey
	privateKey ed25519.PrivateKey
}

// PublicKeyBase64 returns the base64 form agents pin.
func (p *Pair) PublicKeyBase64() string {
	if p == nil || len(p.PublicKey) == 0 {
		return ""
	}
	return base64.StdEncoding.EncodeToString(p.PublicKey)
}

// Sign returns a detached signature over msg.
func (p *Pair) Sign(msg []byte) ([]byte, error) {
	if p == nil || len(p.privateKey) != ed25519.PrivateKeySize {
		return nil, errors.New("instancekeys: key pair is not loaded")
	}
	return ed25519.Sign(p.privateKey, msg), nil
}

// Set holds both instance key pairs.
type Set struct {
	Profile *Pair
	Update  *Pair
}

// Manager owns the on-disk key material for one instance directory.
type Manager struct {
	dir  string
	mu   sync.RWMutex
	set  *Set
	load error
}

// fileStem maps a kind to its on-disk file stem.
func fileStem(kind Kind) (string, error) {
	switch kind {
	case KindProfile:
		return "instance-profile-signing", nil
	case KindUpdate:
		return "instance-update-signing", nil
	default:
		return "", fmt.Errorf("instancekeys: unknown key kind %q", kind)
	}
}

// NewManager prepares the manager. Keys are created on first Load so a server
// that never issues agents does not touch the disk.
func NewManager(dataDir string) *Manager {
	return &Manager{dir: dataDir}
}

// Dir reports the directory holding the key files (for diagnostics only; the
// private material itself is never exposed through this package's API).
func (m *Manager) Dir() string {
	if m == nil {
		return ""
	}
	return m.dir
}

// Load ensures both pairs exist, generating and persisting any that are missing.
// It is safe to call concurrently and idempotent across restarts.
func (m *Manager) Load() (*Set, error) {
	if m == nil {
		return nil, errors.New("instancekeys: manager is nil")
	}
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.set != nil {
		return m.set, nil
	}
	if m.load != nil {
		return nil, m.load
	}

	profile, err := loadOrCreate(m.dir, KindProfile)
	if err != nil {
		m.load = err
		return nil, err
	}
	update, err := loadOrCreate(m.dir, KindUpdate)
	if err != nil {
		m.load = err
		return nil, err
	}

	m.set = &Set{Profile: profile, Update: update}
	return m.set, nil
}

// Peek loads the key pairs only if both private key files already exist. It
// never generates or writes files, so read-only checks (cluster verify) do not
// materialize keys on an unapproved node.
func (m *Manager) Peek() (*Set, error) {
	if m == nil {
		return nil, errors.New("instancekeys: manager is nil")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.set != nil {
		return m.set, nil
	}
	if m.load != nil {
		return nil, m.load
	}
	var pairs []*Pair
	for _, kind := range []Kind{KindProfile, KindUpdate} {
		pair, err := readExisting(m.dir, kind)
		if err != nil {
			return nil, err
		}
		pairs = append(pairs, pair)
	}
	m.set = &Set{Profile: pairs[0], Update: pairs[1]}
	return m.set, nil
}

func readExisting(dir string, kind Kind) (*Pair, error) {
	if dir == "" {
		return nil, errors.New("instancekeys: data directory is not configured")
	}
	stem, err := fileStem(kind)
	if err != nil {
		return nil, err
	}
	privPath := filepath.Join(dir, stem+".key")
	data, err := os.ReadFile(privPath)
	if err != nil {
		return nil, err
	}
	pair, err := pairFromPrivateBase64(kind, strings.TrimSpace(string(data)))
	if err != nil {
		return nil, fmt.Errorf("instancekeys: %s: %w", privPath, err)
	}
	pubPath := filepath.Join(dir, stem+".pub")
	if pubData, err := os.ReadFile(pubPath); err == nil {
		expected, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(pubData)))
		if err == nil && !ed25519.PublicKey(expected).Equal(pair.PublicKey) {
			return nil, fmt.Errorf("instancekeys: %s does not match %s; restore the matching pair or remove both to regenerate",
				pubPath, privPath)
		}
	}
	return pair, nil
}

// loadOrCreate reads a pair from disk or generates one with 0600 permissions.
func loadOrCreate(dir string, kind Kind) (*Pair, error) {
	stem, err := fileStem(kind)
	if err != nil {
		return nil, err
	}
	if dir == "" {
		return nil, errors.New("instancekeys: data directory is not configured")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("instancekeys: cannot create %q: %w", dir, err)
	}

	privPath := filepath.Join(dir, stem+".key")
	pubPath := filepath.Join(dir, stem+".pub")

	if data, err := os.ReadFile(privPath); err == nil {
		pair, err := pairFromPrivateBase64(kind, strings.TrimSpace(string(data)))
		if err != nil {
			return nil, fmt.Errorf("instancekeys: %s: %w", privPath, err)
		}
		// The public file is a convenience copy; a mismatch means the directory
		// was tampered with or partially restored. Refuse rather than guess.
		if pubData, err := os.ReadFile(pubPath); err == nil {
			expected, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(pubData)))
			if err == nil && !ed25519.PublicKey(expected).Equal(pair.PublicKey) {
				return nil, fmt.Errorf(
					"instancekeys: %s does not match %s; restore the matching pair or remove both to regenerate",
					pubPath, privPath)
			}
		}
		return pair, nil
	} else if !os.IsNotExist(err) {
		return nil, fmt.Errorf("instancekeys: cannot read %q: %w", privPath, err)
	}

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("instancekeys: key generation failed: %w", err)
	}
	// Write the private key first with restrictive permissions so a crash cannot
	// leave a key pair whose public half is published but whose private half is
	// missing (which would silently rotate on the next start).
	if err := writeFile0600(privPath, base64.StdEncoding.EncodeToString(priv)); err != nil {
		return nil, err
	}
	if err := writeFile0600(pubPath, base64.StdEncoding.EncodeToString(pub)); err != nil {
		return nil, err
	}
	return &Pair{Kind: kind, PublicKey: pub, privateKey: priv}, nil
}

func writeFile0600(path, value string) error {
	if err := os.WriteFile(path, []byte(value+"\n"), 0o600); err != nil {
		return fmt.Errorf("instancekeys: cannot write %q: %w", path, err)
	}
	// os.WriteFile honours the mode only on creation; enforce it for an existing
	// file too, so a loosened permission never survives a restart.
	if err := os.Chmod(path, 0o600); err != nil {
		return fmt.Errorf("instancekeys: cannot secure %q: %w", path, err)
	}
	return nil
}

func pairFromPrivateBase64(kind Kind, encoded string) (*Pair, error) {
	raw, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return nil, fmt.Errorf("invalid base64: %w", err)
	}
	if len(raw) != ed25519.PrivateKeySize {
		return nil, fmt.Errorf("invalid private key size %d (expected %d)", len(raw), ed25519.PrivateKeySize)
	}
	priv := ed25519.PrivateKey(raw)
	pub, ok := priv.Public().(ed25519.PublicKey)
	if !ok {
		return nil, errors.New("private key has no usable public half")
	}
	return &Pair{Kind: kind, PublicKey: pub, privateKey: priv}, nil
}

// AttestationContext returns the domain-separated message a server signs to
// vouch for an instance key. Binding the instance host and the key keeps an
// attestation from being replayed against a different server.
func AttestationContext(kind Kind, instanceHost, publicKeyBase64 string) []byte {
	switch kind {
	case KindUpdate:
		return []byte(updateAttestationContext + "\x00" + instanceHost + "\x00" + publicKeyBase64)
	default:
		return []byte(profileAttestationContext + "\x00" + instanceHost + "\x00" + publicKeyBase64)
	}
}

// VerifyAttestation checks a rendezvous-key signature over an instance key.
// Used by tests and by the console before trusting a key it did not create.
func VerifyAttestation(
	rendezvousPublic ed25519.PublicKey,
	kind Kind,
	instanceHost string,
	instanceKeyBase64 string,
	signature []byte,
) bool {
	if len(rendezvousPublic) != ed25519.PublicKeySize || len(signature) != ed25519.SignatureSize {
		return false
	}
	return ed25519.Verify(
		rendezvousPublic,
		AttestationContext(kind, instanceHost, instanceKeyBase64),
		signature,
	)
}

// PrivateKeyBase64 returns the base64 form used for cluster-identity sealing.
func (p *Pair) PrivateKeyBase64() string {
	if p == nil || len(p.privateKey) != ed25519.PrivateKeySize {
		return ""
	}
	return base64.StdEncoding.EncodeToString(p.privateKey)
}

// Install materializes the given private keys into the instance directory.
// Existing files must match the supplied keys; a mismatch is an error so a
// node can never silently keep a different identity from the cluster.
func (m *Manager) Install(profilePrivB64, updatePrivB64 string) (*Set, error) {
	if m == nil {
		return nil, errors.New("instancekeys: manager is nil")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	profile, err := pairFromPrivateBase64(KindProfile, strings.TrimSpace(profilePrivB64))
	if err != nil {
		return nil, fmt.Errorf("instancekeys: cluster profile key: %w", err)
	}
	update, err := pairFromPrivateBase64(KindUpdate, strings.TrimSpace(updatePrivB64))
	if err != nil {
		return nil, fmt.Errorf("instancekeys: cluster update key: %w", err)
	}
	for _, pair := range []*Pair{profile, update} {
		stem, err := fileStem(pair.Kind)
		if err != nil {
			return nil, err
		}
		if err := os.MkdirAll(m.dir, 0o700); err != nil {
			return nil, fmt.Errorf("instancekeys: cannot create %q: %w", m.dir, err)
		}
		privPath := filepath.Join(m.dir, stem+".key")
		pubPath := filepath.Join(m.dir, stem+".pub")
		if data, err := os.ReadFile(privPath); err == nil {
			existing, err := pairFromPrivateBase64(pair.Kind, strings.TrimSpace(string(data)))
			if err != nil {
				return nil, fmt.Errorf("instancekeys: %s: %w", privPath, err)
			}
			if !ed25519.PublicKey(existing.PublicKey).Equal(pair.PublicKey) {
				return nil, fmt.Errorf("cluster identity mismatch: local %s key %s does not match cluster key %s",
					pair.Kind, existing.PublicKeyBase64(), pair.PublicKeyBase64())
			}
		} else if os.IsNotExist(err) {
			if err := writeFile0600(privPath, base64.StdEncoding.EncodeToString(pair.privateKey)); err != nil {
				return nil, err
			}
		} else {
			return nil, fmt.Errorf("instancekeys: cannot read %q: %w", privPath, err)
		}
		if err := writeFile0600(pubPath, base64.StdEncoding.EncodeToString(pair.PublicKey)); err != nil {
			return nil, err
		}
	}
	m.set = &Set{Profile: profile, Update: update}
	m.load = nil
	return m.set, nil
}
