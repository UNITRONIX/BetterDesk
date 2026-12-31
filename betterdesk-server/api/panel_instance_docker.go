package api

// Managed-instance Docker adapter (Deployment Center P10).
//
// Containers never run hostd and never require docker.sock. The adapter
// exposes only what the container can do on its own:
//   - hot settings through the existing Go settings APIs,
//   - a mounted, schema-validated env config file when an operator mounts one
//     and points BETTERDESK_DOCKER_MANAGED_CONFIG_PATH at it (atomic write with
//     timestamped backup and rollback, same allow-list as hostd),
//   - restart/pull only through an optional host-side control channel
//     (BETTERDESK_DOCKER_HOST_CHANNEL_URL + optional TOKEN).
//
// When no host channel is configured the plan/apply path writes nothing beyond
// the mounted config and reports "restart required" with the exact docker
// compose commands the operator must run on the Docker host.

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/unitronix/betterdesk-server/internal/hostops"
)

const (
	dockerManagedConfigEnv    = "BETTERDESK_DOCKER_MANAGED_CONFIG_PATH"
	dockerHostChannelURLEnv   = "BETTERDESK_DOCKER_HOST_CHANNEL_URL"
	dockerHostChannelTokenEnv = "BETTERDESK_DOCKER_HOST_CHANNEL_TOKEN"

	dockerComposePullCommand    = "docker compose pull && docker compose up -d"
	dockerComposeRestartCommand = "docker compose up -d --force-recreate"
	dockerHostChannelTimeout    = 20 * time.Second
	dockerConfigMaxBytes        = 1 << 20
	dockerConfigDefaultMode     = os.FileMode(0o600)
)

type dockerMountedConfig struct {
	path       string
	configured bool
	exists     bool
	readable   bool
	writable   bool
	reason     string
}

func dockerPathKnown(path string) bool {
	if strings.TrimSpace(path) == "" || strings.TrimSpace(path) != path {
		return false
	}
	return hostops.ValidateInstancePath(path) == nil
}

func dockerPathHasSymlink(path string) bool {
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

// dockerManagedConfigStatus probes the optional mounted config file without
// modifying it. An unconfigured path keeps the environment read-only.
func dockerManagedConfigStatus() dockerMountedConfig {
	path := strings.TrimSpace(os.Getenv(dockerManagedConfigEnv))
	if path == "" {
		return dockerMountedConfig{}
	}
	if !dockerPathKnown(path) {
		return dockerMountedConfig{reason: "config_unreadable"}
	}
	out := dockerMountedConfig{path: path, configured: true}
	if dockerPathHasSymlink(path) {
		out.reason = "config_unreadable"
		return out
	}
	info, err := os.Lstat(path)
	if err != nil {
		if os.IsNotExist(err) {
			out.reason = "config_missing"
			return out
		}
		out.reason = "config_unreadable"
		return out
	}
	if !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 || info.Size() > dockerConfigMaxBytes {
		out.reason = "config_unreadable"
		return out
	}
	out.exists = true
	if _, err := os.ReadFile(path); err != nil {
		out.reason = "config_unreadable"
		return out
	}
	out.readable = true
	f, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err == nil {
		_ = f.Close()
		out.writable = true
	} else {
		out.reason = "config_unwritable"
	}
	return out
}

// dockerHostChannel is the optional host-side control channel. The panel only
// ever calls POST <base>/restart or POST <base>/pull with an optional bearer
// token; no Docker socket is mounted or required.
type dockerHostChannel struct {
	base       string
	token      string
	configured bool
	client     *http.Client
}

func dockerHostChannelFromEnv() dockerHostChannel {
	raw := strings.TrimSpace(os.Getenv(dockerHostChannelURLEnv))
	if raw == "" {
		return dockerHostChannel{}
	}
	base, ok := validateDockerChannelURL(raw)
	if !ok {
		return dockerHostChannel{}
	}
	return dockerHostChannel{
		base:       base,
		token:      strings.TrimSpace(os.Getenv(dockerHostChannelTokenEnv)),
		configured: true,
		client: &http.Client{
			Timeout: dockerHostChannelTimeout,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}
}

func validateDockerChannelURL(raw string) (string, bool) {
	parsed, err := url.Parse(raw)
	if err != nil {
		return "", false
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return "", false
	}
	if parsed.User != nil || parsed.Hostname() == "" {
		return "", false
	}
	parsed.RawQuery = ""
	parsed.Fragment = ""
	base := strings.TrimRight(parsed.String(), "/")
	if base == "" {
		return "", false
	}
	return base, true
}

func (c dockerHostChannel) call(ctx context.Context, action string) error {
	if !c.configured {
		return errors.New("no host-side control channel is configured")
	}
	if action != "restart" && action != "pull" {
		return fmt.Errorf("unsupported host channel action %q", action)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+"/"+action,
		bytes.NewReader([]byte(`{"action":"`+action+`"}`)))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return fmt.Errorf("host channel %s request failed: %w", action, err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		message := strings.TrimSpace(string(body))
		if message == "" {
			message = http.StatusText(resp.StatusCode)
		}
		return fmt.Errorf("host channel %s returned HTTP %d: %s", action, resp.StatusCode, message)
	}
	return nil
}

func dockerHostChannelReason(channel dockerHostChannel, action string) string {
	if !channel.configured {
		return "docker_host_channel_unavailable"
	}
	return "docker_" + action + "_unavailable"
}

// dockerInstanceCapabilities reports the Docker adapter surface: hot settings
// are always available through the existing settings APIs, a mounted config
// file opens read/write/restore when present and writable, and restart/pull
// stay disabled with exact compose guidance unless a host channel is
// configured. TLS PEM upload is never available in a container.
func (s *Server) dockerInstanceCapabilities() instanceCapabilitiesResponse {
	out := instanceUnavailableCapabilities("docker", "docker_environment")
	channel := dockerHostChannelFromEnv()
	cfg := dockerManagedConfigStatus()

	if cfg.configured {
		out.Config.Path = cfg.path
		out.Config.Paths = []string{cfg.path}
		if cfg.exists {
			out.Config.Exists = true
		}
		out.Operations[instanceOpReadConfig] = cfg.readable
		if cfg.readable {
			delete(out.Reasons, instanceOpReadConfig)
			if raw, err := os.ReadFile(cfg.path); err == nil {
				out.Config.Values = hostops.ParseInstanceEnv(raw)
			}
		} else {
			out.Reasons[instanceOpReadConfig] = cfg.reason
		}
		switch {
		case cfg.readable && cfg.writable:
			out.Operations[instanceOpWriteConfig] = true
			out.Operations[instanceOpRestore] = true
			delete(out.Reasons, instanceOpWriteConfig)
			delete(out.Reasons, instanceOpRestore)
		case !cfg.exists:
			out.Reasons[instanceOpWriteConfig] = "config_missing"
			out.Reasons[instanceOpRestore] = "config_missing"
		default:
			out.Reasons[instanceOpWriteConfig] = cfg.reason
			out.Reasons[instanceOpRestore] = cfg.reason
		}
	} else {
		for _, op := range []string{instanceOpReadConfig, instanceOpWriteConfig, instanceOpRestore} {
			out.Reasons[op] = "docker_config_not_mounted"
		}
	}

	out.Operations[instanceOpWriteTLS] = false
	out.Reasons[instanceOpWriteTLS] = "docker_environment"
	out.TLS.SupportsPEMUpload = false
	out.TLS.Enabled = out.Config.Values["HTTPS_ENABLED"] == "true"
	for _, key := range []string{"SSL_CERT_PATH", "TLS_CERT"} {
		if value := out.Config.Values[key]; value != "" {
			out.TLS.CertPath = value
			break
		}
	}
	for _, key := range []string{"SSL_KEY_PATH", "TLS_KEY"} {
		if value := out.Config.Values[key]; value != "" {
			out.TLS.KeyPath = value
			break
		}
	}

	out.Operations[instanceOpRestart] = channel.configured
	out.Operations[instanceOpPull] = channel.configured
	if channel.configured {
		delete(out.Reasons, instanceOpRestart)
		delete(out.Reasons, instanceOpPull)
		out.RestartSupported = true
		out.Services = []string{"betterdesk"}
	} else {
		out.Reasons[instanceOpRestart] = dockerHostChannelReason(channel, "restart")
		out.Reasons[instanceOpPull] = dockerHostChannelReason(channel, "pull")
	}
	out.Docker = &instanceDockerView{
		HotSettings:    true,
		RestartChannel: channel.configured,
		ComposeCommand: dockerComposePullCommand,
		RestartCommand: dockerComposeRestartCommand,
		HotSettingsURL: "/settings",
	}
	return out
}

type dockerInstancePlanBundle struct {
	view       *instancePlanView
	path       string
	changes    map[string]string
	changeKeys []string
	restart    bool
	pull       bool
	channel    dockerHostChannel
}

func dockerPlanProblem(status int, code, message string) *instanceProblem {
	return &instanceProblem{status: status, code: code, message: message}
}

// buildDockerInstancePlan validates a Docker managed-instance request against
// the mounted config file and the optional host channel. It never touches the
// host or the container filesystem beyond reading the mounted config.
func (s *Server) buildDockerInstancePlan(ctx context.Context, req *panelInstanceRequest) (*dockerInstancePlanBundle, *instanceProblem) {
	if len(req.Config) > hostops.MaxInstanceConfigKeys {
		return nil, dockerPlanProblem(http.StatusBadRequest, "invalid_instance_config", "Too many config keys in one request")
	}
	configKeys := make([]string, 0, len(req.Config))
	for key := range req.Config {
		configKeys = append(configKeys, key)
	}
	sort.Strings(configKeys)
	for _, key := range configKeys {
		if err := hostops.ValidateInstanceConfigValue(key, req.Config[key]); err != nil {
			return nil, dockerPlanProblem(http.StatusBadRequest, "invalid_instance_config", err.Error())
		}
	}
	if req.TLS != nil && (req.TLS.CertPEM != "" || req.TLS.KeyPEM != "") {
		return nil, dockerPlanProblem(http.StatusConflict, "docker_tls_unavailable",
			"Uploaded TLS material is not available in the container environment; mount the certificate pair on the host and point TLS_CERT/TLS_KEY at it, or replace the files through the host channel.")
	}
	if len(req.Services) > 0 {
		return nil, dockerPlanProblem(http.StatusBadRequest, "service_not_allowlisted",
			"Service selection is not available in the container environment; restart the compose stack through the host channel.")
	}
	channel := dockerHostChannelFromEnv()
	if req.Pull && !channel.configured {
		return nil, dockerPlanProblem(http.StatusConflict, "docker_host_channel_unavailable",
			"Pulling images is only available through a configured host-side control channel; run docker compose pull && docker compose up -d on the Docker host instead.")
	}

	cfg := dockerManagedConfigStatus()
	if !cfg.configured {
		return nil, dockerPlanProblem(http.StatusConflict, "environment_not_supported",
			"No managed config file is mounted in this container; use the Docker guidance (compose commands and runtime settings) instead.")
	}
	if !cfg.exists {
		return nil, dockerPlanProblem(http.StatusConflict, "config_missing", "The mounted managed config file does not exist in the container.")
	}
	if !cfg.readable {
		return nil, dockerPlanProblem(http.StatusConflict, "config_unreadable", "The mounted managed config file cannot be read.")
	}
	if !cfg.writable && len(req.Config) > 0 {
		return nil, dockerPlanProblem(http.StatusConflict, "config_unwritable", "The mounted managed config file is read-only; mount it writable or edit it on the Docker host.")
	}
	raw, err := os.ReadFile(cfg.path)
	if err != nil {
		return nil, dockerPlanProblem(http.StatusConflict, "config_unreadable", "The mounted managed config file cannot be read.")
	}
	current := hostops.ParseInstanceEnv(raw)

	diff := make([]instanceConfigDiff, 0, len(req.Config))
	changes := map[string]string{}
	changeKeys := []string{}
	for _, key := range configKeys {
		old := current[key]
		newValue := req.Config[key]
		if old == newValue {
			continue
		}
		diff = append(diff, instanceConfigDiff{Key: key, Old: old, New: newValue})
		changes[key] = newValue
		changeKeys = append(changeKeys, key)
	}

	restart := true
	if req.Restart != nil {
		restart = *req.Restart
	}
	pull := req.Pull

	changed := len(changes) > 0
	services := []string{}
	if changed || pull {
		services = []string{"betterdesk"}
	}

	warnings := instanceBuildChangeWarnings(changeKeys, changes, false)
	restartRequired := false
	composeCommand := ""
	restartCommand := ""
	if changed || pull {
		switch {
		case channel.configured && !restart && !pull:
			warnings = append(warnings, instanceWarning{Code: "restart_pending", Severity: "warning",
				Message: "Changes require the compose stack to be restarted through the host channel to take effect; restart was not requested."})
			restartRequired = true
			composeCommand = dockerComposeRestartCommand
			restartCommand = dockerComposeRestartCommand
		case channel.configured:
			action := "restart"
			if pull {
				action = "pull"
			}
			warnings = append(warnings, instanceWarning{Code: "restart_required", Severity: "info",
				Message: "Applying triggers the host-side control channel (" + action + "); active remote sessions may disconnect briefly."})
		default:
			warnings = append(warnings, instanceWarning{Code: "restart_required", Severity: "warning",
				Message: "Restart is required after applying: run `docker compose up -d --force-recreate` on the Docker host (or `docker compose pull && docker compose up -d` to also update the image)."})
			restartRequired = true
			composeCommand = dockerComposeRestartCommand
			restartCommand = dockerComposeRestartCommand
		}
	}

	steps := []string{}
	if changed {
		steps = append(steps, "write_config")
	}
	if pull {
		steps = append(steps, "pull")
	}
	if restartRequired {
		steps = append(steps, "docker_compose")
	} else if restart && (changed || pull) && channel.configured {
		steps = append(steps, "restart")
	}

	view := &instancePlanView{
		Environment:      "docker",
		ConfigPath:       cfg.path,
		Diff:             instancePlanDiff{Config: diff},
		Warnings:         warnings,
		RequiredRestarts: services,
		Restart:          restart,
		NoChanges:        !changed && !pull,
		Steps:            steps,
		RestartRequired:  restartRequired,
		ComposeCommand:   composeCommand,
		RestartCommand:   restartCommand,
	}
	if changed {
		view.BackupPath = hostops.InstanceBackupPath(cfg.path, time.Now())
	}
	return &dockerInstancePlanBundle{
		view:       view,
		path:       cfg.path,
		changes:    changes,
		changeKeys: changeKeys,
		restart:    restart,
		pull:       pull,
		channel:    channel,
	}, nil
}

func dockerUniqueBackupPath(target string, now time.Time) string {
	base := hostops.InstanceBackupPath(target, now)
	candidate := base
	for i := 1; i < 1000; i++ {
		if _, err := os.Lstat(candidate); os.IsNotExist(err) {
			return candidate
		}
		candidate = base + "-" + fmt.Sprint(i)
	}
	return base + "-overflow"
}

func dockerSyncDir(dir string) {
	if f, err := os.Open(dir); err == nil {
		_ = f.Sync()
		_ = f.Close()
	}
}

func dockerAtomicWrite(target string, data []byte, mode os.FileMode) error {
	dir := filepath.Dir(target)
	tmp := filepath.Join(dir, "."+filepath.Base(target)+".tmp-"+fmt.Sprint(os.Getpid())+"-"+fmt.Sprint(time.Now().UnixNano()))
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return fmt.Errorf("creating temp file failed: %w", err)
	}
	cleanup := func() {
		_ = f.Close()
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
	if err := os.Rename(tmp, target); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("atomic replace failed: %w", err)
	}
	dockerSyncDir(dir)
	return nil
}

// dockerWriteManagedConfig rewrites allow-listed keys in the mounted config
// file in place after validating every value, keeping a timestamped backup and
// replacing the file atomically. It refuses anything outside the single
// configured path.
func dockerWriteManagedConfig(configuredPath string, vars map[string]string) (backupPath string, keys []string, changed bool, err error) {
	if err := hostops.ValidateInstanceConfig(vars); err != nil {
		return "", nil, false, err
	}
	if strings.TrimSpace(configuredPath) == "" || os.Getenv(dockerManagedConfigEnv) != configuredPath {
		return "", nil, false, errors.New("managed config path is not configured")
	}
	if dockerPathHasSymlink(configuredPath) {
		return "", nil, false, errors.New("managed config path must not contain symlinks")
	}
	info, err := os.Lstat(configuredPath)
	if err != nil {
		if os.IsNotExist(err) {
			return "", nil, false, errors.New("managed config file does not exist")
		}
		return "", nil, false, fmt.Errorf("managed config file cannot be read: %w", err)
	}
	if !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 || info.Size() > dockerConfigMaxBytes {
		return "", nil, false, errors.New("managed config path is not a writable regular file")
	}
	original, err := os.ReadFile(configuredPath)
	if err != nil {
		return "", nil, false, fmt.Errorf("managed config file cannot be read: %w", err)
	}
	current := hostops.ParseInstanceEnv(original)
	keys = make([]string, 0, len(vars))
	for key, value := range vars {
		keys = append(keys, key)
		if current[key] != value {
			changed = true
		}
	}
	sort.Strings(keys)
	if !changed {
		return "", keys, false, nil
	}
	updated := hostops.UpdateInstanceEnv(original, vars)
	mode := info.Mode().Perm()
	if mode == 0 {
		mode = dockerConfigDefaultMode
	}
	backupPath = dockerUniqueBackupPath(configuredPath, time.Now())
	if err := os.WriteFile(backupPath, original, mode); err != nil {
		return "", nil, false, fmt.Errorf("backup of the managed config failed: %w", err)
	}
	if err := dockerAtomicWrite(configuredPath, updated, mode); err != nil {
		_ = os.Remove(backupPath)
		return "", nil, false, err
	}
	return backupPath, keys, true, nil
}

func dockerRestoreManagedConfig(target, backup string) error {
	if dockerPathHasSymlink(target) {
		return errors.New("managed config path must not contain symlinks")
	}
	cleanTarget := filepath.Clean(target)
	cleanBackup := filepath.Clean(backup)
	if !filepath.IsAbs(cleanBackup) || cleanBackup == cleanTarget || filepath.Dir(cleanBackup) != filepath.Dir(cleanTarget) {
		return errors.New("backup path is not a sibling of the managed config")
	}
	prefix := filepath.Base(cleanTarget) + ".bak-"
	if !strings.HasPrefix(filepath.Base(cleanBackup), prefix) {
		return errors.New("backup path is not a timestamped backup of the managed config")
	}
	info, err := os.Lstat(cleanBackup)
	if err != nil || !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
		return errors.New("backup file is not a readable regular file")
	}
	data, err := os.ReadFile(cleanBackup)
	if err != nil {
		return fmt.Errorf("reading backup failed: %w", err)
	}
	mode := info.Mode().Perm()
	if targetInfo, err := os.Lstat(cleanTarget); err == nil {
		if !targetInfo.Mode().IsRegular() || targetInfo.Mode()&os.ModeSymlink != 0 {
			return errors.New("managed config target is not a regular file")
		}
		mode = targetInfo.Mode().Perm()
	}
	if err := dockerAtomicWrite(cleanTarget, data, mode); err != nil {
		return err
	}
	return nil
}

// handleDockerInstanceApply applies a validated Docker plan: it writes only
// the mounted config file, then invokes the configured host channel for pull
// and/or restart. A failed host channel call rolls the config write back.
// Without a channel the write succeeds and the response marks restart_required
// with the exact compose guidance. Caller already verified session elevation.
func (s *Server) handleDockerInstanceApply(w http.ResponseWriter, r *http.Request, req *panelInstanceRequest) {
	ctx := r.Context()
	bundle, problem := s.buildDockerInstancePlan(ctx, req)
	if problem != nil {
		audit := map[string]string{"result": problem.code, "environment": "docker"}
		if problem.message != "" {
			audit["error"] = problem.message
		}
		s.auditHostOperation(r, "instance_apply", audit)
		writeInstanceProblem(w, problem)
		return
	}
	plan := bundle.view
	data := instanceApplyData{
		NoChanges:        plan.NoChanges,
		Environment:      plan.Environment,
		ConfigPath:       bundle.path,
		Diff:             plan.Diff,
		Warnings:         plan.Warnings,
		RequiredRestarts: plan.RequiredRestarts,
		Steps:            []instanceApplyStep{},
		RollbackSteps:    []instanceApplyStep{},
		RestartRequired:  plan.RestartRequired,
		ComposeCommand:   plan.ComposeCommand,
		RestartCommand:   plan.RestartCommand,
	}
	if plan.NoChanges {
		s.auditHostOperation(r, "instance_apply", map[string]string{"result": "no_changes", "environment": "docker", "config_path": bundle.path})
		writeJSON(w, http.StatusOK, map[string]any{"success": true, "data": data})
		return
	}

	steps := []instanceApplyStep{}
	var backupPath string
	configChanged := false

	rollback := func(failedStep string, cause error, doneSteps []instanceApplyStep) {
		rollbackSteps := []instanceApplyStep{}
		allOK := true
		if configChanged && backupPath != "" {
			step := instanceApplyStep{Step: "restore_config", Path: bundle.path, BackupPath: backupPath}
			if err := dockerRestoreManagedConfig(bundle.path, backupPath); err != nil {
				step.Error = err.Error()
				allOK = false
			} else {
				step.OK = true
			}
			rollbackSteps = append(rollbackSteps, step)
		}
		s.auditHostOperation(r, "instance_apply", map[string]string{
			"result":      "failed",
			"environment": "docker",
			"failed_step": failedStep,
			"error":       cause.Error(),
			"rolled_back": boolString(allOK && len(rollbackSteps) > 0),
		})
		if len(rollbackSteps) > 0 {
			result := "failed"
			if allOK {
				result = "ok"
			}
			s.auditHostOperation(r, "instance_rollback", map[string]string{
				"result": result, "environment": "docker", "failed_step": failedStep, "steps": strings.Join(rollbackStepNames(rollbackSteps), ","),
			})
		}
		data.Applied = false
		data.Changed = configChanged
		data.Steps = doneSteps
		data.RollbackSteps = rollbackSteps
		data.RolledBack = allOK && len(rollbackSteps) > 0
		data.FailedStep = failedStep
		data.Error = cause.Error()
		writeJSON(w, http.StatusBadGateway, map[string]any{"success": false, "code": "instance_apply_failed", "data": data, "error": cause.Error()})
	}

	if len(bundle.changes) > 0 {
		backup, keys, changed, err := dockerWriteManagedConfig(bundle.path, bundle.changes)
		if err != nil {
			step := instanceApplyStep{Step: "write_config", OK: false, Path: bundle.path, Error: err.Error()}
			steps = append(steps, step)
			rollback("write_config", err, steps)
			return
		}
		configChanged = changed
		backupPath = backup
		data.BackupPath = backup
		step := instanceApplyStep{Step: "write_config", OK: true, Path: bundle.path, BackupPath: backup}
		steps = append(steps, step)
		_ = keys
		if !changed {
			configChanged = false
		}
	}

	if bundle.pull {
		if err := bundle.channel.call(ctx, "pull"); err != nil {
			steps = append(steps, instanceApplyStep{Step: "pull", OK: false, Error: err.Error()})
			rollback("pull", err, steps)
			return
		}
		data.Pulled = true
		steps = append(steps, instanceApplyStep{Step: "pull", OK: true})
	} else if bundle.restart && configChanged && bundle.channel.configured {
		if err := bundle.channel.call(ctx, "restart"); err != nil {
			steps = append(steps, instanceApplyStep{Step: "restart", OK: false, Error: err.Error()})
			rollback("restart", err, steps)
			return
		}
		data.Restarted = []string{"betterdesk"}
		steps = append(steps, instanceApplyStep{Step: "restart", OK: true, Service: "betterdesk"})
		data.RestartRequired = false
		data.ComposeCommand = ""
		data.RestartCommand = ""
	}

	data.Applied = true
	data.Changed = configChanged || bundle.pull
	data.Steps = steps
	if !bundle.channel.configured && (configChanged || bundle.pull) {
		data.RestartRequired = true
		if data.ComposeCommand == "" {
			data.ComposeCommand = plan.ComposeCommand
		}
		if data.RestartCommand == "" {
			data.RestartCommand = plan.RestartCommand
		}
	}

	audit := map[string]string{
		"result":           "ok",
		"environment":      "docker",
		"config_path":      bundle.path,
		"changed_keys":     strings.Join(bundle.changeKeys, ","),
		"tls_uploaded":     "false",
		"host_channel":     boolString(bundle.channel.configured),
		"restarted":        strings.Join(data.Restarted, ","),
		"restart_required": boolString(data.RestartRequired && plan.RestartRequired),
	}
	if bundle.pull && data.Pulled {
		audit["pulled"] = "true"
	}
	if data.BackupPath != "" {
		audit["backup_path"] = data.BackupPath
	}
	s.auditHostOperation(r, "instance_apply", audit)
	writeJSON(w, http.StatusOK, map[string]any{"success": true, "data": data})
}
