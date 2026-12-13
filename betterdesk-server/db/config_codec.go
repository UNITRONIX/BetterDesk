package db

import (
	"errors"
	"fmt"

	"github.com/unitronix/betterdesk-server/crypto/configvault"
)

// Control keys for the encrypted-configuration mode. They stay plaintext so
// the mode and the active key id can be read before any key is loaded.
const (
	ConfigEncryptionSetting = "security.config_encryption"
	ConfigKeyIDSetting      = "security.config_key_id"
)

// Store names used in the encryption AAD (ciphertext is bound to its store).
const (
	ConfigStoreServerConfig   = "server_config"
	ConfigStoreServerSettings = "server_settings"
)

// ErrConfigEncryptedWithoutKey reports a sealed row read on a process that has
// no master key. Failing closed is intentional: returning ciphertext as a
// setting would silently corrupt consumers.
var ErrConfigEncryptedWithoutKey = errors.New("db: configuration value is encrypted but no master key is loaded")

// ConfigCodec seals and opens configuration values at rest.
type ConfigCodec interface {
	Seal(store, key, plaintext string) (string, error)
	Open(store, key, value string) (string, error)
}

// ConfigValueExempt reports control keys that are never encrypted.
func ConfigValueExempt(key string) bool {
	return key == ConfigEncryptionSetting || key == ConfigKeyIDSetting
}

func openConfigValue(codec ConfigCodec, store, key, value string) (string, error) {
	if value == "" || ConfigValueExempt(key) {
		return value, nil
	}
	if !configvault.IsSealed(value) {
		return value, nil
	}
	if codec == nil {
		return "", fmt.Errorf("%w (%s/%s)", ErrConfigEncryptedWithoutKey, store, key)
	}
	plain, err := codec.Open(store, key, value)
	if err != nil {
		return "", fmt.Errorf("db: decrypt %s/%s: %w", store, key, err)
	}
	return plain, nil
}

func sealConfigValue(codec ConfigCodec, store, key, value string) (string, error) {
	if value == "" || ConfigValueExempt(key) || codec == nil {
		return value, nil
	}
	sealed, err := codec.Seal(store, key, value)
	if err != nil {
		return "", fmt.Errorf("db: encrypt %s/%s: %w", store, key, err)
	}
	return sealed, nil
}
