package conformance

import (
	"fmt"
	"net"
	"time"

	pb "github.com/unitronix/betterdesk-server/proto"
	"google.golang.org/protobuf/proto"
)

// RelayClient is the reference client for the relay (dedicated relay) transport.
//
// Wire contract:
//   - Each leg dials the relay TCP port and sends exactly one BytesCodec-framed
//     RendezvousMessage carrying RequestRelay{uuid}. The uuid must have been
//     authorized by the signal server (via RequestRelay/PunchHole on the signal
//     side); unauthorized or empty uuids are rejected and the connection closed.
//   - The relay pairs the two legs by uuid, then becomes a RAW byte pipe: after
//     the handshake frame there is no further framing on either direction.
//   - A HealthCheck{token} message is answered with the same token and the
//     connection closes.
type RelayClient struct {
	conn net.Conn
}

// DialRelay connects to the relay TCP port.
func DialRelay(addr string, timeout time.Duration) (*RelayClient, error) {
	conn, err := net.DialTimeout("tcp", addr, timeout)
	if err != nil {
		return nil, err
	}
	return &RelayClient{conn: conn}, nil
}

// Handshake sends the single framed RequestRelay{uuid} message that claims this
// leg for a signal-authorized relay session.
func (c *RelayClient) Handshake(relayUUID string) error {
	if relayUUID == "" {
		return fmt.Errorf("conformance: relay handshake requires a signal-authorized uuid")
	}
	msg := &pb.RendezvousMessage{Union: &pb.RendezvousMessage_RequestRelay{
		RequestRelay: &pb.RequestRelay{Uuid: relayUUID, Secure: false},
	}}
	data, err := proto.Marshal(msg)
	if err != nil {
		return err
	}
	if err := c.conn.SetWriteDeadline(time.Now().Add(DefaultTimeout)); err != nil {
		return err
	}
	defer c.conn.SetWriteDeadline(time.Time{})
	return writePlainFrame(c.conn, data)
}

// HandshakeHealthCheck sends a HealthCheck and reads the echoed token.
func (c *RelayClient) HandshakeHealthCheck(token string, timeout time.Duration) (*pb.HealthCheck, error) {
	msg := &pb.RendezvousMessage{Union: &pb.RendezvousMessage_Hc{
		Hc: &pb.HealthCheck{Token: token},
	}}
	data, err := proto.Marshal(msg)
	if err != nil {
		return nil, err
	}
	if err := writePlainFrame(c.conn, data); err != nil {
		return nil, err
	}
	if err := c.conn.SetReadDeadline(time.Now().Add(timeout)); err != nil {
		return nil, err
	}
	payload, err := readRawBytesFramed(c.conn, 64*1024)
	if err != nil {
		return nil, err
	}
	resp := &pb.RendezvousMessage{}
	if err := proto.Unmarshal(payload, resp); err != nil {
		return nil, err
	}
	return resp.GetHc(), nil
}

// ReadRaw reads the relayed peer bytes available after the handshake (the raw
// pipe is unframed, so there is no length prefix to io.ReadFull against).
// TCP may split a peer write across segments; ReadRaw therefore drains the
// connection until it goes quiet (250 ms with no further bytes) or the initial
// timeout elapses with nothing received, and returns everything collected.
func (c *RelayClient) ReadRaw(timeout time.Duration) ([]byte, error) {
	buf := make([]byte, 0, 64*1024)
	chunk := make([]byte, 64*1024)
	deadline := time.Now().Add(timeout)
	gotAny := false
	for {
		if err := c.conn.SetReadDeadline(deadline); err != nil {
			return nil, err
		}
		n, err := c.conn.Read(chunk)
		if n > 0 {
			buf = append(buf, chunk[:n]...)
			gotAny = true
			// More of the peer's burst may still be in flight: keep draining
			// with a short quiescence window.
			deadline = time.Now().Add(250 * time.Millisecond)
		}
		if err != nil {
			if gotAny {
				return buf, nil // quiescent: the burst is fully drained
			}
			return nil, err // nothing arrived within the timeout
		}
	}
}

// WriteRaw writes raw peer bytes into the relayed pipe.
func (c *RelayClient) WriteRaw(data []byte) error {
	if err := c.conn.SetWriteDeadline(time.Now().Add(DefaultTimeout)); err != nil {
		return err
	}
	defer c.conn.SetWriteDeadline(time.Time{})
	_, err := c.conn.Write(data)
	return err
}

// Conn exposes the underlying connection (deadlines, remote addr, raw access).
func (c *RelayClient) Conn() net.Conn { return c.conn }

func (c *RelayClient) Close() error { return c.conn.Close() }
