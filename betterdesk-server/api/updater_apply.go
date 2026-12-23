package api

// Updater apply engine (strangler stage H2).
//
// Install and rollback become real host mutations here: the panel (unprivileged,
// service account) downloads the commit-bound server binary artifact that the
// release workflow publishes for the exact target SHA, verifies it against the
// build manifest (commit, goos/goarch, size, sha256 — the installer's
// verified-download discipline from 1854d99e), writes it to a scratch directory
// in its own data dir, and hands it to the root hostd daemon, which verifies the
// checksums again and copies it into its root-owned staging directory before the
// swap. The swap replaces the live binary behind a timestamped backup; the
// panel then restarts the service. Rollback restores the newest backup the same
// way. The daemon only accepts deploy sources from its own staging directory, so
// a panel-writable location can never pre-plant a swap candidate.
//
// The apply runs in the background as a single-flight job: progress lands in an
// in-memory state plus a journal file (data/.updater_apply.json) so a restart
// mid-apply — the service restart kills this very process — is finalized by the
// next boot instead of stranding the baseline. GET /api/system/updater/status
// exposes the live state (stage, percent, error).
//
// What stays out of H2: console source updates, service-unit patching, .env
// merges and the full native installer experience (stage H3). The Go console
// compiles its web assets into the server binary, so the binary swap carries
// them along; a Node-console host still updates through the Node path.

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/unitronix/betterdesk-server/hostexec"
)

// Journal + download layout inside the console data directory. The download
// scratch is the panel's own untrusted landing zone; the daemon's root-owned
// staging directory (hostd.json stagingDir) is the only place a deploy source
// may come from.
const (
	updaterJournalName     = ".updater_apply.json"
	updaterDownloadDir     = "updater-download"
	updaterBuildName       = "Build & Release Go Server"
	updaterApplyTimeout    = 10 * time.Minute
	updaterMaxArtifactSize = 512 << 20 // 512 MiB stream cap for the artifact zip
	// backupMetaSuffix mirrors the daemon's per-backup provenance file so the
	// panel can rehearse rollbacks and reconcile crashes by reading it.
	backupMetaSuffix = ".meta.json"
)

// updaterApplyState is the observable progress of one apply/rollback job. All
// fields are guarded by updaterMu once the job is running; the status endpoint
// reads the same pointer.
type updaterApplyState struct {
	Op         string `json:"op"` // install | rollback
	Stage      string `json:"stage"`
	Percent    int    `json:"percent"`
	TargetSha  string `json:"targetSha,omitempty"`
	Commit     string `json:"commit,omitempty"`
	BackupPath string `json:"backupPath,omitempty"`
	Restored   string `json:"restoredFrom,omitempty"`
	Error      string `json:"error,omitempty"`
	Operator   string `json:"operator,omitempty"`
	StartedAt  string `json:"startedAt"`
	UpdatedAt  string `json:"updatedAt"`
}

// Stages, in flow order; the percent values are part of the UI contract.
const (
	updaterStageStaging      = "staging"            // 10 — downloading the artifact
	updaterStageVerified     = "verified"           // 40 — manifest identity checked
	updaterStageDeploying    = "deploying"          // 60 — daemon swap in flight
	updaterStageSwapDone     = "swap_done"          // 85 — binary replaced, backup kept
	updaterStageRestarting   = "restarting"         // 90 — service restart requested
	updaterStageRollbackDone = "rollback_swap_done" // 85 — backup restored
	updaterStageRestartFail  = "restart_failed"     // 90 — swap ok, restart failed
	updaterStageFailed       = "failed"             // error recorded
	updaterStageDone         = "done"               // 100 — finalized in-process
)

func updaterStagePercent(stage string) int {
	switch stage {
	case updaterStageStaging:
		return 10
	case updaterStageVerified:
		return 40
	case updaterStageDeploying:
		return 60
	case updaterStageSwapDone, updaterStageRollbackDone:
		return 85
	case updaterStageRestarting, updaterStageRestartFail:
		return 90
	case updaterStageDone:
		return 100
	default:
		return 0
	}
}

func updaterJournalPath(s *Server) string {
	return filepath.Join(s.controlPlaneDataDir(), updaterJournalName)
}

func updaterDownloadPath(s *Server) string {
	return filepath.Join(s.controlPlaneDataDir(), updaterDownloadDir)
}

// updaterServiceName is the systemd/SCM unit the apply restarts last; the
// names mirror hostops.RestartableServices per platform.
func updaterServiceName() string {
	if runtime.GOOS == "windows" {
		return "BetterDeskServer"
	}
	return "betterdesk-server"
}

func updaterAssetName() string {
	name := "betterdesk-server-" + runtime.GOOS + "-" + runtime.GOARCH
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	return name
}

// ---------------------------------------------------------------------------
// Journal persistence: survives the self-restart, finalized on next boot.
// ---------------------------------------------------------------------------

// writeUpdaterJournal persists one state transition atomically. The error is
// never swallowed (H2 review fix): a journal that cannot be written means the
// crash-mid-apply finalization is lost, so callers surface it into the log.
func (s *Server) writeUpdaterJournal(state *updaterApplyState) error {
	state.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	if state.Percent == 0 {
		state.Percent = updaterStagePercent(state.Stage)
	}
	raw, err := json.Marshal(state)
	if err != nil {
		return err
	}
	path := updaterJournalPath(s)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// journalWrite logs a failed journal persistence from the state-transition
// helpers, which hold updaterMu and must not fail the job over bookkeeping.
func (s *Server) journalWrite(state *updaterApplyState, err error) {
	if err != nil {
		log.Printf("[updater] cannot persist the apply journal (op=%s stage=%s): %v", state.Op, state.Stage, err)
	}
}

func (s *Server) removeUpdaterJournal() {
	_ = os.Remove(updaterJournalPath(s))
}

func (s *Server) loadUpdaterJournal() *updaterApplyState {
	raw, err := os.ReadFile(updaterJournalPath(s))
	if err != nil {
		return nil
	}
	state := &updaterApplyState{}
	if err := json.Unmarshal(raw, state); err != nil {
		return nil
	}
	return state
}

// deploySidecarRecord mirrors the daemon's .last-deploy.json sidecar (the
// cmd/hostd deploySidecar): it names what sits at the deploy target now, so a
// panel that died between the swap and swap_done can still reconcile the
// baseline from the daemon's own record instead of discarding the journal.
type deploySidecarRecord struct {
	BackupPath   string `json:"backupPath,omitempty"`
	RestoredFrom string `json:"restoredFrom,omitempty"`
	Commit       string `json:"commit,omitempty"`
	SHA256       string `json:"sha256,omitempty"`
	Size         int64  `json:"size,omitempty"`
	At           string `json:"at"`
}

// loadDeploySidecar reads the daemon's sidecar. In production the deploy target
// IS this process's executable, so the sidecar sits next to it; test builds and
// layouts without a sidecar simply find none and skip reconciliation.
func loadDeploySidecar() *deploySidecarRecord {
	exe, err := os.Executable()
	if err != nil {
		return nil
	}
	raw, err := os.ReadFile(filepath.Join(filepath.Dir(exe), ".last-deploy.json"))
	if err != nil {
		return nil
	}
	record := &deploySidecarRecord{}
	if err := json.Unmarshal(raw, record); err != nil {
		return nil
	}
	return record
}

// backupMetaCommit reads the provenance meta the daemon writes next to each
// binary backup, so a restored baseline can name the commit it carries. A
// missing or unreadable meta yields "" and the caller reports the unknown.
func backupMetaCommit(backupPath string) string {
	raw, err := os.ReadFile(backupPath + backupMetaSuffix)
	if err != nil {
		return ""
	}
	meta := &deploySidecarRecord{}
	if err := json.Unmarshal(raw, meta); err != nil {
		return ""
	}
	return strings.TrimSpace(meta.Commit)
}

// sidecarAtOrAfter reports whether the sidecar's timestamp is not older than
// the job start: a sidecar from an earlier deploy must not finalize this one.
func sidecarAtOrAfter(sidecarAt, startedAt string) bool {
	at, err := time.Parse(time.RFC3339, strings.TrimSpace(sidecarAt))
	if err != nil {
		return false
	}
	start, err := time.Parse(time.RFC3339, strings.TrimSpace(startedAt))
	if err != nil {
		return true
	}
	return !at.Before(start)
}

// finalizeUpdaterJournal runs once at startup. A job that died after the swap
// (the restart it requested killed this process) still owes the baseline: the
// live binary is the new one, so data/.update_sha must record the target
// commit. A rollback journal owes the restored commit. A journal stuck in
// deploying or mid-restore is reconciled against the daemon's .last-deploy.json
// sidecar — the only proof the privileged swap actually landed (H2 review fix):
// without it those journals are discarded with a warning, never finalized on
// faith.
func (s *Server) finalizeUpdaterJournal() {
	state := s.loadUpdaterJournal()
	if state == nil {
		return
	}
	sidecar := loadDeploySidecar()
	switch {
	case state.Op == "install" && (state.Stage == updaterStageSwapDone || state.Stage == updaterStageRestarting) && state.TargetSha != "":
		s.writeUpdateSha(state.TargetSha)
		log.Printf("[updater] journal finalized: binary swapped to %s before restart; baseline recorded", shortSha(state.TargetSha))
	case state.Op == "install" && state.Stage == updaterStageDeploying && state.TargetSha != "":
		// Crash between the deploy call and the swap_done journal write. The
		// daemon writes the sidecar only after the atomic rename, and it names
		// the commit that went live: a match is proof the swap landed.
		if sidecar != nil && strings.TrimSpace(sidecar.Commit) == strings.TrimSpace(state.TargetSha) {
			s.writeUpdateSha(state.TargetSha)
			log.Printf("[updater] journal finalized after crash mid-swap: the daemon sidecar confirms %s is live; baseline recorded", shortSha(state.TargetSha))
		} else {
			log.Printf("[updater] discarding apply journal stuck at deploying (target=%s): no daemon sidecar proof the swap landed", shortSha(state.TargetSha))
		}
	case state.Op == "rollback" && state.Stage == updaterStageStaging:
		// Crash during the restore call. The sidecar the daemon writes after
		// the restore rename names the backup; the per-backup meta names the
		// baseline commit it carries.
		if sidecar != nil && strings.TrimSpace(sidecar.RestoredFrom) != "" && sidecarAtOrAfter(sidecar.At, state.StartedAt) {
			commit := backupMetaCommit(sidecar.RestoredFrom)
			if commit != "" {
				s.writeUpdateSha(commit)
				log.Printf("[updater] journal finalized after crash mid-rollback: %s restored from %s; baseline recorded", shortSha(commit), filepath.Base(sidecar.RestoredFrom))
			} else {
				log.Printf("[updater] rollback restored %s but its provenance meta is missing; baseline left unknown", filepath.Base(sidecar.RestoredFrom))
			}
		} else {
			log.Printf("[updater] discarding rollback journal stuck at staging: no daemon sidecar proof the restore landed")
		}
	case state.Op == "rollback" && state.Stage == updaterStageRollbackDone && state.Commit != "":
		s.writeUpdateSha(state.Commit)
		log.Printf("[updater] journal finalized: rollback to %s completed before restart; baseline recorded", shortSha(state.Commit))
	case state.Op == "install" && state.Stage == updaterStageRestartFail && state.TargetSha != "":
		// The swap succeeded even though the restart did not; the baseline is
		// the new commit so the next check compares against what is on disk.
		s.writeUpdateSha(state.TargetSha)
		log.Printf("[updater] journal finalized after restart failure: binary is %s; baseline recorded", shortSha(state.TargetSha))
	case state.Op == "rollback" && state.Stage == updaterStageRestartFail && state.Commit != "":
		// Same rule in the rollback direction: the restore landed, the restart
		// did not, and the restored commit is the baseline now on disk.
		s.writeUpdateSha(state.Commit)
		log.Printf("[updater] journal finalized after rollback restart failure: binary is %s; baseline recorded", shortSha(state.Commit))
	default:
		log.Printf("[updater] discarding stale apply journal (op=%s stage=%s): no binary swap to finalize", state.Op, state.Stage)
	}
	s.removeUpdaterJournal()
}

func shortSha(sha string) string {
	if len(sha) > 12 {
		return sha[:12]
	}
	return sha
}

func (s *Server) writeUpdateSha(sha string) {
	sha = strings.TrimSpace(sha)
	if sha == "" {
		return
	}
	path := filepath.Join(s.controlPlaneDataDir(), ".update_sha")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		log.Printf("[updater] cannot record baseline: %v", err)
		return
	}
	if err := os.WriteFile(path, []byte(sha+"\n"), 0o600); err != nil {
		log.Printf("[updater] cannot record baseline: %v", err)
	}
}

// ---------------------------------------------------------------------------
// Apply state transitions (single flight, guarded by updaterMu).
// ---------------------------------------------------------------------------

// setUpdaterApplyStage records one transition in memory and in the journal.
// An empty errMsg clears a stale error so success stages read clean.
func (s *Server) setUpdaterApplyStage(state *updaterApplyState, stage, errMsg string) {
	s.updaterMu.Lock()
	state.Stage = stage
	state.Error = errMsg
	state.Percent = updaterStagePercent(stage)
	state.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	s.updaterApply = state
	err := s.writeUpdaterJournal(state)
	s.updaterMu.Unlock()
	s.journalWrite(state, err)
}

// setUpdaterDeployResult keeps the daemon's answer visible for the status
// endpoint and the journal finalizer.
func (s *Server) setUpdaterDeployResult(state *updaterApplyState, backupPath, commit string) {
	s.updaterMu.Lock()
	state.BackupPath = backupPath
	state.Commit = commit
	err := s.writeUpdaterJournal(state)
	s.updaterMu.Unlock()
	s.journalWrite(state, err)
}

func (s *Server) setUpdaterRestoreResult(state *updaterApplyState, restored, commit string) {
	s.updaterMu.Lock()
	state.Restored = restored
	if commit != "" {
		state.Commit = commit
	}
	err := s.writeUpdaterJournal(state)
	s.updaterMu.Unlock()
	s.journalWrite(state, err)
}

func (s *Server) updaterApplyActive() bool {
	s.updaterMu.Lock()
	defer s.updaterMu.Unlock()
	return s.updaterApplyRunning
}

func (s *Server) beginUpdaterApply(op, targetSha, operator string) *updaterApplyState {
	now := time.Now().UTC().Format(time.RFC3339)
	state := &updaterApplyState{Op: op, TargetSha: targetSha, Operator: operator, StartedAt: now, UpdatedAt: now}
	s.updaterMu.Lock()
	s.updaterApplyRunning = true
	s.updaterApply = state
	err := s.writeUpdaterJournal(state)
	s.updaterMu.Unlock()
	s.journalWrite(state, err)
	return state
}

// endUpdaterApply clears the single-flight flag; the final stage stays visible
// for the status endpoint until the next apply or boot.
func (s *Server) endUpdaterApply() {
	s.updaterMu.Lock()
	s.updaterApplyRunning = false
	s.updaterMu.Unlock()
}

// updaterApplySnapshot is what the status endpoint reports: the live job, or
// a journal left behind by a boot that died mid-apply. The live state is
// copied under the lock (H2 review fix) so the handler never races the job's
// in-place stage transitions.
func (s *Server) updaterApplySnapshot() *updaterApplyState {
	s.updaterMu.Lock()
	defer s.updaterMu.Unlock()
	if s.updaterApply != nil {
		snapshot := *s.updaterApply
		return &snapshot
	}
	return s.loadUpdaterJournal()
}

// ---------------------------------------------------------------------------
// Artifact resolution: the commit-bound build the release workflow publishes.
// ---------------------------------------------------------------------------

// updaterManifest is the per-asset manifest the workflow builds next to every
// binary; it is the identity the swap verifies against.
type updaterManifest struct {
	Commit  string `json:"commit"`
	Version string `json:"version"`
	Goos    string `json:"goos"`
	Goarch  string `json:"goarch"`
	Asset   string `json:"asset"`
	Size    int64  `json:"size"`
	SHA256  string `json:"sha256"`
}

type updaterArtifact struct {
	RunID    int64
	AssetID  int64
	Name     string
	Manifest updaterManifest
	Binary   []byte
}

func updaterGitHubToken() string {
	return strings.TrimSpace(os.Getenv("UPDATE_GITHUB_TOKEN"))
}

func updaterFetchGitHubJSON(ctx context.Context, client *http.Client, url string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	req.Header.Set("User-Agent", "BetterDesk-panel-updater")
	if token := updaterGitHubToken(); token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 2*1024*1024))
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("github API returned %d for %s", resp.StatusCode, url)
	}
	return json.Unmarshal(body, out)
}

// updaterResolveArtifact finds the successful "Build & Release Go Server" run
// bound to the target SHA, picks this platform's asset and returns the binary
// plus its manifest. Private repositories refuse anonymous artifact downloads,
// so a configured UPDATE_GITHUB_TOKEN rides along.
func updaterResolveArtifact(ctx context.Context, client *http.Client, apiBase, repo, sha string) (*updaterArtifact, error) {
	var runs struct {
		WorkflowRuns []struct {
			ID         int64  `json:"id"`
			Name       string `json:"name"`
			Status     string `json:"status"`
			Conclusion string `json:"conclusion"`
		} `json:"workflow_runs"`
	}
	runsURL := fmt.Sprintf("%s/repos/%s/actions/runs?head_sha=%s&per_page=30", apiBase, repo, sha)
	if err := updaterFetchGitHubJSON(ctx, client, runsURL, &runs); err != nil {
		return nil, err
	}
	var runID int64
	for _, run := range runs.WorkflowRuns {
		if run.Name == updaterBuildName && run.Status == "completed" && run.Conclusion == "success" {
			runID = run.ID
			break
		}
	}
	if runID == 0 {
		return nil, errors.New("no successful commit-bound server build for this commit")
	}

	var artifacts struct {
		Artifacts []struct {
			ID      int64  `json:"id"`
			Name    string `json:"name"`
			Expired bool   `json:"expired"`
		} `json:"artifacts"`
	}
	if err := updaterFetchGitHubJSON(ctx, client, fmt.Sprintf("%s/repos/%s/actions/runs/%d/artifacts", apiBase, repo, runID), &artifacts); err != nil {
		return nil, err
	}
	assetName := updaterAssetName()
	var assetID int64
	for _, artifact := range artifacts.Artifacts {
		if artifact.Name == assetName && !artifact.Expired {
			assetID = artifact.ID
			break
		}
	}
	if assetID == 0 {
		return nil, fmt.Errorf("the build run carries no %s artifact", assetName)
	}

	zipBody, err := updaterDownloadZip(ctx, client, fmt.Sprintf("%s/repos/%s/actions/artifacts/%d/zip", apiBase, repo, assetID))
	if err != nil {
		return nil, err
	}
	artifactOut, err := parseArtifactZip(zipBody, sha, assetName)
	if err != nil {
		return nil, err
	}
	artifactOut.RunID = runID
	artifactOut.AssetID = assetID
	return artifactOut, nil
}

func updaterDownloadZip(ctx context.Context, client *http.Client, url string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	if token := updaterGitHubToken(); token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("artifact download returned %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, updaterMaxArtifactSize+1))
	if err != nil {
		return nil, err
	}
	if int64(len(body)) > updaterMaxArtifactSize {
		return nil, errors.New("artifact download exceeds the size cap")
	}
	return body, nil
}

// parseArtifactZip pulls the binary and its manifest out of the artifact zip
// and verifies the manifest identity: this exact commit, this exact platform,
// the size and checksum of the bytes at hand. Nothing is ever written from
// entry names (zip-slip is impossible: only base-name matches are read).
func parseArtifactZip(raw []byte, sha, assetName string) (*updaterArtifact, error) {
	reader, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		return nil, fmt.Errorf("artifact zip is unreadable: %w", err)
	}
	var binary []byte
	var manifestRaw []byte
	for _, entry := range reader.File {
		base := filepath.Base(filepath.ToSlash(entry.Name))
		switch base {
		case assetName:
			if entry.FileInfo().IsDir() {
				continue
			}
			if binary, err = readZipEntry(entry, updaterMaxArtifactSize); err != nil {
				return nil, err
			}
		case assetName + ".manifest.json":
			if manifestRaw, err = readZipEntry(entry, 64*1024); err != nil {
				return nil, err
			}
		}
	}
	if binary == nil || manifestRaw == nil {
		return nil, fmt.Errorf("artifact zip lacks %s or its manifest", assetName)
	}
	manifest := updaterManifest{}
	if err := json.Unmarshal(manifestRaw, &manifest); err != nil {
		return nil, errors.New("artifact manifest is not valid JSON")
	}
	if !strings.EqualFold(strings.TrimSpace(manifest.Commit), strings.TrimSpace(sha)) {
		return nil, fmt.Errorf("artifact manifest commit %s does not match target %s", manifest.Commit, sha)
	}
	if manifest.Goos != runtime.GOOS || manifest.Goarch != runtime.GOARCH {
		return nil, fmt.Errorf("artifact manifest targets %s/%s, this host is %s/%s", manifest.Goos, manifest.Goarch, runtime.GOOS, runtime.GOARCH)
	}
	if manifest.Size != int64(len(binary)) {
		return nil, fmt.Errorf("artifact size %d does not match the manifest %d", len(binary), manifest.Size)
	}
	sum := sha256.Sum256(binary)
	if !strings.EqualFold(hex.EncodeToString(sum[:]), strings.TrimSpace(manifest.SHA256)) {
		return nil, errors.New("artifact sha256 does not match the manifest")
	}
	return &updaterArtifact{Name: assetName, Manifest: manifest, Binary: binary}, nil
}

func readZipEntry(entry *zip.File, cap int64) ([]byte, error) {
	rc, err := entry.Open()
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	body, err := io.ReadAll(io.LimitReader(rc, cap+1))
	if err != nil {
		return nil, err
	}
	if int64(len(body)) > cap {
		return nil, errors.New("artifact zip entry exceeds the size cap")
	}
	return body, nil
}

// ---------------------------------------------------------------------------
// The background apply job.
// ---------------------------------------------------------------------------

// runUpdaterApply executes one install or rollback end to end. It owns the
// single-flight flag: every exit path clears it and leaves the final stage for
// the status endpoint. The restart step usually kills this process; the journal
// finalizer on the next boot completes the baseline in that case.
func (s *Server) runUpdaterApply(state *updaterApplyState, applier hostexec.UpdateApplier, runner hostexec.Runner) {
	defer s.endUpdaterApply()
	ctx, cancel := context.WithTimeout(context.Background(), updaterApplyTimeout)
	defer cancel()

	fail := func(stage, message string) {
		s.setUpdaterApplyStage(state, stage, message)
		s.auditBackground(state, "updater_"+state.Op+"_failed",
			map[string]string{"stage": stage, "target": state.TargetSha, "error": message})
	}

	// Probe the deploy gate first: a host whose hostd.json lacks the deploy
	// configuration refuses before any download. An unreachable probe is not
	// fatal here — the deploy call reports the same condition.
	if check, err := runner.InspectDeploy(ctx); err != nil {
		if !errors.Is(err, hostexec.ErrUnavailable) {
			fail(updaterStageFailed, "deploy gate probe failed: "+err.Error())
			return
		}
	} else if !check.Allowed {
		fail(updaterStageFailed, "deploy gate refused: "+check.Reason)
		return
	}

	if state.Op == "rollback" {
		s.runUpdaterRollback(ctx, state, applier, runner, fail)
		return
	}

	// Install: stage → verify → deploy → restart.
	s.setUpdaterApplyStage(state, updaterStageStaging, "")
	repo, apiBase := updaterRepoAndAPI()
	client := &http.Client{Timeout: 2 * time.Minute}
	artifact, err := updaterResolveArtifact(ctx, client, apiBase, repo, state.TargetSha)
	if err != nil {
		fail(updaterStageFailed, "artifact fetch failed: "+err.Error())
		return
	}

	s.setUpdaterApplyStage(state, updaterStageVerified, "")
	// The download lands in the panel's own scratch directory; it is still
	// untrusted until the daemon verifies the checksums and copies it into its
	// root-owned staging directory (stage_server_binary). Deploy only accepts
	// that staged copy, so a panel-writable location can never pre-plant a swap
	// candidate (H2 review fix).
	downloadDir := updaterDownloadPath(s)
	if err := os.MkdirAll(downloadDir, 0o700); err != nil {
		fail(updaterStageFailed, "cannot create the download directory: "+err.Error())
		return
	}
	downloaded := filepath.Join(downloadDir, "betterdesk-server-"+shortSha(state.TargetSha))
	tmp := downloaded + ".part"
	if err := os.WriteFile(tmp, artifact.Binary, 0o600); err != nil {
		os.Remove(tmp)
		fail(updaterStageFailed, "cannot write the downloaded binary: "+err.Error())
		return
	}
	if err := os.Rename(tmp, downloaded); err != nil {
		os.Remove(tmp)
		fail(updaterStageFailed, "cannot finalize the downloaded binary: "+err.Error())
		return
	}

	s.setUpdaterApplyStage(state, updaterStageDeploying, "")
	staged, err := applier.StageUpdate(ctx, hostexec.StageUpdateRequest{
		Source: downloaded, SHA256: artifact.Manifest.SHA256, Size: artifact.Manifest.Size,
	})
	if err != nil {
		os.Remove(downloaded)
		fail(updaterStageFailed, "daemon staging failed: "+err.Error())
		return
	}
	result, err := applier.DeployUpdate(ctx, hostexec.UpdateDeployRequest{
		Source: staged.StagedPath, SHA256: artifact.Manifest.SHA256, Size: artifact.Manifest.Size,
		Commit:         state.TargetSha,
		PreviousCommit: strings.TrimSpace(s.updaterLocalSha()),
	})
	// The scratch download is spent once the daemon holds its own verified copy.
	os.Remove(downloaded)
	if err != nil {
		fail(updaterStageFailed, "binary deploy failed: "+err.Error())
		return
	}
	s.setUpdaterDeployResult(state, result.BackupPath, result.Commit)
	s.setUpdaterApplyStage(state, updaterStageSwapDone, "")

	s.restartAfterSwap(ctx, state, runner)
}

// restartAfterSwap requests the service restart and finalizes in-process when
// the restart answers without killing us (dev layouts, containers without the
// unit). A transport death here is the expected production path: the journal
// stays at swap_done and the next boot finalizes it.
func (s *Server) restartAfterSwap(ctx context.Context, state *updaterApplyState, runner hostexec.Runner) {
	service := updaterServiceName()
	s.setUpdaterApplyStage(state, updaterStageRestarting, "")
	if err := runner.Restart(ctx, service); err != nil {
		// The swap is real; the restart is not. Keep the journal so the
		// baseline still finalizes when the operator restarts by hand.
		s.setUpdaterApplyStage(state, updaterStageRestartFail, "service restart failed: "+err.Error())
		s.auditBackground(state, "updater_"+state.Op+"_restart_failed",
			map[string]string{"service": service, "error": err.Error()})
		return
	}
	baseline := state.baselineSha()
	if strings.TrimSpace(baseline) == "" {
		// An empty baseline (a rollback whose daemon answer carried no commit)
		// must not overwrite a known one with ""; say so instead of guessing.
		log.Printf("[updater] %s finished without a baseline commit; data/.update_sha left untouched", state.Op)
	} else {
		s.writeUpdateSha(baseline)
	}
	s.setUpdaterApplyStage(state, updaterStageDone, "")
	s.removeUpdaterJournal()
	s.auditBackground(state, "updater_"+state.Op+"_completed",
		map[string]string{"target": state.TargetSha, "backup": state.BackupPath})
}

// baselineSha is the commit data/.update_sha must name after the job: the
// target for install, the restored commit for rollback.
func (state *updaterApplyState) baselineSha() string {
	if state.Op == "rollback" {
		return state.Commit
	}
	return state.TargetSha
}

func (s *Server) runUpdaterRollback(ctx context.Context, state *updaterApplyState, applier hostexec.UpdateApplier, runner hostexec.Runner, fail func(string, string)) {
	s.setUpdaterApplyStage(state, updaterStageStaging, "")
	result, err := applier.RestoreUpdate(ctx)
	if err != nil {
		fail(updaterStageFailed, "restore failed: "+err.Error())
		return
	}
	// The daemon's restore answer names the backup and, via the per-backup meta
	// written at deploy time, the baseline commit rollback restores.
	s.setUpdaterRestoreResult(state, result.RestoredFrom, result.Commit)
	s.setUpdaterApplyStage(state, updaterStageRollbackDone, "")
	s.restartAfterSwap(ctx, state, runner)
}

// auditBackground records one apply-job audit entry without a live HTTP
// request: the operator identity comes from the job state instead of the
// request context, following the auditHostOperation pattern.
func (s *Server) auditBackground(state *updaterApplyState, action string, details map[string]string) {
	r := &http.Request{}
	if strings.TrimSpace(state.Operator) != "" {
		r = r.WithContext(context.WithValue(r.Context(), ctxKeyUsername, state.Operator))
	}
	s.auditHostOperation(r, action, details)
}
