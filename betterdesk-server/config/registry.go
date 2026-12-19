// Settings registry: one code-side catalog of the configuration keys that are
// persisted in the database (server_config / server_settings), owned by the
// Node console (settings table), or supplied only through the environment.
//
// The registry never changes how values are resolved. The existing loaders
// stay authoritative (LoadEnv for environment values, the panel handlers and
// SQL setters for database values). The catalog drives three things:
//
//   - GET /api/settings/registry and GET/PUT /api/settings/{key},
//   - masking of sensitive values on the legacy GET /api/config/{key} route,
//   - verification of docs/important/settings-catalog.md in tests.
package config

import (
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Kind is the value shape a setting is validated against.
type Kind string

const (
	KindString   Kind = "string"
	KindInt      Kind = "int"
	KindBool     Kind = "bool"
	KindDuration Kind = "duration"
	KindJSON     Kind = "json"
	KindEnum     Kind = "enum"
)

// Store says where a setting lives.
type Store string

const (
	// StoreServerConfig is the server_config key-value table in the main DB.
	StoreServerConfig Store = "server_config"
	// StoreServerSettings is the server_settings key-value table in the main DB.
	StoreServerSettings Store = "server_settings"
	// StoreNodeSettings is the Node console `settings` table (same database
	// file once auth storage is consolidated). The Go server reports metadata
	// only and never reads or writes these values.
	StoreNodeSettings Store = "settings"
	// StoreEnv is environment-only configuration. It is inventoried for status
	// reporting and documentation; nothing is written to the database.
	StoreEnv Store = "env"
)

// Owner says which process interprets the value.
type Owner string

const (
	OwnerGo   Owner = "go"
	OwnerNode Owner = "node"
)

// SensitiveMask is what GET responses show instead of a stored secret. Sending
// the same mask back on PUT means "keep the current value".
const SensitiveMask = "••••••••"

// Definition describes one setting.
type Definition struct {
	Name            string   `json:"name"`
	Kind            Kind     `json:"kind"`
	Default         string   `json:"default,omitempty"`
	Enum            []string `json:"enum,omitempty"`
	Sensitive       bool     `json:"sensitive,omitempty"`
	Owner           Owner    `json:"owner"`
	Store           Store    `json:"store"`
	EnvVar          string   `json:"env_var,omitempty"`
	RestartRequired bool     `json:"restart_required,omitempty"`
	ReadOnly        bool     `json:"read_only,omitempty"`
	// HideValue keeps large or binary blobs (logos, status snapshots) out of
	// registry listings; the listing still reports whether the key is set.
	HideValue bool `json:"hide_value,omitempty"`
	// Pattern marks a dynamic key family such as pending_device_*. The name
	// ends with "*" and is matched by prefix.
	Pattern     bool   `json:"pattern,omitempty"`
	Description string `json:"description,omitempty"`

	validate func(string) error
}

var (
	registryOnce   sync.Once
	registryByKey  map[string]Definition
	registryList   []Definition
	envInventory   []Definition
	patternEntries []Definition
)

func loadRegistry() {
	registryByKey = make(map[string]Definition, len(catalogDefinitions))
	for _, def := range catalogDefinitions {
		if _, dup := registryByKey[def.Name]; dup {
			panic("settings registry: duplicate key " + def.Name)
		}
		registryByKey[def.Name] = def
		if def.Pattern {
			patternEntries = append(patternEntries, def)
		}
		registryList = append(registryList, def)
		if def.Store == StoreEnv {
			envInventory = append(envInventory, def)
		}
	}
	sort.Slice(registryList, func(i, j int) bool { return registryList[i].Name < registryList[j].Name })
	sort.Slice(envInventory, func(i, j int) bool { return envInventory[i].Name < envInventory[j].Name })
	sort.Slice(patternEntries, func(i, j int) bool { return patternEntries[i].Name < patternEntries[j].Name })
}

// Registry returns every catalog entry, sorted by name.
func Registry() []Definition {
	registryOnce.Do(loadRegistry)
	out := make([]Definition, len(registryList))
	copy(out, registryList)
	return out
}

// EnvInventory returns the environment-only entries, sorted by name. It is the
// source LoadEnv uses to record which variables were set.
func EnvInventory() []Definition {
	registryOnce.Do(loadRegistry)
	out := make([]Definition, len(envInventory))
	copy(out, envInventory)
	return out
}

// LookupSetting resolves a key, including dynamic pattern families.
func LookupSetting(name string) (Definition, bool) {
	registryOnce.Do(loadRegistry)
	if def, ok := registryByKey[name]; ok {
		return def, true
	}
	for _, def := range patternEntries {
		prefix := strings.TrimSuffix(def.Name, "*")
		if strings.HasPrefix(name, prefix) && len(name) > len(prefix) {
			return def, true
		}
	}
	return Definition{}, false
}

// SettingSensitive reports whether GET responses must mask the value.
func SettingSensitive(name string) bool {
	def, ok := LookupSetting(name)
	return ok && def.Sensitive
}

// protectedSecrets is the set of server_config keys holding private key
// material. The settings API refuses to read or overwrite them regardless of
// role or permission; internal code accesses the database directly.
var protectedSecrets = map[string]struct{}{
	"telemetry_x25519_private":    {},
	"browser_agent_vapid_private": {},
}

// IsProtectedSecret reports whether the key is private key material that must
// never be exposed or overwritten through the settings API.
func IsProtectedSecret(name string) bool {
	_, ok := protectedSecrets[name]
	return ok
}

// MaskSettingValue replaces a non-empty sensitive value with SensitiveMask.
func MaskSettingValue(def Definition, value string) string {
	if def.Sensitive && value != "" {
		return SensitiveMask
	}
	return value
}

// IsSensitiveMask reports whether a client sent the mask back, meaning "keep
// the stored value".
func IsSensitiveMask(value string) bool {
	trimmed := strings.TrimSpace(value)
	return trimmed == SensitiveMask || trimmed == "********"
}

// SettingSettable reports whether PUT /api/settings/{key} may write the key.
func SettingSettable(def Definition) bool {
	if def.Pattern || def.ReadOnly {
		return false
	}
	return def.Store == StoreServerConfig || def.Store == StoreServerSettings
}

// ValidateSettingValue checks a raw value against the definition. An empty
// value is always accepted and clears the key.
func ValidateSettingValue(def Definition, value string) error {
	if value == "" {
		return nil
	}
	switch def.Kind {
	case KindString:
	case KindInt:
		if _, err := strconv.Atoi(strings.TrimSpace(value)); err != nil {
			return fmt.Errorf("%s must be an integer", def.Name)
		}
	case KindBool:
		switch strings.ToLower(strings.TrimSpace(value)) {
		case "true", "false", "1", "0", "yes", "no", "on", "off":
		default:
			return fmt.Errorf("%s must be a boolean", def.Name)
		}
	case KindDuration:
		if _, err := time.ParseDuration(strings.TrimSpace(value)); err != nil {
			return fmt.Errorf("%s must be a duration (e.g. 30s, 5m)", def.Name)
		}
	case KindJSON:
		if !json.Valid([]byte(value)) {
			return fmt.Errorf("%s must be valid JSON", def.Name)
		}
	case KindEnum:
		normalized := strings.ToLower(strings.TrimSpace(value))
		for _, allowed := range def.Enum {
			if normalized == allowed {
				return def.runValidate(value)
			}
		}
		return fmt.Errorf("%s must be one of: %s", def.Name, strings.Join(def.Enum, ", "))
	default:
		return fmt.Errorf("%s has an unknown kind %q", def.Name, def.Kind)
	}
	return def.runValidate(value)
}

func (def Definition) runValidate(value string) error {
	if def.validate == nil {
		return nil
	}
	return def.validate(value)
}

// captureEnvSources records which environment variables were set when LoadEnv
// last ran. Reporting only; resolution is untouched.
func (c *Config) captureEnvSources() {
	registryOnce.Do(loadRegistry)
	sources := make(map[string]string, len(envInventory))
	for _, def := range envInventory {
		if v, ok := os.LookupEnv(def.EnvVar); ok && strings.TrimSpace(v) != "" {
			sources[def.EnvVar] = "env"
		}
	}
	c.envMu.Lock()
	c.envSources = sources
	c.envMu.Unlock()
}

// EnvVarSource reports whether an inventoried variable was set when LoadEnv
// ran ("env") or fell back to its default ("default").
func (c *Config) EnvVarSource(envVar string) string {
	c.envMu.RLock()
	defer c.envMu.RUnlock()
	if c.envSources[envVar] == "env" {
		return "env"
	}
	return "default"
}

func intRange(min, max int) func(string) error {
	return func(value string) error {
		n, err := strconv.Atoi(strings.TrimSpace(value))
		if err != nil {
			return fmt.Errorf("must be an integer")
		}
		if n < min || n > max {
			return fmt.Errorf("must be between %d and %d", min, max)
		}
		return nil
	}
}
