package clientbuild

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
)

// ClientConfigSchemaVersion versions the connection config contract consumed by
// the BetterDesk Client setup helpers (DPAPI / secret-tool / macOS keychain).
const ClientConfigSchemaVersion = 1

// ClientConnectionConfig is the server-side connection contract baked into helpdesk
// client packages. It carries public information only — no company data (company
// binding happens through the download token link) and no secrets.
type ClientConnectionConfig struct {
	SchemaVersion    int    `json:"schema_version"`
	ServerURL        string `json:"server_url"`
	APIURL           string `json:"api_url"`
	RelayURL         string `json:"relay_url,omitempty"`
	RendezvousServer string `json:"rendezvous_server,omitempty"`
	KeyID            string `json:"key_id"`
	ServerPublicKey  string `json:"server_public_key"`
	ClientRelease    string `json:"client_release,omitempty"`
	TokenEpoch       int64  `json:"token_epoch"`
	UpdatePublicKey  string `json:"update_public_key,omitempty"`
	GeneratedAt      string `json:"generated_at"`
	IncomingOnly     bool   `json:"incoming_only"`
}

// ConfigRequest describes what the operator wants baked into the packages.
type ConfigRequest struct {
	ServerURL        string
	APIURL           string
	RelayURL         string
	RendezvousServer string
	ClientRelease    string
	IncomingOnly     bool
}

// SignedClientConfig is the generated config plus its server-key signature.
// Signed is base64 of the NaCl combined form [64-byte signature][canonical JSON],
// the same shape clients already accept in custom.txt.
type SignedClientConfig struct {
	SchemaVersion   int                    `json:"schema_version"`
	KeyID           string                 `json:"key_id"`
	ServerPublicKey string                 `json:"server_public_key"`
	UpdatePublicKey string                 `json:"update_public_key,omitempty"`
	Signed          string                 `json:"signed"`
	Config          ClientConnectionConfig `json:"config"`
}

// GenerateClientConfig builds, canonicalizes and signs the connection config with
// the server key. The private key never leaves the process; only the signature and
// public key are returned.
func (m *Manager) GenerateClientConfig(req ConfigRequest) (*SignedClientConfig, error) {
	if m.opts.ServerKey == nil {
		return nil, errors.New("clientbuild: server key is required to sign client configs")
	}
	serverURL, err := sanitizeConfigField("server_url", req.ServerURL, true)
	if err != nil {
		return nil, err
	}
	apiURL, err := sanitizeConfigField("api_url", req.APIURL, true)
	if err != nil {
		return nil, err
	}
	relayURL, err := sanitizeConfigField("relay_url", req.RelayURL, false)
	if err != nil {
		return nil, err
	}
	rendezvous, err := sanitizeConfigField("rendezvous_server", req.RendezvousServer, false)
	if err != nil {
		return nil, err
	}
	epoch, err := m.opts.Store.GetClientTokenEpoch()
	if err != nil {
		return nil, err
	}

	cfg := ClientConnectionConfig{
		SchemaVersion:    ClientConfigSchemaVersion,
		ServerURL:        serverURL,
		APIURL:           apiURL,
		RelayURL:         relayURL,
		RendezvousServer: rendezvous,
		KeyID:            serverKeyID(m.opts.ServerKey.PublicKeyBase64()),
		ServerPublicKey:  m.opts.ServerKey.PublicKeyBase64(),
		ClientRelease:    strings.TrimSpace(req.ClientRelease),
		TokenEpoch:       epoch,
		UpdatePublicKey:  m.instanceUpdatePublicKey(),
		GeneratedAt:      utcNow(),
		IncomingOnly:     req.IncomingOnly,
	}

	canonical, err := canonicalJSON(cfg)
	if err != nil {
		return nil, err
	}
	signature := ed25519.Sign(m.opts.ServerKey.PrivateKey, canonical)
	combined := make([]byte, 0, len(signature)+len(canonical))
	combined = append(combined, signature...)
	combined = append(combined, canonical...)

	return &SignedClientConfig{
		SchemaVersion:   ClientConfigSchemaVersion,
		KeyID:           cfg.KeyID,
		ServerPublicKey: cfg.ServerPublicKey,
		UpdatePublicKey: cfg.UpdatePublicKey,
		Signed:          base64.StdEncoding.EncodeToString(combined),
		Config:          cfg,
	}, nil
}

// VerifySignedClientConfig validates the combined signature blob against the
// server public key and returns the decoded config. Used by tests and documents
// the read contract for the external client repository setup helpers.
func VerifySignedClientConfig(serverPublicKeyB64, signedB64 string) (*ClientConnectionConfig, error) {
	raw, err := base64.StdEncoding.DecodeString(signedB64)
	if err != nil {
		return nil, errors.New("clientbuild: signed config is not base64")
	}
	if len(raw) <= ed25519.SignatureSize {
		return nil, errors.New("clientbuild: signed config is truncated")
	}
	pub, err := base64.StdEncoding.DecodeString(serverPublicKeyB64)
	if err != nil || len(pub) != ed25519.PublicKeySize {
		return nil, errors.New("clientbuild: server public key must be base64 of 32 bytes")
	}
	signature := raw[:ed25519.SignatureSize]
	canonical := raw[ed25519.SignatureSize:]
	if !ed25519.Verify(ed25519.PublicKey(pub), canonical, signature) {
		return nil, errors.New("clientbuild: signed config verification failed")
	}
	cfg := &ClientConnectionConfig{}
	if err := json.Unmarshal(canonical, cfg); err != nil {
		return nil, fmt.Errorf("clientbuild: signed config parse: %w", err)
	}
	if cfg.SchemaVersion != ClientConfigSchemaVersion {
		return nil, fmt.Errorf("clientbuild: unsupported config schema %d", cfg.SchemaVersion)
	}
	return cfg, nil
}

func (m *Manager) instanceUpdatePublicKey() string {
	if m.opts.InstanceKeys == nil {
		return ""
	}
	set, err := m.opts.InstanceKeys.Load()
	if err != nil || set == nil || set.Update == nil {
		return ""
	}
	return set.Update.PublicKeyBase64()
}

// serverKeyID fingerprints the server public key so operators can tell which
// key signed a config without exposing key material.
func serverKeyID(publicKeyB64 string) string {
	sum := sha256.Sum256([]byte(publicKeyB64))
	return hex.EncodeToString(sum[:])[:16]
}

func sanitizeConfigField(name, value string, required bool) (string, error) {
	// Inspect the raw value first: TrimSpace would silently drop trailing
	// control characters like "\n".
	for _, r := range value {
		if r < 0x20 || r == 0x7f {
			return "", fmt.Errorf("clientbuild: config field %s contains control characters", name)
		}
	}
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		if required {
			return "", fmt.Errorf("clientbuild: config field %s is required", name)
		}
		return "", nil
	}
	if strings.ContainsAny(trimmed, " \t") {
		return "", fmt.Errorf("clientbuild: config field %s contains whitespace", name)
	}
	return trimmed, nil
}

// canonicalJSON marshals with sorted object keys and no extra whitespace so the
// same config always produces the same bytes to sign (parity with the api package).
func canonicalJSON(value any) ([]byte, error) {
	var buf bytes.Buffer
	if err := writeCanonical(&buf, value); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func writeCanonical(buf *bytes.Buffer, value any) error {
	switch typed := value.(type) {
	case map[string]any:
		keys := make([]string, 0, len(typed))
		for key := range typed {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		buf.WriteByte('{')
		for i, key := range keys {
			if i > 0 {
				buf.WriteByte(',')
			}
			encodedKey, err := json.Marshal(key)
			if err != nil {
				return err
			}
			buf.Write(encodedKey)
			buf.WriteByte(':')
			if err := writeCanonical(buf, typed[key]); err != nil {
				return err
			}
		}
		buf.WriteByte('}')
	case []any:
		buf.WriteByte('[')
		for i, item := range typed {
			if i > 0 {
				buf.WriteByte(',')
			}
			if err := writeCanonical(buf, item); err != nil {
				return err
			}
		}
		buf.WriteByte(']')
	default:
		encoded, err := json.Marshal(typed)
		if err != nil {
			return err
		}
		buf.Write(encoded)
	}
	return nil
}
