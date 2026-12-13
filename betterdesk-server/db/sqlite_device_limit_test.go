package db

import (
	"errors"
	"fmt"
	"testing"
)

func TestEnforceSQLiteNewPeerLimit(t *testing.T) {
	t.Setenv(sqliteMaxActiveDevicesEnv, "50")
	database := newTestDB(t)

	for i := 0; i < 50; i++ {
		if err := database.UpsertPeer(&Peer{ID: fmt.Sprintf("LIMIT%02d", i)}); err != nil {
			t.Fatalf("insert peer %d: %v", i, err)
		}
	}

	if err := EnforceSQLiteNewPeerLimit(database, "LIMIT50"); !errors.Is(err, ErrSQLiteDeviceLimit) {
		t.Fatalf("new peer error = %v, want %v", err, ErrSQLiteDeviceLimit)
	}
	if err := EnforceSQLiteNewPeerLimit(database, "LIMIT00"); err != nil {
		t.Fatalf("existing peer should be allowed: %v", err)
	}
}

func TestEnforceSQLiteNewPeerLimitIgnoresSoftDeletedCount(t *testing.T) {
	t.Setenv(sqliteMaxActiveDevicesEnv, "1")
	database := newTestDB(t)

	if err := database.UpsertPeer(&Peer{ID: "DELETED1"}); err != nil {
		t.Fatal(err)
	}
	if err := database.DeletePeer("DELETED1"); err != nil {
		t.Fatal(err)
	}
	if err := EnforceSQLiteNewPeerLimit(database, "NEWPEER1"); err != nil {
		t.Fatalf("soft-deleted peer should not count as active: %v", err)
	}
}

func TestEnforceSQLiteNewPeerLimitSkipsNonSQLite(t *testing.T) {
	var database Database = nonSQLiteTestDatabase{}
	if err := EnforceSQLiteNewPeerLimit(database, "NEWPEER1"); err != nil {
		t.Fatalf("non-SQLite database should not be limited: %v", err)
	}
}

type nonSQLiteTestDatabase struct {
	Database
}

func TestSQLiteMaxActiveDevices(t *testing.T) {
	tests := []struct {
		name  string
		value string
		want  int
	}{
		{name: "default", want: defaultSQLiteMaxDevices},
		{name: "custom", value: "12", want: 12},
		{name: "minimum", value: "0", want: 1},
		{name: "invalid", value: "invalid", want: defaultSQLiteMaxDevices},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv(sqliteMaxActiveDevicesEnv, tt.value)
			if got := SQLiteMaxActiveDevices(); got != tt.want {
				t.Fatalf("SQLiteMaxActiveDevices() = %d, want %d", got, tt.want)
			}
		})
	}
}
