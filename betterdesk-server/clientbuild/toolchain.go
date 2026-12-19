package clientbuild

import (
	"errors"
	"fmt"
	"os/exec"
)

// ErrToolchainMissing marks a package build that cannot run because a packaging
// tool is not installed on this server. The Node panel renders matching
// toolchain_* i18n messages; keep the tool names identical.
var ErrToolchainMissing = errors.New("clientbuild: toolchain missing")

// toolchainTools lists the external packaging tools probed for the panel UI.
var toolchainTools = []string{"wixl", "dpkg-deb", "rpmbuild", "zstd"}

// ToolchainStatus reports which external packaging tools are available.
func (m *Manager) ToolchainStatus() map[string]bool {
	out := make(map[string]bool, len(toolchainTools))
	for _, tool := range toolchainTools {
		_, err := exec.LookPath(tool)
		out[tool] = err == nil
	}
	return out
}

func requireTool(tool string) error {
	if _, err := exec.LookPath(tool); err != nil {
		return fmt.Errorf("%w: %s — install it to build this package format", ErrToolchainMissing, tool)
	}
	return nil
}
