package db

import (
	"testing"
	"time"
)

func TestAuthTokenStoreSingleUse(t *testing.T) {
	database, err := OpenSQLite(t.TempDir() + "/tokens.db")
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	if err := database.Migrate(); err != nil {
		t.Fatal(err)
	}
	store := AuthTokenStore(database)

	now := time.Now()
	record := &AuthToken{
		TokenHash: "hash-one",
		Purpose:   AuthTokenPurposePasswordReset,
		Username:  "alice",
		Email:     "alice@example.com",
		CreatedAt: now,
		ExpiresAt: now.Add(time.Hour),
	}
	if err := store.CreateAuthToken(record); err != nil {
		t.Fatalf("create: %v", err)
	}
	if record.ID == 0 {
		t.Fatal("create did not set the id")
	}

	loaded, err := store.GetAuthToken("hash-one", AuthTokenPurposePasswordReset)
	if err != nil || loaded == nil {
		t.Fatalf("get = %#v, err = %v", loaded, err)
	}
	if loaded.Username != "alice" || !loaded.ValidAt(now) {
		t.Fatalf("loaded = %#v", loaded)
	}
	if other, _ := store.GetAuthToken("hash-one", AuthTokenPurposeInvite); other != nil {
		t.Fatal("token leaked across purposes")
	}

	claimed, err := store.MarkAuthTokenUsed(record.ID, now)
	if err != nil || !claimed {
		t.Fatalf("first claim = %v, err = %v", claimed, err)
	}
	claimed, err = store.MarkAuthTokenUsed(record.ID, now)
	if err != nil || claimed {
		t.Fatalf("second claim = %v, err = %v", claimed, err)
	}
	loaded, _ = store.GetAuthToken("hash-one", AuthTokenPurposePasswordReset)
	if loaded.ValidAt(time.Now()) {
		t.Fatal("used token still reports as valid")
	}

	expired := &AuthToken{
		TokenHash: "hash-two",
		Purpose:   AuthTokenPurposeInvite,
		Username:  "bob",
		CreatedAt: now,
		ExpiresAt: now.Add(-time.Minute),
	}
	if err := store.CreateAuthToken(expired); err != nil {
		t.Fatalf("create expired: %v", err)
	}
	if got, _ := store.GetAuthToken("hash-two", AuthTokenPurposeInvite); got.ValidAt(time.Now()) {
		t.Fatal("expired token reports as valid")
	}

	pending := &AuthToken{
		TokenHash: "hash-three",
		Purpose:   AuthTokenPurposePasswordReset,
		Username:  "alice",
		CreatedAt: now,
		ExpiresAt: now.Add(time.Hour),
	}
	if err := store.CreateAuthToken(pending); err != nil {
		t.Fatalf("create pending: %v", err)
	}
	if err := store.DeleteAuthTokensForUsername("alice", AuthTokenPurposePasswordReset); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if got, _ := store.GetAuthToken("hash-three", AuthTokenPurposePasswordReset); got != nil {
		t.Fatal("pending token survived DeleteAuthTokensForUsername")
	}
	if got, _ := store.GetAuthToken("hash-one", AuthTokenPurposePasswordReset); got == nil {
		t.Fatal("used token should remain for audit")
	}
}
