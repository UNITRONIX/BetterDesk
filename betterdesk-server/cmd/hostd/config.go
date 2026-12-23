package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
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
	// Stage H2 file actions. ServerBinaryPath is the live Go server binary the
	// deploy/restore actions swap; AllowDeploySourcePrefixes narrows which
	// absolute directories a staged artifact may come from; StagingDir is the
	// root-owned (0700) directory the daemon's stage action fills, and the only
	// place deploy_server_binary accepts sources from. Any field missing means
	// the deploy actions stay refused: a host that never rendered them keeps
	// the H1 systemctl-only surface.
	ServerBinaryPath          string   `json:"serverBinaryPath"`
	AllowDeploySourcePrefixes []string `json:"allowDeploySourcePrefixes"`
	StagingDir                string   `json:"stagingDir"`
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
	if cfg.ServerBinaryPath != "" && !filepath.IsAbs(cfg.ServerBinaryPath) {
		return nil, fmt.Errorf("%w: serverBinaryPath must be absolute", errConfig)
	}
	prefixes := make([]string, 0, len(cfg.AllowDeploySourcePrefixes))
	for _, prefix := range cfg.AllowDeploySourcePrefixes {
		prefix = filepath.Clean(strings.TrimSpace(prefix))
		if prefix == "" || !filepath.IsAbs(prefix) {
			return nil, fmt.Errorf("%w: allowDeploySourcePrefixes entries must be absolute paths", errConfig)
		}
		prefixes = append(prefixes, prefix)
	}
	cfg.AllowDeploySourcePrefixes = prefixes
	// filepath.Clean("") would turn an absent stagingDir into ".", which
	// deployEnabled() would read as configured; keep the empty value empty.
	if cfg.StagingDir = strings.TrimSpace(cfg.StagingDir); cfg.StagingDir != "" {
		if !filepath.IsAbs(cfg.StagingDir) {
			return nil, fmt.Errorf("%w: stagingDir must be absolute", errConfig)
		}
		cfg.StagingDir = filepath.Clean(cfg.StagingDir)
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

// deployEnabled reports whether the H2 file actions are configured at all.
// The target binary, at least one source prefix and the root-owned staging
// directory must all be present; an incomplete configuration keeps
// deploy_server_binary, stage_server_binary and restore_server_binary refused
// instead of guessing a path.
func (c *Config) deployEnabled() bool {
	return c.ServerBinaryPath != "" && len(c.AllowDeploySourcePrefixes) > 0 && c.StagingDir != ""
}

// sourceAllowed reports whether a staged artifact path sits under one of the
// allowlisted prefixes after symlink resolution. The comparison is on
// fully resolved absolute paths with a separator boundary, so
// "/opt/data-evil" never passes for "/opt/data" and a symlinked directory
// component inside the prefix that resolves outside it cannot smuggle the
// source past the check. An unresolvable source is refused: the containment
// question cannot be answered, so the deploy does not happen.
func (c *Config) sourceAllowed(source string) bool {
	clean := filepath.Clean(source)
	resolved, err := filepath.EvalSymlinks(clean)
	if err != nil {
		return false
	}
	for _, prefix := range c.AllowDeploySourcePrefixes {
		p := prefix
		if r, err := filepath.EvalSymlinks(prefix); err == nil {
			p = r
		}
		if resolved == p {
			return true
		}
		if strings.HasPrefix(resolved, p+string(os.PathSeparator)) {
			return true
		}
	}
	return false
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
