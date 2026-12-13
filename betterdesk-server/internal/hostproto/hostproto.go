// Package hostproto defines the wire protocol between the BetterDesk server
// and the privileged host daemon (hostd). Every envelope is authenticated with
// an HMAC-SHA256 signature over a canonical serialization, and the daemon
// additionally pins the peer credentials of the connecting process.
//
// Design constraints (parity with the retired-by-then JS broker):
//   - one request per connection, payload capped at 16 KB,
//   - replay resistance: timestamp window plus an in-memory nonce set,
//   - fail closed: unknown protocol, action, or signature is always a refusal.
package hostproto

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// ProtocolVersion is bumped on incompatible envelope changes. The panel refuses
// a daemon reporting a different major version, mirroring the broker staleness
// rule.
const ProtocolVersion = 1

// MaxPayloadBytes matches the broker stdin cap.
const MaxPayloadBytes = 16 * 1024

// TimestampWindow is the accepted skew between the panel clock and the daemon.
const TimestampWindow = 60 * time.Second

// DomainSeparator prefixes every canonical serialization so signatures can
// never be reused across other HMAC users in the product.
const domainSeparator = "bdhostd\x01"

var (
	ErrTooLarge      = errors.New("host envelope exceeds the size cap")
	ErrBadJSON       = errors.New("host envelope is not a valid JSON object")
	ErrFutureStamp   = errors.New("host envelope timestamp outside the window")
	ErrUnknownProto  = errors.New("host envelope protocol version not supported")
	ErrBadSignature  = errors.New("host envelope signature invalid")
	ErrReplayed      = errors.New("host envelope nonce already seen")
	ErrMissingFields = errors.New("host envelope is missing required fields")
)

// Envelope is one request. Payload is kept as raw JSON so the signature binds
// the exact bytes the caller marshalled (after canonical re-encoding).
type Envelope struct {
	Proto   int             `json:"proto"`
	ID      string          `json:"id"`
	TS      int64           `json:"ts"`
	Nonce   string          `json:"nonce"`
	Action  string          `json:"action"`
	Payload json.RawMessage `json:"payload,omitempty"`
	Sig     string          `json:"sig"`
}

// Reply is the daemon answer. Error codes are stable strings the panel maps to
// HTTP responses.
type Reply struct {
	Proto   int             `json:"proto"`
	ID      string          `json:"id"`
	Success bool            `json:"success"`
	Action  string          `json:"action,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Code    string          `json:"code,omitempty"`
	Reason  string          `json:"reason,omitempty"`
}

// CanonicalRequest builds the signed serialization:
//
//	"bdhostd\1" || id \n action \n ts \n nonce \n hex(sha256(payloadCanonical))
//
// payloadCanonical is the payload with object keys sorted and insignificant
// whitespace removed, so both sides derive the same digest regardless of
// encoder differences.
func CanonicalRequest(id, action string, ts int64, nonce string, payload json.RawMessage) (string, error) {
	canonicalPayload, err := CanonicalJSON(payload)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(canonicalPayload)
	var b strings.Builder
	b.WriteString(domainSeparator)
	b.WriteString(id)
	b.WriteByte('\n')
	b.WriteString(action)
	b.WriteByte('\n')
	b.WriteString(strconv.FormatInt(ts, 10))
	b.WriteByte('\n')
	b.WriteString(nonce)
	b.WriteByte('\n')
	b.WriteString(hex.EncodeToString(sum[:]))
	return b.String(), nil
}

// CanonicalJSON re-encodes JSON with sorted object keys. json.Marshal on a
// decoded map[string]json.RawMessage already sorts keys alphabetically.
func CanonicalJSON(raw json.RawMessage) ([]byte, error) {
	if len(raw) == 0 {
		return []byte("null"), nil
	}
	var doc any
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.UseNumber()
	if err := dec.Decode(&doc); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrBadJSON, err)
	}
	out, err := json.Marshal(doc)
	if err != nil {
		return nil, err
	}
	return out, nil
}

// Sign produces the hex HMAC-SHA256 of the canonical request.
func Sign(key []byte, canonical string) string {
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(canonical))
	return hex.EncodeToString(mac.Sum(nil))
}

// Verify compares a signature in constant time.
func Verify(key []byte, canonical, signature string) bool {
	want := Sign(key, canonical)
	return hmac.Equal([]byte(want), []byte(strings.ToLower(signature)))
}

// ValidateEnvelopeShape checks the fields the daemon cannot operate without.
func ValidateEnvelopeShape(env *Envelope) error {
	if env.Proto != ProtocolVersion {
		return fmt.Errorf("%w: %d", ErrUnknownProto, env.Proto)
	}
	if env.ID == "" || env.Nonce == "" || env.Action == "" || env.TS == 0 {
		return ErrMissingFields
	}
	return nil
}

// CheckTimestamp rejects envelopes outside the replay window.
func CheckTimestamp(ts int64, now time.Time) error {
	skew := now.Sub(time.UnixMilli(ts))
	if skew < 0 {
		skew = -skew
	}
	if skew > TimestampWindow {
		return ErrFutureStamp
	}
	return nil
}

// DecodeEnvelope parses and size-checks a raw request buffer.
func DecodeEnvelope(data []byte) (*Envelope, error) {
	if len(data) > MaxPayloadBytes {
		return nil, ErrTooLarge
	}
	var env Envelope
	if err := json.Unmarshal(data, &env); err != nil {
		return nil, ErrBadJSON
	}
	if err := ValidateEnvelopeShape(&env); err != nil {
		return nil, err
	}
	return &env, nil
}
