//go:build linux

package main

import (
	"encoding/binary"
	"encoding/json"
	"io"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/unitronix/betterdesk-server/internal/hostproto"
)

// TestSocketRoundTrip drives the real serve pipeline over a Unix socket:
// peer credentials (same uid), framing, signature checks, replay rejection,
// and the allowlisted action path.
func TestSocketRoundTrip(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "hostd.sock")
	ln, err := listenOn(path, &Config{})
	if err != nil {
		t.Skipf("unix sockets unavailable: %v", err)
	}
	defer ln.Close()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o660 {
		t.Fatalf("daemon socket mode = %o, want 660", perm)
	}
	if err := guardTransport(path); err != nil {
		t.Fatalf("own socket rejected: %v", err)
	}
	world := filepath.Join(dir, "world.sock")
	ln2, err := listenOn(world, &Config{})
	if err != nil {
		t.Fatal(err)
	}
	defer ln2.Close()
	if err := os.Chmod(world, 0o666); err != nil {
		t.Fatal(err)
	}
	if err := guardTransport(world); err == nil {
		t.Fatal("world writable socket accepted")
	}

	d, calls := newDaemon()
	d.cfg.ServiceUserUID = os.Getuid()
	nonces := hostproto.NewNonceSet(64)
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go serve(d, testKey, nonces, conn)
		}
	}()

	buf := signEnvelope(t, "daemon_reload", nil, nil)
	reply := roundTrip(t, path, buf)
	if !reply.Success || reply.Code != "" {
		t.Fatalf("signed request refused: %+v", reply)
	}
	if len(*calls) != 1 || (*calls)[0] != "daemon-reload" {
		t.Fatalf("systemctl calls = %v", *calls)
	}

	// Same envelope again: replayed.
	if reply := roundTrip(t, path, buf); reply.Success || reply.Code != "replayed" {
		t.Fatalf("replay reply = %+v", reply)
	}

	// Signed with another key: bad_signature (fresh nonce to reach that check).
	bad := signEnvelope(t, "check", nil, func(e *hostproto.Envelope) { e.Sig = "deadbeef" })
	if reply := roundTrip(t, path, bad); reply.Success || reply.Code != "bad_signature" {
		t.Fatalf("bad signature reply = %+v", reply)
	}

	// Oversized frame is refused before parsing.
	conn, err := net.Dial("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(5 * time.Second))
	hdr := make([]byte, 4)
	binary.BigEndian.PutUint32(hdr, hostproto.MaxPayloadBytes+1)
	if _, err := conn.Write(hdr); err != nil {
		t.Fatal(err)
	}
	if reply := readReply(t, conn); reply.Code != "payload_too_large" {
		t.Fatalf("oversized reply = %+v", reply)
	}
}

func roundTrip(t *testing.T, path string, envelope []byte) hostproto.Reply {
	t.Helper()
	conn, err := net.DialTimeout("unix", path, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(5 * time.Second))
	frame := make([]byte, 4+len(envelope))
	binary.BigEndian.PutUint32(frame, uint32(len(envelope)))
	copy(frame[4:], envelope)
	if _, err := conn.Write(frame); err != nil {
		t.Fatal(err)
	}
	return readReply(t, conn)
}

func readReply(t *testing.T, conn net.Conn) hostproto.Reply {
	t.Helper()
	var hdr [4]byte
	if _, err := io.ReadFull(conn, hdr[:]); err != nil {
		t.Fatalf("reply header: %v", err)
	}
	buf := make([]byte, binary.BigEndian.Uint32(hdr[:]))
	if _, err := io.ReadFull(conn, buf); err != nil {
		t.Fatalf("reply body: %v", err)
	}
	var reply hostproto.Reply
	if err := json.Unmarshal(buf, &reply); err != nil {
		t.Fatalf("reply json: %v", err)
	}
	return reply
}
