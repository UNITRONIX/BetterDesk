package api

import (
	"log"

	"github.com/unitronix/betterdesk-server/auth"
)

// fillDirectoryProfile stores an IdP or LDAP name and email on the local user.
// Only empty profile fields are written, so a name edited in the panel stays.
// A database error is logged and does not fail the sign-in.
func (s *Server) fillDirectoryProfile(userID int64, given, family, display, email string) {
	if s == nil || s.db == nil || userID <= 0 {
		return
	}
	first, last := auth.ProfileName(given, family, display)
	email = auth.SanitizeProfileEmail(email)
	if err := s.db.FillUserIdentityIfEmpty(userID, first, last, email); err != nil {
		log.Printf("[auth] failed to store directory profile for user %d: %v", userID, err)
	}
}
