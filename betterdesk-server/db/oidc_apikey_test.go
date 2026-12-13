package db

import (
	"errors"
	"fmt"
	"os"
	"testing"
	"time"
)

// uniqueBindingToken keeps PG runs isolated from rows left by earlier runs.
func uniqueBindingToken() string {
	return fmt.Sprintf("%d", time.Now().UnixNano())
}

func exerciseUserOIDCBinding(t *testing.T, database Database) {
	t.Helper()
	token := uniqueBindingToken()
	issuer := "https://idp.example/" + token
	otherIssuer := "https://other.example/" + token
	subject := "sub-" + token

	u1 := &User{Username: "oidc-a-" + token, PasswordHash: "x", Role: "viewer"}
	u2 := &User{Username: "oidc-b-" + token, PasswordHash: "x", Role: "viewer"}
	if err := database.CreateUser(u1); err != nil {
		t.Fatalf("CreateUser u1: %v", err)
	}
	if err := database.CreateUser(u2); err != nil {
		t.Fatalf("CreateUser u2: %v", err)
	}
	t.Cleanup(func() {
		_ = database.DeleteUser(u1.ID)
		_ = database.DeleteUser(u2.ID)
	})

	if err := database.BindUserOIDC(u1.ID, issuer, subject); err != nil {
		t.Fatalf("BindUserOIDC: %v", err)
	}

	bound, err := database.GetUserByOIDCSubject(issuer, subject)
	if err != nil {
		t.Fatalf("GetUserByOIDCSubject: %v", err)
	}
	if bound == nil || bound.ID != u1.ID {
		t.Fatalf("GetUserByOIDCSubject = %+v, want user %d", bound, u1.ID)
	}
	if bound.OIDCIssuer != issuer || bound.OIDCSubject != subject {
		t.Fatalf("binding not persisted: issuer=%q subject=%q", bound.OIDCIssuer, bound.OIDCSubject)
	}
	if bound.AuthProvider != AuthProviderOIDC {
		t.Fatalf("AuthProvider = %q, want oidc", bound.AuthProvider)
	}

	// Same subject under a different issuer is a distinct identity.
	other, err := database.GetUserByOIDCSubject(otherIssuer, subject)
	if err != nil {
		t.Fatalf("GetUserByOIDCSubject other issuer: %v", err)
	}
	if other != nil {
		t.Fatalf("identity leaked across issuers: %+v", other)
	}

	// A second account must not claim the same identity.
	if err := database.BindUserOIDC(u2.ID, issuer, subject); !errors.Is(err, ErrUsernameTaken) {
		t.Fatalf("duplicate bind err = %v, want ErrUsernameTaken", err)
	}

	// Rebinding the same user is idempotent.
	if err := database.BindUserOIDC(u1.ID, issuer, subject); err != nil {
		t.Fatalf("rebind same identity: %v", err)
	}

	// Empty subject never matches.
	none, err := database.GetUserByOIDCSubject(issuer, "")
	if err != nil || none != nil {
		t.Fatalf("empty subject lookup = %+v, %v; want nil, nil", none, err)
	}
}

func exerciseAPIKeyPeerBinding(t *testing.T, database Database) {
	t.Helper()
	token := uniqueBindingToken()
	peer1 := "peer-1-" + token
	peer2 := "peer-2-" + token
	peer3 := "peer-3-" + token

	a := &APIKey{KeyHash: "hash-a-" + token, KeyPrefix: "aaaa", Name: "peer-a", Role: "viewer", PeerID: peer1}
	if err := database.CreateAPIKey(a); err != nil {
		t.Fatalf("CreateAPIKey a: %v", err)
	}
	t.Cleanup(func() { _ = database.DeleteAPIKey(a.ID) })

	// A peer can only have one bound key.
	dup := &APIKey{KeyHash: "hash-b-" + token, KeyPrefix: "bbbb", Name: "dup", Role: "viewer", PeerID: peer1}
	if err := database.CreateAPIKey(dup); !errors.Is(err, ErrPeerIDAlreadyBound) {
		t.Fatalf("duplicate peer create err = %v, want ErrPeerIDAlreadyBound", err)
	}

	got, err := database.GetAPIKeyByPeerID(peer1)
	if err != nil {
		t.Fatalf("GetAPIKeyByPeerID: %v", err)
	}
	if got == nil || got.ID != a.ID || got.PeerID != peer1 {
		t.Fatalf("GetAPIKeyByPeerID = %+v, want key %d", got, a.ID)
	}

	// Unbound keys are invisible to the peer lookup and may be bound once.
	c := &APIKey{KeyHash: "hash-c-" + token, KeyPrefix: "cccc", Name: "free", Role: "viewer"}
	if err := database.CreateAPIKey(c); err != nil {
		t.Fatalf("CreateAPIKey c: %v", err)
	}
	t.Cleanup(func() { _ = database.DeleteAPIKey(c.ID) })
	none, err := database.GetAPIKeyByPeerID("")
	if err != nil || none != nil {
		t.Fatalf("empty peer lookup = %+v, %v; want nil, nil", none, err)
	}
	if err := database.BindAPIKeyPeer(c.ID, peer2); err != nil {
		t.Fatalf("BindAPIKeyPeer: %v", err)
	}
	if err := database.BindAPIKeyPeer(c.ID, peer2); err != nil {
		t.Fatalf("rebind same peer: %v", err)
	}
	if err := database.BindAPIKeyPeer(c.ID, peer3); !errors.Is(err, ErrPeerIDAlreadyBound) {
		t.Fatalf("rebind other peer err = %v, want ErrPeerIDAlreadyBound", err)
	}
	if err := database.BindAPIKeyPeer(a.ID, peer2); !errors.Is(err, ErrPeerIDAlreadyBound) {
		t.Fatalf("bind to taken peer err = %v, want ErrPeerIDAlreadyBound", err)
	}

	byHash, err := database.GetAPIKeyByHash("hash-c-" + token)
	if err != nil {
		t.Fatalf("GetAPIKeyByHash: %v", err)
	}
	if byHash == nil || byHash.PeerID != peer2 {
		t.Fatalf("GetAPIKeyByHash peer_id = %+v, want %s", byHash, peer2)
	}
}

func TestUserOIDCBinding(t *testing.T) {
	exerciseUserOIDCBinding(t, newTestDB(t))
}

func TestAPIKeyPeerBinding(t *testing.T) {
	exerciseAPIKeyPeerBinding(t, newTestDB(t))
}

func TestUserOIDCAndAPIKeyBindingPostgres(t *testing.T) {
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

	exerciseUserOIDCBinding(t, database)
	exerciseAPIKeyPeerBinding(t, database)
}
