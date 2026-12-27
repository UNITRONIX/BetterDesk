package db

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"time"
)

var (
	ErrInstanceNotFound      = errors.New("cluster: instance not found")
	ErrInstanceNotActive     = errors.New("cluster: instance is not active")
	ErrInstanceNotPending    = errors.New("cluster: instance is not pending")
	ErrInstanceNotRevocable  = errors.New("cluster: instance cannot be revoked")
	ErrClusterNoIdentity     = errors.New("cluster: no sealed identity stored")
	ErrInvalidInstanceRole   = errors.New("cluster: invalid instance role")
	ErrClusterJoinTokenSpent = errors.New("cluster: join token invalid or expired")
)

// Cluster instance roles, lifecycle states and capabilities.
const (
	InstanceRolePrimary = "primary"
	InstanceRoleMember  = "member"

	InstanceStatusPending = "pending"
	InstanceStatusActive  = "active"
	InstanceStatusRevoked = "revoked"

	CapWriteGlobalConfig = "write_global_config"
	CapManageInstances   = "manage_instances"
	CapServeSignal       = "serve_signal"
	CapServeRelay        = "serve_relay"
	CapServeAPI          = "serve_api"
	CapServeConsole      = "serve_console"
	CapRunJobs           = "run_jobs"
)

// AllClusterCapabilities is the full capability set granted to a primary.
var AllClusterCapabilities = []string{
	CapWriteGlobalConfig,
	CapManageInstances,
	CapServeSignal,
	CapServeRelay,
	CapServeAPI,
	CapServeConsole,
	CapRunJobs,
}

// DefaultMemberCapabilities is what a member instance may do until an operator
// grants more: serve traffic and run jobs, but never change global config or
// manage other instances.
var DefaultMemberCapabilities = []string{
	CapServeSignal,
	CapServeRelay,
	CapServeAPI,
	CapServeConsole,
	CapRunJobs,
}

// ServerInstance is one BetterDesk server process registered in the shared
// database. Status holds the lifecycle state (pending/active/revoked).
type ServerInstance struct {
	ID              string     `json:"id"`
	Name            string     `json:"name"`
	ServerPublicKey string     `json:"server_public_key,omitempty"`
	OpPublicKey     string     `json:"op_public_key,omitempty"`
	KeyFingerprint  string     `json:"key_fingerprint,omitempty"`
	Hostname        string     `json:"hostname,omitempty"`
	Version         string     `json:"version,omitempty"`
	Mode            string     `json:"mode,omitempty"`
	InternalURL     string     `json:"internal_url,omitempty"`
	PublicURL       string     `json:"public_url,omitempty"`
	Capabilities    []string   `json:"capabilities"`
	Role            string     `json:"role"`
	Status          string     `json:"status"`
	CredentialEpoch int64      `json:"credential_epoch"`
	Meta            string     `json:"-"`
	OriginIP        string     `json:"origin_ip,omitempty"`
	StartedAt       time.Time  `json:"started_at"`
	LastHeartbeatAt time.Time  `json:"last_heartbeat_at"`
	StoppedAt       *time.Time `json:"stopped_at,omitempty"`
	ApprovedBy      string     `json:"approved_by,omitempty"`
	ApprovedAt      *time.Time `json:"approved_at,omitempty"`
	RevokedAt       *time.Time `json:"revoked_at,omitempty"`
	RevokedBy       string     `json:"revoked_by,omitempty"`
	RevokeReason    string     `json:"revoke_reason,omitempty"`
	CreatedAt       time.Time  `json:"created_at"`
	UpdatedAt       time.Time  `json:"updated_at"`
}

// EffectiveStatus derives the operator-facing state from the stored lifecycle
// status and the heartbeat age. TTL is the cluster heartbeat timeout.
func (i *ServerInstance) EffectiveStatus(ttl time.Duration, now time.Time) string {
	if i == nil {
		return ""
	}
	switch i.Status {
	case InstanceStatusRevoked:
		return "revoked"
	case InstanceStatusPending:
		return "pending"
	}
	if i.StoppedAt != nil && !i.StoppedAt.IsZero() {
		return "stopped"
	}
	if ttl > 0 && !i.LastHeartbeatAt.IsZero() && now.Sub(i.LastHeartbeatAt) > ttl {
		return "offline"
	}
	return "online"
}

// HasCapability reports whether the instance holds cap. A primary always holds
// every capability; capabilities are otherwise persisted explicitly.
func (i *ServerInstance) HasCapability(cap string) bool {
	if i == nil || i.Status != InstanceStatusActive {
		return false
	}
	if i.Role == InstanceRolePrimary {
		return true
	}
	for _, c := range i.Capabilities {
		if c == cap {
			return true
		}
	}
	return false
}

// NormalizeCapabilities returns a validated, de-duplicated capability list.
func NormalizeCapabilities(caps []string) []string {
	known := make(map[string]bool, len(AllClusterCapabilities))
	for _, c := range AllClusterCapabilities {
		known[c] = true
	}
	seen := make(map[string]bool, len(caps))
	out := make([]string, 0, len(caps))
	for _, c := range caps {
		if !known[c] || seen[c] {
			continue
		}
		seen[c] = true
		out = append(out, c)
	}
	return out
}

func encodeCapabilities(caps []string) string {
	if caps == nil {
		caps = []string{}
	}
	b, err := json.Marshal(caps)
	if err != nil {
		return "[]"
	}
	return string(b)
}

func decodeCapabilities(raw string) []string {
	if raw == "" {
		return []string{}
	}
	var caps []string
	if err := json.Unmarshal([]byte(raw), &caps); err != nil {
		return []string{}
	}
	if caps == nil {
		return []string{}
	}
	return caps
}

// ClusterIdentity is the sealed, cluster-wide server identity. Private key
// material is encrypted at rest inside SealedPayload with the master key.
type ClusterIdentity struct {
	ServerPublicKey   string    `json:"server_public_key"`
	ProfilePublicKey  string    `json:"profile_public_key"`
	UpdatePublicKey   string    `json:"update_public_key"`
	SealedPayload     string    `json:"-"`
	MasterKeyID       string    `json:"master_key_id"`
	UpdatedByInstance string    `json:"updated_by_instance,omitempty"`
	CreatedAt         time.Time `json:"created_at"`
	UpdatedAt         time.Time `json:"updated_at"`
}

// ClusterJoinToken authorizes a pending instance to join. Only the hash is
// stored; the token value is shown once by the issuing command.
type ClusterJoinToken struct {
	TokenHash  string     `json:"-"`
	CreatedBy  string     `json:"created_by"`
	InstanceID string     `json:"instance_id,omitempty"`
	ExpiresAt  time.Time  `json:"expires_at"`
	UsedAt     *time.Time `json:"used_at,omitempty"`
	CreatedAt  time.Time  `json:"created_at"`
}

// ClusterBlocklistEntry is a shared blocklist row replicated to every instance.
type ClusterBlocklistEntry struct {
	Value     string    `json:"value"`
	Type      string    `json:"type"`
	Reason    string    `json:"reason"`
	CreatedBy string    `json:"created_by"`
	CreatedAt time.Time `json:"created_at"`
}

// ClusterAuditEntry records one instance-management action.
type ClusterAuditEntry struct {
	ID              int64     `json:"id"`
	OccurredAt      time.Time `json:"occurred_at"`
	Actor           string    `json:"actor"`
	ActorInstanceID string    `json:"actor_instance_id,omitempty"`
	TargetInstance  string    `json:"target_instance_id,omitempty"`
	Action          string    `json:"action"`
	Outcome         string    `json:"outcome"`
	OldValue        string    `json:"old_value,omitempty"`
	NewValue        string    `json:"new_value,omitempty"`
	Details         string    `json:"details,omitempty"`
}

// ClusterLease is a time-bounded leadership record for a background job.
type ClusterLease struct {
	Name          string    `json:"name"`
	OwnerInstance string    `json:"owner_instance"`
	Term          int64     `json:"term"`
	AcquiredAt    time.Time `json:"acquired_at"`
	RenewedAt     time.Time `json:"renewed_at"`
	ExpiresAt     time.Time `json:"expires_at"`
}

// ClusterEvent is one entry of the cross-instance invalidation outbox.
type ClusterEvent struct {
	Seq            int64     `json:"seq"`
	EventID        string    `json:"event_id"`
	OriginInstance string    `json:"origin_instance"`
	Topic          string    `json:"topic"`
	Payload        string    `json:"payload"`
	CreatedAt      time.Time `json:"created_at"`
}

// ClusterStore is the shared-database surface used for multi-instance
// coordination. Both SQLite and PostgreSQL implement it; SQLite only ever
// holds the single local instance.
type ClusterStore interface {
	// First-writer-wins bootstrap primitives.
	GetOrCreateConfig(key, candidate string) (value string, created bool, err error)
	CreateInitialAdminIfAbsent(u *User) (created bool, err error)

	// Cluster-wide sealed identity (singleton row).
	GetClusterIdentity() (*ClusterIdentity, error)
	InsertClusterIdentityIfAbsent(id *ClusterIdentity) (created bool, err error)
	UpdateClusterIdentity(id *ClusterIdentity) error

	// Instance registry.
	RegisterServerInstance(inst *ServerInstance) (created bool, err error)
	HeartbeatServerInstance(id, version, hostname, mode, internalURL, publicURL string) error
	MarkServerInstanceStopped(id string) error
	GetServerInstance(id string) (*ServerInstance, error)
	ListServerInstances() ([]*ServerInstance, error)
	RenameServerInstance(id, name string) error
	DeleteServerInstance(id string) error

	// Join authorization and lifecycle management.
	CreateClusterJoinToken(tokenHash, createdBy string, expiresAt time.Time) error
	ConsumeClusterJoinToken(tokenHash string, now time.Time) (bool, error)
	ApproveServerInstance(id, approvedBy string) error
	RejectServerInstance(id string) error
	SetServerInstanceRole(id, role string) error
	SetServerInstanceCapabilities(id string, caps []string) error
	RevokeServerInstance(id, revokedBy, reason string) error
	GetServerInstanceByOpKey(opPubKey string) (*ServerInstance, error)

	// Instance-management audit trail.
	AddClusterAudit(entry *ClusterAuditEntry) error
	ListClusterAudit(limit int) ([]*ClusterAuditEntry, error)

	// Background-job leadership leases (DB clock).
	AcquireClusterLease(name, owner string, ttl time.Duration) (term int64, acquired bool, err error)
	RenewClusterLease(name, owner string, ttl time.Duration) (term int64, ok bool, err error)
	ReleaseClusterLease(name, owner string) error
	ListClusterLeases() ([]*ClusterLease, error)

	// Cross-instance invalidation outbox + wakeup.
	AppendClusterEvent(origin, topic, payload string) (seq int64, err error)
	ReadClusterEvents(afterSeq int64, limit int) ([]*ClusterEvent, error)
	MaxClusterEventSeq() (int64, error)
	GetClusterCursor(instanceID, consumer string) (int64, error)
	SetClusterCursor(instanceID, consumer string, seq int64) error
	PruneClusterEvents(keepFrom time.Time, minSeq int64) error

	// Shared one-time WebSocket tickets.
	StoreWSTicket(ticketHash, username, channel string, expiresAt time.Time) error
	ConsumeWSTicket(ticketHash, channel string, now time.Time) (username string, ok bool, err error)
	PruneWSTickets(now time.Time) error

	// Shared transient auth handoff state (OIDC/2FA login steps).
	PutAuthHandoff(kind, tokenHash, payload string, expiresAt time.Time) error
	TakeAuthHandoff(kind, tokenHash string, now time.Time) (payload string, ok bool, err error)
	PeekAuthHandoff(kind, tokenHash string, now time.Time) (payload string, ok bool, err error)
	DeleteAuthHandoff(kind, tokenHash string) error
	PruneAuthHandoffs(now time.Time) error

	// Shared blocklist entries.
	ListBlocklistEntries() ([]*ClusterBlocklistEntry, error)
	UpsertBlocklistEntry(e *ClusterBlocklistEntry) error
	DeleteBlocklistEntry(entry string) (bool, error)

	// Peer ownership (scoped offline reset).
	SetPeerOwner(peerID, instanceID string) error
	ResetPeersOwnedByInstance(instanceID string) error
	ResetPeersOwnedByDeadInstances(ttl time.Duration) error
}

func newClusterEventID() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return ""
	}
	return hex.EncodeToString(b)
}
