// Profiler listener. Off unless the operator asks for it: PPROF_PORT=6060 or
// --pprof-port 6060 starts a loopback-only net/http/pprof listener.
//
// The profiler is how the numbers in scripts/perf are produced (CPU profile,
// heap profile, goroutine dump). It is deliberately bound to 127.0.0.1 with no
// authentication, so it must never be reachable from another host.
package main

import (
	"context"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/http/pprof"
	"time"

	"github.com/unitronix/betterdesk-server/config"
)

const profilerAddr = "127.0.0.1"

// startProfiler starts the pprof listener when cfg.PprofPort is set and returns
// a shutdown function. A nil config or a zero port is a no-op.
func startProfiler(cfg *config.Config) (func(), error) {
	if cfg == nil || cfg.PprofPort == 0 {
		return func() {}, nil
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/debug/pprof/", pprof.Index)
	mux.HandleFunc("/debug/pprof/cmdline", pprof.Cmdline)
	mux.HandleFunc("/debug/pprof/profile", pprof.Profile)
	mux.HandleFunc("/debug/pprof/symbol", pprof.Symbol)
	mux.HandleFunc("/debug/pprof/trace", pprof.Trace)

	addr := fmt.Sprintf("%s:%d", profilerAddr, cfg.PprofPort)
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("pprof listen %s: %w", addr, err)
	}

	server := &http.Server{
		Addr:              addr,
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout:       30 * time.Second,
	}
	go func() {
		if err := server.Serve(listener); err != nil && err != http.ErrServerClosed {
			log.Printf("[pprof] listener error: %v", err)
		}
	}()
	log.Printf("[pprof] profiler listening on http://%s (loopback only)", addr)

	return func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if err := server.Shutdown(ctx); err != nil {
			log.Printf("[pprof] shutdown: %v", err)
		}
	}, nil
}
