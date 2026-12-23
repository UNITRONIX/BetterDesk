// Command bdsupport is the BetterDesk Support controller CLI (C1 skeleton).
// It reports the milestone status of the workspace and can probe a signal
// server through the C0 conformance primitives. The full controller session
// engine and WebView UI arrive in C2.
package main

import (
	"flag"
	"fmt"
	"os"

	"github.com/unitronix/betterdesk-server/conformance"
	"github.com/unitronix/betterdesk-support/internal/config"
	"github.com/unitronix/betterdesk-support/internal/connection"
)

func main() {
	probe := flag.Bool("probe", false, "dial the signal server, register an ephemeral peer and health-check it")
	flag.Parse()

	cfg := config.Load()

	fmt.Println("BetterDesk Support — controller workspace (C1 skeleton)")
	fmt.Println("  C0 protocol conformance suite: done (betterdesk-server/conformance)")
	fmt.Println("  C1 controller skeleton:        this workspace")
	fmt.Println("  C2 Go core library + UI:       planned")
	fmt.Printf("  signal server: %s\n", cfg.SignalAddr)

	if !*probe {
		fmt.Println("\nRun with --probe to test the connection module against a live signal server.")
		return
	}

	cc := connection.ControllerConfig{
		SignalAddr: cfg.SignalAddr,
		Timeout:    cfg.Timeout,
	}
	if cfg.KeyFile != "" {
		serverKey, err := conformance.LoadServerKeyPair(cfg.KeyFile)
		if err != nil {
			fmt.Fprintf(os.Stderr, "load server key %s: %v\n", cfg.KeyFile, err)
			os.Exit(1)
		}
		cc.ServerKey = serverKey
	}

	ctrl := connection.New(cc)
	summary, err := ctrl.Probe()
	if err != nil {
		fmt.Fprintf(os.Stderr, "probe failed: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("\nprobe ok: %s\n", summary)
}
