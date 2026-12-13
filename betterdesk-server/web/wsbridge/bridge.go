// Package wsbridge carries the browser remote client's WebSocket session to
// the local signal and relay TCP ports.
//
// It replaces the Node console's services/wsRelay.js proxy for the Go-hosted
// console. The two paths frame traffic differently and must keep doing so:
//
//   - /ws/rendezvous is a raw byte pipe. The browser performs RustDesk
//     BytesCodec framing itself and the bridge copies bytes untouched.
//   - /ws/relay with ?transport=message carries one unframed BytesCodec
//     payload per WebSocket message; the bridge adds the TCP length prefix
//     toward the relay and strips it back toward the browser.
//
// Both paths carry peer end-to-end encrypted session data, so the bridge only
// bounds and pairs traffic, never inspects payloads beyond the guest grant's
// first-frame target check. Authentication happens at the upgrade, exactly
// like the Node proxy: an operator console session with device.connect (and
// device scope when ?peer_id= is set) or a validated Guest Access Link.
package wsbridge

import (
	"context"
	"errors"
	"log"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/unitronix/betterdesk-server/codec"
	pb "github.com/unitronix/betterdesk-server/proto"
	"google.golang.org/protobuf/proto"
)

const (
	// MaxConnectionsPerIP matches the Node proxy's per-address budget.
	MaxConnectionsPerIP = 5
	// DefaultIdleTimeout closes a bridge that carried no traffic in either
	// direction for two minutes, like the Node proxy.
	DefaultIdleTimeout = 2 * time.Minute

	guestRevalidationInterval = 15 * time.Second
	guestMaxRelayWindow       = 1 << 20
	// maxRelayFrameSize matches the Go relay's WebSocket message limit; larger
	// frames would be rejected by the relay listener anyway.
	maxRelayFrameSize = codec.MaxPeerFrameSize
)

// Principal is the authenticated owner of one browser session. Guest fields
// are set only when Guest is true.
type Principal struct {
	Guest     bool
	Username  string
	GrantID   string
	Token     string
	ExpiresAt time.Time
	SessionID string
}

// PrincipalFunc resolves the upgrade's owner. A non-zero status refuses the
// upgrade with that HTTP status (400 malformed peer id, 401 anonymous,
// 403 missing permission, 404 out-of-scope device); zero accepts.
type PrincipalFunc func(r *http.Request, peerID string) (*Principal, int)

// GuestEvent is one guest-session lifecycle row for the audit log.
type GuestEvent struct {
	Event     string // "opened" or "closed"
	GrantID   string
	PeerID    string
	SessionID string
	Transport string // "rendezvous" or "relay"
	SourceIP  string
	Duration  time.Duration
	Reason    string
}

// GuestService is the grant store the bridge consults. Consume must reserve
// one session opening atomically and return the grant expiry; Validate
// re-checks the same token during a live session; Record writes the audit row.
type GuestService interface {
	Consume(token, peerID string) (time.Time, error)
	Validate(token, peerID string) (time.Time, bool)
	Record(GuestEvent)
}

// Options configures a Bridge. SignalAddr and RelayAddr are the local TCP
// listeners the browser paths bridge into; Principal, Guests and ClientIP are
// supplied by the API package.
type Options struct {
	SignalAddr     string
	RelayAddr      string
	AllowedOrigins []string
	// AllowMissingOrigin mirrors BD_ALLOW_MISSING_ORIGIN; when false an
	// upgrade without Origin is only allowed when it carries no console cookie.
	AllowMissingOrigin bool
	Principal          PrincipalFunc
	Guests             GuestService
	ClientIP           func(*http.Request) string
	IdleTimeout        time.Duration
}

// Bridge is the http.Handler for /ws/rendezvous and /ws/relay.
type Bridge struct {
	signalAddr         string
	relayAddr          string
	allowedOrigins     []string
	allowMissingOrigin bool
	principal          PrincipalFunc
	guests             GuestService
	clientIP           func(*http.Request) string
	idleTimeout        time.Duration

	mu       sync.Mutex
	perIP    map[string]int
	consumed map[string]*consumeEntry
	active   map[string]map[*session]struct{} // grant id → live guest sessions
}

type consumeEntry struct {
	done    chan struct{}
	err     error
	expires time.Time
}

// New builds a bridge. A nil ClientIP falls back to the socket peer address.
func New(opts Options) *Bridge {
	idle := opts.IdleTimeout
	if idle <= 0 {
		idle = DefaultIdleTimeout
	}
	clientIP := opts.ClientIP
	if clientIP == nil {
		clientIP = socketIP
	}
	allowMissing := opts.AllowMissingOrigin ||
		strings.EqualFold(strings.TrimSpace(os.Getenv("BD_ALLOW_MISSING_ORIGIN")), "true")
	return &Bridge{
		signalAddr:         opts.SignalAddr,
		relayAddr:          opts.RelayAddr,
		allowedOrigins:     opts.AllowedOrigins,
		allowMissingOrigin: allowMissing,
		principal:          opts.Principal,
		guests:             opts.Guests,
		clientIP:           clientIP,
		idleTimeout:        idle,
		perIP:              map[string]int{},
		consumed:           map[string]*consumeEntry{},
		active:             map[string]map[*session]struct{}{},
	}
}

// InvalidateGrant closes every live session opened with grantID and forgets
// its consume dedupe rows. It returns the number of sessions closed.
func (b *Bridge) InvalidateGrant(grantID string) int {
	if b == nil || grantID == "" {
		return 0
	}
	prefix := grantID + "\x00"
	b.mu.Lock()
	for key := range b.consumed {
		if strings.HasPrefix(key, prefix) {
			delete(b.consumed, key)
		}
	}
	live := make([]*session, 0, len(b.active[grantID]))
	for s := range b.active[grantID] {
		live = append(live, s)
	}
	b.mu.Unlock()
	for _, s := range live {
		s.cleanup("guest-grant-revoked")
	}
	return len(live)
}

func (b *Bridge) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var target, label string
	switch r.URL.Path {
	case "/ws/rendezvous":
		target, label = b.signalAddr, "rendezvous"
	case "/ws/relay":
		target, label = b.relayAddr, "relay"
	default:
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !b.originAllowed(r) {
		log.Printf("[ws-bridge %s] rejected upgrade from %s: origin %q not allowed", label, socketIP(r), r.Header.Get("Origin"))
		http.Error(w, "forbidden origin", http.StatusForbidden)
		return
	}
	if b.principal == nil {
		http.Error(w, "bridge unavailable", http.StatusServiceUnavailable)
		return
	}
	peerID := strings.TrimSpace(r.URL.Query().Get("peer_id"))
	principal, status := b.principal(r, peerID)
	if status != 0 || principal == nil {
		if status == 0 {
			status = http.StatusForbidden
		}
		http.Error(w, http.StatusText(status), status)
		return
	}

	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
	if err != nil {
		log.Printf("[ws-bridge %s] upgrade failed: %v", label, err)
		return
	}
	conn.SetReadLimit(maxRelayFrameSize)

	ip := b.clientIP(r)
	if !b.acquire(ip) {
		_ = conn.Close(websocket.StatusPolicyViolation, "Too many connections")
		return
	}

	tcp, err := net.DialTimeout("tcp", target, 5*time.Second)
	if err != nil {
		log.Printf("[ws-bridge %s] upstream %s unreachable: %v", label, target, err)
		b.release(ip)
		_ = conn.Close(websocket.StatusInternalError, "upstream unavailable")
		return
	}

	s := &session{
		b:                b,
		conn:             conn,
		tcp:              tcp,
		label:            label,
		messageTransport: label == "relay" && r.URL.Query().Get("transport") == "message",
		principal:        principal,
		peerID:           peerID,
		ip:               ip,
		expiresAt:        principal.ExpiresAt,
	}
	if principal.Guest && label == "rendezvous" {
		s.decoder = &frameDecoder{}
	}
	s.run()
}

func (b *Bridge) originAllowed(r *http.Request) bool {
	origin := strings.TrimSpace(r.Header.Get("Origin"))
	if origin == "" {
		if b.allowMissingOrigin {
			return true
		}
		cookie := r.Header.Get("Cookie")
		return !strings.Contains(cookie, "bd_console_session=") &&
			!strings.Contains(cookie, "betterdesk.sid=") &&
			!strings.Contains(cookie, "bd.sid=")
	}
	host := r.Host
	if host != "" && (origin == "http://"+host || origin == "https://"+host) {
		return true
	}
	for _, allowed := range b.allowedOrigins {
		if origin == allowed {
			return true
		}
	}
	return false
}

func (b *Bridge) acquire(ip string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.perIP[ip] >= MaxConnectionsPerIP {
		log.Printf("[ws-bridge] connection limit reached for %s", ip)
		return false
	}
	b.perIP[ip]++
	return true
}

func (b *Bridge) release(ip string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if count := b.perIP[ip]; count <= 1 {
		delete(b.perIP, ip)
	} else {
		b.perIP[ip] = count - 1
	}
}

func socketIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// session is one bridged browser connection.
type session struct {
	b                *Bridge
	conn             *websocket.Conn
	tcp              net.Conn
	label            string
	messageTransport bool
	principal        *Principal
	peerID           string
	ip               string

	ctx    context.Context
	cancel context.CancelFunc
	once   sync.Once

	idle   *time.Timer
	idleMu sync.Mutex

	decoder        *frameDecoder
	guestBuffer    []byte
	guestValidated bool
	expiresAt      time.Time
	unregister     func()

	// stateMu guards the open accounting shared between the WebSocket pump and
	// cleanup, which may run from the idle timer or a grant revocation.
	stateMu        sync.Mutex
	openConsumed   bool
	openedAt       time.Time
	openedReported bool
}

func (s *session) run() {
	s.stateMu.Lock()
	s.ctx, s.cancel = context.WithCancel(context.Background())
	s.stateMu.Unlock()
	// The idle timer callback runs in the runtime's timer goroutine, so it has
	// no creation edge to this one; the timer and the cancel func are published
	// under locks that cleanup also takes.
	s.idleMu.Lock()
	s.idle = time.AfterFunc(s.b.idleTimeout, func() { s.cleanup("idle-timeout") })
	s.idleMu.Unlock()
	if s.principal.Guest && s.principal.GrantID != "" {
		s.unregister = s.registerGuest(s.principal.GrantID, s)
	}
	if s.principal.Guest {
		go s.revalidate()
	}

	done := make(chan struct{}, 2)
	go func() {
		s.pumpTCPToWS()
		done <- struct{}{}
	}()
	go func() {
		s.pumpWSToTCP()
		done <- struct{}{}
	}()
	<-done
	s.cleanup("stream-closed")
}

func (s *session) registerGuest(grantID string, sess *session) func() {
	s.b.mu.Lock()
	defer s.b.mu.Unlock()
	set, ok := s.b.active[grantID]
	if !ok {
		set = map[*session]struct{}{}
		s.b.active[grantID] = set
	}
	set[sess] = struct{}{}
	return func() {
		s.b.mu.Lock()
		defer s.b.mu.Unlock()
		if set, ok := s.b.active[grantID]; ok {
			delete(set, sess)
			if len(set) == 0 {
				delete(s.b.active, grantID)
			}
		}
	}
}

func (s *session) touch() {
	s.idleMu.Lock()
	if s.idle != nil {
		s.idle.Reset(s.b.idleTimeout)
	}
	s.idleMu.Unlock()
}

func (s *session) cleanup(cause string) {
	s.once.Do(func() {
		s.idleMu.Lock()
		if s.idle != nil {
			s.idle.Stop()
		}
		s.idleMu.Unlock()
		if s.unregister != nil {
			s.unregister()
		}
		s.stateMu.Lock()
		cancel := s.cancel
		reported := s.openedReported
		openedAt := s.openedAt
		s.stateMu.Unlock()
		if reported {
			s.b.record(GuestEvent{
				Event:     "closed",
				GrantID:   s.principal.GrantID,
				PeerID:    s.peerID,
				SessionID: s.principal.SessionID,
				Transport: s.label,
				SourceIP:  s.ip,
				Duration:  time.Since(openedAt),
				Reason:    cause,
			})
		}
		if cancel != nil {
			cancel()
		}
		_ = s.tcp.Close()
		_ = s.conn.CloseNow()
		s.b.release(s.ip)
		log.Printf("[ws-bridge %s] closed for %s cause=%s", s.label, s.ip, cause)
	})
}

func (s *session) pumpTCPToWS() {
	cause := "tcp-closed"
	defer func() { s.cleanup(cause) }()

	if s.messageTransport {
		for {
			payload, err := codec.ReadRawBytesMax(s.tcp, 0, maxRelayFrameSize)
			if err != nil {
				cause = "tcp-error"
				return
			}
			s.touch()
			if err := s.conn.Write(s.ctx, websocket.MessageBinary, payload); err != nil {
				cause = "ws-closed"
				return
			}
		}
	}

	buf := make([]byte, 32*1024)
	for {
		n, err := s.tcp.Read(buf)
		if n > 0 {
			s.touch()
			if werr := s.conn.Write(s.ctx, websocket.MessageBinary, buf[:n]); werr != nil {
				cause = "ws-closed"
				return
			}
		}
		if err != nil {
			cause = "tcp-error"
			return
		}
	}
}

func (s *session) pumpWSToTCP() {
	cause := "ws-closed"
	defer func() { s.cleanup(cause) }()

	for {
		_, data, err := s.conn.Read(s.ctx)
		if err != nil {
			return
		}
		s.touch()

		if s.principal.Guest {
			if s.label == "rendezvous" {
				if !s.handleGuestRendezvous(data) {
					cause = "guest-refused"
					return
				}
			} else if !s.guestValidated {
				if !s.handleGuestRelayFirstFrame(data) {
					cause = "guest-refused"
					return
				}
				// The opening frame is written by the handler once the grant
				// bound it to the requested peer.
				continue
			}
		}

		if s.messageTransport {
			err = codec.WriteRawBytesMax(s.tcp, data, maxRelayFrameSize)
		} else {
			_, err = s.tcp.Write(data)
		}
		if err != nil {
			cause = "tcp-error"
			return
		}
	}
}

// handleGuestRendezvous validates every complete BytesCodec frame a guest
// sends on the raw rendezvous pipe. Frames may be split across WS messages,
// so the decoder buffers until a full payload is available.
func (s *session) handleGuestRendezvous(data []byte) bool {
	frames, err := s.decoder.feed(data)
	if err != nil {
		s.cleanup("guest-invalid-frame")
		return false
	}
	opening := false
	for _, payload := range frames {
		var msg pb.RendezvousMessage
		if err := proto.Unmarshal(payload, &msg); err != nil {
			s.cleanup("guest-target-mismatch")
			return false
		}
		if !guestTargetMatches(&msg, s.peerID) {
			log.Printf("[ws-bridge %s] guest target mismatch for grant %s", s.label, s.principal.GrantID)
			s.cleanup("guest-target-mismatch")
			return false
		}
		if msg.GetPunchHoleRequest() != nil || msg.GetRequestRelay() != nil {
			opening = true
		}
	}
	if opening && !s.openConsumed {
		if !s.consumeGuest() {
			return false
		}
	}
	return true
}

// handleGuestRelayFirstFrame binds a guest relay session to its grant: the
// first message is an unframed rendezvous message whose RequestRelay must
// name the peer the token was validated for. Partial protobufs are buffered,
// bounded by guestMaxRelayWindow.
func (s *session) handleGuestRelayFirstFrame(data []byte) bool {
	if len(s.guestBuffer)+len(data) > guestMaxRelayWindow {
		s.cleanup("guest-invalid-relay-frame")
		return false
	}
	s.guestBuffer = append(s.guestBuffer, data...)
	var msg pb.RendezvousMessage
	if err := proto.Unmarshal(s.guestBuffer, &msg); err != nil {
		return true // incomplete message, wait for more bytes
	}
	rr := msg.GetRequestRelay()
	if rr == nil || rr.Id != s.peerID {
		log.Printf("[ws-bridge %s] guest relay target mismatch for grant %s", s.label, s.principal.GrantID)
		s.cleanup("guest-target-mismatch")
		return false
	}
	s.guestValidated = true
	if !s.consumeGuest() {
		return false
	}
	payload := s.guestBuffer
	s.guestBuffer = nil
	var err error
	if s.messageTransport {
		err = codec.WriteRawBytesMax(s.tcp, payload, maxRelayFrameSize)
	} else {
		_, err = s.tcp.Write(payload)
	}
	if err != nil {
		s.cleanup("tcp-error")
		return false
	}
	return true
}

// guestTargetMatches mirrors the Node check: a message that opens or relays
// must name the granted peer; anything else passes.
func guestTargetMatches(msg *pb.RendezvousMessage, peerID string) bool {
	if req := msg.GetRequestRelay(); req != nil {
		return req.Id == peerID
	}
	if ph := msg.GetPunchHoleRequest(); ph != nil {
		return ph.Id == peerID
	}
	return true
}

// consumeGuest reserves the session opening once per (grant, session) pair.
// Both browser legs share one guest_session id, so a rendezvous + relay pair
// consumes a single use even when they upgrade concurrently.
func (s *session) consumeGuest() bool {
	key := s.principal.GrantID + "\x00" + s.principal.SessionID
	if err := s.b.consumeGuest(key, s.principal.Token, s.peerID); err != nil {
		log.Printf("[ws-bridge %s] guest session rejected: %v", s.label, err)
		s.cleanup("guest-use-rejected")
		return false
	}
	s.stateMu.Lock()
	s.openConsumed = true
	s.openedAt = time.Now()
	report := !s.openedReported
	s.openedReported = true
	s.stateMu.Unlock()
	if report {
		s.b.record(GuestEvent{
			Event:     "opened",
			GrantID:   s.principal.GrantID,
			PeerID:    s.peerID,
			SessionID: s.principal.SessionID,
			Transport: s.label,
			SourceIP:  s.ip,
		})
	}
	return true
}

func (b *Bridge) consumeGuest(key, token, peerID string) error {
	guests := b.guests
	if guests == nil {
		return errors.New("guest service unavailable")
	}
	now := time.Now()
	b.mu.Lock()
	for k, entry := range b.consumed {
		select {
		case <-entry.done:
			if !entry.expires.After(now) {
				delete(b.consumed, k)
			}
		default:
		}
	}
	if entry, ok := b.consumed[key]; ok {
		b.mu.Unlock()
		<-entry.done
		return entry.err
	}
	entry := &consumeEntry{done: make(chan struct{})}
	b.consumed[key] = entry
	b.mu.Unlock()

	expires, err := guests.Consume(token, peerID)

	b.mu.Lock()
	entry.err = err
	if err == nil {
		entry.expires = expires
		if !entry.expires.After(time.Now()) {
			entry.expires = time.Now().Add(guestRevalidationInterval)
		}
	} else {
		delete(b.consumed, key)
	}
	close(entry.done)
	b.mu.Unlock()
	return err
}

// revalidate re-checks a guest grant every 15 seconds until the session ends.
// A failed store read is treated as invalidation: unlike the Node proxy's HTTP
// hop, the grant lives in this process, so there is no dependency error to
// retry through.
func (s *session) revalidate() {
	for {
		expires, ok := s.b.guests.Validate(s.principal.Token, s.peerID)
		if !ok {
			s.cleanup("guest-grant-invalid")
			return
		}
		s.expiresAt = expires
		remaining := time.Until(expires)
		if remaining <= 0 {
			s.cleanup("guest-grant-expired")
			return
		}
		delay := guestRevalidationInterval
		if remaining < delay {
			delay = remaining
		}
		select {
		case <-time.After(delay):
		case <-s.ctx.Done():
			return
		}
	}
}

func (b *Bridge) record(ev GuestEvent) {
	if b.guests == nil {
		return
	}
	b.guests.Record(ev)
}
