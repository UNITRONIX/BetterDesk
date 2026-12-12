package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
)

// Config is /etc/betterdesk/hostd.json, rendered once by the installer. The
// daemon fails closed when the file is missing, unreadable, or malformed:
// every field narrows an action, so defaults would be silent privilege.
type Config struct {
	ServiceUser      string   `json:"serviceUser"`
	ServiceUserUID   int      `json:"serviceUserUid"`
	ServiceUserSID   string   `json:"serviceUserSid"`
	AllowRestart     []string `json:"allowRestart"`
	AllowStop        []string `json:"allowStop"`
	ManagedEnvPaths  []string `json:"managedEnvPaths"`
	ConnectionDropin string   `json:"connectionDropinPath"`
	DatabasePath     string   `json:"dbPath"`
	KeyPath          string   `json:"keyPath"`
	AuditPath        string   `json:"auditPath"`
	SystemctlPath    string   `json:"systemctlPath"`
}

var errConfig = errors.New("hostd configuration invalid")

func loadConfig(path string) (*Config, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", errConfig, err)
	}
	cfg := &Config{}
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	if err := dec.Decode(cfg); err != nil {
		return nil, fmt.Errorf("%w: %v", errConfig, err)
	}
	if dec.More() {
		return nil, fmt.Errorf("%w: trailing data", errConfig)
	}
	if cfg.ServiceUser == "" || (cfg.ServiceUserUID <= 0 && cfg.ServiceUserSID == "") {
		return nil, fmt.Errorf("%w: serviceUser plus a non-root serviceUserUid or serviceUserSid is required", errConfig)
	}
	if len(cfg.AllowRestart) == 0 {
		return nil, fmt.Errorf("%w: allowRestart must not be empty", errConfig)
	}
	for _, name := range append(append([]string{}, cfg.AllowRestart...), cfg.AllowStop...) {
		if !validUnitName(name) {
			return nil, fmt.Errorf("%w: unsafe unit name %q", errConfig, name)
		}
	}
	if cfg.KeyPath == "" {
		cfg.KeyPath = "/etc/betterdesk/hostd.key"
	}
	if cfg.SystemctlPath == "" {
		cfg.SystemctlPath = "/usr/bin/systemctl"
	}
	if _, err := os.Stat(cfg.SystemctlPath); err != nil {
		if _, fallback := os.Stat("/bin/systemctl"); fallback == nil {
			cfg.SystemctlPath = "/bin/systemctl"
		}
	}
	return cfg, nil
}

// validUnitName mirrors the broker's assumption that services are plain
// systemd unit names; no flags, no paths, no shell metacharacters.
func validUnitName(name string) bool {
	if name == "" || len(name) > 128 {
		return false
	}
	for _, r := range name {
		ok := (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') ||
			(r >= '0' && r <= '9') || r == '-' || r == '_' || r == '.' || r == '@'
		if !ok {
			return false
		}
	}
	return !strings.HasPrefix(name, "-")
}

func (c *Config) allows(list []string, name string) bool {
	for _, item := range list {
		if item == name {
			return true
		}
	}
	return false
}
