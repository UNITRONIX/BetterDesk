//go:build windows

package hostexec

import (
	"context"
	"fmt"
	"net"
	"os"

	"golang.org/x/sys/windows"
)

// dialHostd opens the named pipe. CreateFile blocks while the listener has no
// free instance, so the connect timeout is enforced through a helper goroutine.
func dialHostd(ctx context.Context, pipeName string) (net.Conn, error) {
	type outcome struct {
		conn net.Conn
		err  error
	}
	done := make(chan outcome, 1)
	go func() {
		ptr, err := windows.UTF16PtrFromString(pipeName)
		if err != nil {
			done <- outcome{nil, err}
			return
		}
		h, err := windows.CreateFile(ptr,
			windows.GENERIC_READ|windows.GENERIC_WRITE,
			0, nil, windows.OPEN_EXISTING,
			windows.SECURITY_SQOS_PRESENT|windows.SECURITY_IMPERSONATION, 0)
		if err != nil {
			done <- outcome{nil, fmt.Errorf("%w", err)}
			return
		}
		f := os.NewFile(uintptr(h), pipeName)
		if f == nil {
			windows.CloseHandle(h)
			done <- outcome{nil, fmt.Errorf("pipe handle could not be wrapped")}
			return
		}
		done <- outcome{&pipeClientConn{File: f, name: pipeName}, nil}
	}()
	select {
	case r := <-done:
		return r.conn, r.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

type pipeClientConn struct {
	*os.File
	name string
}

func (c *pipeClientConn) LocalAddr() net.Addr  { return pipeClientAddr(c.name) }
func (c *pipeClientConn) RemoteAddr() net.Addr { return pipeClientAddr(c.name) }

type pipeClientAddr string

func (a pipeClientAddr) Network() string { return "pipe" }
func (a pipeClientAddr) String() string  { return string(a) }
