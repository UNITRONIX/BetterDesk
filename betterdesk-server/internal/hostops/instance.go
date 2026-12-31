package hostops

// Managed-instance operations (Deployment Center P9).
//
// The panel may manage a bare-metal BetterDesk instance only through this
// closed set of hostd actions. The JS broker predates them and does not
// implement them, so the broker path fails closed with ErrInstanceUnsupported.
// Both the panel (hostexec) and the root daemon (cmd/hostd) validate the same
// allow-list and schema from this file; the daemon is authoritative and
// re-validates every value, path and PEM block before touching the host.

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"net"
	"net/url"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Managed-instance action names accepted by cmd/hostd. They are exposed only
// when hostd.json configures managedEnvPaths or the managed TLS path pair, so
// an older hostd keeps its systemctl/deploy surface and refuses these actions.
const (
	ActionInstanceCapabilities = "instance_capabilities"
	ActionInstanceReadConfig   = "instance_read_config"
	ActionInstanceWriteConfig  = "instance_write_config"
	ActionInstanceRestore      = "instance_restore"
	ActionInstanceWriteTLS     = "instance_write_tls"
)

// Stable refusal codes returned by cmd/hostd for managed-instance actions.
const (
	CodeInstanceNotConfigured    = "instance_not_configured"
	CodeConfigPathNotAllowlisted = "config_path_not_allowlisted"
	CodeBackupNotAllowlisted     = "backup_not_allowlisted"
	CodePathRefused              = "path_refused"
	CodeConfigMissing            = "config_missing"
	CodeInvalidInstanceValue     = "invalid_instance_value"
	CodeInvalidTLSMaterial       = "invalid_tls_material"
	CodeInstanceWriteFailed      = "instance_write_failed"
)

// MaxTLSMaterialBytes caps each uploaded PEM document. The hostd envelope cap
// is 16 KiB, so cert + key must both fit comfortably below it.
const MaxTLSMaterialBytes = 8192

// MaxInstanceConfigKeys caps one managed write so a caller cannot churn the
// whole allow-list in a single request.
const MaxInstanceConfigKeys = 32

// InstanceValueKind is the schema class for one managed config key.
type InstanceValueKind string

const (
	InstanceKindPort     InstanceValueKind = "port"
	InstanceKindBool     InstanceValueKind = "bool"
	InstanceKindHost     InstanceValueKind = "host"
	InstanceKindHostPort InstanceValueKind = "host_port"
	InstanceKindURL      InstanceValueKind = "url"
	InstanceKindPath     InstanceValueKind = "path"
	InstanceKindTimezone InstanceValueKind = "timezone"
)

// InstanceKeySpec describes one allow-listed managed config key.
type InstanceKeySpec struct {
	Kind       InstanceValueKind `json:"kind"`
	AllowEmpty bool              `json:"allow_empty,omitempty"`
	MaxLength  int               `json:"max_length,omitempty"`
}

// InstanceConfigSchema is the closed allow-list of server/console .env keys
// the managed-instance backend may read or write. Secret-shaped keys are
// deliberately absent: database credentials and tokens stay outside this
// surface.
var InstanceConfigSchema = map[string]InstanceKeySpec{
	// Public server address and advertised endpoints.
	"PUBLIC_SERVER_ID":    {Kind: InstanceKindHost, MaxLength: 255},
	"PUBLIC_RELAY_SERVER": {Kind: InstanceKindHostPort, MaxLength: 255},
	"PUBLIC_API_URL":      {Kind: InstanceKindURL, MaxLength: 512, AllowEmpty: true},
	"PANEL_PUBLIC_HOST":   {Kind: InstanceKindHost, MaxLength: 255, AllowEmpty: true},
	"PANEL_PUBLIC_URL":    {Kind: InstanceKindURL, MaxLength: 512, AllowEmpty: true},
	// Listen ports (1-65535).
	"PORT":            {Kind: InstanceKindPort},
	"HTTPS_PORT":      {Kind: InstanceKindPort},
	"API_PORT":        {Kind: InstanceKindPort},
	"GO_API_PORT":     {Kind: InstanceKindPort},
	"CLIENT_API_PORT": {Kind: InstanceKindPort},
	"SIGNAL_PORT":     {Kind: InstanceKindPort},
	"RELAY_PORT":      {Kind: InstanceKindPort},
	// TLS toggles and certificate paths. Path values must match the hostd
	// managed TLS paths; the daemon rejects anything else.
	"HTTPS_ENABLED":       {Kind: InstanceKindBool},
	"HTTP_REDIRECT_HTTPS": {Kind: InstanceKindBool},
	"SSL_CERT_PATH":       {Kind: InstanceKindPath, MaxLength: 512},
	"SSL_KEY_PATH":        {Kind: InstanceKindPath, MaxLength: 512},
	"TLS_CERT":            {Kind: InstanceKindPath, MaxLength: 512},
	"TLS_KEY":             {Kind: InstanceKindPath, MaxLength: 512},
	// Timezone (IANA name, e.g. Europe/Warsaw or UTC).
	"BILLING_TIMEZONE": {Kind: InstanceKindTimezone, MaxLength: 64, AllowEmpty: true},
	"TZ":               {Kind: InstanceKindTimezone, MaxLength: 64, AllowEmpty: true},
}

var (
	instanceKeyRE  = regexp.MustCompile(`^[A-Z][A-Z0-9_]*$`)
	instancePortRE = regexp.MustCompile(`^[1-9][0-9]{0,4}$`)
	instanceHostRE = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?(\.[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?)*\.?$`)
	instanceTZRE   = regexp.MustCompile(`^[A-Za-z0-9_+-]+(/[A-Za-z0-9_+-]+)*$`)
)

// IsInstanceConfigKey reports whether key is in the managed-instance schema.
func IsInstanceConfigKey(key string) bool {
	_, ok := InstanceConfigSchema[key]
	return ok
}

// InstanceConfigKeys returns the sorted allow-listed key names.
func InstanceConfigKeys() []string {
	keys := make([]string, 0, len(InstanceConfigSchema))
	for key := range InstanceConfigSchema {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// IsInstanceTLSCertKey reports whether key holds the managed TLS certificate
// path. IsInstanceTLSKeyKey is its private-key counterpart.
func IsInstanceTLSCertKey(key string) bool {
	return key == "SSL_CERT_PATH" || key == "TLS_CERT"
}

func IsInstanceTLSKeyKey(key string) bool {
	return key == "SSL_KEY_PATH" || key == "TLS_KEY"
}

// ValidateInstanceConfigValue validates one allow-listed key/value pair. Both
// the panel and the daemon call it so the rules cannot drift.
func ValidateInstanceConfigValue(key, value string) error {
	spec, ok := InstanceConfigSchema[key]
	if !ok || !instanceKeyRE.MatchString(key) {
		return fmt.Errorf("config key %q is not allowlisted", key)
	}
	if strings.ContainsAny(value, "\x00\r\n") {
		return fmt.Errorf("value for %s contains a control character", key)
	}
	if value == "" {
		if spec.AllowEmpty {
			return nil
		}
		return fmt.Errorf("value for %s must not be empty", key)
	}
	limit := spec.MaxLength
	if limit <= 0 {
		limit = 1024
	}
	if len(value) > limit {
		return fmt.Errorf("value for %s is too long", key)
	}
	if strings.TrimSpace(value) != value {
		return fmt.Errorf("value for %s has leading or trailing whitespace", key)
	}
	switch spec.Kind {
	case InstanceKindPort:
		return validateInstancePort(key, value)
	case InstanceKindBool:
		if value != "true" && value != "false" {
			return fmt.Errorf("value for %s must be true or false", key)
		}
		return nil
	case InstanceKindHost:
		if !validInstanceHost(value) {
			return fmt.Errorf("value for %s must be a hostname or IP address", key)
		}
		return nil
	case InstanceKindHostPort:
		if !validInstanceHostPort(value) {
			return fmt.Errorf("value for %s must be a hostname or IP address with an optional port", key)
		}
		return nil
	case InstanceKindURL:
		if err := validateInstanceURL(value); err != nil {
			return fmt.Errorf("value for %s: %w", key, err)
		}
		return nil
	case InstanceKindPath:
		if err := ValidateInstancePath(value); err != nil {
			return fmt.Errorf("value for %s: %w", key, err)
		}
		return nil
	case InstanceKindTimezone:
		if !instanceTZRE.MatchString(value) {
			return fmt.Errorf("value for %s is not a valid timezone name", key)
		}
		if _, err := time.LoadLocation(value); err != nil {
			return fmt.Errorf("value for %s is not a known timezone", key)
		}
		return nil
	default:
		return fmt.Errorf("config key %q has an unsupported validation kind", key)
	}
}

// ValidateInstanceConfig validates a whole pending update. Empty maps are
// refused by callers because there is nothing to write; this checks keys,
// values and the batch size.
func ValidateInstanceConfig(vars map[string]string) error {
	if len(vars) == 0 {
		return fmt.Errorf("at least one config key is required")
	}
	if len(vars) > MaxInstanceConfigKeys {
		return fmt.Errorf("too many config keys in one request (max %d)", MaxInstanceConfigKeys)
	}
	keys := make([]string, 0, len(vars))
	for key := range vars {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		if err := ValidateInstanceConfigValue(key, vars[key]); err != nil {
			return err
		}
	}
	return nil
}

// ValidateInstancePath enforces the lexical rules for a managed path value:
// absolute, clean, no traversal segments and no control characters. The
// authoritative containment check is the daemon's exact allow-list match.
func ValidateInstancePath(value string) error {
	if value == "" || len(value) > 512 {
		return fmt.Errorf("path is missing or too long")
	}
	if strings.ContainsAny(value, "\x00\r\n") {
		return fmt.Errorf("path contains a control character")
	}
	if !filepath.IsAbs(value) {
		return fmt.Errorf("path must be absolute")
	}
	for _, part := range strings.FieldsFunc(value, func(r rune) bool { return r == '/' || r == '\\' }) {
		if part == ".." {
			return fmt.Errorf("path must not contain traversal segments")
		}
	}
	if filepath.Clean(value) != value {
		return fmt.Errorf("path must be cleaned")
	}
	return nil
}

func validateInstancePort(key, value string) error {
	if !instancePortOK(value) {
		return fmt.Errorf("value for %s must be a port between 1 and 65535", key)
	}
	return nil
}

func instancePortOK(value string) bool {
	if !instancePortRE.MatchString(value) {
		return false
	}
	n, err := strconv.Atoi(value)
	return err == nil && n >= 1 && n <= 65535
}

func validInstanceHost(value string) bool {
	if net.ParseIP(value) != nil {
		return true
	}
	if len(value) == 0 || len(value) > 253 {
		return false
	}
	return instanceHostRE.MatchString(value)
}

func validInstanceHostPort(value string) bool {
	if ip := net.ParseIP(value); ip != nil {
		return true
	}
	if strings.HasPrefix(value, "[") {
		end := strings.Index(value, "]")
		if end <= 1 {
			return false
		}
		if net.ParseIP(value[1:end]) == nil {
			return false
		}
		rest := value[end+1:]
		if rest == "" {
			return true
		}
		if !strings.HasPrefix(rest, ":") {
			return false
		}
		return instancePortOK(rest[1:])
	}
	if strings.Count(value, ":") == 1 {
		host, port, _ := strings.Cut(value, ":")
		return validInstanceHost(host) && instancePortOK(port)
	}
	return false
}

func validateInstanceURL(value string) error {
	parsed, err := url.Parse(value)
	if err != nil {
		return fmt.Errorf("must be a valid URL")
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return fmt.Errorf("must use http or https")
	}
	if parsed.User != nil {
		return fmt.Errorf("must not include credentials")
	}
	host := parsed.Hostname()
	if host == "" || !validInstanceHost(host) {
		return fmt.Errorf("must include a valid host")
	}
	if port := parsed.Port(); port != "" {
		if !instancePortOK(port) {
			return fmt.Errorf("has an invalid port")
		}
	}
	return nil
}

// ValidateTLSKeyPair validates an uploaded PEM certificate/key pair: both are
// bounded, contain exactly PEM blocks of the right kind, parse as X.509
// material and belong together (tls.X509KeyPair checks the key matches the
// certificate public key).
func ValidateTLSKeyPair(certPEM, keyPEM []byte) error {
	if len(certPEM) == 0 || len(keyPEM) == 0 {
		return fmt.Errorf("certificate and private key PEM are both required")
	}
	if len(certPEM) > MaxTLSMaterialBytes || len(keyPEM) > MaxTLSMaterialBytes {
		return fmt.Errorf("PEM material exceeds %d bytes", MaxTLSMaterialBytes)
	}
	if bytes.IndexByte(certPEM, 0) >= 0 || bytes.IndexByte(keyPEM, 0) >= 0 {
		return fmt.Errorf("PEM material contains a NUL byte")
	}
	if err := checkPEMChain(certPEM); err != nil {
		return err
	}
	if err := checkPEMKey(keyPEM); err != nil {
		return err
	}
	if _, err := tls.X509KeyPair(certPEM, keyPEM); err != nil {
		return fmt.Errorf("certificate and private key do not form a valid pair: %v", err)
	}
	return nil
}

func checkPEMChain(certPEM []byte) error {
	rest := certPEM
	sawCert := false
	for {
		block, remaining := pem.Decode(rest)
		if block == nil {
			break
		}
		if block.Type != "CERTIFICATE" {
			return fmt.Errorf("certificate PEM must only contain CERTIFICATE blocks")
		}
		if _, err := x509.ParseCertificate(block.Bytes); err != nil {
			return fmt.Errorf("certificate PEM is not a valid X.509 certificate")
		}
		sawCert = true
		rest = remaining
	}
	if !sawCert {
		return fmt.Errorf("certificate PEM contains no CERTIFICATE block")
	}
	if len(bytes.TrimSpace(rest)) != 0 {
		return fmt.Errorf("certificate PEM has unreadable trailing data")
	}
	return nil
}

func checkPEMKey(keyPEM []byte) error {
	rest := keyPEM
	sawKey := false
	for {
		block, remaining := pem.Decode(rest)
		if block == nil {
			break
		}
		switch {
		case block.Type == "PRIVATE KEY":
			if _, err := x509.ParsePKCS8PrivateKey(block.Bytes); err != nil {
				return fmt.Errorf("private key PEM is not valid PKCS#8 key material")
			}
		case block.Type == "RSA PRIVATE KEY":
			if _, err := x509.ParsePKCS1PrivateKey(block.Bytes); err != nil {
				return fmt.Errorf("private key PEM is not valid RSA key material")
			}
		case block.Type == "EC PRIVATE KEY":
			if _, err := x509.ParseECPrivateKey(block.Bytes); err != nil {
				return fmt.Errorf("private key PEM is not valid EC key material")
			}
		default:
			return fmt.Errorf("key PEM must contain a PRIVATE KEY block")
		}
		sawKey = true
		rest = remaining
	}
	if !sawKey {
		return fmt.Errorf("key PEM contains no PRIVATE KEY block")
	}
	if len(bytes.TrimSpace(rest)) != 0 {
		return fmt.Errorf("key PEM has unreadable trailing data")
	}
	return nil
}

// instanceEnvLineRE matches KEY=value lines with an allow-listable key shape.
var instanceEnvLineRE = regexp.MustCompile(`^\s*([A-Z][A-Z0-9_]*)=(.*)$`)

// ParseInstanceEnv extracts only allow-listed schema keys from an env file.
// It is shared by the root host daemon and the in-container Docker adapter so
// both read managed config files with identical semantics.
func ParseInstanceEnv(raw []byte) map[string]string {
	values := map[string]string{}
	for _, line := range strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n") {
		match := instanceEnvLineRE.FindStringSubmatch(line)
		if match == nil || !IsInstanceConfigKey(match[1]) {
			continue
		}
		values[match[1]] = strings.TrimRight(match[2], " \t")
	}
	return values
}

// UpdateInstanceEnv rewrites matching KEY=value lines and appends missing keys,
// preserving every other line byte for byte (line endings normalised to \n).
func UpdateInstanceEnv(original []byte, vars map[string]string) []byte {
	normalized := strings.ReplaceAll(string(original), "\r\n", "\n")
	lines := strings.Split(normalized, "\n")
	seen := map[string]bool{}
	out := make([]string, 0, len(lines)+len(vars))
	for _, line := range lines {
		match := instanceEnvLineRE.FindStringSubmatch(line)
		if match != nil {
			key := match[1]
			if value, ok := vars[key]; ok {
				out = append(out, key+"="+value)
				seen[key] = true
				continue
			}
		}
		out = append(out, line)
	}
	keys := make([]string, 0, len(vars))
	for key := range vars {
		if !seen[key] {
			keys = append(keys, key)
		}
	}
	sort.Strings(keys)
	for _, key := range keys {
		out = append(out, key+"="+vars[key])
	}
	joined := strings.TrimRight(strings.Join(out, "\n"), "\n")
	return []byte(joined + "\n")
}

// InstanceBackupPath returns the timestamped backup sibling the daemon writes
// before replacing a managed file. The daemon appends a numeric suffix when
// that exact name already exists.
func InstanceBackupPath(target string, now time.Time) string {
	return target + ".bak-" + now.UTC().Format("20060102-150405.000")
}

// InstanceCapabilities is the daemon's managed-instance allow-list report.
type InstanceCapabilities struct {
	ConfigPaths []string `json:"configPaths"`
	TLSCertPath string   `json:"tlsCertPath,omitempty"`
	TLSKeyPath  string   `json:"tlsKeyPath,omitempty"`
	Services    []string `json:"services"`
}

// InstanceConfigRead is the current allow-listed values read from a managed
// config file.
type InstanceConfigRead struct {
	Path   string            `json:"path"`
	Exists bool              `json:"exists"`
	Values map[string]string `json:"values"`
}

// InstanceConfigWrite is the outcome of one managed config write.
type InstanceConfigWrite struct {
	Path       string   `json:"path"`
	BackupPath string   `json:"backupPath,omitempty"`
	Keys       []string `json:"keys"`
	Changed    bool     `json:"changed"`
}

// InstanceRestore rolls one managed file back to a timestamped backup, or
// removes a file the previous write created.
type InstanceRestore struct {
	Target     string `json:"target"`
	BackupPath string `json:"backupPath,omitempty"`
	Remove     bool   `json:"remove,omitempty"`
}

// InstanceRestoreResult names what was restored or removed.
type InstanceRestoreResult struct {
	Target       string `json:"target"`
	RestoredFrom string `json:"restoredFrom,omitempty"`
	Removed      bool   `json:"removed,omitempty"`
}

// InstanceTLSRequest asks the daemon to validate and atomically write a
// managed certificate/key pair.
type InstanceTLSRequest struct {
	CertPath string `json:"certPath"`
	KeyPath  string `json:"keyPath"`
	CertPEM  string `json:"certPem"`
	KeyPEM   string `json:"keyPem"`
}

// InstanceTLSResult reports the written paths and their timestamped backups.
type InstanceTLSResult struct {
	CertPath       string `json:"certPath"`
	KeyPath        string `json:"keyPath"`
	CertBackupPath string `json:"certBackupPath,omitempty"`
	KeyBackupPath  string `json:"keyBackupPath,omitempty"`
	CertCreated    bool   `json:"certCreated,omitempty"`
	KeyCreated     bool   `json:"keyCreated,omitempty"`
}
