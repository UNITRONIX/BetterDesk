package db

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/unitronix/betterdesk-server/auth"
)

func TestNextAccountsSQLiteMigration(t *testing.T) {
	database, err := OpenSQLite(filepath.Join(t.TempDir(), "accounts.sqlite3"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })
	testNextAccountsMigration(t, database, func(query string) error { _, err := database.db.Exec(query); return err })
}

func TestNextAccountsPostgresMigration(t *testing.T) {
	dsn := os.Getenv("BETTERDESK_TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("BETTERDESK_TEST_POSTGRES_DSN is not set")
	}
	database, err := OpenPostgres(dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })
	testNextAccountsMigration(t, database, func(query string) error { _, err := database.pool.Exec(database.ctx, query); return err })
}

func testNextAccountsMigration(t *testing.T, database Database, exec func(string) error) {
	t.Helper()
	if err := database.Migrate(); err != nil {
		t.Fatal(err)
	}
	if err := exec("DELETE FROM betterdesk_migrations WHERE name = 'next_accounts_v2'"); err != nil {
		t.Fatal(err)
	}
	roles := []string{auth.RoleSuperAdmin, auth.RoleAdmin, auth.RoleGlobalAdmin, auth.RoleServerAdmin,
		auth.RoleOperator, auth.RoleViewer, auth.RoleGuestIssuer, auth.RolePro}
	before := map[string]User{}
	for i, role := range roles {
		user := &User{Username: fmt.Sprintf("next_migration_%d", i), PasswordHash: "unchanged-password-hash", Role: role,
			AuthProvider: AuthProviderOIDC, OIDCIssuer: "https://identity.example.test", OIDCSubject: fmt.Sprintf("subject-%d", i),
			TOTPSecret: "unchanged-totp", TOTPEnabled: true, TOTPRecoveryCodes: "unchanged-recovery"}
		if err := database.CreateUser(user); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { database.DeleteUser(user.ID) })
		if err := exec(fmt.Sprintf("UPDATE users SET role = '%s', first_name = 'Ada', last_name = 'Example', email = 'ada@example.test' WHERE id = %d", role, user.ID)); err != nil {
			t.Fatal(err)
		}
		got, err := database.GetUser(user.Username)
		if err != nil {
			t.Fatal(err)
		}
		before[user.Username] = *got
		if role == auth.RoleViewer {
			store := database.(PanelAccessStore)
			if err := store.SetPanelAccessPolicies("user", UserPolicyID(got), []PanelAccessPolicy{{"devices", "none"}}); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := database.Migrate(); err != nil {
		t.Fatal(err)
	}
	store := database.(PanelAccessStore)
	for name, old := range before {
		got, err := database.GetUser(name)
		if err != nil || got == nil {
			t.Fatalf("read %s: %v", name, err)
		}
		if got.Role != auth.NextAccountRole(old.Role) {
			t.Fatalf("%s: role %s", name, got.Role)
		}
		unchanged := *got
		unchanged.Role = old.Role
		if !reflect.DeepEqual(unchanged, old) {
			t.Fatalf("migration modified account data for %s", name)
		}
		first, last, email, err := database.GetUserIdentity(got.ID)
		if err != nil || first != "Ada" || last != "Example" || email != "ada@example.test" {
			t.Fatalf("profile changed for %s: %v", name, err)
		}
		policies, err := store.GetPanelAccessPolicies("user", UserPolicyID(got))
		if err != nil {
			t.Fatal(err)
		}
		levels := UserSectionLevels(got, policies)
		if old.Role == auth.RoleOperator {
			if levels["devices"] != 2 || levels["tickets"] != 2 {
				t.Fatalf("operator lost device/ticket access: %v", levels)
			}
			if levels["settings"] != 0 || levels["system"] != 0 {
				t.Fatalf("operator gained server access: %v", levels)
			}
		}
		if old.Role == auth.RoleServerAdmin {
			if got.Role == auth.RoleAdmin {
				t.Fatal("server admin was promoted to full admin")
			}
			if levels["settings"] != 2 || levels["users"] != 1 {
				t.Fatalf("server admin access not preserved: %v", levels)
			}
		}
		if old.Role == auth.RoleGlobalAdmin {
			if got.Role == auth.RoleAdmin {
				t.Fatal("global admin was promoted to full admin")
			}
			if levels["settings"] != 0 || levels["users"] != 2 {
				t.Fatalf("global admin access not preserved: %v", levels)
			}
		}
		if old.Role == auth.RoleViewer {
			if levels["devices"] != 0 {
				t.Fatal("viewer lost an explicit denial")
			}
			for area, level := range levels {
				if level > 1 {
					t.Fatalf("viewer gained write for %s", area)
				}
			}
		}
		if old.Role == auth.RoleGuestIssuer && levels["guests"] != 2 {
			t.Fatal("guest issuer lost guest management")
		}
		if got.Role == auth.RoleUser {
			if err := store.SetPanelAccessPolicies("user", UserPolicyID(got), []PanelAccessPolicy{{"devices", "write"}}); err != nil {
				t.Fatal(err)
			}
		}
	}
	summary, err := store.GetAccountMigrationSummary()
	if err != nil || summary == nil || len(summary.Mappings) != 6 {
		t.Fatalf("summary: %+v %v", summary, err)
	}
	if err := database.Migrate(); err != nil {
		t.Fatal(err)
	}
	again, err := store.GetAccountMigrationSummary()
	if err != nil || !reflect.DeepEqual(summary, again) {
		t.Fatal("migration ran again")
	}
	for name := range before {
		user, _ := database.GetUser(name)
		if user.Role == auth.RoleUser {
			policies, err := store.GetPanelAccessPolicies("user", UserPolicyID(user))
			if err != nil || UserSectionLevels(user, policies)["devices"] != 2 {
				t.Fatal("restart overwrote granted permissions")
			}
		}
	}
}

func TestNextAccountsSQLiteRollback(t *testing.T) {
	database, err := OpenSQLite(filepath.Join(t.TempDir(), "rollback.sqlite3"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })
	if err := database.Migrate(); err != nil {
		t.Fatal(err)
	}
	_, err = database.db.Exec(`DELETE FROM betterdesk_migrations WHERE name = 'next_accounts_v2';
		INSERT INTO users (username, password_hash, role) VALUES ('rollback-user', 'unchanged', 'operator');
		CREATE TRIGGER reject_next_account BEFORE UPDATE OF role ON users WHEN NEW.role = 'user'
		BEGIN SELECT RAISE(ABORT, 'injected migration failure'); END;`)
	if err != nil {
		t.Fatal(err)
	}
	if err := database.Migrate(); err == nil {
		t.Fatal("migration succeeded despite injected failure")
	}
	user, err := database.GetUser("rollback-user")
	if err != nil || user.Role != auth.RoleOperator || user.PasswordHash != "unchanged" {
		t.Fatal("failed migration changed the account")
	}
	policies, err := database.GetPanelAccessPolicies("user", UserPolicyID(user))
	if err != nil || len(policies) != 0 {
		t.Fatal("failed migration left access policies")
	}
	marker, err := database.GetAccountMigrationSummary()
	if err != nil || marker != nil {
		t.Fatal("failed migration was marked complete")
	}
	if _, err := database.db.Exec(`DROP TRIGGER reject_next_account`); err != nil {
		t.Fatal(err)
	}
	if err := database.Migrate(); err != nil {
		t.Fatal(err)
	}
	user, _ = database.GetUser("rollback-user")
	if user.Role != auth.RoleUser {
		t.Fatal("retry did not migrate account")
	}
}

func TestAccountMigrationNoticeAcknowledgedPerUser(t *testing.T) {
	database, err := OpenSQLite(filepath.Join(t.TempDir(), "notice.sqlite3"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { database.Close() })
	if err := database.Migrate(); err != nil {
		t.Fatal(err)
	}
	user := &User{Username: "notice-user", PasswordHash: "hash", Role: auth.RoleAdmin}
	if err := database.CreateUser(user); err != nil {
		t.Fatal(err)
	}
	if _, err := database.db.Exec(`UPDATE betterdesk_migrations SET completed_at = '2999-01-01 00:00:00' WHERE name = ?`, NextAccountsMigration); err != nil {
		t.Fatal(err)
	}
	pending, err := database.AccountMigrationNoticePending(user.ID, NextAccountsMigration)
	if err != nil || !pending {
		t.Fatalf("pending = %v, err = %v", pending, err)
	}
	if err := database.AcknowledgeAccountMigration(NextAccountsMigration, user.ID); err != nil {
		t.Fatal(err)
	}
	pending, err = database.AccountMigrationNoticePending(user.ID, NextAccountsMigration)
	if err != nil || pending {
		t.Fatalf("pending after ack = %v, err = %v", pending, err)
	}
}
