//go:build !linux && !windows

package hostexec

import (
	"context"
	"errors"
	"net"
)

var errHostdTransport = errors.New("hostd transport is not supported on this platform")

func dialHostd(context.Context, string) (net.Conn, error) {
	return nil, errHostdTransport
}
