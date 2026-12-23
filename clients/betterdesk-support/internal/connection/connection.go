// Package connection holds the stubbed controller connection for the C1
// skeleton. It is built directly on the C0 conformance reference client
// (betterdesk-server/conformance) so the wire contract used here is the same
// one the conformance suite pins.
//
// This is intentionally NOT a session engine: the Controller registers an
// ephemeral peer identity and performs a health check against the signal
// server, proving connectivity and fingerprint verification. Session
// negotiation, punch/relay data paths and the WebView UI arrive in C2.
package connection

import (
	"crypto/ed25519"
	"fmt"
	"time"

	"github.com/unitronix/betterdesk-server/conformance"
)

// Controller is the stubbed support-session controller.
type Controller struct {
	cfg ControllerConfig
}

// ControllerConfig configures one Controller.
type ControllerConfig struct {
	// SignalAddr is the signal server address (host:port).
	SignalAddr string
	// ServerKey is the expected server Ed25519 public key. Zero value means a
	// plain (unverified) session, which is only acceptable for local testing.
	ServerKey ed25519.PublicKey
	// Timeout bounds each protocol step.
	Timeout time.Duration
}

// New returns a Controller for the given configuration.
func New(cfg ControllerConfig) *Controller {
	return &Controller{cfg: cfg}
}

// Probe opens a signal session, registers an ephemeral identity and runs a
// health check. It returns a human-readable summary of what was verified.
func (c *Controller) Probe() (string, error) {
	ident, err := conformance.NewIdentity("")
	if err != nil {
		return "", fmt.Errorf("generate ephemeral identity: %w", err)
	}

	var client conformance.SignalClient
	if len(c.cfg.ServerKey) > 0 {
		client, err = conformance.DialSecureSignal(c.cfg.SignalAddr, c.cfg.ServerKey, c.cfg.Timeout)
	} else {
		client, err = conformance.DialPlainSignal(c.cfg.SignalAddr, c.cfg.Timeout)
	}
	if err != nil {
		return "", fmt.Errorf("dial signal %s: %w", c.cfg.SignalAddr, err)
	}
	defer client.Close()

	rpk, err := client.RegisterPk(ident.ID, ident.UUID, ident.PK)
	if err != nil {
		return "", fmt.Errorf("RegisterPk: %w", err)
	}
	if rpk == nil {
		return "", fmt.Errorf("RegisterPk: no response")
	}

	hc, err := client.HealthCheck("bdsupport-probe")
	if err != nil {
		return "", fmt.Errorf("HealthCheck: %w", err)
	}
	if hc == nil || hc.GetToken() != "bdsupport-probe" {
		return "", fmt.Errorf("HealthCheck echo mismatch: %v", hc)
	}

	verified := "plain session (server fingerprint NOT verified — set BDS_SUPPORT_KEY_FILE)"
	if len(c.cfg.ServerKey) > 0 {
		verified = "secure session, server fingerprint verified"
	}
	return fmt.Sprintf("peer %s registered on %s (%s); keep-alive suggestion %ds; health check echoed",
		ident.ID, client.Transport(), verified, rpk.GetKeepAlive()), nil
}
