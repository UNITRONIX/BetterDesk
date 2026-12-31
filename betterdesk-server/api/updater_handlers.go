package api

// Updater panel surface (strangler stages H1 + H2).
//
// The check is real and unprivileged: it compares the recorded install commit
// (data/.update_sha, written by the installers and the Node update engine)
// with the tracked GitHub branch HEAD, mirroring updateService.checkForUpdates
// — BetterDesk server updates track branch HEADs (stable=main, development=dev),
// not tags or an appcast. Docker image-based installs report the pull
// instructions instead, like the Node console.
//
// Install and rollback are gated, audited endpoints (stage H2): the panel
// fetches the commit-bound build artifact for the target SHA, verifies it
// against the workflow manifest, stages it, and delegates the verified binary
// swap and the rollback restore to the hostd daemon (updater_apply.go). A
// host whose runner predates the UpdateApplier surface — the JS broker or an
// H1 daemon — keeps the honest pending refusal with the pasteable host command.
// Nothing here executes repository code as root, and with HOST_UPDATE_MODE=off
// every mutation answers 503 host_mode_off. The native installer experience
// (console sources, service units, .env) remains stage H3.

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/unitronix/betterdesk-server/audit"
	"github.com/unitronix/betterdesk-server/hostexec"
)

const (
	updaterDefaultRepo   = "UNITRONIX/BetterDesk"
	updaterDefaultAPI    = "https://api.github.com"
	updaterDefaultBranch = "main"
	// GitHub caps the compare `files` array at 300 entries (issue #158); a
	// full-size list therefore means the grouping below is a lower bound.
	updaterCompareFileCap = 300
)

type updaterChangeCounts struct {
	Server  int `json:"server"`
	Console int `json:"console"`
	Scripts int `json:"scripts"`
	Other   int `json:"other"`
}

type updaterCheckResult struct {
	CheckedAt      string               `json:"checkedAt"`
	OK             bool                 `json:"ok"`
	Code           string               `json:"code,omitempty"`
	Message        string               `json:"message,omitempty"`
	Version        string               `json:"version"`
	Owner          string               `json:"owner"`
	Mode           string               `json:"mode"`
	Branch         string               `json:"branch"`
	Channel        string               `json:"channel"`
	ImageBased     bool                 `json:"imageBased,omitempty"`
	LocalSha       string               `json:"localSha,omitempty"`
	RemoteSha      string               `json:"remoteSha,omitempty"`
	AheadBy        int                  `json:"aheadBy,omitempty"`
	Changed        *updaterChangeCounts `json:"changed,omitempty"`
	FilesTruncated bool                 `json:"filesTruncated,omitempty"`
	UpToDate       bool                 `json:"upToDate"`
	// Cached marks a result replayed from the recent successful check instead
	// of a fresh GitHub round-trip (unauthenticated quota guard, H1 fixes).
	Cached bool `json:"cached,omitempty"`
}

func updaterRepoAndAPI() (repo, apiBase string) {
	repo = strings.TrimSpace(os.Getenv("BETTERDESK_UPDATE_REPO"))
	if repo == "" {
		repo = updaterDefaultRepo
	}
	apiBase = strings.TrimRight(strings.TrimSpace(os.Getenv("BETTERDESK_UPDATE_API")), "/")
	if apiBase == "" {
		apiBase = updaterDefaultAPI
	}
	return repo, apiBase
}

func (s *Server) updaterBranchAndChannel() (branch, channel string) {
	branch = ""
	if s != nil && s.db != nil {
		if raw, err := s.db.GetConfig("update_channel"); err == nil {
			switch strings.TrimSpace(raw) {
			case "stable":
				branch = "main"
			case "development":
				branch = "dev"
			}
		}
	}
	if branch == "" {
		branch = strings.TrimSpace(os.Getenv("UPDATE_GITHUB_BRANCH"))
		if branch == "" {
			branch = updaterDefaultBranch
		}
	}
	switch branch {
	case "dev":
		channel = "development"
	case "main":
		channel = "stable"
	default:
		channel = "custom"
	}
	return branch, channel
}

// updaterImageBased reports the Docker GHCR layout: the console image carries
// the baked build commit and updates are image pulls, not in-app file writes.
func (s *Server) updaterImageBased() bool {
	if strings.EqualFold(strings.TrimSpace(os.Getenv("BETTERDESK_RUNNING_IN_CONTAINER")), "true") {
		return true
	}
	_, err := os.Stat(filepath.Join(s.controlPlaneDataDir(), ".image-commit"))
	return err == nil
}

func (s *Server) updaterLocalSha() string {
	raw, err := os.ReadFile(filepath.Join(s.controlPlaneDataDir(), ".update_sha"))
	if err != nil {
		if imageCommit, err := os.ReadFile(filepath.Join(s.controlPlaneDataDir(), ".image-commit")); err == nil {
			return strings.TrimSpace(string(imageCommit))
		}
		return ""
	}
	return strings.TrimSpace(string(raw))
}

func updaterFetchJSON(ctx context.Context, client *http.Client, url string) (map[string]any, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	req.Header.Set("User-Agent", "BetterDesk-panel-updater")
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 2*1024*1024))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("github API returned %d for %s", resp.StatusCode, url)
	}
	var out map[string]any
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, fmt.Errorf("github API returned unreadable JSON: %w", err)
	}
	return out, nil
}

func updaterClassifyFile(name string) string {
	switch {
	case strings.HasPrefix(name, "betterdesk-server/"):
		return "server"
	case strings.HasPrefix(name, "web-nodejs/"):
		return "console"
	case strings.HasPrefix(name, "scripts/"),
		strings.HasPrefix(name, "docker/"),
		name == "betterdesk.sh", name == "betterdesk.ps1", name == "betterdesk-docker.sh":
		return "scripts"
	default:
		return "other"
	}
}

func (s *Server) storeUpdaterCheck(result *updaterCheckResult) {
	s.updaterMu.Lock()
	s.updaterLastCheck = result
	s.updaterMu.Unlock()
}

// updaterCheckTTL is how long a successful check is replayed instead of
// repeating the (unauthenticated, quota-limited) GitHub calls. The panel route
// additionally carries limit:updaterLimiter per IP.
const updaterCheckTTL = 60 * time.Second

// cachedUpdaterCheck returns the last successful check while it is still
// fresh; failures are never stored, so nothing caches a 502.
func (s *Server) cachedUpdaterCheck() *updaterCheckResult {
	s.updaterMu.Lock()
	last := s.updaterLastCheck
	s.updaterMu.Unlock()
	if last == nil || !last.OK || last.CheckedAt == "" {
		return nil
	}
	at, err := time.Parse(time.RFC3339, last.CheckedAt)
	if err != nil || time.Since(at) > updaterCheckTTL {
		return nil
	}
	return last
}

// POST /api/system/updater/check
func (s *Server) handleUpdaterCheck(w http.ResponseWriter, r *http.Request) {
	version := ""
	if s != nil {
		version = s.version
	}
	branch, channel := s.updaterBranchAndChannel()
	result := &updaterCheckResult{
		CheckedAt: time.Now().UTC().Format(time.RFC3339),
		Version:   version,
		Owner:     s.updaterOwner(),
		Mode:      hostexec.Mode(),
		Branch:    branch,
		Channel:   channel,
		LocalSha:  s.updaterLocalSha(),
	}

	// A deliberate "Check now" press may force a fresh round-trip; the limiter
	// bounds how often that can cost GitHub quota.
	var body struct {
		Force bool `json:"force"`
	}
	_ = json.NewDecoder(io.LimitReader(r.Body, 16*1024)).Decode(&body)
	if !body.Force {
		if cached := s.cachedUpdaterCheck(); cached != nil {
			replay := *cached
			replay.Cached = true
			replay.Owner = result.Owner
			replay.Mode = result.Mode
			replay.Version = result.Version
			writeJSON(w, http.StatusOK, replay)
			return
		}
	}

	if s.updaterImageBased() {
		result.OK = true
		result.ImageBased = true
		result.Code = "image_based_update"
		result.Message = "This deployment updates by pulling GHCR images: docker compose pull && docker compose up -d on the host."
		s.storeUpdaterCheck(result)
		writeJSON(w, http.StatusOK, result)
		return
	}

	repo, apiBase := updaterRepoAndAPI()
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	client := &http.Client{Timeout: 15 * time.Second}

	head, err := updaterFetchJSON(ctx, client, fmt.Sprintf("%s/repos/%s/commits/%s", apiBase, repo, branch))
	if err != nil {
		result.Code = "updater_fetch_failed"
		result.Message = err.Error()
		writeJSON(w, http.StatusBadGateway, result)
		return
	}
	result.RemoteSha, _ = head["sha"].(string)
	if result.RemoteSha == "" {
		result.Code = "updater_fetch_failed"
		result.Message = "the GitHub API returned no commit sha"
		writeJSON(w, http.StatusBadGateway, result)
		return
	}
	result.UpToDate = result.LocalSha != "" && result.LocalSha == result.RemoteSha

	if result.LocalSha == "" {
		result.Code = "baseline_unknown"
		result.Message = "No tracked update commit (data/.update_sha) was found. Run an update once through the installer or the Node console to record the baseline."
		s.storeUpdaterCheck(result)
		writeJSON(w, http.StatusOK, result)
		return
	}
	if result.UpToDate {
		result.OK = true
		s.storeUpdaterCheck(result)
		writeJSON(w, http.StatusOK, result)
		return
	}

	compare, err := updaterFetchJSON(ctx, client,
		fmt.Sprintf("%s/repos/%s/compare/%s...%s", apiBase, repo, result.LocalSha, result.RemoteSha))
	if err != nil {
		// The head comparison already succeeded; report the delta as unknown.
		result.OK = true
		result.Code = "compare_unavailable"
		result.Message = err.Error()
		s.storeUpdaterCheck(result)
		writeJSON(w, http.StatusOK, result)
		return
	}
	result.OK = true
	if ahead, ok := compare["ahead_by"].(float64); ok {
		result.AheadBy = int(ahead)
	}
	counts := &updaterChangeCounts{}
	if files, ok := compare["files"].([]any); ok {
		for _, item := range files {
			file, ok := item.(map[string]any)
			if !ok {
				continue
			}
			name, _ := file["filename"].(string)
			switch updaterClassifyFile(name) {
			case "server":
				counts.Server++
			case "console":
				counts.Console++
			case "scripts":
				counts.Scripts++
			default:
				counts.Other++
			}
		}
		result.FilesTruncated = len(files) >= updaterCompareFileCap
	}
	result.Changed = counts
	s.storeUpdaterCheck(result)
	writeJSON(w, http.StatusOK, result)
}

// GET /api/system/updater/status — poll target for the updates UI. Reports the
// cached check result, the live ownership picture and (stage H2) the apply
// job state: stage, percent and error, in memory or from the journal a crashed
// apply left behind. Performs no network I/O.
func (s *Server) handleUpdaterStatus(w http.ResponseWriter, _ *http.Request) {
	s.updaterMu.Lock()
	last := s.updaterLastCheck
	s.updaterMu.Unlock()
	branch, channel := s.updaterBranchAndChannel()
	imageBased := s.updaterImageBased()
	body := map[string]any{
		"mode":             hostexec.Mode(),
		"owner":            s.updaterOwner(),
		"version":          s.version,
		"branch":           branch,
		"channel":          channel,
		"imageBased":       imageBased,
		"canChangeChannel": !imageBased,
		"applyStage":       "h2",
		"lastCheck":        last,
		"apply":            s.updaterApplySnapshot(),
	}
	writeJSON(w, http.StatusOK, body)
}

// newestBackupPlan mirrors the daemon's restore selection: the newest
// timestamped binary backup next to the deploy target (the provenance metas
// share the prefix and are skipped), plus the baseline commit its meta records.
func newestBackupPlan(target string) (string, string) {
	if strings.TrimSpace(target) == "" {
		return "", ""
	}
	matches, err := filepath.Glob(target + ".bak-*")
	if err != nil {
		return "", ""
	}
	newest := ""
	for _, path := range matches {
		if strings.HasSuffix(path, backupMetaSuffix) {
			continue
		}
		if info, err := os.Lstat(path); err == nil && info.Mode().IsRegular() && path > newest {
			newest = path
		}
	}
	if newest == "" {
		return "", ""
	}
	return newest, backupMetaCommit(newest)
}

// updaterHostGuidance is the honest refusal for hosts whose runner predates
// the UpdateApplier surface (the JS broker or an H1 daemon): apply needs the
// hostd file actions, and the panel says so instead of guessing.
func (s *Server) updaterHostGuidance(r *http.Request, op string) map[string]any {
	if hostexec.Mode() == hostexec.ModeHostd {
		s.auditHostOperation(r, "updater_"+op+"_attempt", map[string]string{"result": "daemon_without_file_actions"})
		return map[string]any{
			"code":       "updater_" + op + "_needs_hostd",
			"message":    "The running hostd daemon predates the file actions (stage H2): upgrade the daemon package so stage_server_binary, deploy_server_binary and restore_server_binary are configured, then retry.",
			"applyStage": "h2",
		}
	}
	commands := map[string]string{
		"cli":       "cd /opt/BetterDeskConsole && node scripts/update-cli.js",
		"installer": "sudo bash /opt/BetterDesk/betterdesk.sh --update",
	}
	s.auditHostOperation(r, "updater_"+op+"_attempt", map[string]string{"result": "pending_hostd_stage"})
	return map[string]any{
		"code":       "updater_" + op + "_pending_h2",
		"message":    "Applying an update from the Go console needs the hostd file actions (HOST_UPDATE_MODE=hostd with a daemon that carries stage_server_binary, deploy_server_binary and restore_server_binary). Run one of the listed host commands to update now.",
		"commands":   commands,
		"applyStage": "h1",
	}
}

// updaterLastRemoteSha returns the freshest known target commit: the cached
// check's remote sha, so install never needs a fresh GitHub round-trip.
func (s *Server) updaterLastRemoteSha() string {
	s.updaterMu.Lock()
	last := s.updaterLastCheck
	s.updaterMu.Unlock()
	if last == nil {
		return ""
	}
	return strings.TrimSpace(last.RemoteSha)
}

// startUpdaterApply is the shared single-flight front for install and
// rollback: image refusal, busy guard, runner availability and the UpdateApplier
// capability gate all live here, then the job runs in the background with its
// own timeout while this request answers 202.
func (s *Server) startUpdaterApply(w http.ResponseWriter, r *http.Request, op string) {
	if s.updaterImageBased() {
		s.auditHostOperation(r, "updater_"+op+"_attempt", map[string]string{"result": "image_based"})
		writeJSON(w, http.StatusConflict, map[string]any{
			"code":    "image_based_update",
			"message": "Docker image deployments " + map[bool]string{true: "update with docker compose pull && docker compose up -d on the host. In-app installs are rejected.", false: "roll back by pinning BETTERDESK_IMAGE_TAG to the previous release and recreating the containers."}[op == "install"],
		})
		return
	}
	if s.updaterApplyActive() {
		s.auditHostOperation(r, "updater_"+op+"_attempt", map[string]string{"result": "busy"})
		writeJSON(w, http.StatusConflict, map[string]any{
			"code":    "updater_apply_busy",
			"message": "Another updater apply or rollback is already running; poll GET /api/system/updater/status for its progress.",
		})
		return
	}
	runner, err := s.hostRunner()
	if err != nil {
		s.auditHostOperation(r, "updater_"+op+"_attempt", map[string]string{"result": hostErrorCode(err)})
		writeHostError(w, err)
		return
	}
	// Probe the privileged path first so a stale/missing broker or hostd reads
	// as its own code instead of a generic refusal.
	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()
	if _, err := runner.Availability(ctx); err != nil {
		s.auditHostOperation(r, "updater_"+op+"_attempt", map[string]string{"result": hostErrorCode(err)})
		writeHostError(w, err)
		return
	}
	applier, ok := runner.(hostexec.UpdateApplier)
	if !ok {
		writeJSON(w, http.StatusConflict, s.updaterHostGuidance(r, op))
		return
	}

	var body struct {
		DryRun    bool   `json:"dryRun"`
		TargetSha string `json:"targetSha"`
	}
	_ = json.NewDecoder(io.LimitReader(r.Body, 16*1024)).Decode(&body)
	target := strings.TrimSpace(body.TargetSha)
	if target == "" {
		target = s.updaterLastRemoteSha()
	}
	if op == "install" && target == "" {
		s.auditHostOperation(r, "updater_install_attempt", map[string]string{"result": "no_target"})
		writeJSON(w, http.StatusConflict, map[string]any{
			"code":    "updater_no_target",
			"message": "No update target is known yet: run an update check first so the panel knows which commit to apply.",
		})
		return
	}
	if op == "install" && target != "" && target == strings.TrimSpace(s.updaterLocalSha()) {
		s.auditHostOperation(r, "updater_install_attempt", map[string]string{"result": "up_to_date"})
		writeJSON(w, http.StatusConflict, map[string]any{
			"code":    "updater_up_to_date",
			"message": "The recorded baseline already matches the target commit; refusing a no-op apply.",
		})
		return
	}

	if op == "install" && body.DryRun {
		// Preflight: resolve nothing, write nothing; report exactly what a real
		// apply would do so operators can rehearse on a locked host.
		plan := map[string]any{
			"mode":        hostexec.Mode(),
			"owner":       s.updaterOwner(),
			"targetSha":   target,
			"localSha":    s.updaterLocalSha(),
			"asset":       updaterAssetName(),
			"downloadDir": updaterDownloadPath(s),
			"service":     updaterServiceName(),
			"journal":     updaterJournalPath(s),
		}
		if check, err := runner.InspectDeploy(ctx); err == nil {
			plan["deployAllowed"] = check.Allowed
			plan["deployTarget"] = check.TargetPath
			plan["deployReason"] = check.Reason
		}
		s.auditHostOperation(r, "updater_install_dry_run", map[string]string{"target": target, "result": "ok"})
		writeJSON(w, http.StatusOK, map[string]any{"dryRun": true, "plan": plan})
		return
	}

	if op == "rollback" && body.DryRun {
		// Rehearse the rollback without touching anything (H2 review fix):
		// name the newest binary backup next to the deploy target and the
		// baseline commit its provenance meta carries — exactly what the daemon
		// would restore — but never call RestoreUpdate or restart.
		plan := map[string]any{
			"mode":     hostexec.Mode(),
			"owner":    s.updaterOwner(),
			"localSha": s.updaterLocalSha(),
			"service":  updaterServiceName(),
			"journal":  updaterJournalPath(s),
		}
		check, err := runner.InspectDeploy(ctx)
		if err != nil {
			plan["deployAllowed"] = false
			plan["deployReason"] = err.Error()
		} else {
			plan["deployAllowed"] = check.Allowed
			plan["deployTarget"] = check.TargetPath
			plan["deployReason"] = check.Reason
			if backup, commit := newestBackupPlan(check.TargetPath); backup != "" {
				plan["restorable"] = true
				plan["restoreFrom"] = backup
				plan["restoreCommit"] = commit
			} else {
				plan["restorable"] = false
			}
		}
		s.auditHostOperation(r, "updater_rollback_dry_run", map[string]string{"result": "ok"})
		writeJSON(w, http.StatusOK, map[string]any{"dryRun": true, "plan": plan})
		return
	}

	state := s.beginUpdaterApply(op, target, getUsernameFromCtx(r))
	s.auditHostOperation(r, "updater_"+op+"_started", map[string]string{"target": target})
	go s.runUpdaterApply(state, applier, runner)
	writeJSON(w, http.StatusAccepted, map[string]any{"accepted": true, "op": op, "apply": s.updaterApplySnapshot()})
}

// POST /api/system/updater/install
func (s *Server) handleUpdaterInstall(w http.ResponseWriter, r *http.Request) {
	s.startUpdaterApply(w, r, "install")
}

// POST /api/system/updater/rollback
func (s *Server) handleUpdaterRollback(w http.ResponseWriter, r *http.Request) {
	s.startUpdaterApply(w, r, "rollback")
}

// auditHostOperation records one privileged host mutation (or refusal) through
// the panel audit log, following the ActionConfigChanged pattern: ip, operator
// and a flat secret-free detail map.
func (s *Server) auditHostOperation(r *http.Request, action string, details map[string]string) {
	if s.auditLog == nil {
		return
	}
	merged := make(map[string]string, len(details)+1)
	merged["action"] = action
	for k, v := range details {
		merged[k] = v
	}
	s.auditLog.Log(audit.ActionHostOperation, s.remoteIP(r), getUsernameFromCtx(r), merged)
}
