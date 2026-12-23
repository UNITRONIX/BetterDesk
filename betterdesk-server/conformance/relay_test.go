package conformance

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"testing"
	"time"

	pb "github.com/unitronix/betterdesk-server/proto"
)

// Server-dependent punch / relay conformance tests. Every test skips cleanly
// when the conformance server could not be built or started.

func newRelayUUID(t *testing.T) string {
	t.Helper()
	buf := make([]byte, 8)
	if _, err := rand.Read(buf); err != nil {
		t.Fatalf("relay uuid: %v", err)
	}
	return "conf-" + hex.EncodeToString(buf)
}

// registerTCPPlain registers a peer identity over a plain TCP signal session and
// returns the client (kept open; the session binding is what authorizes the
// initiator for punch/relay requests).
func registerTCPPlain(t *testing.T, srv *TestServer, ident *Identity) *SignalTCPClient {
	t.Helper()
	c, err := DialPlainSignal(srv.SignalAddr, DefaultTimeout)
	if err != nil {
		t.Fatalf("dial plain signal TCP: %v", err)
	}
	t.Cleanup(func() { c.Close() })
	rpk, err := c.RegisterPk(ident.ID, ident.UUID, ident.PK)
	if err != nil {
		t.Fatalf("RegisterPk %s: %v", ident.ID, err)
	}
	if rpk == nil || rpk.GetResult() != pb.RegisterPkResponse_OK {
		t.Fatalf("RegisterPk %s result %v, want OK", ident.ID, rpk)
	}
	return c
}

func TestRelayPairingEchoAndSignedTargetFingerprint(t *testing.T) {
	srv := requireServer(t)

	target, err := NewIdentity("")
	if err != nil {
		t.Fatalf("NewIdentity target: %v", err)
	}
	initiator, err := NewIdentity("")
	if err != nil {
		t.Fatalf("NewIdentity initiator: %v", err)
	}

	targetClient := registerTCPPlain(t, srv, target)
	initiatorClient := registerTCPPlain(t, srv, initiator)

	relayUUID := newRelayUUID(t)
	relayResp, err := initiatorClient.RequestRelay(target.ID, relayUUID)
	if err != nil {
		t.Fatalf("RequestRelay: %v", err)
	}
	if relayResp == nil {
		t.Fatal("no RelayResponse")
	}
	if relayResp.GetRefuseReason() != "" {
		t.Fatalf("RelayResponse refused: %q", relayResp.GetRefuseReason())
	}
	if relayResp.GetUuid() != relayUUID {
		t.Fatalf("RelayResponse uuid %q, want %q", relayResp.GetUuid(), relayUUID)
	}
	if relayResp.GetRelayServer() == "" {
		t.Fatal("RelayResponse carries no relay server")
	}
	// Fingerprint validation: the initiator receives the TARGET's public key in
	// the NaCl signed IdPk format and verifies it against the server key.
	idpk, err := VerifySignedIdPk(relayResp.GetPk(), srv.ServerKey, target.ID, target.PK)
	if err != nil {
		t.Fatalf("signed target IdPk verification: %v", err)
	}
	if idpk.GetId() != target.ID {
		t.Fatalf("signed IdPk id %q, want %q", idpk.GetId(), target.ID)
	}

	// The target receives the forwarded RequestRelay carrying the same uuid.
	fwd, err := targetClient.ReadMessage(15 * time.Second)
	if err != nil {
		t.Fatalf("target did not receive forwarded RequestRelay: %v", err)
	}
	fwdRelay := fwd.GetRequestRelay()
	if fwdRelay == nil {
		t.Fatalf("target received %v, want RequestRelay", fwd.GetUnion())
	}
	if fwdRelay.GetUuid() != relayUUID {
		t.Fatalf("forwarded relay uuid %q, want %q", fwdRelay.GetUuid(), relayUUID)
	}
	if len(fwdRelay.GetSocketAddr()) == 0 {
		t.Fatal("forwarded RequestRelay carries no initiator socket address")
	}

	// Both legs claim the uuid on the relay port and pair; the relay then is a
	// raw byte pipe.
	initiatorLeg, err := DialRelay(srv.RelayAddr, DefaultTimeout)
	if err != nil {
		t.Fatalf("dial relay (initiator): %v", err)
	}
	defer initiatorLeg.Close()
	targetLeg, err := DialRelay(srv.RelayAddr, DefaultTimeout)
	if err != nil {
		t.Fatalf("dial relay (target): %v", err)
	}
	defer targetLeg.Close()

	if err := initiatorLeg.Handshake(relayUUID); err != nil {
		t.Fatalf("initiator relay handshake: %v", err)
	}
	if err := targetLeg.Handshake(relayUUID); err != nil {
		t.Fatalf("target relay handshake: %v", err)
	}

	payload := []byte("conformance-relay-payload-12345")
	if err := initiatorLeg.WriteRaw(payload); err != nil {
		t.Fatalf("initiator relay write: %v", err)
	}
	got, err := targetLeg.ReadRaw(15 * time.Second)
	if err != nil {
		t.Fatalf("target relay read: %v", err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatalf("relayed bytes %q, want %q", got, payload)
	}

	ack := []byte("pong")
	if err := targetLeg.WriteRaw(ack); err != nil {
		t.Fatalf("target relay write: %v", err)
	}
	gotAck, err := initiatorLeg.ReadRaw(15 * time.Second)
	if err != nil {
		t.Fatalf("initiator relay read: %v", err)
	}
	if !bytes.Equal(gotAck, ack) {
		t.Fatalf("reverse relayed bytes %q, want %q", gotAck, ack)
	}
}

func TestRelayRejectsUnauthorizedUUID(t *testing.T) {
	srv := requireServer(t)

	leg, err := DialRelay(srv.RelayAddr, DefaultTimeout)
	if err != nil {
		t.Fatalf("dial relay: %v", err)
	}
	defer leg.Close()
	if err := leg.Handshake(newRelayUUID(t)); err != nil {
		t.Fatalf("relay handshake: %v", err)
	}
	// A uuid the signal server never authorized must not pair: the relay closes
	// the connection instead of answering.
	if _, err := leg.ReadRaw(10 * time.Second); err == nil {
		t.Fatal("unauthorized relay uuid was accepted (read succeeded)")
	}
}

func TestRelayHealthCheckFraming(t *testing.T) {
	srv := requireServer(t)

	leg, err := DialRelay(srv.RelayAddr, DefaultTimeout)
	if err != nil {
		t.Fatalf("dial relay: %v", err)
	}
	defer leg.Close()

	hc, err := leg.HandshakeHealthCheck("conformance-relay-token", DefaultTimeout)
	if err != nil {
		t.Fatalf("relay health check: %v", err)
	}
	if hc == nil || hc.GetToken() != "conformance-relay-token" {
		t.Fatalf("relay health check echo %v", hc)
	}
}

func TestPunchHoleRequestFramingUnknownTarget(t *testing.T) {
	srv := requireServer(t)

	initiator, err := NewIdentity("")
	if err != nil {
		t.Fatalf("NewIdentity: %v", err)
	}
	client := registerTCPPlain(t, srv, initiator)

	// PunchHoleRequest for a peer that never registered must be answered with a
	// framed PunchHoleResponse refusing with OFFLINE and advertising a relay
	// server — not silence and not a raw error. (The initiator is registered on
	// this session, so authorization is deterministic and the unknown-target
	// refusal code is part of the pinned contract.)
	if err := client.PunchHoleRequest("999999999"); err != nil {
		t.Fatalf("PunchHoleRequest: %v", err)
	}
	msg, err := client.ReadMessage(10 * time.Second)
	if err != nil {
		t.Fatalf("no PunchHoleResponse: %v", err)
	}
	phr := msg.GetPunchHoleResponse()
	if phr == nil {
		t.Fatalf("signal answered %v, want PunchHoleResponse", msg.GetUnion())
	}
	if phr.GetFailure() != pb.PunchHoleResponse_OFFLINE {
		t.Fatalf("unknown-target failure %v, want OFFLINE", phr.GetFailure())
	}
	if phr.GetRelayServer() == "" {
		t.Fatal("unknown-target refusal carries no relay server")
	}
}
