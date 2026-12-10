package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/cookiejar"
	"strconv"
	"testing"
	"time"

	"github.com/unitronix/betterdesk-server/auth"
	"github.com/unitronix/betterdesk-server/config"
	"github.com/unitronix/betterdesk-server/db"
	"github.com/unitronix/betterdesk-server/peer"
	"github.com/unitronix/betterdesk-server/ratelimit"
)

// startSessionTestServer brings up a console-enabled server on its own port and
// returns its base URL plus the database it uses, so a test can restart the
// server against the same database and check that a session survives.
func startSessionTestServer(t *testing.T, database db.Database, port int) (string, func()) {
	t.Helper()
	cfg := config.DefaultConfig()
	cfg.ConsoleUI = "go"
	cfg.APIPort = port
	srv := New(cfg, database, peer.NewMap(), nil, "1.0.0-test")
	// The shipped budget is 5 attempts per 5 minutes; these tests sign in more
	// than that on purpose, so widen the limiter rather than disable auth checks.
	srv.SetLoginLimiter(ratelimit.NewIPLimiter(100000, time.Minute, 5*time.Minute))
	if err := srv.Start(t.Context()); err != nil {
		t.Fatalf("start: %v", err)
	}
	time.Sleep(120 * time.Millisecond)
	return "http://127.0.0.1:" + strconv.Itoa(port), srv.Stop
}

func createConsoleUser(t *testing.T, database db.Database, username, password string, totpSecret string) *db.User {
	t.Helper()
	hash, err := auth.HashPassword(password)
	if err != nil {
		t.Fatalf("hash: %v", err)
	}
	user := &db.User{
		Username:     username,
		PasswordHash: hash,
		Role:         auth.RoleSuperAdmin,
		AuthProvider: db.AuthProviderLocal,
	}
	if totpSecret != "" {
		user.TOTPSecret = totpSecret
		user.TOTPEnabled = true
	}
	if err := database.CreateUser(user); err != nil {
		t.Fatalf("create user: %v", err)
	}
	return user
}

func newJarClient(t *testing.T) *http.Client {
	t.Helper()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatalf("jar: %v", err)
	}
	return &http.Client{Jar: jar}
}

func postJSON(t *testing.T, client *http.Client, url string, body any) *http.Response {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	resp, err := client.Post(url, "application/json", bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("post %s: %v", url, err)
	}
	return resp
}

// TestBrowserSessionSurvivesRestart is the headline criterion for moving
// sessions out of process memory: a signed-in operator must stay signed in
// across a server restart, because an update restarts the server.
func TestBrowserSessionSurvivesRestart(t *testing.T) {
	database := testSetupDB(t)
	t.Cleanup(func() { database.Close() })
	createConsoleUser(t, database, "restart-user", "restart-pass", "")

	base, stop := startSessionTestServer(t, database, 19951)
	client := newJarClient(t)

	login := postJSON(t, client, base+"/api/panel/session", map[string]string{
		"username": "restart-user", "password": "restart-pass",
	})
	if login.StatusCode != http.StatusOK {
		t.Fatalf("login status = %d", login.StatusCode)
	}
	login.Body.Close()

	me, err := client.Get(base + "/api/panel/session")
	if err != nil {
		t.Fatalf("session probe: %v", err)
	}
	if me.StatusCode != http.StatusOK {
		t.Fatalf("session before restart = %d, want 200", me.StatusCode)
	}
	me.Body.Close()

	// Restart the server against the same database. In-process maps would lose
	// the session here.
	stop()
	time.Sleep(100 * time.Millisecond)
	base, stop = startSessionTestServer(t, database, 19951)
	t.Cleanup(stop)

	after, err := client.Get(base + "/api/panel/session")
	if err != nil {
		t.Fatalf("session probe after restart: %v", err)
	}
	defer after.Body.Close()
	if after.StatusCode != http.StatusOK {
		t.Fatalf("session after restart = %d, want 200 (session must be persisted)", after.StatusCode)
	}
}

// TestBrowserSessionTOTPFlow covers accounts with an authenticator app: the
// password step returns a pending token and the session is only created once
// the code is verified.
func TestBrowserSessionTOTPFlow(t *testing.T) {
	database := testSetupDB(t)
	t.Cleanup(func() { database.Close() })
	secret := auth.GenerateTOTPSecret()
	createConsoleUser(t, database, "totp-user", "totp-pass", secret)

	base, stop := startSessionTestServer(t, database, 19952)
	t.Cleanup(stop)
	client := newJarClient(t)

	first := postJSON(t, client, base+"/api/panel/session", map[string]string{
		"username": "totp-user", "password": "totp-pass",
	})
	if first.StatusCode != http.StatusOK {
		t.Fatalf("password step status = %d", first.StatusCode)
	}
	var firstBody map[string]any
	if err := json.NewDecoder(first.Body).Decode(&firstBody); err != nil {
		t.Fatalf("decode: %v", err)
	}
	first.Body.Close()
	if firstBody["requires_2fa"] != true {
		t.Fatalf("requires_2fa = %v, want true", firstBody["requires_2fa"])
	}
	pending, _ := firstBody["pending_token"].(string)
	if pending == "" {
		t.Fatal("missing pending token")
	}

	// No session exists yet: the cookie-only probe must fail.
	me, err := client.Get(base + "/api/panel/session")
	if err != nil {
		t.Fatalf("probe: %v", err)
	}
	if me.StatusCode != http.StatusUnauthorized {
		t.Fatalf("session before 2fa = %d, want 401", me.StatusCode)
	}
	me.Body.Close()

	// A wrong code must not create a session.
	bad := postJSON(t, client, base+"/api/panel/session/totp", map[string]string{
		"pending_token": pending, "code": "000000",
	})
	if bad.StatusCode != http.StatusUnauthorized {
		t.Fatalf("wrong code status = %d, want 401", bad.StatusCode)
	}
	bad.Body.Close()

	// The pending token was consumed by the failed attempt, so start again and
	// submit a valid code.
	first = postJSON(t, client, base+"/api/panel/session", map[string]string{
		"username": "totp-user", "password": "totp-pass",
	})
	var retryBody map[string]any
	if err := json.NewDecoder(first.Body).Decode(&retryBody); err != nil {
		t.Fatalf("decode retry: %v", err)
	}
	first.Body.Close()
	pending, _ = retryBody["pending_token"].(string)

	code, err := auth.ComputeTOTP(secret, time.Now())
	if err != nil {
		t.Fatalf("compute totp: %v", err)
	}
	ok := postJSON(t, client, base+"/api/panel/session/totp", map[string]string{
		"pending_token": pending, "code": code,
	})
	if ok.StatusCode != http.StatusOK {
		t.Fatalf("valid code status = %d, want 200", ok.StatusCode)
	}
	var okBody map[string]any
	if err := json.NewDecoder(ok.Body).Decode(&okBody); err != nil {
		t.Fatalf("decode ok: %v", err)
	}
	ok.Body.Close()
	if csrf, _ := okBody["csrf"].(string); csrf == "" {
		t.Fatal("missing csrf token after 2fa")
	}

	me, err = client.Get(base + "/api/panel/session")
	if err != nil {
		t.Fatalf("probe after 2fa: %v", err)
	}
	defer me.Body.Close()
	if me.StatusCode != http.StatusOK {
		t.Fatalf("session after 2fa = %d, want 200", me.StatusCode)
	}
}

// TestBrowserSessionRoleIsRevalidated proves a demotion takes effect on the next
// request: the session row may still say super_admin, but the users table wins.
func TestBrowserSessionRoleIsRevalidated(t *testing.T) {
	database := testSetupDB(t)
	t.Cleanup(func() { database.Close() })
	user := createConsoleUser(t, database, "demote-user", "demote-pass", "")

	base, stop := startSessionTestServer(t, database, 19953)
	t.Cleanup(stop)
	client := newJarClient(t)

	login := postJSON(t, client, base+"/api/panel/session", map[string]string{
		"username": "demote-user", "password": "demote-pass",
	})
	if login.StatusCode != http.StatusOK {
		t.Fatalf("login status = %d", login.StatusCode)
	}
	login.Body.Close()

	// Catalog is readable by any signed-in principal, so use it as the probe.
	resp, err := client.Get(base + "/api/panel/catalog")
	if err != nil {
		t.Fatalf("catalog: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("catalog as super_admin = %d, want 200", resp.StatusCode)
	}
	resp.Body.Close()

	// Demote directly in the database, as an admin action would.
	user.Role = auth.RoleOperator
	if err := database.UpdateUser(user); err != nil {
		t.Fatalf("demote: %v", err)
	}

	// A server-configuration endpoint must now refuse the same cookie: the
	// session row still says super_admin, but the users table is authoritative.
	resp, err = client.Get(base + "/api/system/database-status")
	if err != nil {
		t.Fatalf("users: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden && resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("database-status after demotion = %d, want 403/401 (role must come from the database)", resp.StatusCode)
	}
}

// TestBrowserSessionCapReplacesOldest covers the per-account session limit: a
// new sign-in must not leave unbounded live sessions behind.
func TestBrowserSessionCapReplacesOldest(t *testing.T) {
	database := testSetupDB(t)
	t.Cleanup(func() { database.Close() })
	createConsoleUser(t, database, "cap-user", "cap-pass", "")

	base, stop := startSessionTestServer(t, database, 19954)
	t.Cleanup(stop)

	clients := make([]*http.Client, 0, browserSessionMaxPerUser+2)
	for i := 0; i < browserSessionMaxPerUser+2; i++ {
		client := newJarClient(t)
		login := postJSON(t, client, base+"/api/panel/session", map[string]string{
			"username": "cap-user", "password": "cap-pass",
		})
		if login.StatusCode != http.StatusOK {
			t.Fatalf("login %d status = %d", i, login.StatusCode)
		}
		login.Body.Close()
		clients = append(clients, client)
	}

	live := 0
	for _, client := range clients {
		resp, err := client.Get(base + "/api/panel/session")
		if err != nil {
			t.Fatalf("probe: %v", err)
		}
		resp.Body.Close()
		if resp.StatusCode == http.StatusOK {
			live++
		}
	}
	if live > browserSessionMaxPerUser {
		t.Fatalf("live sessions = %d, want <= %d", live, browserSessionMaxPerUser)
	}
	if live == 0 {
		t.Fatal("no session survived the cap; the latest sign-in must stay valid")
	}
}

// TestBrowserSessionLogoutDeletesRow covers sign-out removing the persisted row,
// not only the cookie.
func TestBrowserSessionLogoutDeletesRow(t *testing.T) {
	database := testSetupDB(t)
	t.Cleanup(func() { database.Close() })
	createConsoleUser(t, database, "logout-user", "logout-pass", "")

	base, stop := startSessionTestServer(t, database, 19955)
	t.Cleanup(stop)
	client := newJarClient(t)

	login := postJSON(t, client, base+"/api/panel/session", map[string]string{
		"username": "logout-user", "password": "logout-pass",
	})
	if login.StatusCode != http.StatusOK {
		t.Fatalf("login status = %d", login.StatusCode)
	}
	login.Body.Close()

	if count := countPanelSessionRows(t, database, "logout-user"); count != 1 {
		t.Fatalf("live sessions after login = %d, want 1", count)
	}

	resp, err := client.Post(base+"/api/panel/session/logout", "application/json", nil)
	if err != nil {
		t.Fatalf("logout: %v", err)
	}
	resp.Body.Close()

	if count := countPanelSessionRows(t, database, "logout-user"); count != 0 {
		t.Fatalf("live sessions after logout = %d, want 0 (the row must be gone)", count)
	}

	// The cookie is cleared too, so the probe reports no session.
	me, err := client.Get(base + "/api/panel/session")
	if err != nil {
		t.Fatalf("probe: %v", err)
	}
	defer me.Body.Close()
	if me.StatusCode != http.StatusUnauthorized {
		t.Fatalf("session after logout = %d, want 401", me.StatusCode)
	}
}

func countPanelSessionRows(t *testing.T, database db.Database, username string) int {
	t.Helper()
	store, ok := database.(db.PanelSessionStore)
	if !ok {
		t.Fatal("database does not implement PanelSessionStore")
	}
	count, err := store.CountPanelSessionsForUser(username, time.Now())
	if err != nil {
		t.Fatalf("count: %v", err)
	}
	return count
}
