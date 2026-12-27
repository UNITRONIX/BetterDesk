package api

import (
	"net/http"
	"testing"
	"time"

	"github.com/unitronix/betterdesk-server/db"
)

func seedScalingInstances(t *testing.T, store db.ClusterStore) {
	t.Helper()
	rows := []*db.ServerInstance{
		{
			ID: "node-a", Name: "Primary A", Role: db.InstanceRolePrimary, Status: db.InstanceStatusActive,
			ServerPublicKey: "pub-a", OpPublicKey: "op-a", KeyFingerprint: "fpa",
			Capabilities: append([]string{}, db.AllClusterCapabilities...), CredentialEpoch: 1,
		},
		{
			ID: "node-b", Name: "Member B", Role: db.InstanceRoleMember, Status: db.InstanceStatusActive,
			ServerPublicKey: "pub-b", OpPublicKey: "op-b", KeyFingerprint: "fpb",
			Capabilities: append([]string{}, db.DefaultMemberCapabilities...), CredentialEpoch: 1,
		},
		{
			ID: "node-c", Name: "Pending C", Role: db.InstanceRoleMember, Status: db.InstanceStatusPending,
			OpPublicKey: "op-c", KeyFingerprint: "fpc",
			Capabilities: append([]string{}, db.DefaultMemberCapabilities...), CredentialEpoch: 1,
		},
	}
	for _, row := range rows {
		created, err := store.RegisterServerInstance(row)
		if err != nil || !created {
			t.Fatalf("seed instance %s: created=%v err=%v", row.ID, created, err)
		}
	}
}

func TestScalingInstancesAPIAndCapabilityEnforcement(t *testing.T) {
	srv, base := panelGroupTestServer(t, 19961)
	store, ok := srv.db.(db.ClusterStore)
	if !ok {
		t.Fatal("test database lacks cluster store")
	}
	srv.cfg.ClusterEnabled = true
	seedScalingInstances(t, store)
	srv.SetClusterLocal("node-a", nil)

	// List returns every instance with cluster metadata.
	resp, body := doPanelJSON(t, http.MethodGet, base+"/api/panel/scaling/instances", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list status %d: %v", resp.StatusCode, body)
	}
	data, _ := body["data"].([]any)
	if len(data) != 3 {
		t.Fatalf("instances = %d, want 3 (%v)", len(data), body)
	}
	meta, _ := body["meta"].(map[string]any)
	if meta["this_instance_id"] != "node-a" || meta["primary_instance_id"] != "node-a" {
		t.Fatalf("unexpected meta: %v", meta)
	}
	if meta["pending"].(float64) != 1 || meta["total"].(float64) != 3 {
		t.Fatalf("unexpected counts: %v", meta)
	}
	if meta["read_only"].(bool) || !meta["can_manage"].(bool) || !meta["can_write_global_config"].(bool) {
		t.Fatalf("primary capabilities misreported: %v", meta)
	}
	first := data[0].(map[string]any)
	if first["id"] != "node-a" || first["is_self"] != true {
		t.Fatalf("primary self marker missing: %v", first)
	}

	// Rename validation and audit.
	resp, body = doPanelJSON(t, http.MethodPatch, base+"/api/panel/scaling/instances/node-b", map[string]any{"name": "Edge Warsaw"})
	if resp.StatusCode != http.StatusOK || body["data"].(map[string]any)["name"] != "Edge Warsaw" {
		t.Fatalf("rename failed: %d %v", resp.StatusCode, body)
	}
	if resp, _ := doPanelJSON(t, http.MethodPatch, base+"/api/panel/scaling/instances/node-b", map[string]any{"name": "  "}); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("blank rename status %d, want 400", resp.StatusCode)
	}
	if resp, _ := doPanelJSON(t, http.MethodPatch, base+"/api/panel/scaling/instances/missing", map[string]any{"name": "X"}); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("missing rename status %d, want 404", resp.StatusCode)
	}

	// Self-management is refused.
	if resp, body := doPanelJSON(t, http.MethodPost, base+"/api/panel/scaling/instances/node-a/capability", map[string]any{
		"capability": db.CapManageInstances, "enabled": true,
	}); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("self capability status %d, want 403 (%v)", resp.StatusCode, body)
	}

	// Active member without write_global_config/manage_instances is read-only.
	srv.SetClusterLocal("node-b", nil)
	resp, body = doPanelJSON(t, http.MethodGet, base+"/api/panel/scaling/instances", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("member list status %d", resp.StatusCode)
	}
	meta = body["meta"].(map[string]any)
	if !meta["read_only"].(bool) || meta["can_manage"].(bool) || meta["can_write_global_config"].(bool) {
		t.Fatalf("member capabilities misreported: %v", meta)
	}
	if resp, _ := doPanelJSON(t, http.MethodPatch, base+"/api/panel/scaling/instances/node-b", map[string]any{"name": "Hijack"}); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("member rename status %d, want 403", resp.StatusCode)
	}
	if resp, _ := doPanelJSON(t, http.MethodPut, base+"/api/enrollment/mode", map[string]any{"mode": "managed"}); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("member global config write status %d, want 403", resp.StatusCode)
	}
	if resp, _ := doPanelJSON(t, http.MethodPost, base+"/api/panel/scaling/instances/node-c/approve", map[string]any{}); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("member approve status %d, want 403", resp.StatusCode)
	}

	// Operator can grant write_global_config but not manage_instances; local
	// config writes then work while cluster management stays blocked.
	srv.SetClusterLocal("node-a", nil)
	if resp, body := doPanelJSON(t, http.MethodPost, base+"/api/panel/scaling/instances/node-b/capability", map[string]any{
		"capability": db.CapWriteGlobalConfig, "enabled": true,
	}); resp.StatusCode != http.StatusOK {
		t.Fatalf("grant capability status %d: %v", resp.StatusCode, body)
	}
	if resp, _ := doPanelJSON(t, http.MethodPost, base+"/api/panel/scaling/instances/node-b/capability", map[string]any{
		"capability": "not_a_capability", "enabled": true,
	}); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("unknown capability status %d, want 400", resp.StatusCode)
	}
	srv.SetClusterLocal("node-b", nil)
	if resp, body := doPanelJSON(t, http.MethodPatch, base+"/api/panel/scaling/instances/node-b", map[string]any{"name": "Edge Warsaw 2"}); resp.StatusCode != http.StatusOK {
		t.Fatalf("granted rename status %d: %v", resp.StatusCode, body)
	}
	if resp, body := doPanelJSON(t, http.MethodPut, base+"/api/enrollment/mode", map[string]any{"mode": "managed"}); resp.StatusCode != http.StatusOK {
		t.Fatalf("granted global config write status %d: %v", resp.StatusCode, body)
	}
	if resp, _ := doPanelJSON(t, http.MethodPost, base+"/api/panel/scaling/instances/node-c/approve", map[string]any{}); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("member without manage_instances approve status %d, want 403", resp.StatusCode)
	}

	// Approve pending, join token, revoke with reason and immediate lockout.
	srv.SetClusterLocal("node-a", nil)
	resp, body = doPanelJSON(t, http.MethodPost, base+"/api/panel/scaling/instances/node-c/approve", map[string]any{})
	if resp.StatusCode != http.StatusOK || body["data"].(map[string]any)["status"] != db.InstanceStatusActive {
		t.Fatalf("approve failed: %d %v", resp.StatusCode, body)
	}
	if resp, _ := doPanelJSON(t, http.MethodPost, base+"/api/panel/scaling/instances/node-c/approve", map[string]any{}); resp.StatusCode != http.StatusConflict {
		t.Fatalf("approve non-pending status %d, want 409", resp.StatusCode)
	}
	resp, body = doPanelJSON(t, http.MethodPost, base+"/api/panel/scaling/join-token", map[string]any{"ttl_minutes": 5})
	if resp.StatusCode != http.StatusCreated || body["data"].(map[string]any)["token"] == "" {
		t.Fatalf("join token failed: %d %v", resp.StatusCode, body)
	}
	if resp, _ := doPanelJSON(t, http.MethodPost, base+"/api/panel/scaling/instances/node-c/revoke", map[string]any{"reason": " "}); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("revoke without reason status %d, want 400", resp.StatusCode)
	}
	resp, body = doPanelJSON(t, http.MethodPost, base+"/api/panel/scaling/instances/node-c/revoke", map[string]any{"reason": "compromised host"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("revoke failed: %d %v", resp.StatusCode, body)
	}
	revoked := body["data"].(map[string]any)
	if revoked["status"] != db.InstanceStatusRevoked || revoked["op_public_key"] != "" || revoked["revoke_reason"] != "compromised host" {
		t.Fatalf("revoked instance view: %v", revoked)
	}
	if epoch, _ := revoked["credential_epoch"].(float64); epoch < 2 {
		t.Fatalf("credential epoch not bumped: %v", revoked)
	}
	// Revoked instance loses all write and management access.
	srv.SetClusterLocal("node-c", nil)
	if resp, _ := doPanelJSON(t, http.MethodPatch, base+"/api/panel/scaling/instances/node-b", map[string]any{"name": "Nope"}); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("revoked rename status %d, want 403", resp.StatusCode)
	}
	if resp, _ := doPanelJSON(t, http.MethodPost, base+"/api/panel/scaling/join-token", map[string]any{}); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("revoked join-token status %d, want 403", resp.StatusCode)
	}
	if resp, _ := doPanelJSON(t, http.MethodPut, base+"/api/enrollment/mode", map[string]any{"mode": "open"}); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("revoked global config write status %d, want 403", resp.StatusCode)
	}
	// Revocation event is queued for other instances.
	if events, err := store.ReadClusterEvents(0, 50); err != nil || len(events) == 0 {
		t.Fatalf("revocation event missing: %v err=%v", events, err)
	}

	// Audit endpoint exposes management actions.
	srv.SetClusterLocal("node-a", nil)
	resp, body = doPanelJSON(t, http.MethodGet, base+"/api/panel/scaling/audit?limit=50", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("audit status %d: %v", resp.StatusCode, body)
	}
	entries, _ := body["data"].([]any)
	seen := map[string]bool{}
	for _, raw := range entries {
		if e, ok := raw.(map[string]any); ok {
			seen[e["action"].(string)] = true
		}
	}
	for _, want := range []string{"instance.rename", "instance.set_capability", "instance.approve", "instance.revoke", "join_token.create"} {
		if !seen[want] {
			t.Fatalf("audit missing %s: %v", want, seen)
		}
	}
}

func TestScalingInstancePromoteAndRoleAPI(t *testing.T) {
	srv, base := panelGroupTestServer(t, 19962)
	store := srv.db.(db.ClusterStore)
	srv.cfg.ClusterEnabled = true
	seedScalingInstances(t, store)
	srv.SetClusterLocal("node-a", nil)
	// Approve node-c and let node-b manage instances before changing roles.
	if resp, body := doPanelJSON(t, http.MethodPost, base+"/api/panel/scaling/instances/node-c/approve", map[string]any{}); resp.StatusCode != http.StatusOK {
		t.Fatalf("approve: %d %v", resp.StatusCode, body)
	}
	if resp, body := doPanelJSON(t, http.MethodPost, base+"/api/panel/scaling/instances/node-b/capability", map[string]any{
		"capability": db.CapManageInstances, "enabled": true,
	}); resp.StatusCode != http.StatusOK {
		t.Fatalf("grant manage: %d %v", resp.StatusCode, body)
	}
	// Invalid role target.
	if resp, _ := doPanelJSON(t, http.MethodPost, base+"/api/panel/scaling/instances/node-b/role", map[string]any{"role": "boss"}); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("invalid role status %d, want 400", resp.StatusCode)
	}
	// Promote node-c; node-a becomes member atomically.
	resp, body := doPanelJSON(t, http.MethodPost, base+"/api/panel/scaling/instances/node-c/promote", map[string]any{})
	if resp.StatusCode != http.StatusOK || body["data"].(map[string]any)["role"] != db.InstanceRolePrimary {
		t.Fatalf("promote failed: %d %v", resp.StatusCode, body)
	}
	oldPrimary, err := store.GetServerInstance("node-a")
	if err != nil || oldPrimary.Role != db.InstanceRoleMember {
		t.Fatalf("old primary not demoted: %+v err=%v", oldPrimary, err)
	}
	// Old primary loses global configuration writes immediately.
	srv.SetClusterLocal("node-a", nil)
	if resp, _ := doPanelJSON(t, http.MethodPut, base+"/api/enrollment/mode", map[string]any{"mode": "managed"}); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("demoted instance global config write status %d, want 403", resp.StatusCode)
	}
	// Demote node-c from another instance; self-role changes stay refused.
	srv.SetClusterLocal("node-b", nil)
	if resp, body := doPanelJSON(t, http.MethodPost, base+"/api/panel/scaling/instances/node-c/role", map[string]any{"role": db.InstanceRoleMember}); resp.StatusCode != http.StatusOK {
		t.Fatalf("demote failed: %d %v", resp.StatusCode, body)
	}
	srv.SetClusterLocal("node-c", nil)
	if resp, _ := doPanelJSON(t, http.MethodPost, base+"/api/panel/scaling/instances/node-c/role", map[string]any{"role": db.InstanceRolePrimary}); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("self role change status %d, want 403", resp.StatusCode)
	}
	// Grant node-a manage so it can promote node-b while node-b cannot promote itself.
	srv.SetClusterLocal("node-b", nil)
	if resp, body := doPanelJSON(t, http.MethodPost, base+"/api/panel/scaling/instances/node-a/capability", map[string]any{
		"capability": db.CapManageInstances, "enabled": true,
	}); resp.StatusCode != http.StatusOK {
		t.Fatalf("grant node-a manage: %d %v", resp.StatusCode, body)
	}
	if resp, _ := doPanelJSON(t, http.MethodPost, base+"/api/panel/scaling/instances/node-b/role", map[string]any{"role": db.InstanceRolePrimary}); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("self role change on node-b status %d, want 403", resp.StatusCode)
	}
	srv.SetClusterLocal("node-a", nil)
	if resp, body := doPanelJSON(t, http.MethodPost, base+"/api/panel/scaling/instances/node-b/role", map[string]any{"role": db.InstanceRolePrimary}); resp.StatusCode != http.StatusOK {
		t.Fatalf("set role primary failed: %d %v", resp.StatusCode, body)
	}
}

func TestScalingInstancesReadOnlyWhenNoLocalRow(t *testing.T) {
	srv, base := panelGroupTestServer(t, 19963)
	store := srv.db.(db.ClusterStore)
	srv.cfg.ClusterEnabled = true
	// Registry is non-empty but this process has no local row: writes refused.
	if created, err := store.RegisterServerInstance(&db.ServerInstance{
		ID: "node-a", Name: "Primary A", Role: db.InstanceRolePrimary, Status: db.InstanceStatusActive,
		OpPublicKey: "op-a", KeyFingerprint: "fpa", CredentialEpoch: 1,
	}); err != nil || !created {
		t.Fatalf("seed: %v", err)
	}
	srv.SetClusterLocal("unknown-node", nil)
	if resp, _ := doPanelJSON(t, http.MethodPatch, base+"/api/panel/scaling/instances/node-a", map[string]any{"name": "X"}); resp.StatusCode != http.StatusForbidden {
		t.Fatalf("unregistered instance rename status %d, want 403", resp.StatusCode)
	}
	// List metadata still renders.
	time.Sleep(10 * time.Millisecond)
	if resp, _ := doPanelJSON(t, http.MethodGet, base+"/api/panel/scaling/instances", nil); resp.StatusCode != http.StatusOK {
		t.Fatalf("list status %d, want 200", resp.StatusCode)
	}
}
