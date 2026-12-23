package conformance

import (
	"crypto/ed25519"
	"net"
	"testing"
	"time"

	"github.com/unitronix/betterdesk-server/codec"
	"github.com/unitronix/betterdesk-server/crypto"
	pb "github.com/unitronix/betterdesk-server/proto"
	"google.golang.org/protobuf/proto"
)

// These tests need no server: they pin the wire-level contract itself
// (BytesCodec framing, UDP raw protobuf, signed key blobs, secure handshake)
// and cross-check the conformance primitives against the server's codec.

func TestBytesCodecHeaderBoundaries(t *testing.T) {
	cases := []struct {
		payloadLen int
		headerLen  int
	}{
		{0, 1},
		{1, 1},
		{63, 1},
		{64, 2},
		{16383, 2},
		{16384, 3},
		{4194303, 3},
		{4194304, 4},
	}
	for _, tc := range cases {
		got, err := encodeHeader(tc.payloadLen)
		if err != nil {
			t.Fatalf("encodeHeader(%d): %v", tc.payloadLen, err)
		}
		if len(got) != tc.headerLen {
			t.Errorf("payload %d: header length %d, want %d", tc.payloadLen, len(got), tc.headerLen)
		}
		if int(got[0]&0x03)+1 != tc.headerLen {
			t.Errorf("payload %d: bottom bits encode header length %d, want %d",
				tc.payloadLen, int(got[0]&0x03)+1, tc.headerLen)
		}
		// The server-side encoder must agree byte for byte.
		want := codec.EncodeHeader(tc.payloadLen)
		if len(want) != len(got) {
			t.Fatalf("payload %d: codec header %v != conformance header %v", tc.payloadLen, want, got)
		}
		for i := range want {
			if want[i] != got[i] {
				t.Fatalf("payload %d: codec header %v != conformance header %v", tc.payloadLen, want, got)
			}
		}
	}
}

func TestBytesCodecFrameRoundTrip(t *testing.T) {
	payload := []byte("rendezvous-frame-payload")
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()

	go func() {
		if err := writePlainFrame(client, payload); err != nil {
			t.Errorf("writePlainFrame: %v", err)
		}
	}()
	got, err := codec.ReadRawBytes(server, 5*time.Second)
	if err != nil {
		t.Fatalf("codec.ReadRawBytes could not read conformance frame: %v", err)
	}
	if string(got) != string(payload) {
		t.Fatalf("round trip payload %q, want %q", got, payload)
	}

	// Reverse direction: server frames, conformance client reads.
	go func() {
		if err := codec.WriteRawBytes(client, payload); err != nil {
			t.Errorf("codec.WriteRawBytes: %v", err)
		}
	}()
	got2, err := readRawBytesFramed(server, 64*1024)
	if err != nil {
		t.Fatalf("readRawBytesFramed could not read codec frame: %v", err)
	}
	if string(got2) != string(payload) {
		t.Fatalf("reverse round trip payload %q, want %q", got2, payload)
	}
}

func TestUDPFrameIsRawProtobuf(t *testing.T) {
	msg := &pb.RendezvousMessage{Union: &pb.RendezvousMessage_RegisterPeer{
		RegisterPeer: &pb.RegisterPeer{Id: "123456789", Serial: 1},
	}}
	encoded, err := codec.EncodeUDP(msg)
	if err != nil {
		t.Fatalf("EncodeUDP: %v", err)
	}
	direct, err := proto.Marshal(msg)
	if err != nil {
		t.Fatalf("proto.Marshal: %v", err)
	}
	if len(encoded) != len(direct) {
		t.Fatalf("UDP encoding length %d != raw protobuf length %d", len(encoded), len(direct))
	}
	for i := range direct {
		if encoded[i] != direct[i] {
			t.Fatal("UDP encoding differs from raw protobuf (no framing expected)")
		}
	}
	decoded, err := codec.DecodeUDP(encoded)
	if err != nil {
		t.Fatalf("DecodeUDP: %v", err)
	}
	if decoded.GetRegisterPeer().GetId() != "123456789" {
		t.Fatalf("decoded id %q", decoded.GetRegisterPeer().GetId())
	}
}

func TestVerifySignedIdPk(t *testing.T) {
	kp, err := crypto.GenerateKeyPair()
	if err != nil {
		t.Fatalf("GenerateKeyPair: %v", err)
	}
	pk := make([]byte, 32)
	for i := range pk {
		pk[i] = byte(i + 1)
	}
	signed, err := kp.SignIdPk("target-id", pk)
	if err != nil {
		t.Fatalf("SignIdPk: %v", err)
	}
	if len(signed) < SignedIdPkLen {
		t.Fatalf("signed blob %d bytes, want at least %d", len(signed), SignedIdPkLen)
	}

	idpk, err := VerifySignedIdPk(signed, kp.PublicKey, "target-id", pk)
	if err != nil {
		t.Fatalf("VerifySignedIdPk: %v", err)
	}
	if idpk.GetId() != "target-id" {
		t.Fatalf("idpk id %q", idpk.GetId())
	}

	// Wrong ID, wrong PK, tampered signature and wrong server key must all fail.
	if _, err := VerifySignedIdPk(signed, kp.PublicKey, "other-id", pk); err == nil {
		t.Fatal("wrong id accepted")
	}
	wrongPK := make([]byte, 32)
	if _, err := VerifySignedIdPk(signed, kp.PublicKey, "target-id", wrongPK); err == nil {
		t.Fatal("wrong pk accepted")
	}
	tampered := append([]byte(nil), signed...)
	tampered[SignedIdPkLen] ^= 0xFF
	if _, err := VerifySignedIdPk(tampered, kp.PublicKey, "target-id", pk); err == nil {
		t.Fatal("tampered payload accepted")
	}
	tamperedSig := append([]byte(nil), signed...)
	tamperedSig[0] ^= 0xFF
	if _, err := VerifySignedIdPk(tamperedSig, kp.PublicKey, "target-id", pk); err == nil {
		t.Fatal("tampered signature accepted")
	}
	other, err := crypto.GenerateKeyPair()
	if err != nil {
		t.Fatalf("GenerateKeyPair: %v", err)
	}
	if _, err := VerifySignedIdPk(signed, other.PublicKey, "target-id", pk); err == nil {
		t.Fatal("foreign server key accepted")
	}
	if _, err := VerifySignedIdPk(signed[:SignedIdPkLen-1], kp.PublicKey, "target-id", pk); err == nil {
		t.Fatal("truncated blob accepted")
	}
}

func TestVerifyKeyExchangeSignature(t *testing.T) {
	kp, err := crypto.GenerateKeyPair()
	if err != nil {
		t.Fatalf("GenerateKeyPair: %v", err)
	}
	// Rebuild exactly what the server sends: sign the derived Curve25519 public
	// key with the Ed25519 identity key, concatenated NaCl-style.
	curvePub, err := crypto.Ed25519ToCurve25519PublicKey(kp.PrivateKey)
	if err != nil {
		t.Fatalf("derive curve public key: %v", err)
	}
	signedPub := make([]byte, 0, 96)
	sig := ed25519.Sign(kp.PrivateKey, curvePub[:])
	signedPub = append(signedPub, sig...)
	signedPub = append(signedPub, curvePub[:]...)

	got, err := VerifyKeyExchangeSignature(signedPub, kp.PublicKey)
	if err != nil {
		t.Fatalf("VerifyKeyExchangeSignature: %v", err)
	}
	if got != curvePub {
		t.Fatalf("verified curve pubkey %x, want %x", got, curvePub)
	}

	bad := append([]byte(nil), signedPub...)
	bad[0] ^= 0xFF
	if _, err := VerifyKeyExchangeSignature(bad, kp.PublicKey); err == nil {
		t.Fatal("tampered KeyExchange signature accepted")
	}
	other, err := crypto.GenerateKeyPair()
	if err != nil {
		t.Fatalf("GenerateKeyPair: %v", err)
	}
	if _, err := VerifyKeyExchangeSignature(signedPub, other.PublicKey); err == nil {
		t.Fatal("foreign server key accepted for KeyExchange")
	}
	if _, err := VerifyKeyExchangeSignature(signedPub[:95], kp.PublicKey); err == nil {
		t.Fatal("short KeyExchange key accepted")
	}
}

// TestSecureHandshakeWithServerNegotiator runs the conformance client handshake
// against the server's own NegotiateSecureTCP over an in-memory pipe and checks
// encrypted message flow in both directions (secretbox framing, nonce order).
func TestSecureHandshakeWithServerNegotiator(t *testing.T) {
	kp, err := crypto.GenerateKeyPair()
	if err != nil {
		t.Fatalf("GenerateKeyPair: %v", err)
	}
	serverEnd, clientEnd := net.Pipe()
	defer serverEnd.Close()
	defer clientEnd.Close()

	type handshakeResult struct {
		secure bool
		msg    *pb.RendezvousMessage
		err    error
	}
	done := make(chan handshakeResult, 1)
	go func() {
		res, err := crypto.NegotiateSecureTCP(serverEnd, kp.PrivateKey)
		if err != nil {
			done <- handshakeResult{err: err}
			return
		}
		if !res.Secure {
			done <- handshakeResult{secure: false}
			return
		}
		msg, err := res.SecureConn.ReadMessage(10 * time.Second)
		if err != nil {
			done <- handshakeResult{secure: true, err: err}
			return
		}
		done <- handshakeResult{secure: true, msg: msg}
		// Answer so the client's round trip completes: this also proves the
		// server's secretbox framing decrypts/verifies on the client side.
		resp := &pb.RendezvousMessage{Union: &pb.RendezvousMessage_RegisterPkResponse{
			RegisterPkResponse: &pb.RegisterPkResponse{Result: pb.RegisterPkResponse_OK, KeepAlive: 12},
		}}
		if err := res.SecureConn.WriteMessage(resp); err != nil {
			t.Errorf("server secure write: %v", err)
		}
	}()

	client, err := NewSecureClient(clientEnd, kp.PublicKey, 10*time.Second)
	if err != nil {
		t.Fatalf("NewSecureClient handshake: %v", err)
	}
	if client.Transport() != "tcp-secure" {
		t.Fatalf("transport %q", client.Transport())
	}

	ident, err := NewIdentity("conform-client")
	if err != nil {
		t.Fatalf("NewIdentity: %v", err)
	}
	rpk, err := client.RegisterPk(ident.ID, ident.UUID, ident.PK)
	if err != nil {
		t.Fatalf("encrypted RegisterPk round trip: %v", err)
	}
	if rpk == nil {
		t.Fatal("no RegisterPkResponse decoded on the encrypted channel")
	}
	if rpk.GetResult() != pb.RegisterPkResponse_OK {
		t.Fatalf("encrypted RegisterPk result %v, want OK", rpk.GetResult())
	}
	if rpk.GetKeepAlive() != 12 {
		t.Fatalf("keep_alive %d, want 12", rpk.GetKeepAlive())
	}

	res := <-done
	if res.err != nil {
		t.Fatalf("server side: %v", res.err)
	}
	if !res.secure {
		t.Fatal("server did not negotiate a secure session")
	}
	gotPK := res.msg.GetRegisterPk()
	if gotPK == nil || gotPK.GetId() != ident.ID {
		t.Fatalf("server decoded %v, want RegisterPk for %s", res.msg.GetUnion(), ident.ID)
	}
	client.Close()
}

// TestSecureHandshakeRejectsWrongServerKey checks the fingerprint gate: a client
// configured with the wrong server key must refuse the session.
func TestSecureHandshakeRejectsWrongServerKey(t *testing.T) {
	kp, err := crypto.GenerateKeyPair()
	if err != nil {
		t.Fatalf("GenerateKeyPair: %v", err)
	}
	wrong, err := crypto.GenerateKeyPair()
	if err != nil {
		t.Fatalf("GenerateKeyPair: %v", err)
	}
	serverEnd, clientEnd := net.Pipe()
	defer serverEnd.Close()
	defer clientEnd.Close()

	go func() {
		_, _ = crypto.NegotiateSecureTCP(serverEnd, kp.PrivateKey)
	}()

	if _, err := NewSecureClient(clientEnd, wrong.PublicKey, 5*time.Second); err == nil {
		t.Fatal("handshake accepted a foreign server key")
	}
}
