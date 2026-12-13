//go:build linux

package main

import (
	"fmt"
	"net"
	"os"
	"syscall"
)

// listenOn creates the Unix socket. The mode is set here rather than left to
// the ambient umask: a daemon-started socket must stay group-connectable (the
// service account is the intended client) and never world-writable, which
// guardTransport re-checks before serving. Under systemd socket activation the
// socket unit owns the mode and this path is not used.
func listenOn(path string, cfg *Config) (net.Listener, error) {
	// A stale socket from a crashed run would make Bind fail; the daemon owns
	// the path in HOSTD_LISTEN mode, so removing it first is safe.
	if info, err := os.Stat(path); err == nil && info.Mode()&os.ModeSocket != 0 {
		os.Remove(path)
	}
	ln, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	if uc, ok := ln.(*net.UnixListener); ok {
		uc.SetUnlinkOnClose(false)
	}
	if err := os.Chmod(path, 0o660); err != nil {
		ln.Close()
		return nil, err
	}
	return ln, nil
}

// listenDefault keeps the Linux contract explicit: systemd activation or an
// override path, never an ambient socket.
func listenDefault(cfg *Config) (net.Listener, error) {
	return nil, fmt.Errorf("no transport: set LISTEN_FDS (systemd) or HOSTD_LISTEN=<path>")
}

func guardTransport(path string) error {
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	// Group write is the designed access path (root:betterdesk 0660); peer
	// credentials still gate every request. Only a world-writable socket means
	// the transport itself was misconfigured.
	if info.Mode().Perm()&0o002 != 0 {
		return fmt.Errorf("socket %s is world writable", path)
	}
	return nil
}

// peerTrusted checks SO_PEERCRED: only the BetterDesk service account (or
// root, e.g. for diagnostics) may drive the daemon. The uid is returned for
// the audit record even when the check fails.
func peerTrusted(conn net.Conn, cfg *Config) (int, bool) {
	uid, ok := peerUID(conn)
	if !ok {
		return -1, false
	}
	return uid, uid == 0 || uid == cfg.ServiceUserUID
}

func peerUID(conn net.Conn) (int, bool) {
	uc, ok := conn.(*net.UnixConn)
	if !ok {
		return -1, false
	}
	raw, err := uc.SyscallConn()
	if err != nil {
		return -1, false
	}
	var ucred *syscall.Ucred
	var cerr error
	err = raw.Control(func(fd uintptr) {
		ucred, cerr = syscall.GetsockoptUcred(int(fd), syscall.SOL_SOCKET, syscall.SO_PEERCRED)
	})
	if err != nil || cerr != nil {
		return -1, false
	}
	return int(ucred.Uid), true
}
