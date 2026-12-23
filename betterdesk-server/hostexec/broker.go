package hostexec

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/unitronix/betterdesk-server/internal/hostops"
)

// Runner is the panel-facing surface of privileged host operations. Only
// methods an implemented stage actually uses appear here.
type Runner interface {
	// Availability probes the broker/hostd without side effects.
	Availability(ctx context.Context) (Availability, error)
	Restart(ctx context.Context, service string) error
	Stop(ctx context.Context, service string) error
	DaemonReload(ctx context.Context) error
	InspectDeploy(ctx context.Context) (DeployCheck, error)
	// DeployServerBinary swaps the live server binary for a staged file. The
	// sha256/size identity is mandatory (H2 review fix): the panel computes it
	// from the staged file, and the privileged side verifies it before the swap
	// — an unverified root-owned deploy is refused everywhere.
	DeployServerBinary(ctx context.Context, source, sha256 string, size int64) (DeployResult, error)
}

// Availability mirrors getRootBrokerMaintenanceStatus: applicable answers
// whether this host has a privileged path at all, stale whether the installed
// broker predates the protocol the panel trusts.
type Availability struct {
	Path          string `json:"path"`
	Applicable    bool   `json:"applicable"`
	Available     bool   `json:"available"`
	Stale         bool   `json:"stale"`
	Reason        string `json:"reason,omitempty"`
	Version       int    `json:"version,omitempty"`
	Expected      int    `json:"expectedVersion"`
	EnsureCommand string `json:"ensureCommand,omitempty"`
	BrokerPath    string `json:"brokerPath,omitempty"`
	Restartable   []string
	Stoppable     []string
}

// DeployCheck is the broker's gated-deploy preflight answer.
type DeployCheck struct {
	Allowed    bool   `json:"allowed"`
	Reason     string `json:"reason,omitempty"`
	TargetPath string `json:"targetPath,omitempty"`
}

// DeployResult is the broker's deploy outcome.
type DeployResult struct {
	TargetPath string `json:"targetPath"`
	BackupPath string `json:"backupPath,omitempty"`
}

// actionTimeout matches the Node helper's 35 s execFileSync timeout; the
// availability probe gets the helper's shorter 5 s check budget.
const (
	actionTimeout = 35 * time.Second
	checkTimeout  = 5 * time.Second
)

// BrokerClient drives the root-owned update broker through the exact sudoers
// argv: sudo -n <node> /usr/local/libexec/betterdesk/betterdesk-privileged-update.js
// with a stdin JSON payload. command is the injection point for tests.
type BrokerClient struct {
	nodePath   string
	brokerPath string
	command    func(ctx context.Context, name string, args []string, stdin []byte) ([]byte, error)
}

// NewForMode builds the Runner selected by the resolved mode. It returns
// ErrModeOff for off, ErrNotApplicable for paths this host cannot use.
func NewForMode(mode string) (Runner, error) {
	switch mode {
	case ModeBroker:
		return newBrokerClient()
	case ModeHostd:
		return newHostdClient()
	default:
		return nil, ErrModeOff
	}
}

func newBrokerClient() (*BrokerClient, error) {
	node, err := resolveNodePath()
	if err != nil {
		return nil, err
	}
	return &BrokerClient{nodePath: node, brokerPath: hostops.BrokerPath}, nil
}

func resolveNodePath() (string, error) {
	for _, candidate := range []string{os.Getenv("NODE_PATH"), "/usr/bin/node", "/usr/local/bin/node"} {
		if candidate = strings.TrimSpace(candidate); candidate != "" {
			if _, err := os.Stat(candidate); err == nil {
				return candidate, nil
			}
		}
	}
	if found, err := exec.LookPath("node"); err == nil {
		return found, nil
	}
	return "", fmt.Errorf("%w: node runtime not found for the update broker", ErrUnavailable)
}

// Applicable reports whether this host can use the broker path at all:
// Linux, outside a container, without the console tree running as root.
func BrokerApplicable() bool {
	if runtime.GOOS != "linux" {
		return false
	}
	if container := strings.EqualFold(os.Getenv("BETTERDESK_RUNNING_IN_CONTAINER"), "true"); container {
		return false
	}
	return os.Geteuid() != 0
}

func (c *BrokerClient) invoke(ctx context.Context, req hostops.Request) (*hostops.Response, error) {
	payload, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	if len(payload) > hostops.MaxPayloadBytes {
		return nil, fmt.Errorf("privileged update payload is too large")
	}

	// Same shape as privilegedUpdateHelper.js: root runs node directly, a
	// service account goes through the exact sudoers-allowlisted argv.
	name := "sudo"
	args := []string{"-n", c.nodePath, c.brokerPath}
	if os.Geteuid() == 0 {
		name = c.nodePath
		args = []string{c.brokerPath}
	}

	run := c.command
	if run == nil {
		run = runCommand
	}
	output, err := run(ctx, name, args, payload)
	// The broker reports refusals as JSON on stdout with exit 1, so a command
	// error is only fatal when no structured answer came back.
	if resp := parseResponse(output); resp != nil {
		if resp.Success {
			return resp, nil
		}
		reason := resp.Error
		if reason == "" {
			// Truncated or empty refusal text: surface the exec error instead.
			if err != nil {
				return nil, fmt.Errorf("%w: %v", ErrUnavailable, err)
			}
			reason = "Privileged update failed"
		}
		return resp, errors.New(reason)
	}
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	return nil, fmt.Errorf("%w: unstructured broker output", ErrUnavailable)
}

func parseResponse(output []byte) *hostops.Response {
	trimmed := bytes.TrimSpace(output)
	if len(trimmed) == 0 {
		return nil
	}
	var resp hostops.Response
	if err := json.Unmarshal(trimmed, &resp); err != nil {
		return nil
	}
	return &resp
}

func runCommand(ctx context.Context, name string, args []string, stdin []byte) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Stdin = bytes.NewReader(stdin)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	if err != nil && stdout.Len() == 0 {
		detail := strings.TrimSpace(stderr.String())
		if detail == "" {
			detail = err.Error()
		}
		return stdout.Bytes(), fmt.Errorf("%s: %s", name, detail)
	}
	return stdout.Bytes(), nil
}

func (c *BrokerClient) Availability(ctx context.Context) (Availability, error) {
	info := Availability{
		Path:          ModeBroker,
		Expected:      hostops.BrokerProtocolVersion,
		EnsureCommand: EnsureCommand(),
		BrokerPath:    c.brokerPath,
		Restartable:   sortedServices(hostops.RestartableServices),
		Stoppable:     sortedServices(hostops.StoppableServices),
	}
	if !BrokerApplicable() {
		info.Reason = "not_applicable"
		return info, ErrNotApplicable
	}
	info.Applicable = true
	ctx, cancel := context.WithTimeout(ctx, checkTimeout)
	defer cancel()
	resp, err := c.invoke(ctx, hostops.Request{Action: hostops.ActionCheck})
	if err != nil {
		info.Reason = "missing"
		return info, fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	info.Available = true
	info.Version = resp.Version
	if resp.Version < hostops.BrokerProtocolVersion {
		info.Stale = true
		info.Reason = "stale"
		return info, ErrStaleBroker
	}
	return info, nil
}

func (c *BrokerClient) Restart(ctx context.Context, service string) error {
	if !hostops.RestartableServices[service] {
		return fmt.Errorf("service is not allowlisted: %s", service)
	}
	_, err := c.action(ctx, hostops.Request{Action: hostops.ActionRestart, Service: service})
	return err
}

func (c *BrokerClient) Stop(ctx context.Context, service string) error {
	if !hostops.StoppableServices[service] {
		return fmt.Errorf("service is not allowlisted for stop: %s", service)
	}
	_, err := c.action(ctx, hostops.Request{Action: hostops.ActionStop, Service: service})
	return err
}

func (c *BrokerClient) DaemonReload(ctx context.Context) error {
	_, err := c.action(ctx, hostops.Request{Action: hostops.ActionDaemonReload})
	return err
}

func (c *BrokerClient) InspectDeploy(ctx context.Context) (DeployCheck, error) {
	resp, err := c.action(ctx, hostops.Request{Action: hostops.ActionDeployServerBinaryStub})
	if err != nil {
		return DeployCheck{Reason: err.Error()}, err
	}
	return DeployCheck{
		Allowed:    resp.Allowed != nil && *resp.Allowed,
		Reason:     resp.Reason,
		TargetPath: resp.TargetPath,
	}, nil
}

func (c *BrokerClient) DeployServerBinary(ctx context.Context, source, sha256 string, size int64) (DeployResult, error) {
	source = strings.TrimSpace(source)
	if !strings.HasPrefix(source, "/") {
		return DeployResult{}, errors.New("server binary deploy requires an absolute source path")
	}
	if strings.TrimSpace(sha256) == "" || size <= 0 {
		return DeployResult{}, errors.New("server binary deploy requires a sha256 checksum and size")
	}
	// The SHA256/Size fields predate the daemon's mandatory gate; the broker
	// protocol carries them and an older broker simply ignores them.
	resp, err := c.action(ctx, hostops.Request{
		Action: hostops.ActionDeployServerBinary, Source: source,
		SHA256: strings.TrimSpace(sha256), Size: size,
	})
	if err != nil {
		return DeployResult{}, err
	}
	return DeployResult{TargetPath: resp.TargetPath, BackupPath: resp.BackupPath}, nil
}

func (c *BrokerClient) action(ctx context.Context, req hostops.Request) (*hostops.Response, error) {
	ctx, cancel := context.WithTimeout(ctx, actionTimeout)
	defer cancel()
	return c.invoke(ctx, req)
}

func sortedServices(set map[string]bool) []string {
	out := make([]string, 0, len(set))
	for name := range set {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}
