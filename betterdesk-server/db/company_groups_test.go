package db

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestCompanyGroupsSQLiteLifecycle(t *testing.T) {
	database, err := OpenSQLite(filepath.Join(t.TempDir(), "company_groups.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	if err := database.Migrate(); err != nil {
		t.Fatal(err)
	}

	tokenHash := HashCompanyGroupToken("token-one")
	group := &CompanyGroup{
		OrganizationID: "org-1",
		Slug:           "acme",
		Name:           "Acme",
		Note:           "tenant group",
		SeatLimit:      2,
	}
	if err := database.CreateCompanyGroup(group, tokenHash); err != nil {
		t.Fatal(err)
	}
	if group.GUID == "" {
		t.Fatal("CreateCompanyGroup did not assign a GUID")
	}
	deviceGroup, err := database.GetDeviceGroup(group.GUID)
	if err != nil || deviceGroup == nil {
		t.Fatalf("linked device group: %v %+v", err, deviceGroup)
	}
	if deviceGroup.SourceType != "company" || deviceGroup.TeamID != "org-1" {
		t.Fatalf("linked device group = %+v", deviceGroup)
	}

	bySlug, err := database.GetCompanyGroupBySlug("ACME")
	if err != nil || bySlug == nil || bySlug.GUID != group.GUID {
		t.Fatalf("GetCompanyGroupBySlug: %v %+v", err, bySlug)
	}
	byToken, err := database.GetCompanyGroupByTokenHash(tokenHash)
	if err != nil || byToken == nil || byToken.GUID != group.GUID || !byToken.TokenActive {
		t.Fatalf("GetCompanyGroupByTokenHash: %v %+v", err, byToken)
	}
	if byToken.TokenHash != tokenHash {
		t.Fatalf("stored token hash = %q, want %q", byToken.TokenHash, tokenHash)
	}

	// Seat reservation is atomic and stops at the limit.
	if added, over, err := database.ReserveCompanyGroupDevice(group.GUID, "device-1"); err != nil || !added || over {
		t.Fatalf("reserve device-1 = added:%v over:%v err:%v", added, over, err)
	}
	if added, over, err := database.ReserveCompanyGroupDevice(group.GUID, "device-1"); err != nil || added || over {
		t.Fatalf("reserve duplicate = added:%v over:%v err:%v", added, over, err)
	}
	if added, over, err := database.ReserveCompanyGroupDevice(group.GUID, "device-2"); err != nil || !added || over {
		t.Fatalf("reserve device-2 = added:%v over:%v err:%v", added, over, err)
	}
	if added, over, err := database.ReserveCompanyGroupDevice(group.GUID, "device-3"); err != nil || added || !over {
		t.Fatalf("reserve device-3 = added:%v over:%v err:%v", added, over, err)
	}
	if count, err := database.CountCompanyGroupDevices(group.GUID); err != nil || count != 2 {
		t.Fatalf("device count = %d err=%v, want 2", count, err)
	}
	owned, err := database.GetCompanyGroupForDevice("device-1")
	if err != nil || owned == nil || owned.GUID != group.GUID {
		t.Fatalf("GetCompanyGroupForDevice: %v %+v", err, owned)
	}
	if added, over, err := database.ReserveCompanyGroupDevice(group.GUID, "device-3"); err != nil || added || !over {
		t.Fatalf("reserve device-3 again = added:%v over:%v err:%v", added, over, err)
	}

	// Admin approval may add over the limit.
	if err := database.AddCompanyGroupDevice(group.GUID, "device-3"); err != nil {
		t.Fatal(err)
	}
	devices, err := database.ListCompanyGroupDevices(group.GUID)
	if err != nil || len(devices) != 3 {
		t.Fatalf("ListCompanyGroupDevices = %v err=%v", devices, err)
	}
	if err := database.RemoveCompanyGroupDevice(group.GUID, "device-3"); err != nil {
		t.Fatal(err)
	}

	// Duplicate slug conflicts.
	dup := &CompanyGroup{Slug: "acme", Name: "Other"}
	if err := database.CreateCompanyGroup(dup, ""); !errors.Is(err, ErrCompanyGroupConflict) {
		t.Fatalf("duplicate slug error = %v, want ErrCompanyGroupConflict", err)
	}

	// Token rotation and revocation change lookup results.
	newHash := HashCompanyGroupToken("token-two")
	if err := database.SetCompanyGroupToken(group.GUID, newHash); err != nil {
		t.Fatal(err)
	}
	if old, _ := database.GetCompanyGroupByTokenHash(tokenHash); old != nil {
		t.Fatal("old token hash still resolves after rotation")
	}
	if cur, _ := database.GetCompanyGroupByTokenHash(newHash); cur == nil || cur.GUID != group.GUID {
		t.Fatal("rotated token hash does not resolve")
	}
	if err := database.SetCompanyGroupToken(group.GUID, ""); err != nil {
		t.Fatal(err)
	}
	if cur, _ := database.GetCompanyGroupByTokenHash(newHash); cur != nil {
		t.Fatal("revoked token hash still resolves")
	}
	revoked, err := database.GetCompanyGroup(group.GUID)
	if err != nil || revoked == nil || revoked.TokenActive {
		t.Fatalf("revoked group = %+v err=%v", revoked, err)
	}

	// Update mirrors name and organization into the device group.
	revoked.Name = "Acme Renamed"
	revoked.Slug = "acme-renamed"
	revoked.SeatLimit = 5
	if err := database.UpdateCompanyGroup(revoked); err != nil {
		t.Fatal(err)
	}
	linked, _ := database.GetDeviceGroup(group.GUID)
	if linked == nil || linked.Name != "Acme Renamed" || linked.SourceType != "company" || linked.TeamID != "org-1" {
		t.Fatalf("updated linked group = %+v", linked)
	}

	if err := database.DeleteCompanyGroup(group.GUID); err != nil {
		t.Fatal(err)
	}
	if got, _ := database.GetCompanyGroup(group.GUID); got != nil {
		t.Fatal("company group still exists after delete")
	}
	if got, _ := database.GetDeviceGroup(group.GUID); got != nil {
		t.Fatal("linked device group still exists after delete")
	}
}

func TestCompanyGroupsSQLiteMigrationFromOrganizations(t *testing.T) {
	database, err := OpenSQLite(filepath.Join(t.TempDir(), "company_migration.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	if err := database.Migrate(); err != nil {
		t.Fatal(err)
	}
	if _, err := database.db.Exec(`DELETE FROM betterdesk_migrations WHERE name = ?`, NextCompanyGroupsMigration); err != nil {
		t.Fatal(err)
	}

	now := time.Now().UTC()
	orgOne := &Organization{ID: "org-one-id", Name: "Org One", Slug: "org-one", Settings: `{"seat_limit":2}`, CreatedAt: now}
	orgTwo := &Organization{ID: "org-two-id", Name: "Org Two", Slug: "org-two", Settings: "{}", CreatedAt: now}
	for _, org := range []*Organization{orgOne, orgTwo} {
		if err := database.CreateOrganization(org); err != nil {
			t.Fatal(err)
		}
	}
	// Org One already has a manual device group with team_id; migration must reuse it.
	legacyGroup := &DeviceGroup{GUID: "legacy-org-group", Name: "Legacy", TeamID: orgOne.ID, SourceType: "manual"}
	if err := database.CreateDeviceGroup(legacyGroup); err != nil {
		t.Fatal(err)
	}
	for _, item := range []*OrgDevice{
		{OrgID: orgOne.ID, DeviceID: "device-a", Department: "IT"},
		{OrgID: orgOne.ID, DeviceID: "device-b"},
		{OrgID: orgTwo.ID, DeviceID: "device-c"},
	} {
		if err := database.AssignDeviceToOrg(item); err != nil {
			t.Fatal(err)
		}
	}

	if err := database.Migrate(); err != nil {
		t.Fatal(err)
	}
	groupOne, err := database.GetCompanyGroupByOrganization(orgOne.ID)
	if err != nil || groupOne == nil {
		t.Fatalf("org one company group: %v %+v", err, groupOne)
	}
	if groupOne.GUID != legacyGroup.GUID {
		t.Fatalf("org one group guid = %s, want reused %s", groupOne.GUID, legacyGroup.GUID)
	}
	if groupOne.Slug != "org-one" || groupOne.SeatLimit != 2 || groupOne.Name != "Org One" {
		t.Fatalf("org one company group = %+v", groupOne)
	}
	linked, _ := database.GetDeviceGroup(groupOne.GUID)
	if linked == nil || linked.SourceType != "company" {
		t.Fatalf("reused device group = %+v", linked)
	}
	if names := mustCompanyDevices(t, database, groupOne.GUID); len(names) != 2 {
		t.Fatalf("org one company devices = %v, want 2", names)
	}
	groupTwo, err := database.GetCompanyGroupByOrganization(orgTwo.ID)
	if err != nil || groupTwo == nil {
		t.Fatalf("org two company group: %v %+v", err, groupTwo)
	}
	if groupTwo.GUID == legacyGroup.GUID || groupTwo.Slug != "org-two" || groupTwo.SeatLimit != 0 {
		t.Fatalf("org two company group = %+v", groupTwo)
	}
	if names := mustCompanyDevices(t, database, groupTwo.GUID); len(names) != 1 || names[0] != "device-c" {
		t.Fatalf("org two company devices = %v", names)
	}

	// The migration is recorded once and a rerun does not duplicate groups.
	if err := database.Migrate(); err != nil {
		t.Fatal(err)
	}
	groups, err := database.ListCompanyGroups()
	if err != nil || len(groups) != 2 {
		t.Fatalf("company groups after rerun = %d err=%v, want 2", len(groups), err)
	}
	var status, details string
	if err := database.db.QueryRow(`SELECT status, details FROM betterdesk_migrations WHERE name = ?`, NextCompanyGroupsMigration).Scan(&status, &details); err != nil {
		t.Fatal(err)
	}
	if status != "complete" || details == "" {
		t.Fatalf("migration ledger = status %q details %q", status, details)
	}
}

func mustCompanyDevices(t *testing.T, store CompanyGroupStore, guid string) []string {
	t.Helper()
	devices, err := store.ListCompanyGroupDevices(guid)
	if err != nil {
		t.Fatal(err)
	}
	return devices
}

func TestCompanyGroupsPostgresLifecycle(t *testing.T) {
	dsn := os.Getenv("BETTERDESK_TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("BETTERDESK_TEST_POSTGRES_DSN is not set")
	}
	database, err := OpenPostgres(dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	if err := database.Migrate(); err != nil {
		t.Fatal(err)
	}
	slug := fmt.Sprintf("pgcg-%d", time.Now().UnixNano())
	group := &CompanyGroup{Slug: slug, Name: "PG Company", SeatLimit: 1}
	tokenHash := HashCompanyGroupToken("pg-token-" + slug)
	if err := database.CreateCompanyGroup(group, tokenHash); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.DeleteCompanyGroup(group.GUID) })

	if found, err := database.GetCompanyGroupByTokenHash(tokenHash); err != nil || found == nil || found.GUID != group.GUID {
		t.Fatalf("token lookup: %v %+v", err, found)
	}
	if added, over, err := database.ReserveCompanyGroupDevice(group.GUID, "pg-device-1"); err != nil || !added || over {
		t.Fatalf("reserve 1 = %v %v %v", added, over, err)
	}
	if added, over, err := database.ReserveCompanyGroupDevice(group.GUID, "pg-device-2"); err != nil || added || !over {
		t.Fatalf("reserve 2 = %v %v %v", added, over, err)
	}
	if err := database.AddCompanyGroupDevice(group.GUID, "pg-device-2"); err != nil {
		t.Fatal(err)
	}
	if count, err := database.CountCompanyGroupDevices(group.GUID); err != nil || count != 2 {
		t.Fatalf("count = %d err=%v", count, err)
	}
	if err := database.SetCompanyGroupToken(group.GUID, ""); err != nil {
		t.Fatal(err)
	}
	if found, _ := database.GetCompanyGroupByTokenHash(tokenHash); found != nil {
		t.Fatal("revoked token still resolves")
	}
}
