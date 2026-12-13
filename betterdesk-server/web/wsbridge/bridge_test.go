package wsbridge

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/unitronix/betterdesk-server/codec"
	"github.com/unitronix/betterdesk-server/config"
	pb "github.com/unitronix/betterdesk-server/proto"
	"github.com/unitronix/betterdesk-server/relay"
	"google.golang.org/protobuf/proto"
)

// echoListener accepts TCP connections and echoes every byte back. It stands
// in for the signal and relay ports the bridge dials.
func echoListener(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("echo listen: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				buf := make([]byte, 64*1024)
				for {
					n, err := c.Read(buf)
					if n > 0 {
						if _, werr := c.Write(buf[:n]); werr != nil {
							return
						}
					}
					if err != nil {
						return
					}
				}
			}(conn)
		}
	}()
	return ln.Addr().String()
}

type fakeGuests struct {
	mu           sync.Mutex
	consumeCalls int
	expires      time.Time
	validateOK   bool
	events       []GuestEvent
}

func (f *fakeGuests) Consume(token, peerID string) (time.Time, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.consumeCalls++
	return f.expires, nil
}

func (f *fakeGuests) Validate(token, peerID string) (time.Time, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.expires, f.validateOK
}

func (f *fakeGuests) Record(ev GuestEvent) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.events = append(f.events, ev)
}

func (f *fakeGuests) consumeCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.consumeCalls
}

func (f *fakeGuests) snapshot() []GuestEvent {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]GuestEvent, len(f.events))
	copy(out, f.events)
	return out
}

func operatorPrincipal() PrincipalFunc {
	return func(*http.Request, string) (*Principal, int) {
		return &Principal{Username: "operator"}, 0
	}
}

func guestPrincipal() PrincipalFunc {
	return func(*http.Request, string) (*Principal, int) {
		return &Principal{
			Guest:     true,
			GrantID:   "grant-1",
			Token:     "guest-token",
			SessionID: "session-1",
			ExpiresAt: time.Now().Add(time.Hour),
		}, 0
	}
}

func newTestBridge(t *testing.T, opts Options) (*Bridge, *httptest.Server) {
	t.Helper()
	bridge := New(opts)
	srv := httptest.NewServer(bridge)
	t.Cleanup(srv.Close)
	return bridge, srv
}

func dialBridge(t *testing.T, srv *httptest.Server, path string) *websocket.Conn {
	t.Helper()
	conn, _, err := dialContext(srv, path, srv.URL)
	if err != nil {
		t.Fatalf("dial %s: %v", path, err)
	}
	t.Cleanup(func() { _ = conn.CloseNow() })
	return conn
}

func dialContext(srv *httptest.Server, path, origin string) (*websocket.Conn, *http.Response, error) {
	url := "ws" + strings.TrimPrefix(srv.URL, "http") + path
	header := http.Header{}
	if origin != "" {
		header.Set("Origin", origin)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, resp, err := websocket.Dial(ctx, url, &websocket.DialOptions{HTTPHeader: header})
	if conn != nil {
		conn.SetReadLimit(maxRelayFrameSize)
	}
	return conn, resp, err
}

func readMessage(t *testing.T, conn *websocket.Conn) []byte {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, data, err := conn.Read(ctx)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	return data
}

func expectReadError(t *testing.T, conn *websocket.Conn) error {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, _, err := conn.Read(ctx)
	if err == nil {
		t.Fatal("expected the bridge to close the connection")
	}
	return err
}

func expectClose(t *testing.T, conn *websocket.Conn) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for {
		_, _, err := conn.Read(ctx)
		if err == nil {
			// The TCP relay echoes what it receives, so the bytes of a split
			// frame forwarded before validation can come back ahead of the
			// close message.
			continue
		}
		if ctx.Err() != nil {
			t.Fatal("expected the bridge to close the connection")
		}
		return
	}
}

func writeMessage(t *testing.T, conn *websocket.Conn, data []byte) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := conn.Write(ctx, websocket.MessageBinary, data); err != nil {
		t.Fatalf("write: %v", err)
	}
}

func marshalMsg(t *testing.T, msg *pb.RendezvousMessage) []byte {
	t.Helper()
	payload, err := proto.Marshal(msg)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return payload
}

func punchHoleFrame(t *testing.T, peerID string) []byte {
	t.Helper()
	payload := marshalMsg(t, &pb.RendezvousMessage{
		Union: &pb.RendezvousMessage_PunchHoleRequest{
			PunchHoleRequest: &pb.PunchHoleRequest{Id: peerID},
		},
	})
	return append(codec.EncodeHeader(len(payload)), payload...)
}

func requestRelayMessage(t *testing.T, uuid, peerID string) []byte {
	t.Helper()
	return marshalMsg(t, &pb.RendezvousMessage{
		Union: &pb.RendezvousMessage_RequestRelay{
			RequestRelay: &pb.RequestRelay{Id: peerID, Uuid: uuid},
		},
	})
}

func waitFor(t *testing.T, timeout time.Duration, cond func() bool) bool {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return true
		}
		time.Sleep(10 * time.Millisecond)
	}
	return cond()
}

func eventCount(events []GuestEvent, name string) int {
	count := 0
	for _, ev := range events {
		if ev.Event == name {
			count++
		}
	}
	return count
}

func TestOriginRejected(t *testing.T) {
	bridge := New(Options{
		SignalAddr: echoListener(t),
		Principal:  operatorPrincipal(),
	})
	calls := 0
	bridge.principal = func(r *http.Request, peerID string) (*Principal, int) {
		calls++
		return &Principal{Username: "operator"}, 0
	}
	srv := httptest.NewServer(bridge)
	t.Cleanup(srv.Close)

	conn, resp, err := dialContext(srv, "/ws/rendezvous", "https://evil.example")
	if err == nil {
		_ = conn.CloseNow()
		t.Fatal("expected the upgrade to be refused")
	}
	if resp == nil || resp.StatusCode != http.StatusForbidden {
		t.Fatalf("status = %v, want 403", resp)
	}
	if calls != 0 {
		t.Fatalf("principal called %d times before the origin check", calls)
	}
}

func TestUnauthenticated(t *testing.T) {
	_, srv := newTestBridge(t, Options{
		SignalAddr: echoListener(t),
		Principal: func(*http.Request, string) (*Principal, int) {
			return nil, http.StatusUnauthorized
		},
	})
	conn, resp, err := dialContext(srv, "/ws/rendezvous", srv.URL)
	if err == nil {
		_ = conn.CloseNow()
		t.Fatal("expected the upgrade to be refused")
	}
	if resp == nil || resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("status = %v, want 401", resp)
	}
}

func TestRendezvousRawPipe(t *testing.T) {
	addr := echoListener(t)
	_, srv := newTestBridge(t, Options{SignalAddr: addr, Principal: operatorPrincipal()})
	conn := dialBridge(t, srv, "/ws/rendezvous")

	writeMessage(t, conn, []byte("frame-part-"))
	writeMessage(t, conn, []byte("two"))

	var got []byte
	for len(got) < len("frame-part-two") {
		got = append(got, readMessage(t, conn)...)
	}
	if string(got) != "frame-part-two" {
		t.Fatalf("echo = %q", got)
	}
}

func TestRelayMessageFrameSizes(t *testing.T) {
	addr := echoListener(t)
	_, srv := newTestBridge(t, Options{RelayAddr: addr, Principal: operatorPrincipal()})

	for _, size := range []int{1, 64, 20 << 10, 1 << 20} {
		t.Run(fmt.Sprintf("%dB", size), func(t *testing.T) {
			conn := dialBridge(t, srv, "/ws/relay?transport=message&peer_id=abc123")
			payload := bytes.Repeat([]byte{byte(size)}, size)
			writeMessage(t, conn, payload)
			if got := readMessage(t, conn); !bytes.Equal(got, payload) {
				t.Fatalf("payload mismatch: got %d bytes, want %d", len(got), size)
			}
		})
	}
}

func TestGuestRendezvousSplitFrames(t *testing.T) {
	addr := echoListener(t)
	guests := &fakeGuests{expires: time.Now().Add(time.Hour), validateOK: true}
	_, srv := newTestBridge(t, Options{
		SignalAddr: addr,
		Guests:     guests,
		Principal:  guestPrincipal(),
	})
	conn := dialBridge(t, srv, "/ws/rendezvous?guest=guest-token&peer_id=abc123")

	frame := punchHoleFrame(t, "abc123")
	writeMessage(t, conn, frame[:1])
	writeMessage(t, conn, frame[1:4])
	writeMessage(t, conn, frame[4:])

	var got []byte
	for len(got) < len(frame) {
		got = append(got, readMessage(t, conn)...)
	}
	if !bytes.Equal(got, frame) {
		t.Fatalf("echoed frame mismatch: got %d bytes, want %d", len(got), len(frame))
	}
	if n := guests.consumeCount(); n != 1 {
		t.Fatalf("consume calls = %d, want 1", n)
	}
	if !waitFor(t, 2*time.Second, func() bool { return eventCount(guests.snapshot(), "opened") == 1 }) {
		t.Fatalf("opened event missing: %+v", guests.snapshot())
	}
}

func TestGuestTargetMismatch(t *testing.T) {
	addr := echoListener(t)
	guests := &fakeGuests{expires: time.Now().Add(time.Hour), validateOK: true}
	_, srv := newTestBridge(t, Options{
		SignalAddr: addr,
		Guests:     guests,
		Principal:  guestPrincipal(),
	})
	conn := dialBridge(t, srv, "/ws/rendezvous?guest=guest-token&peer_id=abc123")

	frame := punchHoleFrame(t, "zzz999")
	writeMessage(t, conn, frame[:2])
	writeMessage(t, conn, frame[2:])
	expectClose(t, conn)

	if n := guests.consumeCount(); n != 0 {
		t.Fatalf("consume calls = %d, want 0", n)
	}
	if events := guests.snapshot(); eventCount(events, "opened") != 0 {
		t.Fatalf("unexpected opened event: %+v", events)
	}
}

func TestGuestRelayFirstFrame(t *testing.T) {
	addr := echoListener(t)
	guests := &fakeGuests{expires: time.Now().Add(time.Hour), validateOK: true}
	_, srv := newTestBridge(t, Options{
		RelayAddr: addr,
		Guests:    guests,
		Principal: guestPrincipal(),
	})
	conn := dialBridge(t, srv, "/ws/relay?transport=message&guest=guest-token&peer_id=abc123")

	opening := requestRelayMessage(t, "session-uuid", "abc123")
	writeMessage(t, conn, opening)
	if got := readMessage(t, conn); !bytes.Equal(got, opening) {
		t.Fatalf("opening frame not relayed: got %d bytes", len(got))
	}
	if n := guests.consumeCount(); n != 1 {
		t.Fatalf("consume calls = %d, want 1", n)
	}

	next := []byte("next-frame")
	writeMessage(t, conn, next)
	if got := readMessage(t, conn); !bytes.Equal(got, next) {
		t.Fatalf("follow-up frame = %q", got)
	}
}

func TestGuestRelayTargetMismatch(t *testing.T) {
	addr := echoListener(t)
	guests := &fakeGuests{expires: time.Now().Add(time.Hour), validateOK: true}
	_, srv := newTestBridge(t, Options{
		RelayAddr: addr,
		Guests:    guests,
		Principal: guestPrincipal(),
	})
	conn := dialBridge(t, srv, "/ws/relay?transport=message&guest=guest-token&peer_id=abc123")

	writeMessage(t, conn, requestRelayMessage(t, "session-uuid", "zzz999"))
	expectReadError(t, conn)

	if n := guests.consumeCount(); n != 0 {
		t.Fatalf("consume calls = %d, want 0", n)
	}
}

func TestGuestConsumeOnceAcrossLegs(t *testing.T) {
	addr := echoListener(t)
	guests := &fakeGuests{expires: time.Now().Add(time.Hour), validateOK: true}
	_, srv := newTestBridge(t, Options{
		SignalAddr: addr,
		Guests:     guests,
		Principal:  guestPrincipal(),
	})
	frame := punchHoleFrame(t, "abc123")

	leg1 := dialBridge(t, srv, "/ws/rendezvous?guest=guest-token&peer_id=abc123")
	writeMessage(t, leg1, frame)
	readMessage(t, leg1)

	leg2 := dialBridge(t, srv, "/ws/rendezvous?guest=guest-token&peer_id=abc123")
	writeMessage(t, leg2, frame)
	readMessage(t, leg2)

	if n := guests.consumeCount(); n != 1 {
		t.Fatalf("consume calls = %d, want 1 (rendezvous + relay share one use)", n)
	}
	if !waitFor(t, 2*time.Second, func() bool { return eventCount(guests.snapshot(), "opened") == 2 }) {
		t.Fatalf("opened events = %+v, want 2", guests.snapshot())
	}
}

func TestGuestRevocationClosesSessions(t *testing.T) {
	addr := echoListener(t)
	guests := &fakeGuests{expires: time.Now().Add(time.Hour), validateOK: true}
	bridge, srv := newTestBridge(t, Options{
		SignalAddr: addr,
		Guests:     guests,
		Principal:  guestPrincipal(),
	})
	conn := dialBridge(t, srv, "/ws/rendezvous?guest=guest-token&peer_id=abc123")
	writeMessage(t, conn, punchHoleFrame(t, "abc123"))
	readMessage(t, conn)

	if closed := bridge.InvalidateGrant("grant-1"); closed != 1 {
		t.Fatalf("InvalidateGrant closed %d sessions, want 1", closed)
	}
	expectReadError(t, conn)

	if !waitFor(t, 2*time.Second, func() bool {
		for _, ev := range guests.snapshot() {
			if ev.Event == "closed" && ev.Reason == "guest-grant-revoked" {
				return true
			}
		}
		return false
	}) {
		t.Fatalf("missing revoked close event: %+v", guests.snapshot())
	}
}

func TestConnectionLimitPerIP(t *testing.T) {
	addr := echoListener(t)
	bridge, srv := newTestBridge(t, Options{SignalAddr: addr, Principal: operatorPrincipal()})

	held := make([]*websocket.Conn, 0, MaxConnectionsPerIP)
	for i := 0; i < MaxConnectionsPerIP; i++ {
		held = append(held, dialBridge(t, srv, "/ws/rendezvous"))
	}
	// The bridge reserves the slot after Accept returns, which can happen after
	// the client's Dial completed. Wait for the accounting before dialing the
	// connection that is supposed to be over the limit.
	if !waitFor(t, 5*time.Second, func() bool {
		bridge.mu.Lock()
		defer bridge.mu.Unlock()
		total := 0
		for _, n := range bridge.perIP {
			total += n
		}
		return total == MaxConnectionsPerIP
	}) {
		t.Fatalf("bridge never accounted %d held connections", MaxConnectionsPerIP)
	}
	extra := dialBridge(t, srv, "/ws/rendezvous")
	err := expectReadError(t, extra)
	if status := websocket.CloseStatus(err); status != websocket.StatusPolicyViolation {
		t.Fatalf("close status = %v, want %v", status, websocket.StatusPolicyViolation)
	}
}

func TestIdleTimeout(t *testing.T) {
	addr := echoListener(t)
	_, srv := newTestBridge(t, Options{
		SignalAddr:  addr,
		Principal:   operatorPrincipal(),
		IdleTimeout: 150 * time.Millisecond,
	})
	conn := dialBridge(t, srv, "/ws/rendezvous")
	start := time.Now()
	expectReadError(t, conn)
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("idle close took %v", elapsed)
	}
}

func freeRelayPort(t *testing.T) int {
	t.Helper()
	for i := 0; i < 50; i++ {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatalf("probe listen: %v", err)
		}
		port := ln.Addr().(*net.TCPAddr).Port
		_ = ln.Close()
		if port+2 > 65535 {
			continue
		}
		wsProbe, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port+2))
		if err != nil {
			continue
		}
		_ = wsProbe.Close()
		return port
	}
	t.Fatal("no free relay port pair")
	return 0
}

func TestRelayPairingThroughBridge(t *testing.T) {
	port := freeRelayPort(t)
	cfg := config.DefaultConfig()
	cfg.RelayPort = port

	relaySrv := relay.New(cfg)
	ctx, cancel := context.WithCancel(context.Background())
	if err := relaySrv.Start(ctx); err != nil {
		cancel()
		t.Fatalf("relay start: %v", err)
	}
	t.Cleanup(func() {
		cancel()
		relaySrv.Stop()
	})

	uuid := fmt.Sprintf("bridge-test-%d", time.Now().UnixNano())
	if !relay.AuthorizeRelayPair(uuid, "leg-a", "leg-b") {
		t.Fatal("relay authorization failed")
	}

	relayAddr := fmt.Sprintf("127.0.0.1:%d", port)
	_, srv := newTestBridge(t, Options{RelayAddr: relayAddr, Principal: operatorPrincipal()})

	legA := dialBridge(t, srv, "/ws/relay?transport=message")
	legB := dialBridge(t, srv, "/ws/relay?transport=message")

	writeMessage(t, legA, requestRelayMessage(t, uuid, "leg-a"))
	writeMessage(t, legB, requestRelayMessage(t, uuid, "leg-b"))

	writeMessage(t, legA, []byte("ping-from-a"))
	if got := readMessage(t, legB); string(got) != "ping-from-a" {
		t.Fatalf("leg B received %q", got)
	}
	writeMessage(t, legB, []byte("pong-from-b"))
	if got := readMessage(t, legA); string(got) != "pong-from-b" {
		t.Fatalf("leg A received %q", got)
	}
}
