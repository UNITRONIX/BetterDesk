package db

import (
	"crypto/sha256"
	"encoding/hex"
	"path/filepath"
	"testing"
)

func testKeyHash(key string) string {
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:])
}

func TestSQLiteRotateConsoleBridgeAPIKey(t *testing.T) {
	database, err := OpenSQLite(filepath.Join(t.TempDir(), "rotation.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	if err := database.Migrate(); err != nil {
		t.Fatal(err)
	}

	oldKey := "old-console-bridge-key"
	newKey := "new-console-bridge-key"
	oldHash := testKeyHash(oldKey)
	newHash := testKeyHash(newKey)
	if err := database.CreateAPIKey(&APIKey{
		KeyHash: oldHash, KeyPrefix: oldKey[:8], Name: "console-bridge", Role: "admin",
	}); err != nil {
		t.Fatal(err)
	}
	if err := database.SetConfig("api_key", oldKey); err != nil {
		t.Fatal(err)
	}

	rotated, err := database.RotateConsoleBridgeAPIKey(oldHash, newHash, newKey[:8], newKey)
	if err != nil {
		t.Fatal(err)
	}
	if !rotated {
		t.Fatal("expected rotation to succeed")
	}
	if row, _ := database.GetAPIKeyByHash(oldHash); row != nil {
		t.Fatalf("old key still active: %+v", row)
	}
	if row, _ := database.GetAPIKeyByHash(newHash); row == nil || row.Name != "console-bridge" || row.Role != "admin" {
		t.Fatalf("new key row = %+v", row)
	}
	if stored, _ := database.GetConfig("api_key"); stored != newKey {
		t.Fatalf("api_key config = %q, want new key", stored)
	}
	if marker, _ := database.GetConfig(ConsoleBridgeKeyRotatedKey); marker != "1" {
		t.Fatalf("rotation marker = %q, want 1", marker)
	}

	again, err := database.RotateConsoleBridgeAPIKey(newHash, testKeyHash("third"), "third-ke", "third-key")
	if err != nil {
		t.Fatal(err)
	}
	if again {
		t.Fatal("second rotation should be rejected by the one-time marker")
	}
}

func TestSQLiteRotateRejectsNonConsoleBridgeKey(t *testing.T) {
	database, err := OpenSQLite(filepath.Join(t.TempDir(), "rotation-other.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	if err := database.Migrate(); err != nil {
		t.Fatal(err)
	}

	oldKey := "integration-key"
	oldHash := testKeyHash(oldKey)
	if err := database.CreateAPIKey(&APIKey{
		KeyHash: oldHash, KeyPrefix: oldKey[:8], Name: "integration", Role: "admin",
	}); err != nil {
		t.Fatal(err)
	}
	rotated, err := database.RotateConsoleBridgeAPIKey(oldHash, testKeyHash("new"), "new-key-", "new-key-value")
	if err != nil {
		t.Fatal(err)
	}
	if rotated {
		t.Fatal("non console-bridge key must not be rotated")
	}
}
