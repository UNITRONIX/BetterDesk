package db

import (
	"bytes"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"log"
	"strings"
)

// CanonicalPeerUUIDBytes reduces one machine identity to the bytes RegisterPk
// compares. HTTP enrollment stores encode64(get_uuid()) while the signal path
// stores the raw machine uid, so a dashed UUID, its hex, and its Base64 are the
// same device. A different uid stays different (#484, #213).
func CanonicalPeerUUIDBytes(raw []byte) []byte {
	if len(raw) == 0 {
		return nil
	}
	return canonicalPeerUUIDBytes(raw, 0)
}

func canonicalPeerUUIDBytes(raw []byte, depth int) []byte {
	if len(raw) == 0 || depth > 4 {
		return nil
	}
	if isDashedUUID(raw) {
		return bytes.ToLower(raw)
	}
	// 16-byte wire form. Do not hex-decode it: some tests and legacy rows use
	// 16 opaque bytes that happen to be printable.
	if len(raw) == 16 {
		return raw
	}
	if isHexBytes(raw) {
		decoded, err := hex.DecodeString(string(raw))
		if err == nil && len(decoded) > 0 && len(decoded) < len(raw) {
			return canonicalPeerUUIDBytes(decoded, depth+1)
		}
	}
	if decoded, ok := decodeMachineUIDBase64(raw); ok {
		return canonicalPeerUUIDBytes(decoded, depth+1)
	}
	return raw
}

// PeerUUIDIdentity is the comparable form of a peers.uuid column value.
func PeerUUIDIdentity(stored string) []byte {
	stored = strings.TrimSpace(stored)
	if stored == "" {
		return nil
	}
	if isHexString(stored) {
		decoded, err := hex.DecodeString(stored)
		if err == nil && len(decoded) > 0 {
			return CanonicalPeerUUIDBytes(decoded)
		}
	}
	return CanonicalPeerUUIDBytes([]byte(stored))
}

// SameDeviceUUID reports whether two enrollment or peer UUID strings name the
// same machine. Empty values match only each other.
func SameDeviceUUID(stored, incoming string) bool {
	stored = strings.TrimSpace(stored)
	incoming = strings.TrimSpace(incoming)
	if stored == "" || incoming == "" {
		return stored == incoming
	}
	if stored == incoming {
		return true
	}
	a := PeerUUIDIdentity(stored)
	b := PeerUUIDIdentity(incoming)
	return len(a) > 0 && bytes.Equal(a, b)
}

// NormalizeStoredPeerUUID returns the hex form the signal path already writes
// when stored is Base64 or dashed text of a machine uid. Opaque values and
// values that are already that hex form are returned unchanged.
func NormalizeStoredPeerUUID(stored string) string {
	stored = strings.TrimSpace(stored)
	if stored == "" || !shouldRewriteStoredUUID(stored) {
		return stored
	}
	identity := PeerUUIDIdentity(stored)
	if len(identity) == 0 {
		return stored
	}
	return hex.EncodeToString(identity)
}

func shouldRewriteStoredUUID(stored string) bool {
	raw := []byte(stored)
	if isDashedUUID(raw) {
		return true
	}
	// Hex is already the signal storage form (16-byte uuid, machine-id, or
	// hex of a dashed uid). Rewriting it would change rows RegisterPk accepts.
	if isHexString(stored) {
		return false
	}
	decoded, ok := decodeMachineUIDBase64(raw)
	return ok && (isDashedUUID(decoded) || isMachineID(decoded))
}

func decodeMachineUIDBase64(raw []byte) ([]byte, bool) {
	if len(raw) == 0 || isHexBytes(raw) || isDashedUUID(raw) {
		return nil, false
	}
	for _, encoding := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding} {
		decoded, err := encoding.DecodeString(string(raw))
		if err != nil || len(decoded) == 0 || len(decoded) >= len(raw) {
			continue
		}
		if isDashedUUID(decoded) || isMachineID(decoded) {
			return decoded, true
		}
	}
	return nil, false
}

func isDashedUUID(raw []byte) bool {
	if len(raw) != 36 {
		return false
	}
	for i, c := range raw {
		switch i {
		case 8, 13, 18, 23:
			if c != '-' {
				return false
			}
		default:
			if !isHexDigit(c) {
				return false
			}
		}
	}
	return true
}

func isMachineID(raw []byte) bool {
	return len(raw) == 32 && isHexBytes(raw)
}

func isHexString(s string) bool {
	return isHexBytes([]byte(s))
}

func isHexBytes(raw []byte) bool {
	if len(raw) == 0 || len(raw)%2 != 0 {
		return false
	}
	for _, c := range raw {
		if !isHexDigit(c) {
			return false
		}
	}
	return true
}

func isHexDigit(c byte) bool {
	return (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
}

func (s *SQLiteDB) migratePeerUUIDEncodings() error {
	rows, err := s.db.Query(`SELECT id, uuid FROM peers WHERE uuid IS NOT NULL AND uuid != ''`)
	if err != nil {
		return fmt.Errorf("db: list peer uuids: %w", err)
	}
	pending, err := collectPeerUUIDs(rows)
	rows.Close()
	if err != nil {
		return err
	}
	return applyPeerUUIDEncodings(pending, func(id, uuid, next string) error {
		_, err := s.db.Exec(`UPDATE peers SET uuid = ? WHERE id = ? AND uuid = ?`, next, id, uuid)
		return err
	})
}

func (pg *PostgresDB) migratePeerUUIDEncodings() error {
	rows, err := pg.pool.Query(pg.ctx, `SELECT id, uuid FROM peers WHERE uuid <> ''`)
	if err != nil {
		return fmt.Errorf("db: list peer uuids: %w", err)
	}
	pending, err := collectPeerUUIDs(rows)
	rows.Close()
	if err != nil {
		return err
	}
	return applyPeerUUIDEncodings(pending, func(id, uuid, next string) error {
		_, err := pg.pool.Exec(pg.ctx, `UPDATE peers SET uuid = $1 WHERE id = $2 AND uuid = $3`, next, id, uuid)
		return err
	})
}

type peerUUIDRow struct {
	id   string
	uuid string
}

func collectPeerUUIDs(rows interface {
	Next() bool
	Scan(dest ...any) error
	Err() error
}) ([]peerUUIDRow, error) {
	var pending []peerUUIDRow
	for rows.Next() {
		var item peerUUIDRow
		if err := rows.Scan(&item.id, &item.uuid); err != nil {
			return nil, fmt.Errorf("db: scan peer uuid: %w", err)
		}
		pending = append(pending, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("db: list peer uuids: %w", err)
	}
	return pending, nil
}

func applyPeerUUIDEncodings(pending []peerUUIDRow, update func(id, uuid, next string) error) error {
	rewritten := 0
	for _, item := range pending {
		next := NormalizeStoredPeerUUID(item.uuid)
		if next == "" || next == item.uuid {
			continue
		}
		if err := update(item.id, item.uuid, next); err != nil {
			return fmt.Errorf("db: normalize peer uuid %s: %w", item.id, err)
		}
		rewritten++
	}
	if rewritten > 0 {
		log.Printf("[db] normalized %d peer UUID encodings", rewritten)
	}
	return nil
}
