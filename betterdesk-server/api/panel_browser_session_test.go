package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/unitronix/betterdesk-server/auth"
	"github.com/unitronix/betterdesk-server/config"
	"github.com/unitronix/betterdesk-server/db"
	"github.com/unitronix/betterdesk-server/peer"
)

func TestBrowserSessionLoginAndCSRF(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.ConsoleUI = "go"
	cfg.APIPort = 19944
	database := testSetupDB(t)
	t.Cleanup(func() { database.Close() })
	hash, err := auth.HashPassword("correct-horse")
	if err != nil {
		t.Fatal(err)
	}
	if err := database.CreateUser(&db.User{
		Username: "console", PasswordHash: hash, Role: auth.RoleSuperAdmin, AuthProvider: db.AuthProviderLocal,
	}); err != nil {
		t.Fatal(err)
	}
	srv := New(cfg, database, peer.NewMap(), nil, "1.0.0-test")
	if err := srv.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { srv.Stop() })
	time.Sleep(120 * time.Millisecond)
	base := "http://127.0.0.1:19944"

	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Jar: jar}
	body, _ := json.Marshal(map[string]string{"username": "console", "password": "correct-horse"})
	login, err := client.Post(base+"/api/panel/session", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer login.Body.Close()
	if login.StatusCode != http.StatusOK {
		t.Fatalf("login status = %d", login.StatusCode)
	}
	var logged map[string]any
	if err := json.NewDecoder(login.Body).Decode(&logged); err != nil {
		t.Fatal(err)
	}
	csrf, _ := logged["csrf"].(string)
	if csrf == "" {
		t.Fatal("missing csrf token")
	}

	me, err := client.Get(base + "/api/panel/session")
	if err != nil {
		t.Fatal(err)
	}
	defer me.Body.Close()
	if me.StatusCode != http.StatusOK {
		t.Fatalf("session status = %d", me.StatusCode)
	}

	denied, err := client.Post(base+"/api/panel/network/targets", "application/json", bytes.NewReader([]byte(`{"name":"x","host":"10.0.0.1","check_type":"ping"}`)))
	if err != nil {
		t.Fatal(err)
	}
	defer denied.Body.Close()
	// The session authenticated the caller; the request is refused because it
	// carries no CSRF token. 403 is the correct answer: the principal is known
	// and the operation is forbidden, which is different from "not signed in".
	if denied.StatusCode != http.StatusForbidden {
		t.Fatalf("missing csrf status = %d, want 403", denied.StatusCode)
	}

	req, err := http.NewRequest(http.MethodPost, base+"/api/panel/network/targets", bytes.NewReader([]byte(`{"name":"Lab","host":"10.10.67.1","check_type":"ping"}`)))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-CSRF-Token", csrf)
	created, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer created.Body.Close()
	if created.StatusCode != http.StatusCreated {
		t.Fatalf("csrf create status = %d", created.StatusCode)
	}
}

func TestClearBrowserSessionCookiesHonorsHTTPS(t *testing.T) {
	s := &Server{}
	req := httptest.NewRequest(http.MethodPost, "/api/panel/session/logout", nil)
	req.Header.Set("X-Forwarded-Proto", "https")
	rec := httptest.NewRecorder()
	s.clearBrowserSessionCookies(rec, req)

	cookies := rec.Result().Cookies()
	if len(cookies) != 2 {
		t.Fatalf("cleared cookies = %d, want 2", len(cookies))
	}
	for _, cookie := range cookies {
		if !cookie.Secure {
			t.Fatalf("cookie %s cleared without Secure over HTTPS", cookie.Name)
		}
		if cookie.MaxAge != -1 {
			t.Fatalf("cookie %s MaxAge = %d, want -1", cookie.Name, cookie.MaxAge)
		}
	}
}
