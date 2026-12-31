// Package hostexec is the Go panel's client for privileged host operations.
// It resolves HOST_UPDATE_MODE into one of three paths:
//
//	off    — status only; every action route answers 503 host_mode_off.
//	broker — invoke the fixed root-owned Linux update broker over sudo,
//	         byte-identical argv to the sudoers rule (stage H0 bridge).
//	hostd  — talk to the host daemon over the local socket (stage H1+).
//
// The panel never executes repository code as root and never accepts a sudo
// password from a browser session. Trust is established once at install time:
// a NOPASSWD sudoers rule for exactly one broker path, or a peer-credentialed
// socket owned by root.
package hostexec

import (
	"errors"
	"os"
	"strings"
)

// ModeEnv selects the host-operation path. Unset or unknown means off so an
// upgraded server keeps today's behaviour until the operator opts in.
const ModeEnv = "HOST_UPDATE_MODE"

const (
	ModeOff    = "off"
	ModeBroker = "broker"
	ModeHostd  = "hostd"
)

// DefaultEnsureCommand is the one-time root step shown when the broker is
// missing or stale. CONSOLE_ROOT overrides the path on non-default installs.
const DefaultEnsureCommand = "sudo node /opt/BetterDeskConsole/scripts/linux-ensure-console-user.js"

var (
	// ErrModeOff is returned when HOST_UPDATE_MODE disables host operations.
	ErrModeOff = errors.New("host operations are disabled (HOST_UPDATE_MODE=off)")
	// ErrNotApplicable is returned on platforms or layouts without a broker
	// (Windows, containers, root-owned service layouts handled by the console).
	ErrNotApplicable = errors.New("privileged host operations are not applicable on this host")
	// ErrUnavailable is returned when the configured path exists in principle
	// but is not reachable right now (broker not installed, hostd not running).
	ErrUnavailable = errors.New("privileged host operation path is unavailable")
	// ErrStaleBroker is returned when the installed broker predates the
	// protocol version this panel trusts (audit H10 semantics).
	ErrStaleBroker = errors.New("installed update broker is stale")
	// ErrInstanceNotConfigured is returned when the host daemon is reachable
	// but its root-owned config has not enabled the managed-instance allow-list.
	ErrInstanceNotConfigured = errors.New("managed instance operations are not configured on the host daemon")
	// ErrInstanceNotSupported is returned when the active privileged path (the
	// JS broker) predates managed-instance operations and cannot serve them.
	ErrInstanceNotSupported = errors.New("managed instance operations require the host daemon (HOST_UPDATE_MODE=hostd)")
)

// EnsureCommand builds the pasteable root command that refreshes the broker.
func EnsureCommand() string {
	if root := strings.TrimSpace(os.Getenv("CONSOLE_ROOT")); root != "" {
		return "sudo node " + strings.TrimSuffix(root, "/") + "/scripts/linux-ensure-console-user.js"
	}
	return DefaultEnsureCommand
}

// Mode returns the normalized HOST_UPDATE_MODE value.
func Mode() string {
	switch mode := strings.ToLower(strings.TrimSpace(os.Getenv(ModeEnv))); mode {
	case ModeBroker, ModeHostd:
		return mode
	default:
		return ModeOff
	}
}

// InContainer reports the container marker shared by the updater, hostexec and
// the managed-instance capability detector.
func InContainer() bool {
	return strings.EqualFold(strings.TrimSpace(os.Getenv("BETTERDESK_RUNNING_IN_CONTAINER")), "true")
}
