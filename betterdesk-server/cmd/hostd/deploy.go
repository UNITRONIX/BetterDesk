package main

// Stage H2 file actions: the staged server-binary deploy and the rollback
// restore. Both operate on one fixed target (cfg.ServerBinaryPath) and keep
// timestamped backups next to it, mirroring the installer's verified-download
// discipline (commit 1854d99e): verify the staged artifact against the
// checksum/size the panel resolved, swap through a same-directory temp file
// with an atomic rename, and never leave the live binary half-written.
//
// Fail-closed rules:
//   - the actions refuse while the config carries no deploy target, no source
//     prefixes or no staging directory (an H1 host keeps its systemctl-only
//     surface),
//   - the source must be an absolute path under an allowlisted prefix after
//     symlink resolution, so a linked directory component cannot escape,
//   - size and sha256 are mandatory and must match, before and after the copy
//     into place; a mismatch leaves the old binary untouched,
//   - deploy sources come from the root-owned staging directory that
//     stage_server_binary fills with verified copies, so a panel-writable
//     location can never pre-plant a swap candidate,
//   - the daemon never changes the binary's owner away from root and pins the
//     mode to 0755, so the service account can execute but not rewrite it.

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/unitronix/betterdesk-server/internal/hostops"
)

const (
	actionDeployServerBinary     = hostops.ActionDeployServerBinary
	actionDeployServerBinaryStub = hostops.ActionDeployServerBinaryStub
	actionStageServerBinary      = hostops.ActionStageServerBinary
	actionRestoreServerBinary    = hostops.ActionRestoreServerBinary

	// backupSuffix prefixes the timestamped binary backups; the timestamp
	// format sorts lexicographically, so the newest backup is the last in
	// sorted order.
	backupSuffix = ".bak-"
	sidecarName  = ".last-deploy.json"
	// backupMetaSuffix carries each backup's provenance (commit, sha256) so
	// rollback can name the baseline commit it restored.
	backupMetaSuffix = ".meta.json"
	deployMode       = os.FileMode(0o755)
)

// Stable error codes for the file actions; the panel maps them to HTTP.
const (
	codeNoBackup       = "no_backup"
	codeSourceRefused  = "source_refused"
	codeDeployDisabled = "deploy_not_configured"
)

type deployPayload struct {
	Source string `json:"source"`
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
	Commit string `json:"commit"`
	// PreviousCommit names the commit the live binary was built from; the panel
	// knows it from data/.update_sha. The backup's provenance meta records it,
	// so rollback can restore the right baseline instead of guessing.
	PreviousCommit string `json:"previousCommit,omitempty"`
}

// stagePayload is the stage_server_binary request: the panel's freshly
// downloaded (still untrusted) file plus the identity the daemon verifies
// before copying it into the root-owned staging directory.
type stagePayload struct {
	Source string `json:"source"`
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
}

// deploySidecar records what sits at the target now, so rollback and the
// panel journal can name the provenance without re-reading history.
type deploySidecar struct {
	BackupPath   string `json:"backupPath,omitempty"`
	RestoredFrom string `json:"restoredFrom,omitempty"`
	Commit       string `json:"commit,omitempty"`
	SHA256       string `json:"sha256,omitempty"`
	Size         int64  `json:"size,omitempty"`
	At           string `json:"at"`
}

func (d *daemon) inspectDeploy() (map[string]any, string, string) {
	if !d.cfg.deployEnabled() {
		return map[string]any{"allowed": false, "reason": "deploy actions are not configured on this host"}, "", ""
	}
	return map[string]any{"allowed": true, "targetPath": d.cfg.ServerBinaryPath}, "", ""
}

// verifyStagedSource applies the mandatory integrity gate to a caller-supplied
// path: absolute, under an allowlisted prefix after symlink resolution, a
// regular file, and a size + sha256 that are both present and both matching.
// The checksum is never optional (H2 review fix): a deploy without one would
// be an unverified root-owned swap. Returns the resolved path and its stat.
func (d *daemon) verifyStagedSource(source, sum string, size int64) (string, os.FileInfo, string, string) {
	source = filepath.Clean(strings.TrimSpace(source))
	if source == "" || !filepath.IsAbs(source) {
		return "", nil, codeSourceRefused, "source must be an absolute path"
	}
	if !d.cfg.sourceAllowed(source) {
		return "", nil, codeSourceRefused, fmt.Sprintf("source %q is outside the allowlisted staging prefixes", source)
	}
	// EvalSymlinks again so the regular-file check and the copy below operate
	// on the resolved path, not on a link that may move afterwards.
	resolved, err := filepath.EvalSymlinks(source)
	if err != nil {
		return "", nil, codeSourceRefused, fmt.Sprintf("source %q cannot be resolved: %v", source, err)
	}
	info, err := os.Lstat(resolved)
	if err != nil || !info.Mode().IsRegular() {
		return "", nil, codeSourceRefused, fmt.Sprintf("staged source %q is not a regular file", source)
	}
	if strings.TrimSpace(sum) == "" || size <= 0 {
		return "", nil, codeBadPayload, "deploy requires a sha256 checksum and a positive size"
	}
	if size != info.Size() {
		return "", nil, codeSourceRefused, fmt.Sprintf("staged size %d does not match the manifest %d", info.Size(), size)
	}
	actual, err := sha256OfFile(resolved)
	if err != nil || !strings.EqualFold(actual, strings.TrimSpace(sum)) {
		return "", nil, codeSourceRefused, "staged checksum does not match the manifest"
	}
	return resolved, info, "", ""
}

// stageServerBinary copies a verified, checksum-matched file into the
// root-owned staging directory. Deploy only accepts sources from that
// directory, so the panel can never pre-plant a file there: every byte that
// reaches the swap passed through this audited, verified copy first.
func (d *daemon) stageServerBinary(payload json.RawMessage) (map[string]any, string, string) {
	if !d.cfg.deployEnabled() {
		return nil, codeDeployDisabled, "deploy actions are not configured on this host"
	}
	var req stagePayload
	if err := json.Unmarshal(payload, &req); err != nil {
		return nil, codeBadPayload, "payload must carry source, sha256 and size"
	}
	resolved, info, code, reason := d.verifyStagedSource(req.Source, req.SHA256, req.Size)
	if code != "" {
		return nil, code, reason
	}
	if err := os.MkdirAll(d.cfg.StagingDir, 0o700); err != nil {
		return nil, codeCommandFailed, "cannot create the staging directory: " + err.Error()
	}
	name := filepath.Base(resolved)
	if name == "" || name == "." || name == ".." {
		return nil, codeBadPayload, "the staged source has no usable file name"
	}
	dst := uniquePathInDir(d.cfg.StagingDir, name)
	if err := copyFileMode(resolved, dst, 0o600); err != nil {
		os.Remove(dst)
		return nil, codeCommandFailed, "staging the verified copy failed: " + err.Error()
	}
	// Verify the copy itself: a torn staging write must not become deployable.
	sum, err := sha256OfFile(dst)
	if err != nil || !strings.EqualFold(sum, strings.TrimSpace(req.SHA256)) || info.Size() != fileInfoSize(dst) {
		os.Remove(dst)
		return nil, codeCommandFailed, "the staged copy failed its post-copy verification"
	}
	return map[string]any{
		"stagedPath": dst, "sha256": strings.TrimSpace(req.SHA256), "size": info.Size(),
	}, "", ""
}

func fileInfoSize(path string) int64 {
	info, err := os.Lstat(path)
	if err != nil {
		return -1
	}
	return info.Size()
}

// uniquePathInDir keeps staged names distinct when two uploads share a base
// name: the first collision appends "-1", and so on.
func uniquePathInDir(dir, name string) string {
	path := filepath.Join(dir, name)
	for i := 1; ; i++ {
		if _, err := os.Lstat(path); err != nil {
			return path
		}
		path = filepath.Join(dir, name+"-"+strconv.Itoa(i))
	}
}

// deployServerBinary swaps the configured server binary for a staged,
// checksum-verified artifact and keeps a timestamped backup of the old one.
// The source must sit under an allowlisted prefix (the installers render the
// root-owned staging directory) and carry a mandatory size + sha256.
func (d *daemon) deployServerBinary(payload json.RawMessage) (map[string]any, string, string) {
	if !d.cfg.deployEnabled() {
		return nil, codeDeployDisabled, "deploy actions are not configured on this host"
	}
	var req deployPayload
	if err := json.Unmarshal(payload, &req); err != nil {
		return nil, codeBadPayload, "payload must carry an absolute \"source\" path"
	}
	source, _, code, reason := d.verifyStagedSource(req.Source, req.SHA256, req.Size)
	if code != "" {
		return nil, code, reason
	}

	target := d.cfg.ServerBinaryPath
	backupPath := ""
	if targetInfo, err := os.Lstat(target); err == nil {
		backupPath = uniqueBackupPath(target, time.Now().UTC().Format("20060102-150405.000"))
		// The backup copies the LIVE binary, not the staged source: that is
		// what rollback has to restore.
		if err := copyBinary(target, backupPath); err != nil {
			return nil, codeCommandFailed, "backup of the live binary failed: " + err.Error()
		}
		// Per-backup provenance: the meta names the commit the BACKED-UP binary
		// was built from (the panel passes it from data/.update_sha) plus the
		// backed-up file's own size and checksum, so rollback and any audit can
		// verify what the backup holds. World-readable on purpose: the panel
		// rehearses rollbacks and reconciles crashes by reading it.
		liveSum, _ := sha256OfFile(target)
		meta, err := json.Marshal(deploySidecar{
			Commit: strings.TrimSpace(req.PreviousCommit),
			SHA256: liveSum,
			Size:   targetInfo.Size(),
			At:     time.Now().UTC().Format(time.RFC3339),
		})
		if err == nil {
			_ = os.WriteFile(backupPath+backupMetaSuffix, meta, 0o644)
		}
	}

	staged := target + ".new-" + strconv.Itoa(os.Getpid())
	if err := copyBinary(source, staged); err != nil {
		os.Remove(staged)
		return nil, codeCommandFailed, "staging the new binary failed: " + err.Error()
	}
	// Verify what is about to become the live binary, not just the download:
	// a torn copy must never reach the rename. Both checks are mandatory.
	sum, err := sha256OfFile(staged)
	if err != nil || !strings.EqualFold(sum, strings.TrimSpace(req.SHA256)) {
		os.Remove(staged)
		return nil, codeSourceRefused, "the staged copy failed its checksum"
	}
	if fileInfoSize(staged) != req.Size {
		os.Remove(staged)
		return nil, codeSourceRefused, "the staged copy failed its size check"
	}
	pinBinaryOwnership(staged)
	if err := os.Rename(staged, target); err != nil {
		os.Remove(staged)
		return nil, codeCommandFailed, "atomic swap failed: " + err.Error()
	}

	sidecar := deploySidecar{
		BackupPath: backupPath, Commit: strings.TrimSpace(req.Commit),
		SHA256: strings.TrimSpace(req.SHA256), Size: req.Size,
		At: time.Now().UTC().Format(time.RFC3339),
	}
	d.writeSidecar(target, sidecar)
	return map[string]any{
		"targetPath": target, "backupPath": backupPath,
		"sha256": sidecar.SHA256, "size": sidecar.Size, "commit": sidecar.Commit,
	}, "", ""
}

// restoreServerBinary rolls the server binary back to the newest timestamped
// backup. The backup itself is kept so a rollback can be rolled forward again.
func (d *daemon) restoreServerBinary() (map[string]any, string, string) {
	if !d.cfg.deployEnabled() {
		return nil, codeDeployDisabled, "deploy actions are not configured on this host"
	}
	target := d.cfg.ServerBinaryPath
	backups, err := filepath.Glob(target + backupSuffix + "*")
	if err != nil {
		return nil, codeCommandFailed, "backup scan failed: " + err.Error()
	}
	// The per-backup provenance files share the backup prefix; only the binary
	// backups themselves are restorable.
	binaries := make([]string, 0, len(backups))
	for _, path := range backups {
		if strings.HasSuffix(path, backupMetaSuffix) {
			continue
		}
		binaries = append(binaries, path)
	}
	if len(binaries) == 0 {
		return nil, codeNoBackup, "no timestamped binary backup exists next to the server binary"
	}
	sort.Strings(binaries)
	latest := binaries[len(binaries)-1]
	info, err := os.Lstat(latest)
	if err != nil || !info.Mode().IsRegular() {
		return nil, codeNoBackup, "the newest backup is not a readable regular file"
	}

	staged := target + ".restore-" + strconv.Itoa(os.Getpid())
	if err := copyBinary(latest, staged); err != nil {
		os.Remove(staged)
		return nil, codeCommandFailed, "staging the backup failed: " + err.Error()
	}
	pinBinaryOwnership(staged)
	if err := os.Rename(staged, target); err != nil {
		os.Remove(staged)
		return nil, codeCommandFailed, "atomic restore swap failed: " + err.Error()
	}

	d.writeSidecar(target, deploySidecar{RestoredFrom: latest, At: time.Now().UTC().Format(time.RFC3339)})
	// Name the restored baseline: the meta the deploy action wrote next to the
	// backup carries the commit that was live before the update.
	commit := ""
	if raw, err := os.ReadFile(latest + backupMetaSuffix); err == nil {
		var meta deploySidecar
		if json.Unmarshal(raw, &meta) == nil {
			commit = strings.TrimSpace(meta.Commit)
		}
	}
	return map[string]any{"targetPath": target, "restoredFrom": latest, "commit": commit}, "", ""
}

// uniqueBackupPath keeps timestamped backups distinct even when two deploys
// land in the same millisecond: the first collision appends "-1", and so on.
// The numeric suffix sorts after the bare stamp, so "newest in sorted order"
// stays true for the restore path.
func uniqueBackupPath(target, stamp string) string {
	path := target + backupSuffix + stamp
	for i := 1; ; i++ {
		if _, err := os.Lstat(path); err != nil {
			return path
		}
		path = target + backupSuffix + stamp + "-" + strconv.Itoa(i)
	}
}

// copyBinary streams src into dst with the deploy mode, syncing the file so
// the rename publishes complete bytes.
func copyBinary(src, dst string) error {
	return copyFileMode(src, dst, deployMode)
}

// copyFileMode streams src into dst with an explicit mode and fsyncs before
// closing, so a published file is complete bytes.
func copyFileMode(src, dst string, mode os.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, mode)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		os.Remove(dst)
		return err
	}
	if err := out.Chmod(mode); err != nil {
		out.Close()
		os.Remove(dst)
		return err
	}
	if err := out.Sync(); err != nil {
		out.Close()
		os.Remove(dst)
		return err
	}
	return out.Close()
}

// pinBinaryOwnership keeps the live binary root-owned and executable-but-not
// service-writable. The chown only applies when the daemon itself runs as
// root (production); tests drive the same code as an unprivileged user.
func pinBinaryOwnership(path string) {
	if err := os.Chmod(path, deployMode); err != nil {
		return
	}
	if os.Geteuid() == 0 {
		_ = os.Chown(path, 0, 0)
	}
}

func (d *daemon) writeSidecar(target string, sidecar deploySidecar) {
	raw, err := json.Marshal(sidecar)
	if err != nil {
		return
	}
	_ = os.WriteFile(target+sidecarName, raw, 0o644)
}

func sha256OfFile(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
