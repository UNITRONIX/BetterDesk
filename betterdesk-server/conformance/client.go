package conformance

import (
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"net"
	"sync"
	"time"

	"github.com/coder/websocket"
	pb "github.com/unitronix/betterdesk-server/proto"
	"google.golang.org/protobuf/proto"
)

// SignalClient is the reference-client surface for one signal (ID server)
// session, regardless of transport (UDP, plain TCP, secure TCP, WebSocket).
//
// Transport notes that are part of the wire contract:
//   - RegisterPeer is answered on UDP and WebSocket; the TCP signal loop does not
//     answer RegisterPeer (heartbeats belong to UDP/WS), so TCP clients use
//     RegisterPk as their registration/keepalive message.
//   - Empty binary frames on WS/TCP are keepalives and are skipped by readers.
//   - Plain TCP sessions still receive the server's initial KeyExchange frame;
//     plain readers skip it (legacy tolerance).
type SignalClient interface {
	RegisterPeer(id string, serial int32) (*pb.RegisterPeerResponse, error)
	RegisterPk(id string, uuid, pk []byte) (*pb.RegisterPkResponse, error)
	PunchHoleRequest(targetID string) error
	RequestRelay(targetID, relayUUID string) (*pb.RelayResponse, error)
	HealthCheck(token string) (*pb.HealthCheck, error)
	ReadMessage(timeout time.Duration) (*pb.RendezvousMessage, error)
	WriteMessage(msg *pb.RendezvousMessage) error
	Close() error
	Transport() string
}

// ErrRegisterPeerUnansweredOnTCP documents that the TCP signal loop intentionally
// does not answer RegisterPeer (the plain/secure TCP dispatch has no RegisterPeer
// case); UDP and WebSocket clients answer it.
var ErrRegisterPeerUnansweredOnTCP = errors.New("conformance: TCP signal does not answer RegisterPeer (use UDP or WebSocket)")

// frameIO abstracts one framed protobuf channel: read/write one marshaled
// RendezvousMessage payload per call.
type frameIO interface {
	readFrame(timeout time.Duration) ([]byte, error)
	writeFrame(payload []byte) error
	close() error
}

// signalCore implements the message-level protocol on top of a frameIO.
type signalCore struct {
	io      frameIO
	writeMu sync.Mutex
}

func (c *signalCore) WriteMessage(msg *pb.RendezvousMessage) error {
	data, err := proto.Marshal(msg)
	if err != nil {
		return fmt.Errorf("conformance: marshal: %w", err)
	}
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	return c.io.writeFrame(data)
}

func (c *signalCore) ReadMessage(timeout time.Duration) (*pb.RendezvousMessage, error) {
	frame, err := c.io.readFrame(timeout)
	if err != nil {
		return nil, err
	}
	msg := &pb.RendezvousMessage{}
	if err := proto.Unmarshal(frame, msg); err != nil {
		return nil, fmt.Errorf("conformance: unmarshal rendezvous message: %w", err)
	}
	return msg, nil
}

// roundTrip writes msg and reads the first answered message within timeout.
func (c *signalCore) roundTrip(msg *pb.RendezvousMessage, timeout time.Duration) (*pb.RendezvousMessage, error) {
	if err := c.WriteMessage(msg); err != nil {
		return nil, err
	}
	return c.ReadMessage(timeout)
}

// ---- UDP client ----

// UDPClient is the reference client for the UDP signal transport: unframed
// protobuf datagrams (RustDesk heartbeat path).
type UDPClient struct {
	conn    *net.UDPConn
	timeout time.Duration
}

// DialSignalUDP connects to the signal server's UDP port (same port number as the
// TCP signal port in BetterDesk).
func DialSignalUDP(addr string, timeout time.Duration) (*UDPClient, error) {
	raddr, err := net.ResolveUDPAddr("udp", addr)
	if err != nil {
		return nil, err
	}
	conn, err := net.DialUDP("udp", nil, raddr)
	if err != nil {
		return nil, err
	}
	return &UDPClient{conn: conn, timeout: timeout}, nil
}

func (c *UDPClient) Transport() string { return "udp" }

func (c *UDPClient) send(msg *pb.RendezvousMessage) error {
	data, err := proto.Marshal(msg)
	if err != nil {
		return fmt.Errorf("conformance: udp marshal: %w", err)
	}
	if err := c.conn.SetWriteDeadline(time.Now().Add(c.timeout)); err != nil {
		return err
	}
	_, err = c.conn.Write(data)
	return err
}

func (c *UDPClient) recv() (*pb.RendezvousMessage, error) {
	if err := c.conn.SetReadDeadline(time.Now().Add(c.timeout)); err != nil {
		return nil, err
	}
	buf := make([]byte, 64*1024)
	n, err := c.conn.Read(buf)
	if err != nil {
		if ne, ok := err.(net.Error); ok && ne.Timeout() {
			return nil, ErrNoResponse
		}
		return nil, err
	}
	msg := &pb.RendezvousMessage{}
	if err := proto.Unmarshal(buf[:n], msg); err != nil {
		return nil, fmt.Errorf("conformance: udp unmarshal: %w", err)
	}
	return msg, nil
}

func (c *UDPClient) RegisterPeer(id string, serial int32) (*pb.RegisterPeerResponse, error) {
	msg := &pb.RendezvousMessage{Union: &pb.RendezvousMessage_RegisterPeer{
		RegisterPeer: &pb.RegisterPeer{Id: id, Serial: serial},
	}}
	resp, err := c.roundTrip(msg)
	if err != nil {
		return nil, err
	}
	return resp.GetRegisterPeerResponse(), nil
}

func (c *UDPClient) RegisterPk(id string, uuid, pk []byte) (*pb.RegisterPkResponse, error) {
	msg := &pb.RendezvousMessage{Union: &pb.RendezvousMessage_RegisterPk{
		RegisterPk: &pb.RegisterPk{Id: id, Uuid: uuid, Pk: pk},
	}}
	resp, err := c.roundTrip(msg)
	if err != nil {
		return nil, err
	}
	return resp.GetRegisterPkResponse(), nil
}

func (c *UDPClient) roundTrip(msg *pb.RendezvousMessage) (*pb.RendezvousMessage, error) {
	if err := c.send(msg); err != nil {
		return nil, err
	}
	return c.recv()
}

func (c *UDPClient) PunchHoleRequest(targetID string) error {
	msg := &pb.RendezvousMessage{Union: &pb.RendezvousMessage_PunchHoleRequest{
		PunchHoleRequest: &pb.PunchHoleRequest{Id: targetID, ConnType: pb.ConnType_DEFAULT_CONN},
	}}
	return c.send(msg)
}

func (c *UDPClient) RequestRelay(targetID, relayUUID string) (*pb.RelayResponse, error) {
	msg := &pb.RendezvousMessage{Union: &pb.RendezvousMessage_RequestRelay{
		RequestRelay: &pb.RequestRelay{Id: targetID, Uuid: relayUUID, Secure: false, ConnType: pb.ConnType_DEFAULT_CONN},
	}}
	resp, err := c.roundTrip(msg)
	if err != nil {
		return nil, err
	}
	return resp.GetRelayResponse(), nil
}

func (c *UDPClient) HealthCheck(token string) (*pb.HealthCheck, error) {
	msg := &pb.RendezvousMessage{Union: &pb.RendezvousMessage_Hc{
		Hc: &pb.HealthCheck{Token: token},
	}}
	resp, err := c.roundTrip(msg)
	if err != nil {
		return nil, err
	}
	return resp.GetHc(), nil
}

func (c *UDPClient) ReadMessage(timeout time.Duration) (*pb.RendezvousMessage, error) {
	old := c.timeout
	c.timeout = timeout
	defer func() { c.timeout = old }()
	return c.recv()
}

func (c *UDPClient) WriteMessage(msg *pb.RendezvousMessage) error { return c.send(msg) }
func (c *UDPClient) Close() error                                 { return c.conn.Close() }

// ---- TCP clients (plain and secure share one implementation) ----

// SignalTCPClient is the reference client for the TCP (and secure TCP) signal
// transport. Plain sessions skip the server's initial KeyExchange frame on read;
// secure sessions decrypt every frame with the negotiated symmetric key.
type SignalTCPClient struct {
	signalCore
}

// DialPlainSignal opens a legacy-tolerant plain TCP signal session: the client
// sends its first protobuf message without answering the server's KeyExchange.
func DialPlainSignal(addr string, timeout time.Duration) (*SignalTCPClient, error) {
	conn, err := net.DialTimeout("tcp", addr, timeout)
	if err != nil {
		return nil, err
	}
	return &SignalTCPClient{signalCore{io: &plainIO{conn: conn}}}, nil
}

// DialSecureSignal opens a TCP signal session and completes the RustDesk key
// exchange: it verifies the server's signed Curve25519 public key against
// serverPub, wraps a fresh random 32-byte symmetric key with NaCl box, and
// switches to secretbox-framed messages (pre-increment nonce, first = 1).
func DialSecureSignal(addr string, serverPub ed25519.PublicKey, timeout time.Duration) (*SignalTCPClient, error) {
	conn, err := net.DialTimeout("tcp", addr, timeout)
	if err != nil {
		return nil, err
	}
	client, err := NewSecureClient(conn, serverPub, timeout)
	if err != nil {
		conn.Close()
		return nil, err
	}
	return client, nil
}

// NewSecureClient performs the client half of the key exchange on an already
// connected socket and returns the encrypted session client. Exported so tests
// (and other client code) can run the handshake over any net.Conn.
func NewSecureClient(conn net.Conn, serverPub ed25519.PublicKey, timeout time.Duration) (*SignalTCPClient, error) {
	if err := conn.SetReadDeadline(time.Now().Add(timeout)); err != nil {
		return nil, err
	}
	defer conn.SetReadDeadline(time.Time{})

	firstFrame, err := readPlainFrame(conn, timeout)
	if err != nil {
		return nil, fmt.Errorf("conformance: read server KeyExchange: %w", err)
	}
	first := &pb.RendezvousMessage{}
	if err := proto.Unmarshal(firstFrame, first); err != nil {
		return nil, fmt.Errorf("conformance: server KeyExchange frame is not a rendezvous message: %w", err)
	}
	ke := first.GetKeyExchange()
	if ke == nil {
		return nil, fmt.Errorf("conformance: expected server KeyExchange frame, got union %T", first.GetUnion())
	}
	keys := ke.GetKeys()
	if len(keys) == 0 {
		return nil, errors.New("conformance: server KeyExchange carries no key")
	}
	serverCurvePub, err := VerifyKeyExchangeSignature(keys[0], serverPub)
	if err != nil {
		return nil, err
	}

	clientPriv, clientPub, err := generateX25519KeyPair()
	if err != nil {
		return nil, err
	}
	symKey := make([]byte, 32)
	if _, err := readRandom(symKey); err != nil {
		return nil, err
	}
	var zeroNonce [24]byte
	encryptedSymKey := boxSeal(nil, symKey, &zeroNonce, &serverCurvePub, &clientPriv)
	if len(encryptedSymKey) != 48 {
		return nil, fmt.Errorf("conformance: encrypted symmetric key is %d bytes (expected 48)", len(encryptedSymKey))
	}

	answer := &pb.RendezvousMessage{Union: &pb.RendezvousMessage_KeyExchange{
		KeyExchange: &pb.KeyExchange{
			Keys: [][]byte{clientPub[:], encryptedSymKey},
		},
	}}
	answerData, err := proto.Marshal(answer)
	if err != nil {
		return nil, fmt.Errorf("conformance: marshal client KeyExchange: %w", err)
	}
	if err := conn.SetWriteDeadline(time.Now().Add(timeout)); err != nil {
		return nil, err
	}
	defer conn.SetWriteDeadline(time.Time{})
	if err := writePlainFrame(conn, answerData); err != nil {
		return nil, fmt.Errorf("conformance: send client KeyExchange: %w", err)
	}

	return &SignalTCPClient{signalCore{io: &secureIO{conn: conn, key: [32]byte(symKey)}}}, nil
}

func (c *SignalTCPClient) Transport() string {
	if _, ok := c.io.(*secureIO); ok {
		return "tcp-secure"
	}
	return "tcp"
}

func (c *SignalTCPClient) RegisterPeer(string, int32) (*pb.RegisterPeerResponse, error) {
	return nil, ErrRegisterPeerUnansweredOnTCP
}

func (c *SignalTCPClient) RegisterPk(id string, uuid, pk []byte) (*pb.RegisterPkResponse, error) {
	msg := &pb.RendezvousMessage{Union: &pb.RendezvousMessage_RegisterPk{
		RegisterPk: &pb.RegisterPk{Id: id, Uuid: uuid, Pk: pk},
	}}
	resp, err := c.roundTrip(msg, DefaultTimeout)
	if err != nil {
		return nil, err
	}
	return resp.GetRegisterPkResponse(), nil
}

func (c *SignalTCPClient) PunchHoleRequest(targetID string) error {
	msg := &pb.RendezvousMessage{Union: &pb.RendezvousMessage_PunchHoleRequest{
		PunchHoleRequest: &pb.PunchHoleRequest{Id: targetID, ConnType: pb.ConnType_DEFAULT_CONN},
	}}
	return c.WriteMessage(msg)
}

func (c *SignalTCPClient) RequestRelay(targetID, relayUUID string) (*pb.RelayResponse, error) {
	msg := &pb.RendezvousMessage{Union: &pb.RendezvousMessage_RequestRelay{
		RequestRelay: &pb.RequestRelay{Id: targetID, Uuid: relayUUID, Secure: false, ConnType: pb.ConnType_DEFAULT_CONN},
	}}
	resp, err := c.roundTrip(msg, DefaultTimeout)
	if err != nil {
		return nil, err
	}
	return resp.GetRelayResponse(), nil
}

func (c *SignalTCPClient) HealthCheck(token string) (*pb.HealthCheck, error) {
	msg := &pb.RendezvousMessage{Union: &pb.RendezvousMessage_Hc{
		Hc: &pb.HealthCheck{Token: token},
	}}
	resp, err := c.roundTrip(msg, DefaultTimeout)
	if err != nil {
		return nil, err
	}
	return resp.GetHc(), nil
}

func (c *SignalTCPClient) Close() error { return c.io.close() }

// plainIO frames with the BytesCodec variable-length header and tolerates the
// server's unsolicited KeyExchange frame plus empty keepalive frames.
type plainIO struct {
	conn net.Conn
}

func (io *plainIO) readFrame(timeout time.Duration) ([]byte, error) {
	deadline := time.Time{}
	if timeout > 0 {
		deadline = time.Now().Add(timeout)
	}
	for {
		if timeout > 0 {
			if err := io.conn.SetReadDeadline(deadline); err != nil {
				return nil, err
			}
		}
		frame, err := readPlainFrame(io.conn, 0)
		if err != nil {
			return nil, err
		}
		if len(frame) == 0 {
			continue // empty keepalive frame
		}
		msg := &pb.RendezvousMessage{}
		if err := proto.Unmarshal(frame, msg); err == nil && msg.GetKeyExchange() != nil {
			continue // legacy tolerance: skip the server's initial KeyExchange
		}
		return frame, nil
	}
}

func (io *plainIO) writeFrame(payload []byte) error { return writePlainFrame(io.conn, payload) }
func (io *plainIO) close() error                    { return io.conn.Close() }

// readPlainFrame reads one BytesCodec-framed payload from a TCP connection.
func readPlainFrame(conn net.Conn, timeout time.Duration) ([]byte, error) {
	if timeout > 0 {
		if err := conn.SetReadDeadline(time.Now().Add(timeout)); err != nil {
			return nil, err
		}
		defer conn.SetReadDeadline(time.Time{})
	}
	// codec.ReadRawBytes allows empty payloads; mirror its framing rules here so
	// the conformance client does not depend on server-side helper behavior for
	// edge cases (zero-length payload is a keepalive, not an error).
	return readRawBytesFramed(conn, 64*1024)
}

// secureIO wraps the connection with NaCl secretbox using the RustDesk
// pre-increment nonce convention ([u64 LE counter][16 zero bytes], first = 1).
// Non-empty wire frames consume exactly one nonce each; empty keepalive frames
// (raw or encrypted) are skipped. Reads are serialized so concurrent readers
// cannot desynchronize the nonce counters.
type secureIO struct {
	conn      net.Conn
	key       [32]byte
	sendNonce uint64
	recvNonce uint64
	readMu    sync.Mutex
	writeMu   sync.Mutex
}

func (io *secureIO) readFrame(timeout time.Duration) ([]byte, error) {
	io.readMu.Lock()
	defer io.readMu.Unlock()
	for {
		ciphertext, err := readPlainFrame(io.conn, timeout)
		if err != nil {
			return nil, err
		}
		if len(ciphertext) == 0 {
			continue // empty wire frame is a keepalive: no nonce consumed
		}
		io.recvNonce++
		nonce := makeNonce(io.recvNonce)
		plaintext, ok := secretboxOpen(nil, ciphertext, &nonce, &io.key)
		if !ok {
			return nil, fmt.Errorf("conformance: secretbox decryption failed (recv nonce=%d)", io.recvNonce)
		}
		if len(plaintext) == 0 {
			continue // empty encrypted keepalive (consumed its nonce)
		}
		return plaintext, nil
	}
}

func (io *secureIO) writeFrame(payload []byte) error {
	io.writeMu.Lock()
	defer io.writeMu.Unlock()
	io.sendNonce++
	nonce := makeNonce(io.sendNonce)
	ciphertext := secretboxSeal(nil, payload, &nonce, &io.key)
	return writePlainFrame(io.conn, ciphertext)
}

func (io *secureIO) close() error { return io.conn.Close() }

// ---- WebSocket client ----

// SignalWSClient is the reference client for the WebSocket signal endpoint
// (ws://host:<signal-port+2>/). One marshaled RendezvousMessage per binary frame;
// empty binary frames are keepalives and are skipped.
type SignalWSClient struct {
	signalCore
	ws *websocket.Conn
}

// DialSignalWS connects to the signal WebSocket endpoint and returns a client.
func DialSignalWS(ctx context.Context, url string, timeout time.Duration) (*SignalWSClient, error) {
	dialCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	ws, _, err := websocket.Dial(dialCtx, url, nil)
	if err != nil {
		return nil, err
	}
	return &SignalWSClient{
		signalCore: signalCore{io: &wsIO{ws: ws}},
		ws:         ws,
	}, nil
}

func (c *SignalWSClient) Transport() string { return "websocket" }

func (c *SignalWSClient) RegisterPeer(id string, serial int32) (*pb.RegisterPeerResponse, error) {
	msg := &pb.RendezvousMessage{Union: &pb.RendezvousMessage_RegisterPeer{
		RegisterPeer: &pb.RegisterPeer{Id: id, Serial: serial},
	}}
	resp, err := c.roundTrip(msg, DefaultTimeout)
	if err != nil {
		return nil, err
	}
	return resp.GetRegisterPeerResponse(), nil
}

func (c *SignalWSClient) RegisterPk(id string, uuid, pk []byte) (*pb.RegisterPkResponse, error) {
	msg := &pb.RendezvousMessage{Union: &pb.RendezvousMessage_RegisterPk{
		RegisterPk: &pb.RegisterPk{Id: id, Uuid: uuid, Pk: pk},
	}}
	resp, err := c.roundTrip(msg, DefaultTimeout)
	if err != nil {
		return nil, err
	}
	return resp.GetRegisterPkResponse(), nil
}

func (c *SignalWSClient) PunchHoleRequest(targetID string) error {
	msg := &pb.RendezvousMessage{Union: &pb.RendezvousMessage_PunchHoleRequest{
		PunchHoleRequest: &pb.PunchHoleRequest{Id: targetID, ConnType: pb.ConnType_DEFAULT_CONN},
	}}
	return c.WriteMessage(msg)
}

func (c *SignalWSClient) RequestRelay(targetID, relayUUID string) (*pb.RelayResponse, error) {
	msg := &pb.RendezvousMessage{Union: &pb.RendezvousMessage_RequestRelay{
		RequestRelay: &pb.RequestRelay{Id: targetID, Uuid: relayUUID, Secure: false, ConnType: pb.ConnType_DEFAULT_CONN},
	}}
	resp, err := c.roundTrip(msg, DefaultTimeout)
	if err != nil {
		return nil, err
	}
	return resp.GetRelayResponse(), nil
}

func (c *SignalWSClient) HealthCheck(token string) (*pb.HealthCheck, error) {
	msg := &pb.RendezvousMessage{Union: &pb.RendezvousMessage_Hc{
		Hc: &pb.HealthCheck{Token: token},
	}}
	resp, err := c.roundTrip(msg, DefaultTimeout)
	if err != nil {
		return nil, err
	}
	return resp.GetHc(), nil
}

func (c *SignalWSClient) Close() error {
	return c.ws.Close(websocket.StatusNormalClosure, "")
}

// wsIO carries one protobuf message per binary WebSocket frame.
type wsIO struct {
	ws *websocket.Conn
}

func (io *wsIO) readFrame(timeout time.Duration) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	for {
		typ, data, err := io.ws.Read(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ErrNoResponse
			}
			return nil, err
		}
		if typ != websocket.MessageBinary {
			return nil, fmt.Errorf("conformance: expected binary WS frame, got %v", typ)
		}
		if len(data) == 0 {
			continue // keepalive
		}
		return data, nil
	}
}

func (io *wsIO) writeFrame(payload []byte) error {
	ctx, cancel := context.WithTimeout(context.Background(), DefaultTimeout)
	defer cancel()
	return io.ws.Write(ctx, websocket.MessageBinary, payload)
}

func (io *wsIO) close() error { return io.ws.Close(websocket.StatusNormalClosure, "") }
