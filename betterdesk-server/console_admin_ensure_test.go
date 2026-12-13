package main

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/unitronix/betterdesk-server/auth"
	"github.com/unitronix/betterdesk-server/config"
	"github.com/unitronix/betterdesk-server/db"
)

func runEnsureForTest(t *testing.T, dsn, password string) (int, ensureConsoleAdminReport, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := runEnsureConsoleAdmin(&config.Config{DBPath: dsn}, strings.NewReader(password), &stdout, &stderr)
	var report ensureConsoleAdminReport
	if code == ensureConsoleAdminOK {
		if err := json.Unmarshal(stdout.Bytes(), &report); err != nil {
			t.Fatalf("decode report %q: %v", stdout.String(), err)
		}
	}
	return code, report, stderr.String()
}

func openTestUser(t *testing.T, dsn, username string) *db.User {
	t.Helper()
	database, err := db.Open(dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	user, err := database.GetUser(username)
	if err != nil {
		t.Fatalf("get user: %v", err)
	}
	return user
}

func TestEnsureConsoleAdminLifecycle(t *testing.T) {
	t.Setenv("BETTERDESK_ADMIN_USER", "admin")
	dsn := filepath.Join(t.TempDir(), "ensure.db")

	code, report, stderr := runEnsureForTest(t, dsn, "installer-password\n")
	if code != ensureConsoleAdminOK {
		t.Fatalf("create: exit %d, stderr %q", code, stderr)
	}
	if report.Status != "created" || report.Username != "admin" || report.Role != auth.RoleAdmin || report.Database != "sqlite" {
		t.Fatalf("create report = %+v", report)
	}
	user := openTestUser(t, dsn, "admin")
	if !strings.HasPrefix(user.PasswordHash, "$2") {
		t.Fatalf("hash is not bcrypt: %q", user.PasswordHash)
	}
	if !auth.VerifyPassword(user.PasswordHash, "installer-password") {
		t.Fatal("created hash does not verify the installer password")
	}

	code, report, stderr = runEnsureForTest(t, dsn, "installer-password\n")
	if code != ensureConsoleAdminOK || report.Status != "unchanged" {
		t.Fatalf("repeat: exit %d status %q stderr %q", code, report.Status, stderr)
	}

	code, report, stderr = runEnsureForTest(t, dsn, "rotated-password\r\n")
	if code != ensureConsoleAdminOK || report.Status != "updated" {
		t.Fatalf("update: exit %d status %q stderr %q", code, report.Status, stderr)
	}
	user = openTestUser(t, dsn, "admin")
	if !auth.VerifyPassword(user.PasswordHash, "rotated-password") {
		t.Fatal("updated hash does not verify the new password")
	}
	if auth.VerifyPassword(user.PasswordHash, "installer-password") {
		t.Fatal("updated hash still verifies the old password")
	}
}

func TestEnsureConsoleAdminRejectsWeakInput(t *testing.T) {
	t.Setenv("BETTERDESK_ADMIN_USER", "admin")
	dsn := filepath.Join(t.TempDir(), "ensure.db")

	if code, _, _ := runEnsureForTest(t, dsn, "short\n"); code != ensureConsoleAdminInput {
		t.Fatalf("short password: exit %d, want %d", code, ensureConsoleAdminInput)
	}
	if code, _, _ := runEnsureForTest(t, dsn, strings.Repeat("x", 80)+"\n"); code != ensureConsoleAdminInput {
		t.Fatalf("overlong password: exit %d, want %d", code, ensureConsoleAdminInput)
	}
	t.Setenv("BETTERDESK_ADMIN_USER", "admin with spaces")
	if code, _, _ := runEnsureForTest(t, dsn, "installer-password\n"); code != ensureConsoleAdminInput {
		t.Fatalf("invalid username: exit %d, want %d", code, ensureConsoleAdminInput)
	}
}

func TestEnsureConsoleAdminLeavesSSOAccountsAlone(t *testing.T) {
	t.Setenv("BETTERDESK_ADMIN_USER", "sso-admin")
	dsn := filepath.Join(t.TempDir(), "ensure.db")
	database, err := db.Open(dsn)
	if err != nil {
		t.Fatal(err)
	}
	if err := database.Migrate(); err != nil {
		t.Fatal(err)
	}
	if err := database.CreateUser(&db.User{
		Username:     "sso-admin",
		Role:         auth.RoleAdmin,
		AuthProvider: db.AuthProviderOIDC,
	}); err != nil {
		t.Fatal(err)
	}
	if err := database.Close(); err != nil {
		t.Fatal(err)
	}

	code, _, stderr := runEnsureForTest(t, dsn, "installer-password\n")
	if code != ensureConsoleAdminInput {
		t.Fatalf("SSO account: exit %d, want %d (stderr %q)", code, ensureConsoleAdminInput, stderr)
	}
	if !strings.Contains(stderr, "oidc") {
		t.Fatalf("stderr does not name the provider: %q", stderr)
	}
}

func TestEnsureConsoleAdminCustomUsername(t *testing.T) {
	t.Setenv("BETTERDESK_ADMIN_USER", "root.operator")
	dsn := filepath.Join(t.TempDir(), "ensure.db")
	code, report, stderr := runEnsureForTest(t, dsn, "installer-password\n")
	if code != ensureConsoleAdminOK {
		t.Fatalf("custom username: exit %d, stderr %q", code, stderr)
	}
	if report.Username != "root.operator" {
		t.Fatalf("username = %q", report.Username)
	}
	if openTestUser(t, dsn, "root.operator") == nil {
		t.Fatal("custom user not persisted")
	}
}
