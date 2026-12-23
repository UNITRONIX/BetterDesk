package hostexec

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/unitronix/betterdesk-server/internal/hostops"
	"github.com/unitronix/betterdesk-server/internal/hostproto"
)

var hostdTestKey = bytes.Repeat([]byte{0x5a}, 32)

// fakeHostd mirrors the daemon's authenticate→handle→reply pipeline on the
// other end of an in-memory pipe, so the client's signing and framing are
// exercised against the real protocol functions.
func fakeHostd(t *testing.T, conn net.Conn, replyFor func(env *hostproto.Envelope) *hostproto.Reply) {
	t.Helper()
	go func() {
		defer conn.Close()
		var hdr [4]byte
		if _, err := io.ReadFull(conn, hdr[:]); err != nil {
			return
		}
		buf := make([]byte, binary.BigEndian.Uint32(hdr[:]))
		if _, err := io.ReadFull(conn, buf); err != nil {
			return
		}
		env := &hostproto.Envelope{}
		var reply *hostproto.Reply
		if err := json.Unmarshal(buf, env); err != nil {
			reply = &hostproto.Reply{Success: false, Code: "bad_envelope"}
		} else if err := hostproto.ValidateEnvelopeShape(env); err != nil {
			reply = &hostproto.Reply{Success: false, Code: "bad_envelope", Reason: err.Error()}
		} else if err := hostproto.CheckTimestamp(env.TS, time.Now()); err != nil {
			reply = &hostproto.Reply{Success: false, Code: "stale_timestamp"}
		} else {
			canonical, _ := hostproto.CanonicalRequest(env.ID, env.Action, env.TS, env.Nonce, env.Payload)
			if !hostproto.Verify(hostdTestKey, canonical, env.Sig) {
				reply = &hostproto.Reply{Success: false, Code: "bad_signature"}
			} else {
				reply = replyFor(env)
			}
		}
		if reply == nil {
			reply = &hostproto.Reply{Success: true}
		}
		reply.Proto = hostproto.ProtocolVersion
		reply.ID = env.ID
		out, _ := json.Marshal(reply)
		frame := make([]byte, 4+len(out))
		binary.BigEndian.PutUint32(frame, uint32(len(out)))
		copy(frame[4:], out)
		conn.Write(frame)
	}()
}

func hostdClient(conn net.Conn) *HostdClient {
	return &HostdClient{
		key:    hostdTestKey,
		socket: "test",
		command: func(ctx context.Context, socket string) (net.Conn, error) {
			return conn, nil
		},
	}
}

func pipePair(t *testing.T) (net.Conn, net.Conn) {
	t.Helper()
	client, server := net.Pipe()
	t.Cleanup(func() { client.Close(); server.Close() })
	return client, server
}

func TestHostdAvailabilityOK(t *testing.T) {
	client, srv := pipePair(t)
	fakeHostd(t, srv, func(env *hostproto.Envelope) *hostproto.Reply {
		if env.Action != "check" {
			t.Errorf("action = %s", env.Action)
		}
		res, _ := json.Marshal(map[string]any{
			"proto": 1, "version": hostproto.ProtocolVersion,
			"hostdVersion": "1.2.3", "actions": []string{"check", "restart"},
		})
		return &hostproto.Reply{Success: true, Result: res}
	})
	info, err := hostdClient(client).Availability(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !info.Applicable || !info.Available || info.Stale || info.Path != ModeHostd {
		t.Fatalf("availability = %+v", info)
	}
	if info.Version != hostproto.ProtocolVersion {
		t.Fatalf("version = %d", info.Version)
	}
}

func TestHostdAvailabilityStale(t *testing.T) {
	client, srv := pipePair(t)
	fakeHostd(t, srv, func(env *hostproto.Envelope) *hostproto.Reply {
		res, _ := json.Marshal(map[string]any{"proto": 1, "version": 0})
		return &hostproto.Reply{Success: true, Result: res}
	})
	info, err := hostdClient(client).Availability(context.Background())
	if !errors.Is(err, ErrStaleBroker) || !info.Available || !info.Stale {
		t.Fatalf("err = %v, info = %+v", err, info)
	}
}

func TestHostdRestartRoundTripAndCodes(t *testing.T) {
	client, srv := pipePair(t)
	var got struct {
		Service string `json:"service"`
	}
	fakeHostd(t, srv, func(env *hostproto.Envelope) *hostproto.Reply {
		json.Unmarshal(env.Payload, &got)
		if env.Action == "restart" && got.Service == "evil" {
			return &hostproto.Reply{Success: false, Code: "service_not_allowlisted", Reason: "service is not allowlisted for restart"}
		}
		return &hostproto.Reply{Success: true}
	})
	c := hostdClient(client)
	if err := c.Restart(context.Background(), "betterdesk-server"); err != nil {
		t.Fatalf("allowed restart: %v", err)
	}
	if got.Service != "betterdesk-server" {
		t.Fatalf("payload = %+v", got)
	}
}

func TestHostdAllowlistRefusalText(t *testing.T) {
	client, srv := pipePair(t)
	fakeHostd(t, srv, func(env *hostproto.Envelope) *hostproto.Reply {
		return &hostproto.Reply{Success: false, Code: "systemctl_failed", Reason: "Unit not found"}
	})
	err := hostdClient(client).Restart(context.Background(), "betterdesk-console")
	if err == nil || err.Error() != "Unit not found" {
		t.Fatalf("err = %v", err)
	}
	if errors.Is(err, ErrUnavailable) {
		t.Fatal("daemon refusal must not masquerade as an unreachable path")
	}
}

func TestHostdUnreachable(t *testing.T) {
	client, srv := pipePair(t)
	srv.Close()
	if err := hostdClient(client).DaemonReload(context.Background()); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("err = %v, want ErrUnavailable", err)
	}
}

func TestHostdLocalAllowlistBeforeDial(t *testing.T) {
	dialed := false
	client, srv := net.Pipe()
	defer func() { client.Close(); srv.Close() }()
	c := &HostdClient{key: hostdTestKey, command: func(context.Context, string) (net.Conn, error) {
		dialed = true
		return client, nil
	}}
	if err := c.Restart(context.Background(), "ssh"); err == nil {
		t.Fatal("non-allowlisted service accepted")
	}
	if err := c.Stop(context.Background(), "betterdesk-console"); err == nil {
		t.Fatal("console stop accepted")
	}
	if dialed {
		t.Fatal("client dialed the daemon for a locally rejected service")
	}
}

func TestHostdDeployDeferredToH2(t *testing.T) {
	c := hostdClient(&net.TCPConn{})
	if _, err := c.InspectDeploy(context.Background()); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("inspect = %v", err)
	}
	if _, err := c.DeployServerBinary(context.Background(), "/tmp/x", "abc", 3); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("deploy = %v", err)
	}
}

// fakeHostdLoop keeps the pipe open across several requests so one client can
// run a full apply sequence (inspect → deploy → restore) against it.
func fakeHostdLoop(t *testing.T, conn net.Conn, replyFor func(env *hostproto.Envelope) *hostproto.Reply) {
	t.Helper()
	go func() {
		defer conn.Close()
		for {
			var hdr [4]byte
			if _, err := io.ReadFull(conn, hdr[:]); err != nil {
				return
			}
			buf := make([]byte, binary.BigEndian.Uint32(hdr[:]))
			if _, err := io.ReadFull(conn, buf); err != nil {
				return
			}
			env := &hostproto.Envelope{}
			var reply *hostproto.Reply
			if err := json.Unmarshal(buf, env); err != nil {
				reply = &hostproto.Reply{Success: false, Code: "bad_envelope"}
			} else if err := hostproto.ValidateEnvelopeShape(env); err != nil {
				reply = &hostproto.Reply{Success: false, Code: "bad_envelope", Reason: err.Error()}
			} else if err := hostproto.CheckTimestamp(env.TS, time.Now()); err != nil {
				reply = &hostproto.Reply{Success: false, Code: "stale_timestamp"}
			} else {
				canonical, _ := hostproto.CanonicalRequest(env.ID, env.Action, env.TS, env.Nonce, env.Payload)
				if !hostproto.Verify(hostdTestKey, canonical, env.Sig) {
					reply = &hostproto.Reply{Success: false, Code: "bad_signature"}
				} else {
					reply = replyFor(env)
				}
			}
			if reply == nil {
				reply = &hostproto.Reply{Success: true}
			}
			reply.Proto = hostproto.ProtocolVersion
			reply.ID = env.ID
			out, _ := json.Marshal(reply)
			frame := make([]byte, 4+len(out))
			binary.BigEndian.PutUint32(frame, uint32(len(out)))
			copy(frame[4:], out)
			if _, err := conn.Write(frame); err != nil {
				return
			}
		}
	}()
}

func TestHostdUpdateRoundTrips(t *testing.T) {
	var lastAction string
	var lastPayload map[string]any
	replyFor := func(env *hostproto.Envelope) *hostproto.Reply {
		lastAction = env.Action
		lastPayload = map[string]any{}
		if len(env.Payload) > 0 {
			json.Unmarshal(env.Payload, &lastPayload)
		}
		switch env.Action {
		case hostops.ActionDeployServerBinaryStub:
			res, _ := json.Marshal(map[string]any{"allowed": true, "targetPath": "/usr/local/bin/betterdesk-server"})
			return &hostproto.Reply{Success: true, Result: res}
		case hostops.ActionDeployServerBinary:
			res, _ := json.Marshal(map[string]any{
				"targetPath": "/usr/local/bin/betterdesk-server", "backupPath": "/usr/local/bin/betterdesk-server.bak-1",
				"sha256": "abc", "size": 3, "commit": "c1",
			})
			return &hostproto.Reply{Success: true, Result: res}
		case hostops.ActionRestoreServerBinary:
			res, _ := json.Marshal(map[string]any{
				"targetPath": "/usr/local/bin/betterdesk-server", "restoredFrom": "/usr/local/bin/betterdesk-server.bak-1", "commit": "c0",
			})
			return &hostproto.Reply{Success: true, Result: res}
		}
		return &hostproto.Reply{Success: false, Code: "action_not_allowlisted"}
	}
	// The client closes the pipe after every reply (one request per
	// connection), so each call gets a fresh pair with its own daemon loop.
	c := &HostdClient{key: hostdTestKey, command: func(context.Context, string) (net.Conn, error) {
		clientConn, serverConn := net.Pipe()
		fakeHostdLoop(t, serverConn, replyFor)
		return clientConn, nil
	}}
	t.Cleanup(func() { /* pipes close with their requests */ })

	check, err := c.InspectDeploy(context.Background())
	if err != nil || !check.Allowed || check.TargetPath != "/usr/local/bin/betterdesk-server" {
		t.Fatalf("inspect = %+v %v", check, err)
	}

	res, err := c.DeployUpdate(context.Background(), UpdateDeployRequest{
		Source: filepath.Join(os.TempDir(), "staged-x"), SHA256: "abc", Size: 3, Commit: "c1", PreviousCommit: "c0",
	})
	if err != nil || res.BackupPath != "/usr/local/bin/betterdesk-server.bak-1" || res.Commit != "c1" {
		t.Fatalf("deploy update = %+v %v", res, err)
	}
	if lastAction != hostops.ActionDeployServerBinary {
		t.Fatalf("action = %s", lastAction)
	}
	if lastPayload["sha256"] != "abc" || lastPayload["size"] != float64(3) ||
		lastPayload["commit"] != "c1" || lastPayload["previousCommit"] != "c0" {
		t.Fatalf("deploy payload = %+v", lastPayload)
	}

	restored, err := c.RestoreUpdate(context.Background())
	if err != nil || restored.RestoredFrom != "/usr/local/bin/betterdesk-server.bak-1" || restored.Commit != "c0" {
		t.Fatalf("restore = %+v %v", restored, err)
	}

	// A relative staged source never reaches the wire.
	if _, err := c.DeployUpdate(context.Background(), UpdateDeployRequest{Source: "relative/x"}); err == nil {
		t.Fatal("relative source must be refused before dialing")
	}
}

func TestHostdSourceRefusedIsNotUnavailable(t *testing.T) {
	client, srv := pipePair(t)
	fakeHostd(t, srv, func(env *hostproto.Envelope) *hostproto.Reply {
		return &hostproto.Reply{Success: false, Code: "source_refused", Reason: "source outside the allowlisted staging prefixes"}
	})
	_, err := hostdClient(client).DeployUpdate(context.Background(), UpdateDeployRequest{
		Source: filepath.Join(os.TempDir(), "etc-passwd"), SHA256: "abc", Size: 1,
	})
	if err == nil || errors.Is(err, ErrUnavailable) {
		t.Fatalf("daemon refusal must surface as a plain error, got %v", err)
	}
	if !strings.Contains(err.Error(), "allowlisted staging prefixes") {
		t.Fatalf("refusal text lost: %v", err)
	}
}

func TestHostdDeployRequiresChecksumIdentity(t *testing.T) {
	// The mandatory gate is enforced client-side too, so a missing identity
	// never costs a round-trip to the privileged path.
	c := &HostdClient{key: hostdTestKey, command: func(context.Context, string) (net.Conn, error) {
		t.Fatal("deploy must be refused before dialing the daemon")
		return nil, errors.New("unreachable")
	}}
	if _, err := c.DeployServerBinary(context.Background(), "/tmp/x", "", 3); err == nil {
		t.Fatal("deploy without sha256 accepted")
	}
	if _, err := c.DeployServerBinary(context.Background(), "/tmp/x", "abc", 0); err == nil {
		t.Fatal("deploy without size accepted")
	}
	if _, err := c.DeployUpdate(context.Background(), UpdateDeployRequest{
		Source: "/tmp/x", SHA256: "  ", Size: 3,
	}); err == nil {
		t.Fatal("deploy update without sha256 accepted")
	}
	if _, err := c.StageUpdate(context.Background(), StageUpdateRequest{Source: "/tmp/x", SHA256: "abc"}); err == nil {
		t.Fatal("stage without size accepted")
	}
}

func TestHostdStageUpdateRoundTrip(t *testing.T) {
	var lastAction string
	var lastPayload map[string]any
	replyFor := func(env *hostproto.Envelope) *hostproto.Reply {
		lastAction = env.Action
		lastPayload = map[string]any{}
		if len(env.Payload) > 0 {
			json.Unmarshal(env.Payload, &lastPayload)
		}
		if env.Action == hostops.ActionStageServerBinary {
			res, _ := json.Marshal(map[string]any{
				"stagedPath": "/var/lib/betterdesk/updater-staging/betterdesk-server-1",
				"sha256":     "abc123", "size": 7,
			})
			return &hostproto.Reply{Success: true, Result: res}
		}
		return &hostproto.Reply{Success: false, Code: "action_not_allowlisted"}
	}
	c := &HostdClient{key: hostdTestKey, command: func(context.Context, string) (net.Conn, error) {
		clientConn, serverConn := net.Pipe()
		fakeHostdLoop(t, serverConn, replyFor)
		return clientConn, nil
	}}
	res, err := c.StageUpdate(context.Background(), StageUpdateRequest{
		Source: filepath.Join(os.TempDir(), "download-x"), SHA256: "abc123", Size: 7,
	})
	if err != nil || res.StagedPath != "/var/lib/betterdesk/updater-staging/betterdesk-server-1" || res.SHA256 != "abc123" || res.Size != 7 {
		t.Fatalf("stage update = %+v %v", res, err)
	}
	if lastAction != hostops.ActionStageServerBinary {
		t.Fatalf("action = %s", lastAction)
	}
	if lastPayload["sha256"] != "abc123" || lastPayload["size"] != float64(7) {
		t.Fatalf("stage payload = %+v", lastPayload)
	}
	// A relative source never reaches the wire.
	if _, err := c.StageUpdate(context.Background(), StageUpdateRequest{Source: "rel/x", SHA256: "abc", Size: 1}); err == nil {
		t.Fatal("relative source must be refused before dialing")
	}
}
