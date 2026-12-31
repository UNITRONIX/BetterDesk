package api

import (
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
	"strings"
	"time"

	"github.com/unitronix/betterdesk-server/hostexec"
	"github.com/unitronix/betterdesk-server/internal/hostops"
)

// hostRunner resolves the configured privileged-operation path once per server
// (the client itself is stateless; mode changes need a restart, same as the
// Node helper's process-level configuration).
func (s *Server) hostRunner() (hostexec.Runner, error) {
	mode := hostexec.Mode()
	if mode == hostexec.ModeOff {
		return nil, hostexec.ErrModeOff
	}
	s.hostMu.Lock()
	defer s.hostMu.Unlock()
	if s.hostRunnerCached != nil {
		return s.hostRunnerCached, nil
	}
	runner, err := hostexec.NewForMode(mode)
	if err != nil {
		return nil, err
	}
	s.hostRunnerCached = runner
	return runner, nil
}

// writeHostError maps host-operation failures onto stable panel codes.
func writeHostError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, hostexec.ErrModeOff):
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{
			"code":    "host_mode_off",
			"message": "Host operations are disabled. Set HOST_UPDATE_MODE to enable them.",
		})
	case errors.Is(err, hostexec.ErrNotApplicable):
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{
			"code":    "host_not_applicable",
			"message": "Privileged host operations are not applicable on this host (Windows, container, or root layout).",
		})
	case errors.Is(err, hostexec.ErrStaleBroker):
		writeJSON(w, http.StatusConflict, map[string]any{
			"code":    "broker_stale",
			"message": "The installed update broker predates this panel's protocol. Run the one-time root ensure step.",
			"command": hostexec.EnsureCommand(),
		})
	case errors.Is(err, hostexec.ErrUnavailable):
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{
			"code":    "host_path_unavailable",
			"message": err.Error(),
			"command": hostexec.EnsureCommand(),
		})
	case errors.Is(err, hostexec.ErrInstanceNotConfigured):
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{
			"code":    "instance_not_configured",
			"message": err.Error(),
		})
	case errors.Is(err, hostexec.ErrInstanceNotSupported):
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{
			"code":    "instance_not_supported",
			"message": err.Error(),
		})
	default:
		// A broker refusal carries the action-specific reason; pass it through.
		writeJSON(w, http.StatusBadGateway, map[string]string{
			"code":    "host_operation_failed",
			"message": err.Error(),
		})
	}
}

func (s *Server) handleHostStatus(w http.ResponseWriter, r *http.Request) {
	mode := hostexec.Mode()
	body := map[string]any{"mode": mode}
	if mode == hostexec.ModeOff {
		body["applicable"] = false
		writeJSON(w, http.StatusOK, body)
		return
	}
	runner, err := s.hostRunner()
	if err != nil {
		body["applicable"] = !errors.Is(err, hostexec.ErrNotApplicable)
		body["available"] = false
		body["code"] = hostErrorCode(err)
		if errors.Is(err, hostexec.ErrModeOff) || errors.Is(err, hostexec.ErrUnavailable) {
			body["command"] = hostexec.EnsureCommand()
		}
		writeJSON(w, http.StatusOK, body)
		return
	}
	info, err := runner.Availability(r.Context())
	if err != nil {
		body["applicable"] = info.Applicable
		body["available"] = false
		body["reason"] = info.Reason
		body["expectedVersion"] = info.Expected
		if info.EnsureCommand != "" {
			body["command"] = info.EnsureCommand
		}
		writeJSON(w, http.StatusOK, body)
		return
	}
	body["applicable"] = info.Applicable
	body["available"] = info.Available
	body["stale"] = info.Stale
	body["version"] = info.Version
	body["expectedVersion"] = info.Expected
	body["restartableServices"] = info.Restartable
	body["stoppableServices"] = info.Stoppable
	body["brokerPath"] = info.BrokerPath
	writeJSON(w, http.StatusOK, body)
}

func hostErrorCode(err error) string {
	switch {
	case errors.Is(err, hostexec.ErrModeOff):
		return "host_mode_off"
	case errors.Is(err, hostexec.ErrNotApplicable):
		return "host_not_applicable"
	case errors.Is(err, hostexec.ErrStaleBroker):
		return "broker_stale"
	case errors.Is(err, hostexec.ErrInstanceNotConfigured):
		return "instance_not_configured"
	case errors.Is(err, hostexec.ErrInstanceNotSupported):
		return "instance_not_supported"
	default:
		return "host_path_unavailable"
	}
}

func (s *Server) handleServiceRestart(w http.ResponseWriter, r *http.Request) {
	service, ok := decodeHostService(w, r)
	if !ok {
		return
	}
	if !hostops.RestartableServices[service] {
		writeJSON(w, http.StatusBadRequest, map[string]string{"code": "service_not_allowlisted"})
		return
	}
	runner, err := s.hostRunner()
	if err != nil {
		s.auditHostOperation(r, "service_restart", map[string]string{"service": service, "result": hostErrorCode(err)})
		writeHostError(w, err)
		return
	}
	if err := runner.Restart(r.Context(), service); err != nil {
		log.Printf("[hostops] service restart %q failed: %v", service, err)
		s.auditHostOperation(r, "service_restart", map[string]string{"service": service, "result": "failed", "error": err.Error()})
		writeHostError(w, err)
		return
	}
	log.Printf("[hostops] service %q restarted via panel", service)
	s.auditHostOperation(r, "service_restart", map[string]string{"service": service, "result": "ok"})
	writeJSON(w, http.StatusOK, map[string]any{"success": true, "service": service})
}

func (s *Server) handleServiceStop(w http.ResponseWriter, r *http.Request) {
	service, ok := decodeHostService(w, r)
	if !ok {
		return
	}
	if !hostops.StoppableServices[service] {
		writeJSON(w, http.StatusBadRequest, map[string]string{"code": "service_not_allowlisted_for_stop"})
		return
	}
	runner, err := s.hostRunner()
	if err != nil {
		s.auditHostOperation(r, "service_stop", map[string]string{"service": service, "result": hostErrorCode(err)})
		writeHostError(w, err)
		return
	}
	if err := runner.Stop(r.Context(), service); err != nil {
		log.Printf("[hostops] service stop %q failed: %v", service, err)
		s.auditHostOperation(r, "service_stop", map[string]string{"service": service, "result": "failed", "error": err.Error()})
		writeHostError(w, err)
		return
	}
	log.Printf("[hostops] service %q stopped via panel", service)
	s.auditHostOperation(r, "service_stop", map[string]string{"service": service, "result": "ok"})
	writeJSON(w, http.StatusOK, map[string]any{"success": true, "service": service})
}

func (s *Server) handleDaemonReload(w http.ResponseWriter, r *http.Request) {
	runner, err := s.hostRunner()
	if err != nil {
		s.auditHostOperation(r, "daemon_reload", map[string]string{"result": hostErrorCode(err)})
		writeHostError(w, err)
		return
	}
	if err := runner.DaemonReload(r.Context()); err != nil {
		s.auditHostOperation(r, "daemon_reload", map[string]string{"result": "failed", "error": err.Error()})
		writeHostError(w, err)
		return
	}
	s.auditHostOperation(r, "daemon_reload", map[string]string{"result": "ok"})
	writeJSON(w, http.StatusOK, map[string]any{"success": true})
}

func (s *Server) handleServerBinaryCheck(w http.ResponseWriter, r *http.Request) {
	runner, err := s.hostRunner()
	if err != nil {
		writeHostError(w, err)
		return
	}
	check, err := runner.InspectDeploy(r.Context())
	if err != nil {
		// The broker reports a denied gate as allowed:false, not as an error;
		// a transport error keeps its host code.
		if errors.Is(err, hostexec.ErrUnavailable) || errors.Is(err, hostexec.ErrNotApplicable) {
			writeHostError(w, err)
			return
		}
	}
	status := http.StatusOK
	if !check.Allowed {
		status = http.StatusConflict
	}
	writeJSON(w, status, map[string]any{
		"allowed":    check.Allowed,
		"reason":     check.Reason,
		"targetPath": check.TargetPath,
	})
}

func (s *Server) handleServerBinaryDeploy(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Source string `json:"source"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 16*1024)).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"code": "invalid_request"})
		return
	}
	source := strings.TrimSpace(body.Source)
	if !strings.HasPrefix(source, "/") && !filepath.IsAbs(source) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"code": "source_must_be_absolute"})
		return
	}
	// The checksum identity is mandatory (H2 review fix): the panel computes it
	// from the staged file here, so neither the daemon nor the swap can run
	// against an unverified source. An unreadable or non-regular file is
	// refused before the privileged path is touched.
	sha256Sum, size, err := hashStagedBinary(source)
	if err != nil {
		s.auditHostOperation(r, "server_binary_deploy", map[string]string{"source": source, "result": "source_unreadable", "error": err.Error()})
		writeJSON(w, http.StatusBadRequest, map[string]string{"code": "source_unreadable", "reason": err.Error()})
		return
	}
	runner, err := s.hostRunner()
	if err != nil {
		s.auditHostOperation(r, "server_binary_deploy", map[string]string{"source": source, "result": hostErrorCode(err)})
		writeHostError(w, err)
		return
	}
	// Preflight first so a denied gate reads as the reason, not as a raw
	// broker failure, mirroring the Node preflight + deploy split.
	check, err := runner.InspectDeploy(r.Context())
	if err != nil && !errors.Is(err, hostexec.ErrUnavailable) && !errors.Is(err, hostexec.ErrNotApplicable) {
		check.Allowed = false
		check.Reason = err.Error()
	}
	if !check.Allowed {
		s.auditHostOperation(r, "server_binary_deploy", map[string]string{
			"source": source, "result": "deploy_gate_denied", "reason": check.Reason,
		})
		writeJSON(w, http.StatusConflict, map[string]any{
			"code":   "deploy_gate_denied",
			"reason": check.Reason,
		})
		return
	}
	result, err := runner.DeployServerBinary(r.Context(), source, sha256Sum, size)
	if err != nil {
		log.Printf("[hostops] server binary deploy failed: %v", err)
		s.auditHostOperation(r, "server_binary_deploy", map[string]string{"source": source, "result": "failed", "error": err.Error()})
		writeHostError(w, err)
		return
	}
	log.Printf("[hostops] server binary deployed to %s (backup: %s)", result.TargetPath, result.BackupPath)
	s.auditHostOperation(r, "server_binary_deploy", map[string]string{"source": source, "target": result.TargetPath, "result": "ok"})
	writeJSON(w, http.StatusOK, map[string]any{
		"success":    true,
		"targetPath": result.TargetPath,
		"backupPath": result.BackupPath,
	})
}

func decodeHostService(w http.ResponseWriter, r *http.Request) (string, bool) {
	var body struct {
		Service string `json:"service"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 16*1024)).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"code": "invalid_request"})
		return "", false
	}
	service := strings.TrimSpace(body.Service)
	if service == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"code": "service_required"})
		return "", false
	}
	return service, true
}

// updaterOwner reports which component can currently apply host updates. The
// broker probe costs a sudo invocation, so the answer is cached briefly.
func (s *Server) updaterOwner() string {
	if hostexec.Mode() == hostexec.ModeOff {
		return "node"
	}
	s.hostMu.Lock()
	defer s.hostMu.Unlock()
	if s.updaterOwnerName != "" && time.Since(s.updaterOwnerAt) < 60*time.Second {
		return s.updaterOwnerName
	}
	owner := "node"
	if runner, err := s.hostRunnerLocked(); err == nil {
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		defer cancel()
		if info, err := runner.Availability(ctx); err == nil && info.Available && !info.Stale {
			owner = "hostexec(" + info.Path + ")"
		}
	}
	s.updaterOwnerName = owner
	s.updaterOwnerAt = time.Now()
	return owner
}

// hostRunnerLocked is hostRunner without the second lock acquisition; callers
// hold s.hostMu.
func (s *Server) hostRunnerLocked() (hostexec.Runner, error) {
	mode := hostexec.Mode()
	if mode == hostexec.ModeOff {
		return nil, hostexec.ErrModeOff
	}
	if s.hostRunnerCached != nil {
		return s.hostRunnerCached, nil
	}
	runner, err := hostexec.NewForMode(mode)
	if err != nil {
		return nil, err
	}
	s.hostRunnerCached = runner
	return runner, nil
}

// hashStagedBinary streams the staged source once and returns its sha256 and
// size. Non-regular files and unreadable sources are refused here, so the
// privileged path only ever sees a checksum identity the panel itself computed.
func hashStagedBinary(source string) (string, int64, error) {
	info, err := os.Lstat(source)
	if err != nil {
		return "", 0, err
	}
	if !info.Mode().IsRegular() {
		return "", 0, fmt.Errorf("source %q is not a regular file", source)
	}
	f, err := os.Open(source)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	h := sha256.New()
	size, err := io.Copy(h, f)
	if err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(h.Sum(nil)), size, nil
}
