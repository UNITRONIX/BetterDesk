package signal

import (
	"bytes"
	"strings"

	"github.com/unitronix/betterdesk-server/db"
)

// peerUUIDFromDB converts the UUID string stored in the peers table into the
// bytes compared with RegisterPk. Enrollment used to persist Base64 text while
// RegisterPk sends the raw machine uid; both now reduce to the same identity
// (#213, #484).
func peerUUIDFromDB(stored string) []byte {
	return db.PeerUUIDIdentity(strings.TrimSpace(stored))
}

func peerUUIDEqual(a, b []byte) bool {
	return bytes.Equal(normalizePeerUUIDBytes(a), normalizePeerUUIDBytes(b))
}

func normalizePeerUUIDBytes(raw []byte) []byte {
	return db.CanonicalPeerUUIDBytes(raw)
}
