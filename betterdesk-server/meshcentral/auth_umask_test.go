//go:build unix

package meshcentral

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

// TestSaveAgentKeyModeSurvivesUmask pins the production requirement behind
// agentKeyFileMode: the PEM must stay group-writable so User=betterdesk can
// rewrite it on the next start (#568).
//
// os.WriteFile filters its mode argument through the process umask, so a host
// with 0027 (CI runners, hardened services) silently produced 0640. This test
// runs the save path under exactly that umask, which is how the bug was found
// on GitHub Actions: "create mode 640, want 660".
func TestSaveAgentKeyModeSurvivesUmask(t *testing.T) {
	const wantMask = 0o027
	old := syscall.Umask(wantMask)
	t.Cleanup(func() { syscall.Umask(old) })

	dir := t.TempDir()
	path := filepath.Join(dir, "mesh_agent_server.pem")

	if _, err := LoadOrCreateAgentCredentials(path); err != nil {
		t.Fatalf("create: %v", err)
	}

	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	got := info.Mode().Perm()
	if got != agentKeyFileMode {
		t.Fatalf("mode under umask %04o: got %04o, want %04o "+
			"(the key must stay group-writable regardless of umask)",
			wantMask, got, agentKeyFileMode)
	}
	if got&0o020 == 0 {
		t.Fatal("key is not group-writable; User=betterdesk could not rewrite it on restart")
	}
}

// TestSaveAgentKeyRewriteUnderUmask is the #568 scenario: an existing key is
// replaced on a host whose umask strips group bits, and the replacement must
// still be writable by the service group afterwards.
func TestSaveAgentKeyRewriteUnderUmask(t *testing.T) {
	old := syscall.Umask(0o027)
	t.Cleanup(func() { syscall.Umask(old) })

	dir := t.TempDir()
	path := filepath.Join(dir, "mesh_agent_server.pem")

	cred, err := LoadOrCreateAgentCredentials(path)
	if err != nil {
		t.Fatalf("first create: %v", err)
	}

	// Corrupt the file so the next load must rewrite it.
	if err := os.WriteFile(path, []byte("not a pem"), agentKeyFileMode); err != nil {
		t.Fatalf("corrupt: %v", err)
	}

	reloaded, err := LoadOrCreateAgentCredentials(path)
	if err != nil {
		t.Fatalf("reload must regenerate an unreadable key: %v", err)
	}
	if reloaded.ServerID == cred.ServerID {
		t.Log("regenerated key produced the same ID (unlikely but harmless)")
	}

	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if got := info.Mode().Perm(); got != agentKeyFileMode {
		t.Fatalf("mode after rewrite under umask: got %04o, want %04o", got, agentKeyFileMode)
	}
}
