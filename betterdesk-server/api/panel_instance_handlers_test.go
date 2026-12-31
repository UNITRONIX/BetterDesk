package api

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/unitronix/betterdesk-server/audit"
	"github.com/unitronix/betterdesk-server/auth"
	"github.com/unitronix/betterdesk-server/config"
	"github.com/unitronix/betterdesk-server/db"
	"github.com/unitronix/betterdesk-server/hostexec"
	"github.com/unitronix/betterdesk-server/internal/hostops"
)

// fakeInstanceHost is a faked privileged host executor: it implements both
// hostexec.Runner and hostexec.InstanceManager and records every call without
// touching files or systemd.
type fakeInstanceHost struct {
	caps         hostops.InstanceCapabilities
	capsErr      error
	values       map[string]string
	readMissing  bool
	readErr      error
	writeErr     error
	tlsErr       error
	tlsCreated   bool
	restartErr   error
	restartErrOn map[string]error
	backupSeq    int

	calls     []string
	writes    []fakeInstanceWrite
	tlsWrites []hostops.InstanceTLSRequest
	restores  []hostops.InstanceRestore
	restarts  []string
}

type fakeInstanceWrite struct {
	Path string
	Vars map[string]string
}

func newFakeInstanceHost() *fakeInstanceHost {
	caps := hostops.InstanceCapabilities{
		ConfigPaths: []string{"/opt/BetterDeskConsole/.env"},
		TLSCertPath: "/opt/rustdesk/ssl/betterdesk.crt",
		TLSKeyPath:  "/opt/rustdesk/ssl/betterdesk.key",
		Services:    []string{"betterdesk-console", "betterdesk-server"},
	}
	return &fakeInstanceHost{
		caps: caps,
		values: map[string]string{
			"PUBLIC_SERVER_ID": "old.example.com",
			"HTTPS_ENABLED":    "false",
			"HTTPS_PORT":       "5443",
			"PORT":             "5000",
			"SIGNAL_PORT":      "21116",
			"SSL_CERT_PATH":    caps.TLSCertPath,
			"SSL_KEY_PATH":     caps.TLSKeyPath,
		},
	}
}

func (f *fakeInstanceHost) Availability(context.Context) (hostexec.Availability, error) {
	return hostexec.Availability{Path: hostexec.ModeHostd, Applicable: true, Available: true, Restartable: []string{"betterdesk-console", "betterdesk-server"}}, nil
}

func (f *fakeInstanceHost) Restart(_ context.Context, service string) error {
	f.calls = append(f.calls, "restart:"+service)
	f.restarts = append(f.restarts, service)
	if f.restartErr != nil {
		return f.restartErr
	}
	if f.restartErrOn != nil {
		if err := f.restartErrOn[service]; err != nil {
			return err
		}
	}
	return nil
}

func (f *fakeInstanceHost) Stop(context.Context, string) error { return nil }
func (f *fakeInstanceHost) DaemonReload(context.Context) error { return nil }
func (f *fakeInstanceHost) InspectDeploy(context.Context) (hostexec.DeployCheck, error) {
	return hostexec.DeployCheck{Allowed: false}, nil
}
func (f *fakeInstanceHost) DeployServerBinary(context.Context, string, string, int64) (hostexec.DeployResult, error) {
	return hostexec.DeployResult{}, errors.New("not used")
}

func (f *fakeInstanceHost) InstanceCapabilities(context.Context) (hostops.InstanceCapabilities, error) {
	f.calls = append(f.calls, "capabilities")
	if f.capsErr != nil {
		return hostops.InstanceCapabilities{}, f.capsErr
	}
	caps := f.caps
	caps.ConfigPaths = append([]string(nil), f.caps.ConfigPaths...)
	caps.Services = append([]string(nil), f.caps.Services...)
	return caps, nil
}

func (f *fakeInstanceHost) InstanceReadConfig(_ context.Context, path string) (hostops.InstanceConfigRead, error) {
	f.calls = append(f.calls, "read:"+path)
	if f.readErr != nil {
		return hostops.InstanceConfigRead{}, f.readErr
	}
	values := map[string]string{}
	for key, value := range f.values {
		values[key] = value
	}
	return hostops.InstanceConfigRead{Path: path, Exists: !f.readMissing, Values: values}, nil
}

func (f *fakeInstanceHost) InstanceWriteConfig(_ context.Context, path string, vars map[string]string) (hostops.InstanceConfigWrite, error) {
	f.calls = append(f.calls, "write:"+path)
	copied := map[string]string{}
	keys := []string{}
	for key, value := range vars {
		copied[key] = value
		keys = append(keys, key)
	}
	sort.Strings(keys)
	f.writes = append(f.writes, fakeInstanceWrite{Path: path, Vars: copied})
	if f.writeErr != nil {
		return hostops.InstanceConfigWrite{}, f.writeErr
	}
	if f.values == nil {
		f.values = map[string]string{}
	}
	for key, value := range vars {
		f.values[key] = value
	}
	f.backupSeq++
	return hostops.InstanceConfigWrite{
		Path: path, BackupPath: fmt.Sprintf("%s.bak-fake-%d", path, f.backupSeq),
		Keys: keys, Changed: true,
	}, nil
}

func (f *fakeInstanceHost) InstanceRestore(_ context.Context, req hostops.InstanceRestore) (hostops.InstanceRestoreResult, error) {
	f.calls = append(f.calls, "restore:"+req.Target)
	f.restores = append(f.restores, req)
	if req.Remove {
		return hostops.InstanceRestoreResult{Target: req.Target, Removed: true}, nil
	}
	return hostops.InstanceRestoreResult{Target: req.Target, RestoredFrom: req.BackupPath}, nil
}

func (f *fakeInstanceHost) InstanceWriteTLS(_ context.Context, req hostops.InstanceTLSRequest) (hostops.InstanceTLSResult, error) {
	f.calls = append(f.calls, "tls:"+req.CertPath)
	f.tlsWrites = append(f.tlsWrites, req)
	if f.tlsErr != nil {
		return hostops.InstanceTLSResult{}, f.tlsErr
	}
	res := hostops.InstanceTLSResult{CertPath: req.CertPath, KeyPath: req.KeyPath}
	if f.tlsCreated {
		res.CertCreated = true
		res.KeyCreated = true
	} else {
		res.CertBackupPath = req.CertPath + ".bak-tls"
		res.KeyBackupPath = req.KeyPath + ".bak-tls"
	}
	return res, nil
}

func apiTestTLSPair(t *testing.T) (string, string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(time.Now().UnixNano()),
		Subject:      pkix.Name{CommonName: "desk.example.com"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		DNSNames:     []string{"desk.example.com"},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})),
		string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER}))
}

func instanceTestEnv(t *testing.T, mode string) {
	t.Helper()
	t.Setenv("BETTERDESK_RUNNING_IN_CONTAINER", "")
	t.Setenv("DATA_DIR", t.TempDir())
	t.Setenv("HOST_UPDATE_MODE", mode)
}

func postInstanceHandler(t *testing.T, handler http.HandlerFunc, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/panel/instance/plan", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	handler(rec, req)
	return rec
}

func TestInstanceCapabilitiesBaremetalAndUnavailableModes(t *testing.T) {
	t.Run("baremetal", func(t *testing.T) {
		instanceTestEnv(t, hostexec.ModeHostd)
		fake := newFakeInstanceHost()
		srv := hostOpsServer(t, fake)
		rec := httptest.NewRecorder()
		srv.handlePanelInstanceCapabilities(rec, httptest.NewRequest(http.MethodGet, "/api/panel/instance/capabilities", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
		}
		body := decodeBody(t, rec)
		data, _ := body["data"].(map[string]any)
		if data["environment"] != "baremetal" || data["restart_supported"] != true {
			t.Fatalf("data = %+v", data)
		}
		ops, _ := data["operations"].(map[string]any)
		for _, op := range []string{"read_config", "write_config", "write_tls", "restore", "restart"} {
			if ops[op] != true {
				t.Fatalf("operation %s = %v, want true", op, ops[op])
			}
		}
		cfg, _ := data["config"].(map[string]any)
		if cfg["path"] != "/opt/BetterDeskConsole/.env" || cfg["exists"] != true {
			t.Fatalf("config = %+v", cfg)
		}
		values, _ := cfg["values"].(map[string]any)
		if values["PUBLIC_SERVER_ID"] != "old.example.com" {
			t.Fatalf("values = %+v", values)
		}
		schema, _ := cfg["schema"].([]any)
		if len(schema) < 10 {
			t.Fatalf("schema = %v", schema)
		}
		tls, _ := data["tls"].(map[string]any)
		if tls["cert_path"] != fake.caps.TLSCertPath || tls["supports_pem_upload"] != true || tls["enabled"] != false {
			t.Fatalf("tls = %+v", tls)
		}
		services, _ := data["services"].([]any)
		if len(services) != 2 {
			t.Fatalf("services = %v", services)
		}
	})

	t.Run("docker", func(t *testing.T) {
		instanceTestEnv(t, hostexec.ModeHostd)
		t.Setenv("BETTERDESK_RUNNING_IN_CONTAINER", "true")
		fake := newFakeInstanceHost()
		srv := hostOpsServer(t, fake)
		rec := httptest.NewRecorder()
		srv.handlePanelInstanceCapabilities(rec, httptest.NewRequest(http.MethodGet, "/api/panel/instance/capabilities", nil))
		body := decodeBody(t, rec)
		data, _ := body["data"].(map[string]any)
		if data["environment"] != "docker" {
			t.Fatalf("environment = %v", data["environment"])
		}
		ops, _ := data["operations"].(map[string]any)
		reasons, _ := data["reasons"].(map[string]any)
		wantReasons := map[string]string{
			"read_config":  "docker_config_not_mounted",
			"write_config": "docker_config_not_mounted",
			"restore":      "docker_config_not_mounted",
			"write_tls":    "docker_environment",
			"restart":      "docker_host_channel_unavailable",
			"pull":         "docker_host_channel_unavailable",
		}
		for op, reason := range wantReasons {
			if ops[op] != false || reasons[op] != reason {
				t.Fatalf("docker op %s = %v reason=%v, want false/%s", op, ops[op], reasons[op], reason)
			}
		}
		docker, _ := data["docker"].(map[string]any)
		if docker["compose_command"] != "docker compose pull && docker compose up -d" || docker["hot_settings"] != true || docker["restart_channel"] != false || docker["restart_command"] != "docker compose up -d --force-recreate" {
			t.Fatalf("docker capabilities = %+v", docker)
		}
		for _, call := range fake.calls {
			if strings.HasPrefix(call, "capabilities") || strings.HasPrefix(call, "read") {
				t.Fatalf("docker capabilities must not call hostd: %v", fake.calls)
			}
		}
	})

	t.Run("broker-not-supported", func(t *testing.T) {
		instanceTestEnv(t, hostexec.ModeBroker)
		srv := hostOpsServer(t, &stubRunner{availability: hostexec.Availability{Path: "broker", Applicable: true, Available: true}})
		rec := httptest.NewRecorder()
		srv.handlePanelInstanceCapabilities(rec, httptest.NewRequest(http.MethodGet, "/api/panel/instance/capabilities", nil))
		data, _ := decodeBody(t, rec)["data"].(map[string]any)
		reasons, _ := data["reasons"].(map[string]any)
		if data["environment"] != "baremetal" || reasons["write_config"] != "instance_not_supported" {
			t.Fatalf("broker capabilities = %+v", data)
		}
	})

	t.Run("mode-off", func(t *testing.T) {
		instanceTestEnv(t, "")
		srv := &Server{cfg: config.DefaultConfig()}
		rec := httptest.NewRecorder()
		srv.handlePanelInstanceCapabilities(rec, httptest.NewRequest(http.MethodGet, "/api/panel/instance/capabilities", nil))
		data, _ := decodeBody(t, rec)["data"].(map[string]any)
		reasons, _ := data["reasons"].(map[string]any)
		if reasons["write_config"] != "host_mode_off" {
			t.Fatalf("mode off capabilities = %+v", data)
		}
	})

	t.Run("hostd-not-configured", func(t *testing.T) {
		instanceTestEnv(t, hostexec.ModeHostd)
		fake := newFakeInstanceHost()
		fake.capsErr = fmt.Errorf("%w: managed instance operations are not configured", hostexec.ErrInstanceNotConfigured)
		srv := hostOpsServer(t, fake)
		rec := httptest.NewRecorder()
		srv.handlePanelInstanceCapabilities(rec, httptest.NewRequest(http.MethodGet, "/api/panel/instance/capabilities", nil))
		data, _ := decodeBody(t, rec)["data"].(map[string]any)
		reasons, _ := data["reasons"].(map[string]any)
		if reasons["write_tls"] != "instance_not_configured" {
			t.Fatalf("not configured capabilities = %+v", data)
		}
	})

	t.Run("config-missing-and-read-error", func(t *testing.T) {
		instanceTestEnv(t, hostexec.ModeHostd)
		fake := newFakeInstanceHost()
		fake.readMissing = true
		srv := hostOpsServer(t, fake)
		rec := httptest.NewRecorder()
		srv.handlePanelInstanceCapabilities(rec, httptest.NewRequest(http.MethodGet, "/api/panel/instance/capabilities", nil))
		data, _ := decodeBody(t, rec)["data"].(map[string]any)
		ops, _ := data["operations"].(map[string]any)
		reasons, _ := data["reasons"].(map[string]any)
		if ops["read_config"] != true || ops["write_config"] != false || reasons["write_config"] != "config_missing" {
			t.Fatalf("missing config capabilities = %+v", data)
		}

		fake2 := newFakeInstanceHost()
		fake2.readErr = errors.New("read failed")
		srv2 := hostOpsServer(t, fake2)
		rec2 := httptest.NewRecorder()
		srv2.handlePanelInstanceCapabilities(rec2, httptest.NewRequest(http.MethodGet, "/api/panel/instance/capabilities", nil))
		data2, _ := decodeBody(t, rec2)["data"].(map[string]any)
		reasons2, _ := data2["reasons"].(map[string]any)
		if reasons2["read_config"] != "config_unreadable" {
			t.Fatalf("read error capabilities = %+v", data2)
		}
	})

	t.Run("no-restartable-services", func(t *testing.T) {
		instanceTestEnv(t, hostexec.ModeHostd)
		fake := newFakeInstanceHost()
		fake.caps.Services = []string{}
		srv := hostOpsServer(t, fake)
		rec := httptest.NewRecorder()
		srv.handlePanelInstanceCapabilities(rec, httptest.NewRequest(http.MethodGet, "/api/panel/instance/capabilities", nil))
		data, _ := decodeBody(t, rec)["data"].(map[string]any)
		ops, _ := data["operations"].(map[string]any)
		if data["restart_supported"] != false || ops["restart"] != false {
			t.Fatalf("restartless capabilities = %+v", data)
		}
	})
}

func TestInstancePlanDiffWarningsAndValidation(t *testing.T) {
	instanceTestEnv(t, hostexec.ModeHostd)
	fake := newFakeInstanceHost()
	srv := hostOpsServer(t, fake)
	certPEM, keyPEM := apiTestTLSPair(t)
	_, otherKey := apiTestTLSPair(t)

	validBody := func() string {
		raw, _ := json.Marshal(map[string]any{
			"config": map[string]string{
				"HTTPS_ENABLED":    "true",
				"PUBLIC_SERVER_ID": "new.example.com",
				"PORT":             "5443",
				"SIGNAL_PORT":      "21117",
			},
			"tls": map[string]string{"cert_pem": certPEM, "key_pem": keyPEM},
		})
		return string(raw)
	}
	rec := postInstanceHandler(t, srv.handlePanelInstancePlan, validBody())
	if rec.Code != http.StatusOK {
		t.Fatalf("plan status = %d body=%s", rec.Code, rec.Body.String())
	}
	data, _ := decodeBody(t, rec)["data"].(map[string]any)
	if data["no_changes"] != false || data["environment"] != "baremetal" || data["restart"] != true {
		t.Fatalf("plan data = %+v", data)
	}
	if backup, _ := data["backup_path"].(string); !strings.HasPrefix(backup, "/opt/BetterDeskConsole/.env.bak-") {
		t.Fatalf("backup_path = %q", backup)
	}
	diff, _ := data["diff"].(map[string]any)
	configDiff, _ := diff["config"].([]any)
	if len(configDiff) != 4 {
		t.Fatalf("config diff = %v", configDiff)
	}
	byKey := map[string]map[string]any{}
	for _, entry := range configDiff {
		item, _ := entry.(map[string]any)
		byKey[item["key"].(string)] = item
	}
	if byKey["PUBLIC_SERVER_ID"]["old"] != "old.example.com" || byKey["PUBLIC_SERVER_ID"]["new"] != "new.example.com" {
		t.Fatalf("PUBLIC_SERVER_ID diff = %v", byKey["PUBLIC_SERVER_ID"])
	}
	if byKey["HTTPS_ENABLED"]["old"] != "false" || byKey["HTTPS_ENABLED"]["new"] != "true" {
		t.Fatalf("HTTPS_ENABLED diff = %v", byKey["HTTPS_ENABLED"])
	}
	tlsDiff, _ := diff["tls"].(map[string]any)
	if tlsDiff["action"] != "write" || tlsDiff["cert_path"] != fake.caps.TLSCertPath || !strings.HasPrefix(tlsDiff["cert_backup_path"].(string), fake.caps.TLSCertPath+".bak-") {
		t.Fatalf("tls diff = %+v", tlsDiff)
	}
	warningCodes := map[string]bool{}
	warnings, _ := data["warnings"].([]any)
	for _, entry := range warnings {
		item, _ := entry.(map[string]any)
		warningCodes[item["code"].(string)] = true
	}
	for _, want := range []string{"console_port_change", "signal_port_change", "public_address_change", "tls_change", "restart_required"} {
		if !warningCodes[want] {
			t.Fatalf("missing warning %s in %v", want, warningCodes)
		}
	}
	restarts, _ := data["required_restarts"].([]any)
	if len(restarts) != 2 || restarts[0] != "betterdesk-console" || restarts[1] != "betterdesk-server" {
		t.Fatalf("required_restarts = %v", restarts)
	}
	steps, _ := data["steps"].([]any)
	if len(steps) != 3 || steps[0] != "write_tls" || steps[1] != "write_config" || steps[2] != "restart" {
		t.Fatalf("steps = %v", steps)
	}
	if len(fake.writes) != 0 || len(fake.tlsWrites) != 0 || len(fake.restarts) != 0 {
		t.Fatalf("plan must be side-effect free: writes=%d tls=%d restarts=%d", len(fake.writes), len(fake.tlsWrites), len(fake.restarts))
	}

	// No-op plan.
	noChange := postInstanceHandler(t, srv.handlePanelInstancePlan, `{"config":{"PUBLIC_SERVER_ID":"old.example.com"}}`)
	if noChange.Code != http.StatusOK {
		t.Fatalf("no-change plan = %d %s", noChange.Code, noChange.Body.String())
	}
	noChangeData, _ := decodeBody(t, noChange)["data"].(map[string]any)
	if noChangeData["no_changes"] != true || len(noChangeData["steps"].([]any)) != 0 {
		t.Fatalf("no-change data = %+v", noChangeData)
	}

	// Restart disabled: required restarts stay visible, warning + steps adapt.
	noRestart := postInstanceHandler(t, srv.handlePanelInstancePlan, `{"config":{"PUBLIC_SERVER_ID":"new.example.com"},"restart":false}`)
	if noRestart.Code != http.StatusOK {
		t.Fatalf("restart=false plan = %d %s", noRestart.Code, noRestart.Body.String())
	}
	noRestartData, _ := decodeBody(t, noRestart)["data"].(map[string]any)
	if noRestartData["restart"] != false {
		t.Fatalf("restart flag = %v", noRestartData["restart"])
	}
	nrWarnings := []string{}
	for _, entry := range noRestartData["warnings"].([]any) {
		nrWarnings = append(nrWarnings, entry.(map[string]any)["code"].(string))
	}
	if !instanceContains(nrWarnings, "restart_pending") || instanceContains(nrWarnings, "restart_required") {
		t.Fatalf("restart=false warnings = %v", nrWarnings)
	}
	for _, step := range noRestartData["steps"].([]any) {
		if step == "restart" {
			t.Fatalf("restart step present with restart=false: %v", noRestartData["steps"])
		}
	}
	if restarts := noRestartData["required_restarts"].([]any); len(restarts) != 1 || restarts[0] != "betterdesk-server" {
		t.Fatalf("restart=false required_restarts = %v", restarts)
	}

	// Explicit allowlisted service selection.
	explicit := postInstanceHandler(t, srv.handlePanelInstancePlan, `{"config":{"PUBLIC_SERVER_ID":"new.example.com"},"services":["betterdesk-console"]}`)
	if explicit.Code != http.StatusOK {
		t.Fatalf("explicit services plan = %d %s", explicit.Code, explicit.Body.String())
	}
	explicitData, _ := decodeBody(t, explicit)["data"].(map[string]any)
	if restarts := explicitData["required_restarts"].([]any); len(restarts) != 1 || restarts[0] != "betterdesk-console" {
		t.Fatalf("explicit required_restarts = %v", restarts)
	}

	invalidPEM, _ := json.Marshal(map[string]any{
		"config": map[string]string{"PUBLIC_SERVER_ID": "new.example.com"},
		"tls":    map[string]string{"cert_pem": certPEM, "key_pem": otherKey},
	})
	onePEM, _ := json.Marshal(map[string]any{
		"config": map[string]string{"PUBLIC_SERVER_ID": "new.example.com"},
		"tls":    map[string]string{"cert_pem": certPEM},
	})
	cases := []struct {
		name string
		body string
		code string
		http int
	}{
		{"port-zero", `{"config":{"PORT":"0"}}`, "invalid_instance_config", http.StatusBadRequest},
		{"port-too-high", `{"config":{"PORT":"65536"}}`, "invalid_instance_config", http.StatusBadRequest},
		{"port-nan", `{"config":{"PORT":"abc"}}`, "invalid_instance_config", http.StatusBadRequest},
		{"unknown-key", `{"config":{"DATABASE_URL":"postgres://x"}}`, "invalid_instance_config", http.StatusBadRequest},
		{"secret-key", `{"config":{"JWT_SECRET":"x"}}`, "invalid_instance_config", http.StatusBadRequest},
		{"path-traversal", `{"config":{"SSL_CERT_PATH":"../../etc/passwd"}}`, "invalid_instance_config", http.StatusBadRequest},
		{"tls-path-mismatch", `{"config":{"SSL_CERT_PATH":"/etc/other.crt"}}`, "invalid_instance_config", http.StatusBadRequest},
		{"bad-host", `{"config":{"PUBLIC_SERVER_ID":"bad host"}}`, "invalid_instance_config", http.StatusBadRequest},
		{"bad-url", `{"config":{"PUBLIC_API_URL":"ftp://desk.example.com"}}`, "invalid_instance_config", http.StatusBadRequest},
		{"bad-timezone", `{"config":{"BILLING_TIMEZONE":"Mars/Olympus"}}`, "invalid_instance_config", http.StatusBadRequest},
		{"mismatched-pem", string(invalidPEM), "invalid_tls_material", http.StatusBadRequest},
		{"one-pem", string(onePEM), "invalid_tls_material", http.StatusBadRequest},
		{"bad-pem", `{"tls":{"cert_pem":"garbage","key_pem":"garbage"}}`, "invalid_tls_material", http.StatusBadRequest},
		{"unknown-service", `{"services":["ssh"]}`, "service_not_allowlisted", http.StatusBadRequest},
		{"service-not-in-hostd", `{"config":{"PUBLIC_SERVER_ID":"new.example.com"},"services":["BetterDeskServer"]}`, "service_not_allowlisted", http.StatusBadRequest},
		{"malformed-json", `{`, "invalid_request", http.StatusBadRequest},
		{"unknown-field", `{"config":{},"bogus":1}`, "invalid_request", http.StatusBadRequest},
		{"empty-body", ``, "invalid_request", http.StatusBadRequest},
	}
	for _, tc := range cases {
		rec := postInstanceHandler(t, srv.handlePanelInstancePlan, tc.body)
		body := decodeBody(t, rec)
		if rec.Code != tc.http || body["code"] != tc.code {
			t.Fatalf("%s: status=%d body=%v, want %d/%s", tc.name, rec.Code, body, tc.http, tc.code)
		}
	}
	if len(fake.writes) != 0 || len(fake.tlsWrites) != 0 || len(fake.restarts) != 0 || len(fake.restores) != 0 {
		t.Fatalf("validation refusals touched the host: %v", fake.calls)
	}
}

func TestInstancePlanEnvironmentAndHostErrors(t *testing.T) {
	t.Run("docker", func(t *testing.T) {
		instanceTestEnv(t, hostexec.ModeHostd)
		t.Setenv("BETTERDESK_RUNNING_IN_CONTAINER", "true")
		srv := hostOpsServer(t, newFakeInstanceHost())
		rec := postInstanceHandler(t, srv.handlePanelInstancePlan, `{"config":{"PUBLIC_SERVER_ID":"new.example.com"}}`)
		if rec.Code != http.StatusConflict || decodeBody(t, rec)["code"] != "environment_not_supported" {
			t.Fatalf("docker plan = %d %s", rec.Code, rec.Body.String())
		}
	})
	t.Run("mode-off", func(t *testing.T) {
		instanceTestEnv(t, "")
		srv := &Server{cfg: config.DefaultConfig()}
		rec := postInstanceHandler(t, srv.handlePanelInstancePlan, `{"config":{"PUBLIC_SERVER_ID":"new.example.com"}}`)
		if rec.Code != http.StatusServiceUnavailable || decodeBody(t, rec)["code"] != "host_mode_off" {
			t.Fatalf("mode off plan = %d %s", rec.Code, rec.Body.String())
		}
	})
	t.Run("broker", func(t *testing.T) {
		instanceTestEnv(t, hostexec.ModeBroker)
		srv := hostOpsServer(t, &stubRunner{availability: hostexec.Availability{Path: "broker", Applicable: true, Available: true}})
		rec := postInstanceHandler(t, srv.handlePanelInstancePlan, `{"config":{"PUBLIC_SERVER_ID":"new.example.com"}}`)
		if rec.Code != http.StatusServiceUnavailable || decodeBody(t, rec)["code"] != "instance_not_supported" {
			t.Fatalf("broker plan = %d %s", rec.Code, rec.Body.String())
		}
	})
	t.Run("hostd-not-configured", func(t *testing.T) {
		instanceTestEnv(t, hostexec.ModeHostd)
		fake := newFakeInstanceHost()
		fake.capsErr = fmt.Errorf("%w: not configured", hostexec.ErrInstanceNotConfigured)
		srv := hostOpsServer(t, fake)
		rec := postInstanceHandler(t, srv.handlePanelInstancePlan, `{"config":{"PUBLIC_SERVER_ID":"new.example.com"}}`)
		if rec.Code != http.StatusServiceUnavailable || decodeBody(t, rec)["code"] != "instance_not_configured" {
			t.Fatalf("not configured plan = %d %s", rec.Code, rec.Body.String())
		}
	})
	t.Run("hostd-unreachable", func(t *testing.T) {
		instanceTestEnv(t, hostexec.ModeHostd)
		fake := newFakeInstanceHost()
		fake.capsErr = fmt.Errorf("%w: socket down", hostexec.ErrUnavailable)
		srv := hostOpsServer(t, fake)
		rec := postInstanceHandler(t, srv.handlePanelInstancePlan, `{"config":{"PUBLIC_SERVER_ID":"new.example.com"}}`)
		if rec.Code != http.StatusServiceUnavailable || decodeBody(t, rec)["code"] != "host_path_unavailable" {
			t.Fatalf("unreachable plan = %d %s", rec.Code, rec.Body.String())
		}
	})
	t.Run("config-missing", func(t *testing.T) {
		instanceTestEnv(t, hostexec.ModeHostd)
		fake := newFakeInstanceHost()
		fake.readMissing = true
		srv := hostOpsServer(t, fake)
		rec := postInstanceHandler(t, srv.handlePanelInstancePlan, `{"config":{"PUBLIC_SERVER_ID":"new.example.com"}}`)
		if rec.Code != http.StatusConflict || decodeBody(t, rec)["code"] != "config_missing" {
			t.Fatalf("missing config plan = %d %s", rec.Code, rec.Body.String())
		}
	})
	t.Run("tls-not-configured", func(t *testing.T) {
		instanceTestEnv(t, hostexec.ModeHostd)
		fake := newFakeInstanceHost()
		fake.caps.TLSCertPath = ""
		fake.caps.TLSKeyPath = ""
		delete(fake.values, "SSL_CERT_PATH")
		delete(fake.values, "SSL_KEY_PATH")
		srv := hostOpsServer(t, fake)
		certPEM, keyPEM := apiTestTLSPair(t)
		raw, _ := json.Marshal(map[string]any{"tls": map[string]string{"cert_pem": certPEM, "key_pem": keyPEM}})
		rec := postInstanceHandler(t, srv.handlePanelInstancePlan, string(raw))
		if rec.Code != http.StatusConflict || decodeBody(t, rec)["code"] != "tls_not_configured" {
			t.Fatalf("tls-not-configured plan = %d %s", rec.Code, rec.Body.String())
		}
	})
	t.Run("no-config-path", func(t *testing.T) {
		instanceTestEnv(t, hostexec.ModeHostd)
		fake := newFakeInstanceHost()
		fake.caps.ConfigPaths = []string{}
		srv := hostOpsServer(t, fake)
		rec := postInstanceHandler(t, srv.handlePanelInstancePlan, `{"config":{"PUBLIC_SERVER_ID":"new.example.com"}}`)
		if rec.Code != http.StatusServiceUnavailable || decodeBody(t, rec)["code"] != "instance_config_unavailable" {
			t.Fatalf("no-config plan = %d %s", rec.Code, rec.Body.String())
		}
	})
}

func instanceHTTPFixture(t *testing.T, port int) (*Server, *fakeInstanceHost, string, db.Database) {
	t.Helper()
	instanceTestEnv(t, hostexec.ModeHostd)
	srv, database, base := deploymentTestServer(t, port)
	fake := newFakeInstanceHost()
	srv.hostMu.Lock()
	srv.hostRunnerCached = fake
	srv.hostMu.Unlock()
	return srv, fake, base, database
}

func assertInstanceAudit(t *testing.T, srv *Server, action, result string) map[string]string {
	t.Helper()
	for _, event := range srv.auditLog.RecentByAction(audit.ActionHostOperation, 100) {
		if event.Details["action"] == action && event.Details["result"] == result {
			return event.Details
		}
	}
	t.Fatalf("no host_operation audit row for action=%s result=%s", action, result)
	return nil
}

func TestInstanceApplyAuthElevationAndAudit(t *testing.T) {
	srv, fake, base, database := instanceHTTPFixture(t, 20111)
	createConsoleUser(t, database, "inst-admin", "admin-pass-123", "")
	createIdentityUser(t, &Server{db: database}, "inst-operator", "operator-pass-123", auth.RoleOperator)
	certPEM, keyPEM := apiTestTLSPair(t)

	// Unauthenticated is rejected by the auth middleware.
	anon, _ := deploymentDo(t, newJarClient(t), http.MethodGet, base+"/api/panel/instance/capabilities", "", nil)
	if anon.StatusCode != http.StatusUnauthorized {
		t.Fatalf("anonymous capabilities = %d, want 401", anon.StatusCode)
	}
	// Operator lacks the admin role required by the managed-instance routes.
	opClient, _ := deploymentLogin(t, base, "inst-operator", "operator-pass-123")
	denied, _ := deploymentDo(t, opClient, http.MethodGet, base+"/api/panel/instance/capabilities", "", nil)
	if denied.StatusCode != http.StatusForbidden {
		t.Fatalf("operator capabilities = %d, want 403", denied.StatusCode)
	}
	deniedApply, _ := deploymentDo(t, opClient, http.MethodPost, base+"/api/panel/instance/apply", "", map[string]any{
		"config": map[string]string{"PUBLIC_SERVER_ID": "new.example.com"},
	})
	if deniedApply.StatusCode != http.StatusForbidden {
		t.Fatalf("operator apply = %d, want 403", deniedApply.StatusCode)
	}

	adminClient, csrf := deploymentLogin(t, base, "inst-admin", "admin-pass-123")
	capsResp, capsBody := deploymentDo(t, adminClient, http.MethodGet, base+"/api/panel/instance/capabilities", "", nil)
	if capsResp.StatusCode != http.StatusOK || deploymentData(t, capsBody)["environment"] != "baremetal" {
		t.Fatalf("admin capabilities = %d %v", capsResp.StatusCode, capsBody)
	}
	planResp, planBody := deploymentDo(t, adminClient, http.MethodPost, base+"/api/panel/instance/plan", csrf, map[string]any{
		"config": map[string]string{"PUBLIC_SERVER_ID": "new.example.com"},
	})
	if planResp.StatusCode != http.StatusOK || deploymentData(t, planBody)["no_changes"] != false {
		t.Fatalf("admin plan = %d %v", planResp.StatusCode, planBody)
	}

	// Apply without session elevation is refused and audited.
	applyPayload := map[string]any{
		"config": map[string]string{
			"PUBLIC_SERVER_ID": "new.example.com",
			"HTTPS_ENABLED":    "true",
		},
		"tls": map[string]string{"cert_pem": certPEM, "key_pem": keyPEM},
	}
	notElevated, notElevatedBody := deploymentDo(t, adminClient, http.MethodPost, base+"/api/panel/instance/apply", csrf, applyPayload)
	if notElevated.StatusCode != http.StatusForbidden || notElevatedBody["code"] != "reauth_required" {
		t.Fatalf("apply without elevation = %d %v", notElevated.StatusCode, notElevatedBody)
	}
	assertInstanceAudit(t, srv, "instance_apply", "reauth_required")

	// Wrong password keeps the elevation closed; the correct one opens it.
	wrong, _ := deploymentDo(t, adminClient, http.MethodPost, base+"/api/panel/session/reauth", csrf, map[string]string{"password": "wrong"})
	if wrong.StatusCode != http.StatusForbidden {
		t.Fatalf("wrong reauth = %d", wrong.StatusCode)
	}
	ok, okBody := deploymentDo(t, adminClient, http.MethodPost, base+"/api/panel/session/reauth", csrf, map[string]string{"password": "admin-pass-123"})
	if ok.StatusCode != http.StatusOK || deploymentData(t, okBody)["elevated"] != true {
		t.Fatalf("reauth = %d %v", ok.StatusCode, okBody)
	}

	// Validation refusals are audited and never reach the host.
	invalid, invalidBody := deploymentDo(t, adminClient, http.MethodPost, base+"/api/panel/instance/apply", csrf, map[string]any{
		"config": map[string]string{"PORT": "0"},
	})
	if invalid.StatusCode != http.StatusBadRequest || invalidBody["code"] != "invalid_instance_config" {
		t.Fatalf("invalid apply = %d %v", invalid.StatusCode, invalidBody)
	}
	assertInstanceAudit(t, srv, "instance_apply", "invalid_instance_config")
	if len(fake.writes) != 0 || len(fake.tlsWrites) != 0 || len(fake.restarts) != 0 {
		t.Fatalf("invalid apply reached host: %v", fake.calls)
	}

	// Successful apply: TLS then config write then restarts, audited without secrets.
	applyResp, applyBody := deploymentDo(t, adminClient, http.MethodPost, base+"/api/panel/instance/apply", csrf, applyPayload)
	if applyResp.StatusCode != http.StatusOK {
		t.Fatalf("apply = %d %v", applyResp.StatusCode, applyBody)
	}
	data := deploymentData(t, applyBody)
	if data["applied"] != true || data["changed"] != true {
		t.Fatalf("apply data = %+v", data)
	}
	if backup, _ := data["backup_path"].(string); backup == "" {
		t.Fatalf("apply data has no backup_path: %+v", data)
	}
	if len(fake.tlsWrites) != 1 || fake.tlsWrites[0].CertPEM != certPEM || fake.tlsWrites[0].KeyPEM != keyPEM {
		t.Fatalf("TLS write = %+v", fake.tlsWrites)
	}
	if len(fake.writes) != 1 || fake.writes[0].Vars["PUBLIC_SERVER_ID"] != "new.example.com" || fake.writes[0].Vars["HTTPS_ENABLED"] != "true" {
		t.Fatalf("config write = %+v", fake.writes)
	}
	if len(fake.restarts) != 2 || fake.restarts[0] != "betterdesk-console" || fake.restarts[1] != "betterdesk-server" {
		t.Fatalf("restarts = %v", fake.restarts)
	}
	steps, _ := data["steps"].([]any)
	if len(steps) != 4 ||
		steps[0].(map[string]any)["step"] != "write_tls" ||
		steps[1].(map[string]any)["step"] != "write_config" ||
		steps[2].(map[string]any)["step"] != "restart" || steps[2].(map[string]any)["service"] != "betterdesk-console" ||
		steps[3].(map[string]any)["step"] != "restart" || steps[3].(map[string]any)["service"] != "betterdesk-server" {
		t.Fatalf("apply steps = %v", steps)
	}
	bodyText, _ := json.Marshal(applyBody)
	for _, forbidden := range []string{"BEGIN CERTIFICATE", "BEGIN PRIVATE KEY", certPEM} {
		if strings.Contains(string(bodyText), forbidden) {
			t.Fatalf("apply response leaked PEM material: %q", forbidden)
		}
	}

	details := assertInstanceAudit(t, srv, "instance_apply", "ok")
	if details["changed_keys"] != "HTTPS_ENABLED,PUBLIC_SERVER_ID" || details["tls_uploaded"] != "true" || details["restarted"] != "betterdesk-console,betterdesk-server" {
		t.Fatalf("ok audit details = %+v", details)
	}
	for key, value := range details {
		if strings.Contains(value, "new.example.com") || strings.Contains(value, "BEGIN ") {
			t.Fatalf("audit detail %s leaked secret/value: %q", key, value)
		}
	}

	// Second apply with the same config values (no TLS upload) is a no-op.
	noChangeResp, noChangeBody := deploymentDo(t, adminClient, http.MethodPost, base+"/api/panel/instance/apply", csrf, map[string]any{
		"config": map[string]string{"PUBLIC_SERVER_ID": "new.example.com", "HTTPS_ENABLED": "true"},
	})
	if noChangeResp.StatusCode != http.StatusOK || deploymentData(t, noChangeBody)["no_changes"] != true {
		t.Fatalf("no-change apply = %d %v", noChangeResp.StatusCode, noChangeBody)
	}
	if len(fake.writes) != 1 || len(fake.tlsWrites) != 1 || len(fake.restarts) != 2 {
		t.Fatalf("no-change apply touched host again: %v", fake.calls)
	}
	assertInstanceAudit(t, srv, "instance_apply", "no_changes")

	// TLS-only upload restarts the service that reads the configured SSL paths.
	fake.values["SSL_CERT_PATH"] = fake.caps.TLSCertPath
	fake.values["SSL_KEY_PATH"] = fake.caps.TLSKeyPath
	newCert, newKey := apiTestTLSPair(t)
	tlsOnly, tlsOnlyBody := deploymentDo(t, adminClient, http.MethodPost, base+"/api/panel/instance/apply", csrf, map[string]any{
		"tls": map[string]string{"cert_pem": newCert, "key_pem": newKey},
	})
	if tlsOnly.StatusCode != http.StatusOK || deploymentData(t, tlsOnlyBody)["applied"] != true {
		t.Fatalf("tls-only apply = %d %v", tlsOnly.StatusCode, tlsOnlyBody)
	}
	if len(fake.restarts) != 3 || fake.restarts[2] != "betterdesk-console" {
		t.Fatalf("tls-only restarts = %v", fake.restarts)
	}
}

func TestInstanceApplyRollbackAndFailureAudit(t *testing.T) {
	srv, fake, base, database := instanceHTTPFixture(t, 20112)
	createConsoleUser(t, database, "inst-admin", "admin-pass-123", "")
	adminClient, csrf := deploymentLogin(t, base, "inst-admin", "admin-pass-123")
	reauth, _ := deploymentDo(t, adminClient, http.MethodPost, base+"/api/panel/session/reauth", csrf, map[string]string{"password": "admin-pass-123"})
	if reauth.StatusCode != http.StatusOK {
		t.Fatalf("reauth = %d", reauth.StatusCode)
	}
	certPEM, keyPEM := apiTestTLSPair(t)

	// Case 1: restart failure rolls the config write back.
	fake.restartErrOn = map[string]error{"betterdesk-server": errors.New("systemctl restart failed")}
	resp, body := deploymentDo(t, adminClient, http.MethodPost, base+"/api/panel/instance/apply", csrf, map[string]any{
		"config": map[string]string{"PUBLIC_SERVER_ID": "restart.example.com"},
	})
	if resp.StatusCode != http.StatusBadGateway || body["code"] != "instance_apply_failed" {
		t.Fatalf("restart failure = %d %v", resp.StatusCode, body)
	}
	data := deploymentData(t, body)
	if data["rolled_back"] != true || data["failed_step"] != "restart:betterdesk-server" {
		t.Fatalf("restart failure data = %+v", data)
	}
	if len(fake.writes) != 1 || len(fake.restores) != 1 || fake.restores[0].Target != "/opt/BetterDeskConsole/.env" || fake.restores[0].BackupPath != "/opt/BetterDeskConsole/.env.bak-fake-1" {
		t.Fatalf("restart rollback calls: writes=%v restores=%+v", fake.writes, fake.restores)
	}
	rollbackSteps, _ := data["rollback_steps"].([]any)
	if len(rollbackSteps) != 1 || rollbackSteps[0].(map[string]any)["step"] != "restore_config" || rollbackSteps[0].(map[string]any)["ok"] != true {
		t.Fatalf("rollback steps = %v", rollbackSteps)
	}
	assertInstanceAudit(t, srv, "instance_apply", "failed")
	assertInstanceAudit(t, srv, "instance_rollback", "ok")

	// Case 2: config write failure rolls back TLS files it had already written.
	fake.restartErrOn = nil
	fake.writeErr = errors.New("disk full")
	fake.tlsCreated = true
	fake.restores = nil
	resp, body = deploymentDo(t, adminClient, http.MethodPost, base+"/api/panel/instance/apply", csrf, map[string]any{
		"config": map[string]string{"PUBLIC_SERVER_ID": "fail.example.com"},
		"tls":    map[string]string{"cert_pem": certPEM, "key_pem": keyPEM},
	})
	if resp.StatusCode != http.StatusBadGateway || body["code"] != "instance_apply_failed" {
		t.Fatalf("write failure = %d %v", resp.StatusCode, body)
	}
	data = deploymentData(t, body)
	if data["rolled_back"] != true || data["failed_step"] != "write_config" {
		t.Fatalf("write failure data = %+v", data)
	}
	if len(fake.restores) != 2 || !fake.restores[0].Remove || fake.restores[0].Target != fake.caps.TLSKeyPath ||
		!fake.restores[1].Remove || fake.restores[1].Target != fake.caps.TLSCertPath {
		t.Fatalf("TLS rollback restores = %+v", fake.restores)
	}
	rollbackSteps, _ = data["rollback_steps"].([]any)
	if len(rollbackSteps) != 2 || rollbackSteps[0].(map[string]any)["step"] != "restore_tls_key" || rollbackSteps[1].(map[string]any)["step"] != "restore_tls_cert" {
		t.Fatalf("TLS rollback steps = %v", rollbackSteps)
	}

	// Case 3: TLS write failure happens before any config write, nothing to roll back.
	fake.writeErr = nil
	fake.tlsErr = errors.New("hostd rejected TLS material")
	fake.restores = nil
	fake.tlsCreated = false
	writesBefore := len(fake.writes)
	resp, body = deploymentDo(t, adminClient, http.MethodPost, base+"/api/panel/instance/apply", csrf, map[string]any{
		"config": map[string]string{"PUBLIC_SERVER_ID": "tlserr.example.com"},
		"tls":    map[string]string{"cert_pem": certPEM, "key_pem": keyPEM},
	})
	if resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("tls failure = %d %v", resp.StatusCode, body)
	}
	data = deploymentData(t, body)
	if data["failed_step"] != "write_tls" || data["rolled_back"] == true {
		t.Fatalf("tls failure data = %+v", data)
	}
	if len(fake.writes) != writesBefore || len(fake.restores) != 0 {
		t.Fatalf("tls failure touched config: writes=%d restores=%d", len(fake.writes), len(fake.restores))
	}

	// Case 4: restart=false applies config without restarting and audits the pending flag.
	fake.tlsErr = nil
	fake.restartErrOn = nil
	fake.restarts = nil
	resp, body = deploymentDo(t, adminClient, http.MethodPost, base+"/api/panel/instance/apply", csrf, map[string]any{
		"config":  map[string]string{"PUBLIC_SERVER_ID": "pending.example.com"},
		"restart": false,
	})
	if resp.StatusCode != http.StatusOK || deploymentData(t, body)["applied"] != true {
		t.Fatalf("restart=false apply = %d %v", resp.StatusCode, body)
	}
	if len(fake.restarts) != 0 {
		t.Fatalf("restart=false still restarted: %v", fake.restarts)
	}
	pending := false
	for _, event := range srv.auditLog.RecentByAction(audit.ActionHostOperation, 100) {
		if event.Details["action"] == "instance_apply" && event.Details["restart_pending"] == "true" {
			pending = true
		}
	}
	if !pending {
		t.Fatal("restart_pending flag missing from apply audit")
	}
}
