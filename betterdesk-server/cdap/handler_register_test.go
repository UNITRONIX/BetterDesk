package cdap

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/unitronix/betterdesk-server/auth"
	"github.com/unitronix/betterdesk-server/config"
	"github.com/unitronix/betterdesk-server/db"
	"github.com/unitronix/betterdesk-server/events"
	"github.com/unitronix/betterdesk-server/peer"
)

// registerHarness runs the real CDAP handshake (auth → register) against an
// httptest websocket server backed by a throwaway SQLite database.
type registerHarness struct {
	gateway  *Gateway
	database db.Database
	wsURL    string
}

func newRegisterHarness(t *testing.T) *registerHarness {
	t.Helper()

	database, err := db.OpenSQLite(filepath.Join(t.TempDir(), "cdap-register.db"))
	if err != nil {
		t.Fatal(err)
	}
	if err := database.Migrate(); err != nil {
		database.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })

	gateway := New(config.DefaultConfig(), database, peer.NewMap(), events.NewBus())
	gateway.ctx = context.Background()
	gateway.SetJWTManager(auth.NewJWTManager("register-test-secret", time.Hour))

	server := httptest.NewServer(http.HandlerFunc(gateway.handleWebSocket))
	t.Cleanup(server.Close)

	return &registerHarness{
		gateway:  gateway,
		database: database,
		wsURL:    strings.Replace(server.URL, "http://", "ws://", 1) + "/cdap",
	}
}

func (h *registerHarness) key(t *testing.T, plain, name, role, deviceID string) {
	t.Helper()
	sum := sha256.Sum256([]byte(plain))
	if err := h.database.CreateAPIKey(&db.APIKey{
		KeyHash:   hex.EncodeToString(sum[:]),
		KeyPrefix: plain[:8],
		Name:      name,
		Role:      role,
		PeerID:    deviceID,
	}); err != nil {
		t.Fatal(err)
	}
}

func (h *registerHarness) deviceToken(t *testing.T, plain, deviceID string) {
	t.Helper()
	sum := sha256.Sum256([]byte(plain))
	if err := h.database.CreateDeviceToken(&db.DeviceToken{
		Token:     plain,
		TokenHash: hex.EncodeToString(sum[:]),
		Name:      "agent token",
		PeerID:    deviceID,
		Status:    db.TokenStatusActive,
	}); err != nil {
		t.Fatal(err)
	}
}

func (h *registerHarness) user(t *testing.T, username, password, role string) {
	t.Helper()
	hash, err := auth.HashPassword(password)
	if err != nil {
		t.Fatal(err)
	}
	if err := h.database.CreateUser(&db.User{
		Username:     username,
		PasswordHash: hash,
		Role:         role,
		AuthProvider: db.AuthProviderLocal,
	}); err != nil {
		t.Fatal(err)
	}
}

type registerClient struct {
	conn *websocket.Conn
	ctx  context.Context
}

func (h *registerHarness) dial(t *testing.T) *registerClient {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	conn, _, err := websocket.Dial(ctx, h.wsURL, &websocket.DialOptions{
		Subprotocols: []string{"cdap-v1"},
	})
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close(websocket.StatusNormalClosure, "") })
	return &registerClient{conn: conn, ctx: ctx}
}

func (c *registerClient) send(t *testing.T, msgType string, payload any) {
	t.Helper()
	raw, err := json.Marshal(map[string]any{"type": msgType, "payload": payload})
	if err != nil {
		t.Fatal(err)
	}
	if err := c.conn.Write(c.ctx, websocket.MessageText, raw); err != nil {
		t.Fatalf("write %s: %v", msgType, err)
	}
}

func (c *registerClient) read(t *testing.T) *Message {
	t.Helper()
	msg, err := readMessage(c.ctx, c.conn)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	return msg
}

// authenticate performs the auth handshake; deviceID is repeated in the auth
// payload exactly like real agents do.
func (c *registerClient) authenticate(t *testing.T, deviceID string, authPayload map[string]any) {
	t.Helper()
	authPayload["device_id"] = deviceID
	c.send(t, "auth", authPayload)
	msg := c.read(t)
	if msg.Type != "auth_result" {
		t.Fatalf("expected auth_result, got %q: %s", msg.Type, msg.Payload)
	}
	var result AuthResult
	if err := json.Unmarshal(msg.Payload, &result); err != nil {
		t.Fatal(err)
	}
	if !result.Success {
		t.Fatalf("auth failed: %s", msg.Payload)
	}
}

func testManifest(name string) map[string]any {
	return map[string]any{
		"manifest_version":   "1.0",
		"device":             map[string]any{"name": name, "type": "iot"},
		"heartbeat_interval": 15,
	}
}

// register sends the register message and returns the server's first reply.
func (c *registerClient) register(t *testing.T, name string) *Message {
	t.Helper()
	c.send(t, "register", map[string]any{"manifest": testManifest(name)})
	return c.read(t)
}

func decodeRegisterError(t *testing.T, msg *Message) ErrorPayload {
	t.Helper()
	if msg.Type != "error" {
		t.Fatalf("expected registration error, got %q: %s", msg.Type, msg.Payload)
	}
	var payload ErrorPayload
	if err := json.Unmarshal(msg.Payload, &payload); err != nil {
		t.Fatal(err)
	}
	return payload
}

func (h *registerHarness) peerUser(t *testing.T, id string) string {
	t.Helper()
	p, err := h.database.GetPeer(id)
	if err != nil {
		t.Fatal(err)
	}
	if p == nil {
		return ""
	}
	return p.User
}

// An unbound API key is trusted on first use: the first device it registers
// becomes its permanent binding (GHSA-cqpx-jpq3-cg4w).
func TestRegisterBindsUnboundAPIKeyOnFirstUse(t *testing.T) {
	h := newRegisterHarness(t)
	h.key(t, "cdap-tofu-key-0123456789", "tofu", "operator", "")

	client := h.dial(t)
	client.authenticate(t, "CDAP-ABC123", map[string]any{"method": "api_key", "key": "cdap-tofu-key-0123456789"})
	if msg := client.register(t, "boiler"); msg.Type != "registered" {
		t.Fatalf("register failed: %s", msg.Payload)
	}

	bound, err := h.database.GetAPIKeyByPeerID("CDAP-ABC123")
	if err != nil || bound == nil {
		t.Fatalf("key was not bound to CDAP-ABC123: %v", err)
	}
	if bound.Name != "tofu" {
		t.Fatalf("bound key = %q, want tofu", bound.Name)
	}
}

// An unbound key must never claim an existing peer: the owner or an
// administrator has to bind it explicitly first.
func TestRegisterRefusesUnboundAPIKeyOnExistingPeer(t *testing.T) {
	h := newRegisterHarness(t)
	if err := h.database.UpsertPeer(&db.Peer{ID: "AGENT001", Status: "OFFLINE", User: "owner"}); err != nil {
		t.Fatal(err)
	}
	h.key(t, "cdap-unbound-key-0123456789", "unbound", "operator", "")

	client := h.dial(t)
	client.authenticate(t, "AGENT001", map[string]any{"method": "api_key", "key": "cdap-unbound-key-0123456789"})
	payload := decodeRegisterError(t, client.register(t, "intruder"))
	if !strings.Contains(payload.Message, "not bound to this device") {
		t.Fatalf("error = %q, want key_not_bound refusal", payload.Message)
	}
	if user := h.peerUser(t, "AGENT001"); user != "owner" {
		t.Fatalf("peer user changed to %q after denied takeover", user)
	}
	if bound, _ := h.database.GetAPIKeyByPeerID("AGENT001"); bound != nil {
		t.Fatal("unbound key was bound despite the refusal")
	}
}

// A live connection from another principal must not be replaced: the second
// agent gets errPeerBusy, the connection closes with 4409 and the peer is
// left untouched.
func TestRegisterRefusesLiveTakeoverWithAnotherPrincipal(t *testing.T) {
	h := newRegisterHarness(t)
	h.key(t, "cdap-live-keyA-0123456789", "keyA", "operator", "AGENT001")
	h.deviceToken(t, "cdap-live-token-0123456789", "AGENT001")

	clientA := h.dial(t)
	clientA.authenticate(t, "AGENT001", map[string]any{"method": "api_key", "key": "cdap-live-keyA-0123456789"})
	if msg := clientA.register(t, "agent A"); msg.Type != "registered" {
		t.Fatalf("first register failed: %s", msg.Payload)
	}

	clientB := h.dial(t)
	clientB.authenticate(t, "AGENT001", map[string]any{"method": "device_token", "token": "cdap-live-token-0123456789"})
	payload := decodeRegisterError(t, clientB.register(t, "agent B"))
	if !strings.Contains(payload.Message, "busy") {
		t.Fatalf("error = %q, want peer busy refusal", payload.Message)
	}
	if _, err := readMessage(clientB.ctx, clientB.conn); websocket.CloseStatus(err) != websocket.StatusCode(4409) {
		t.Fatalf("close status = %v, want 4409 (%v)", websocket.CloseStatus(err), err)
	}

	if user := h.peerUser(t, "AGENT001"); user != "apikey:keyA" {
		t.Fatalf("peer user = %q, want the original key identity", user)
	}
	current, ok := h.gateway.devices.Load("AGENT001")
	if !ok {
		t.Fatal("original live connection was dropped from the registry")
	}
	if dc, _ := current.(*DeviceConn); dc == nil || dc.Username != "apikey:keyA" {
		t.Fatalf("registry entry = %+v, want the original key session", current)
	}
}

// Reconnecting with the same credential is a normal agent restart and must
// replace the previous connection.
func TestRegisterSameKeyReconnectReplacesConnection(t *testing.T) {
	h := newRegisterHarness(t)
	h.key(t, "cdap-reconnect-key-0123456789", "reconnect", "operator", "AGENT001")

	first := h.dial(t)
	first.authenticate(t, "AGENT001", map[string]any{"method": "api_key", "key": "cdap-reconnect-key-0123456789"})
	if msg := first.register(t, "agent first"); msg.Type != "registered" {
		t.Fatalf("first register failed: %s", msg.Payload)
	}

	second := h.dial(t)
	second.authenticate(t, "AGENT001", map[string]any{"method": "api_key", "key": "cdap-reconnect-key-0123456789"})
	if msg := second.register(t, "agent second"); msg.Type != "registered" {
		t.Fatalf("same-key reconnect failed: %s", msg.Payload)
	}

	if _, err := readMessage(first.ctx, first.conn); websocket.CloseStatus(err) != websocket.StatusCode(4001) {
		t.Fatalf("first connection close status = %v, want 4001", websocket.CloseStatus(err))
	}
	current, ok := h.gateway.devices.Load("AGENT001")
	if !ok {
		t.Fatal("reconnected device missing from registry")
	}
	if dc, _ := current.(*DeviceConn); dc == nil || dc.Username != "apikey:reconnect" {
		t.Fatalf("registry entry = %+v, want the new key session", current)
	}
}

// A connection that stopped heartbeating (>3 intervals) is considered dead
// and may be replaced by another principal.
func TestRegisterStaleConnectionCanBeReplaced(t *testing.T) {
	h := newRegisterHarness(t)
	h.key(t, "cdap-stale-keyA-0123456789", "keyA", "operator", "AGENT001")
	h.deviceToken(t, "cdap-stale-token-0123456789", "AGENT001")

	stale := h.dial(t)
	stale.authenticate(t, "AGENT001", map[string]any{"method": "api_key", "key": "cdap-stale-keyA-0123456789"})
	if msg := stale.register(t, "stale agent"); msg.Type != "registered" {
		t.Fatalf("first register failed: %s", msg.Payload)
	}

	clientB := h.dial(t)
	clientB.authenticate(t, "AGENT001", map[string]any{"method": "device_token", "token": "cdap-stale-token-0123456789"})
	if dc, _ := h.gateway.devices.Load("AGENT001"); dc == nil {
		t.Fatal("device missing from registry")
	} else {
		dc.(*DeviceConn).LastHeartbeat = time.Now().Add(-10 * time.Minute)
	}
	if msg := clientB.register(t, "fresh agent"); msg.Type != "registered" {
		t.Fatalf("stale replacement failed: %s", msg.Payload)
	}
}

// New device IDs must match the CDAP format; legacy IDs only keep working
// for rows that already exist.
func TestRegisterRejectsInvalidNewDeviceID(t *testing.T) {
	h := newRegisterHarness(t)
	h.key(t, "cdap-format-key-0123456789", "format", "operator", "")

	client := h.dial(t)
	client.authenticate(t, "bad id!", map[string]any{"method": "api_key", "key": "cdap-format-key-0123456789"})
	payload := decodeRegisterError(t, client.register(t, "bad id"))
	if !strings.Contains(payload.Message, "invalid device_id format") {
		t.Fatalf("error = %q, want invalid device_id format", payload.Message)
	}
	if state, err := h.database.GetPeerIDState("bad id!"); err != nil || state != db.PeerIDMissing {
		t.Fatalf("denied registration created a peer row (state=%v, err=%v)", state, err)
	}
}

func TestRegisterRefusesDisabledAndSoftDeletedDevices(t *testing.T) {
	h := newRegisterHarness(t)
	if err := h.database.UpsertPeer(&db.Peer{ID: "DISABLED01", Status: "OFFLINE", Disabled: true}); err != nil {
		t.Fatal(err)
	}
	if err := h.database.UpsertPeer(&db.Peer{ID: "DELETED01", Status: "OFFLINE"}); err != nil {
		t.Fatal(err)
	}
	if err := h.database.DeletePeer("DELETED01"); err != nil {
		t.Fatal(err)
	}
	h.key(t, "cdap-state-key-0123456789", "state", "operator", "DISABLED01")

	disabled := h.dial(t)
	disabled.authenticate(t, "DISABLED01", map[string]any{"method": "api_key", "key": "cdap-state-key-0123456789"})
	if payload := decodeRegisterError(t, disabled.register(t, "disabled")); !strings.Contains(payload.Message, "disabled or banned") {
		t.Fatalf("disabled error = %q", payload.Message)
	}

	h.key(t, "cdap-state-key2-0123456789", "state2", "operator", "DELETED01")
	deleted := h.dial(t)
	deleted.authenticate(t, "DELETED01", map[string]any{"method": "api_key", "key": "cdap-state-key2-0123456789"})
	if payload := decodeRegisterError(t, deleted.register(t, "deleted")); !strings.Contains(payload.Message, "deleted device") {
		t.Fatalf("soft-deleted error = %q", payload.Message)
	}
}

// A password-authenticated user may not claim a device registered by a
// different account, even though both are valid local users.
func TestRegisterRefusesCrossUserPasswordClaim(t *testing.T) {
	h := newRegisterHarness(t)
	h.user(t, "alice", "alice-secret-123", auth.RoleOperator)
	h.user(t, "bob", "bob-secret-123", auth.RoleOperator)

	alice := h.dial(t)
	alice.authenticate(t, "WORKSTATION01", map[string]any{"method": "user_password", "username": "alice", "password": "alice-secret-123"})
	if msg := alice.register(t, "alice pc"); msg.Type != "registered" {
		t.Fatalf("alice register failed: %s", msg.Payload)
	}
	if user := h.peerUser(t, "WORKSTATION01"); user != "alice" {
		t.Fatalf("peer user = %q, want alice", user)
	}

	bob := h.dial(t)
	bob.authenticate(t, "WORKSTATION01", map[string]any{"method": "user_password", "username": "bob", "password": "bob-secret-123"})
	payload := decodeRegisterError(t, bob.register(t, "bob takeover"))
	if !strings.Contains(payload.Message, "owned by another account") {
		t.Fatalf("error = %q, want cross-account refusal", payload.Message)
	}
	if user := h.peerUser(t, "WORKSTATION01"); user != "alice" {
		t.Fatalf("peer user changed to %q after denied takeover", user)
	}
}
