package db

import "time"

// Auth token purposes. A token is a single-use, hashed secret delivered out of
// band (email link or console copy) and consumed exactly once.
const (
	AuthTokenPurposePasswordReset = "password_reset"
	AuthTokenPurposeInvite        = "invite"
)

// AuthToken is a pending one-time credential. Only the SHA-256 hash of the
// token value is stored; the plaintext exists only in the delivered link.
//
// Username is set for password resets (existing account). Invites are created
// before the account exists, so they carry the requested Role and Email and
// bind the username when the invitation is accepted.
type AuthToken struct {
	ID        int64
	TokenHash string
	Purpose   string
	Username  string
	Email     string
	Role      string
	Metadata  string
	CreatedBy string
	CreatedAt time.Time
	ExpiresAt time.Time
	UsedAt    *time.Time
}

// ValidAt reports whether the token is still usable at now.
func (t *AuthToken) ValidAt(now time.Time) bool {
	return t != nil && t.UsedAt == nil && now.Before(t.ExpiresAt)
}

// AuthTokenStore persists the one-time tokens backing password reset and
// invitations. Like ServerSettingsStore it is optional; engines that do not
// implement it hide the identity features.
type AuthTokenStore interface {
	CreateAuthToken(t *AuthToken) error
	// GetAuthToken returns a token by hash and purpose, used or not.
	GetAuthToken(tokenHash, purpose string) (*AuthToken, error)
	// MarkAuthTokenUsed atomically claims a token. It reports false when the
	// token was already used (or vanished), so callers can rely on single-use
	// semantics without a lock.
	MarkAuthTokenUsed(id int64, usedAt time.Time) (bool, error)
	// DeleteAuthTokensForUsername drops pending tokens of one purpose for an
	// account, so a new link invalidates the previous one.
	DeleteAuthTokensForUsername(username, purpose string) error
}
