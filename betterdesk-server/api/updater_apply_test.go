package api

// Stage H2 apply-engine tests: the panel-side half of the real install and
// rollback, driven through the handlers with a stub UpdateApplier runner and a
// fake GitHub artifact endpoint. The daemon-side swap has its own tests in
// cmd/hostd (deploy_test.go); hostexec round-trips are covered in
// hostexec/hostd_test.go.

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/unitronix/betterdesk-server/audit"
	"github.com/unitronix/betterdesk-server/hostexec"
)

// applyStubRunner layers the UpdateApplier surface onto stubRunner so the
// handler capability gate sees a hostd-like runner.
type applyStubRunner struct {
	*stubRunner
	mu           sync.Mutex
	stageReqs    []hostexec.StageUpdateRequest
	stageRes     hostexec.StageUpdateResult
	stageErr     error
	stageDir     string // lazily created fake root-owned staging directory
	deployReqs   []hostexec.UpdateDeployRequest
	deployRes    hostexec.UpdateDeployResult
	deployErr    error
	restoreRes   hostexec.UpdateRestoreResult
	restoreErr   error
	restoreCalls int
	blockDeploy  chan struct{} // non-nil: DeployUpdate waits until closed
}

// StageUpdate mimics the daemon: it verifies nothing here but copies the
// download into the stub's staging directory and hands back the staged path,
// so deploy requests carry what the real daemon would accept.
func (r *applyStubRunner) StageUpdate(_ context.Context, req hostexec.StageUpdateRequest) (hostexec.StageUpdateResult, error) {
	r.mu.Lock()
	r.stageReqs = append(r.stageReqs, req)
	res, err := r.stageRes, r.stageErr
	dir := r.stageDir
	r.mu.Unlock()
	if err != nil {
		return hostexec.StageUpdateResult{}, err
	}
	if dir == "" {
		dir = filepath.Join(os.TempDir(), "betterdesk-apply-stub-staging")
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return hostexec.StageUpdateResult{}, err
		}
		r.mu.Lock()
		r.stageDir = dir
		r.mu.Unlock()
	}
	data, err := os.ReadFile(req.Source)
	if err != nil {
		return hostexec.StageUpdateResult{}, err
	}
	staged := filepath.Join(dir, "betterdesk-server-staged")
	if err := os.WriteFile(staged, data, 0o600); err != nil {
		return hostexec.StageUpdateResult{}, err
	}
	return hostexec.StageUpdateResult{StagedPath: staged, SHA256: res.SHA256, Size: req.Size}, nil
}

func (r *applyStubRunner) DeployUpdate(_ context.Context, req hostexec.UpdateDeployRequest) (hostexec.UpdateDeployResult, error) {
	r.mu.Lock()
	r.deployReqs = append(r.deployReqs, req)
	r.mu.Unlock()
	if r.blockDeploy != nil {
		<-r.blockDeploy
	}
	r.mu.Lock()
	res, err := r.deployRes, r.deployErr
	r.mu.Unlock()
	if err != nil {
		return hostexec.UpdateDeployResult{}, err
	}
	return res, nil
}

func (r *applyStubRunner) RestoreUpdate(context.Context) (hostexec.UpdateRestoreResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.restoreCalls++
	if r.restoreErr != nil {
		return hostexec.UpdateRestoreResult{}, r.restoreErr
	}
	return r.restoreRes, nil
}

// InspectDeploy defaults to the configured gate so tests only need to spell
// out the refusals they exercise.
func (r *applyStubRunner) InspectDeploy(context.Context) (hostexec.DeployCheck, error) {
	cfg := r.stubRunner.deployCheck
	if r.stubRunner.deployErr != nil || cfg.Reason != "" || cfg.TargetPath != "" {
		return cfg, r.stubRunner.deployErr
	}
	return hostexec.DeployCheck{Allowed: true, TargetPath: "/usr/local/bin/betterdesk-server"}, nil
}

// applyTestServer wires DATA_DIR, the hostd mode and the fake GitHub API.
func applyTestServer(t *testing.T, runner hostexec.Runner, apiBase string) (*Server, string) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("DATA_DIR", dir)
	t.Setenv("HOST_UPDATE_MODE", "hostd")
	t.Setenv("BETTERDESK_UPDATE_API", apiBase)
	t.Setenv("BETTERDESK_UPDATE_REPO", "UNITRONIX/BetterDesk")
	t.Setenv("BETTERDESK_RUNNING_IN_CONTAINER", "")
	t.Setenv("UPDATE_GITHUB_TOKEN", "")
	t.Setenv("UPDATE_GITHUB_BRANCH", "main")
	return hostOpsServer(t, runner), dir
}

// buildArtifactZip packs the platform binary and its manifest the way the
// release workflow's upload-artifact step does.
func buildArtifactZip(t *testing.T, sha string, binary []byte, mutate func(m *updaterManifest)) []byte {
	t.Helper()
	sum := sha256.Sum256(binary)
	manifest := updaterManifest{
		Commit: sha, Version: "1.2.3", Goos: runtime.GOOS, Goarch: runtime.GOARCH,
		Asset: updaterAssetName(), Size: int64(len(binary)), SHA256: hex.EncodeToString(sum[:]),
	}
	if mutate != nil {
		mutate(&manifest)
	}
	raw, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	fw, err := zw.Create("betterdesk-server/" + updaterAssetName())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fw.Write(binary); err != nil {
		t.Fatal(err)
	}
	mw, err := zw.Create(updaterAssetName() + ".manifest.json")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := mw.Write(raw); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// fakeGitHubArtifacts serves the runs/artifacts/zip endpoints the apply engine
// hits, pinned to one commit sha and one binary.
func fakeGitHubArtifacts(t *testing.T, sha string, binary []byte, mutate func(m *updaterManifest)) *httptest.Server {
	t.Helper()
	zipBody := buildArtifactZip(t, sha, binary, mutate)
	mux := http.NewServeMux()
	mux.HandleFunc("/repos/UNITRONIX/BetterDesk/actions/runs", func(w http.ResponseWriter, r *http.Request) {
		if got := r.URL.Query().Get("head_sha"); got != sha {
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"workflow_runs":[]}`)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"workflow_runs":[{"id":42,"name":%q,"status":"completed","conclusion":"success"}]}`, updaterBuildName)
	})
	mux.HandleFunc("/repos/UNITRONIX/BetterDesk/actions/runs/42/artifacts", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"artifacts":[{"id":7,"name":%q,"expired":false}]}`, updaterAssetName())
	})
	mux.HandleFunc("/repos/UNITRONIX/BetterDesk/actions/artifacts/7/zip", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/zip")
		_, _ = w.Write(zipBody)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func updaterApplyRec(t *testing.T, srv *Server, body string) (map[string]any, *httptest.ResponseRecorder) {
	t.Helper()
	rec := httptest.NewRecorder()
	srv.handleUpdaterInstall(rec, httptest.NewRequest(http.MethodPost, "/api/system/updater/install", strings.NewReader(body)))
	return decodeBody(t, rec), rec
}

func updaterRollbackRec(t *testing.T, srv *Server, body string) (map[string]any, *httptest.ResponseRecorder) {
	t.Helper()
	rec := httptest.NewRecorder()
	srv.handleUpdaterRollback(rec, httptest.NewRequest(http.MethodPost, "/api/system/updater/rollback", strings.NewReader(body)))
	return decodeBody(t, rec), rec
}

// waitApplyStage polls the single-flight flag and the snapshot until the job
// leaves "staging" for a terminal stage.
func waitApplyStage(t *testing.T, srv *Server, wantStages ...string) *updaterApplyState {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if !srv.updaterApplyActive() {
			state := srv.updaterApplySnapshot()
			if state == nil {
				t.Fatal("apply finished without a final state")
			}
			for _, want := range wantStages {
				if state.Stage == want {
					return state
				}
			}
			t.Fatalf("apply ended in stage %q (error %q), want one of %v", state.Stage, state.Error, wantStages)
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("apply did not finish in time")
	return nil
}

func TestUpdaterApplyHappyPath(t *testing.T) {
	binary := []byte("fake-server-binary")
	github := fakeGitHubArtifacts(t, "targetsha1", binary, nil)
	runner := &applyStubRunner{
		stubRunner: &stubRunner{availability: hostexec.Availability{Path: "hostd", Applicable: true, Available: true}},
		deployRes:  hostexec.UpdateDeployResult{TargetPath: "/usr/local/bin/betterdesk-server", BackupPath: "/usr/local/bin/betterdesk-server.bak-1", Commit: "targetsha1"},
	}
	srv, dir := applyTestServer(t, runner, github.URL)

	body, rec := updaterApplyRec(t, srv, `{"targetSha":"targetsha1"}`)
	if rec.Code != http.StatusAccepted || body["accepted"] != true {
		t.Fatalf("install accepted: %d %s", rec.Code, rec.Body.String())
	}
	state := waitApplyStage(t, srv, updaterStageDone)

	if state.Percent != 100 || state.Error != "" {
		t.Fatalf("final state: %+v", state)
	}
	runner.mu.Lock()
	reqs := runner.deployReqs
	stages := runner.stageReqs
	runner.mu.Unlock()
	if len(reqs) != 1 {
		t.Fatalf("deploy calls: %d", len(reqs))
	}
	sum := sha256.Sum256(binary)
	if reqs[0].Commit != "targetsha1" || reqs[0].SHA256 != hex.EncodeToString(sum[:]) || reqs[0].Size != int64(len(binary)) {
		t.Fatalf("deploy request identity: %+v", reqs[0])
	}
	// The download goes through the daemon's stage action first, and deploy
	// only ever receives the staged path the stub handed back.
	if len(stages) != 1 {
		t.Fatalf("stage calls: %d", len(stages))
	}
	if !strings.Contains(stages[0].Source, updaterDownloadDir) {
		t.Fatalf("download outside the scratch dir: %q", stages[0].Source)
	}
	if stages[0].SHA256 != hex.EncodeToString(sum[:]) || stages[0].Size != int64(len(binary)) {
		t.Fatalf("stage request identity: %+v", stages[0])
	}
	if reqs[0].Source == stages[0].Source {
		t.Fatal("deploy must receive the daemon's staged path, not the panel scratch file")
	}
	if !filepath.IsAbs(reqs[0].Source) {
		t.Fatalf("staged source must be absolute: %q", reqs[0].Source)
	}
	if _, err := os.Stat(reqs[0].Source); err != nil {
		t.Fatalf("staged binary missing: %v", err)
	}
	if len(runner.restarted) == 0 || runner.restarted[0] != updaterServiceName() {
		t.Fatalf("restart: %v", runner.restarted)
	}
	if got, err := os.ReadFile(filepath.Join(dir, ".update_sha")); err != nil || strings.TrimSpace(string(got)) != "targetsha1" {
		t.Fatalf("baseline: %q %v", got, err)
	}
	if _, err := os.Stat(updaterJournalPath(srv)); !os.IsNotExist(err) {
		t.Fatalf("journal must be cleared after a clean finalize: %v", err)
	}
}

func TestUpdaterApplyBusySingleFlight(t *testing.T) {
	binary := []byte("fake-server-binary")
	github := fakeGitHubArtifacts(t, "targetsha2", binary, nil)
	runner := &applyStubRunner{
		stubRunner:  &stubRunner{availability: hostexec.Availability{Path: "hostd", Applicable: true, Available: true}},
		deployRes:   hostexec.UpdateDeployResult{BackupPath: "x.bak.1"},
		blockDeploy: make(chan struct{}),
	}
	srv, _ := applyTestServer(t, runner, github.URL)

	body, rec := updaterApplyRec(t, srv, `{"targetSha":"targetsha2"}`)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("first apply: %d %s", rec.Code, rec.Body.String())
	}
	// Wait until the job is inside DeployUpdate, then fire a second apply.
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && len(collectDeployReqs(runner)) == 0 {
		time.Sleep(10 * time.Millisecond)
	}
	body2, rec2 := updaterApplyRec(t, srv, `{"targetSha":"targetsha2"}`)
	if rec2.Code != http.StatusConflict || body2["code"] != "updater_apply_busy" {
		t.Fatalf("busy: %d %s", rec2.Code, rec2.Body.String())
	}
	// Rollback is single-flight against install as well.
	_, rec3 := updaterRollbackRec(t, srv, `{}`)
	if rec3.Code != http.StatusConflict || decodeBody(t, rec3)["code"] != "updater_apply_busy" {
		t.Fatalf("rollback busy: %d", rec3.Code)
	}
	close(runner.blockDeploy)
	waitApplyStage(t, srv, updaterStageDone)
	// The flag clears: a fresh apply is accepted again.
	if srv.updaterApplyActive() {
		t.Fatal("single-flight flag stuck")
	}
	_ = body
}

func collectDeployReqs(r *applyStubRunner) []hostexec.UpdateDeployRequest {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]hostexec.UpdateDeployRequest(nil), r.deployReqs...)
}

func TestUpdaterApplyDryRunPreflight(t *testing.T) {
	binary := []byte("fake-server-binary")
	github := fakeGitHubArtifacts(t, "targetsha3", binary, nil)
	runner := &applyStubRunner{
		stubRunner: &stubRunner{
			availability: hostexec.Availability{Path: "hostd", Applicable: true, Available: true},
			deployCheck:  hostexec.DeployCheck{Allowed: true, TargetPath: "/usr/local/bin/betterdesk-server"},
		},
		deployRes: hostexec.UpdateDeployResult{BackupPath: "x.bak.1"},
	}
	srv, dir := applyTestServer(t, runner, github.URL)

	body, rec := updaterApplyRec(t, srv, `{"dryRun":true,"targetSha":"targetsha3"}`)
	if rec.Code != http.StatusOK || body["dryRun"] != true {
		t.Fatalf("dry run: %d %s", rec.Code, rec.Body.String())
	}
	plan, _ := body["plan"].(map[string]any)
	if plan["targetSha"] != "targetsha3" || plan["deployAllowed"] != true || plan["service"] != updaterServiceName() {
		t.Fatalf("plan: %+v", plan)
	}
	if plan["asset"] != updaterAssetName() {
		t.Fatalf("plan asset: %v", plan["asset"])
	}
	// No side effects: nothing deployed, nothing staged, no journal, no baseline.
	if len(collectDeployReqs(runner)) != 0 {
		t.Fatal("dry run must not deploy")
	}
	if _, err := os.Stat(updaterJournalPath(srv)); !os.IsNotExist(err) {
		t.Fatalf("dry run wrote the journal: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, ".update_sha")); !os.IsNotExist(err) {
		t.Fatalf("dry run wrote the baseline: %v", err)
	}
}

func TestUpdaterApplyDeployFailureKeepsOldBinary(t *testing.T) {
	binary := []byte("fake-server-binary")
	github := fakeGitHubArtifacts(t, "targetsha4", binary, nil)
	runner := &applyStubRunner{
		stubRunner: &stubRunner{availability: hostexec.Availability{Path: "hostd", Applicable: true, Available: true}},
		deployErr:  fmt.Errorf("staged checksum does not match the manifest"),
	}
	srv, dir := applyTestServer(t, runner, github.URL)

	_, rec := updaterApplyRec(t, srv, `{"targetSha":"targetsha4"}`)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("accept: %d", rec.Code)
	}
	state := waitApplyStage(t, srv, updaterStageFailed)
	if !strings.Contains(state.Error, "checksum") {
		t.Fatalf("failure reason: %q", state.Error)
	}
	if len(runner.restarted) != 0 {
		t.Fatalf("a failed deploy must not restart the service: %v", runner.restarted)
	}
	if _, err := os.Stat(filepath.Join(dir, ".update_sha")); !os.IsNotExist(err) {
		t.Fatalf("failed apply wrote the baseline: %v", err)
	}
	if _, err := os.Stat(updaterJournalPath(srv)); err != nil {
		t.Fatalf("failed apply should leave its journal for operators: %v", err)
	}
}

func TestUpdaterApplyManifestIdentityRefused(t *testing.T) {
	binary := []byte("fake-server-binary")
	// The manifest names another commit: the identity gate must refuse before
	// anything reaches the daemon.
	github := fakeGitHubArtifacts(t, "targetsha5", binary, func(m *updaterManifest) {
		m.Commit = "someothercommit"
	})
	runner := &applyStubRunner{
		stubRunner: &stubRunner{availability: hostexec.Availability{Path: "hostd", Applicable: true, Available: true}},
		deployRes:  hostexec.UpdateDeployResult{BackupPath: "x.bak.1"},
	}
	srv, _ := applyTestServer(t, runner, github.URL)

	updaterApplyRec(t, srv, `{"targetSha":"targetsha5"}`)
	state := waitApplyStage(t, srv, updaterStageFailed)
	if !strings.Contains(state.Error, "manifest commit") {
		t.Fatalf("identity refusal: %q", state.Error)
	}
	if len(collectDeployReqs(runner)) != 0 || len(runner.restarted) != 0 {
		t.Fatal("identity refusal must not touch the daemon or the service")
	}
}

func TestUpdaterApplyChecksumMismatchRefused(t *testing.T) {
	binary := []byte("fake-server-binary")
	github := fakeGitHubArtifacts(t, "targetsha6", binary, func(m *updaterManifest) {
		m.SHA256 = strings.Repeat("ab", 32)
	})
	runner := &applyStubRunner{
		stubRunner: &stubRunner{availability: hostexec.Availability{Path: "hostd", Applicable: true, Available: true}},
		deployRes:  hostexec.UpdateDeployResult{BackupPath: "x.bak.1"},
	}
	srv, _ := applyTestServer(t, runner, github.URL)

	updaterApplyRec(t, srv, `{"targetSha":"targetsha6"}`)
	state := waitApplyStage(t, srv, updaterStageFailed)
	if !strings.Contains(state.Error, "sha256") {
		t.Fatalf("checksum refusal: %q", state.Error)
	}
	if len(collectDeployReqs(runner)) != 0 {
		t.Fatal("checksum mismatch must not reach the daemon")
	}
}

func TestUpdaterApplyDeployGateRefused(t *testing.T) {
	binary := []byte("fake-server-binary")
	github := fakeGitHubArtifacts(t, "targetsha7", binary, nil)
	runner := &applyStubRunner{
		stubRunner: &stubRunner{
			availability: hostexec.Availability{Path: "hostd", Applicable: true, Available: true},
			deployCheck:  hostexec.DeployCheck{Allowed: false, Reason: "deploy actions are not configured on this host"},
		},
		deployRes: hostexec.UpdateDeployResult{BackupPath: "x.bak.1"},
	}
	srv, _ := applyTestServer(t, runner, github.URL)

	updaterApplyRec(t, srv, `{"targetSha":"targetsha7"}`)
	state := waitApplyStage(t, srv, updaterStageFailed)
	if !strings.Contains(state.Error, "not configured") {
		t.Fatalf("gate refusal: %q", state.Error)
	}
	if len(collectDeployReqs(runner)) != 0 {
		t.Fatal("gate refusal must not reach DeployUpdate")
	}
}

func TestUpdaterApplyNoTargetAndUpToDate(t *testing.T) {
	github := fakeGitHubArtifacts(t, "targetsha8", []byte("b"), nil)
	runner := &applyStubRunner{
		stubRunner: &stubRunner{availability: hostexec.Availability{Path: "hostd", Applicable: true, Available: true}},
		deployRes:  hostexec.UpdateDeployResult{BackupPath: "x.bak.1"},
	}
	srv, dir := applyTestServer(t, runner, github.URL)
	if err := os.WriteFile(filepath.Join(dir, ".update_sha"), []byte("baselinesha\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	body, rec := updaterApplyRec(t, srv, `{}`)
	if rec.Code != http.StatusConflict || body["code"] != "updater_no_target" {
		t.Fatalf("no target: %d %s", rec.Code, rec.Body.String())
	}
	body, rec = updaterApplyRec(t, srv, `{"targetSha":"baselinesha"}`)
	if rec.Code != http.StatusConflict || body["code"] != "updater_up_to_date" {
		t.Fatalf("up to date: %d %s", rec.Code, rec.Body.String())
	}
}

func TestUpdaterRollbackRestoresAndRecordsBaseline(t *testing.T) {
	runner := &applyStubRunner{
		stubRunner: &stubRunner{availability: hostexec.Availability{Path: "hostd", Applicable: true, Available: true}},
		restoreRes: hostexec.UpdateRestoreResult{
			TargetPath: "/usr/local/bin/betterdesk-server", RestoredFrom: "/usr/local/bin/betterdesk-server.bak-1", Commit: "oldcommit1",
		},
	}
	srv, dir := applyTestServer(t, runner, "")

	_, rec := updaterRollbackRec(t, srv, `{}`)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("rollback accepted: %d %s", rec.Code, rec.Body.String())
	}
	state := waitApplyStage(t, srv, updaterStageDone)
	if state.Op != "rollback" || state.Restored != "/usr/local/bin/betterdesk-server.bak-1" {
		t.Fatalf("rollback state: %+v", state)
	}
	if got, err := os.ReadFile(filepath.Join(dir, ".update_sha")); err != nil || strings.TrimSpace(string(got)) != "oldcommit1" {
		t.Fatalf("rollback baseline: %q %v", got, err)
	}
	runner.mu.Lock()
	calls := runner.restoreCalls
	runner.mu.Unlock()
	if calls != 1 || len(runner.restarted) == 0 {
		t.Fatalf("restore calls %d, restarts %v", calls, runner.restarted)
	}
}

func TestUpdaterRollbackNoBackupFails(t *testing.T) {
	runner := &applyStubRunner{
		stubRunner: &stubRunner{availability: hostexec.Availability{Path: "hostd", Applicable: true, Available: true}},
		restoreErr: fmt.Errorf("no timestamped binary backup exists next to the server binary"),
	}
	srv, dir := applyTestServer(t, runner, "")

	_, rec := updaterRollbackRec(t, srv, `{}`)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("rollback accepted: %d", rec.Code)
	}
	state := waitApplyStage(t, srv, updaterStageFailed)
	if !strings.Contains(state.Error, "no timestamped binary backup") {
		t.Fatalf("restore failure: %q", state.Error)
	}
	if len(runner.restarted) != 0 {
		t.Fatalf("failed rollback must not restart: %v", runner.restarted)
	}
	if _, err := os.Stat(filepath.Join(dir, ".update_sha")); !os.IsNotExist(err) {
		t.Fatal("failed rollback wrote the baseline")
	}
}

func TestUpdaterApplyRestartFailureKeepsJournal(t *testing.T) {
	binary := []byte("fake-server-binary")
	github := fakeGitHubArtifacts(t, "targetsha9", binary, nil)
	runner := &applyStubRunner{
		stubRunner: &stubRunner{
			availability: hostexec.Availability{Path: "hostd", Applicable: true, Available: true},
			failWith:     fmt.Errorf("systemctl refused"),
		},
		deployRes: hostexec.UpdateDeployResult{BackupPath: "/usr/local/bin/betterdesk-server.bak-9", Commit: "targetsha9"},
	}
	srv, dir := applyTestServer(t, runner, github.URL)

	updaterApplyRec(t, srv, `{"targetSha":"targetsha9"}`)
	state := waitApplyStage(t, srv, updaterStageRestartFail)
	if !strings.Contains(state.Error, "systemctl refused") {
		t.Fatalf("restart failure: %q", state.Error)
	}
	if state.Percent != 90 {
		t.Fatalf("restart_failed percent: %d", state.Percent)
	}
	// The swap happened: the journal must survive so the next boot records the
	// baseline. Simulate the boot.
	srv2, dir2 := applyTestServer(t, runner, github.URL)
	_ = dir2
	journalRaw, err := os.ReadFile(filepath.Join(dir, updaterJournalName))
	if err != nil {
		t.Fatalf("journal missing after restart failure: %v", err)
	}
	var journal updaterApplyState
	if err := json.Unmarshal(journalRaw, &journal); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, updaterJournalName), journalRaw, 0o600); err != nil {
		t.Fatal(err)
	}
	// Point srv2 at the same data dir and finalize.
	t.Setenv("DATA_DIR", dir)
	srv2.finalizeUpdaterJournal()
	if got, err := os.ReadFile(filepath.Join(dir, ".update_sha")); err != nil || strings.TrimSpace(string(got)) != "targetsha9" {
		t.Fatalf("finalize after restart failure: %q %v", got, err)
	}
	if _, err := os.Stat(updaterJournalPath(srv2)); !os.IsNotExist(err) {
		t.Fatal("finalize must clear the journal")
	}
}

func TestUpdaterJournalFinalizeStages(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("DATA_DIR", dir)
	srv := hostOpsServer(t, nil)

	write := func(state *updaterApplyState) {
		raw, err := json.Marshal(state)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(updaterJournalPath(srv), raw, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	// Install that died after the swap: the baseline is the target commit.
	write(&updaterApplyState{Op: "install", Stage: updaterStageSwapDone, TargetSha: "swapsha"})
	srv.finalizeUpdaterJournal()
	if got, _ := os.ReadFile(filepath.Join(dir, ".update_sha")); strings.TrimSpace(string(got)) != "swapsha" {
		t.Fatalf("install finalize: %q", got)
	}

	// Rollback that died after the restore: the baseline is the old commit.
	write(&updaterApplyState{Op: "rollback", Stage: updaterStageRollbackDone, Commit: "oldsha"})
	srv.finalizeUpdaterJournal()
	if got, _ := os.ReadFile(filepath.Join(dir, ".update_sha")); strings.TrimSpace(string(got)) != "oldsha" {
		t.Fatalf("rollback finalize: %q", got)
	}

	// A job that never swapped is discarded without touching the baseline.
	if err := os.Remove(filepath.Join(dir, ".update_sha")); err != nil {
		t.Fatal(err)
	}
	write(&updaterApplyState{Op: "install", Stage: updaterStageFailed, Error: "boom"})
	srv.finalizeUpdaterJournal()
	if _, err := os.Stat(filepath.Join(dir, ".update_sha")); !os.IsNotExist(err) {
		t.Fatal("never-swapped journal must not write a baseline")
	}
	if _, err := os.Stat(updaterJournalPath(srv)); !os.IsNotExist(err) {
		t.Fatal("stale journal must be removed")
	}
}

// sidecarInExeDir places a daemon-style .last-deploy.json next to this
// process's executable (where loadDeploySidecar looks in production) and
// returns its path; the test cleans it up afterwards.
func sidecarInExeDir(t *testing.T, record string) string {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Skip("cannot locate the test executable")
	}
	path := filepath.Join(filepath.Dir(exe), ".last-deploy.json")
	if err := os.WriteFile(path, []byte(record), 0o644); err != nil {
		t.Skipf("cannot stage the sidecar next to the test binary: %v", err)
	}
	t.Cleanup(func() { os.Remove(path) })
	return path
}

// TestUpdaterJournalFinalizeCrashMidSwap covers the H2 review fix: a journal
// stuck between the deploy call and swap_done is reconciled against the
// daemon's sidecar instead of being silently discarded.
func TestUpdaterJournalFinalizeCrashMidSwap(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("DATA_DIR", dir)
	srv := hostOpsServer(t, nil)
	now := time.Now().UTC().Format(time.RFC3339)

	write := func(state *updaterApplyState) {
		raw, err := json.Marshal(state)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(updaterJournalPath(srv), raw, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	// The sidecar proves the swap landed: the baseline is adopted.
	sidecarInExeDir(t, `{"commit":"crashsha","at":"`+now+`"}`)
	write(&updaterApplyState{Op: "install", Stage: updaterStageDeploying, TargetSha: "crashsha", StartedAt: now})
	srv.finalizeUpdaterJournal()
	if got, _ := os.ReadFile(filepath.Join(dir, ".update_sha")); strings.TrimSpace(string(got)) != "crashsha" {
		t.Fatalf("crash mid-swap with sidecar proof: %q", got)
	}
	if _, err := os.Stat(updaterJournalPath(srv)); !os.IsNotExist(err) {
		t.Fatal("reconciled journal must be removed")
	}

	// Without sidecar proof the journal is discarded, never finalized on faith.
	os.Remove(filepath.Join(dir, ".update_sha"))
	sidecarInExeDir(t, `{"commit":"othercommit","at":"`+now+`"}`)
	write(&updaterApplyState{Op: "install", Stage: updaterStageDeploying, TargetSha: "crashsha", StartedAt: now})
	srv.finalizeUpdaterJournal()
	if _, err := os.Stat(filepath.Join(dir, ".update_sha")); !os.IsNotExist(err) {
		t.Fatal("deploying journal without sidecar proof must not write a baseline")
	}

	// A rollback stuck in staging adopts the restore the sidecar names, and the
	// baseline commit comes from the backup's provenance meta.
	os.Remove(filepath.Join(dir, ".update_sha"))
	backup := filepath.Join(dir, "betterdesk-server.bak-20250101-000000.000")
	if err := os.WriteFile(backup, []byte("old-binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	meta, err := json.Marshal(deploySidecarRecord{Commit: "oldsha", At: now})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(backup+backupMetaSuffix, meta, 0o644); err != nil {
		t.Fatal(err)
	}
	sidecarInExeDir(t, `{"restoredFrom":`+jsonQuote(backup)+`, "at":"`+now+`"}`)
	write(&updaterApplyState{Op: "rollback", Stage: updaterStageStaging, StartedAt: now})
	srv.finalizeUpdaterJournal()
	if got, _ := os.ReadFile(filepath.Join(dir, ".update_sha")); strings.TrimSpace(string(got)) != "oldsha" {
		t.Fatalf("crash mid-rollback with sidecar proof: %q", got)
	}

	// A sidecar older than the job start does not finalize it.
	os.Remove(filepath.Join(dir, ".update_sha"))
	sidecarInExeDir(t, `{"restoredFrom":`+jsonQuote(backup)+`, "at":"2020-01-01T00:00:00Z"}`)
	write(&updaterApplyState{Op: "rollback", Stage: updaterStageStaging, StartedAt: now})
	srv.finalizeUpdaterJournal()
	if _, err := os.Stat(filepath.Join(dir, ".update_sha")); !os.IsNotExist(err) {
		t.Fatal("a stale sidecar must not finalize a rollback journal")
	}
}

// TestUpdaterRollbackDryRunRehearsesWithoutRestore covers the H2 review fix:
// the rollback dry run names what a real rollback would restore and touches
// nothing — no RestoreUpdate, no restart, no journal, no baseline.
func TestUpdaterRollbackDryRunRehearsesWithoutRestore(t *testing.T) {
	runner := &applyStubRunner{
		stubRunner: &stubRunner{availability: hostexec.Availability{Path: "hostd", Applicable: true, Available: true}},
	}
	srv, dir := applyTestServer(t, runner, "")
	srv.auditLog = audit.NewLogger("")

	target := filepath.Join(dir, "betterdesk-server")
	if err := os.WriteFile(target, []byte("live"), 0o755); err != nil {
		t.Fatal(err)
	}
	runner.mu.Lock()
	runner.stubRunner.deployCheck = hostexec.DeployCheck{Allowed: true, TargetPath: target}
	runner.mu.Unlock()
	backup := target + ".bak-20250101-000000.000"
	if err := os.WriteFile(backup, []byte("old"), 0o755); err != nil {
		t.Fatal(err)
	}
	meta, err := json.Marshal(deploySidecarRecord{Commit: "oldcommit9", At: "2025-01-01T00:00:00Z"})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(backup+backupMetaSuffix, meta, 0o644); err != nil {
		t.Fatal(err)
	}

	body, rec := updaterRollbackRec(t, srv, `{"dryRun":true}`)
	if rec.Code != http.StatusOK || body["dryRun"] != true {
		t.Fatalf("rollback dry run: %d %s", rec.Code, rec.Body.String())
	}
	plan, _ := body["plan"].(map[string]any)
	if plan["restorable"] != true || plan["restoreFrom"] != backup || plan["restoreCommit"] != "oldcommit9" {
		t.Fatalf("rollback plan: %+v", plan)
	}
	runner.mu.Lock()
	calls := runner.restoreCalls
	runner.mu.Unlock()
	if calls != 0 || len(runner.restarted) != 0 {
		t.Fatalf("dry run must not restore (%d) or restart (%v)", calls, runner.restarted)
	}
	if _, err := os.Stat(updaterJournalPath(srv)); !os.IsNotExist(err) {
		t.Fatal("dry run wrote the journal")
	}
	if _, err := os.Stat(filepath.Join(dir, ".update_sha")); !os.IsNotExist(err) {
		t.Fatal("dry run wrote the baseline")
	}
	assertAuditRow(t, srv, "updater_rollback_dry_run", "ok")
}

// TestUpdaterRollbackEmptyCommitLeavesBaseline: a restore answer without a
// commit must not blank a known baseline.
func TestUpdaterRollbackEmptyCommitLeavesBaseline(t *testing.T) {
	runner := &applyStubRunner{
		stubRunner: &stubRunner{availability: hostexec.Availability{Path: "hostd", Applicable: true, Available: true}},
		restoreRes: hostexec.UpdateRestoreResult{TargetPath: "/usr/local/bin/betterdesk-server", RestoredFrom: "/usr/local/bin/betterdesk-server.bak-1"},
	}
	srv, dir := applyTestServer(t, runner, "")
	if err := os.WriteFile(filepath.Join(dir, ".update_sha"), []byte("keepme\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	updaterRollbackRec(t, srv, `{}`)
	state := waitApplyStage(t, srv, updaterStageDone)
	if state.Commit != "" {
		t.Fatalf("restore answer carried no commit: %+v", state)
	}
	if got, err := os.ReadFile(filepath.Join(dir, ".update_sha")); err != nil || strings.TrimSpace(string(got)) != "keepme" {
		t.Fatalf("empty baseline must leave the known one untouched: %q %v", got, err)
	}
}

func TestUpdaterStatusExposesApplyProgress(t *testing.T) {
	binary := []byte("fake-server-binary")
	github := fakeGitHubArtifacts(t, "targetsha10", binary, nil)
	runner := &applyStubRunner{
		stubRunner:  &stubRunner{availability: hostexec.Availability{Path: "hostd", Applicable: true, Available: true}},
		deployRes:   hostexec.UpdateDeployResult{BackupPath: "x.bak.1", Commit: "targetsha10"},
		blockDeploy: make(chan struct{}),
	}
	srv, _ := applyTestServer(t, runner, github.URL)

	updaterApplyRec(t, srv, `{"targetSha":"targetsha10"}`)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && len(collectDeployReqs(runner)) == 0 {
		time.Sleep(10 * time.Millisecond)
	}
	rec := httptest.NewRecorder()
	srv.handleUpdaterStatus(rec, httptest.NewRequest(http.MethodGet, "/api/system/updater/status", nil))
	status := decodeBody(t, rec)
	apply, _ := status["apply"].(map[string]any)
	if apply == nil || apply["op"] != "install" || apply["stage"] != updaterStageDeploying || apply["percent"] != float64(60) {
		t.Fatalf("live apply status: %+v", status)
	}
	if status["applyStage"] != "h2" {
		t.Fatalf("applyStage: %v", status["applyStage"])
	}
	close(runner.blockDeploy)
	waitApplyStage(t, srv, updaterStageDone)
}

func TestUpdaterApplyProgressTransitions(t *testing.T) {
	binary := []byte("fake-server-binary")
	github := fakeGitHubArtifacts(t, "targetsha11", binary, nil)
	runner := &applyStubRunner{
		stubRunner:  &stubRunner{availability: hostexec.Availability{Path: "hostd", Applicable: true, Available: true}},
		deployRes:   hostexec.UpdateDeployResult{BackupPath: "x.bak.1", Commit: "targetsha11"},
		blockDeploy: make(chan struct{}),
	}
	srv, _ := applyTestServer(t, runner, github.URL)

	updaterApplyRec(t, srv, `{"targetSha":"targetsha11"}`)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && len(collectDeployReqs(runner)) == 0 {
		time.Sleep(10 * time.Millisecond)
	}
	state := srv.updaterApplySnapshot()
	if state.Stage != updaterStageDeploying {
		t.Fatalf("mid-apply stage: %q", state.Stage)
	}
	if state.Percent < 10 || state.Percent > 60 {
		t.Fatalf("mid-apply percent: %d", state.Percent)
	}
	close(runner.blockDeploy)
	final := waitApplyStage(t, srv, updaterStageDone)
	if final.Percent != 100 {
		t.Fatalf("final percent: %d", final.Percent)
	}
}

func TestParseArtifactZipRefusesMissingParts(t *testing.T) {
	// Zip without the manifest: refused.
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	fw, _ := zw.Create(updaterAssetName())
	fw.Write([]byte("x"))
	zw.Close()
	if _, err := parseArtifactZip(buf.Bytes(), "sha", updaterAssetName()); err == nil {
		t.Fatal("missing manifest must fail")
	}
	// Empty zip: refused.
	buf.Reset()
	zw = zip.NewWriter(&buf)
	zw.Close()
	if _, err := parseArtifactZip(buf.Bytes(), "sha", updaterAssetName()); err == nil {
		t.Fatal("empty zip must fail")
	}
	// Garbage: refused.
	if _, err := parseArtifactZip([]byte("not a zip"), "sha", updaterAssetName()); err == nil {
		t.Fatal("garbage zip must fail")
	}
}
