package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/unitronix/betterdesk-server/internal/hostops"
)

// Action names accepted by the daemon (stage H1: systemctl surface; stage H2
// adds the configured file actions from deploy.go).
const (
	actionCheck        = "check"
	actionDaemonReload = "daemon_reload"
	actionRestart      = "restart"
	actionStop         = "stop"
)

// daemonActions lists the always-available actions; the H2 file actions and
// the managed-instance actions join only when hostd.json configures them, so
// an older host keeps exactly the surface it was installed for.
func (d *daemon) daemonActions() []string {
	actions := []string{actionCheck, actionDaemonReload, actionRestart, actionStop}
	if d.cfg.deployEnabled() {
		actions = append(actions, actionDeployServerBinaryStub, actionStageServerBinary,
			actionDeployServerBinary, actionRestoreServerBinary)
	}
	if d.cfg.managedEnabled() {
		actions = append(actions, hostops.ActionInstanceCapabilities,
			hostops.ActionInstanceReadConfig, hostops.ActionInstanceWriteConfig,
			hostops.ActionInstanceRestore, hostops.ActionInstanceWriteTLS)
	}
	return actions
}

// Stable error codes; the panel maps them to HTTP.
const (
	codeNotAllowlisted = "service_not_allowlisted"
	codeBadPayload     = "invalid_payload"
	codeCommandFailed  = "systemctl_failed"
	codeUnknownAction  = "action_not_allowlisted"
)

type daemon struct {
	cfg    *Config
	audit  *Audit
	system func(ctx context.Context, args ...string) (string, error)
	// instanceMu serializes managed-instance file writes so two concurrent
	// requests cannot interleave a backup/rename pair.
	instanceMu sync.Mutex
}

type restartPayload struct {
	Service string `json:"service"`
}

func (d *daemon) handle(action string, payload json.RawMessage) (result map[string]any, code, reason string) {
	switch action {
	case actionCheck:
		return map[string]any{
			"hostdVersion": hostdVersion(),
			"actions":      d.daemonActions(),
		}, "", ""
	case actionDaemonReload:
		if out, err := d.runSystemctl(context.Background(), "daemon-reload"); err != nil {
			return nil, codeCommandFailed, combineError(err, out)
		}
		return map[string]any{}, "", ""
	case actionRestart:
		return d.serviceOp(payload, d.cfg.AllowRestart, "restart")
	case actionStop:
		return d.serviceOp(payload, d.cfg.AllowStop, "stop")
	case actionDeployServerBinaryStub:
		return d.inspectDeploy()
	case actionStageServerBinary:
		return d.stageServerBinary(payload)
	case actionDeployServerBinary:
		return d.deployServerBinary(payload)
	case actionRestoreServerBinary:
		return d.restoreServerBinary()
	case hostops.ActionInstanceCapabilities:
		return d.instanceCapabilities()
	case hostops.ActionInstanceReadConfig:
		return d.instanceReadConfig(payload)
	case hostops.ActionInstanceWriteConfig:
		return d.instanceWriteConfig(payload)
	case hostops.ActionInstanceRestore:
		return d.instanceRestore(payload)
	case hostops.ActionInstanceWriteTLS:
		return d.instanceWriteTLS(payload)
	default:
		return nil, codeUnknownAction, fmt.Sprintf("action %q is not allowlisted", action)
	}
}

func (d *daemon) serviceOp(payload json.RawMessage, allow []string, verb string) (map[string]any, string, string) {
	var req restartPayload
	if err := json.Unmarshal(payload, &req); err != nil {
		return nil, codeBadPayload, "payload must be {\"service\":\"...\"}"
	}
	if !d.cfg.allows(allow, req.Service) {
		return nil, codeNotAllowlisted, "service is not allowlisted for " + verb
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	out, err := d.runSystemctl(ctx, verb, req.Service)
	if err != nil {
		return nil, codeCommandFailed, combineError(err, out)
	}
	return map[string]any{"service": req.Service}, "", ""
}

// runSystemctl is the shared front for service control: tests inject d.system,
// production delegates to the platform backend (systemctl on Linux, the SCM
// over the named pipe build on Windows). Callers pass only validated
// arguments (unit names, verbs).
func (d *daemon) runSystemctl(ctx context.Context, args ...string) (string, error) {
	if d.system != nil {
		return d.system(ctx, args...)
	}
	return d.runService(ctx, args...)
}

func combineError(err error, out string) string {
	detail := trimAudit(out)
	if detail == "" {
		detail = err.Error()
	} else {
		detail = err.Error() + ": " + detail
	}
	if len(detail) > 400 {
		detail = detail[:400]
	}
	return detail
}

var errUnsupportedPlatform = errors.New("hostd transport is not supported on this platform")
