//go:build !linux && !windows

package main

import "net"

func listenOn(path string, cfg *Config) (net.Listener, error) {
	return nil, errUnsupportedPlatform
}

func listenDefault(cfg *Config) (net.Listener, error) {
	return nil, errUnsupportedPlatform
}

func guardTransport(path string) error {
	return errUnsupportedPlatform
}

func peerTrusted(net.Conn, *Config) (int, bool) {
	return -1, false
}
