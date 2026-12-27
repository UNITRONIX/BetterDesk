package cli

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/unitronix/betterdesk-server/cluster"
	"github.com/unitronix/betterdesk-server/config"
	"github.com/unitronix/betterdesk-server/crypto/configvault"
	"github.com/unitronix/betterdesk-server/db"
)

type testCluster struct {
	t     *testing.T
	dir   string
	db    db.Database
	store db.ClusterStore
	codec *configvault.Codec
	cfg   *config.Config
}

func newTestCluster(t *testing.T) *testCluster {
	t.Helper()
	dir := t.TempDir()
	database, err := db.Open(filepath.Join(dir, "cluster.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })
	if err := database.Migrate(); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	key, err := configvault.GenerateKey()
	if err != nil {
		t.Fatalf("key: %v", err)
	}
	store, ok := database.(db.ClusterStore)
	if !ok {
		t.Fatal("sqlite db lacks ClusterStore")
	}
	cfg := config.DefaultConfig()
	cfg.ClusterEnabled = true
	cfg.Mode = "all"
	cfg.DBPath = filepath.Join(dir, "cluster.db")
	cfg.PublicAPIURL = "https://node.example.test"
	return &testCluster{t: t, dir: dir, db: database, store: store, codec: configvault.NewCodec(key), cfg: cfg}
}

func (tc *testCluster) env(node string) *Env {
	return &Env{
		DB:         tc.db,
		Store:      tc.store,
		KeyFile:    filepath.Join(tc.dir, node, "id_ed25519"),
		Codec:      tc.codec,
		InstanceID: node,
		Version:    "test",
	}
}

func (tc *testCluster) initPrimary(node string) (*InitResult, *Env) {
	tc.t.Helper()
	env := tc.env(node)
	res, err := Init(env, tc.cfg, InitOptions{InstanceID: node, InstanceName: "Primary Node", AdvertiseURL: "http://10.0.0.1:21114"})
	if err != nil {
		tc.t.Fatalf("init: %v", err)
	}
	return res, env
}

func TestInitCreatesSealedIdentityAndPrimary(t *testing.T) {
	tc := newTestCluster(t)
	res, env := tc.initPrimary("node-a")
	if res.Role != db.InstanceRolePrimary || res.Status != db.InstanceStatusActive || !res.IdentityCreated {
		t.Fatalf("unexpected init result: %+v", res)
	}
	if res.OpKeyFingerprint == "" || res.ServerKeyFingerprint == "" {
		t.Fatalf("missing key fingerprints: %+v", res)
	}
	row, err := tc.store.GetClusterIdentity()
	if err != nil {
		t.Fatalf("identity: %v", err)
	}
	if row.SealedPayload == "" {
		t.Fatal("identity payload must be sealed")
	}
	inst, err := tc.store.GetServerInstance("node-a")
	if err != nil {
		t.Fatalf("instance: %v", err)
	}
	if inst.OpPublicKey == "" || inst.KeyFingerprint != res.OpKeyFingerprint {
		t.Fatalf("operational key not registered: %+v", inst)
	}
	// A second init on an initialized cluster without join must be refused.
	other := tc.env("node-b")
	if _, err := Init(other, tc.cfg, InitOptions{InstanceID: "node-b", InstanceName: "Second"}); err == nil || !strings.Contains(err.Error(), "cluster-join") {
		t.Fatalf("second init should direct to join, got %v", err)
	}
	// Status reports primary and local instance.
	status, err := Status(env, tc.cfg)
	if err != nil {
		t.Fatalf("status: %v", err)
	}
	if status.Total != 1 || status.PrimaryInstanceID != "node-a" || status.ThisInstance == nil || !status.ThisInstance.IsSelf {
		t.Fatalf("unexpected status: %+v", status)
	}
	if status.Online != 1 {
		t.Fatalf("expected online=1, got %d", status.Online)
	}
}

func TestJoinRequiresTokenApprovalAndMaterializesIdentity(t *testing.T) {
	tc := newTestCluster(t)
	_, primary := tc.initPrimary("node-a")

	// Wrong master key must be rejected before touching the registry.
	wrongKey, _ := configvault.GenerateKey()
	other := tc.env("node-b")
	other.Codec = configvault.NewCodec(wrongKey)
	token, err := CreateJoinToken(primary, "cli", 10*time.Minute)
	if err != nil {
		t.Fatalf("join token: %v", err)
	}
	if _, err := Join(other, tc.cfg, JoinOptions{Token: token.Token, InstanceID: "node-b", InstanceName: "Node B"}); err == nil {
		t.Fatal("join with wrong master key must fail")
	}
	other.Codec = tc.codec

	// Invalid token.
	if _, err := Join(other, tc.cfg, JoinOptions{Token: "wrong-token", InstanceID: "node-b", InstanceName: "Node B"}); !errors.Is(err, db.ErrClusterJoinTokenSpent) {
		t.Fatalf("expected spent token error, got %v", err)
	}
	// Real token registers pending, does not materialize sealed server key.
	res, err := Join(other, tc.cfg, JoinOptions{Token: token.Token, InstanceID: "node-b", InstanceName: "Node B", AdvertiseURL: "http://10.0.0.2:21114"})
	if err != nil {
		t.Fatalf("join: %v", err)
	}
	if res.Status != db.InstanceStatusPending || res.Role != db.InstanceRoleMember || !res.TokenConsumed {
		t.Fatalf("unexpected join result: %+v", res)
	}
	inst, err := tc.store.GetServerInstance("node-b")
	if err != nil {
		t.Fatalf("pending instance: %v", err)
	}
	if inst.Status != db.InstanceStatusPending || inst.OpPublicKey == "" {
		t.Fatalf("unexpected pending row: %+v", inst)
	}
	// The same join token cannot be reused for another node.
	third := tc.env("node-c")
	if _, err := Join(third, tc.cfg, JoinOptions{Token: token.Token, InstanceID: "node-c"}); !errors.Is(err, db.ErrClusterJoinTokenSpent) {
		t.Fatalf("expected one-time token rejection, got %v", err)
	}
	// Re-running join for the same pending id is idempotent and does not consume a new token.
	again, err := Join(other, tc.cfg, JoinOptions{Token: "any-value", InstanceID: "node-b"})
	if err != nil || again.Status != db.InstanceStatusPending || again.TokenConsumed {
		t.Fatalf("idempotent pending join: %+v err=%v", again, err)
	}
	// Pending list and verify flag the unapproved node.
	pending, err := Pending(primary, tc.cfg)
	if err != nil || pending.Count != 1 || pending.Instances[0].ID != "node-b" {
		t.Fatalf("pending report: %+v err=%v", pending, err)
	}
	if report, err := Verify(other, tc.cfg); err != nil || report.OK || !hasIssue(report, "local_pending") {
		t.Fatalf("pending verify: %+v err=%v", report, err)
	}
	// Approve; now identity materializes into node-b key directory.
	if err := Approve(primary, "cli", "node-b"); err != nil {
		t.Fatalf("approve: %v", err)
	}
	identity, err := cluster.EnsureIdentity(cluster.IdentityOptions{
		DB: tc.db, KeyFile: other.KeyFile, Codec: tc.codec, InstanceID: "node-b",
	})
	if err != nil {
		t.Fatalf("materialize identity on approved node: %v", err)
	}
	if identity.Created {
		t.Fatal("approved member must adopt sealed identity, not create a new one")
	}
	if err := cluster.RegisterLocalInstance(tc.db, tc.cfg, cluster.LocalInstance{
		ID: "node-b", Name: "Node B", Role: db.InstanceRoleMember, Status: db.InstanceStatusActive,
		ServerPublicKey: identity.KeyPair.PublicKeyBase64(),
		OpPublicKey:     mustOpKey(t, other.KeyFile),
	}, "test"); err != nil {
		t.Fatalf("register active: %v", err)
	}
	active, err := tc.store.GetServerInstance("node-b")
	if err != nil {
		t.Fatalf("active row: %v", err)
	}
	if active.Status != db.InstanceStatusActive || active.ServerPublicKey == "" {
		t.Fatalf("active member missing server public key: %+v", active)
	}
	if report, err := Verify(other, tc.cfg); err != nil || !report.OK {
		t.Fatalf("verify after approval: %+v err=%v", report, err)
	}
	status, err := Status(other, tc.cfg)
	if err != nil || status.Total != 2 || status.PrimaryInstanceID != "node-a" {
		t.Fatalf("cluster status: %+v err=%v", status, err)
	}
}

func mustOpKey(t *testing.T, keyFile string) string {
	t.Helper()
	op, err := cluster.EnsureOpIdentity(keyFile)
	if err != nil {
		t.Fatalf("op key: %v", err)
	}
	return op.PublicKey
}

func hasIssue(report *VerifyReport, code string) bool {
	for _, issue := range report.Issues {
		if issue.Code == code {
			return true
		}
	}
	return false
}

func TestInstanceManagementCapabilitiesAndRevocation(t *testing.T) {
	tc := newTestCluster(t)
	_, primary := tc.initPrimary("node-a")

	for _, id := range []string{"node-b", "node-c"} {
		tok, err := CreateJoinToken(primary, "cli", time.Minute)
		if err != nil {
			t.Fatalf("token: %v", err)
		}
		env := tc.env(id)
		if _, err := Join(env, tc.cfg, JoinOptions{Token: tok.Token, InstanceID: id}); err != nil {
			t.Fatalf("join %s: %v", id, err)
		}
		if err := Approve(primary, "cli", id); err != nil {
			t.Fatalf("approve %s: %v", id, err)
		}
	}
	// Rename.
	inst, err := Rename(primary, "cli", "node-b", "Edge Warsaw")
	if err != nil || inst.Name != "Edge Warsaw" {
		t.Fatalf("rename: %+v err=%v", inst, err)
	}
	if _, err := Rename(primary, "cli", "node-b", "   "); err == nil {
		t.Fatal("blank name must be rejected")
	}
	// Capability grant/remove and self-management guards.
	if err := SetCapability(primary, "cli", "node-b", db.CapWriteGlobalConfig, true); err != nil {
		t.Fatalf("grant capability: %v", err)
	}
	if inst, _ := tc.store.GetServerInstance("node-b"); !inst.HasCapability(db.CapWriteGlobalConfig) {
		t.Fatalf("capability not granted: %+v", inst.Capabilities)
	}
	if err := SetCapability(tc.env("node-b"), "cli", "node-b", db.CapWriteGlobalConfig, true); !errors.Is(err, cluster.ErrSelfManagement) {
		t.Fatalf("self capability change must fail, got %v", err)
	}
	if err := SetCapability(primary, "cli", "node-a", db.CapManageInstances, true); !errors.Is(err, cluster.ErrSelfManagement) {
		t.Fatalf("self capability change on primary must fail, got %v", err)
	}
	if err := SetCapability(primary, "cli", "node-b", "bogus", true); !errors.Is(err, cluster.ErrInvalidCapability) {
		t.Fatalf("unknown capability must fail, got %v", err)
	}
	// Promote atomically demotes old primary.
	if err := Promote(primary, "cli", "node-b"); err != nil {
		t.Fatalf("promote: %v", err)
	}
	oldPrimary, _ := tc.store.GetServerInstance("node-a")
	newPrimary, _ := tc.store.GetServerInstance("node-b")
	if oldPrimary.Role != db.InstanceRoleMember || newPrimary.Role != db.InstanceRolePrimary {
		t.Fatalf("promote did not switch roles: a=%s b=%s", oldPrimary.Role, newPrimary.Role)
	}
	// Demote back to member.
	if err := SetRole(primary, "cli", "node-b", db.InstanceRoleMember); err != nil {
		t.Fatalf("demote: %v", err)
	}
	// Revoke requires reason, clears op key and blocks heartbeat/rejoin.
	if err := Revoke(primary, "cli", "node-c", ""); !errors.Is(err, cluster.ErrReasonRequired) {
		t.Fatalf("empty revoke reason must fail, got %v", err)
	}
	if err := Revoke(tc.env("node-c"), "cli", "node-c", "compromised"); err == nil {
		t.Fatal("local self-revoke must be refused")
	}
	if err := Revoke(primary, "cli", "node-c", "compromised"); err != nil {
		t.Fatalf("revoke: %v", err)
	}
	revoked, _ := tc.store.GetServerInstance("node-c")
	if revoked.Status != db.InstanceStatusRevoked || revoked.OpPublicKey != "" || revoked.RevokeReason != "compromised" {
		t.Fatalf("revoked row: %+v", revoked)
	}
	if err := tc.store.HeartbeatServerInstance("node-c", "test", "host", "all", "", ""); !errors.Is(err, db.ErrInstanceNotActive) {
		t.Fatalf("revoked heartbeat must fail, got %v", err)
	}
	if _, err := Join(tc.env("node-c"), tc.cfg, JoinOptions{Token: "x", InstanceID: "node-c"}); err == nil || !strings.Contains(err.Error(), "revoked") {
		t.Fatalf("rejoin under revoked id must fail, got %v", err)
	}
	// Forget refuses local and online; removes revoked.
	if err := Forget(primary, tc.cfg, ForgetOptions{ID: "node-a"}); err == nil {
		t.Fatal("forgetting local instance must fail")
	}
	if err := Forget(primary, tc.cfg, ForgetOptions{ID: "node-b"}); err == nil {
		t.Fatal("forgetting active online instance must need -force")
	}
	if err := Forget(primary, tc.cfg, ForgetOptions{ID: "node-c"}); err != nil {
		t.Fatalf("forget revoked: %v", err)
	}
	if _, err := tc.store.GetServerInstance("node-c"); !errors.Is(err, db.ErrInstanceNotFound) {
		t.Fatalf("forgotten instance still present: %v", err)
	}
	// Audit trail includes management actions.
	audit, err := Audit(primary, 50)
	if err != nil || audit.Count == 0 {
		t.Fatalf("audit: %+v err=%v", audit, err)
	}
	seen := map[string]bool{}
	for _, e := range audit.Entries {
		seen[e.Action] = true
	}
	for _, want := range []string{"cluster.init", "instance.rename", "instance.set_capability", "instance.set_role", "instance.revoke", "instance.forget"} {
		if !seen[want] {
			t.Fatalf("audit missing %s: %+v", want, seen)
		}
	}
}

func TestRotateSharedCredentials(t *testing.T) {
	tc := newTestCluster(t)
	_, primary := tc.initPrimary("node-a")
	beforeAPI, _ := tc.db.GetConfig("api_key")
	beforeJWT, _ := tc.db.GetConfig("jwt_secret")
	if beforeAPI == "" || beforeJWT == "" {
		t.Fatalf("init did not sync shared secrets: api=%q jwt=%q", beforeAPI, beforeJWT)
	}
	res, err := RotateSharedCredentials(primary, "cli", "")
	if err != nil || !res.Changed {
		t.Fatalf("rotate: %+v err=%v", res, err)
	}
	afterAPI, _ := tc.db.GetConfig("api_key")
	afterJWT, _ := tc.db.GetConfig("jwt_secret")
	if afterAPI == beforeAPI || afterJWT == beforeJWT || afterAPI == "" || afterJWT == "" {
		t.Fatalf("secrets not rotated: api %q->%q jwt %q->%q", beforeAPI, afterAPI, beforeJWT, afterJWT)
	}
	// The sealed identity still opens and contains the new secrets.
	row, err := tc.store.GetClusterIdentity()
	if err != nil {
		t.Fatalf("identity: %v", err)
	}
	if _, err := cluster.VerifyIdentityCodec(tc.store, tc.codec); err != nil {
		t.Fatalf("rotated identity no longer decrypts: %v", err)
	}
	if row.ServerPublicKey == "" || row.UpdatedByInstance != "node-a" {
		t.Fatalf("identity metadata not updated: %+v", row)
	}
}

func TestRepairKinds(t *testing.T) {
	tc := newTestCluster(t)
	_, primary := tc.initPrimary("node-a")
	tok, err := CreateJoinToken(primary, "cli", time.Minute)
	if err != nil {
		t.Fatalf("token: %v", err)
	}
	other := tc.env("node-b")
	if _, err := Join(other, tc.cfg, JoinOptions{Token: tok.Token, InstanceID: "node-b"}); err != nil {
		t.Fatalf("join: %v", err)
	}
	if err := Approve(primary, "cli", "node-b"); err != nil {
		t.Fatalf("approve: %v", err)
	}
	// Make the pending row look expired by injecting an old created_at via raw SQL is engine
	// specific; instead verify the no-op path and lease cleanup.
	res, err := Repair(primary, tc.cfg, "pending", "", "", "", "", "", "cli")
	if err != nil || res.Changed {
		t.Fatalf("pending repair no-op: %+v err=%v", res, err)
	}
	// Stale lease held by revoked/unknown instance is released.
	if _, acquired, err := tc.store.AcquireClusterLease("leader", "ghost-node", time.Minute); err != nil || !acquired {
		t.Fatalf("acquire ghost lease: %v", err)
	}
	res, err = Repair(primary, tc.cfg, "leases", "", "", "", "", "", "cli")
	if err != nil || !res.Changed {
		t.Fatalf("lease repair: %+v err=%v", res, err)
	}
	if leases, _ := tc.store.ListClusterLeases(); len(leases) != 0 {
		t.Fatalf("lease not released: %+v", leases)
	}
	// Identity repair resyncs secrets and materializes missing keys.
	res, err = Repair(other, tc.cfg, "identity", "", "", "", "", "", "cli")
	if err != nil || !res.Changed {
		t.Fatalf("identity repair: %+v err=%v", res, err)
	}
	res, err = Repair(primary, tc.cfg, "config", "", "", "", "", "", "cli")
	if err != nil || !res.Changed {
		t.Fatalf("config repair: %+v err=%v", res, err)
	}
	res, err = Repair(primary, tc.cfg, "peers", "", "", "", "", "", "cli")
	if err != nil || !res.Changed {
		t.Fatalf("peers repair: %+v err=%v", res, err)
	}
	if _, err := Repair(primary, tc.cfg, "nonsense", "", "", "", "", "", "cli"); err == nil {
		t.Fatal("unknown repair kind must fail")
	}
}

func TestVerifyDetectsKeyMismatchAndRegistryConstraints(t *testing.T) {
	tc := newTestCluster(t)
	_, primary := tc.initPrimary("node-a")
	// The schema / store refuses a second active primary and a duplicate
	// operational key.
	dup := &db.ServerInstance{
		ID: "node-x", Name: "Dup Primary", OpPublicKey: mustOpKey(t, primary.KeyFile),
		KeyFingerprint: "dup", Role: db.InstanceRolePrimary, Status: db.InstanceStatusActive,
	}
	if created, err := tc.store.RegisterServerInstance(dup); err != nil || created {
		t.Fatalf("duplicate primary/key insert must be refused: created=%v err=%v", created, err)
	}
	if list, _ := tc.store.ListServerInstances(); len(list) != 1 {
		t.Fatalf("unexpected instances after duplicate insert: %d", len(list))
	}
	// Local operational key mismatch is detected and fails verification.
	opPath := filepath.Join(filepath.Dir(primary.KeyFile), "instance-op")
	if err := os.Remove(opPath); err != nil {
		t.Fatalf("remove op key: %v", err)
	}
	if _, err := cluster.EnsureOpIdentity(primary.KeyFile); err != nil {
		t.Fatalf("regenerate op key: %v", err)
	}
	report, err := Verify(primary, tc.cfg)
	if err != nil {
		t.Fatalf("verify: %v", err)
	}
	if report.OK {
		t.Fatal("verify must fail for local operational key mismatch")
	}
	if !hasIssue(report, "local_op_key_mismatch") {
		t.Fatalf("missing expected issue: %+v", report.Issues)
	}
}
