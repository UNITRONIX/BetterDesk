// Package panelauth implements the signed statement that lets one BetterDesk
// process act on behalf of a signed-in operator in another process.
//
// The console is split in two: the Go server owns the panel pages and the
// browser session, while the Node console keeps the browser client (/remote)
// and every WebSocket path. Both directions of that split need the same
// primitive — a short-lived, single-use, method-and-path-bound statement that
// carries the operator's identity across the loopback hop.
//
// The format is deliberately one implementation, not two:
//
//	statement = v1 \n METHOD \n path \n subject \n role \n org \n issued \n expires \n nonce
//	header    = base64url(statement) "." hex(hmac_sha256(secret, statement))
//
// The statement covers the method and the path, so a header captured for one
// request cannot be replayed against another. It lives at most two minutes and
// is single-use. The claimed role is a hint, never authority: the receiving
// side re-reads the account and its permissions before acting.
//
// The Node console signs the same statement in services/panelTrust.js; the Go
// API verifies it in api/panel_trust.go. This package is the shared core both
// sides use, so a change to the format cannot drift between them.
package panelauth

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
)

const (
	// Header carries the signed panel identity.
	Header = "X-BetterDesk-Panel"
	// SecretEnv names the shared secret in the environment.
	SecretEnv = "PANEL_TRUST_SECRET"
	// AllowedHostsEnv lists non-loopback peers allowed to present a statement.
	AllowedHostsEnv = "PANEL_TRUST_ALLOWED_HOSTS"

	// Version prefixes every statement so a future format can be rejected
	// instead of misread.
	Version = "v1"
	// MaxTTL bounds how long a statement may live, whatever the signer asks.
	MaxTTL = 120 * time.Second
	// ClockSkew allows for small clock differences between the two processes.
	ClockSkew = 30 * time.Second
	// NonceTTL is how long a used nonce is remembered.
	NonceTTL = 150 * time.Second
	// DefaultTTL is the lifetime a freshly minted statement asks for.
	DefaultTTL = 60 * time.Second
)

var (
	// ErrMissing is returned when the header is absent.
	ErrMissing = errors.New("panel statement missing")
	// ErrMalformed is returned when the header cannot be decoded.
	ErrMalformed = errors.New("panel statement malformed")
	// ErrSignature is returned when the signature or the bound method/path
	// does not match.
	ErrSignature = errors.New("panel statement signature invalid")
	// ErrExpired is returned when the statement is outside its time window.
	ErrExpired = errors.New("panel statement expired")
	// ErrReplay is returned when the nonce was already used.
	ErrReplay = errors.New("panel statement replayed")
	// ErrNoSecret is returned when the bridge is not configured.
	ErrNoSecret = errors.New("panel statement secret not configured")
)

// Claim is the verified identity carried by a statement.
type Claim struct {
	Subject string
	Role    string
	OrgID   string
	Issued  time.Time
	Expires time.Time
	Nonce   string
}

// statement is the canonical string that gets signed. Field order and
// separators are part of the format: both sides must produce it identically.
func (c Claim) statement(method, path string) string {
	return strings.Join([]string{
		Version,
		strings.ToUpper(method),
		path,
		c.Subject,
		c.Role,
		c.OrgID,
		fmt.Sprintf("%d", c.Issued.Unix()),
		fmt.Sprintf("%d", c.Expires.Unix()),
		c.Nonce,
	}, "\n")
}

// Sign returns the header value for one request. The signature always covers
// the method and path, so a statement captured for one endpoint cannot be
// replayed against another.
func (c Claim) Sign(secret []byte, method, path string) string {
	stmt := c.statement(method, path)
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte(stmt))
	payload := base64.RawURLEncoding.EncodeToString([]byte(stmt))
	return payload + "." + hex.EncodeToString(mac.Sum(nil))
}

// Mint builds a fresh claim for subject/role/org and signs it for the given
// method and path. It returns an empty string when the secret is unset, so a
// caller can attach the header unconditionally.
func Mint(secret []byte, subject, role, orgID, method, path string, now time.Time) string {
	subject = strings.TrimSpace(subject)
	role = strings.TrimSpace(role)
	if len(secret) == 0 || subject == "" || role == "" || !strings.HasPrefix(path, "/") {
		return ""
	}
	claim := Claim{
		Subject: subject,
		Role:    role,
		OrgID:   orgID,
		Issued:  now,
		Expires: now.Add(DefaultTTL),
		Nonce:   NewNonce(),
	}
	return claim.Sign(secret, method, path)
}

// NewNonce returns a random 128-bit nonce as hex.
func NewNonce() string {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		// A weaker nonce still bounds replay to the statement window; the
		// caller must not fail closed on entropy trouble alone.
		return fmt.Sprintf("%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(buf)
}

// Parse decodes and verifies a header value for this request. It checks the
// signature, the bound method and path, the time window and the TTL ceiling.
// Replay protection is the caller's job (see NonceCache), because only the
// caller knows whether the statement is being consumed.
func Parse(headerValue string, secret []byte, method, path string, now time.Time) (Claim, error) {
	var claim Claim
	if len(secret) == 0 {
		return claim, ErrNoSecret
	}
	value := strings.TrimSpace(headerValue)
	if value == "" {
		return claim, ErrMissing
	}
	dot := strings.LastIndexByte(value, '.')
	if dot <= 0 || dot == len(value)-1 {
		return claim, ErrMalformed
	}
	stmtBytes, err := base64.RawURLEncoding.DecodeString(value[:dot])
	if err != nil {
		return claim, ErrMalformed
	}
	sig, err := hex.DecodeString(value[dot+1:])
	if err != nil || len(sig) != sha256.Size {
		return claim, ErrMalformed
	}
	stmt := string(stmtBytes)

	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte(stmt))
	if subtle.ConstantTimeCompare(mac.Sum(nil), sig) != 1 {
		return claim, ErrSignature
	}

	parts := strings.Split(stmt, "\n")
	if len(parts) != 9 || parts[0] != Version {
		return claim, ErrMalformed
	}
	if !strings.EqualFold(parts[1], strings.ToUpper(method)) || parts[2] != path {
		// The statement was signed for another method or endpoint.
		return claim, ErrSignature
	}

	claim.Subject = parts[3]
	claim.Role = parts[4]
	claim.OrgID = parts[5]
	if claim.Subject == "" || claim.Role == "" {
		return claim, ErrMalformed
	}
	issuedUnix, err := parseInt64Strict(parts[6])
	if err != nil {
		return claim, ErrMalformed
	}
	expiresUnix, err := parseInt64Strict(parts[7])
	if err != nil {
		return claim, ErrMalformed
	}
	claim.Issued = time.Unix(issuedUnix, 0)
	claim.Expires = time.Unix(expiresUnix, 0)
	claim.Nonce = parts[8]
	if claim.Nonce == "" {
		return claim, ErrMalformed
	}
	if claim.Expires.Sub(claim.Issued) > MaxTTL {
		return claim, ErrMalformed
	}
	if now.Add(ClockSkew).Before(claim.Issued) {
		return claim, ErrExpired
	}
	if now.After(claim.Expires) {
		return claim, ErrExpired
	}
	return claim, nil
}

func parseInt64Strict(s string) (int64, error) {
	if s == "" || len(s) > 20 {
		return 0, ErrMalformed
	}
	var out int64
	for _, ch := range s {
		if ch < '0' || ch > '9' {
			return 0, ErrMalformed
		}
		out = out*10 + int64(ch-'0')
	}
	return out, nil
}

// NonceCache remembers nonces for the statement window, so a captured header
// cannot be replayed while it is still inside its TTL. It is safe for
// concurrent use.
type NonceCache struct {
	mu    sync.Mutex
	seen  map[string]time.Time
	lastS time.Time
}

// NewNonceCache returns an empty cache.
func NewNonceCache() *NonceCache {
	return &NonceCache{seen: make(map[string]time.Time)}
}

// Use records a nonce and reports whether it was fresh. A false return means
// the statement was already consumed.
func (c *NonceCache) Use(nonce string, now time.Time) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.seen == nil {
		c.seen = make(map[string]time.Time)
	}
	if now.Sub(c.lastS) > NonceTTL {
		for key, at := range c.seen {
			if now.Sub(at) > NonceTTL {
				delete(c.seen, key)
			}
		}
		c.lastS = now
	}
	if _, dup := c.seen[nonce]; dup {
		return false
	}
	c.seen[nonce] = now
	return true
}
