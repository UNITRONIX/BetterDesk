// Package cluster implements multi-instance coordination for BetterDesk
// servers sharing one PostgreSQL database: sealed cluster identity, instance
// registration/heartbeat, leases, cross-instance events and authorization.
package cluster

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"

	"github.com/unitronix/betterdesk-server/crypto"
	"github.com/unitronix/betterdesk-server/crypto/configvault"
	"github.com/unitronix/betterdesk-server/crypto/instancekeys"
	"github.com/unitronix/betterdesk-server/db"
)

const (
	identityStore = "cluster_identity"
	identityKey   = "singleton"
)

// sealedIdentity is the secret material shared by every cluster instance.
type sealedIdentity struct {
	ServerPrivateKey  string `json:"server_private_key"`
	ProfilePrivateKey string `json:"profile_private_key"`
	UpdatePrivateKey  string `json:"update_private_key"`
	APIKey            string `json:"api_key"`
	JWTSecret         string `json:"jwt_secret"`
}

// IdentityOptions configures EnsureIdentity.
type IdentityOptions struct {
	DB           db.Database
	KeyFile      string
	Codec        *configvault.Codec
	APIKeyEnv    string
	JWTSecretEnv string
	InstanceID   string
}

// IdentityResult carries the material a running instance needs after identity
// resolution.
type IdentityResult struct {
	KeyPair      *crypto.KeyPair
	Manager      *instancekeys.Manager
	InstanceKeys *instancekeys.Set
	APIKey       string
	JWTSecret    string
	Created      bool
}

func fingerprintPublicKey(b64 string) string {
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(b64))
	if err != nil || len(raw) == 0 {
		return ""
	}
	// Short stable fingerprint for error messages (never secrets).
	h := hex.EncodeToString(raw)
	if len(h) > 16 {
		h = h[:16]
	}
	return h
}

func randomHex(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func keyDir(keyFile string) string {
	dir := filepath.Dir(keyFile)
	if dir == "" {
		return "."
	}
	return dir
}

func writeAPIKeyFile(keyFile, apiKey string) error {
	path := filepath.Join(keyDir(keyFile), ".api_key")
	if err := os.WriteFile(path, []byte(apiKey+"\n"), 0o600); err != nil {
		return err
	}
	return os.Chmod(path, 0o600)
}

func readLocalAPIKey(keyFile string) string {
	data, err := os.ReadFile(filepath.Join(keyDir(keyFile), ".api_key"))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(data))
}

// EnsureIdentity resolves the cluster-wide identity. On a fresh cluster the
// local keys and secrets are sealed into the database by the first instance;
// every later instance must match the sealed public keys or startup fails.
func EnsureIdentity(opts IdentityOptions) (*IdentityResult, error) {
	store, ok := opts.DB.(db.ClusterStore)
	if !ok {
		return nil, errors.New("cluster: database does not support cluster storage")
	}
	if opts.Codec == nil || !opts.Codec.WritesEnabled() {
		return nil, errors.New("cluster: master key is required to seal or open cluster identity")
	}
	mgr := instancekeys.NewManager(keyDir(opts.KeyFile))

	existing, err := store.GetClusterIdentity()
	if err != nil && !errors.Is(err, db.ErrClusterNoIdentity) {
		return nil, err
	}
	if existing != nil {
		return applySealedIdentity(opts, store, mgr, existing)
	}

	// First instance: collect local material (generate what is missing).
	if err := os.MkdirAll(keyDir(opts.KeyFile), 0o700); err != nil {
		return nil, fmt.Errorf("cluster: create key directory: %w", err)
	}
	kp, err := crypto.LoadKeyPair(opts.KeyFile)
	if err != nil {
		if !os.IsNotExist(err) {
			return nil, fmt.Errorf("cluster: load server key: %w", err)
		}
		kp, err = crypto.LoadOrGenerateKeyPair(opts.KeyFile)
		if err != nil {
			return nil, fmt.Errorf("cluster: generate server key: %w", err)
		}
	}
	set, err := mgr.Load()
	if err != nil {
		return nil, fmt.Errorf("cluster: load instance signing keys: %w", err)
	}

	apiKey := strings.TrimSpace(opts.APIKeyEnv)
	if apiKey == "" {
		apiKey, _ = opts.DB.GetConfig("api_key")
	}
	if apiKey == "" {
		apiKey = readLocalAPIKey(opts.KeyFile)
	}
	if apiKey == "" {
		apiKey, err = randomHex(32)
		if err != nil {
			return nil, fmt.Errorf("cluster: generate api key: %w", err)
		}
	}
	jwtSecret := strings.TrimSpace(opts.JWTSecretEnv)
	if jwtSecret == "" {
		jwtSecret, _ = opts.DB.GetConfig("jwt_secret")
	}
	if jwtSecret == "" {
		jwtSecret, err = randomHex(32)
		if err != nil {
			return nil, fmt.Errorf("cluster: generate jwt secret: %w", err)
		}
	}

	payload := sealedIdentity{
		ServerPrivateKey:  kp.PrivateKeyBase64(),
		ProfilePrivateKey: set.Profile.PrivateKeyBase64(),
		UpdatePrivateKey:  set.Update.PrivateKeyBase64(),
		APIKey:            apiKey,
		JWTSecret:         jwtSecret,
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	sealed, err := opts.Codec.Seal(identityStore, identityKey, string(raw))
	if err != nil {
		return nil, fmt.Errorf("cluster: seal identity: %w", err)
	}
	row := &db.ClusterIdentity{
		ServerPublicKey:   kp.PublicKeyBase64(),
		ProfilePublicKey:  set.Profile.PublicKeyBase64(),
		UpdatePublicKey:   set.Update.PublicKeyBase64(),
		SealedPayload:     sealed,
		MasterKeyID:       opts.Codec.KeyID(),
		UpdatedByInstance: opts.InstanceID,
	}
	created, err := store.InsertClusterIdentityIfAbsent(row)
	if err != nil {
		return nil, err
	}
	if !created {
		// Another instance won the race. Apply its identity; a different local
		// key is a mismatch and must stop this instance.
		winner, err := store.GetClusterIdentity()
		if err != nil {
			return nil, err
		}
		return applySealedIdentity(opts, store, mgr, winner)
	}
	if err := syncIdentitySecrets(opts.DB, apiKey, jwtSecret); err != nil {
		return nil, err
	}
	if err := writeAPIKeyFile(opts.KeyFile, apiKey); err != nil {
		log.Printf("cluster: WARN: could not write .api_key: %v", err)
	}
	log.Printf("cluster: sealed new cluster identity (server key fingerprint %s)", fingerprintPublicKey(kp.PublicKeyBase64()))
	return &IdentityResult{
		KeyPair:      kp,
		Manager:      mgr,
		InstanceKeys: set,
		APIKey:       apiKey,
		JWTSecret:    jwtSecret,
		Created:      true,
	}, nil
}

func applySealedIdentity(opts IdentityOptions, store db.ClusterStore, mgr *instancekeys.Manager, row *db.ClusterIdentity) (*IdentityResult, error) {
	payloadPtr, err := openSealedIdentity(opts.Codec, row)
	if err != nil {
		return nil, err
	}
	payload := *payloadPtr
	sealedKP, err := crypto.LoadKeyPairFromBase64(payload.ServerPrivateKey)
	if err != nil {
		return nil, fmt.Errorf("cluster: sealed server key invalid: %w", err)
	}

	// Server key: missing file is materialized from the sealed payload; an
	// existing different file stops startup.
	localKP, err := crypto.LoadKeyPair(opts.KeyFile)
	if err != nil {
		if !os.IsNotExist(err) {
			return nil, fmt.Errorf("cluster: load local server key: %w", err)
		}
		if err := crypto.SaveKeyPair(opts.KeyFile, sealedKP); err != nil {
			return nil, fmt.Errorf("cluster: materialize server key: %w", err)
		}
		localKP = sealedKP
		log.Printf("cluster: materialized server key from sealed cluster identity")
	} else if localKP.PublicKeyBase64() != sealedKP.PublicKeyBase64() {
		return nil, fmt.Errorf(
			"cluster identity mismatch: local server key %s (fingerprint %s) does not match cluster key %s (fingerprint %s); restore the cluster key files or join as a new instance with an empty key directory",
			localKP.PublicKeyBase64(), fingerprintPublicKey(localKP.PublicKeyBase64()),
			sealedKP.PublicKeyBase64(), fingerprintPublicKey(sealedKP.PublicKeyBase64()))
	}

	set, err := mgr.Install(payload.ProfilePrivateKey, payload.UpdatePrivateKey)
	if err != nil {
		return nil, fmt.Errorf("cluster: %w", err)
	}
	if row.ProfilePublicKey != "" && set.Profile.PublicKeyBase64() != row.ProfilePublicKey {
		return nil, fmt.Errorf("cluster: sealed profile key does not match recorded public key")
	}
	if row.UpdatePublicKey != "" && set.Update.PublicKeyBase64() != row.UpdatePublicKey {
		return nil, fmt.Errorf("cluster: sealed update key does not match recorded public key")
	}
	if env := strings.TrimSpace(opts.APIKeyEnv); env != "" && env != payload.APIKey {
		return nil, errors.New("cluster: API_KEY environment value does not match the sealed cluster API key")
	}
	if env := strings.TrimSpace(opts.JWTSecretEnv); env != "" && env != payload.JWTSecret {
		return nil, errors.New("cluster: JWT_SECRET environment value does not match the sealed cluster JWT secret")
	}
	if err := syncIdentitySecrets(opts.DB, payload.APIKey, payload.JWTSecret); err != nil {
		return nil, err
	}
	if err := writeAPIKeyFile(opts.KeyFile, payload.APIKey); err != nil {
		log.Printf("cluster: WARN: could not write .api_key: %v", err)
	}
	return &IdentityResult{
		KeyPair:      localKP,
		Manager:      mgr,
		InstanceKeys: set,
		APIKey:       payload.APIKey,
		JWTSecret:    payload.JWTSecret,
		Created:      false,
	}, nil
}

// VerifyIdentityCodec checks that the sealed cluster identity is present and
// can be opened with the supplied master-key codec. It never materializes key
// files and never returns secret material.
func VerifyIdentityCodec(store db.ClusterStore, codec *configvault.Codec) (*db.ClusterIdentity, error) {
	if store == nil {
		return nil, errors.New("cluster: database does not support cluster storage")
	}
	if codec == nil || !codec.WritesEnabled() {
		return nil, errors.New("cluster: master key is required to open cluster identity")
	}
	row, err := store.GetClusterIdentity()
	if err != nil {
		return nil, err
	}
	if _, err := openSealedIdentity(codec, row); err != nil {
		return nil, err
	}
	return row, nil
}

func openSealedIdentity(codec *configvault.Codec, row *db.ClusterIdentity) (*sealedIdentity, error) {
	if row == nil {
		return nil, db.ErrClusterNoIdentity
	}
	raw, err := codec.Open(identityStore, identityKey, row.SealedPayload)
	if err != nil {
		return nil, fmt.Errorf("cluster: cannot decrypt sealed identity with the loaded master key (key id %q): %w", codec.KeyID(), err)
	}
	var payload sealedIdentity
	if err := json.Unmarshal([]byte(raw), &payload); err != nil {
		return nil, fmt.Errorf("cluster: decode sealed identity: %w", err)
	}
	kp, err := crypto.LoadKeyPairFromBase64(payload.ServerPrivateKey)
	if err != nil {
		return nil, fmt.Errorf("cluster: sealed server key invalid: %w", err)
	}
	if row.ServerPublicKey != "" && kp.PublicKeyBase64() != row.ServerPublicKey {
		return nil, fmt.Errorf("cluster: sealed server key does not match recorded public key")
	}
	return &payload, nil
}

// ResyncIdentitySecrets rewrites the shared api_key/jwt_secret configuration
// rows from the sealed cluster identity.
func ResyncIdentitySecrets(database db.Database, codec *configvault.Codec) error {
	store, ok := database.(db.ClusterStore)
	if !ok {
		return errors.New("cluster: database does not support cluster storage")
	}
	row, err := store.GetClusterIdentity()
	if err != nil {
		return err
	}
	payload, err := openSealedIdentity(codec, row)
	if err != nil {
		return err
	}
	return syncIdentitySecrets(database, payload.APIKey, payload.JWTSecret)
}

// RotateSharedSecrets replaces the shared API key and JWT secret inside the
// sealed cluster identity without rotating the client-pinned server key.
// Running instances keep their previously loaded values until restarted; the
// installer/operator restarts them after a compromised-node revoke.
func RotateSharedSecrets(database db.Database, codec *configvault.Codec, instanceID string) (string, error) {
	store, ok := database.(db.ClusterStore)
	if !ok {
		return "", errors.New("cluster: database does not support cluster storage")
	}
	if codec == nil || !codec.WritesEnabled() {
		return "", errors.New("cluster: master key is required to rotate cluster secrets")
	}
	row, err := store.GetClusterIdentity()
	if err != nil {
		return "", err
	}
	payload, err := openSealedIdentity(codec, row)
	if err != nil {
		return "", err
	}
	apiKey, err := randomHex(32)
	if err != nil {
		return "", err
	}
	jwtSecret, err := randomHex(32)
	if err != nil {
		return "", err
	}
	payload.APIKey = apiKey
	payload.JWTSecret = jwtSecret
	raw, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	sealed, err := codec.Seal(identityStore, identityKey, string(raw))
	if err != nil {
		return "", fmt.Errorf("cluster: seal rotated identity: %w", err)
	}
	row.SealedPayload = sealed
	row.MasterKeyID = codec.KeyID()
	row.UpdatedByInstance = instanceID
	if err := store.UpdateClusterIdentity(row); err != nil {
		return "", err
	}
	if err := syncIdentitySecrets(database, apiKey, jwtSecret); err != nil {
		return "", err
	}
	return row.ServerPublicKey, nil
}

// syncIdentitySecrets keeps the shared server_config rows aligned with the
// sealed cluster identity so every component on every node uses one secret.
func syncIdentitySecrets(database db.Database, apiKey, jwtSecret string) error {
	for _, kv := range [][2]string{{"api_key", apiKey}, {"jwt_secret", jwtSecret}} {
		existing, err := database.GetConfig(kv[0])
		if err != nil {
			return err
		}
		if existing != kv[1] {
			if err := database.SetConfig(kv[0], kv[1]); err != nil {
				return err
			}
		}
	}
	return nil
}
