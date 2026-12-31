//go:build !windows

package main

import (
	"os"
	"os/user"
	"strconv"
	"syscall"
)

// fileOwnership returns the uid/gid a managed config or TLS file already
// carries so a daemon-side rewrite can preserve the service account that reads
// it (for example betterdesk:betterdesk 0600 for .env, root:betterdesk 0640
// for TLS material).
func fileOwnership(info os.FileInfo) (uid, gid int, ok bool) {
	if info == nil {
		return 0, 0, false
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, 0, false
	}
	return int(stat.Uid), int(stat.Gid), true
}

// applyOwnership chowns path only when the daemon itself runs as root; tests
// drive the same code unprivileged and the chown is skipped there.
func applyOwnership(path string, uid, gid int) {
	if os.Geteuid() == 0 && uid >= 0 && gid >= 0 {
		_ = os.Chown(path, uid, gid)
	}
}

// serviceGroupGID resolves the primary group of the configured service user
// so newly created TLS files stay readable by the service account.
func serviceGroupGID(name string) int {
	if name == "" {
		return -1
	}
	if group, err := user.LookupGroup(name); err == nil {
		if id, err := strconv.Atoi(group.Gid); err == nil {
			return id
		}
	}
	if account, err := user.Lookup(name); err == nil {
		if id, err := strconv.Atoi(account.Gid); err == nil {
			return id
		}
	}
	return -1
}
