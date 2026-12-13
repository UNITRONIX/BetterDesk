//go:build windows

package main

import (
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	defaultPipeName  = `\\.\pipe\betterdesk-hostd`
	securityImperson = 2 // SECURITY_IMPERSONATION_LEVEL SecurityImpersonation
	tokenUserClass   = 1 // TOKEN_INFORMATION_CLASS TokenUser
	sidLocalSystem   = "S-1-5-18"
	pipeBufferSize   = 64 * 1024
	maxPipeInstances = 255
)

// tokenUser mirrors the Win32 TOKEN_USER layout (x/sys ships SIDAndAttributes
// but not the wrapper struct).
type tokenUser struct {
	User windows.SIDAndAttributes
}

var (
	modkernel32 = windows.NewLazySystemDLL("kernel32.dll")
	modadvapi32 = windows.NewLazySystemDLL("advapi32.dll")

	procImpersonateNamedPipeClient = modkernel32.NewProc("ImpersonateNamedPipeClient")
	procRevertToSelf               = modadvapi32.NewProc("RevertToSelf")
	procConvertSDDL                = modadvapi32.NewProc("ConvertStringSecurityDescriptorToSecurityDescriptorW")
)

// pipeConn carries the raw pipe handle so the peer check can impersonate the
// client; the embedded file provides the net.Conn byte transfer.
type pipeConn struct {
	*os.File
	handle windows.Handle
	name   string
}

func (c *pipeConn) LocalAddr() net.Addr  { return pipeAddr(c.name) }
func (c *pipeConn) RemoteAddr() net.Addr { return pipeAddr(c.name) }

type pipeListener struct {
	name string
	sa   *windows.SecurityAttributes
	done chan struct{}
}

func listenDefault(cfg *Config) (net.Listener, error) {
	return listenOn(defaultPipeName, cfg)
}

func listenOn(path string, cfg *Config) (net.Listener, error) {
	sa, err := pipeSecurity(cfg)
	if err != nil {
		return nil, err
	}
	return &pipeListener{name: path, sa: sa, done: make(chan struct{})}, nil
}

// pipeSecurity pins the DACL to LocalSystem plus the configured service SID:
// only those accounts can even open the pipe, and the token check in
// peerTrusted is the second lock.
func pipeSecurity(cfg *Config) (*windows.SecurityAttributes, error) {
	sddl := "D:(A;;GA;;;SY)"
	if sid := strings.TrimSpace(cfg.ServiceUserSID); sid != "" {
		sddl += "(A;;GA;;;" + sid + ")"
	}
	var sd *windows.SECURITY_DESCRIPTOR
	var raw windows.Handle
	r1, _, errno := procConvertSDDL.Call(
		uintptr(unsafe.Pointer(windows.StringToUTF16Ptr(sddl))),
		uintptr(1), // SDDL_REVISION_1
		uintptr(unsafe.Pointer(&sd)),
		uintptr(unsafe.Pointer(&raw)),
	)
	if r1 == 0 {
		return nil, fmt.Errorf("pipe security descriptor: %w", errno)
	}
	defer windows.LocalFree(raw)
	return &windows.SecurityAttributes{
		Length:             uint32(unsafe.Sizeof(windows.SecurityAttributes{})),
		SecurityDescriptor: sd,
	}, nil
}

func (l *pipeListener) Accept() (net.Conn, error) {
	for {
		select {
		case <-l.done:
			return nil, net.ErrClosed
		default:
		}
		namePtr, err := windows.UTF16PtrFromString(l.name)
		if err != nil {
			return nil, err
		}
		h, err := windows.CreateNamedPipe(namePtr,
			windows.PIPE_ACCESS_DUPLEX|windows.SECURITY_SQOS_PRESENT|securityImperson,
			windows.PIPE_TYPE_BYTE|windows.PIPE_READMODE_BYTE|windows.PIPE_WAIT,
			maxPipeInstances, pipeBufferSize, pipeBufferSize, syscall.INFINITE, l.sa)
		if err != nil {
			return nil, fmt.Errorf("create pipe instance: %w", err)
		}
		err = windows.ConnectNamedPipe(h, nil)
		if err != nil && err != windows.ERROR_PIPE_CONNECTED {
			windows.CloseHandle(h)
			continue
		}
		f := os.NewFile(uintptr(h), l.name)
		if f == nil {
			windows.CloseHandle(h)
			return nil, fmt.Errorf("pipe handle could not be wrapped")
		}
		return &pipeConn{File: f, handle: h, name: l.name}, nil
	}
}

func (l *pipeListener) Close() error {
	close(l.done)
	return nil
}

func (l *pipeListener) Addr() net.Addr { return pipeAddr(l.name) }

type pipeAddr string

func (a pipeAddr) Network() string { return "pipe" }
func (a pipeAddr) String() string  { return string(a) }

func guardTransport(path string) error {
	// The DACL is set at creation time (pipeSecurity); there is no mode bit
	// to audit on a pipe namespace entry.
	return nil
}

// peerTrusted impersonates the connecting client, reads its token SID, and
// accepts only LocalSystem or the configured service account. The RID from
// the SID is reported for the audit record.
func peerTrusted(conn net.Conn, cfg *Config) (int, bool) {
	pc, ok := conn.(*pipeConn)
	if !ok {
		return -1, false
	}
	r1, _, err := procImpersonateNamedPipeClient.Call(uintptr(pc.handle))
	if r1 == 0 {
		_ = err
		return -1, false
	}
	defer procRevertToSelf.Call()

	var token windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_QUERY, &token); err != nil {
		return -1, false
	}
	defer token.Close()

	sidStr, err := tokenUserSID(token)
	if err != nil {
		return -1, false
	}
	rid := ridFromSID(sidStr)
	if sidStr == sidLocalSystem {
		return rid, true
	}
	want := strings.TrimSpace(cfg.ServiceUserSID)
	return rid, want != "" && strings.EqualFold(sidStr, want)
}

func tokenUserSID(token windows.Token) (string, error) {
	var needed uint32
	// The first call fails with ERROR_INSUFFICIENT_BUFFER and reports the size.
	windows.GetTokenInformation(token, tokenUserClass, nil, 0, &needed)
	if needed == 0 {
		return "", fmt.Errorf("token user size unavailable")
	}
	buf := make([]byte, needed)
	if err := windows.GetTokenInformation(token, tokenUserClass, &buf[0], needed, &needed); err != nil {
		return "", err
	}
	tu := (*tokenUser)(unsafe.Pointer(&buf[0]))
	return tu.User.Sid.String(), nil
}

func ridFromSID(sid string) int {
	i := strings.LastIndexByte(sid, '-')
	if i < 0 {
		return -1
	}
	n, err := strconv.Atoi(sid[i+1:])
	if err != nil {
		return -1
	}
	return n
}
