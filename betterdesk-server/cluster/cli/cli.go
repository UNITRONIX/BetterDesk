// Package cli implements the one-shot cluster commands exposed by the server
// binary (-cluster-*). Installer scripts call these commands so the CLI and
// the panel share one implementation and one database contract.
package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/unitronix/betterdesk-server/cluster"
	"github.com/unitronix/betterdesk-server/config"
	"github.com/unitronix/betterdesk-server/crypto"
	"github.com/unitronix/betterdesk-server/crypto/configvault"
	"github.com/unitronix/betterdesk-server/crypto/instancekeys"
	"github.com/unitronix/betterdesk-server/db"
)

const (
	// DefaultPendingTTL is how long a pending join request stays valid.
	DefaultPendingTTL = 30 * time.Minute
	// DefaultJoinTokenTTL is the default lifetime of a one-time join token.
	DefaultJoinTokenTTL = 30 * time.Minute
)

// Env carries the shared dependencies for one cluster command.
type Env struct {
	DB         db.Database
	Store      db.ClusterStore
	KeyFile    string
	Codec      *configvault.Codec
	InstanceID string
	Version    string
	Now        func() time.Time
}

func (e *Env) now() time.Time {
	if e != nil && e.Now != nil {
		return e.Now().UTC()
	}
	return time.Now().UTC()
}

func newEnv(database db.Database, keyFile string, codec *configvault.Codec, instanceID, version string) (*Env, error) {
	store, ok := database.(db.ClusterStore)
	if !ok {
		return nil, errors.New("cluster: database does not support cluster storage")
	}
	return &Env{DB: database, Store: store, KeyFile: keyFile, Codec: codec, InstanceID: instanceID, Version: version}, nil
}

// IdentitySummary is the public, non-secret description of the sealed identity.
type IdentitySummary struct {
	ServerPublicKey   string    `json:"server_public_key"`
	ServerFingerprint string    `json:"server_key_fingerprint"`
	ProfilePublicKey  string    `json:"profile_public_key,omitempty"`
	UpdatePublicKey   string    `json:"update_public_key,omitempty"`
	MasterKeyID       string    `json:"master_key_id,omitempty"`
	UpdatedByInstance string    `json:"updated_by_instance,omitempty"`
	UpdatedAt         time.Time `json:"updated_at,omitempty"`
}

func summarizeIdentity(row *db.ClusterIdentity) *IdentitySummary {
	if row == nil {
		return nil
	}
	return &IdentitySummary{
		ServerPublicKey:   row.ServerPublicKey,
		ServerFingerprint: cluster.FingerprintPublicKey(row.ServerPublicKey),
		ProfilePublicKey:  row.ProfilePublicKey,
		UpdatePublicKey:   row.UpdatePublicKey,
		MasterKeyID:       row.MasterKeyID,
		UpdatedByInstance: row.UpdatedByInstance,
		UpdatedAt:         row.UpdatedAt,
	}
}

// InstanceView is a server instance with its computed effective status.
type InstanceView struct {
	*db.ServerInstance
	EffectiveStatus string `json:"effective_status"`
	IsSelf          bool   `json:"is_self,omitempty"`
	PendingExpired  bool   `json:"pending_expired,omitempty"`
}

func instanceViews(instances []*db.ServerInstance, ttl time.Duration, now time.Time, selfID string) []InstanceView {
	out := make([]InstanceView, 0, len(instances))
	for _, inst := range instances {
		view := InstanceView{
			ServerInstance:  inst,
			EffectiveStatus: inst.EffectiveStatus(ttl, now),
			IsSelf:          selfID != "" && inst.ID == selfID,
		}
		if inst.Status == db.InstanceStatusPending && !inst.CreatedAt.IsZero() && now.Sub(inst.CreatedAt) > DefaultPendingTTL {
			view.PendingExpired = true
		}
		out = append(out, view)
	}
	return out
}

func heartbeatTTL(cfg *config.Config) time.Duration {
	interval := 10 * time.Second
	if cfg != nil && cfg.ClusterHeartbeatInterval > 0 {
		interval = cfg.ClusterHeartbeatInterval
	}
	return 3 * interval
}

func localInstanceID(env *Env) (string, error) {
	return cluster.ResolveInstanceID(env.KeyFile, env.InstanceID)
}

func audit(env *Env, actor, actorInstance, target, action, outcome, oldValue, newValue, details string) {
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
	_ = env.Store.AddClusterAudit(entry)
}

func actorOrDefault(actor string) string {
	actor = strings.TrimSpace(actor)
	if actor == "" {
		return "cli"
	}
	return actor
}

func localActorInstance(env *Env) string {
	id, err := localInstanceID(env)
	if err != nil {
		return ""
	}
	return id
}

// InitOptions configures -cluster-init.
type InitOptions struct {
	InstanceID   string
	InstanceName string
	Mode         string
	AdvertiseURL string
	PublicURL    string
	APIKeyEnv    string
	JWTSecretEnv string
	Hostname     string
	Actor        string
}

// InitResult is the JSON report printed by -cluster-init.
type InitResult struct {
	Action                string `json:"action"`
	InstanceID            string `json:"instance_id"`
	Name                  string `json:"name"`
	Role                  string `json:"role"`
	Status                string `json:"status"`
	IdentityCreated       bool   `json:"identity_created"`
	InstanceRegistered    bool   `json:"instance_registered"`
	ServerKeyFingerprint  string `json:"server_key_fingerprint"`
	ProfileKeyFingerprint string `json:"profile_key_fingerprint"`
	UpdateKeyFingerprint  string `json:"update_key_fingerprint"`
	OpKeyFingerprint      string `json:"op_key_fingerprint"`
	MasterKeyID           string `json:"master_key_id"`
}

// Init bootstraps the cluster on the first instance: seals the shared identity,
// creates the operational key and registers this instance as the active primary.
func Init(env *Env, cfg *config.Config, opts InitOptions) (*InitResult, error) {
	if env == nil || env.Store == nil {
		return nil, errors.New("cluster: store unavailable")
	}
	if env.Codec == nil || !env.Codec.WritesEnabled() {
		return nil, errors.New("cluster: master key is required to initialize the cluster")
	}
	instanceID, err := cluster.ResolveInstanceID(env.KeyFile, opts.InstanceID)
	if err != nil {
		return nil, err
	}
	instances, err := env.Store.ListServerInstances()
	if err != nil {
		return nil, err
	}
	existing, getErr := env.Store.GetServerInstance(instanceID)
	if getErr != nil && !errors.Is(getErr, db.ErrInstanceNotFound) {
		return nil, getErr
	}
	hasIdentity := true
	if _, idErr := env.Store.GetClusterIdentity(); errors.Is(idErr, db.ErrClusterNoIdentity) {
		hasIdentity = false
	} else if idErr != nil {
		return nil, idErr
	}
	if hasIdentity && len(instances) > 0 {
		if existing == nil {
			return nil, fmt.Errorf("cluster already initialized with %d instance(s); use -cluster-join with a join token to add this node", len(instances))
		}
		if existing.Status == db.InstanceStatusRevoked {
			return nil, fmt.Errorf("instance %s was revoked; choose a new instance id or run -cluster-forget first", instanceID)
		}
	}
	identityBefore, _ := env.Store.GetClusterIdentity()
	identity, err := cluster.EnsureIdentity(cluster.IdentityOptions{
		DB:           env.DB,
		KeyFile:      env.KeyFile,
		Codec:        env.Codec,
		APIKeyEnv:    opts.APIKeyEnv,
		JWTSecretEnv: opts.JWTSecretEnv,
		InstanceID:   instanceID,
	})
	if err != nil {
		return nil, err
	}
	op, err := cluster.EnsureOpIdentity(env.KeyFile)
	if err != nil {
		return nil, err
	}
	name := cluster.DefaultInstanceName(opts.InstanceName)
	if existing != nil {
		if existing.OpPublicKey != "" && existing.OpPublicKey != op.PublicKey {
			return nil, fmt.Errorf("instance %s is already registered with a different operational key (stored fingerprint %s, local %s)",
				instanceID, cluster.FingerprintPublicKey(existing.OpPublicKey), op.Fingerprint)
		}
		name = existing.Name
	}
	role := db.InstanceRolePrimary
	status := db.InstanceStatusActive
	if existing != nil {
		role, status = existing.Role, existing.Status
	}
	hyper := *cfg
	hyper.Mode = opts.Mode
	hyper.ClusterAdvertiseURL = strings.TrimRight(opts.AdvertiseURL, "/")
	hyper.PublicAPIURL = opts.PublicURL
	hostname := strings.TrimSpace(opts.Hostname)
	if hostname == "" {
		hostname, _ = os.Hostname()
	}
	inst := &db.ServerInstance{
		ID:              instanceID,
		Name:            name,
		ServerPublicKey: identity.KeyPair.PublicKeyBase64(),
		OpPublicKey:     op.PublicKey,
		KeyFingerprint:  op.Fingerprint,
		Hostname:        hostname,
		Version:         env.Version,
		Mode:            hyper.Mode,
		InternalURL:     hyper.ClusterAdvertiseURL,
		PublicURL:       hyper.PublicAPIURL,
		Role:            role,
		Status:          status,
		CredentialEpoch: 1,
	}
	if role == db.InstanceRolePrimary {
		inst.Capabilities = append([]string{}, db.AllClusterCapabilities...)
	} else {
		inst.Capabilities = append([]string{}, db.DefaultMemberCapabilities...)
	}
	if existing != nil {
		inst.CredentialEpoch = existing.CredentialEpoch
	}
	_, err = env.Store.RegisterServerInstance(inst)
	if err != nil {
		return nil, err
	}
	// A fresh cluster init on an existing unsealed DB may still find a single
	// auto-registered local row; make sure this node is active primary.
	if existing == nil {
		if err := env.Store.ApproveServerInstance(instanceID, actorOrDefault(opts.Actor)); err != nil && !errors.Is(err, db.ErrInstanceNotPending) {
			return nil, err
		}
	}
	audit(env, actorOrDefault(opts.Actor), instanceID, instanceID, "cluster.init", "ok", "", role, "identity_created="+fmt.Sprint(identity.Created))
	row, _ := env.Store.GetClusterIdentity()
	return &InitResult{
		Action:                "cluster-init",
		InstanceID:            instanceID,
		Name:                  name,
		Role:                  role,
		Status:                status,
		IdentityCreated:       identity.Created || (identityBefore == nil && row != nil),
		InstanceRegistered:    true,
		ServerKeyFingerprint:  cluster.FingerprintPublicKey(identity.KeyPair.PublicKeyBase64()),
		ProfileKeyFingerprint: cluster.FingerprintPublicKey(identity.InstanceKeys.Profile.PublicKeyBase64()),
		UpdateKeyFingerprint:  cluster.FingerprintPublicKey(identity.InstanceKeys.Update.PublicKeyBase64()),
		OpKeyFingerprint:      op.Fingerprint,
		MasterKeyID:           env.Codec.KeyID(),
	}, nil
}

// JoinOptions configures -cluster-join.
type JoinOptions struct {
	Token        string
	InstanceID   string
	InstanceName string
	Mode         string
	AdvertiseURL string
	PublicURL    string
	Hostname     string
	OriginIP     string
	Actor        string
}

// JoinResult is the JSON report printed by -cluster-join.
type JoinResult struct {
	Action        string `json:"action"`
	InstanceID    string `json:"instance_id"`
	Name          string `json:"name"`
	Role          string `json:"role"`
	Status        string `json:"status"`
	OpFingerprint string `json:"op_key_fingerprint"`
	TokenConsumed bool   `json:"token_consumed"`
	Message       string `json:"message,omitempty"`
}

// Join registers this node as a pending member in an initialized cluster. The
// sealed identity is only verified, never materialized, until approval.
func Join(env *Env, cfg *config.Config, opts JoinOptions) (*JoinResult, error) {
	if env == nil || env.Store == nil {
		return nil, errors.New("cluster: store unavailable")
	}
	if env.Codec == nil || !env.Codec.WritesEnabled() {
		return nil, errors.New("cluster: master key is required to verify the cluster identity")
	}
	token := strings.TrimSpace(opts.Token)
	if token == "" {
		return nil, errors.New("cluster: join token is required (-join-token)")
	}
	if _, err := cluster.VerifyIdentityCodec(env.Store, env.Codec); err != nil {
		if errors.Is(err, db.ErrClusterNoIdentity) {
			return nil, errors.New("cluster: this database is not initialized; run -cluster-init on the primary first")
		}
		return nil, fmt.Errorf("cluster: master key does not match the cluster identity: %w", err)
	}
	instanceID, err := cluster.ResolveInstanceID(env.KeyFile, opts.InstanceID)
	if err != nil {
		return nil, err
	}
	op, err := cluster.EnsureOpIdentity(env.KeyFile)
	if err != nil {
		return nil, err
	}
	existing, getErr := env.Store.GetServerInstance(instanceID)
	if getErr != nil && !errors.Is(getErr, db.ErrInstanceNotFound) {
		return nil, getErr
	}
	if existing != nil {
		switch existing.Status {
		case db.InstanceStatusRevoked:
			return nil, fmt.Errorf("instance %s was revoked and cannot rejoin; choose a new instance id", instanceID)
		case db.InstanceStatusActive:
			if existing.OpPublicKey == op.PublicKey {
				return &JoinResult{
					Action: "cluster-join", InstanceID: instanceID, Name: existing.Name,
					Role: existing.Role, Status: existing.Status, OpFingerprint: op.Fingerprint,
					TokenConsumed: false, Message: "instance is already active",
				}, nil
			}
			return nil, fmt.Errorf("instance %s is active with a different operational key (stored fingerprint %s, local %s); refusing takeover",
				instanceID, cluster.FingerprintPublicKey(existing.OpPublicKey), op.Fingerprint)
		case db.InstanceStatusPending:
			if existing.OpPublicKey != op.PublicKey {
				return nil, fmt.Errorf("pending instance %s is registered with a different operational key (stored fingerprint %s, local %s)",
					instanceID, cluster.FingerprintPublicKey(existing.OpPublicKey), op.Fingerprint)
			}
			return &JoinResult{
				Action: "cluster-join", InstanceID: instanceID, Name: existing.Name,
				Role: existing.Role, Status: existing.Status, OpFingerprint: op.Fingerprint,
				TokenConsumed: false, Message: "join request already pending approval",
			}, nil
		}
	}
	if other, err := env.Store.GetServerInstanceByOpKey(op.PublicKey); err == nil && other != nil && other.ID != instanceID {
		return nil, fmt.Errorf("operational key is already bound to instance %s; refusing duplicate key (quarantine)", other.ID)
	}
	now := env.now()
	consumed, err := env.Store.ConsumeClusterJoinToken(cluster.HashJoinToken(token), now)
	if err != nil {
		return nil, err
	}
	if !consumed {
		return nil, db.ErrClusterJoinTokenSpent
	}
	name, err := cluster.ValidateInstanceName(cluster.DefaultInstanceName(opts.InstanceName))
	if err != nil {
		return nil, err
	}
	hostname := strings.TrimSpace(opts.Hostname)
	if hostname == "" {
		hostname, _ = os.Hostname()
	}
	mode := cfg.Mode
	if opts.Mode != "" {
		mode = opts.Mode
	}
	inst := &db.ServerInstance{
		ID:              instanceID,
		Name:            name,
		OpPublicKey:     op.PublicKey,
		KeyFingerprint:  op.Fingerprint,
		Hostname:        hostname,
		Version:         env.Version,
		Mode:            mode,
		InternalURL:     strings.TrimRight(opts.AdvertiseURL, "/"),
		PublicURL:       opts.PublicURL,
		Capabilities:    append([]string{}, db.DefaultMemberCapabilities...),
		Role:            db.InstanceRoleMember,
		Status:          db.InstanceStatusPending,
		CredentialEpoch: 1,
		OriginIP:        strings.TrimSpace(opts.OriginIP),
	}
	created, err := env.Store.RegisterServerInstance(inst)
	if err != nil {
		return nil, err
	}
	if !created {
		return nil, fmt.Errorf("cluster: instance %s or its operational key is already registered; refusing duplicate join", instanceID)
	}
	audit(env, actorOrDefault(opts.Actor), instanceID, instanceID, "instance.join", "pending", "", "pending", "join token consumed")
	return &JoinResult{
		Action: "cluster-join", InstanceID: instanceID, Name: name,
		Role: db.InstanceRoleMember, Status: db.InstanceStatusPending,
		OpFingerprint: op.Fingerprint, TokenConsumed: true,
		Message: "registered as pending; approve it from the primary instance or CLI, then start the server",
	}, nil
}

// StatusReport is the JSON report printed by -cluster-status.
type StatusReport struct {
	Action              string             `json:"action"`
	LocalInstanceID     string             `json:"local_instance_id"`
	ClusterIdentity     *IdentitySummary   `json:"cluster_identity,omitempty"`
	PrimaryInstanceID   string             `json:"primary_instance_id,omitempty"`
	LeaderInstanceID    string             `json:"leader_instance_id,omitempty"`
	HeartbeatTTLSeconds int                `json:"heartbeat_ttl_seconds"`
	Total               int                `json:"total"`
	Online              int                `json:"online"`
	Offline             int                `json:"offline"`
	Pending             int                `json:"pending"`
	Revoked             int                `json:"revoked"`
	ThisInstance        *InstanceView      `json:"this_instance,omitempty"`
	Instances           []InstanceView     `json:"instances"`
	Leases              []*db.ClusterLease `json:"leases,omitempty"`
}

// Status reports the instance registry, identity summary and lease table.
func Status(env *Env, cfg *config.Config) (*StatusReport, error) {
	instances, err := env.Store.ListServerInstances()
	if err != nil {
		return nil, err
	}
	now := env.now()
	ttl := heartbeatTTL(cfg)
	selfID, _ := localInstanceID(env)
	views := instanceViews(instances, ttl, now, selfID)
	report := &StatusReport{
		Action:              "cluster-status",
		LocalInstanceID:     selfID,
		HeartbeatTTLSeconds: int(ttl.Seconds()),
		Total:               len(views),
		Instances:           views,
	}
	if row, identErr := env.Store.GetClusterIdentity(); identErr == nil {
		report.ClusterIdentity = summarizeIdentity(row)
	} else if !errors.Is(identErr, db.ErrClusterNoIdentity) {
		return nil, identErr
	}
	for i := range views {
		inst := views[i]
		switch inst.EffectiveStatus {
		case "online":
			report.Online++
		case "pending":
			report.Pending++
		case "revoked":
			report.Revoked++
		default:
			report.Offline++
		}
		if inst.Role == db.InstanceRolePrimary && inst.Status != db.InstanceStatusRevoked && report.PrimaryInstanceID == "" {
			report.PrimaryInstanceID = inst.ID
		}
		if inst.IsSelf {
			copy := inst
			report.ThisInstance = &copy
		}
	}
	if leases, leaseErr := env.Store.ListClusterLeases(); leaseErr == nil {
		report.Leases = leases
		for _, lease := range leases {
			if lease.Name == "leader" && lease.ExpiresAt.After(now) {
				report.LeaderInstanceID = lease.OwnerInstance
			}
		}
	}
	return report, nil
}

// PendingReport is the JSON report printed by -cluster-pending.
type PendingReport struct {
	Action    string         `json:"action"`
	Count     int            `json:"count"`
	Expired   int            `json:"expired"`
	Instances []InstanceView `json:"instances"`
}

// Pending lists instances awaiting approval.
func Pending(env *Env, cfg *config.Config) (*PendingReport, error) {
	instances, err := env.Store.ListServerInstances()
	if err != nil {
		return nil, err
	}
	now := env.now()
	views := instanceViews(instances, heartbeatTTL(cfg), now, "")
	out := &PendingReport{Action: "cluster-pending", Instances: []InstanceView{}}
	for _, v := range views {
		if v.Status == db.InstanceStatusPending {
			out.Instances = append(out.Instances, v)
			if v.PendingExpired {
				out.Expired++
			}
		}
	}
	out.Count = len(out.Instances)
	return out, nil
}

// AuditReport is the JSON report printed by -cluster-audit.
type AuditReport struct {
	Action  string                  `json:"action"`
	Count   int                     `json:"count"`
	Entries []*db.ClusterAuditEntry `json:"entries"`
}

// Audit returns recent instance-management audit entries.
func Audit(env *Env, limit int) (*AuditReport, error) {
	entries, err := env.Store.ListClusterAudit(limit)
	if err != nil {
		return nil, err
	}
	if entries == nil {
		entries = []*db.ClusterAuditEntry{}
	}
	return &AuditReport{Action: "cluster-audit", Count: len(entries), Entries: entries}, nil
}

// JoinTokenResult is the JSON report printed by -cluster-join-token.
type JoinTokenResult struct {
	Action         string    `json:"action"`
	Token          string    `json:"token"`
	ExpiresAt      time.Time `json:"expires_at"`
	TTLSeconds     int       `json:"ttl_seconds"`
	IssuedBy       string    `json:"issued_by"`
	InstanceID     string    `json:"issuer_instance_id,omitempty"`
	StoredHashOnly bool      `json:"stored_hash_only"`
}

// CreateJoinToken issues a one-time join token through the shared manager.
func CreateJoinToken(env *Env, actor string, ttl time.Duration) (*JoinTokenResult, error) {
	if ttl <= 0 {
		ttl = DefaultJoinTokenTTL
	}
	localID := localActorInstance(env)
	mgr := &cluster.Manager{Store: env.Store}
	token, expires, err := mgr.CreateJoinToken(actorOrDefault(actor), localID, ttl)
	if err != nil {
		return nil, err
	}
	return &JoinTokenResult{
		Action:         "cluster-join-token",
		Token:          token,
		ExpiresAt:      expires,
		TTLSeconds:     int(ttl.Seconds()),
		IssuedBy:       actorOrDefault(actor),
		InstanceID:     localID,
		StoredHashOnly: true,
	}, nil
}

// Rename changes an instance display name.
func Rename(env *Env, actor, id, name string) (*db.ServerInstance, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return nil, errors.New("cluster: instance id is required")
	}
	mgr := &cluster.Manager{Store: env.Store}
	return mgr.Rename(actorOrDefault(actor), localActorInstance(env), id, name)
}

// Approve activates a pending instance.
func Approve(env *Env, actor, id string) error {
	id = strings.TrimSpace(id)
	if id == "" {
		return errors.New("cluster: instance id is required")
	}
	mgr := &cluster.Manager{Store: env.Store}
	return mgr.Approve(actorOrDefault(actor), localActorInstance(env), id)
}

// Reject removes a pending instance request.
func Reject(env *Env, actor, id string) error {
	id = strings.TrimSpace(id)
	if id == "" {
		return errors.New("cluster: instance id is required")
	}
	mgr := &cluster.Manager{Store: env.Store}
	return mgr.Reject(actorOrDefault(actor), localActorInstance(env), id)
}

// SetRole changes an instance role.
func SetRole(env *Env, actor, id, role string) error {
	id = strings.TrimSpace(id)
	if id == "" {
		return errors.New("cluster: instance id is required")
	}
	mgr := &cluster.Manager{Store: env.Store}
	return mgr.SetRole(actorOrDefault(actor), localActorInstance(env), id, strings.TrimSpace(role))
}

// Promote makes id the single primary instance.
func Promote(env *Env, actor, id string) error {
	id = strings.TrimSpace(id)
	if id == "" {
		return errors.New("cluster: instance id is required")
	}
	mgr := &cluster.Manager{Store: env.Store}
	return mgr.Promote(actorOrDefault(actor), localActorInstance(env), id)
}

// SetCapability grants or removes one capability.
func SetCapability(env *Env, actor, id, capability string, enabled bool) error {
	id = strings.TrimSpace(id)
	if id == "" {
		return errors.New("cluster: instance id is required")
	}
	mgr := &cluster.Manager{Store: env.Store}
	return mgr.SetCapability(actorOrDefault(actor), localActorInstance(env), id, strings.TrimSpace(capability), enabled)
}

// Revoke remotely revokes an instance and destroys its credentials.
func Revoke(env *Env, actor, id, reason string) error {
	id = strings.TrimSpace(id)
	if id == "" {
		return errors.New("cluster: instance id is required")
	}
	if local := localActorInstance(env); local != "" && local == id {
		return errors.New("cluster: refusing to revoke the local instance from itself; run revoke from another instance")
	}
	mgr := &cluster.Manager{Store: env.Store}
	return mgr.Revoke(actorOrDefault(actor), localActorInstance(env), id, reason)
}

// RotateSharedCredentials replaces the shared API key and JWT secret sealed in
// the cluster identity. Instances must be restarted to adopt the new secrets.
func RotateSharedCredentials(env *Env, actor, id string) (*RepairResult, error) {
	if env == nil || env.Store == nil {
		return nil, errors.New("cluster: store unavailable")
	}
	if env.Codec == nil || !env.Codec.WritesEnabled() {
		return nil, errors.New("cluster: master key is required to rotate cluster credentials")
	}
	fingerprint, err := cluster.RotateSharedSecrets(env.DB, env.Codec, localActorInstance(env))
	if err != nil {
		return nil, err
	}
	res := &RepairResult{
		Action:  "cluster-rotate-credentials",
		Kind:    "credentials",
		Changed: true,
		Summary: "shared cluster API key and JWT secret rotated; restart every instance and console to adopt them",
		Details: []string{"server key fingerprint " + cluster.FingerprintPublicKey(fingerprint)},
	}
	audit(env, actorOrDefault(actor), localActorInstance(env), strings.TrimSpace(id), "cluster.rotate_credentials", "ok", "", "rotated", res.Summary)
	return res, nil
}

// ForgetOptions configures -cluster-forget.
type ForgetOptions struct {
	ID    string
	Actor string
	Force bool
}

// Forget removes an inactive instance row (revoked, pending, offline or
// stopped). Active online instances require Force. Revoked instances keep
// their audit trail; forgetting only clears the registry row.
func Forget(env *Env, cfg *config.Config, opts ForgetOptions) error {
	id := strings.TrimSpace(opts.ID)
	if id == "" {
		return errors.New("cluster: instance id is required")
	}
	if local := localActorInstance(env); local != "" && local == id {
		return errors.New("cluster: refusing to forget the local instance")
	}
	inst, err := env.Store.GetServerInstance(id)
	if err != nil {
		return err
	}
	ttl := heartbeatTTL(cfg)
	now := env.now()
	if !opts.Force {
		switch inst.Status {
		case db.InstanceStatusRevoked, db.InstanceStatusPending:
		default:
			if eff := inst.EffectiveStatus(ttl, now); eff == "online" {
				return fmt.Errorf("cluster: instance %s is online (%s); revoke or stop it first, or pass -force", id, inst.Role)
			}
		}
	}
	if err := env.Store.DeleteServerInstance(id); err != nil {
		return err
	}
	audit(env, actorOrDefault(opts.Actor), localActorInstance(env), id, "instance.forget", "ok",
		inst.Status, "", "name="+inst.Name)
	return nil
}

// VerifyIssue is one finding from -cluster-verify.
type VerifyIssue struct {
	Code     string `json:"code"`
	Severity string `json:"severity"`
	Instance string `json:"instance_id,omitempty"`
	Message  string `json:"message"`
}

// VerifyReport is the JSON report printed by -cluster-verify.
type VerifyReport struct {
	Action          string           `json:"action"`
	OK              bool             `json:"ok"`
	LocalInstanceID string           `json:"local_instance_id"`
	PrimaryID       string           `json:"primary_instance_id,omitempty"`
	LeaderID        string           `json:"leader_instance_id,omitempty"`
	Identity        *IdentitySummary `json:"cluster_identity,omitempty"`
	Issues          []VerifyIssue    `json:"issues"`
	InstanceCount   int              `json:"instance_count"`
}

// Verify checks cluster identity, local keys, registry invariants, split
// brain risks and stale leases. Warnings do not fail verification; errors do.
func Verify(env *Env, cfg *config.Config) (*VerifyReport, error) {
	now := env.now()
	ttl := heartbeatTTL(cfg)
	selfID, _ := localInstanceID(env)
	report := &VerifyReport{
		Action:          "cluster-verify",
		OK:              true,
		LocalInstanceID: selfID,
		Issues:          []VerifyIssue{},
	}
	add := func(severity, code, instance, message string, args ...any) {
		report.Issues = append(report.Issues, VerifyIssue{
			Code: code, Severity: severity, Instance: instance, Message: fmt.Sprintf(message, args...),
		})
	}
	identity, identErr := env.Store.GetClusterIdentity()
	if errors.Is(identErr, db.ErrClusterNoIdentity) {
		add("error", "identity_missing", "", "cluster identity is not sealed in the database")
	} else if identErr != nil {
		return nil, identErr
	} else {
		report.Identity = summarizeIdentity(identity)
		if env.Codec == nil || !env.Codec.WritesEnabled() {
			add("error", "master_key_missing", "", "master key is not loaded; cannot verify sealed identity")
		} else if _, err := cluster.VerifyIdentityCodec(env.Store, env.Codec); err != nil {
			add("error", "identity_unreadable", "", "sealed identity cannot be opened: %v", err)
		}
		verifyLocalKeys(env, identity, add)
	}
	instances, err := env.Store.ListServerInstances()
	if err != nil {
		return nil, err
	}
	report.InstanceCount = len(instances)
	view := instanceViews(instances, ttl, now, selfID)
	activePrimaries := 0
	keyOwners := map[string][]string{}
	var local *InstanceView
	for i := range view {
		v := view[i]
		if v.ID == selfID {
			copy := v
			local = &copy
		}
		if v.Role == db.InstanceRolePrimary && v.Status != db.InstanceStatusRevoked {
			activePrimaries++
			if report.PrimaryID == "" {
				report.PrimaryID = v.ID
			} else {
				add("error", "multiple_primary", v.ID, "more than one non-revoked primary instance (%s and %s)", report.PrimaryID, v.ID)
			}
		}
		if v.Status == db.InstanceStatusPending && v.PendingExpired {
			add("warning", "pending_expired", v.ID, "pending join request is older than %s; reject or repair pending", DefaultPendingTTL)
		}
		if v.Status == db.InstanceStatusRevoked && v.OpPublicKey != "" {
			add("error", "revoked_key_retained", v.ID, "revoked instance still has an operational key stored")
		}
		if v.Status != db.InstanceStatusRevoked && v.OpPublicKey != "" {
			keyOwners[v.OpPublicKey] = append(keyOwners[v.OpPublicKey], v.ID)
		}
		if v.Status == db.InstanceStatusActive && v.EffectiveStatus == "online" && v.OpPublicKey == "" {
			add("error", "op_key_missing", v.ID, "active instance has no registered operational key")
		}
	}
	if activePrimaries == 0 {
		add("warning", "no_primary", "", "no primary instance is designated; global configuration writes are blocked")
	}
	for pub, ids := range keyOwners {
		if len(ids) > 1 {
			sort.Strings(ids)
			add("error", "duplicate_op_key", strings.Join(ids, ","),
				"operational key fingerprint %s is shared by instances %s; quarantine required", cluster.FingerprintPublicKey(pub), strings.Join(ids, ", "))
		}
	}
	if selfID != "" {
		if local == nil {
			add("error", "local_not_registered", selfID, "local instance %s is not registered in this database", selfID)
		} else {
			if local.Status == db.InstanceStatusPending {
				add("error", "local_pending", selfID, "local instance is pending approval")
			}
			if local.Status == db.InstanceStatusRevoked {
				add("error", "local_revoked", selfID, "local instance has been revoked; rotate identity and re-enroll")
			}
			if local.Status == db.InstanceStatusActive && local.OpPublicKey == "" {
				add("error", "local_op_key_unregistered", selfID, "local instance has no operational key registered")
			}
			if local.OpPublicKey != "" {
				if op, err := cluster.LoadOpIdentity(env.KeyFile); err == nil && op.PublicKey != local.OpPublicKey {
					add("error", "local_op_key_mismatch", selfID,
						"local operational key fingerprint %s does not match registered key %s",
						op.Fingerprint, cluster.FingerprintPublicKey(local.OpPublicKey))
				}
			}
		}
	}
	leases, leaseErr := env.Store.ListClusterLeases()
	if leaseErr == nil {
		byID := map[string]*db.ServerInstance{}
		for _, inst := range instances {
			byID[inst.ID] = inst
		}
		for _, lease := range leases {
			if lease.Name == "leader" && lease.ExpiresAt.After(now) {
				report.LeaderID = lease.OwnerInstance
			}
			if !lease.ExpiresAt.After(now) {
				add("warning", "lease_expired", lease.OwnerInstance, "lease %q owned by %s is expired", lease.Name, lease.OwnerInstance)
				continue
			}
			owner := byID[lease.OwnerInstance]
			if owner == nil {
				add("error", "lease_orphan", lease.OwnerInstance, "lease %q is held by unknown instance %s", lease.Name, lease.OwnerInstance)
			} else if owner.Status == db.InstanceStatusRevoked {
				add("error", "lease_revoked_owner", lease.OwnerInstance, "lease %q is held by revoked instance %s", lease.Name, lease.OwnerInstance)
			}
		}
	}
	for _, issue := range report.Issues {
		if issue.Severity == "error" {
			report.OK = false
		}
	}
	return report, nil
}

func verifyLocalOpMatches(env *Env, op *cluster.OpIdentity, add func(severity, code, instance, message string, args ...any)) {
	selfID, err := localInstanceID(env)
	if err != nil || selfID == "" {
		return
	}
	inst, err := env.Store.GetServerInstance(selfID)
	if err != nil {
		return
	}
	if inst.OpPublicKey != "" && inst.OpPublicKey != op.PublicKey {
		add("error", "local_op_key_mismatch", selfID,
			"local operational key fingerprint %s does not match registered key %s",
			op.Fingerprint, cluster.FingerprintPublicKey(inst.OpPublicKey))
	}
}

func verifyLocalKeys(env *Env, identity *db.ClusterIdentity, add func(severity, code, instance, message string, args ...any)) {
	if kp, err := crypto.LoadKeyPair(env.KeyFile); err != nil {
		if os.IsNotExist(err) {
			add("warning", "local_server_key_missing", "", "local server key is missing; it is materialized from the sealed identity on startup or repair identity")
		} else {
			add("error", "local_server_key_unreadable", "", "local server key cannot be loaded: %v", err)
		}
	} else if identity.ServerPublicKey != "" && kp.PublicKeyBase64() != identity.ServerPublicKey {
		add("error", "local_server_key_mismatch", "", "local server key fingerprint %s does not match cluster identity %s",
			cluster.FingerprintPublicKey(kp.PublicKeyBase64()), cluster.FingerprintPublicKey(identity.ServerPublicKey))
	}
	if op, err := cluster.LoadOpIdentity(env.KeyFile); err != nil {
		if os.IsNotExist(err) {
			add("warning", "local_op_key_missing", "", "local operational key is missing; run -cluster-repair identity on an active instance")
		} else {
			add("error", "local_op_key_unreadable", "", "local operational key cannot be loaded: %v", err)
		}
	} else if op.PublicKey == "" {
		add("error", "local_op_key_empty", "", "local operational key is empty")
	} else {
		verifyLocalOpMatches(env, op, add)
	}
	keysDir := filepath.Dir(env.KeyFile)
	mgr := instancekeys.NewManager(keysDir)
	if set, err := mgr.Peek(); err != nil {
		add("warning", "local_support_keys_missing", "", "Quick Support signing keys are not materialized yet: %v", err)
	} else {
		if identity.ProfilePublicKey != "" && set.Profile.PublicKeyBase64() != identity.ProfilePublicKey {
			add("error", "local_profile_key_mismatch", "", "local Quick Support profile key does not match cluster identity")
		}
		if identity.UpdatePublicKey != "" && set.Update.PublicKeyBase64() != identity.UpdatePublicKey {
			add("error", "local_profile_key_mismatch", "", "local Quick Support update key does not match cluster identity")
		}
	}
}

// RepairResult is the JSON report printed by -cluster-repair.
type RepairResult struct {
	Action  string   `json:"action"`
	Kind    string   `json:"kind"`
	Changed bool     `json:"changed"`
	Summary string   `json:"summary"`
	Details []string `json:"details,omitempty"`
}

// Repair applies a safe, idempotent cluster repair.
func Repair(env *Env, cfg *config.Config, kind, instanceName, advertiseURL, publicURL, apiKeyEnv, jwtSecretEnv, actor string) (*RepairResult, error) {
	kind = strings.ToLower(strings.TrimSpace(kind))
	switch kind {
	case "identity", "keys", "config", "pending", "leases", "peers", "permissions":
	default:
		return nil, fmt.Errorf("cluster: unknown repair kind %q (supported: identity, keys, config, pending, leases, peers, permissions)", kind)
	}
	res := &RepairResult{Action: "cluster-repair", Kind: kind}
	localID, err := localInstanceID(env)
	if err != nil {
		return nil, err
	}
	switch kind {
	case "identity":
		if env.Codec == nil || !env.Codec.WritesEnabled() {
			return nil, errors.New("cluster: master key is required to repair cluster identity")
		}
		identity, err := cluster.EnsureIdentity(cluster.IdentityOptions{
			DB: env.DB, KeyFile: env.KeyFile, Codec: env.Codec,
			APIKeyEnv: apiKeyEnv, JWTSecretEnv: jwtSecretEnv, InstanceID: localID,
		})
		if err != nil {
			return nil, err
		}
		op, err := cluster.EnsureOpIdentity(env.KeyFile)
		if err != nil {
			return nil, err
		}
		if inst, err := env.Store.GetServerInstance(localID); err == nil {
			if inst.Status == db.InstanceStatusActive && inst.OpPublicKey == "" {
				inst.OpPublicKey = op.PublicKey
				inst.KeyFingerprint = op.Fingerprint
				if _, err := env.Store.RegisterServerInstance(inst); err != nil {
					return nil, err
				}
				res.Changed = true
				res.Details = append(res.Details, "registered missing operational key for "+localID)
			} else if inst.OpPublicKey != "" && inst.OpPublicKey != op.PublicKey {
				return nil, fmt.Errorf("cluster: local operational key does not match registered key for %s; refusing repair (rotate instance instead)", localID)
			}
		}
		if err := cluster.ResyncIdentitySecrets(env.DB, env.Codec); err != nil {
			return nil, err
		}
		res.Changed = true
		res.Summary = "cluster identity verified and local key material synchronized"
		res.Details = append(res.Details,
			"server key fingerprint "+cluster.FingerprintPublicKey(identity.KeyPair.PublicKeyBase64()),
			"operational key fingerprint "+op.Fingerprint)
		audit(env, actorOrDefault(actor), localID, localID, "cluster.repair", "ok", "", kind, res.Summary)

	case "keys":
		identity, err := cluster.VerifyIdentityCodec(env.Store, env.Codec)
		if err != nil {
			return nil, err
		}
		if _, err := cluster.EnsureIdentity(cluster.IdentityOptions{
			DB: env.DB, KeyFile: env.KeyFile, Codec: env.Codec,
			APIKeyEnv: apiKeyEnv, JWTSecretEnv: jwtSecretEnv, InstanceID: localID,
		}); err != nil {
			return nil, err
		}
		op, err := cluster.EnsureOpIdentity(env.KeyFile)
		if err != nil {
			return nil, err
		}
		res.Changed = true
		res.Summary = "local key material materialized from sealed cluster identity"
		res.Details = []string{
			"server key fingerprint " + cluster.FingerprintPublicKey(identity.ServerPublicKey),
			"operational key fingerprint " + op.Fingerprint,
		}
		audit(env, actorOrDefault(actor), localID, localID, "cluster.repair", "ok", "", kind, res.Summary)

	case "config":
		if env.Codec == nil || !env.Codec.WritesEnabled() {
			return nil, errors.New("cluster: master key is required to resync configuration secrets")
		}
		if err := cluster.ResyncIdentitySecrets(env.DB, env.Codec); err != nil {
			return nil, err
		}
		res.Changed = true
		res.Summary = "shared api_key and jwt_secret synchronized from sealed cluster identity"
		audit(env, actorOrDefault(actor), localID, "", "cluster.repair", "ok", "", kind, res.Summary)

	case "pending":
		instances, err := env.Store.ListServerInstances()
		if err != nil {
			return nil, err
		}
		now := env.now()
		for _, inst := range instances {
			if inst.Status != db.InstanceStatusPending {
				continue
			}
			if !inst.CreatedAt.IsZero() && now.Sub(inst.CreatedAt) > DefaultPendingTTL {
				if err := env.Store.RejectServerInstance(inst.ID); err != nil {
					return nil, err
				}
				res.Changed = true
				res.Details = append(res.Details, "removed expired pending instance "+inst.ID)
				audit(env, actorOrDefault(actor), localID, inst.ID, "instance.reject", "ok", "pending", "", "expired pending cleanup")
			}
		}
		if res.Changed {
			res.Summary = fmt.Sprintf("removed %d expired pending join request(s)", len(res.Details))
		} else {
			res.Summary = "no expired pending join requests"
		}

	case "leases":
		leases, err := env.Store.ListClusterLeases()
		if err != nil {
			return nil, err
		}
		instances, err := env.Store.ListServerInstances()
		if err != nil {
			return nil, err
		}
		now := env.now()
		statusByID := map[string]string{}
		for _, inst := range instances {
			statusByID[inst.ID] = inst.Status
		}
		for _, lease := range leases {
			expired := !lease.ExpiresAt.After(now)
			ownerStatus := statusByID[lease.OwnerInstance]
			orphaned := ownerStatus == "" || ownerStatus == db.InstanceStatusRevoked || ownerStatus == db.InstanceStatusPending
			if expired || orphaned {
				if err := env.Store.ReleaseClusterLease(lease.Name, lease.OwnerInstance); err != nil {
					return nil, err
				}
				res.Changed = true
				res.Details = append(res.Details, fmt.Sprintf("released lease %s from %s", lease.Name, lease.OwnerInstance))
			}
		}
		if res.Changed {
			res.Summary = fmt.Sprintf("released %d stale lease(s)", len(res.Details))
			audit(env, actorOrDefault(actor), localID, "", "cluster.repair", "ok", "", kind, res.Summary)
		} else {
			res.Summary = "no stale leases"
		}

	case "peers":
		ttl := heartbeatTTL(cfg)
		if err := env.Store.ResetPeersOwnedByDeadInstances(ttl); err != nil {
			return nil, err
		}
		instances, err := env.Store.ListServerInstances()
		if err != nil {
			return nil, err
		}
		for _, inst := range instances {
			if inst.Status == db.InstanceStatusRevoked {
				if err := env.Store.ResetPeersOwnedByInstance(inst.ID); err != nil {
					return nil, err
				}
				res.Details = append(res.Details, "reset peers owned by revoked instance "+inst.ID)
			}
		}
		res.Changed = true
		res.Summary = "online peers owned by dead, stopped or revoked instances were reset to offline"
		audit(env, actorOrDefault(actor), localID, "", "cluster.repair", "ok", "", kind, res.Summary)

	case "permissions":
		files, err := hardenLocalKeyFiles(env.KeyFile)
		if err != nil {
			return nil, err
		}
		res.Details = files
		res.Changed = len(files) > 0
		if res.Changed {
			res.Summary = fmt.Sprintf("hardened permissions on %d key file(s)", len(files))
		} else {
			res.Summary = "key file permissions already hardened"
		}
		audit(env, actorOrDefault(actor), localID, "", "cluster.repair", "ok", "", kind, res.Summary)
	}
	return res, nil
}

func hardenLocalKeyFiles(keyFile string) ([]string, error) {
	dir := filepath.Dir(keyFile)
	if dir == "" {
		dir = "."
	}
	var changed []string
	if info, err := os.Stat(dir); err == nil && info.IsDir() {
		if info.Mode().Perm()&0o077 != 0 {
			if err := os.Chmod(dir, 0o700); err != nil {
				return changed, err
			}
			changed = append(changed, dir)
		}
	}
	base := filepath.Base(keyFile)
	candidates := []string{
		keyFile, keyFile + ".pub",
		filepath.Join(dir, base+"_ed25519"), filepath.Join(dir, base+"_ed25519.pub"),
		filepath.Join(dir, "instance-op"), filepath.Join(dir, "instance-op.pub"),
		filepath.Join(dir, "instance-id"), filepath.Join(dir, ".api_key"),
		filepath.Join(dir, configvault.FileName),
	}
	seen := map[string]bool{}
	for _, path := range candidates {
		clean := filepath.Clean(path)
		if seen[clean] {
			continue
		}
		seen[clean] = true
		info, err := os.Stat(clean)
		if err != nil || info.IsDir() {
			continue
		}
		if info.Mode().Perm()&0o077 != 0 {
			if err := os.Chmod(clean, 0o600); err != nil {
				return changed, err
			}
			changed = append(changed, clean)
		}
	}
	return changed, nil
}

// PrintJSON writes compact JSON followed by a newline.
func PrintJSON(w io.Writer, v any) error {
	return json.NewEncoder(w).Encode(v)
}

// WriteHuman renders a human-readable summary for interactive scripts.
func WriteHuman(w io.Writer, v any) {
	switch r := v.(type) {
	case *StatusReport:
		fmt.Fprintf(w, "Cluster status: %d instance(s), %d online, %d offline, %d pending, %d revoked\n", r.Total, r.Online, r.Offline, r.Pending, r.Revoked)
		fmt.Fprintf(w, "This instance: %s\n", valueOrDash(r.LocalInstanceID))
		fmt.Fprintf(w, "Primary: %s   Leader: %s\n", valueOrDash(r.PrimaryInstanceID), valueOrDash(r.LeaderInstanceID))
		if r.ClusterIdentity != nil {
			fmt.Fprintf(w, "Cluster server key fingerprint: %s\n", r.ClusterIdentity.ServerFingerprint)
		}
		for _, inst := range r.Instances {
			mark := ""
			if inst.IsSelf {
				mark = " *"
			}
			fmt.Fprintf(w, "- %s (%s)%s  role=%s status=%s effective=%s host=%s mode=%s version=%s op=%s\n",
				inst.ID, inst.Name, mark, inst.Role, inst.Status, inst.EffectiveStatus,
				valueOrDash(inst.Hostname), valueOrDash(inst.Mode), valueOrDash(inst.Version), valueOrDash(inst.KeyFingerprint))
		}
	case *InitResult:
		fmt.Fprintf(w, "Cluster initialized: instance %s (%s) role=%s status=%s\n", r.InstanceID, r.Name, r.Role, r.Status)
	case *JoinResult:
		fmt.Fprintf(w, "Join %s: instance %s (%s) status=%s op=%s\n%s\n", r.Action, r.InstanceID, r.Name, r.Status, r.OpFingerprint, r.Message)
	case *JoinTokenResult:
		fmt.Fprintf(w, "Join token (shown once, expires %s):\n%s\n", r.ExpiresAt.Format(time.RFC3339), r.Token)
	case *PendingReport:
		fmt.Fprintf(w, "Pending join requests: %d\n", r.Count)
		for _, inst := range r.Instances {
			fmt.Fprintf(w, "- %s (%s) created=%s expired=%v\n", inst.ID, inst.Name, inst.CreatedAt.Format(time.RFC3339), inst.PendingExpired)
		}
	case *AuditReport:
		for _, e := range r.Entries {
			fmt.Fprintf(w, "%s %s by %s (instance %s) target=%s outcome=%s %s %s\n",
				e.OccurredAt.Format(time.RFC3339), e.Action, e.Actor, valueOrDash(e.ActorInstanceID),
				valueOrDash(e.TargetInstance), e.Outcome, e.OldValue, e.NewValue)
		}
	case *VerifyReport:
		state := "OK"
		if !r.OK {
			state = "FAILED"
		}
		fmt.Fprintf(w, "Cluster verify: %s (%d issue(s), %d instance(s))\n", state, len(r.Issues), r.InstanceCount)
		for _, issue := range r.Issues {
			fmt.Fprintf(w, "- [%s] %s: %s\n", issue.Severity, issue.Code, issue.Message)
		}
	case *RepairResult:
		fmt.Fprintf(w, "Cluster repair %s: %s\n", r.Kind, r.Summary)
		for _, d := range r.Details {
			fmt.Fprintf(w, "- %s\n", d)
		}
	default:
		_ = PrintJSON(w, v)
	}
}

func valueOrDash(s string) string {
	if strings.TrimSpace(s) == "" {
		return "-"
	}
	return s
}

// ValidateName exposes instance-name validation to CLI wiring and tests.
func ValidateName(name string) (string, error) {
	clean, err := cluster.ValidateInstanceName(name)
	if err != nil {
		return "", err
	}
	if utf8.RuneCountInString(clean) > 80 {
		return "", cluster.ErrInvalidInstanceName
	}
	return clean, nil
}
