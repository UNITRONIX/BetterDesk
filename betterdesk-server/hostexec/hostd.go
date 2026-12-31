package hostexec

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/unitronix/betterdesk-server/internal/hostops"
	"github.com/unitronix/betterdesk-server/internal/hostproto"
)

// HostdClient talks to the privileged host daemon over the local transport
// (Unix socket on Linux, named pipe on Windows). Every envelope is signed with
// the shared HMAC key; the daemon additionally pins peer credentials, so a
// leaked key on another account still gets refused.
type HostdClient struct {
	key     []byte
	socket  string
	command func(ctx context.Context, socket string) (net.Conn, error)
}

// hostd defaults mirror the installer layout; overrides exist so tests and
// unconventional installs can relocate the endpoints.
const (
	defaultHostdSocketLinux = "/run/betterdesk/hostd.sock"
	defaultHostdSocketWin   = `\\.\pipe\betterdesk-hostd`
	defaultHostdKey         = "/etc/betterdesk/hostd.key"
	hostdConnectTimeout     = 3 * time.Second
)

func newHostdClient() (*HostdClient, error) {
	if !HostdApplicable() {
		return nil, ErrNotApplicable
	}
	key, err := loadHostdKey()
	if err != nil {
		return nil, err
	}
	return &HostdClient{key: key, socket: hostdSocket()}, nil
}

func hostdSocket() string {
	if v := strings.TrimSpace(os.Getenv("HOSTD_SOCKET")); v != "" {
		return v
	}
	if runtime.GOOS == "windows" {
		return defaultHostdSocketWin
	}
	return defaultHostdSocketLinux
}

func loadHostdKey() ([]byte, error) {
	path := strings.TrimSpace(os.Getenv("HOSTD_KEY"))
	if path == "" {
		path = defaultHostdKey
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("%w: cannot read hostd key: %v", ErrUnavailable, err)
	}
	text := strings.TrimSpace(string(raw))
	key, err := hex.DecodeString(text)
	if err != nil || len(key) < 16 {
		return nil, fmt.Errorf("%w: hostd key must be at least 16 bytes of hex", ErrUnavailable)
	}
	return key, nil
}

// HostdApplicable reports whether this host can use the daemon path at all:
// Linux or Windows, outside a container (containers update by image pull).
func HostdApplicable() bool {
	if runtime.GOOS != "linux" && runtime.GOOS != "windows" {
		return false
	}
	return !strings.EqualFold(os.Getenv("BETTERDESK_RUNNING_IN_CONTAINER"), "true")
}

func (c *HostdClient) invoke(ctx context.Context, action string, payload map[string]any) (json.RawMessage, *hostproto.Reply) {
	var raw json.RawMessage
	if payload != nil {
		encoded, err := json.Marshal(payload)
		if err != nil {
			return nil, &hostproto.Reply{Success: false, Code: "bad_payload", Reason: err.Error()}
		}
		raw = encoded
	}
	id, nonce := randomHex(8), randomHex(16)
	ts := time.Now().UnixMilli()
	canonical, err := hostproto.CanonicalRequest(id, action, ts, nonce, raw)
	if err != nil {
		return nil, &hostproto.Reply{Success: false, Code: "bad_payload", Reason: err.Error()}
	}
	env := hostproto.Envelope{
		Proto: hostproto.ProtocolVersion, ID: id, TS: ts, Nonce: nonce,
		Action: action, Payload: raw, Sig: hostproto.Sign(c.key, canonical),
	}
	body, err := json.Marshal(env)
	if err != nil {
		return nil, &hostproto.Reply{Success: false, Code: "bad_payload", Reason: err.Error()}
	}

	dial := c.command
	if dial == nil {
		dial = dialHostd
	}
	conn, err := dial(ctx, c.socket)
	if err != nil {
		return nil, &hostproto.Reply{Success: false, Code: "hostd_unreachable",
			Reason: fmt.Sprintf("%v (socket %s)", err, c.socket)}
	}
	defer conn.Close()
	if deadline, ok := ctx.Deadline(); ok {
		conn.SetDeadline(deadline)
	} else {
		conn.SetDeadline(time.Now().Add(actionTimeout))
	}

	if len(body) > hostproto.MaxPayloadBytes {
		return nil, &hostproto.Reply{Success: false, Code: "bad_payload", Reason: "request exceeds the size cap"}
	}
	frame := make([]byte, 4)
	frame = append(frame, body...)
	binary.BigEndian.PutUint32(frame[:4], uint32(len(body)))
	if _, err := conn.Write(frame); err != nil {
		return nil, &hostproto.Reply{Success: false, Code: "hostd_unreachable", Reason: err.Error()}
	}
	var hdr [4]byte
	if _, err := io.ReadFull(conn, hdr[:]); err != nil {
		return nil, &hostproto.Reply{Success: false, Code: "hostd_unreachable", Reason: err.Error()}
	}
	n := binary.BigEndian.Uint32(hdr[:])
	if uint64(n) > hostproto.MaxPayloadBytes {
		return nil, &hostproto.Reply{Success: false, Code: "hostd_unreachable", Reason: "daemon reply exceeds the size cap"}
	}
	buf := make([]byte, n)
	if _, err := io.ReadFull(conn, buf); err != nil {
		return nil, &hostproto.Reply{Success: false, Code: "hostd_unreachable", Reason: err.Error()}
	}
	reply := &hostproto.Reply{}
	if err := json.Unmarshal(buf, reply); err != nil {
		return nil, &hostproto.Reply{Success: false, Code: "hostd_unreachable", Reason: "daemon reply is not valid JSON"}
	}
	if reply.Proto != hostproto.ProtocolVersion {
		return nil, &hostproto.Reply{Success: false, Code: "hostd_unreachable",
			Reason: fmt.Sprintf("daemon speaks protocol %d", reply.Proto)}
	}
	return reply.Result, reply
}

// call maps a reply to an error the API layer already understands: stable
// daemon codes for allowlist misses, ErrUnavailable when the socket path is
// dead.
func (c *HostdClient) call(ctx context.Context, action string, payload map[string]any) (json.RawMessage, error) {
	ctx, cancel := context.WithTimeout(ctx, actionTimeout)
	defer cancel()
	result, reply := c.invoke(ctx, action, payload)
	if reply.Success {
		return result, nil
	}
	switch reply.Code {
	case "hostd_unreachable":
		return nil, fmt.Errorf("%w: %s", ErrUnavailable, reply.Reason)
	case "instance_not_configured":
		return nil, fmt.Errorf("%w: %s", ErrInstanceNotConfigured, reply.Reason)
	case codeServiceNotAllowlisted:
		return nil, errors.New(reply.Reason)
	default:
		if reply.Reason == "" {
			return nil, fmt.Errorf("%w: %s", ErrUnavailable, reply.Code)
		}
		return nil, errors.New(reply.Reason)
	}
}

const codeServiceNotAllowlisted = "service_not_allowlisted"

func (c *HostdClient) Availability(ctx context.Context) (Availability, error) {
	info := Availability{
		Path:          ModeHostd,
		Expected:      hostproto.ProtocolVersion,
		EnsureCommand: EnsureCommand(),
		BrokerPath:    c.socket,
		Restartable:   sortedServices(hostops.RestartableServices),
		Stoppable:     sortedServices(hostops.StoppableServices),
	}
	if !HostdApplicable() {
		info.Reason = "not_applicable"
		return info, ErrNotApplicable
	}
	info.Applicable = true
	ctx, cancel := context.WithTimeout(ctx, hostdConnectTimeout)
	defer cancel()
	result, err := c.call(ctx, hostops.ActionCheck, nil)
	if err != nil {
		info.Reason = "missing"
		return info, err
	}
	var res struct {
		Proto        int      `json:"proto"`
		Version      int      `json:"version"`
		HostdVersion string   `json:"hostdVersion"`
		Actions      []string `json:"actions"`
	}
	if err := json.Unmarshal(result, &res); err != nil {
		info.Reason = "missing"
		return info, fmt.Errorf("%w: unreadable hostd check result", ErrUnavailable)
	}
	info.Available = true
	info.Version = res.Version
	if res.Version < hostproto.ProtocolVersion {
		info.Stale = true
		info.Reason = "stale"
		return info, fmt.Errorf("%w: hostd protocol %d predates %d", ErrStaleBroker, res.Version, hostproto.ProtocolVersion)
	}
	return info, nil
}

func (c *HostdClient) Restart(ctx context.Context, service string) error {
	if !hostops.RestartableServices[service] {
		return fmt.Errorf("service is not allowlisted: %s", service)
	}
	_, err := c.call(ctx, hostops.ActionRestart, map[string]any{"service": service})
	return err
}

func (c *HostdClient) Stop(ctx context.Context, service string) error {
	if !hostops.StoppableServices[service] {
		return fmt.Errorf("service is not allowlisted for stop: %s", service)
	}
	_, err := c.call(ctx, hostops.ActionStop, map[string]any{"service": service})
	return err
}

func (c *HostdClient) DaemonReload(ctx context.Context) error {
	_, err := c.call(ctx, hostops.ActionDaemonReload, nil)
	return err
}

// InspectDeploy probes the daemon's deploy gate: allowed answers whether the
// configured binary target and source prefixes exist, so the panel can refuse
// before staging a download the daemon would drop.
func (c *HostdClient) InspectDeploy(ctx context.Context) (DeployCheck, error) {
	result, err := c.call(ctx, hostops.ActionDeployServerBinaryStub, nil)
	if err != nil {
		return DeployCheck{Reason: err.Error()}, err
	}
	var res struct {
		Allowed    bool   `json:"allowed"`
		Reason     string `json:"reason"`
		TargetPath string `json:"targetPath"`
	}
	if err := json.Unmarshal(result, &res); err != nil {
		return DeployCheck{}, fmt.Errorf("%w: unreadable deploy gate answer", ErrUnavailable)
	}
	return DeployCheck{Allowed: res.Allowed, Reason: res.Reason, TargetPath: res.TargetPath}, nil
}

// DeployServerBinary hands a staged absolute source path plus its mandatory
// checksum identity to the daemon, which swaps it in behind a timestamped
// backup. The updater path uses DeployUpdate instead so the commit rides along.
func (c *HostdClient) DeployServerBinary(ctx context.Context, source, sha256 string, size int64) (DeployResult, error) {
	source = strings.TrimSpace(source)
	if !strings.HasPrefix(source, "/") && !filepath.IsAbs(source) {
		return DeployResult{}, errors.New("server binary deploy requires an absolute source path")
	}
	if strings.TrimSpace(sha256) == "" || size <= 0 {
		return DeployResult{}, errors.New("server binary deploy requires a sha256 checksum and size")
	}
	req, err := c.call(ctx, hostops.ActionDeployServerBinary, map[string]any{
		"source": source, "sha256": strings.TrimSpace(sha256), "size": size,
	})
	if err != nil {
		return DeployResult{}, err
	}
	var res struct {
		TargetPath string `json:"targetPath"`
		BackupPath string `json:"backupPath"`
	}
	if err := json.Unmarshal(req, &res); err != nil {
		return DeployResult{}, fmt.Errorf("%w: unreadable deploy result", ErrUnavailable)
	}
	return DeployResult{TargetPath: res.TargetPath, BackupPath: res.BackupPath}, nil
}

// UpdateDeployRequest is the updater's deploy payload: the staged source plus
// the manifest identity the daemon verifies before the swap, and the commit the
// live binary was built from so the backup's provenance stays honest.
type UpdateDeployRequest struct {
	Source         string `json:"source"`
	SHA256         string `json:"sha256"`
	Size           int64  `json:"size"`
	Commit         string `json:"commit"`
	PreviousCommit string `json:"previousCommit"`
}

// UpdateDeployResult echoes what the daemon put in place.
type UpdateDeployResult struct {
	TargetPath string `json:"targetPath"`
	BackupPath string `json:"backupPath"`
	SHA256     string `json:"sha256"`
	Commit     string `json:"commit"`
}

// UpdateRestoreResult names the backup that was restored and the baseline
// commit it carries (the daemon reads the per-backup meta written at deploy).
type UpdateRestoreResult struct {
	TargetPath   string `json:"targetPath"`
	RestoredFrom string `json:"restoredFrom"`
	Commit       string `json:"commit"`
}

// StageUpdateRequest asks the daemon to copy a freshly downloaded (still
// untrusted) file into its root-owned staging directory after verifying the
// caller-supplied size + sha256. DeployUpdate then only accepts the returned
// stagedPath, so a panel-writable location can never pre-plant a swap
// candidate.
type StageUpdateRequest struct {
	Source string `json:"source"`
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
}

// StageUpdateResult names the root-owned staged copy the daemon produced.
type StageUpdateResult struct {
	StagedPath string `json:"stagedPath"`
	SHA256     string `json:"sha256"`
	Size       int64  `json:"size"`
}

// UpdateApplier is the stage-H2 file-action surface. Runners that predate it
// (the JS broker) do not implement it, and the updater answers its honest
// pending guidance instead of guessing.
type UpdateApplier interface {
	StageUpdate(ctx context.Context, req StageUpdateRequest) (StageUpdateResult, error)
	DeployUpdate(ctx context.Context, req UpdateDeployRequest) (UpdateDeployResult, error)
	RestoreUpdate(ctx context.Context) (UpdateRestoreResult, error)
}

func (c *HostdClient) StageUpdate(ctx context.Context, req StageUpdateRequest) (StageUpdateResult, error) {
	req.Source = filepath.Clean(strings.TrimSpace(req.Source))
	if !filepath.IsAbs(req.Source) {
		return StageUpdateResult{}, errors.New("update staging requires an absolute source path")
	}
	if strings.TrimSpace(req.SHA256) == "" || req.Size <= 0 {
		return StageUpdateResult{}, errors.New("update staging requires a sha256 checksum and size")
	}
	raw, err := c.call(ctx, hostops.ActionStageServerBinary, map[string]any{
		"source": req.Source, "sha256": strings.TrimSpace(req.SHA256), "size": req.Size,
	})
	if err != nil {
		return StageUpdateResult{}, err
	}
	var res StageUpdateResult
	if err := json.Unmarshal(raw, &res); err != nil {
		return StageUpdateResult{}, fmt.Errorf("%w: unreadable stage result", ErrUnavailable)
	}
	return res, nil
}

func (c *HostdClient) DeployUpdate(ctx context.Context, req UpdateDeployRequest) (UpdateDeployResult, error) {
	req.Source = filepath.Clean(strings.TrimSpace(req.Source))
	if !filepath.IsAbs(req.Source) {
		return UpdateDeployResult{}, errors.New("update deploy requires an absolute staged source path")
	}
	// The daemon gate is mandatory (H2 review fix): refuse client-side too so a
	// missing identity never costs a round-trip to the privileged path.
	if strings.TrimSpace(req.SHA256) == "" || req.Size <= 0 {
		return UpdateDeployResult{}, errors.New("update deploy requires a sha256 checksum and size")
	}
	payload := map[string]any{"source": req.Source}
	if strings.TrimSpace(req.SHA256) != "" {
		payload["sha256"] = strings.TrimSpace(req.SHA256)
	}
	if req.Size > 0 {
		payload["size"] = req.Size
	}
	if strings.TrimSpace(req.Commit) != "" {
		payload["commit"] = strings.TrimSpace(req.Commit)
	}
	if strings.TrimSpace(req.PreviousCommit) != "" {
		payload["previousCommit"] = strings.TrimSpace(req.PreviousCommit)
	}
	raw, err := c.call(ctx, hostops.ActionDeployServerBinary, payload)
	if err != nil {
		return UpdateDeployResult{}, err
	}
	var res UpdateDeployResult
	if err := json.Unmarshal(raw, &res); err != nil {
		return UpdateDeployResult{}, fmt.Errorf("%w: unreadable deploy result", ErrUnavailable)
	}
	return res, nil
}

func (c *HostdClient) RestoreUpdate(ctx context.Context) (UpdateRestoreResult, error) {
	raw, err := c.call(ctx, hostops.ActionRestoreServerBinary, nil)
	if err != nil {
		return UpdateRestoreResult{}, err
	}
	var res UpdateRestoreResult
	if err := json.Unmarshal(raw, &res); err != nil {
		return UpdateRestoreResult{}, fmt.Errorf("%w: unreadable restore result", ErrUnavailable)
	}
	return res, nil
}

func randomHex(n int) string {
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		// crypto/rand only fails when the OS entropy source is broken; the
		// nonce degrades to a timestamp in that case, the signature still
		// binds it.
		return fmt.Sprintf("%x", time.Now().UnixNano())
	}
	return hex.EncodeToString(buf)
}
