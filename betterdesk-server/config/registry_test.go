package config

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestSettingsRegistryCatalogValid(t *testing.T) {
	defs := Registry()
	if len(defs) == 0 {
		t.Fatal("registry is empty")
	}
	seen := make(map[string]bool, len(defs))
	for _, def := range defs {
		if def.Name == "" {
			t.Errorf("definition with empty name: %+v", def)
			continue
		}
		if seen[def.Name] {
			t.Errorf("duplicate key %q", def.Name)
		}
		seen[def.Name] = true

		if def.Owner != OwnerGo && def.Owner != OwnerNode {
			t.Errorf("%s: unknown owner %q", def.Name, def.Owner)
		}
		switch def.Store {
		case StoreServerConfig, StoreServerSettings, StoreNodeSettings, StoreEnv:
		default:
			t.Errorf("%s: unknown store %q", def.Name, def.Store)
		}
		if def.Pattern {
			if !strings.HasSuffix(def.Name, "*") {
				t.Errorf("%s: pattern names must end with *", def.Name)
			}
			if !def.ReadOnly {
				t.Errorf("%s: patterns must be read-only", def.Name)
			}
		}
		if def.Kind == KindEnum && len(def.Enum) == 0 {
			t.Errorf("%s: enum kind without values", def.Name)
		}
		if def.Store == StoreEnv {
			if def.EnvVar != def.Name {
				t.Errorf("%s: env inventory entries use the variable name as the key", def.Name)
			}
		}
		if def.Default != "" {
			if err := ValidateSettingValue(def, def.Default); err != nil {
				t.Errorf("%s: default %q does not validate: %v", def.Name, def.Default, err)
			}
			// Environment defaults document non-secret fallbacks (for example
			// the SQLite DSN); stored secrets must never have a default.
			if def.Sensitive && def.Store != StoreEnv {
				t.Errorf("%s: sensitive entries must not carry defaults", def.Name)
			}
		}
		if def.Store == StoreEnv {
			continue
		}
		if _, ok := LookupSetting(def.Name); !ok {
			t.Errorf("%s: lookup does not resolve its own catalog entry", def.Name)
		}
	}
}

func TestSettingsRegistryPatternLookup(t *testing.T) {
	def, ok := LookupSetting("pending_device_ABC123")
	if !ok || !def.Pattern || def.Name != "pending_device_*" {
		t.Fatalf("pattern lookup failed: %+v ok=%v", def, ok)
	}
	if SettingSettable(def) {
		t.Fatal("pattern families must not be settable")
	}
	if def.Sensitive {
		t.Fatal("pending_device entries are not secrets")
	}
	if _, ok := LookupSetting("not_a_catalogued_key"); ok {
		t.Fatal("unknown key must not resolve")
	}
}

func TestSensitiveMasking(t *testing.T) {
	def, ok := LookupSetting("oidc.client_secret")
	if !ok || !def.Sensitive {
		t.Fatalf("oidc.client_secret must be sensitive: %+v", def)
	}
	if got := MaskSettingValue(def, "super-secret"); got != SensitiveMask {
		t.Fatalf("mask = %q", got)
	}
	if got := MaskSettingValue(def, ""); got != "" {
		t.Fatalf("empty value must stay empty, got %q", got)
	}
	if !IsSensitiveMask(SensitiveMask) || !IsSensitiveMask("********") {
		t.Fatal("sentinel recognition failed")
	}
	if IsSensitiveMask("real-secret") {
		t.Fatal("plain value must not look like a sentinel")
	}
}

func TestProtectedSecretsAreCataloguedReadOnlySensitive(t *testing.T) {
	for _, name := range []string{"telemetry_x25519_private", "browser_agent_vapid_private"} {
		if !IsProtectedSecret(name) {
			t.Fatalf("%s must be a protected secret", name)
		}
		def, ok := LookupSetting(name)
		if !ok {
			t.Fatalf("%s must be catalogued", name)
		}
		if !def.Sensitive {
			t.Fatalf("%s must be sensitive", name)
		}
		if SettingSettable(def) {
			t.Fatalf("%s must not be settable through the API", name)
		}
	}
	if IsProtectedSecret("branding_company_name") {
		t.Fatal("plain settings must not be protected secrets")
	}
}

func TestValidateSettingValue(t *testing.T) {
	expiry, _ := LookupSetting("client_session_expiry_days")
	enrollment, _ := LookupSetting("enrollment_mode")
	mailSMTP, _ := LookupSetting("mail.smtp")
	oidcRole, _ := LookupSetting("oidc.default_role")

	cases := []struct {
		def   Definition
		value string
		ok    bool
	}{
		{expiry, "", true},
		{expiry, "7", true},
		{expiry, "365", true},
		{expiry, "0", false},
		{expiry, "366", false},
		{expiry, "seven", false},
		{enrollment, "managed", true},
		{enrollment, "LOCKED", true},
		{enrollment, "closed", false},
		{mailSMTP, `{"enabled":false,"host":"smtp.example.com","port":587}`, true},
		{mailSMTP, `{not json`, false},
		{oidcRole, "operator", true},
		{oidcRole, "root", false},
	}
	for _, tc := range cases {
		err := ValidateSettingValue(tc.def, tc.value)
		if tc.ok && err != nil {
			t.Errorf("%s=%q rejected: %v", tc.def.Name, tc.value, err)
		}
		if !tc.ok && err == nil {
			t.Errorf("%s=%q accepted but should be rejected", tc.def.Name, tc.value)
		}
	}
}

func TestLoadEnvRecordsEnvSources(t *testing.T) {
	t.Setenv("SIGNAL_PORT", "29998")
	t.Setenv("CDAP_RATE_LIMIT", "")

	cfg := DefaultConfig()
	cfg.LoadEnv()

	if cfg.SignalPort != 29998 {
		t.Fatalf("SIGNAL_PORT not applied, got %d", cfg.SignalPort)
	}
	if got := cfg.EnvVarSource("SIGNAL_PORT"); got != "env" {
		t.Fatalf("SIGNAL_PORT source = %q", got)
	}
	if got := cfg.EnvVarSource("CDAP_RATE_LIMIT"); got != "default" {
		t.Fatalf("empty variable must report default, got %q", got)
	}
	if got := cfg.EnvVarSource("NOT_AN_INVENTORIED_VAR"); got != "default" {
		t.Fatalf("unknown variable source = %q", got)
	}
}

// TestSettingsCatalogDoc keeps docs/important/settings-catalog.md in sync with
// the catalog: every entry must have a table row and every table row must have
// an entry.
func TestSettingsCatalogDoc(t *testing.T) {
	docPath := filepath.Join("..", "..", "docs", "important", "settings-catalog.md")
	raw, err := os.ReadFile(docPath)
	if err != nil {
		if os.IsNotExist(err) {
			// A deployed host ships the server source without the repository's
			// docs/ tree, so there is no catalog to compare the registry with.
			t.Skipf("settings catalog doc not present at %s: this gate keeps the "+
				"repository documentation in sync with the registry", docPath)
		}
		t.Fatalf("read catalog doc: %v", err)
	}
	rowKey := regexp.MustCompile("(?m)^\\| `([^`]+)` \\|")
	documented := map[string]bool{}
	for _, match := range rowKey.FindAllStringSubmatch(string(raw), -1) {
		documented[match[1]] = true
	}

	catalog := map[string]bool{}
	for _, def := range Registry() {
		catalog[def.Name] = true
		if !documented[def.Name] {
			t.Errorf("%s is missing from docs/important/settings-catalog.md", def.Name)
		}
	}
	for name := range documented {
		if !catalog[name] {
			t.Errorf("docs/important/settings-catalog.md documents %q, which is not in the registry", name)
		}
	}
}
