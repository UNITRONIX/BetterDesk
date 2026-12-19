package db

import (
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

func TestCompanyAccountsSQLite(t *testing.T) {
	database, err := OpenSQLite(filepath.Join(t.TempDir(), "accounts.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	if err := database.Migrate(); err != nil {
		t.Fatal(err)
	}
	testCompanyAccounts(t, database, database)
	if err := database.Migrate(); err != nil {
		t.Fatalf("repeat migration: %v", err)
	}
}

func TestCompanyAccountsLegacyMigration(t *testing.T) {
	t.Setenv("HELPDESK_CLIENT_COMPANY", "legacy")
	database, err := OpenSQLite(filepath.Join(t.TempDir(), "legacy.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	if err := database.Migrate(); err != nil {
		t.Fatal(err)
	}
	u := &User{Username: "legacy-customer", Role: "helpdesk", PasswordHash: "hash", AuthProvider: "local"}
	if err := database.CreateUser(u); err != nil {
		t.Fatal(err)
	}
	ticket := &PanelTicket{Title: "Legacy", CreatedBy: u.Username, Status: "open", Priority: "medium", Category: "general"}
	if err := database.CreatePanelTicket(ticket); err != nil {
		t.Fatal(err)
	}
	if _, err := database.db.Exec(`DELETE FROM betterdesk_migrations WHERE name = ?`, NextCompanyAccountsMigration); err != nil {
		t.Fatal(err)
	}
	if err := database.migrateNextCompanyAccounts(); err != nil {
		t.Fatal(err)
	}
	a, err := database.GetCompanyAccount(u.ID)
	if err != nil || a == nil {
		t.Fatalf("legacy membership: %+v %v", a, err)
	}
	g, err := database.GetCompanyGroupBySlug("legacy")
	if err != nil || g == nil || g.GUID != a.CompanyGUID {
		t.Fatalf("legacy group: %+v %v", g, err)
	}
	stored, err := database.GetPanelTicket(ticket.ID)
	if err != nil || stored.CompanyGUID != a.CompanyGUID {
		t.Fatalf("ticket scope: %+v %v", stored, err)
	}
	if err := database.migrateNextCompanyAccounts(); err != nil {
		t.Fatal(err)
	}
}

func TestCompanyAccountsPostgres(t *testing.T) {
	dsn := os.Getenv("BETTERDESK_TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("BETTERDESK_TEST_POSTGRES_DSN not set")
	}
	database, err := OpenPostgres(dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	if err := database.Migrate(); err != nil {
		t.Fatal(err)
	}
	testCompanyAccounts(t, database, database)
}

func testCompanyAccounts(t *testing.T, accounts CompanyAccountStore, groups CompanyGroupStore) {
	t.Helper()
	g := &CompanyGroup{Slug: "accounts-" + filepath.Base(t.TempDir()), Name: "Accounts", SeatLimit: 1, AccountSeatLimit: 1}
	if err := groups.CreateCompanyGroup(g, ""); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = groups.DeleteCompanyGroup(g.GUID) })
	if _, over, err := groups.ReserveCompanyGroupDevice(g.GUID, "first-device"); err != nil || over {
		t.Fatalf("device reservation: %v, %v", over, err)
	}
	var wg sync.WaitGroup
	results := make(chan error, 2)
	for _, name := range []string{"one-", "two-"} {
		wg.Add(1)
		go func(name string) {
			defer wg.Done()
			a := &CompanyAccountInput{CompanyAccount: CompanyAccount{CompanyGUID: g.GUID, Username: name + g.GUID, FirstName: "First", LastName: "Last", Email: "test@example.test", CompanyRole: "user"}, PasswordHash: "hash", MustChangePassword: true}
			results <- accounts.CreateCompanyAccount(a)
		}(name)
	}
	wg.Wait()
	close(results)
	var success, rejected int
	for err := range results {
		if err == nil {
			success++
		} else if errors.Is(err, ErrAccountSeatLimit) {
			rejected++
		} else {
			t.Fatal(err)
		}
	}
	if success != 1 || rejected != 1 {
		t.Fatalf("concurrent creates: success=%d rejected=%d", success, rejected)
	}
	list, err := accounts.ListCompanyAccounts(g.GUID)
	if err != nil || len(list) != 1 {
		t.Fatalf("list=%+v err=%v", list, err)
	}
	if list[0].FirstName != "First" || list[0].Email != "test@example.test" {
		t.Fatal("identity not persisted")
	}
	flag, err := accounts.GetUserMustChangePassword(list[0].UserID)
	if err != nil || !flag {
		t.Fatalf("password flag: %v %v", flag, err)
	}
	if err := accounts.ResetCompanyAccountPassword(list[0].UserID, "foreign-company", "foreign-hash", false); !errors.Is(err, ErrCompanyAccountNotFound) {
		t.Fatalf("cross-company reset: %v", err)
	}
	if err := accounts.DisableCompanyAccount(list[0].UserID, "foreign-company"); !errors.Is(err, ErrCompanyAccountNotFound) {
		t.Fatalf("cross-company disable: %v", err)
	}
	if err := accounts.UpdateCompanyAccount(&CompanyAccountInput{CompanyAccount: *list[0], ExistingCompanyGUID: "foreign-company"}); !errors.Is(err, ErrCompanyAccountNotFound) {
		t.Fatalf("cross-company update: %v", err)
	}
	if err := accounts.ResetCompanyAccountPassword(list[0].UserID, g.GUID, "new-hash", false); err != nil {
		t.Fatal(err)
	}
	flag, err = accounts.GetUserMustChangePassword(list[0].UserID)
	if err != nil || flag {
		t.Fatalf("cleared flag: %v %v", flag, err)
	}
	over := &CompanyAccountInput{CompanyAccount: CompanyAccount{CompanyGUID: g.GUID, Username: "over-" + g.GUID, CompanyRole: "manager"}, PasswordHash: "hash", AllowOverLimit: true}
	if err := accounts.CreateCompanyAccount(over); err != nil || !over.OverLimit {
		t.Fatalf("override: %v, %+v", err, over)
	}
	g, err = groups.GetCompanyGroup(g.GUID)
	if err != nil || g.AccountCount != 2 || g.DeviceCount != 1 || g.SeatLimit != 1 {
		t.Fatalf("separate pools: %+v %v", g, err)
	}
	if err := accounts.DisableCompanyAccount(list[0].UserID, g.GUID); err != nil {
		t.Fatal(err)
	}
	if a, err := accounts.GetCompanyAccount(list[0].UserID); err != nil || a != nil {
		t.Fatalf("disabled account: %+v %v", a, err)
	}
}
