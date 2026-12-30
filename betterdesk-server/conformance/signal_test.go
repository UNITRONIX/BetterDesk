package conformance

import (
	"bytes"
	"context"
	"testing"
	"time"

	pb "github.com/unitronix/betterdesk-server/proto"
)

// Server-dependent signal (ID server) conformance tests. Every test skips
// cleanly when the conformance server could not be built or started.

func TestSignalUDPRegisterPeerAndHeartbeat(t *testing.T) {
	srv := requireServer(t)
	ident, err := NewIdentity("")
	if err != nil {
		t.Fatalf("NewIdentity: %v", err)
	}

	c, err := DialSignalUDP(srv.SignalAddr, DefaultTimeout)
	if err != nil {
		t.Fatalf("dial signal UDP: %v", err)
	}
	defer c.Close()

	// First heartbeat for an unknown peer: the server asks for the key.
	rpr, err := c.RegisterPeer(ident.ID, 1)
	if err != nil {
		t.Fatalf("RegisterPeer: %v", err)
	}
	if rpr == nil {
		t.Fatal("no RegisterPeerResponse")
	}
	if !rpr.GetRequestPk() {
		t.Fatalf("request_pk=%v for a fresh peer, want true", rpr.GetRequestPk())
	}

	// Key registration binds the fingerprint and suggests the 12 s heartbeat.
	rpk, err := c.RegisterPk(ident.ID, ident.UUID, ident.PK)
	if err != nil {
		t.Fatalf("RegisterPk: %v", err)
	}
	if rpk == nil || rpk.GetResult() != pb.RegisterPkResponse_OK {
		t.Fatalf("RegisterPk result %v, want OK", rpk)
	}
	if rpk.GetKeepAlive() != 12 {
		t.Fatalf("keep_alive=%d, want 12", rpk.GetKeepAlive())
	}

	// Heartbeat with the same id: no key request anymore.
	rpr2, err := c.RegisterPeer(ident.ID, 2)
	if err != nil {
		t.Fatalf("heartbeat RegisterPeer: %v", err)
	}
	if rpr2 == nil {
		t.Fatal("no heartbeat response")
	}
	if rpr2.GetRequestPk() {
		t.Fatal("request_pk=true on heartbeat of a registered peer, want false")
	}
}

func TestSignalWSRegisterPeerFraming(t *testing.T) {
	srv := requireServer(t)
	ident, err := NewIdentity("")
	if err != nil {
		t.Fatalf("NewIdentity: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	c, err := DialSignalWS(ctx, srv.SignalWSURL, DefaultTimeout)
	if err != nil {
		t.Fatalf("dial signal WS: %v", err)
	}
	defer c.Close()

	rpr, err := c.RegisterPeer(ident.ID, 1)
	if err != nil {
		t.Fatalf("WS RegisterPeer: %v", err)
	}
	if rpr == nil || !rpr.GetRequestPk() {
		t.Fatalf("WS RegisterPeerResponse %v, want request_pk=true", rpr)
	}

	rpk, err := c.RegisterPk(ident.ID, ident.UUID, ident.PK)
	if err != nil {
		t.Fatalf("WS RegisterPk: %v", err)
	}
	if rpk == nil || rpk.GetResult() != pb.RegisterPkResponse_OK {
		t.Fatalf("WS RegisterPk result %v, want OK", rpk)
	}

	// Health check framing: the echoed token proves one-protobuf-per-frame.
	hc, err := c.HealthCheck("conformance-ws-token")
	if err != nil {
		t.Fatalf("WS HealthCheck: %v", err)
	}
	if hc == nil || hc.GetToken() != "conformance-ws-token" {
		t.Fatalf("WS HealthCheck echo %v", hc)
	}
}

func TestSignalTCPPlainRegisterPkFingerprintRejections(t *testing.T) {
	srv := requireServer(t)

	// Baseline: first key registration succeeds over a plain TCP session.
	first, err := NewIdentity("")
	if err != nil {
		t.Fatalf("NewIdentity: %v", err)
	}
	c, err := DialPlainSignal(srv.SignalAddr, DefaultTimeout)
	if err != nil {
		t.Fatalf("dial plain signal TCP: %v", err)
	}
	defer c.Close()
	rpk, err := c.RegisterPk(first.ID, first.UUID, first.PK)
	if err != nil {
		t.Fatalf("RegisterPk: %v", err)
	}
	if rpk == nil || rpk.GetResult() != pb.RegisterPkResponse_OK {
		t.Fatalf("RegisterPk result %v, want OK", rpk)
	}

	// The stored identity is immutable: a different UUID for the same id is a
	// UUID_MISMATCH.
	c2, err := DialPlainSignal(srv.SignalAddr, DefaultTimeout)
	if err != nil {
		t.Fatalf("dial plain signal TCP (2): %v", err)
	}
	defer c2.Close()
	otherUUID := make([]byte, 16)
	otherUUID[0] = 0xAA
	rpk2, err := c2.RegisterPk(first.ID, otherUUID, first.PK)
	if err != nil {
		t.Fatalf("RegisterPk with foreign UUID: %v", err)
	}
	if rpk2 == nil || rpk2.GetResult() != pb.RegisterPkResponse_UUID_MISMATCH {
		t.Fatalf("foreign UUID result %v, want UUID_MISMATCH", rpk2)
	}

	// A different PK under the same UUID is rejected outright.
	c3, err := DialPlainSignal(srv.SignalAddr, DefaultTimeout)
	if err != nil {
		t.Fatalf("dial plain signal TCP (3): %v", err)
	}
	defer c3.Close()
	rpk3, err := c3.RegisterPk(first.ID, first.UUID, bytes.Repeat([]byte{0x5A}, 32))
	if err != nil {
		t.Fatalf("RegisterPk with foreign PK: %v", err)
	}
	if rpk3 == nil || rpk3.GetResult() != pb.RegisterPkResponse_NOT_SUPPORT {
		t.Fatalf("foreign PK result %v, want NOT_SUPPORT", rpk3)
	}

	// Invalid peer ID format is rejected without leaking a different code.
	c4, err := DialPlainSignal(srv.SignalAddr, DefaultTimeout)
	if err != nil {
		t.Fatalf("dial plain signal TCP (4): %v", err)
	}
	defer c4.Close()
	rpk4, err := c4.RegisterPk("no!", []byte{1, 2}, make([]byte, 32))
	if err != nil {
		t.Fatalf("RegisterPk with invalid id: %v", err)
	}
	if rpk4 == nil || rpk4.GetResult() != pb.RegisterPkResponse_INVALID_ID_FORMAT {
		t.Fatalf("invalid id result %v, want INVALID_ID_FORMAT", rpk4)
	}
}

func TestSignalTCPPlainRegisterPkInvalidIDRefused(t *testing.T) {
	srv := requireServer(t)
	c, err := DialPlainSignal(srv.SignalAddr, DefaultTimeout)
	if err != nil {
		t.Fatalf("dial plain signal TCP: %v", err)
	}
	defer c.Close()
	rpk, err := c.RegisterPk("", make([]byte, 16), make([]byte, 32))
	if err != nil {
		t.Fatalf("RegisterPk with empty id: %v", err)
	}
	if rpk == nil || rpk.GetResult() == pb.RegisterPkResponse_OK {
		t.Fatalf("empty id result %v, want a refusal", rpk)
	}
}

func TestSignalSecureTCPHandshakeAndRegisterPk(t *testing.T) {
	srv := requireServer(t)
	ident, err := NewIdentity("")
	if err != nil {
		t.Fatalf("NewIdentity: %v", err)
	}

	// NewSecureClient verifies the server's signed Curve25519 KeyExchange key
	// against the server fingerprint; a wrong key must be refused.
	if _, err := DialSecureSignal(srv.SignalAddr, make([]byte, 32), DefaultTimeout); err == nil {
		t.Fatal("secure handshake accepted an arbitrary 32-byte key")
	}

	c, err := DialSecureSignal(srv.SignalAddr, srv.ServerKey, DefaultTimeout)
	if err != nil {
		t.Fatalf("secure signal dial: %v", err)
	}
	defer c.Close()
	if c.Transport() != "tcp-secure" {
		t.Fatalf("transport %q, want tcp-secure", c.Transport())
	}
	rpk, err := c.RegisterPk(ident.ID, ident.UUID, ident.PK)
	if err != nil {
		t.Fatalf("encrypted RegisterPk: %v", err)
	}
	if rpk == nil || rpk.GetResult() != pb.RegisterPkResponse_OK {
		t.Fatalf("encrypted RegisterPk result %v, want OK", rpk)
	}
	if rpk.GetKeepAlive() != 12 {
		t.Fatalf("keep_alive=%d, want 12", rpk.GetKeepAlive())
	}

	// The RegisterPeer method documents the TCP contract explicitly.
	if _, err := c.RegisterPeer(ident.ID, 1); err != ErrRegisterPeerUnansweredOnTCP {
		t.Fatalf("RegisterPeer on TCP returned %v, want ErrRegisterPeerUnansweredOnTCP", err)
	}
}

func TestSignalHealthCheckTCP(t *testing.T) {
	srv := requireServer(t)
	c, err := DialPlainSignal(srv.SignalAddr, DefaultTimeout)
	if err != nil {
		t.Fatalf("dial plain signal TCP: %v", err)
	}
	defer c.Close()

	hc, err := c.HealthCheck("conformance-tcp-token")
	if err != nil {
		t.Fatalf("HealthCheck: %v", err)
	}
	if hc == nil || hc.GetToken() != "conformance-tcp-token" {
		t.Fatalf("HealthCheck echo %v", hc)
	}
}
