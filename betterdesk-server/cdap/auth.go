package cdap

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"time"

	"github.com/coder/websocket"
	"github.com/unitronix/betterdesk-server/audit"
	"github.com/unitronix/betterdesk-server/auth"
	"github.com/unitronix/betterdesk-server/db"
)

// principal is the authenticated identity behind a CDAP session. Registration
// uses it to authorise the device claim and to decide whether an existing live
// connection may be replaced (GHSA-cqpx-jpq3-cg4w).
type principal struct {
	method     string
	username   string
	role       string
	tokenPeer  string
	apiKeyID   int64
	apiKeyPeer string
}

// handleAuth reads the initial "auth" message from the client, validates
// credentials, and returns a DeviceConn on success.
func (g *Gateway) handleAuth(ctx context.Context, conn *websocket.Conn, clientIP string) (*DeviceConn, error) {
	msg, err := readMessage(ctx, conn)
	if err != nil {
		return nil, fmt.Errorf("read auth message: %w", err)
	}
	if msg.Type != "auth" {
		return nil, fmt.Errorf("expected 'auth' message, got '%s'", msg.Type)
	}

	var payload AuthPayload
	if err := json.Unmarshal(msg.Payload, &payload); err != nil {
		return nil, fmt.Errorf("invalid auth payload: %w", err)
	}

	// Rate limit check for this IP
	if g.limiter != nil && !g.limiter.Allow(clientIP) {
		g.auditAction("cdap_auth_ratelimited", clientIP, map[string]string{
			"method": payload.Method,
		})
		return nil, fmt.Errorf("rate limit exceeded")
	}

	var princ *principal
	switch payload.Method {
	case "user_password":
		princ, err = g.authUserPassword(payload, clientIP)
	case "api_key":
		princ, err = g.authAPIKey(payload, clientIP)
	case "device_token":
		princ, err = g.authDeviceToken(payload, clientIP)
	default:
		return nil, fmt.Errorf("unsupported auth method: %s", payload.Method)
	}
	if err != nil {
		return nil, err
	}

	// Generate session token
	sessionID, _ := auth.GenerateRandomString(16)

	// Generate JWT for the device
	token, err := g.jwt.Generate(princ.username, princ.role)
	if err != nil {
		return nil, fmt.Errorf("generate token: %w", err)
	}

	dc := &DeviceConn{
		ID:                payload.DeviceID,
		Username:          princ.username,
		Role:              princ.role,
		Principal:         princ,
		ClientIP:          clientIP,
		conn:              conn,
		Token:             token,
		TokenExpiry:       time.Now().Add(g.jwt.Expiry()),
		SessionID:         sessionID,
		ConnectedAt:       time.Now(),
		LastHeartbeat:     time.Now(),
		HeartbeatInterval: 15, // default, updated after manifest registration
	}

	// Send auth_result
	result := AuthResult{
		Success:      true,
		Token:        token,
		Role:         princ.role,
		DeviceID:     payload.DeviceID,
		SessionToken: sessionID,
	}
	if err := sendMessage(ctx, conn, "auth_result", result); err != nil {
		return nil, fmt.Errorf("send auth_result: %w", err)
	}

	g.auditAction("cdap_auth_success", clientIP, map[string]string{
		"device_id": payload.DeviceID,
		"username":  princ.username,
		"role":      princ.role,
		"method":    payload.Method,
	})

	log.Printf("[cdap] Authenticated %s (user=%s, role=%s, method=%s, ip=%s)",
		payload.DeviceID, princ.username, princ.role, payload.Method, clientIP)

	return dc, nil
}

// authUserPassword verifies username/password credentials.
func (g *Gateway) authUserPassword(p AuthPayload, clientIP string) (*principal, error) {
	if p.Username == "" || p.Password == "" {
		return nil, fmt.Errorf("username and password required")
	}

	user, err := g.db.GetUser(p.Username)
	if err != nil || user == nil {
		// Timing-safe: always call VerifyPassword even for non-existent users
		auth.VerifyPassword("dummy:hash", p.Password)
		g.auditAction("cdap_auth_failed", clientIP, map[string]string{
			"username": p.Username,
			"reason":   "invalid credentials",
		})
		return nil, fmt.Errorf("invalid credentials")
	}

	if !auth.VerifyPassword(user.PasswordHash, p.Password) {
		g.auditAction("cdap_auth_failed", clientIP, map[string]string{
			"username": p.Username,
			"reason":   "invalid password",
		})
		return nil, fmt.Errorf("invalid credentials")
	}

	// Check 2FA if enabled
	if user.TOTPEnabled {
		if p.TOTPCode == "" {
			return nil, fmt.Errorf("2fa_required")
		}
		if !auth.ValidateTOTP(user.TOTPSecret, p.TOTPCode) {
			g.auditAction("cdap_auth_failed", clientIP, map[string]string{
				"username": p.Username,
				"reason":   "invalid 2fa code",
			})
			return nil, fmt.Errorf("invalid 2FA code")
		}
	}

	return &principal{method: "user_password", username: user.Username, role: user.Role}, nil
}

// authAPIKey verifies an API key and carries its peer binding into the session.
func (g *Gateway) authAPIKey(p AuthPayload, clientIP string) (*principal, error) {
	if p.Key == "" {
		return nil, fmt.Errorf("api key required")
	}

	h := sha256.Sum256([]byte(p.Key))
	keyHash := hex.EncodeToString(h[:])

	apiKey, err := g.db.GetAPIKeyByHash(keyHash)
	if err != nil || apiKey == nil {
		g.auditAction("cdap_auth_failed", clientIP, map[string]string{
			"reason": "invalid api key",
		})
		return nil, fmt.Errorf("invalid API key")
	}

	// GHSA-7j6j-h4qf-86mq: fail-closed expiry shared with the REST path; an
	// unparseable non-empty timestamp counts as expired.
	if db.APIKeyExpiryPassed(apiKey.ExpiresAt, time.Now()) {
		g.auditAction("cdap_auth_failed", clientIP, map[string]string{
			"reason": "api key expired",
		})
		return nil, fmt.Errorf("API key expired")
	}

	// Touch last_used
	g.db.TouchAPIKey(apiKey.ID)

	return &principal{
		method:     "api_key",
		username:   fmt.Sprintf("apikey:%s", apiKey.Name),
		role:       apiKey.Role,
		apiKeyID:   apiKey.ID,
		apiKeyPeer: apiKey.PeerID,
	}, nil
}

// authDeviceToken verifies a device enrollment token.
func (g *Gateway) authDeviceToken(p AuthPayload, clientIP string) (*principal, error) {
	if p.Token == "" {
		return nil, fmt.Errorf("device token required")
	}
	if p.DeviceID == "" {
		return nil, fmt.Errorf("device_id required for device token authentication")
	}

	h := sha256.Sum256([]byte(p.Token))
	tokenHash := hex.EncodeToString(h[:])

	dt, err := g.db.ValidateToken(tokenHash)
	if err != nil || dt == nil {
		g.auditAction("cdap_auth_failed", clientIP, map[string]string{
			"reason": "invalid device token",
		})
		return nil, fmt.Errorf("invalid or expired device token")
	}

	// A CDAP device token is a device-scoped credential, not a general
	// enrollment capability. It must already be active and bound to the exact
	// device claiming it; otherwise a stolen/pre-issued token could be used to
	// impersonate an arbitrary device.
	if dt.Status != db.TokenStatusActive || dt.PeerID == "" || dt.PeerID != p.DeviceID {
		g.auditAction("cdap_auth_failed", clientIP, map[string]string{
			"device_id": p.DeviceID,
			"reason":    "device token not bound to requested device",
		})
		return nil, fmt.Errorf("device token is not bound to this device")
	}
	peerInfo, err := g.db.GetPeer(p.DeviceID)
	if err != nil || peerInfo == nil || peerInfo.Disabled || peerInfo.Banned || peerInfo.SoftDeleted {
		g.auditAction("cdap_auth_failed", clientIP, map[string]string{
			"device_id": p.DeviceID,
			"reason":    "device not enrolled or unavailable",
		})
		return nil, fmt.Errorf("device is not enrolled or available")
	}

	// Increment usage
	if err := g.db.IncrementTokenUse(tokenHash); err != nil {
		return nil, fmt.Errorf("record device token use: %w", err)
	}

	return &principal{
		method:    "device_token",
		username:  "device:" + p.DeviceID,
		role:      auth.RoleDevice,
		tokenPeer: dt.PeerID,
	}, nil
}

// auditAction logs a CDAP action to the audit log.
func (g *Gateway) auditAction(action, target string, details map[string]string) {
	if g.auditLog == nil {
		return
	}
	if details == nil {
		details = make(map[string]string)
	}
	details["source"] = "cdap"
	g.auditLog.Log(audit.Action(action), "cdap", target, details)
}

// readMessage reads a single CDAP protocol message from a bare websocket connection.
func readMessage(ctx context.Context, conn *websocket.Conn) (*Message, error) {
	typ, data, err := conn.Read(ctx)
	if err != nil {
		return nil, err
	}
	if typ != websocket.MessageText {
		return nil, fmt.Errorf("expected text frame, got %v", typ)
	}
	var msg Message
	if err := json.Unmarshal(data, &msg); err != nil {
		return nil, fmt.Errorf("invalid JSON: %w", err)
	}
	return &msg, nil
}
