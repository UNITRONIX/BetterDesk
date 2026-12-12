package hostexec

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net"
	"testing"
	"time"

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
	if _, err := c.DeployServerBinary(context.Background(), "/tmp/x"); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("deploy = %v", err)
	}
}
