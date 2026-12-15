// Package browseragent stores one-time browser support-agent enrollment links.
// Raw link tokens are never persisted; only their SHA-256 hash is stored in
// server_config under bae_<hash>.
package browseragent

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/unitronix/betterdesk-server/db"
)

const configPrefix = "bae_"

const (
	DefaultTTLMinutes = 60
	MaxTTLMinutes     = 24 * 60
	MaxUses           = 1
)

// Enrollment is the persisted one-time link payload.
type Enrollment struct {
	ID          string     `json:"id"`
	Label       string     `json:"label,omitempty"`
	CreatedBy   string     `json:"created_by"`
	CreatedAt   time.Time  `json:"created_at"`
	ExpiresAt   time.Time  `json:"expires_at"`
	RevokedAt   *time.Time `json:"revoked_at,omitempty"`
	UsedAt      *time.Time `json:"used_at,omitempty"`
	DeviceID    string     `json:"device_id,omitempty"`
	UseCount    int        `json:"use_count,omitempty"`
	MaxUses     int        `json:"max_uses"`
	TokenPrefix string     `json:"token_prefix,omitempty"`
}

// Store persists enrollment links in the server config KV.
type Store struct {
	DB db.Database
}

func hashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:24])
}

func newToken() (string, error) {
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func newID() (string, error) {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func (s *Store) configKey(tokenHash string) string {
	return configPrefix + tokenHash
}

// Create issues a new one-time browser-agent enrollment link. The raw token is
// returned exactly once.
func (s *Store) Create(label, createdBy string, ttlMinutes int) (string, *Enrollment, error) {
	if s == nil || s.DB == nil {
		return "", nil, fmt.Errorf("browser agent store not configured")
	}
	if ttlMinutes <= 0 {
		ttlMinutes = DefaultTTLMinutes
	}
	if ttlMinutes > MaxTTLMinutes {
		ttlMinutes = MaxTTLMinutes
	}
	label = strings.TrimSpace(label)
	if len(label) > 128 {
		return "", nil, fmt.Errorf("label too long (max 128 chars)")
	}
	token, err := newToken()
	if err != nil {
		return "", nil, err
	}
	id, err := newID()
	if err != nil {
		return "", nil, err
	}
	now := time.Now().UTC()
	e := &Enrollment{
		ID:          id,
		Label:       label,
		CreatedBy:   strings.TrimSpace(createdBy),
		CreatedAt:   now,
		ExpiresAt:   now.Add(time.Duration(ttlMinutes) * time.Minute),
		MaxUses:     MaxUses,
		TokenPrefix: token[:8],
	}
	payload, err := json.Marshal(e)
	if err != nil {
		return "", nil, err
	}
	if err := s.DB.SetConfig(s.configKey(hashToken(token)), string(payload)); err != nil {
		return "", nil, err
	}
	return token, e, nil
}

func (e *Enrollment) activeError() error {
	if e.RevokedAt != nil {
		return fmt.Errorf("enrollment link revoked")
	}
	if time.Now().UTC().After(e.ExpiresAt) {
		return fmt.Errorf("enrollment link expired")
	}
	if e.MaxUses > 0 && e.UseCount >= e.MaxUses {
		return fmt.Errorf("enrollment link already used")
	}
	return nil
}

// Consume atomically marks a one-time link as used and returns its metadata.
func (s *Store) Consume(token string) (*Enrollment, error) {
	if s == nil || s.DB == nil {
		return nil, fmt.Errorf("browser agent store not configured")
	}
	token = strings.TrimSpace(token)
	if token == "" {
		return nil, fmt.Errorf("missing enrollment token")
	}
	key := s.configKey(hashToken(token))
	for attempt := 0; attempt < 8; attempt++ {
		raw, err := s.DB.GetConfig(key)
		if err != nil || raw == "" {
			return nil, fmt.Errorf("invalid or expired enrollment link")
		}
		var e Enrollment
		if err := json.Unmarshal([]byte(raw), &e); err != nil {
			return nil, fmt.Errorf("invalid enrollment link")
		}
		if err := e.activeError(); err != nil {
			return nil, err
		}
		now := time.Now().UTC()
		e.UseCount++
		e.UsedAt = &now
		replacement, err := json.Marshal(&e)
		if err != nil {
			return nil, err
		}
		swapped, err := s.DB.CompareAndSwapConfig(key, raw, string(replacement))
		if err != nil {
			return nil, err
		}
		if swapped {
			return &e, nil
		}
		time.Sleep(time.Millisecond)
	}
	return nil, fmt.Errorf("enrollment link update conflicted")
}

// RevokeByID marks an enrollment link revoked. Returns true if found.
func (s *Store) RevokeByID(id, createdBy string, admin bool) (bool, error) {
	if s == nil || s.DB == nil {
		return false, fmt.Errorf("browser agent store not configured")
	}
	for attempt := 0; attempt < 8; attempt++ {
		entries, err := s.DB.ListConfigByPrefix(configPrefix)
		if err != nil {
			return false, err
		}
		for _, entry := range entries {
			var e Enrollment
			if err := json.Unmarshal([]byte(entry.Value), &e); err != nil {
				continue
			}
			if e.ID != id {
				continue
			}
			if !admin && createdBy != "" && e.CreatedBy != createdBy {
				return false, fmt.Errorf("forbidden")
			}
			if e.RevokedAt != nil {
				return true, nil
			}
			now := time.Now().UTC()
			e.RevokedAt = &now
			replacement, err := json.Marshal(&e)
			if err != nil {
				return false, err
			}
			swapped, err := s.DB.CompareAndSwapConfig(entry.Key, entry.Value, string(replacement))
			if err != nil {
				return false, err
			}
			if swapped {
				return true, nil
			}
		}
	}
	return false, nil
}

// ListActive returns non-revoked, non-expired, unused enrollment links.
func (s *Store) ListActive(createdBy string, admin bool) ([]*Enrollment, error) {
	if s == nil || s.DB == nil {
		return nil, fmt.Errorf("browser agent store not configured")
	}
	entries, err := s.DB.ListConfigByPrefix(configPrefix)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	out := make([]*Enrollment, 0)
	for _, entry := range entries {
		var e Enrollment
		if err := json.Unmarshal([]byte(entry.Value), &e); err != nil {
			continue
		}
		if e.RevokedAt != nil || now.After(e.ExpiresAt) || (e.MaxUses > 0 && e.UseCount >= e.MaxUses) {
			continue
		}
		if !admin && createdBy != "" && e.CreatedBy != createdBy {
			continue
		}
		cp := e
		out = append(out, &cp)
	}
	return out, nil
}
