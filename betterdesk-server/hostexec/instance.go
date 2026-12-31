package hostexec

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/unitronix/betterdesk-server/internal/hostops"
)

// InstanceManager is the managed-instance surface of the privileged host path
// (Deployment Center P9). Only the root hostd daemon implements it; the JS
// broker predates these actions and hostexec reports ErrInstanceNotSupported.
type InstanceManager interface {
	InstanceCapabilities(ctx context.Context) (hostops.InstanceCapabilities, error)
	InstanceReadConfig(ctx context.Context, path string) (hostops.InstanceConfigRead, error)
	InstanceWriteConfig(ctx context.Context, path string, vars map[string]string) (hostops.InstanceConfigWrite, error)
	InstanceRestore(ctx context.Context, req hostops.InstanceRestore) (hostops.InstanceRestoreResult, error)
	InstanceWriteTLS(ctx context.Context, req hostops.InstanceTLSRequest) (hostops.InstanceTLSResult, error)
}

func checkInstancePath(field, value string) error {
	if value == "" || strings.TrimSpace(value) != value {
		return fmt.Errorf("%s must be a non-empty cleaned path", field)
	}
	if err := hostops.ValidateInstancePath(value); err != nil {
		return fmt.Errorf("%s: %w", field, err)
	}
	return nil
}

func decodeInstanceResult(action string, raw json.RawMessage, out any) error {
	if len(raw) == 0 {
		return fmt.Errorf("%w: daemon returned no result for %s", ErrUnavailable, action)
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("%w: unreadable %s result", ErrUnavailable, action)
	}
	return nil
}

func (c *HostdClient) InstanceCapabilities(ctx context.Context) (hostops.InstanceCapabilities, error) {
	raw, err := c.call(ctx, hostops.ActionInstanceCapabilities, nil)
	if err != nil {
		return hostops.InstanceCapabilities{}, err
	}
	var res hostops.InstanceCapabilities
	if err := decodeInstanceResult(hostops.ActionInstanceCapabilities, raw, &res); err != nil {
		return hostops.InstanceCapabilities{}, err
	}
	if res.ConfigPaths == nil {
		res.ConfigPaths = []string{}
	}
	if res.Services == nil {
		res.Services = []string{}
	}
	return res, nil
}

func (c *HostdClient) InstanceReadConfig(ctx context.Context, path string) (hostops.InstanceConfigRead, error) {
	if err := checkInstancePath("path", path); err != nil {
		return hostops.InstanceConfigRead{}, err
	}
	raw, err := c.call(ctx, hostops.ActionInstanceReadConfig, map[string]any{"path": path})
	if err != nil {
		return hostops.InstanceConfigRead{}, err
	}
	var res hostops.InstanceConfigRead
	if err := decodeInstanceResult(hostops.ActionInstanceReadConfig, raw, &res); err != nil {
		return hostops.InstanceConfigRead{}, err
	}
	if res.Values == nil {
		res.Values = map[string]string{}
	}
	return res, nil
}

func (c *HostdClient) InstanceWriteConfig(ctx context.Context, path string, vars map[string]string) (hostops.InstanceConfigWrite, error) {
	if err := checkInstancePath("path", path); err != nil {
		return hostops.InstanceConfigWrite{}, err
	}
	// Mirror the daemon's schema check before the privileged call and before
	// building the payload, so a bad value never reaches the root socket.
	if err := hostops.ValidateInstanceConfig(vars); err != nil {
		return hostops.InstanceConfigWrite{}, err
	}
	encoded := make(map[string]string, len(vars))
	for key, value := range vars {
		encoded[key] = value
	}
	raw, err := c.call(ctx, hostops.ActionInstanceWriteConfig, map[string]any{"path": path, "vars": encoded})
	if err != nil {
		return hostops.InstanceConfigWrite{}, err
	}
	var res hostops.InstanceConfigWrite
	if err := decodeInstanceResult(hostops.ActionInstanceWriteConfig, raw, &res); err != nil {
		return hostops.InstanceConfigWrite{}, err
	}
	if res.Keys == nil {
		res.Keys = []string{}
	}
	return res, nil
}

func (c *HostdClient) InstanceRestore(ctx context.Context, req hostops.InstanceRestore) (hostops.InstanceRestoreResult, error) {
	if err := checkInstancePath("target", req.Target); err != nil {
		return hostops.InstanceRestoreResult{}, err
	}
	payload := map[string]any{"target": req.Target}
	if req.Remove {
		payload["remove"] = true
	} else {
		if err := checkInstancePath("backupPath", req.BackupPath); err != nil {
			return hostops.InstanceRestoreResult{}, err
		}
		payload["backupPath"] = req.BackupPath
	}
	raw, err := c.call(ctx, hostops.ActionInstanceRestore, payload)
	if err != nil {
		return hostops.InstanceRestoreResult{}, err
	}
	var res hostops.InstanceRestoreResult
	if err := decodeInstanceResult(hostops.ActionInstanceRestore, raw, &res); err != nil {
		return hostops.InstanceRestoreResult{}, err
	}
	return res, nil
}

func (c *HostdClient) InstanceWriteTLS(ctx context.Context, req hostops.InstanceTLSRequest) (hostops.InstanceTLSResult, error) {
	if err := checkInstancePath("certPath", req.CertPath); err != nil {
		return hostops.InstanceTLSResult{}, err
	}
	if err := checkInstancePath("keyPath", req.KeyPath); err != nil {
		return hostops.InstanceTLSResult{}, err
	}
	if req.CertPath == req.KeyPath {
		return hostops.InstanceTLSResult{}, fmt.Errorf("certPath and keyPath must differ")
	}
	if err := hostops.ValidateTLSKeyPair([]byte(req.CertPEM), []byte(req.KeyPEM)); err != nil {
		return hostops.InstanceTLSResult{}, err
	}
	raw, err := c.call(ctx, hostops.ActionInstanceWriteTLS, map[string]any{
		"certPath": req.CertPath, "keyPath": req.KeyPath,
		"certPem": req.CertPEM, "keyPem": req.KeyPEM,
	})
	if err != nil {
		return hostops.InstanceTLSResult{}, err
	}
	var res hostops.InstanceTLSResult
	if err := decodeInstanceResult(hostops.ActionInstanceWriteTLS, raw, &res); err != nil {
		return hostops.InstanceTLSResult{}, err
	}
	return res, nil
}
