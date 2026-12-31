package main

// Managed-instance file actions (Deployment Center P9).
//
// The panel can read/write a schema-validated allow-list of server .env keys,
// upload a PEM-validated TLS certificate/key pair and roll a file back to its
// timestamped backup. Every action is fail-closed:
//   - the actions refuse unless hostd.json configures managedEnvPaths and/or
//     the managed TLS cert/key pair (an older config keeps its exact surface),
//   - every path must match the exact absolute allow-list entry; traversal,
//     symlinked targets and symlinked parent directories are refused,
//   - every value is re-validated against hostops.InstanceConfigSchema, and
//     TLS path keys may only name the configured managed TLS pair,
//   - uploads are parsed as X.509/PEM and must form a matching key pair before
//     anything is written,
//   - writes keep a timestamped `.bak-*` sibling, replace the target through a
//     same-directory temp file plus atomic rename, preserve the original file
//     ownership/mode and fsync before publishing.

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/unitronix/betterdesk-server/internal/hostops"
)

const (
	managedConfigMaxBytes = 1 << 20
	managedTLSFileMode    = os.FileMode(0o640)
	managedEnvFileMode    = os.FileMode(0o600)
)

var managedEnvLineRE = regexp.MustCompile(`^\s*([A-Z][A-Z0-9_]*)=(.*)$`)

type instancePathPayload struct {
	Path string `json:"path"`
}

type instanceWritePayload struct {
	Path string            `json:"path"`
	Vars map[string]string `json:"vars"`
}

type instanceRestorePayload struct {
	Target     string `json:"target"`
	BackupPath string `json:"backupPath"`
	Remove     bool   `json:"remove"`
}

type instanceTLSPayload struct {
	CertPath string `json:"certPath"`
	KeyPath  string `json:"keyPath"`
	CertPEM  string `json:"certPem"`
	KeyPEM   string `json:"keyPem"`
}

// instanceCapabilities reports the configured managed-instance allow-list. It
// is advertised by check only when hostd.json configures it.
func (d *daemon) instanceCapabilities() (map[string]any, string, string) {
	if !d.cfg.managedEnabled() {
		return nil, hostops.CodeInstanceNotConfigured, "managed instance operations are not configured on this host"
	}
	services := append([]string(nil), d.cfg.AllowRestart...)
	sort.Strings(services)
	configPaths := append([]string{}, d.cfg.ManagedEnvPaths...)
	out := map[string]any{
		"configPaths": configPaths,
		"services":    services,
	}
	if d.cfg.ManagedTLSCertPath != "" && d.cfg.ManagedTLSKeyPath != "" {
		out["tlsCertPath"] = d.cfg.ManagedTLSCertPath
		out["tlsKeyPath"] = d.cfg.ManagedTLSKeyPath
	}
	return out, "", ""
}

// instanceReadConfig returns the allow-listed schema values currently present
// in one managed config file. Non-schema keys never leave the daemon.
func (d *daemon) instanceReadConfig(payload json.RawMessage) (map[string]any, string, string) {
	if !d.cfg.managedEnabled() {
		return nil, hostops.CodeInstanceNotConfigured, "managed instance operations are not configured on this host"
	}
	var req instancePathPayload
	if err := json.Unmarshal(payload, &req); err != nil {
		return nil, codeBadPayload, "payload must be {\"path\":\"...\"}"
	}
	target, info, code, reason := d.managedTarget(req.Path)
	if code != "" {
		return nil, code, reason
	}
	if info == nil {
		return map[string]any{"path": target, "exists": false, "values": map[string]string{}}, "", ""
	}
	if info.Size() > managedConfigMaxBytes {
		return nil, hostops.CodePathRefused, "managed config file is too large to read"
	}
	raw, err := os.ReadFile(target)
	if err != nil {
		return nil, hostops.CodePathRefused, "managed config file cannot be read: " + err.Error()
	}
	return map[string]any{
		"path":   target,
		"exists": true,
		"values": parseManagedEnv(raw),
	}, "", ""
}

// instanceWriteConfig validates and atomically rewrites allow-listed keys in
// one managed config file. Existing unrelated lines are preserved verbatim.
func (d *daemon) instanceWriteConfig(payload json.RawMessage) (map[string]any, string, string) {
	if !d.cfg.managedEnabled() {
		return nil, hostops.CodeInstanceNotConfigured, "managed instance operations are not configured on this host"
	}
	var req instanceWritePayload
	if err := json.Unmarshal(payload, &req); err != nil {
		return nil, codeBadPayload, "payload must be {\"path\":\"...\",\"vars\":{...}}"
	}
	if err := hostops.ValidateInstanceConfig(req.Vars); err != nil {
		return nil, hostops.CodeInvalidInstanceValue, err.Error()
	}
	if code, reason := d.validateManagedTLSValues(req.Vars); code != "" {
		return nil, code, reason
	}

	d.instanceMu.Lock()
	defer d.instanceMu.Unlock()

	target, info, code, reason := d.managedTarget(req.Path)
	if code != "" {
		return nil, code, reason
	}
	if info == nil {
		return nil, hostops.CodeConfigMissing, "managed config file does not exist"
	}
	if info.Size() > managedConfigMaxBytes {
		return nil, hostops.CodePathRefused, "managed config file is too large"
	}
	original, err := os.ReadFile(target)
	if err != nil {
		return nil, hostops.CodePathRefused, "managed config file cannot be read: " + err.Error()
	}
	current := parseManagedEnv(original)
	keys := make([]string, 0, len(req.Vars))
	changed := false
	for key, value := range req.Vars {
		keys = append(keys, key)
		if current[key] != value {
			changed = true
		}
	}
	sort.Strings(keys)
	if !changed {
		return map[string]any{"path": target, "keys": []string{}, "changed": false}, "", ""
	}
	updated := updateManagedEnv(original, req.Vars)
	defaultGID := serviceGroupGID(d.cfg.ServiceUser)
	backupPath, _, err := d.atomicReplaceManaged(target, info, updated, info.Mode().Perm(), defaultGID)
	if err != nil {
		return nil, hostops.CodeInstanceWriteFailed, err.Error()
	}
	return map[string]any{
		"path":       target,
		"backupPath": backupPath,
		"keys":       keys,
		"changed":    true,
	}, "", ""
}

// instanceRestore rolls a managed file back to a timestamped backup sibling,
// or removes a file a previous write created. Backups live next to the target
// with the `.bak-` prefix; anything outside that sibling pattern is refused.
func (d *daemon) instanceRestore(payload json.RawMessage) (map[string]any, string, string) {
	if !d.cfg.managedEnabled() {
		return nil, hostops.CodeInstanceNotConfigured, "managed instance operations are not configured on this host"
	}
	var req instanceRestorePayload
	if err := json.Unmarshal(payload, &req); err != nil {
		return nil, codeBadPayload, "payload must be {\"target\":\"...\",\"backupPath\":\"...\"}"
	}

	d.instanceMu.Lock()
	defer d.instanceMu.Unlock()

	target, info, code, reason := d.managedTarget(req.Target)
	if code != "" {
		return nil, code, reason
	}
	if info == nil {
		return nil, hostops.CodePathRefused, "managed target does not exist"
	}
	if req.Remove {
		if err := os.Remove(target); err != nil {
			return nil, hostops.CodeInstanceWriteFailed, "removing managed file failed: " + err.Error()
		}
		syncManagedDir(filepath.Dir(target))
		return map[string]any{"target": target, "removed": true}, "", ""
	}
	backup, code, reason := d.validateManagedBackup(target, req.BackupPath)
	if code != "" {
		return nil, code, reason
	}
	if err := restoreManagedFile(target, backup); err != nil {
		return nil, hostops.CodeInstanceWriteFailed, err.Error()
	}
	return map[string]any{"target": target, "restoredFrom": backup}, "", ""
}

// instanceWriteTLS validates and atomically writes the managed TLS
// certificate/key pair. Both files are replaced together or not at all: a
// failure writing the key restores/removes the certificate it already wrote.
func (d *daemon) instanceWriteTLS(payload json.RawMessage) (map[string]any, string, string) {
	if !d.cfg.managedEnabled() {
		return nil, hostops.CodeInstanceNotConfigured, "managed instance operations are not configured on this host"
	}
	if d.cfg.ManagedTLSCertPath == "" || d.cfg.ManagedTLSKeyPath == "" {
		return nil, hostops.CodeInstanceNotConfigured, "managed TLS paths are not configured on this host"
	}
	var req instanceTLSPayload
	if err := json.Unmarshal(payload, &req); err != nil {
		return nil, codeBadPayload, "payload must carry certPath, keyPath, certPem and keyPem"
	}
	certTarget, ok := d.cfg.managedPathAllowed(req.CertPath)
	if !ok || certTarget != d.cfg.ManagedTLSCertPath {
		return nil, hostops.CodeConfigPathNotAllowlisted, "certificate path is not the configured managed TLS certificate path"
	}
	keyTarget, ok := d.cfg.managedPathAllowed(req.KeyPath)
	if !ok || keyTarget != d.cfg.ManagedTLSKeyPath {
		return nil, hostops.CodeConfigPathNotAllowlisted, "key path is not the configured managed TLS key path"
	}
	if err := hostops.ValidateTLSKeyPair([]byte(req.CertPEM), []byte(req.KeyPEM)); err != nil {
		return nil, hostops.CodeInvalidTLSMaterial, err.Error()
	}

	d.instanceMu.Lock()
	defer d.instanceMu.Unlock()

	certPath, certInfo, code, reason := d.managedTarget(certTarget)
	if code != "" {
		return nil, code, reason
	}
	keyPath, keyInfo, code, reason := d.managedTarget(keyTarget)
	if code != "" {
		return nil, code, reason
	}
	defaultGID := serviceGroupGID(d.cfg.ServiceUser)

	certBackup, certCreated, err := d.atomicReplaceManaged(certPath, certInfo, []byte(req.CertPEM), managedTLSFileMode, defaultGID)
	if err != nil {
		return nil, hostops.CodeInstanceWriteFailed, "writing TLS certificate failed: " + err.Error()
	}
	keyBackup, keyCreated, err := d.atomicReplaceManaged(keyPath, keyInfo, []byte(req.KeyPEM), managedTLSFileMode, defaultGID)
	if err != nil {
		// All-or-nothing: put the certificate back before reporting failure.
		if certCreated {
			_ = os.Remove(certPath)
		} else if certBackup != "" {
			_ = restoreManagedFile(certPath, certBackup)
		}
		return nil, hostops.CodeInstanceWriteFailed, "writing TLS key failed and the certificate was rolled back: " + err.Error()
	}
	return map[string]any{
		"certPath":       certPath,
		"keyPath":        keyPath,
		"certBackupPath": certBackup,
		"keyBackupPath":  keyBackup,
		"certCreated":    certCreated,
		"keyCreated":     keyCreated,
	}, "", ""
}

// validateManagedTLSValues keeps the env path keys on the single configured TLS
// pair, so a managed .env write cannot point the services at an arbitrary file.
func (d *daemon) validateManagedTLSValues(vars map[string]string) (string, string) {
	for key, value := range vars {
		switch {
		case hostops.IsInstanceTLSCertKey(key):
			if d.cfg.ManagedTLSCertPath == "" || value != d.cfg.ManagedTLSCertPath {
				return hostops.CodeInvalidInstanceValue, fmt.Sprintf("value for %s must match the managed TLS certificate path", key)
			}
		case hostops.IsInstanceTLSKeyKey(key):
			if d.cfg.ManagedTLSKeyPath == "" || value != d.cfg.ManagedTLSKeyPath {
				return hostops.CodeInvalidInstanceValue, fmt.Sprintf("value for %s must match the managed TLS key path", key)
			}
		}
	}
	return "", ""
}

// managedTarget checks a caller-supplied path against the exact allow-list and
// refuses symlinked targets or parents before any read/write. A missing target
// returns (path, nil, "", "") so callers decide whether absence is allowed.
func (d *daemon) managedTarget(raw string) (string, os.FileInfo, string, string) {
	target, ok := d.cfg.managedPathAllowed(raw)
	if !ok {
		return "", nil, hostops.CodeConfigPathNotAllowlisted, fmt.Sprintf("path %q is not allowlisted for managed instance operations", raw)
	}
	parent := filepath.Dir(target)
	parentInfo, err := os.Lstat(parent)
	if err != nil || !parentInfo.IsDir() {
		return "", nil, hostops.CodePathRefused, "managed path parent directory is missing or not a directory"
	}
	if hasSymlinkComponent(parent) {
		return "", nil, hostops.CodePathRefused, "managed path parent directory resolves through a symlink"
	}
	info, err := os.Lstat(target)
	if err != nil {
		if os.IsNotExist(err) {
			return target, nil, "", ""
		}
		return "", nil, hostops.CodePathRefused, "managed path cannot be inspected: " + err.Error()
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return "", nil, hostops.CodePathRefused, "managed path is a symlink"
	}
	if !info.Mode().IsRegular() {
		return "", nil, hostops.CodePathRefused, "managed path is not a regular file"
	}
	return target, info, "", ""
}

// validateManagedBackup accepts only a timestamped backup sibling of target.
func (d *daemon) validateManagedBackup(target, raw string) (string, string, string) {
	backup := strings.TrimSpace(raw)
	if backup == "" || backup != raw || len(backup) > 1024 {
		return "", hostops.CodeBackupNotAllowlisted, "backup path is missing or invalid"
	}
	clean := filepath.Clean(backup)
	if !filepath.IsAbs(clean) || clean != backup {
		return "", hostops.CodeBackupNotAllowlisted, "backup path must be an absolute cleaned path"
	}
	if !sameManagedPath(filepath.Dir(clean), filepath.Dir(target)) {
		return "", hostops.CodeBackupNotAllowlisted, "backup path is not in the managed file directory"
	}
	prefix := filepath.Base(target) + ".bak-"
	base := filepath.Base(clean)
	if !strings.HasPrefix(base, prefix) || len(base) == len(prefix) || strings.ContainsAny(base, `/\`) {
		return "", hostops.CodeBackupNotAllowlisted, "backup path is not a timestamped backup of the managed file"
	}
	info, err := os.Lstat(clean)
	if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return "", hostops.CodeBackupNotAllowlisted, "backup file is not a readable regular file"
	}
	return clean, "", ""
}

// atomicReplaceManaged backs up the existing target (if any) and publishes data
// through a same-directory temp file, fsync and rename. Ownership and mode of
// the existing file are preserved; new files use defaultMode plus the service
// group when the daemon runs as root.
func (d *daemon) atomicReplaceManaged(target string, info os.FileInfo, data []byte, defaultMode os.FileMode, defaultGID int) (backupPath string, created bool, err error) {
	mode := defaultMode
	uid, gid, hasOwner := 0, 0, false
	if info != nil {
		mode = info.Mode().Perm()
		if u, g, ok := fileOwnership(info); ok {
			uid, gid, hasOwner = u, g, true
		}
		backup := uniqueBackupPath(target, time.Now().UTC().Format("20060102-150405.000"))
		if err := copyFileMode(target, backup, mode); err != nil {
			return "", false, fmt.Errorf("backup of the managed file failed: %w", err)
		}
		if hasOwner {
			applyOwnership(backup, uid, gid)
		}
		backupPath = backup
	} else {
		created = true
		if defaultGID >= 0 && sameOSUser() {
			uid, gid, hasOwner = 0, defaultGID, true
		}
	}
	if err := atomicReplaceWrite(target, data, mode, hasOwner, uid, gid); err != nil {
		if backupPath != "" {
			_ = os.Remove(backupPath)
		}
		return "", false, err
	}
	return backupPath, created, nil
}

// atomicReplaceWrite is the file-write seam tests override to exercise the
// all-or-nothing TLS rollback path on every platform.
var atomicReplaceWrite = writeFileAtomic

// restoreManagedFile atomically copies a validated backup back over target.
func restoreManagedFile(target, backup string) error {
	backupInfo, err := os.Lstat(backup)
	if err != nil || !backupInfo.Mode().IsRegular() || backupInfo.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("backup file is not a readable regular file")
	}
	data, err := os.ReadFile(backup)
	if err != nil {
		return fmt.Errorf("reading backup failed: %w", err)
	}
	mode := backupInfo.Mode().Perm()
	uid, gid, hasOwner := fileOwnership(backupInfo)
	if targetInfo, err := os.Lstat(target); err == nil {
		mode = targetInfo.Mode().Perm()
		if u, g, ok := fileOwnership(targetInfo); ok {
			uid, gid, hasOwner = u, g, true
		}
	}
	return atomicReplaceWrite(target, data, mode, hasOwner, uid, gid)
}

// writeFileAtomic writes data to a same-directory temp file, fsyncs it, sets
// mode/ownership and renames it over target.
func writeFileAtomic(target string, data []byte, mode os.FileMode, hasOwner bool, uid, gid int) error {
	dir := filepath.Dir(target)
	tmp := filepath.Join(dir, "."+filepath.Base(target)+".tmp-"+strconv.Itoa(os.Getpid())+"-"+strconv.FormatInt(time.Now().UnixNano(), 10))
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return fmt.Errorf("creating temp file failed: %w", err)
	}
	cleanup := func() {
		f.Close()
		_ = os.Remove(tmp)
	}
	if _, err := f.Write(data); err != nil {
		cleanup()
		return fmt.Errorf("writing temp file failed: %w", err)
	}
	if err := f.Sync(); err != nil {
		cleanup()
		return fmt.Errorf("syncing temp file failed: %w", err)
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("closing temp file failed: %w", err)
	}
	if err := os.Chmod(tmp, mode); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("setting file mode failed: %w", err)
	}
	if hasOwner {
		applyOwnership(tmp, uid, gid)
	}
	if err := os.Rename(tmp, target); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("atomic replace failed: %w", err)
	}
	syncManagedDir(dir)
	return nil
}

func syncManagedDir(dir string) {
	if f, err := os.Open(dir); err == nil {
		_ = f.Sync()
		_ = f.Close()
	}
}

// hasSymlinkComponent walks every directory component of path and reports
// whether any of them is a symlink. Windows short-name aliases resolve to the
// same directory without being symlinks, so a path-identity check would not
// tell them apart from a real symlinked parent.
func hasSymlinkComponent(path string) bool {
	clean := filepath.Clean(path)
	vol := filepath.VolumeName(clean)
	rest := strings.TrimPrefix(clean, vol)
	cur := vol
	if strings.HasPrefix(rest, string(filepath.Separator)) || (runtime.GOOS == "windows" && len(rest) > 0 && (rest[0] == '\\' || rest[0] == '/')) {
		cur += string(filepath.Separator)
	}
	segments := strings.FieldsFunc(rest, func(r rune) bool { return r == '/' || r == '\\' })
	for _, segment := range segments {
		if cur == "" || strings.HasSuffix(cur, string(filepath.Separator)) {
			cur += segment
		} else {
			cur += string(filepath.Separator) + segment
		}
		info, err := os.Lstat(cur)
		if err != nil {
			return false
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return true
		}
	}
	return false
}

func sameManagedPath(a, b string) bool {
	a, b = filepath.Clean(a), filepath.Clean(b)
	if runtime.GOOS == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

// sameOSUser reports whether chown-by-group is meaningful (root on Unix).
func sameOSUser() bool {
	return runtime.GOOS != "windows" && os.Geteuid() == 0
}

// parseManagedEnv extracts only allow-listed schema keys from an env file.
func parseManagedEnv(raw []byte) map[string]string {
	values := map[string]string{}
	for _, line := range strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n") {
		match := managedEnvLineRE.FindStringSubmatch(line)
		if match == nil || !hostops.IsInstanceConfigKey(match[1]) {
			continue
		}
		values[match[1]] = strings.TrimRight(match[2], " \t")
	}
	return values
}

// updateManagedEnv rewrites matching KEY=value lines and appends missing keys,
// preserving every other line byte for byte (line endings normalised to \n).
func updateManagedEnv(original []byte, vars map[string]string) []byte {
	normalized := strings.ReplaceAll(string(original), "\r\n", "\n")
	lines := strings.Split(normalized, "\n")
	seen := map[string]bool{}
	out := make([]string, 0, len(lines)+len(vars))
	for _, line := range lines {
		match := managedEnvLineRE.FindStringSubmatch(line)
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
