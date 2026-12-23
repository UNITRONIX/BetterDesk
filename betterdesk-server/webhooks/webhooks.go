// Package webhooks delivers BetterDesk server events to per-company HTTPS
// endpoints (Webhooks v1). The emitter subscribes to the in-process events
// bus and queues durable deliveries; the worker POSTs them with a Stripe-style
// HMAC signature, bounded retries with backoff, and disables endpoints that
// keep failing. SSRF hygiene: target hosts must be public unless the operator
// opts in through the webhooks.allow_private_targets setting.
package webhooks

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strconv"
	"time"
)

// Event type names carried on the bus Data["type"] axis and stored in the
// per-endpoint event selection. v1 catalog:
//
//	device.online, device.offline          — peer status transitions
//	session.started, session.closed        — remote session lifecycle
//	registration.pending, registration.approved
//	ticket.created, ticket.assigned, ticket.status_changed, ticket.commented
//	organization.updated
//
// The delivery payload envelope is fixed:
//
//	{"id":"<delivery/event id>","event":"<type>","occurredAt":"<RFC3339 UTC>",
//	 "data":{...}}
const (
	EventDeviceOnline   = "device.online"
	EventDeviceOffline  = "device.offline"
	EventSessionStarted = "session.started"
	EventSessionClosed  = "session.closed"
	EventRegPending     = "registration.pending"
	EventRegApproved    = "registration.approved"
	EventTicketCreated  = "ticket.created"
	EventTicketAssigned = "ticket.assigned"
	EventTicketStatus   = "ticket.status_changed"
	EventTicketComment  = "ticket.commented"
	EventOrgUpdated     = "organization.updated"
)

// AllEvents is the v1 selectable catalog (per-endpoint toggles index into it).
var AllEvents = []string{
	EventDeviceOnline, EventDeviceOffline,
	EventSessionStarted, EventSessionClosed,
	EventRegPending, EventRegApproved,
	EventTicketCreated, EventTicketAssigned, EventTicketStatus, EventTicketComment,
	EventOrgUpdated,
}

// ValidEvent reports whether name is a catalogued v1 event type.
func ValidEvent(name string) bool {
	for _, e := range AllEvents {
		if e == name {
			return true
		}
	}
	return false
}

// Payload is the delivered envelope. JSON field names are part of the
// consumer contract documented in docs/features/WEBHOOKS.md.
type Payload struct {
	ID         string          `json:"id"`
	Event      string          `json:"event"`
	OccurredAt string          `json:"occurredAt"`
	Data       json.RawMessage `json:"data"`
}

// NewPayload builds the envelope with a fresh random event id.
func NewPayload(event string, data any, at time.Time) (Payload, []byte, error) {
	raw, err := json.Marshal(data)
	if err != nil {
		return Payload{}, nil, fmt.Errorf("marshal webhook data: %w", err)
	}
	buf := make([]byte, 12)
	if _, err := rand.Read(buf); err != nil {
		return Payload{}, nil, fmt.Errorf("event id: %w", err)
	}
	p := Payload{
		ID:         "evt_" + hex.EncodeToString(buf),
		Event:      event,
		OccurredAt: at.UTC().Format(time.RFC3339),
		Data:       raw,
	}
	body, err := json.Marshal(p)
	if err != nil {
		return Payload{}, nil, fmt.Errorf("marshal webhook payload: %w", err)
	}
	return p, body, nil
}

// SignatureHeader is the header consumers read. Kept separate from the signer
// so docs and tests name the exact contract.
const SignatureHeader = "X-BetterDesk-Signature"

// SignTime allows deterministic tests; production passes time.Now().
//
// Signing string (documented contract, Stripe-style):
//
//	"<unix-seconds>.<raw JSON body bytes>"
//
// Header value:  t=<unix-seconds>,v1=<hex lowercase HMAC-SHA256(secret, signing string)>
//
// Verify with a 5-minute tolerance window against replay.
func Sign(secret string, body []byte, at time.Time) (header string) {
	ts := strconv.FormatInt(at.Unix(), 10)
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(ts))
	mac.Write([]byte("."))
	mac.Write(body)
	return "t=" + ts + ",v1=" + hex.EncodeToString(mac.Sum(nil))
}

// VerifyHeader recomputes the signature for body/secret and constant-time
// compares it against the header's v1 component; tolerance bounds replay.
func VerifyHeader(secret, header string, body []byte, now time.Time, tolerance time.Duration) bool {
	var tsStr, sig string
	for _, part := range splitCSV(header) {
		if len(part) > 2 && part[0:2] == "t=" {
			tsStr = part[2:]
		} else if len(part) > 3 && part[0:3] == "v1=" {
			sig = part[3:]
		}
	}
	if tsStr == "" || sig == "" {
		return false
	}
	ts, err := strconv.ParseInt(tsStr, 10, 64)
	if err != nil {
		return false
	}
	if delta := now.Unix() - ts; delta > int64(tolerance.Seconds()) || -delta > int64(tolerance.Seconds()) {
		return false
	}
	want := "t=" + tsStr + ",v1="
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(tsStr))
	mac.Write([]byte("."))
	mac.Write(body)
	want += hex.EncodeToString(mac.Sum(nil))
	return hmac.Equal([]byte(want), []byte(header))
}

func splitCSV(s string) []string {
	var out []string
	start := 0
	for i := 0; i < len(s); i++ {
		if s[i] == ',' {
			out = append(out, s[start:i])
			start = i + 1
		}
	}
	return append(out, s[start:])
}

// NewSecret generates the per-endpoint HMAC secret (reveal-once in the panel).
// The secret is a security primitive: when crypto/rand fails there is no safe
// fallback value to degrade to, so the failure is loud rather than silent.
func NewSecret() string {
	buf := make([]byte, 24)
	if _, err := rand.Read(buf); err != nil {
		panic("webhooks: crypto/rand unavailable, refusing to issue a guessable secret: " + err.Error())
	}
	return "whsec_" + hex.EncodeToString(buf)
}
