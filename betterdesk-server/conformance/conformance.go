// Package conformance is the BetterDesk reference client for the RustDesk-compatible
// rendezvous wire protocol spoken by the BetterDesk signal (ID) and relay servers.
//
// It encodes the wire-level contract a stock RustDesk client relies on, so both the
// server team and client-side work can test against one implementation:
//
//   - Framing ("magic"): hbb_common BytesCodec variable-length headers on TCP/UDP
//     rendezvous and relay control messages, raw protobuf per WebSocket binary frame,
//     and unframed protobuf datagrams on UDP (see betterdesk-server/codec).
//   - Handshake: the server opens every TCP signal connection with a KeyExchange frame
//     carrying a libsodium-style combined blob [64-byte Ed25519 signature][32-byte
//     Curve25519 public key]. A client that answers with KeyExchange{keys:[ephemeral
//     X25519 pubkey (32 B), NaCl-box-encrypted 32 B symmetric key (48 B)] gets a
//     secretbox-encrypted session (pre-increment nonce counter, first message nonce=1).
//     A client that sends any other first message keeps a plain session.
//   - registerPeer / heartbeat: RegisterPeer{id, serial} → RegisterPeerResponse{request_pk};
//     repeated RegisterPeer with the same id is the ~12 s heartbeat (keep_alive from
//     RegisterPkResponse suggests 12 s).
//   - Identity ("fingerprint validation"): RegisterPk{id, uuid, pk} binds a device key;
//     the identity is immutable (UUID_MISMATCH / NOT_SUPPORT on divergence). The server
//     signs peer keys for the client's E2E verification as NaCl combined
//     [64-byte Ed25519 signature][IdPk{id, pk} protobuf] — verify with VerifySignedIdPk
//     against the server key (RustDesk "key" string).
//   - punch / relay request framing: PunchHoleRequest / PunchHoleSent / PunchHoleResponse
//     and RequestRelay → RelayResponse{uuid, relay_server, signed target pk}; both legs
//     then connect to the relay port and send RequestRelay{uuid}; after pairing the relay
//     is a raw byte pipe (no further framing). Unauthorized relay UUIDs are rejected.
//
// The client types here are intentionally dependency-light and reusable: the
// clients/betterdesk-support controller workspace imports this package as its C0
// conformance primitive layer (see that workspace's README for milestone status).
//
// Server-dependent tests live in this package too (harness_test.go, signal_test.go,
// relay_test.go); they skip cleanly when the server binary cannot be built or started.
// Run them with:
//
//	cd betterdesk-server && go test ./conformance/... -count=1
package conformance

import (
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"math/big"
	"time"

	pb "github.com/unitronix/betterdesk-server/proto"
	"google.golang.org/protobuf/proto"
)

// DefaultTimeout is the default per-operation timeout used by the reference client.
const DefaultTimeout = 10 * time.Second

// ErrNoResponse reports that the server did not answer within the deadline. The
// BetterDesk signal server stays silent for rejected registrations (invalid ID
// format, banned peer, rate limit), so a timeout is a valid rejection signal.
var ErrNoResponse = errors.New("conformance: no response from server")

// Identity is one client device identity on the wire: peer ID plus the machine
// UUID and the Ed25519 public key bytes RustDesk registers via RegisterPk.
type Identity struct {
	ID   string
	UUID []byte // machine UUID bytes as sent on the wire (16 bytes, RustDesk convention)
	PK   []byte // Ed25519 public key bytes (32 bytes)
}

const peerIDAlphabet = "0123456789"

// NewPeerID returns a random numeric peer ID within the server-validated format
// (6-16 chars of [A-Za-z0-9_-], per signal peerIDRegexp).
func NewPeerID() (string, error) {
	n, err := rand.Int(rand.Reader, big.NewInt(900000000)) // 9 digits
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%09d", n.Int64()), nil
}

// NewIdentity returns a fresh identity with the given ID (generated when empty),
// a random 16-byte UUID and a random 32-byte key placeholder. Callers that want a
// real Ed25519 keypair can replace PK with crypto.GenerateKeyPair output.
func NewIdentity(id string) (*Identity, error) {
	if id == "" {
		generated, err := NewPeerID()
		if err != nil {
			return nil, err
		}
		id = generated
	}
	uuid := make([]byte, 16)
	if _, err := io.ReadFull(rand.Reader, uuid); err != nil {
		return nil, err
	}
	pk := make([]byte, 32)
	if _, err := io.ReadFull(rand.Reader, pk); err != nil {
		return nil, err
	}
	return &Identity{ID: id, UUID: uuid, PK: pk}, nil
}

// SignedIdPkLen is the length of the Ed25519 signature prefix in the NaCl
// combined format used for signed IdPk blobs and signed KeyExchange public keys.
const SignedIdPkLen = ed25519.SignatureSize // 64

// VerifySignedIdPk validates a server-signed IdPk blob in RustDesk NaCl combined
// format: [64-byte detached Ed25519 signature][marshaled IdPk protobuf]. The
// signature is taken over the IdPk protobuf bytes; the client then checks that the
// payload carries the expected peer ID and public key (the "key fingerprint"
// shown by RustDesk clients).
func VerifySignedIdPk(signed []byte, serverPub ed25519.PublicKey, wantID string, wantPK []byte) (*pb.IdPk, error) {
	if len(signed) < SignedIdPkLen {
		return nil, fmt.Errorf("conformance: signed IdPk too short (%d bytes)", len(signed))
	}
	sig := signed[:SignedIdPkLen]
	payload := signed[SignedIdPkLen:]
	if !ed25519.Verify(serverPub, payload, sig) {
		return nil, errors.New("conformance: signed IdPk signature verification failed")
	}
	idpk := &pb.IdPk{}
	if err := proto.Unmarshal(payload, idpk); err != nil {
		return nil, fmt.Errorf("conformance: IdPk unmarshal: %w", err)
	}
	if idpk.Id != wantID {
		return nil, fmt.Errorf("conformance: IdPk id %q != expected %q", idpk.Id, wantID)
	}
	if len(idpk.Pk) != len(wantPK) {
		return nil, fmt.Errorf("conformance: IdPk pk length %d != expected %d", len(idpk.Pk), len(wantPK))
	}
	for i := range wantPK {
		if idpk.Pk[i] != wantPK[i] {
			return nil, errors.New("conformance: IdPk pk mismatch")
		}
	}
	return idpk, nil
}

// VerifyKeyExchangeSignature validates the server's signed Curve25519 public key
// from the TCP signal KeyExchange frame: keys[0] is
// [64-byte Ed25519 signature over the 32-byte Curve25519 public key][32-byte key].
// It returns the verified Curve25519 public key.
func VerifyKeyExchangeSignature(signedPubKey []byte, serverPub ed25519.PublicKey) ([32]byte, error) {
	var curvePub [32]byte
	if len(signedPubKey) != SignedIdPkLen+32 {
		return curvePub, fmt.Errorf("conformance: signed KeyExchange key is %d bytes (expected %d)",
			len(signedPubKey), SignedIdPkLen+32)
	}
	sig := signedPubKey[:SignedIdPkLen]
	copy(curvePub[:], signedPubKey[SignedIdPkLen:])
	if !ed25519.Verify(serverPub, curvePub[:], sig) {
		return curvePub, errors.New("conformance: KeyExchange signature verification failed (server key mismatch)")
	}
	return curvePub, nil
}
