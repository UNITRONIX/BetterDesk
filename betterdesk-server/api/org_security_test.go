package api

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/unitronix/betterdesk-server/auth"
	"github.com/unitronix/betterdesk-server/db"
	"github.com/unitronix/betterdesk-server/panelauth"
)

func seedSecurityOrg(t *testing.T, srv *Server, orgID, username, role string) {
	t.Helper()
	if err := srv.db.CreateOrganization(&db.Organization{
		ID: orgID, Name: orgID, Slug: orgID, CreatedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatalf("create org %s: %v", orgID, err)
	}
	if err := srv.db.CreateOrgUser(&db.OrgUser{
		ID: "ou-" + orgID + "-" + username, OrgID: orgID, Username: username,
		PasswordHash: "hash", Role: role, CreatedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatalf("create org user %s: %v", username, err)
	}
}

func forgeLegacyOrgJWT(secret, subject, role, orgID string) string {
	now := time.Now().Unix()
	header := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"HS256","typ":"JWT"}`))
	payloadBytes, _ := json.Marshal(map[string]any{
		"sub": subject, "role": role, "org_id": orgID,
		"aud": "betterdesk-api", "iss": "betterdesk-server",
		"iat": now, "nbf": now, "exp": now + 3600, "jti": "legacy-org-token",
	})
	payload := base64.RawURLEncoding.EncodeToString(payloadBytes)
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(header + "." + payload))
	sig := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	return header + "." + payload + "." + sig
}

func doBearerRequest(t *testing.T, method, url, token string, body any) (*http.Response, []byte) {
	t.Helper()
	var reader *bytes.Reader
	if body == nil {
		reader = bytes.NewReader(nil)
	} else {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, url, reader)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw := new(bytes.Buffer)
	_, _ = raw.ReadFrom(resp.Body)
	return resp, raw.Bytes()
}

func TestOrgAdminTokenCannotEscalateToServerAdmin(t *testing.T) {
	const secret = "org-security-test-secret"
	srv, base := panelGroupTestServer(t, 19981)
	jwt := auth.NewJWTManager(secret, time.Hour)
	srv.SetJWTManager(jwt)
	seedSecurityOrg(t, srv, "tenant-a", "a-admin", db.OrgRoleAdmin)
	if err := srv.db.UpsertPeer(&db.Peer{ID: "PEER-B", Hostname: "other", Status: "ONLINE"}); err != nil {
		t.Fatal(err)
	}

	token, err := jwt.GenerateOrgToken("a-admin", db.OrgRoleAdmin, "tenant-a", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	claims, err := jwt.Validate(token)
	if err != nil {
		t.Fatal(err)
	}
	if claims.Role != auth.RoleOrgScoped || claims.OrgRole != db.OrgRoleAdmin {
		t.Fatalf("org token claims = role:%q org_role:%q", claims.Role, claims.OrgRole)
	}

	for _, tc := range []struct {
		method string
		path   string
		body   any
	}{
		{http.MethodGet, "/api/users", nil},
		{http.MethodPost, "/api/users", map[string]any{"username": "evil", "password": "Passw0rd!123", "role": "super_admin"}},
		{http.MethodGet, "/api/keys", nil},
		{http.MethodGet, "/api/settings/info", nil},
	} {
		resp, raw := doBearerRequest(t, tc.method, base+tc.path, token, tc.body)
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("%s %s with org admin token = %d %s, want 403", tc.method, tc.path, resp.StatusCode, raw)
		}
	}

	legacy := forgeLegacyOrgJWT(secret, "a-admin", auth.RoleAdmin, "tenant-a")
	resp, raw := doBearerRequest(t, http.MethodGet, base+"/api/users", legacy, nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("legacy org admin token /api/users = %d %s, want 403", resp.StatusCode, raw)
	}
}

func TestOrgOperatorCannotActOnForeignDevice(t *testing.T) {
	srv, base := panelGroupTestServer(t, 19982)
	jwt := auth.NewJWTManager("org-device-secret", time.Hour)
	srv.SetJWTManager(jwt)
	seedSecurityOrg(t, srv, "tenant-a", "a-op", db.OrgRoleOperator)
	seedSecurityOrg(t, srv, "tenant-b", "b-op", db.OrgRoleOperator)
	if err := srv.db.UpsertPeer(&db.Peer{ID: "DEV-A", Hostname: "a", Status: "ONLINE"}); err != nil {
		t.Fatal(err)
	}
	if err := srv.db.UpsertPeer(&db.Peer{ID: "DEV-B", Hostname: "b", Status: "ONLINE"}); err != nil {
		t.Fatal(err)
	}
	if err := srv.db.AssignDeviceToOrg(&db.OrgDevice{OrgID: "tenant-a", DeviceID: "DEV-A"}); err != nil {
		t.Fatal(err)
	}
	if err := srv.db.AssignDeviceToOrg(&db.OrgDevice{OrgID: "tenant-b", DeviceID: "DEV-B"}); err != nil {
		t.Fatal(err)
	}

	token, err := jwt.GenerateOrgToken("a-op", db.OrgRoleOperator, "tenant-a", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	resp, raw := doBearerRequest(t, http.MethodPost, base+"/api/peers/DEV-B/exec", token, map[string]any{
		"command": "id", "shell": true,
	})
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("foreign exec = %d %s, want 403", resp.StatusCode, raw)
	}

	resp, raw = doBearerRequest(t, http.MethodPost, base+"/api/cdap/devices/DEV-B/command", token, map[string]any{
		"widget_id": "shell", "action": "run", "value": map[string]string{"command": "id"},
	})
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("foreign cdap command = %d %s, want 403", resp.StatusCode, raw)
	}

	resp, raw = doBearerRequest(t, http.MethodPost, base+"/api/org/tenant-a/devices", token, map[string]any{
		"device_id": "DEV-B",
	})
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("foreign assignment = %d %s, want 409", resp.StatusCode, raw)
	}

	resp, raw = doBearerRequest(t, http.MethodGet, base+"/api/peers", token, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("peer list = %d %s", resp.StatusCode, raw)
	}
	var peers []map[string]any
	if err := json.Unmarshal(raw, &peers); err != nil {
		t.Fatalf("decode peers: %v body=%s", err, raw)
	}
	if len(peers) != 1 || peers[0]["id"] != "DEV-A" {
		t.Fatalf("scoped peer list = %v, want only DEV-A", peers)
	}
}

func TestOrgEndpointRejectsForeignOrganization(t *testing.T) {
	srv, base := panelGroupTestServer(t, 19983)
	jwt := auth.NewJWTManager("org-membership-secret", time.Hour)
	srv.SetJWTManager(jwt)
	seedSecurityOrg(t, srv, "tenant-a", "a-admin", db.OrgRoleAdmin)
	seedSecurityOrg(t, srv, "tenant-b", "b-admin", db.OrgRoleAdmin)

	token, err := jwt.GenerateOrgToken("a-admin", db.OrgRoleAdmin, "tenant-a", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	resp, raw := doBearerRequest(t, http.MethodGet, base+"/api/org/tenant-b/users", token, nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("foreign org users = %d %s, want 403", resp.StatusCode, raw)
	}
}

func TestPanelTrustOrgAdminCannotEscalateToServerAdmin(t *testing.T) {
	const secret = "panel-org-trust-secret"
	srv, base := panelGroupTestServer(t, 19984)
	srv.SetPanelTrustSecret(secret)
	seedSecurityOrg(t, srv, "tenant-a", "colliding-admin", db.OrgRoleAdmin)
	// A global account with the same username must not make the signed
	// organization statement resolve as a global administrator.
	if err := srv.db.CreateUser(&db.User{
		Username: "colliding-admin", PasswordHash: "hash", Role: auth.RoleSuperAdmin,
		AuthProvider: db.AuthProviderLocal,
	}); err != nil {
		t.Fatal(err)
	}

	path := "/api/users"
	header := panelauth.Mint([]byte(secret), "colliding-admin", auth.RoleSuperAdmin, "tenant-a",
		http.MethodGet, path, time.Now())
	req, err := http.NewRequest(http.MethodGet, base+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("X-API-Key", "test-api-key")
	req.Header.Set(PanelTrustHeader, header)
	req.RemoteAddr = "127.0.0.1:5000"
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		raw := new(bytes.Buffer)
		_, _ = raw.ReadFrom(resp.Body)
		t.Fatalf("panel-trust org admin /api/users = %d %s, want 403", resp.StatusCode, raw.String())
	}
}
