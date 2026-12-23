// Package config loads BetterDesk Support controller settings from the
// environment. Values are deliberately minimal: this is the C1 skeleton, and
// the C2 session engine will extend it.
package config

import (
	"os"
	"time"
)

// Config holds the controller settings for one run.
type Config struct {
	// SignalAddr is the rendezvous (ID) server address, host:port.
	SignalAddr string
	// KeyFile is the optional path to the server's base64-encoded 64-byte
	// Ed25519 PRIVATE key file (the same file the server runs with, e.g.
	// id_ed25519). conformance.LoadServerKeyPair derives the public
	// fingerprint from it. When unset, the probe runs a plain, unverified
	// session — local testing only.
	KeyFile string
	// Timeout bounds each probe step.
	Timeout time.Duration
}

// Load reads the configuration from the environment, applying defaults.
func Load() Config {
	c := Config{
		SignalAddr: os.Getenv("BDS_SUPPORT_SIGNAL_ADDR"),
		KeyFile:    os.Getenv("BDS_SUPPORT_KEY_FILE"),
	}
	if c.SignalAddr == "" {
		c.SignalAddr = "127.0.0.1:21117"
	}
	c.Timeout = 10 * time.Second
	if v := os.Getenv("BDS_SUPPORT_TIMEOUT"); v != "" {
		if d, err := time.ParseDuration(v); err == nil && d > 0 {
			c.Timeout = d
		}
	}
	return c
}
