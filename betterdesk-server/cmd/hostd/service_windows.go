//go:build windows

package main

import (
	"context"
	"fmt"
	"time"

	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
)

// runService drives the Windows service control manager. daemon-reload is a
// systemd concept; on Windows it is a successful no-op so the panel flow
// matches the Linux one.
func (d *daemon) runService(ctx context.Context, args ...string) (string, error) {
	if len(args) == 0 {
		return "", fmt.Errorf("missing service verb")
	}
	verb := args[0]
	if verb == "daemon-reload" {
		return "", nil
	}
	if len(args) < 2 {
		return "", fmt.Errorf("verb %s requires a service name", verb)
	}
	name := args[1]

	m, err := mgr.Connect()
	if err != nil {
		return "", fmt.Errorf("connect to service manager: %w", err)
	}
	defer m.Disconnect()
	s, err := m.OpenService(name)
	if err != nil {
		return "", fmt.Errorf("open service %s: %w", name, err)
	}
	defer s.Close()

	switch verb {
	case "stop":
		if err := stopAndWait(ctx, s); err != nil {
			return "", err
		}
		return "stopped " + name, nil
	case "restart":
		if err := stopAndWait(ctx, s); err != nil {
			return "", err
		}
		if err := s.Start(); err != nil {
			return "", fmt.Errorf("start %s: %w", name, err)
		}
		if err := waitForState(ctx, s, svc.Running); err != nil {
			return "", err
		}
		return "restarted " + name, nil
	default:
		return "", fmt.Errorf("unsupported verb %q", verb)
	}
}

func stopAndWait(ctx context.Context, s *mgr.Service) error {
	state, err := serviceState(s)
	if err != nil {
		return err
	}
	if state == svc.Stopped || state == svc.StopPending {
		return waitForState(ctx, s, svc.Stopped)
	}
	if _, err := s.Control(svc.Stop); err != nil {
		return fmt.Errorf("stop %s: %w", s.Name, err)
	}
	return waitForState(ctx, s, svc.Stopped)
}

func serviceState(s *mgr.Service) (svc.State, error) {
	status, err := s.Query()
	if err != nil {
		return svc.State(0), fmt.Errorf("query %s: %w", s.Name, err)
	}
	return status.State, nil
}

func waitForState(ctx context.Context, s *mgr.Service, want svc.State) error {
	var last svc.State
	for {
		state, err := serviceState(s)
		if err != nil {
			return err
		}
		if state == want {
			return nil
		}
		last = state
		select {
		case <-ctx.Done():
			return fmt.Errorf("timeout waiting for %s state %d (last %d)", s.Name, want, last)
		case <-time.After(250 * time.Millisecond):
		}
	}
}
