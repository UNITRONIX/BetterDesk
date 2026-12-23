package main

// Stage H2 daemon tests: the file actions run against a temp-dir target, so
// the whole verify → backup → stage → rename chain is exercised without any
// socket or privileged setup (d.handle is driven directly, like the H1 tests).

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"testing"

	"github.com/unitronix/betterdesk-server/internal/hostops"
)

func deployDaemon(t *testing.T, target, prefix string) *daemon {
	t.Helper()
	cfg := &Config{
		ServiceUser:      "betterdesk",
		ServiceUserUID:   996,
		AllowRestart:     []string{"betterdesk-server"},
		ServerBinaryPath: target,
	}
	if prefix != "" {
		cfg.AllowDeploySourcePrefixes = []string{prefix}
	}
	if target != "" {
		// The daemon's own root-owned staging directory. Production renders it
		// as an allowlisted prefix itself; the tests put it under the prefix so
		// the stage → deploy chain stays coherent.
		base := filepath.Dir(target)
		if prefix != "" {
			base = prefix
		}
		cfg.StagingDir = filepath.Join(base, "root-staging")
	}
	d := &daemon{cfg: cfg, system: func(ctx context.Context, args ...string) (string, error) {
		return "", nil
	}}
	return d
}

func writeBinary(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o755); err != nil {
		t.Fatal(err)
	}
}

func shaOf(content string) string {
	sum := sha256.Sum256([]byte(content))
	return hex.EncodeToString(sum[:])
}

func deployPayloadJSON(source, content, commit, previous string) json.RawMessage {
	raw, _ := json.Marshal(deployPayload{Source: source, SHA256: shaOf(content), Size: int64(len(content)), Commit: commit, PreviousCommit: previous})
	return raw
}

func TestDeploySwapsBackupAndSidecar(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "betterdesk-server")
	writeBinary(t, target, "v1")
	source := filepath.Join(dir, "staging", "betterdesk-server-v2")
	os.MkdirAll(filepath.Dir(source), 0o755)
	writeBinary(t, source, "v2")

	d := deployDaemon(t, target, dir)
	result, code, reason := d.deployServerBinary(deployPayloadJSON(source, "v2", "commitabc", "commitold"))
	if code != "" {
		t.Fatalf("deploy: %s %s", code, reason)
	}
	got, err := os.ReadFile(target)
	if err != nil || string(got) != "v2" {
		t.Fatalf("target after deploy: %q %v", got, err)
	}
	backup, _ := result["backupPath"].(string)
	if backup == "" {
		t.Fatal("deploy must report the backup path")
	}
	gotBackup, err := os.ReadFile(backup)
	if err != nil || string(gotBackup) != "v1" {
		t.Fatalf("backup must hold the old binary: %q %v", gotBackup, err)
	}
	metaRaw, err := os.ReadFile(backup + backupMetaSuffix)
	if err != nil {
		t.Fatalf("backup meta missing: %v", err)
	}
	var meta deploySidecar
	if err := json.Unmarshal(metaRaw, &meta); err != nil || meta.Commit != "commitold" {
		t.Fatalf("backup meta must name the backed-up binary's commit: %+v %v", meta, err)
	}
	// The meta carries the backed-up file's own identity, so rollback and any
	// audit can verify what the backup holds (H2 review fix).
	if meta.SHA256 != shaOf("v1") || meta.Size != int64(len("v1")) {
		t.Fatalf("backup meta must name the backed-up binary's sha256/size: %+v", meta)
	}
	sidecarRaw, err := os.ReadFile(target + sidecarName)
	if err != nil {
		t.Fatalf("sidecar missing: %v", err)
	}
	var sidecar deploySidecar
	if err := json.Unmarshal(sidecarRaw, &sidecar); err != nil || sidecar.Commit != "commitabc" || sidecar.BackupPath != backup {
		t.Fatalf("sidecar: %+v %v", sidecar, err)
	}
	info, _ := os.Lstat(target)
	if runtime.GOOS != "windows" && info.Mode().Perm()&0o111 == 0 {
		t.Fatalf("deployed binary must stay executable: %v", info.Mode())
	}
	// No leftover staging temp files next to the target.
	entries, _ := os.ReadDir(dir)
	for _, entry := range entries {
		if strings.Contains(entry.Name(), ".new-") {
			t.Fatalf("staging temp leaked: %s", entry.Name())
		}
	}
}

func TestDeployChecksumMismatchLeavesOldBinary(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "betterdesk-server")
	writeBinary(t, target, "v1")
	source := filepath.Join(dir, "staging", "new")
	os.MkdirAll(filepath.Dir(source), 0o755)
	writeBinary(t, source, "v2")

	d := deployDaemon(t, target, dir)
	raw, _ := json.Marshal(deployPayload{Source: source, SHA256: strings.Repeat("ab", 32), Size: int64(len("v2"))})
	result, code, reason := d.deployServerBinary(raw)
	if code != codeSourceRefused || result != nil {
		t.Fatalf("checksum mismatch must refuse: code=%q reason=%q", code, reason)
	}
	got, _ := os.ReadFile(target)
	if string(got) != "v1" {
		t.Fatalf("old binary must stay untouched: %q", got)
	}
	entries, _ := os.ReadDir(dir)
	for _, entry := range entries {
		if strings.Contains(entry.Name(), backupSuffix) || strings.Contains(entry.Name(), ".new-") {
			t.Fatalf("failed deploy left files behind: %s", entry.Name())
		}
	}
}

func TestDeploySizeMismatchRefused(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "betterdesk-server")
	writeBinary(t, target, "v1")
	source := filepath.Join(dir, "new")
	writeBinary(t, source, "v2")
	d := deployDaemon(t, target, dir)
	raw, _ := json.Marshal(deployPayload{Source: source, SHA256: shaOf("v2"), Size: 999})
	if _, code, _ := d.deployServerBinary(raw); code != codeSourceRefused {
		t.Fatalf("size mismatch must refuse: %q", code)
	}
}

// TestDeployRequiresChecksumIdentity covers the BLOCKER fix: a deploy (or a
// stage) without size + sha256 is refused everywhere — no swap can run against
// an unverified source.
func TestDeployRequiresChecksumIdentity(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "betterdesk-server")
	writeBinary(t, target, "v1")
	source := filepath.Join(dir, "new")
	writeBinary(t, source, "v2")
	d := deployDaemon(t, target, dir)

	missing := []deployPayload{
		{Source: source, Size: int64(len("v2"))},              // no sha256
		{Source: source, SHA256: shaOf("v2")},                 // no size
		{Source: source, SHA256: " ", Size: int64(len("v2"))}, // blank sha256
		{Source: source, SHA256: shaOf("v2"), Size: -1},       // negative size
	}
	for i, payload := range missing {
		raw, _ := json.Marshal(payload)
		if _, code, reason := d.deployServerBinary(raw); code != codeBadPayload {
			t.Fatalf("deploy %d without full identity must refuse: code=%q reason=%q", i, code, reason)
		}
		raw, _ = json.Marshal(stagePayload{Source: source, SHA256: payload.SHA256, Size: payload.Size})
		if _, code, reason := d.stageServerBinary(raw); code != codeBadPayload {
			t.Fatalf("stage %d without full identity must refuse: code=%q reason=%q", i, code, reason)
		}
	}
	got, _ := os.ReadFile(target)
	if string(got) != "v1" {
		t.Fatalf("refused deploys must leave the live binary untouched: %q", got)
	}
}

func TestDeploySourcePrefixBoundary(t *testing.T) {
	base := t.TempDir()
	target := filepath.Join(base, "target")
	writeBinary(t, target, "v1")
	prefix := filepath.Join(base, "data")
	os.MkdirAll(prefix, 0o755)
	evil := filepath.Join(base, "data-evil", "new")
	os.MkdirAll(filepath.Dir(evil), 0o755)
	writeBinary(t, evil, "v2")

	d := deployDaemon(t, target, prefix)
	raw, _ := json.Marshal(deployPayload{Source: evil, SHA256: shaOf("v2"), Size: int64(len("v2"))})
	if _, code, _ := d.deployServerBinary(raw); code != codeSourceRefused {
		t.Fatalf("sibling prefix must refuse: %q", code)
	}
	// A relative path is refused even when a prefix is configured.
	rel, _ := json.Marshal(deployPayload{Source: "new", SHA256: shaOf("v2")})
	if _, code, _ := d.deployServerBinary(rel); code != codeSourceRefused {
		t.Fatalf("relative source must refuse: %q", code)
	}
}

func TestDeployDisabledRefusesEverything(t *testing.T) {
	d := deployDaemon(t, "", "")
	if d.cfg.deployEnabled() {
		t.Fatal("empty config must not enable deploy")
	}
	if _, code, _ := d.deployServerBinary(json.RawMessage(`{"source":"/x"}`)); code != codeDeployDisabled {
		t.Fatalf("deploy disabled: %q", code)
	}
	if _, code, _ := d.restoreServerBinary(); code != codeDeployDisabled {
		t.Fatalf("restore disabled: %q", code)
	}
	res, code, _ := d.inspectDeploy()
	if code != "" || res["allowed"] != false {
		t.Fatalf("inspect must report the refusal: %+v", res)
	}
	if len(d.daemonActions()) != 4 {
		t.Fatalf("undeployed host keeps the H1 surface: %v", d.daemonActions())
	}
}

func TestDeployActionsJoinWhenConfigured(t *testing.T) {
	dir := t.TempDir()
	d := deployDaemon(t, filepath.Join(dir, "target"), dir)
	actions := d.daemonActions()
	if len(actions) != 8 {
		t.Fatalf("deploy-configured surface: %v", actions)
	}
	for _, want := range []string{hostops.ActionDeployServerBinary, hostops.ActionDeployServerBinaryStub,
		hostops.ActionStageServerBinary, hostops.ActionRestoreServerBinary} {
		found := false
		for _, got := range actions {
			if got == want {
				found = true
			}
		}
		if !found {
			t.Fatalf("action %q missing from %v", want, actions)
		}
	}
}

// TestDeploySymlinkDirectoryComponent covers the containment fix: a symlinked
// DIRECTORY component inside an allowlisted prefix must not smuggle a source
// from outside it. The prefix comparison runs on the fully resolved path.
func TestDeploySymlinkDirectoryComponent(t *testing.T) {
	base := t.TempDir()
	target := filepath.Join(base, "target")
	writeBinary(t, target, "v1")
	prefix := filepath.Join(base, "staging")
	outside := filepath.Join(base, "outside")
	for _, dir := range []string{prefix, outside} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	writeBinary(t, filepath.Join(outside, "evil"), "v2")

	// link inside the prefix pointing at the outside directory.
	link := filepath.Join(prefix, "escape")
	if err := os.Symlink(outside, link); err != nil {
		t.Skipf("symlinks unavailable on this host: %v", err)
	}
	d := deployDaemon(t, target, prefix)

	// Lexically the source sits inside the prefix; resolved it does not.
	smuggled := filepath.Join(link, "evil")
	raw, _ := json.Marshal(deployPayload{Source: smuggled, SHA256: shaOf("v2"), Size: int64(len("v2"))})
	if _, code, _ := d.deployServerBinary(raw); code != codeSourceRefused {
		t.Fatalf("symlinked directory component must refuse: %q", code)
	}
	raw, _ = json.Marshal(stagePayload{Source: smuggled, SHA256: shaOf("v2"), Size: int64(len("v2"))})
	if _, code, _ := d.stageServerBinary(raw); code != codeSourceRefused {
		t.Fatalf("stage through a symlinked component must refuse: %q", code)
	}

	// A symlink whose RESOLVED target sits outside the prefix is refused even
	// though the link itself lives inside it.
	good := filepath.Join(outside, "good")
	writeBinary(t, good, "v3")
	if err := os.Symlink(good, filepath.Join(prefix, "inside")); err != nil {
		t.Skipf("symlinks unavailable on this host: %v", err)
	}
	raw, _ = json.Marshal(deployPayload{Source: filepath.Join(prefix, "inside"), SHA256: shaOf("v3"), Size: int64(len("v3"))})
	if _, code, reason := d.deployServerBinary(raw); code != codeSourceRefused {
		t.Fatalf("symlink resolving outside the prefix must refuse: code=%q reason=%q", code, reason)
	}

	// The real positive case: a symlinked FILE whose resolved target is inside
	// the prefix deploys normally.
	inner := filepath.Join(prefix, "real")
	if err := os.MkdirAll(inner, 0o755); err != nil {
		t.Fatal(err)
	}
	writeBinary(t, filepath.Join(inner, "v4"), "v4")
	if err := os.Symlink(filepath.Join(inner, "v4"), filepath.Join(prefix, "link-to-v4")); err != nil {
		t.Skipf("symlinks unavailable on this host: %v", err)
	}
	raw, _ = json.Marshal(deployPayload{Source: filepath.Join(prefix, "link-to-v4"), SHA256: shaOf("v4"), Size: 2})
	if _, code, reason := d.deployServerBinary(raw); code != "" {
		t.Fatalf("resolved-inside symlink must deploy: code=%q reason=%q", code, reason)
	}
	got, _ := os.ReadFile(target)
	if string(got) != "v4" {
		t.Fatalf("live binary after symlink deploy: %q", got)
	}
}

// TestStageServerBinaryCopiesVerified covers the root-confined staging fix:
// the daemon copies the verified download into its own staging directory and
// deploy then only accepts that staged copy.
func TestStageServerBinaryCopiesVerified(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "target")
	writeBinary(t, target, "v1")
	prefix := filepath.Join(dir, "data")
	if err := os.MkdirAll(prefix, 0o755); err != nil {
		t.Fatal(err)
	}
	download := filepath.Join(prefix, "download")
	writeBinary(t, download, "v2")
	d := deployDaemon(t, target, prefix)

	raw, _ := json.Marshal(stagePayload{Source: download, SHA256: shaOf("v2"), Size: 2})
	res, code, reason := d.stageServerBinary(raw)
	if code != "" {
		t.Fatalf("stage: %s %s", code, reason)
	}
	staged, _ := res["stagedPath"].(string)
	if staged == "" || !strings.HasPrefix(staged, d.cfg.StagingDir) {
		t.Fatalf("stage must land in the daemon's staging dir: %v", res)
	}
	got, err := os.ReadFile(staged)
	if err != nil || string(got) != "v2" {
		t.Fatalf("staged copy: %q %v", got, err)
	}
	if res["sha256"] != shaOf("v2") || res["size"] != int64(2) {
		t.Fatalf("stage result identity: %+v", res)
	}
	// A source outside the prefix is refused, and a tampered checksum never
	// produces a staged copy.
	badRaw, _ := json.Marshal(stagePayload{Source: filepath.Join(dir, "elsewhere"), SHA256: shaOf("v2"), Size: 2})
	if _, code, _ := d.stageServerBinary(badRaw); code != codeSourceRefused {
		t.Fatalf("stage outside the prefix must refuse: %q", code)
	}
	tamperedRaw, _ := json.Marshal(stagePayload{Source: download, SHA256: strings.Repeat("ab", 32), Size: 2})
	if _, code, _ := d.stageServerBinary(tamperedRaw); code != codeSourceRefused {
		t.Fatalf("stage with a wrong checksum must refuse: %q", code)
	}
	// Deploy accepts exactly the staged copy the stage action produced.
	depRaw, _ := json.Marshal(deployPayload{Source: staged, SHA256: shaOf("v2"), Size: 2, Commit: "c2"})
	if _, code, reason := d.deployServerBinary(depRaw); code != "" {
		t.Fatalf("deploy of the staged copy: %s %s", code, reason)
	}
	got, _ = os.ReadFile(target)
	if string(got) != "v2" {
		t.Fatalf("live binary after staged deploy: %q", got)
	}
}

// TestUniqueBackupPathSameMillisecond covers the H2 minor: two deploys landing
// in the same millisecond must not collide on one backup file, and the sorted
// order must still keep the newest backup last.
func TestUniqueBackupPathSameMillisecond(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "betterdesk-server")
	writeBinary(t, target, "v1")
	stamp := "20250101-000000.000"
	first := uniqueBackupPath(target, stamp)
	writeBinary(t, first, "b1")
	second := uniqueBackupPath(target, stamp)
	writeBinary(t, second, "b2")
	third := uniqueBackupPath(target, stamp)
	writeBinary(t, third, "b3")
	if first == second || second == third || first == third {
		t.Fatalf("same-millisecond backups collided: %q %q %q", first, second, third)
	}
	paths := []string{first, second, third}
	sort.Strings(paths)
	if paths[2] != third {
		t.Fatalf("sorted order must keep the newest backup last: %v", paths)
	}
	// The restore scan skips the provenance metas sharing the backup prefix.
	writeBinary(t, third+backupMetaSuffix, "{}")
	backups, _ := filepath.Glob(target + backupSuffix + "*")
	binaries := 0
	for _, path := range backups {
		if !strings.HasSuffix(path, backupMetaSuffix) {
			binaries++
		}
	}
	if binaries != 3 {
		t.Fatalf("binary backups counted %d, want 3 (meta excluded)", binaries)
	}
}

func TestRestorePicksNewestBackupAndKeepsIt(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "betterdesk-server")
	writeBinary(t, target, "v1")
	source := filepath.Join(dir, "new")
	writeBinary(t, source, "v2")
	d := deployDaemon(t, target, dir)

	// Two deploys: v1 → backup(v1); v2 → backup(v2 is the live one now).
	writeBinary(t, source, "v2")
	if _, code, reason := d.deployServerBinary(marshalPayload(source, "v2", "commit-v2", "commit-v1")); code != "" {
		t.Fatalf("first deploy: %s %s", code, reason)
	}
	writeBinary(t, source, "v3")
	res, code, reason := d.deployServerBinary(marshalPayload(source, "v3", "commit-v3", "commit-v2"))
	if code != "" {
		t.Fatalf("second deploy: %s %s", code, reason)
	}
	got, _ := os.ReadFile(target)
	if string(got) != "v3" {
		t.Fatalf("live binary: %q", got)
	}

	restoreRes, code, reason := d.restoreServerBinary()
	if code != "" {
		t.Fatalf("restore: %s %s", code, reason)
	}
	got, _ = os.ReadFile(target)
	if string(got) != "v2" {
		t.Fatalf("restore must roll back to the newest backup (v2): %q", got)
	}
	if restoreRes["restoredFrom"] != res["backupPath"] {
		t.Fatalf("restore names %v, newest backup is %v", restoreRes["restoredFrom"], res["backupPath"])
	}
	if restoreRes["commit"] != "commit-v2" {
		t.Fatalf("restore must carry the backup's commit: %v", restoreRes["commit"])
	}
	// The backup itself survives so a rollback can be rolled forward again.
	if _, err := os.Lstat(res["backupPath"].(string)); err != nil {
		t.Fatalf("backup must be kept: %v", err)
	}
	sidecarRaw, _ := os.ReadFile(target + sidecarName)
	var sidecar deploySidecar
	json.Unmarshal(sidecarRaw, &sidecar)
	if sidecar.RestoredFrom != res["backupPath"] {
		t.Fatalf("restore sidecar: %+v", sidecar)
	}
}

func marshalPayload(source, content, commit, previous string) json.RawMessage {
	raw, _ := json.Marshal(deployPayload{Source: source, SHA256: shaOf(content), Size: int64(len(content)), Commit: commit, PreviousCommit: previous})
	return raw
}

func TestRestoreNoBackup(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "betterdesk-server")
	writeBinary(t, target, "v1")
	d := deployDaemon(t, target, dir)
	if _, code, _ := d.restoreServerBinary(); code != codeNoBackup {
		t.Fatalf("restore without backup must refuse: %q", code)
	}
}

func TestInspectDeployReportsTarget(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "betterdesk-server")
	d := deployDaemon(t, target, dir)
	res, code, _ := d.inspectDeploy()
	if code != "" || res["allowed"] != true || res["targetPath"] != target {
		t.Fatalf("inspect: %+v", res)
	}
}

func TestLoadConfigDeployFields(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "hostd.json")
	// Paths go through json.Marshal so Windows drive-letter paths survive the
	// round-trip; the assertions below use whatever absolute paths the platform
	// accepts (filepath.IsAbs), never a hardcoded Unix layout.
	write := func(fields map[string]any) string {
		body := map[string]any{
			"serviceUser": "betterdesk", "serviceUserUid": 996,
			"allowRestart": []string{"betterdesk-server"},
		}
		for k, v := range fields {
			body[k] = v
		}
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, raw, 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}

	// Relative target is refused.
	if _, err := loadConfig(write(map[string]any{"serverBinaryPath": "relative/bin"})); err == nil {
		t.Fatal("relative serverBinaryPath must fail")
	}
	// Relative prefix is refused.
	if _, err := loadConfig(write(map[string]any{
		"serverBinaryPath":          filepath.Join(dir, "bin", "betterdesk-server"),
		"allowDeploySourcePrefixes": []string{"staging"},
	})); err == nil {
		t.Fatal("relative prefix must fail")
	}
	// Relative stagingDir is refused.
	if _, err := loadConfig(write(map[string]any{
		"serverBinaryPath":          filepath.Join(dir, "bin", "betterdesk-server"),
		"allowDeploySourcePrefixes": []string{filepath.Join(dir, "data")},
		"stagingDir":                "relative-staging",
	})); err == nil {
		t.Fatal("relative stagingDir must fail")
	}
	// The full triple enables the deploy surface, with a separator-boundary match.
	target := filepath.Join(dir, "bin", "betterdesk-server")
	prefix := filepath.Join(dir, "data")
	staging := filepath.Join(dir, "root-staging")
	cfg, err := loadConfig(write(map[string]any{
		"serverBinaryPath":          target,
		"allowDeploySourcePrefixes": []string{prefix + " "},
		"stagingDir":                staging,
	}))
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.deployEnabled() || cfg.ServerBinaryPath != target || cfg.StagingDir != staging {
		t.Fatalf("valid deploy config must enable: %+v", cfg)
	}
	// sourceAllowed answers the containment question on existing paths: a
	// symlink-resolved file under the prefix passes, a sibling directory that
	// merely shares the name prefix does not.
	if err := os.MkdirAll(filepath.Join(prefix, "inner"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeBinary(t, filepath.Join(prefix, "inner", "x"), "x")
	if !cfg.sourceAllowed(filepath.Join(prefix, "inner", "x")) {
		t.Fatal("nested staging path must pass the prefix boundary")
	}
	if err := os.MkdirAll(filepath.Join(dir, "data-evil"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeBinary(t, filepath.Join(dir, "data-evil", "x"), "x")
	if cfg.sourceAllowed(filepath.Join(dir, "data-evil", "x")) {
		t.Fatal("sibling directory must not pass the prefix boundary")
	}
	// Target + prefixes without the staging directory keep deploy refused: the
	// staging directory is the daemon's root-owned landing zone and cannot be
	// guessed (H2 review fix).
	cfg, err = loadConfig(write(map[string]any{
		"serverBinaryPath":          target,
		"allowDeploySourcePrefixes": []string{prefix},
	}))
	if err != nil || cfg.deployEnabled() {
		t.Fatalf("config without stagingDir must stay disabled: %v", err)
	}
	// Target without prefixes keeps deploy refused.
	cfg, err = loadConfig(write(map[string]any{"serverBinaryPath": target}))
	if err != nil || cfg.deployEnabled() {
		t.Fatalf("target-only config must stay disabled: %v", err)
	}
}
