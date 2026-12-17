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

// InspectDeploy and DeployServerBinary arrive with the file actions in stage
// H2; the daemon refuses them before that, and the client says so locally to
// keep the API mapping stable.
func (c *HostdClient) InspectDeploy(context.Context) (DeployCheck, error) {
	return DeployCheck{}, fmt.Errorf("%w: hostd deploy actions arrive in stage H2", ErrUnavailable)
}

func (c *HostdClient) DeployServerBinary(context.Context, string) (DeployResult, error) {
	return DeployResult{}, fmt.Errorf("%w: hostd deploy actions arrive in stage H2", ErrUnavailable)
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
