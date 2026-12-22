package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/unitronix/betterdesk-server/audit"
	"github.com/unitronix/betterdesk-server/config"
	"github.com/unitronix/betterdesk-server/hostexec"
)

type stubRunner struct {
	availability hostexec.Availability
	availErr     error
	restarted    []string
	stopped      []string
	reloadCalls  int
	deployCheck  hostexec.DeployCheck
	deployErr    error
	deployed     []string
	failWith     error
}

func (r *stubRunner) Availability(context.Context) (hostexec.Availability, error) {
	return r.availability, r.availErr
}

func (r *stubRunner) Restart(_ context.Context, service string) error {
	if r.failWith != nil {
		return r.failWith
	}
	r.restarted = append(r.restarted, service)
	return nil
}

func (r *stubRunner) Stop(_ context.Context, service string) error {
	if r.failWith != nil {
		return r.failWith
	}
	r.stopped = append(r.stopped, service)
	return nil
}

func (r *stubRunner) DaemonReload(context.Context) error {
	if r.failWith != nil {
		return r.failWith
	}
	r.reloadCalls++
	return nil
}

func (r *stubRunner) InspectDeploy(context.Context) (hostexec.DeployCheck, error) {
	return r.deployCheck, r.deployErr
}

func (r *stubRunner) DeployServerBinary(_ context.Context, source string) (hostexec.DeployResult, error) {
	if r.failWith != nil {
		return hostexec.DeployResult{}, r.failWith
	}
	r.deployed = append(r.deployed, source)
	return hostexec.DeployResult{TargetPath: "/usr/local/bin/betterdesk-server", BackupPath: "x.bak.1"}, nil
}

func hostOpsServer(t *testing.T, runner hostexec.Runner) *Server {
	t.Helper()
	srv := &Server{cfg: config.DefaultConfig()}
	if runner != nil {
		srv.hostRunnerCached = runner
	}
	return srv
}

func decodeBody(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode body %q: %v", rec.Body.String(), err)
	}
	return body
}

func TestHostRoutesRejectWhenModeOff(t *testing.T) {
	t.Setenv("HOST_UPDATE_MODE", "")
	srv := hostOpsServer(t, nil)
	rec := httptest.NewRecorder()
	srv.handleServiceRestart(rec, httptest.NewRequest(http.MethodPost, "/api/system/service/restart",
		strings.NewReader(`{"service":"betterdesk-server"}`)))
	if rec.Code != http.StatusServiceUnavailable || decodeBody(t, rec)["code"] != "host_mode_off" {
		t.Fatalf("mode off: %d %s", rec.Code, rec.Body.String())
	}
}

func TestHostStatusModeOff(t *testing.T) {
	t.Setenv("HOST_UPDATE_MODE", "bogus")
	srv := hostOpsServer(t, nil)
	rec := httptest.NewRecorder()
	srv.handleHostStatus(rec, httptest.NewRequest(http.MethodGet, "/api/system/host/status", nil))
	body := decodeBody(t, rec)
	if body["mode"] != "off" || body["applicable"] != false {
		t.Fatalf("host status: %+v", body)
	}
}

func TestServiceRestartAllowlistAndSuccess(t *testing.T) {
	t.Setenv("HOST_UPDATE_MODE", "broker")
	runner := &stubRunner{availability: hostexec.Availability{Path: "broker", Applicable: true, Available: true}}
	srv := hostOpsServer(t, runner)

	rec := httptest.NewRecorder()
	srv.handleServiceRestart(rec, httptest.NewRequest(http.MethodPost, "/api/system/service/restart",
		strings.NewReader(`{"service":"ssh"}`)))
	if rec.Code != http.StatusBadRequest || decodeBody(t, rec)["code"] != "service_not_allowlisted" {
		t.Fatalf("unallowlisted restart: %d %s", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	srv.handleServiceRestart(rec, httptest.NewRequest(http.MethodPost, "/api/system/service/restart",
		strings.NewReader(`{"service":"betterdesk-console"}`)))
	if rec.Code != http.StatusOK || len(runner.restarted) != 1 {
		t.Fatalf("console restart: %d %s restarted=%v", rec.Code, rec.Body.String(), runner.restarted)
	}

	rec = httptest.NewRecorder()
	srv.handleServiceStop(rec, httptest.NewRequest(http.MethodPost, "/api/system/service/stop",
		strings.NewReader(`{"service":"betterdesk-console"}`)))
	if rec.Code != http.StatusBadRequest || decodeBody(t, rec)["code"] != "service_not_allowlisted_for_stop" {
		t.Fatalf("console stop: %d %s", rec.Code, rec.Body.String())
	}
}

func TestServiceRestartBrokerFailureCodes(t *testing.T) {
	t.Setenv("HOST_UPDATE_MODE", "broker")
	srv := hostOpsServer(t, &stubRunner{failWith: hostexec.ErrUnavailable})
	rec := httptest.NewRecorder()
	srv.handleServiceRestart(rec, httptest.NewRequest(http.MethodPost, "/api/system/service/restart",
		strings.NewReader(`{"service":"betterdesk-server"}`)))
	if rec.Code != http.StatusServiceUnavailable || decodeBody(t, rec)["code"] != "host_path_unavailable" {
		t.Fatalf("unavailable: %d %s", rec.Code, rec.Body.String())
	}

	srv = hostOpsServer(t, &stubRunner{failWith: hostexec.ErrStaleBroker})
	rec = httptest.NewRecorder()
	srv.handleServiceRestart(rec, httptest.NewRequest(http.MethodPost, "/api/system/service/restart",
		strings.NewReader(`{"service":"betterdesk-server"}`)))
	if rec.Code != http.StatusConflict || decodeBody(t, rec)["code"] != "broker_stale" {
		t.Fatalf("stale: %d %s", rec.Code, rec.Body.String())
	}

	// A raw broker refusal passes its reason through.
	srv = hostOpsServer(t, &stubRunner{failWith: errBrokerReason})
	rec = httptest.NewRecorder()
	srv.handleServiceRestart(rec, httptest.NewRequest(http.MethodPost, "/api/system/service/restart",
		strings.NewReader(`{"service":"betterdesk-server"}`)))
	if rec.Code != http.StatusBadGateway || !strings.Contains(rec.Body.String(), "Job canceled") {
		t.Fatalf("refusal: %d %s", rec.Code, rec.Body.String())
	}
}

var errBrokerReason = &brokerReasonError{}

type brokerReasonError struct{}

func (e *brokerReasonError) Error() string { return "Job canceled by systemctl" }

func TestServerBinaryCheckAndDeploy(t *testing.T) {
	t.Setenv("HOST_UPDATE_MODE", "broker")

	denied := hostOpsServer(t, &stubRunner{deployCheck: hostexec.DeployCheck{Allowed: false, Reason: "Go server runs as root"}})
	rec := httptest.NewRecorder()
	denied.handleServerBinaryCheck(rec, httptest.NewRequest(http.MethodPost, "/api/system/server-binary/check", nil))
	if rec.Code != http.StatusConflict || decodeBody(t, rec)["reason"] != "Go server runs as root" {
		t.Fatalf("binary check: %d %s", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	denied.handleServerBinaryDeploy(rec, httptest.NewRequest(http.MethodPost, "/api/system/server-binary/deploy",
		strings.NewReader(`{"source":"/tmp/betterdesk-server"}`)))
	if rec.Code != http.StatusConflict || decodeBody(t, rec)["code"] != "deploy_gate_denied" {
		t.Fatalf("deploy against denied gate: %d %s", rec.Code, rec.Body.String())
	}

	runner := &stubRunner{deployCheck: hostexec.DeployCheck{Allowed: true, TargetPath: "/usr/local/bin/betterdesk-server"}}
	allowed := hostOpsServer(t, runner)
	rec = httptest.NewRecorder()
	allowed.handleServerBinaryDeploy(rec, httptest.NewRequest(http.MethodPost, "/api/system/server-binary/deploy",
		strings.NewReader(`{"source":"/tmp/stage/betterdesk-server"}`)))
	if rec.Code != http.StatusOK || len(runner.deployed) != 1 {
		t.Fatalf("deploy: %d %s deployed=%v", rec.Code, rec.Body.String(), runner.deployed)
	}

	rec = httptest.NewRecorder()
	allowed.handleServerBinaryDeploy(rec, httptest.NewRequest(http.MethodPost, "/api/system/server-binary/deploy",
		strings.NewReader(`{"source":"relative/x"}`)))
	if rec.Code != http.StatusBadRequest || decodeBody(t, rec)["code"] != "source_must_be_absolute" {
		t.Fatalf("relative source: %d %s", rec.Code, rec.Body.String())
	}
}

// TestHostOpsFailurePathsAudit: every host-ops failure branch must land an
// audit.HostOperation row, not just a log line (H1 review finding 2).
func TestHostOpsFailurePathsAudit(t *testing.T) {
	t.Setenv("HOST_UPDATE_MODE", "broker")
	srv := hostOpsServer(t, &stubRunner{
		availability: hostexec.Availability{Path: "broker", Applicable: true, Available: true},
		deployCheck:  hostexec.DeployCheck{Allowed: true, TargetPath: "/usr/local/bin/betterdesk-server"},
		failWith:     errors.New("Job canceled by systemctl"),
	})
	srv.auditLog = audit.NewLogger("")

	rec := httptest.NewRecorder()
	srv.handleServiceRestart(rec, httptest.NewRequest(http.MethodPost, "/api/system/service/restart",
		strings.NewReader(`{"service":"betterdesk-console"}`)))
	if rec.Code == http.StatusOK {
		t.Fatal("failing restart must not report success")
	}
	assertAuditRow(t, srv, "service_restart", "failed")

	rec = httptest.NewRecorder()
	srv.handleServiceStop(rec, httptest.NewRequest(http.MethodPost, "/api/system/service/stop",
		strings.NewReader(`{"service":"betterdesk-server"}`)))
	assertAuditRow(t, srv, "service_stop", "failed")

	rec = httptest.NewRecorder()
	srv.handleDaemonReload(rec, httptest.NewRequest(http.MethodPost, "/api/system/daemon/reload", nil))
	assertAuditRow(t, srv, "daemon_reload", "failed")

	rec = httptest.NewRecorder()
	srv.handleServerBinaryDeploy(rec, httptest.NewRequest(http.MethodPost, "/api/system/server-binary/deploy",
		strings.NewReader(`{"source":"/tmp/stage/betterdesk-server"}`)))
	details := assertAuditRow(t, srv, "server_binary_deploy", "failed")
	if details["source"] != "/tmp/stage/betterdesk-server" {
		t.Fatalf("deploy failure audit must carry the source: %+v", details)
	}

	// A denied preflight gate is audited as its own result, with the source.
	denied := hostOpsServer(t, &stubRunner{deployCheck: hostexec.DeployCheck{Allowed: false, Reason: "Go server runs as root"}})
	denied.auditLog = audit.NewLogger("")
	rec = httptest.NewRecorder()
	denied.handleServerBinaryDeploy(rec, httptest.NewRequest(http.MethodPost, "/api/system/server-binary/deploy",
		strings.NewReader(`{"source":"/tmp/x"}`)))
	if rec.Code != http.StatusConflict {
		t.Fatalf("gate denied: %d", rec.Code)
	}
	details = assertAuditRow(t, denied, "server_binary_deploy", "deploy_gate_denied")
	if details["reason"] != "Go server runs as root" || details["source"] != "/tmp/x" {
		t.Fatalf("gate denial audit: %+v", details)
	}

	// Mode off: the runner resolution failure carries its stable code.
	t.Setenv("HOST_UPDATE_MODE", "")
	off := hostOpsServer(t, nil)
	off.auditLog = audit.NewLogger("")
	rec = httptest.NewRecorder()
	off.handleServiceRestart(rec, httptest.NewRequest(http.MethodPost, "/api/system/service/restart",
		strings.NewReader(`{"service":"betterdesk-console"}`)))
	assertAuditRow(t, off, "service_restart", "host_mode_off")
}

func assertAuditRow(t *testing.T, srv *Server, action, result string) map[string]string {
	t.Helper()
	for _, event := range srv.auditLog.Recent(20) {
		if event.Details["action"] == action && event.Details["result"] == result {
			return event.Details
		}
	}
	t.Fatalf("no audit row for action=%s result=%s (recent: %+v)", action, result, srv.auditLog.Recent(5))
	return nil
}

func TestUpdaterOwnerDefaultsToNodeWhenOff(t *testing.T) {
	t.Setenv("HOST_UPDATE_MODE", "")
	srv := hostOpsServer(t, nil)
	if got := srv.updaterOwner(); got != "node" {
		t.Fatalf("updater owner = %q, want node", got)
	}
}

func TestUpdaterOwnerReportsHostexec(t *testing.T) {
	t.Setenv("HOST_UPDATE_MODE", "broker")
	srv := hostOpsServer(t, &stubRunner{
		availability: hostexec.Availability{Path: "broker", Applicable: true, Available: true},
	})
	if got := srv.updaterOwner(); got != "hostexec(broker)" {
		t.Fatalf("updater owner = %q, want hostexec(broker)", got)
	}
}
