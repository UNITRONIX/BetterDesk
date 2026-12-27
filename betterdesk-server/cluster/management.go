package cluster

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/unitronix/betterdesk-server/db"
)

var (
	ErrInvalidInstanceName = errors.New("cluster: invalid instance name")
	ErrInvalidCapability   = errors.New("cluster: unknown capability")
	ErrSelfManagement      = errors.New("cluster: an instance cannot change its own role or capabilities")
	ErrReasonRequired      = errors.New("cluster: a reason is required")
)

// ValidateInstanceName trims and validates an operator-facing instance name.
func ValidateInstanceName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" || utf8.RuneCountInString(name) > 80 {
		return "", ErrInvalidInstanceName
	}
	for _, r := range name {
		if unicode.IsControl(r) {
			return "", ErrInvalidInstanceName
		}
	}
	return name, nil
}

// HashJoinToken returns the hex SHA-256 of a join token.
func HashJoinToken(token string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(token)))
	return hex.EncodeToString(sum[:])
}

// Manager performs authorized instance-management operations shared by the
// panel API and the CLI.
type Manager struct {
	Store db.ClusterStore
	Now   func() time.Time
}

func (m *Manager) now() time.Time {
	if m.Now != nil {
		return m.Now()
	}
	return time.Now().UTC()
}

func (m *Manager) audit(actor, actorInstance, target, action, outcome, oldValue, newValue, details string) {
	entry := &db.ClusterAuditEntry{
		Actor:           actor,
		ActorInstanceID: actorInstance,
		TargetInstance:  target,
		Action:          action,
		Outcome:         outcome,
		OldValue:        oldValue,
		NewValue:        newValue,
		Details:         details,
	}
	if err := m.Store.AddClusterAudit(entry); err != nil {
		log.Printf("cluster: audit write failed (%s %s): %v", action, target, err)
	}
}

// CreateJoinToken issues a one-time join token. Only its hash is stored.
func (m *Manager) CreateJoinToken(actor, actorInstance string, ttl time.Duration) (string, time.Time, error) {
	if ttl <= 0 {
		ttl = 30 * time.Minute
	}
	raw := make([]byte, 24)
	if _, err := rand.Read(raw); err != nil {
		return "", time.Time{}, err
	}
	token := base64.RawURLEncoding.EncodeToString(raw)
	expires := m.now().Add(ttl)
	if err := m.Store.CreateClusterJoinToken(HashJoinToken(token), actor, expires); err != nil {
		return "", time.Time{}, err
	}
	m.audit(actor, actorInstance, "", "join_token.create", "ok", "", "", fmt.Sprintf("expires=%s", expires.UTC().Format(time.RFC3339)))
	return token, expires, nil
}

func capabilityAllowed(cap string) bool {
	for _, c := range db.AllClusterCapabilities {
		if c == cap {
			return true
		}
	}
	return false
}

// Rename changes an instance's display name.
func (m *Manager) Rename(actor, actorInstance, id, name string) (*db.ServerInstance, error) {
	clean, err := ValidateInstanceName(name)
	if err != nil {
		return nil, err
	}
	inst, err := m.Store.GetServerInstance(id)
	if err != nil {
		return nil, err
	}
	if err := m.Store.RenameServerInstance(id, clean); err != nil {
		return nil, err
	}
	inst.Name = clean
	m.audit(actor, actorInstance, id, "instance.rename", "ok", "", clean, "")
	return inst, nil
}

// Approve activates a pending instance.
func (m *Manager) Approve(actor, actorInstance, id string) error {
	inst, err := m.Store.GetServerInstance(id)
	if err != nil {
		return err
	}
	if err := m.Store.ApproveServerInstance(id, actor); err != nil {
		return err
	}
	m.audit(actor, actorInstance, id, "instance.approve", "ok", inst.Status, db.InstanceStatusActive, "")
	return nil
}

// Reject removes a pending instance request.
func (m *Manager) Reject(actor, actorInstance, id string) error {
	inst, err := m.Store.GetServerInstance(id)
	if err != nil {
		return err
	}
	if err := m.Store.RejectServerInstance(id); err != nil {
		return err
	}
	m.audit(actor, actorInstance, id, "instance.reject", "ok", inst.Status, "", "")
	return nil
}

// Promote makes id the single primary configuration authority.
func (m *Manager) Promote(actor, actorInstance, id string) error {
	return m.SetRole(actor, actorInstance, id, db.InstanceRolePrimary)
}

// SetRole changes an instance role (primary/member). Changes are made by an
// operator; an instance cannot self-promote.
func (m *Manager) SetRole(actor, actorInstance, id, role string) error {
	if role != db.InstanceRolePrimary && role != db.InstanceRoleMember {
		return db.ErrInvalidInstanceRole
	}
	if actorInstance != "" && actorInstance == id {
		return ErrSelfManagement
	}
	inst, err := m.Store.GetServerInstance(id)
	if err != nil {
		return err
	}
	if inst.Status != db.InstanceStatusActive {
		return db.ErrInstanceNotActive
	}
	if err := m.Store.SetServerInstanceRole(id, role); err != nil {
		return err
	}
	m.audit(actor, actorInstance, id, "instance.set_role", "ok", inst.Role, role, "")
	return nil
}

// SetCapability grants or removes one capability on an instance.
func (m *Manager) SetCapability(actor, actorInstance, id, capability string, enabled bool) error {
	if !capabilityAllowed(capability) {
		return ErrInvalidCapability
	}
	if actorInstance != "" && actorInstance == id {
		return ErrSelfManagement
	}
	inst, err := m.Store.GetServerInstance(id)
	if err != nil {
		return err
	}
	set := make(map[string]bool)
	for _, c := range inst.Capabilities {
		set[c] = true
	}
	if enabled {
		set[capability] = true
	} else {
		delete(set, capability)
	}
	oldV := strings.Join(inst.Capabilities, ",")
	newList := make([]string, 0, len(set))
	// Keep canonical order.
	for _, c := range db.AllClusterCapabilities {
		if set[c] {
			newList = append(newList, c)
		}
	}
	if err := m.Store.SetServerInstanceCapabilities(id, newList); err != nil {
		return err
	}
	m.audit(actor, actorInstance, id, "instance.set_capability", "ok", oldV, strings.Join(newList, ","),
		fmt.Sprintf("%s=%v", capability, enabled))
	return nil
}

// Revoke remotely disconnects an instance and destroys its credentials.
func (m *Manager) Revoke(actor, actorInstance, id, reason string) error {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return ErrReasonRequired
	}
	inst, err := m.Store.GetServerInstance(id)
	if err != nil {
		return err
	}
	if inst.Status == db.InstanceStatusRevoked {
		return db.ErrInstanceNotRevocable
	}
	if err := m.Store.RevokeServerInstance(id, actor, reason); err != nil {
		return err
	}
	m.audit(actor, actorInstance, id, "instance.revoke", "ok", inst.Status, db.InstanceStatusRevoked, reason)
	return nil
}

// VerifyCapability returns the instance if it is active and holds capability.
func VerifyCapability(inst *db.ServerInstance, capability string) error {
	if inst == nil {
		return db.ErrInstanceNotFound
	}
	switch inst.Status {
	case db.InstanceStatusRevoked:
		return db.ErrInstanceNotActive
	case db.InstanceStatusPending:
		return db.ErrInstanceNotActive
	}
	if !inst.HasCapability(capability) {
		return fmt.Errorf("%w: %s lacks %s", ErrInvalidCapability, inst.ID, capability)
	}
	return nil
}
