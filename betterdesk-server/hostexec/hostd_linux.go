//go:build linux

package hostexec

import (
	"context"
	"fmt"
	"net"
)

func dialHostd(ctx context.Context, socket string) (net.Conn, error) {
	var d net.Dialer
	conn, err := d.DialContext(ctx, "unix", socket)
	if err != nil {
		return nil, fmt.Errorf("%w", err)
	}
	return conn, nil
}
