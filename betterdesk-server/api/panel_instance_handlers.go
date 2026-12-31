package api

// Managed-instance backend (Deployment Center P9).
//
// Capabilities, dry-run plan and apply for a bare-metal BetterDesk instance.
// The panel never touches server files directly: every write, backup, restore
// and service restart goes through the root hostd allow-list (hostexec
// InstanceManager). The container environment is reported as "docker" here;
// the Docker adapter that consumes those capabilities is P10.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/unitronix/betterdesk-server/auth"
	"github.com/unitronix/betterdesk-server/hostexec"
	"github.com/unitronix/betterdesk-server/internal/hostops"
	"github.com/unitronix/betterdesk-server/routereg"
)

const maxInstanceRequestBytes = 64 << 10

// Operations reported by the capabilities endpoint.
const (
	instanceOpReadConfig  = "read_config"
	instanceOpWriteConfig = "write_config"
	instanceOpWriteTLS    = "write_tls"
	instanceOpRestore     = "restore"
	instanceOpRestart     = "restart"
	instanceOpPull        = "pull"
)

var instanceOperations = []string{
	instanceOpReadConfig, instanceOpWriteConfig, instanceOpWriteTLS, instanceOpRestore, instanceOpRestart, instanceOpPull,
}

func (s *Server) registerInstanceRoutes(rs *routereg.Set) {
	guard := func(handler http.HandlerFunc) http.HandlerFunc {
		return s.requireRole(auth.RoleAdmin, s.requirePermission(auth.PermServerConfig, handler))
	}
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "GET /api/panel/instance/capabilities", "perm:server.config + role:admin", guard(s.handlePanelInstanceCapabilities))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "POST /api/panel/instance/plan", "perm:server.config + role:admin", guard(s.handlePanelInstancePlan))
	rs.Add(routereg.ClassPanel, routereg.AudOperator, "POST /api/panel/instance/apply", "perm:server.config + role:admin", guard(s.handlePanelInstanceApply))
}

type instanceKeySchemaView struct {
	Key        string `json:"key"`
	Kind       string `json:"kind"`
	AllowEmpty bool   `json:"allow_empty,omitempty"`
	MaxLength  int    `json:"max_length,omitempty"`
}

type instanceCapabilitiesConfigView struct {
	Path   string                  `json:"path,omitempty"`
	Paths  []string                `json:"paths"`
	Exists bool                    `json:"exists"`
	Values map[string]string       `json:"values"`
	Schema []instanceKeySchemaView `json:"schema"`
}

type instanceCapabilitiesTLSView struct {
	Enabled           bool   `json:"enabled"`
	CertPath          string `json:"cert_path,omitempty"`
	KeyPath           string `json:"key_path,omitempty"`
	SupportsPEMUpload bool   `json:"supports_pem_upload"`
}

type instanceDockerView struct {
	HotSettings    bool   `json:"hot_settings"`
	RestartChannel bool   `json:"restart_channel"`
	ComposeCommand string `json:"compose_command"`
	RestartCommand string `json:"restart_command"`
	HotSettingsURL string `json:"hot_settings_url,omitempty"`
}

type instanceCapabilitiesResponse struct {
	Environment      string                         `json:"environment"`
	Operations       map[string]bool                `json:"operations"`
	Reasons          map[string]string              `json:"reasons"`
	Services         []string                       `json:"services"`
	RestartSupported bool                           `json:"restart_supported"`
	Config           instanceCapabilitiesConfigView `json:"config"`
	TLS              instanceCapabilitiesTLSView    `json:"tls"`
	Docker           *instanceDockerView            `json:"docker,omitempty"`
}

func instanceSchemaViews() []instanceKeySchemaView {
	keys := hostops.InstanceConfigKeys()
	out := make([]instanceKeySchemaView, 0, len(keys))
	for _, key := range keys {
		spec := hostops.InstanceConfigSchema[key]
		out = append(out, instanceKeySchemaView{
			Key:        key,
			Kind:       string(spec.Kind),
			AllowEmpty: spec.AllowEmpty,
			MaxLength:  spec.MaxLength,
		})
	}
	return out
}

// managedInstanceEnvironment reports which adapter the instance runs under:
// containers never get hostd file operations.
func (s *Server) managedInstanceEnvironment() string {
	if hostexec.InContainer() || s.updaterImageBased() {
		return "docker"
	}
	return "baremetal"
}

func instanceUnavailableCapabilities(env string, reason string) instanceCapabilitiesResponse {
	ops := make(map[string]bool, len(instanceOperations))
	reasons := make(map[string]string, len(instanceOperations))
	for _, op := range instanceOperations {
		ops[op] = false
		reasons[op] = reason
	}
	return instanceCapabilitiesResponse{
		Environment: env,
		Operations:  ops,
		Reasons:     reasons,
		Services:    []string{},
		Config: instanceCapabilitiesConfigView{
			Paths:  []string{},
			Values: map[string]string{},
			Schema: instanceSchemaViews(),
		},
	}
}

// handlePanelInstanceCapabilities reports the environment, available managed
// operations, the allow-listed config schema with current values and the TLS
// paths, with a reason for every unavailable operation.
// GET /api/panel/instance/capabilities
func (s *Server) handlePanelInstanceCapabilities(w http.ResponseWriter, r *http.Request) {
	env := s.managedInstanceEnvironment()
	if env == "docker" {
		writeJSON(w, http.StatusOK, map[string]any{"success": true, "data": s.dockerInstanceCapabilities()})
		return
	}

	runner, err := s.hostRunner()
	if err != nil {
		out := instanceUnavailableCapabilities(env, hostErrorCode(err))
		writeJSON(w, http.StatusOK, map[string]any{"success": true, "data": out})
		return
	}
	im, ok := runner.(hostexec.InstanceManager)
	if !ok {
		out := instanceUnavailableCapabilities(env, "instance_not_supported")
		writeJSON(w, http.StatusOK, map[string]any{"success": true, "data": out})
		return
	}
	ctx := r.Context()
	caps, err := im.InstanceCapabilities(ctx)
	if err != nil {
		reason := hostErrorCode(err)
		if errors.Is(err, hostexec.ErrInstanceNotConfigured) {
			reason = "instance_not_configured"
		}
		out := instanceUnavailableCapabilities(env, reason)
		writeJSON(w, http.StatusOK, map[string]any{"success": true, "data": out})
		return
	}

	out := instanceUnavailableCapabilities(env, "unavailable")
	out.Reasons = map[string]string{}
	out.Services = append([]string{}, caps.Services...)
	sort.Strings(out.Services)
	out.RestartSupported = len(out.Services) > 0
	if out.RestartSupported {
		out.Operations[instanceOpRestart] = true
		delete(out.Reasons, instanceOpRestart)
	}

	if len(caps.ConfigPaths) > 0 {
		out.Config.Paths = append([]string{}, caps.ConfigPaths...)
		out.Config.Path = caps.ConfigPaths[0]
		read, err := im.InstanceReadConfig(ctx, caps.ConfigPaths[0])
		if err != nil {
			for _, op := range []string{instanceOpReadConfig, instanceOpWriteConfig, instanceOpRestore} {
				out.Reasons[op] = "config_unreadable"
			}
		} else {
			out.Config.Exists = read.Exists
			if read.Values != nil {
				out.Config.Values = read.Values
			}
			if read.Path != "" {
				out.Config.Path = read.Path
			}
			for _, op := range []string{instanceOpReadConfig, instanceOpWriteConfig, instanceOpRestore} {
				out.Operations[op] = true
				delete(out.Reasons, op)
			}
			if !read.Exists {
				// Writing requires the configured file to exist (fail closed);
				// keep write/restore advertised as unavailable with a reason.
				for _, op := range []string{instanceOpWriteConfig, instanceOpRestore} {
					out.Operations[op] = false
					out.Reasons[op] = "config_missing"
				}
			}
		}
	} else {
		for _, op := range []string{instanceOpReadConfig, instanceOpWriteConfig, instanceOpRestore} {
			out.Reasons[op] = "instance_not_configured"
		}
	}

	if caps.TLSCertPath != "" && caps.TLSKeyPath != "" {
		out.TLS.CertPath = caps.TLSCertPath
		out.TLS.KeyPath = caps.TLSKeyPath
		out.TLS.SupportsPEMUpload = true
		out.Operations[instanceOpWriteTLS] = true
		delete(out.Reasons, instanceOpWriteTLS)
		if out.Operations[instanceOpRestore] || len(caps.ConfigPaths) == 0 {
			out.Operations[instanceOpRestore] = true
			delete(out.Reasons, instanceOpRestore)
		}
	}
	out.TLS.Enabled = out.Config.Values["HTTPS_ENABLED"] == "true"
	writeJSON(w, http.StatusOK, map[string]any{"success": true, "data": out})
}

type panelInstanceTLSRequest struct {
	CertPEM string `json:"cert_pem"`
	KeyPEM  string `json:"key_pem"`
}

type panelInstanceRequest struct {
	Config   map[string]string        `json:"config"`
	TLS      *panelInstanceTLSRequest `json:"tls,omitempty"`
	Services []string                 `json:"services,omitempty"`
	Restart  *bool                    `json:"restart,omitempty"`
	Pull     bool                     `json:"pull,omitempty"`
}

type instanceConfigDiff struct {
	Key string `json:"key"`
	Old string `json:"old"`
	New string `json:"new"`
}

type instanceTLSPlanView struct {
	Action         string `json:"action"`
	CertPath       string `json:"cert_path"`
	KeyPath        string `json:"key_path"`
	CertBackupPath string `json:"cert_backup_path,omitempty"`
	KeyBackupPath  string `json:"key_backup_path,omitempty"`
}

type instancePlanDiff struct {
	Config []instanceConfigDiff `json:"config"`
	TLS    *instanceTLSPlanView `json:"tls,omitempty"`
}

type instanceWarning struct {
	Code     string   `json:"code"`
	Severity string   `json:"severity"`
	Message  string   `json:"message"`
	Keys     []string `json:"keys,omitempty"`
}

type instancePlanView struct {
	Environment      string            `json:"environment"`
	ConfigPath       string            `json:"config_path"`
	BackupPath       string            `json:"backup_path,omitempty"`
	Diff             instancePlanDiff  `json:"diff"`
	Warnings         []instanceWarning `json:"warnings"`
	RequiredRestarts []string          `json:"required_restarts"`
	Restart          bool              `json:"restart"`
	NoChanges        bool              `json:"no_changes"`
	Steps            []string          `json:"steps"`
	RestartRequired  bool              `json:"restart_required,omitempty"`
	ComposeCommand   string            `json:"compose_command,omitempty"`
	RestartCommand   string            `json:"restart_command,omitempty"`
}

// instanceProblem is one structured refusal from plan/apply validation.
type instanceProblem struct {
	status  int
	code    string
	message string
	hostErr error
}

type instancePlanBundle struct {
	view       *instancePlanView
	im         hostexec.InstanceManager
	runner     hostexec.Runner
	configPath string
	changes    map[string]string
	changeKeys []string
	tlsReq     *hostops.InstanceTLSRequest
	services   []string
	restart    bool
	request    *panelInstanceRequest
}

func decodePanelInstanceRequest(w http.ResponseWriter, r *http.Request) (*panelInstanceRequest, *instanceProblem) {
	defer r.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxInstanceRequestBytes+1))
	if err != nil {
		return nil, &instanceProblem{status: http.StatusBadRequest, code: "invalid_request", message: "Could not read request body"}
	}
	if len(raw) > maxInstanceRequestBytes {
		return nil, &instanceProblem{status: http.StatusRequestEntityTooLarge, code: "payload_too_large", message: "Request body is too large"}
	}
	req := &panelInstanceRequest{}
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil, &instanceProblem{status: http.StatusBadRequest, code: "invalid_request", message: "Request body is required"}
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(req); err != nil {
		return nil, &instanceProblem{status: http.StatusBadRequest, code: "invalid_request", message: "Invalid JSON request: " + err.Error()}
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return nil, &instanceProblem{status: http.StatusBadRequest, code: "invalid_request", message: "Unexpected trailing JSON data"}
	}
	return req, nil
}

func instanceKeyServices(key string) []string {
	switch key {
	case "PUBLIC_SERVER_ID", "PUBLIC_RELAY_SERVER", "PUBLIC_API_URL",
		"SIGNAL_PORT", "RELAY_PORT", "API_PORT", "GO_API_PORT", "CLIENT_API_PORT",
		"TLS_CERT", "TLS_KEY", "BILLING_TIMEZONE", "TZ":
		return []string{"betterdesk-server"}
	case "PORT", "HTTPS_PORT", "HTTPS_ENABLED", "HTTP_REDIRECT_HTTPS",
		"SSL_CERT_PATH", "SSL_KEY_PATH", "PANEL_PUBLIC_HOST", "PANEL_PUBLIC_URL":
		return []string{"betterdesk-console"}
	default:
		return nil
	}
}

func instanceContains(list []string, value string) bool {
	for _, item := range list {
		if item == value {
			return true
		}
	}
	return false
}

// instanceBuildChangeWarnings turns changed config keys (and an optional TLS
// upload) into the shared impact warnings used by both the bare-metal and
// Docker plans.
func instanceBuildChangeWarnings(changeKeys []string, changes map[string]string, hasTLS bool) []instanceWarning {
	warnings := []instanceWarning{}
	if len(changeKeys) == 0 && !hasTLS {
		return warnings
	}
	var consolePort, apiPort, signalPort, relayPort, addressKeys, tlsKeys []string
	tlsEnabledValue := ""
	for _, key := range changeKeys {
		switch key {
		case "PORT", "HTTPS_PORT":
			consolePort = append(consolePort, key)
		case "API_PORT", "GO_API_PORT", "CLIENT_API_PORT":
			apiPort = append(apiPort, key)
		case "SIGNAL_PORT":
			signalPort = append(signalPort, key)
		case "RELAY_PORT":
			relayPort = append(relayPort, key)
		case "PUBLIC_SERVER_ID", "PUBLIC_RELAY_SERVER", "PUBLIC_API_URL", "PANEL_PUBLIC_HOST", "PANEL_PUBLIC_URL":
			addressKeys = append(addressKeys, key)
		case "HTTPS_ENABLED":
			tlsKeys = append(tlsKeys, key)
			tlsEnabledValue = changes[key]
		case "SSL_CERT_PATH", "SSL_KEY_PATH", "TLS_CERT", "TLS_KEY", "HTTP_REDIRECT_HTTPS":
			tlsKeys = append(tlsKeys, key)
		}
	}
	if len(consolePort) > 0 {
		warnings = append(warnings, instanceWarning{Code: "console_port_change", Severity: "warning", Keys: consolePort,
			Message: "Changing the console port disconnects this panel session; reconnect on the new port and update reverse proxy and firewall rules."})
	}
	if len(apiPort) > 0 {
		warnings = append(warnings, instanceWarning{Code: "api_port_change", Severity: "warning", Keys: apiPort,
			Message: "Clients and the console reach the API on this port; update reverse proxy, DNS, firewall and client configuration."})
	}
	if len(signalPort) > 0 {
		warnings = append(warnings, instanceWarning{Code: "signal_port_change", Severity: "warning", Keys: signalPort,
			Message: "RustDesk clients must use the new signal port; update client configuration and firewall rules."})
	}
	if len(relayPort) > 0 {
		warnings = append(warnings, instanceWarning{Code: "relay_port_change", Severity: "warning", Keys: relayPort,
			Message: "RustDesk clients must use the new relay port; update client configuration and firewall rules."})
	}
	if len(addressKeys) > 0 {
		warnings = append(warnings, instanceWarning{Code: "public_address_change", Severity: "warning", Keys: addressKeys,
			Message: "Changing the advertised address or URL requires matching DNS and TLS certificates and reconfiguring existing clients."})
	}
	if len(tlsKeys) > 0 || hasTLS {
		message := "TLS settings change: restart the affected services; existing clients must trust the certificate for the new address."
		if hasTLS || tlsEnabledValue == "true" {
			message = "Enabling or replacing TLS requires a certificate for the public address and clients that trust it; the affected services restart after apply."
		}
		if tlsEnabledValue == "false" {
			message = "Disabling TLS downgrades panel and API traffic to plaintext; the affected services restart after apply."
		}
		keyList := tlsKeys
		if hasTLS && len(keyList) == 0 {
			keyList = []string{"tls"}
		}
		warnings = append(warnings, instanceWarning{Code: "tls_change", Severity: "warning", Keys: keyList, Message: message})
	}
	return warnings
}

// buildInstancePlan validates the request, reads the current allow-listed
// config from the daemon and computes the dry-run diff, warnings and restart
// requirements. Both plan and apply call it: apply re-validates the plan
// against the live host state before writing anything.
func (s *Server) buildInstancePlan(ctx context.Context, req *panelInstanceRequest) (*instancePlanBundle, *instanceProblem) {
	env := s.managedInstanceEnvironment()
	if env == "docker" {
		bundle, problem := s.buildDockerInstancePlan(ctx, req)
		if problem != nil {
			return nil, problem
		}
		return &instancePlanBundle{view: bundle.view}, nil
	}
	if len(req.Config) > hostops.MaxInstanceConfigKeys {
		return nil, &instanceProblem{
			status: http.StatusBadRequest, code: "invalid_instance_config",
			message: "Too many config keys in one request",
		}
	}
	configKeys := make([]string, 0, len(req.Config))
	for key := range req.Config {
		configKeys = append(configKeys, key)
	}
	sort.Strings(configKeys)
	for _, key := range configKeys {
		if err := hostops.ValidateInstanceConfigValue(key, req.Config[key]); err != nil {
			return nil, &instanceProblem{status: http.StatusBadRequest, code: "invalid_instance_config", message: err.Error()}
		}
	}

	explicitServices := []string{}
	seenService := map[string]bool{}
	for _, raw := range req.Services {
		svc := strings.TrimSpace(raw)
		if svc == "" || seenService[svc] {
			continue
		}
		if !hostops.RestartableServices[svc] {
			return nil, &instanceProblem{status: http.StatusBadRequest, code: "service_not_allowlisted", message: "Service is not allowlisted: " + svc}
		}
		seenService[svc] = true
		explicitServices = append(explicitServices, svc)
	}
	sort.Strings(explicitServices)

	var tlsPayload *panelInstanceTLSRequest
	if req.TLS != nil {
		if req.TLS.CertPEM == "" && req.TLS.KeyPEM == "" {
			tlsPayload = nil
		} else if req.TLS.CertPEM == "" || req.TLS.KeyPEM == "" {
			return nil, &instanceProblem{status: http.StatusBadRequest, code: "invalid_tls_material", message: "Certificate and private key PEM are both required"}
		} else if err := hostops.ValidateTLSKeyPair([]byte(req.TLS.CertPEM), []byte(req.TLS.KeyPEM)); err != nil {
			return nil, &instanceProblem{status: http.StatusBadRequest, code: "invalid_tls_material", message: err.Error()}
		} else {
			tlsPayload = req.TLS
		}
	}

	runner, err := s.hostRunner()
	if err != nil {
		return nil, &instanceProblem{code: hostErrorCode(err), hostErr: err}
	}
	im, ok := runner.(hostexec.InstanceManager)
	if !ok {
		return nil, &instanceProblem{
			status: http.StatusServiceUnavailable, code: "instance_not_supported",
			message: "Managed-instance operations require the root host daemon (HOST_UPDATE_MODE=hostd).",
		}
	}
	caps, err := im.InstanceCapabilities(ctx)
	if err != nil {
		if errors.Is(err, hostexec.ErrInstanceNotConfigured) {
			return nil, &instanceProblem{status: http.StatusServiceUnavailable, code: "instance_not_configured", message: err.Error()}
		}
		return nil, &instanceProblem{code: hostErrorCode(err), hostErr: err}
	}
	if len(caps.ConfigPaths) == 0 {
		return nil, &instanceProblem{
			status: http.StatusServiceUnavailable, code: "instance_config_unavailable",
			message: "No managed config file is configured on the host daemon.",
		}
	}

	configPath := caps.ConfigPaths[0]
	read, err := im.InstanceReadConfig(ctx, configPath)
	if err != nil {
		if errors.Is(err, hostexec.ErrInstanceNotConfigured) {
			return nil, &instanceProblem{status: http.StatusServiceUnavailable, code: "instance_not_configured", message: err.Error()}
		}
		return nil, &instanceProblem{code: hostErrorCode(err), hostErr: err}
	}
	if !read.Exists {
		return nil, &instanceProblem{status: http.StatusConflict, code: "config_missing", message: "The managed config file does not exist on the host."}
	}
	if read.Path != "" {
		configPath = read.Path
	}
	current := read.Values
	if current == nil {
		current = map[string]string{}
	}

	// Env TLS path keys may only name the daemon's managed TLS pair.
	for _, key := range configKeys {
		value := req.Config[key]
		switch {
		case hostops.IsInstanceTLSCertKey(key):
			if caps.TLSCertPath == "" || value != caps.TLSCertPath {
				return nil, &instanceProblem{status: http.StatusBadRequest, code: "invalid_instance_config", message: "value for " + key + " must match the managed TLS certificate path"}
			}
		case hostops.IsInstanceTLSKeyKey(key):
			if caps.TLSKeyPath == "" || value != caps.TLSKeyPath {
				return nil, &instanceProblem{status: http.StatusBadRequest, code: "invalid_instance_config", message: "value for " + key + " must match the managed TLS key path"}
			}
		}
	}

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

	mergedValue := func(keys ...string) string {
		for _, key := range keys {
			if value, ok := req.Config[key]; ok {
				return value
			}
			if value, ok := current[key]; ok && value != "" {
				return value
			}
		}
		return ""
	}

	var tlsReq *hostops.InstanceTLSRequest
	var tlsView *instanceTLSPlanView
	if tlsPayload != nil {
		certPath := mergedValue("SSL_CERT_PATH", "TLS_CERT")
		keyPath := mergedValue("SSL_KEY_PATH", "TLS_KEY")
		if certPath == "" {
			certPath = caps.TLSCertPath
		}
		if keyPath == "" {
			keyPath = caps.TLSKeyPath
		}
		if certPath == "" || keyPath == "" {
			return nil, &instanceProblem{status: http.StatusConflict, code: "tls_not_configured", message: "Managed TLS certificate/key paths are not configured on the host."}
		}
		if certPath != caps.TLSCertPath || keyPath != caps.TLSKeyPath {
			return nil, &instanceProblem{status: http.StatusBadRequest, code: "tls_path_mismatch", message: "TLS certificate/key paths must match the paths configured on the host daemon."}
		}
		now := time.Now() // plan predicts the backup sibling; apply reports the actual one
		tlsReq = &hostops.InstanceTLSRequest{CertPath: certPath, KeyPath: keyPath, CertPEM: tlsPayload.CertPEM, KeyPEM: tlsPayload.KeyPEM}
		tlsView = &instanceTLSPlanView{
			Action:         "write",
			CertPath:       certPath,
			KeyPath:        keyPath,
			CertBackupPath: hostops.InstanceBackupPath(certPath, now),
			KeyBackupPath:  hostops.InstanceBackupPath(keyPath, now),
		}
	}

	restart := true
	if req.Restart != nil {
		restart = *req.Restart
	}

	required := map[string]bool{}
	if len(explicitServices) > 0 {
		for _, svc := range explicitServices {
			if !instanceContains(caps.Services, svc) {
				return nil, &instanceProblem{status: http.StatusBadRequest, code: "service_not_allowlisted", message: "Service is not allowed by the host daemon: " + svc}
			}
			required[svc] = true
		}
	} else {
		for _, key := range changeKeys {
			for _, svc := range instanceKeyServices(key) {
				if instanceContains(caps.Services, svc) {
					required[svc] = true
				}
			}
		}
		if tlsReq != nil {
			added := false
			if mergedValue("SSL_CERT_PATH", "SSL_KEY_PATH") != "" {
				if instanceContains(caps.Services, "betterdesk-console") {
					required["betterdesk-console"] = true
				}
				added = true
			}
			if mergedValue("TLS_CERT", "TLS_KEY") != "" {
				if instanceContains(caps.Services, "betterdesk-server") {
					required["betterdesk-server"] = true
				}
				added = true
			}
			if !added {
				for _, svc := range caps.Services {
					required[svc] = true
				}
			}
		}
	}
	services := make([]string, 0, len(required))
	for svc := range required {
		services = append(services, svc)
	}
	sort.Strings(services)

	warnings := instanceBuildChangeWarnings(changeKeys, changes, tlsReq != nil)
	if len(services) > 0 && restart {
		warnings = append(warnings, instanceWarning{Code: "restart_required", Severity: "info",
			Message: "Applying restarts " + strings.Join(services, ", ") + "; active remote sessions may disconnect briefly."})
	} else if len(services) > 0 && !restart {
		warnings = append(warnings, instanceWarning{Code: "restart_pending", Severity: "warning",
			Message: "Changes require a restart of " + strings.Join(services, ", ") + " to take effect; restart was not requested."})
	}

	steps := []string{}
	if tlsReq != nil {
		steps = append(steps, "write_tls")
	}
	if len(changes) > 0 {
		steps = append(steps, "write_config")
	}
	if restart && len(services) > 0 {
		steps = append(steps, "restart")
	}
	noChanges := len(changes) == 0 && tlsReq == nil && len(services) == 0

	view := &instancePlanView{
		Environment: env,
		ConfigPath:  configPath,
		Diff:        instancePlanDiff{Config: diff, TLS: tlsView},
		Warnings:    warnings,
		// RequiredRestarts always names what needs a restart for the change,
		// even when the caller asked not to restart yet.
		RequiredRestarts: services,
		Restart:          restart,
		NoChanges:        noChanges,
		Steps:            steps,
	}
	if len(changes) > 0 {
		view.BackupPath = hostops.InstanceBackupPath(configPath, time.Now())
	}
	return &instancePlanBundle{
		view:       view,
		im:         im,
		runner:     runner,
		configPath: configPath,
		changes:    changes,
		changeKeys: changeKeys,
		tlsReq:     tlsReq,
		services:   services,
		restart:    restart,
		request:    req,
	}, nil
}

// handlePanelInstancePlan is the side-effect-free dry run: it reports the
// environment, diff old -> new, warnings/impact, required restarts and the
// planned backup path without writing anything.
// POST /api/panel/instance/plan
func (s *Server) handlePanelInstancePlan(w http.ResponseWriter, r *http.Request) {
	req, problem := decodePanelInstanceRequest(w, r)
	if problem != nil {
		writeInstanceProblem(w, problem)
		return
	}
	bundle, problem := s.buildInstancePlan(r.Context(), req)
	if problem != nil {
		writeInstanceProblem(w, problem)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"success": true, "data": bundle.view})
}

func writeInstanceProblem(w http.ResponseWriter, problem *instanceProblem) {
	if problem.hostErr != nil {
		writeHostError(w, problem.hostErr)
		return
	}
	status := problem.status
	if status == 0 {
		status = http.StatusBadRequest
	}
	writeJSON(w, status, map[string]any{
		"success": false,
		"code":    problem.code,
		"error":   problem.message,
	})
}

type instanceApplyStep struct {
	Step       string `json:"step"`
	OK         bool   `json:"ok"`
	Path       string `json:"path,omitempty"`
	BackupPath string `json:"backup_path,omitempty"`
	Created    bool   `json:"created,omitempty"`
	Service    string `json:"service,omitempty"`
	Removed    bool   `json:"removed,omitempty"`
	Error      string `json:"error,omitempty"`
}

type instanceApplyTLSResult struct {
	CertPath       string `json:"cert_path"`
	KeyPath        string `json:"key_path"`
	CertBackupPath string `json:"cert_backup_path,omitempty"`
	KeyBackupPath  string `json:"key_backup_path,omitempty"`
	CertCreated    bool   `json:"cert_created,omitempty"`
	KeyCreated     bool   `json:"key_created,omitempty"`
}

type instanceApplyData struct {
	Applied          bool                    `json:"applied"`
	Changed          bool                    `json:"changed"`
	NoChanges        bool                    `json:"no_changes"`
	Environment      string                  `json:"environment"`
	ConfigPath       string                  `json:"config_path,omitempty"`
	BackupPath       string                  `json:"backup_path,omitempty"`
	Diff             instancePlanDiff        `json:"diff"`
	Warnings         []instanceWarning       `json:"warnings"`
	RequiredRestarts []string                `json:"required_restarts"`
	Restarted        []string                `json:"restarted,omitempty"`
	TLS              *instanceApplyTLSResult `json:"tls,omitempty"`
	Steps            []instanceApplyStep     `json:"steps"`
	RolledBack       bool                    `json:"rolled_back,omitempty"`
	RollbackSteps    []instanceApplyStep     `json:"rollback_steps,omitempty"`
	FailedStep       string                  `json:"failed_step,omitempty"`
	Error            string                  `json:"error,omitempty"`
	RestartRequired  bool                    `json:"restart_required,omitempty"`
	ComposeCommand   string                  `json:"compose_command,omitempty"`
	RestartCommand   string                  `json:"restart_command,omitempty"`
	Pulled           bool                    `json:"pulled,omitempty"`
}

// handlePanelInstanceApply re-validates the plan, writes TLS/config through
// the hostd allow-list with timestamped backups, restarts the required
// services and rolls every write back when a later step fails. Apply requires
// session elevation and every outcome is audited as ActionHostOperation.
// POST /api/panel/instance/apply
func (s *Server) handlePanelInstanceApply(w http.ResponseWriter, r *http.Request) {
	if !s.requestElevated(r) {
		s.auditHostOperation(r, "instance_apply", map[string]string{"result": "reauth_required"})
		writeReauthRequired(w)
		return
	}
	req, problem := decodePanelInstanceRequest(w, r)
	if problem != nil {
		s.auditHostOperation(r, "instance_apply", map[string]string{"result": problem.code, "error": problem.message})
		writeInstanceProblem(w, problem)
		return
	}
	ctx := r.Context()
	if s.managedInstanceEnvironment() == "docker" {
		s.handleDockerInstanceApply(w, r, req)
		return
	}
	bundle, problem := s.buildInstancePlan(ctx, req)
	if problem != nil {
		audit := map[string]string{"result": problem.code}
		if problem.message != "" {
			audit["error"] = problem.message
		}
		if problem.code == "" {
			audit["result"] = hostErrorCode(problem.hostErr)
		}
		s.auditHostOperation(r, "instance_apply", audit)
		writeInstanceProblem(w, problem)
		return
	}
	plan := bundle.view
	data := instanceApplyData{
		NoChanges:        plan.NoChanges,
		Environment:      plan.Environment,
		ConfigPath:       bundle.configPath,
		Diff:             plan.Diff,
		Warnings:         plan.Warnings,
		RequiredRestarts: plan.RequiredRestarts,
		Steps:            []instanceApplyStep{},
		RollbackSteps:    []instanceApplyStep{},
	}
	if plan.NoChanges {
		s.auditHostOperation(r, "instance_apply", map[string]string{"result": "no_changes", "config_path": bundle.configPath})
		writeJSON(w, http.StatusOK, map[string]any{"success": true, "data": data})
		return
	}

	var tlsWritten *instanceApplyTLSResult
	var configBackup string
	var configChanged bool

	rollback := func(failedStep string, cause error, doneSteps []instanceApplyStep) (bool, []instanceApplyStep) {
		rollbackSteps := []instanceApplyStep{}
		allOK := true
		// Reverse order: the config was written after the TLS files.
		if configChanged && configBackup != "" {
			res, err := bundle.im.InstanceRestore(ctx, hostops.InstanceRestore{Target: bundle.configPath, BackupPath: configBackup})
			step := instanceApplyStep{Step: "restore_config", Path: bundle.configPath, BackupPath: configBackup}
			if err != nil {
				step.Error = err.Error()
				allOK = false
			} else {
				step.OK = true
				step.BackupPath = res.RestoredFrom
			}
			rollbackSteps = append(rollbackSteps, step)
		} else if configChanged && configBackup == "" {
			res, err := bundle.im.InstanceRestore(ctx, hostops.InstanceRestore{Target: bundle.configPath, Remove: true})
			step := instanceApplyStep{Step: "remove_config", Path: bundle.configPath}
			if err != nil {
				step.Error = err.Error()
				allOK = false
			} else {
				step.OK = true
				step.Removed = res.Removed
			}
			rollbackSteps = append(rollbackSteps, step)
		}
		if tlsWritten != nil {
			for _, target := range []struct {
				name   string
				path   string
				backup string
				create bool
			}{
				{"restore_tls_key", tlsWritten.KeyPath, tlsWritten.KeyBackupPath, tlsWritten.KeyCreated},
				{"restore_tls_cert", tlsWritten.CertPath, tlsWritten.CertBackupPath, tlsWritten.CertCreated},
			} {
				if target.path == "" {
					continue
				}
				req := hostops.InstanceRestore{Target: target.path}
				if target.create || target.backup == "" {
					req.Remove = true
				} else {
					req.BackupPath = target.backup
				}
				res, err := bundle.im.InstanceRestore(ctx, req)
				step := instanceApplyStep{Step: target.name, Path: target.path}
				if req.Remove {
					step.Removed = true
				} else {
					step.BackupPath = req.BackupPath
				}
				if err != nil {
					step.Error = err.Error()
					allOK = false
				} else {
					step.OK = true
					if res.RestoredFrom != "" {
						step.BackupPath = res.RestoredFrom
					}
				}
				rollbackSteps = append(rollbackSteps, step)
			}
		}
		audit := map[string]string{
			"result":      "failed",
			"failed_step": failedStep,
			"error":       cause.Error(),
			"rolled_back": boolString(allOK && len(rollbackSteps) > 0),
		}
		s.auditHostOperation(r, "instance_apply", audit)
		if len(rollbackSteps) > 0 {
			rollbackResult := "failed"
			if allOK {
				rollbackResult = "ok"
			}
			s.auditHostOperation(r, "instance_rollback", map[string]string{
				"result": rollbackResult, "failed_step": failedStep, "steps": strings.Join(rollbackStepNames(rollbackSteps), ","),
			})
		}
		data.Applied = false
		data.Changed = configChanged || tlsWritten != nil
		data.Steps = doneSteps
		data.RollbackSteps = rollbackSteps
		data.RolledBack = allOK && len(rollbackSteps) > 0
		data.FailedStep = failedStep
		data.Error = cause.Error()
		status := http.StatusBadGateway
		if errors.Is(cause, hostexec.ErrUnavailable) || errors.Is(cause, hostexec.ErrModeOff) ||
			errors.Is(cause, hostexec.ErrNotApplicable) || errors.Is(cause, hostexec.ErrStaleBroker) ||
			errors.Is(cause, hostexec.ErrInstanceNotConfigured) {
			status = http.StatusServiceUnavailable
		}
		writeJSON(w, status, map[string]any{"success": false, "code": "instance_apply_failed", "data": data, "error": cause.Error()})
		return allOK, rollbackSteps
	}

	steps := []instanceApplyStep{}

	// Step 1: uploaded TLS material, before any .env switch points at it.
	if bundle.tlsReq != nil {
		res, err := bundle.im.InstanceWriteTLS(ctx, *bundle.tlsReq)
		if err != nil {
			failed := instanceApplyStep{Step: "write_tls", OK: false, Path: bundle.tlsReq.CertPath, Error: err.Error()}
			steps = append(steps, failed)
			rollback("write_tls", err, steps)
			return
		}
		tlsWritten = &instanceApplyTLSResult{
			CertPath: res.CertPath, KeyPath: res.KeyPath,
			CertBackupPath: res.CertBackupPath, KeyBackupPath: res.KeyBackupPath,
			CertCreated: res.CertCreated, KeyCreated: res.KeyCreated,
		}
		data.TLS = tlsWritten
		steps = append(steps, instanceApplyStep{Step: "write_tls", OK: true, Path: res.CertPath, BackupPath: res.CertBackupPath})
	}

	// Step 2: allow-listed config keys, atomic write with timestamped backup.
	if len(bundle.changes) > 0 {
		res, err := bundle.im.InstanceWriteConfig(ctx, bundle.configPath, bundle.changes)
		if err != nil {
			steps = append(steps, instanceApplyStep{Step: "write_config", OK: false, Path: bundle.configPath, Error: err.Error()})
			rollback("write_config", err, steps)
			return
		}
		configChanged = res.Changed
		configBackup = res.BackupPath
		data.BackupPath = res.BackupPath
		steps = append(steps, instanceApplyStep{Step: "write_config", OK: true, Path: bundle.configPath, BackupPath: res.BackupPath})
	}

	// Step 3: restart allow-listed services in a deterministic order.
	restarted := []string{}
	if bundle.restart {
		for _, service := range bundle.services {
			if err := bundle.runner.Restart(ctx, service); err != nil {
				steps = append(steps, instanceApplyStep{Step: "restart", OK: false, Service: service, Error: err.Error()})
				rollback("restart:"+service, err, steps)
				return
			}
			restarted = append(restarted, service)
			steps = append(steps, instanceApplyStep{Step: "restart", OK: true, Service: service})
		}
	}

	data.Applied = true
	data.Changed = configChanged || tlsWritten != nil
	data.Restarted = restarted
	data.Steps = steps

	audit := map[string]string{
		"result":       "ok",
		"config_path":  bundle.configPath,
		"changed_keys": strings.Join(bundle.changeKeys, ","),
		"tls_uploaded": boolString(tlsWritten != nil),
		"restarted":    strings.Join(restarted, ","),
	}
	if configBackup != "" {
		audit["backup_path"] = configBackup
	}
	if len(restarted) == 0 && len(bundle.changeKeys) > 0 && !bundle.restart {
		audit["restart_pending"] = "true"
	}
	s.auditHostOperation(r, "instance_apply", audit)
	writeJSON(w, http.StatusOK, map[string]any{"success": true, "data": data})
}

func rollbackStepNames(steps []instanceApplyStep) []string {
	names := make([]string, 0, len(steps))
	for _, step := range steps {
		name := step.Step
		if !step.OK {
			name += ":failed"
		}
		names = append(names, name)
	}
	return names
}
