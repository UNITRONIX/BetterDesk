package conformance

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strings"

	"golang.org/x/crypto/curve25519"
	"golang.org/x/crypto/nacl/box"
	"golang.org/x/crypto/nacl/secretbox"
)

// This file implements the wire primitives independently of the server's codec
// package: a reference client that only reuses server helpers would prove nothing
// about the contract. framing_test.go cross-checks these primitives against
// betterdesk-server/codec in both directions.

// ---- BytesCodec variable-length framing (TCP) ----

// encodeHeader builds the RustDesk BytesCodec variable-length header:
// bottom 2 bits of the first byte = (header length - 1); the little-endian value
// formed by the header bytes, shifted right by 2, is the payload length.
//
//	1-byte header: payload ≤ 63 B          2-byte: payload ≤ 16383 B
//	3-byte header: payload ≤ 4194303 B     4-byte: payload ≤ 1073741823 B
func encodeHeader(payloadLen int) ([]byte, error) {
	if payloadLen < 0 {
		return nil, fmt.Errorf("conformance: negative payload length %d", payloadLen)
	}
	switch {
	case payloadLen <= 0x3F:
		return []byte{byte(payloadLen << 2)}, nil
	case payloadLen <= 0x3FFF:
		val := uint16(payloadLen<<2) | 0x01
		buf := make([]byte, 2)
		binary.LittleEndian.PutUint16(buf, val)
		return buf, nil
	case payloadLen <= 0x3FFFFF:
		val := uint32(payloadLen<<2) | 0x02
		buf := make([]byte, 4)
		binary.LittleEndian.PutUint32(buf, val)
		return buf[:3], nil
	case payloadLen <= 0x3FFFFFFF:
		val := uint32(payloadLen<<2) | 0x03
		buf := make([]byte, 4)
		binary.LittleEndian.PutUint32(buf, val)
		return buf, nil
	default:
		return nil, fmt.Errorf("conformance: payload length %d exceeds codec maximum", payloadLen)
	}
}

// writePlainFrame writes one BytesCodec-framed payload to a TCP connection.
func writePlainFrame(conn net.Conn, payload []byte) error {
	header, err := encodeHeader(len(payload))
	if err != nil {
		return err
	}
	if len(payload) == 0 {
		_, err = conn.Write(header)
		return err
	}
	bufs := net.Buffers{header, payload}
	_, err = bufs.WriteTo(conn)
	return err
}

// readRawBytesFramed reads one BytesCodec-framed payload, enforcing maxLen.
func readRawBytesFramed(conn net.Conn, maxLen int) ([]byte, error) {
	var first [1]byte
	if _, err := io.ReadFull(conn, first[:]); err != nil {
		return nil, err
	}
	headerLen := int(first[0]&0x03) + 1
	rest := make([]byte, headerLen-1)
	if headerLen > 1 {
		if _, err := io.ReadFull(conn, rest); err != nil {
			return nil, err
		}
	}
	all := append(append([]byte{}, first[0]), rest...)
	var value uint32
	for i := 0; i < headerLen && i < 4; i++ {
		value |= uint32(all[i]) << (8 * uint(i))
	}
	payloadLen := int(value >> 2)
	if payloadLen > maxLen {
		return nil, fmt.Errorf("conformance: frame payload %d exceeds limit %d", payloadLen, maxLen)
	}
	payload := make([]byte, payloadLen)
	if payloadLen > 0 {
		if _, err := io.ReadFull(conn, payload); err != nil {
			return nil, err
		}
	}
	return payload, nil
}

// ---- Secure session primitives ----

// boxSeal encrypts plaintext with NaCl box (anonymous sender = client ephemeral
// keypair), matching the server's box.Open(nil, ct, nonce, clientPub, curvePriv).
func boxSeal(out, plaintext []byte, nonce *[24]byte, theirPublic, myPrivate *[32]byte) []byte {
	return box.Seal(out, plaintext, nonce, theirPublic, myPrivate)
}

func secretboxSeal(out, plaintext []byte, nonce *[24]byte, key *[32]byte) []byte {
	return secretbox.Seal(out, plaintext, nonce, key)
}

func secretboxOpen(out, ciphertext []byte, nonce *[24]byte, key *[32]byte) ([]byte, bool) {
	return secretbox.Open(out, ciphertext, nonce, key)
}

// makeNonce builds the RustDesk-convention 24-byte secretbox nonce:
// [u64 LE counter][16 zero bytes]. Counters pre-increment: first message = 1.
func makeNonce(counter uint64) [24]byte {
	var nonce [24]byte
	binary.LittleEndian.PutUint64(nonce[:8], counter)
	return nonce
}

// generateX25519KeyPair returns a fresh ephemeral Curve25519 keypair.
func generateX25519KeyPair() (private, public [32]byte, err error) {
	if _, err = io.ReadFull(rand.Reader, private[:]); err != nil {
		return
	}
	pub, err := curve25519.X25519(private[:], curve25519.Basepoint)
	if err != nil {
		return private, public, err
	}
	copy(public[:], pub)
	return
}

func readRandom(buf []byte) (int, error) { return rand.Read(buf) }

// LoadServerKeyPair loads the BetterDesk server Ed25519 public key from the key
// file the server was started with (base64-encoded 64-byte private key at
// basePath). It never generates keys: a reference client must fail when the key
// is absent rather than invent a fingerprint.
func LoadServerKeyPair(basePath string) (ed25519.PublicKey, error) {
	data, err := os.ReadFile(basePath)
	if err != nil {
		return nil, fmt.Errorf("conformance: read server key file: %w", err)
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(data)))
	if err != nil {
		return nil, fmt.Errorf("conformance: server key file is not base64: %w", err)
	}
	if len(raw) != ed25519.PrivateKeySize {
		return nil, fmt.Errorf("conformance: server private key is %d bytes (expected %d)", len(raw), ed25519.PrivateKeySize)
	}
	priv := ed25519.PrivateKey(raw)
	pub, ok := priv.Public().(ed25519.PublicKey)
	if !ok {
		return nil, errors.New("conformance: server key does not derive an Ed25519 public key")
	}
	return pub, nil
}
