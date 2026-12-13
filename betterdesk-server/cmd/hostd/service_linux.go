//go:build linux

package main

import (
	"context"
	"os/exec"
)

// runService mirrors the broker: fixed binary, scrubbed environment, caller
// supplies the context budget.
func (d *daemon) runService(ctx context.Context, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, d.cfg.SystemctlPath, args...)
	cmd.Env = []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "LANG=C"}
	out, err := cmd.CombinedOutput()
	return string(out), err
}
