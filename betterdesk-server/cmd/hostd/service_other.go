//go:build !linux && !windows

package main

import "context"

func (d *daemon) runService(context.Context, ...string) (string, error) {
	return "", errUnsupportedPlatform
}
