package db

import (
	"fmt"
	"strings"
)

const (
	StrategyTargetPeer        = "peer"
	StrategyTargetUser        = "user"
	StrategyTargetDeviceGroup = "device_group"
)

// StrategyAssignmentSummary counts direct Pro-style strategy assignments.
type StrategyAssignmentSummary struct {
	PeerCount        int      `json:"peer_count"`
	UserCount        int      `json:"user_count"`
	DeviceGroupCount int      `json:"device_group_count"`
	Peers            []string `json:"peers,omitempty"`
	Users            []string `json:"users,omitempty"`
	Groups           []string `json:"groups,omitempty"`
}

// StrategyAssignmentDisplayRefs is the assignment summary resolved to the
// identifiers the console renders: peer IDs, usernames and device-group GUIDs.
// The embedded summary keeps the raw assignment keys, so a caller that needs
// them does not have to query a second time.
type StrategyAssignmentDisplayRefs struct {
	StrategyAssignmentSummary
	PeerIDs    []string `json:"peer_ids"`
	UserNames  []string `json:"user_names"`
	GroupGUIDs []string `json:"group_guids"`
}

// ProDeviceRef is the minimal device record for RustDesk Pro admin scripts.
type ProDeviceRef struct {
	ID   string `json:"id"`
	GUID string `json:"guid"`
}

// sqliteInClause builds the "?,?,?" placeholder list and the matching argument
// slice for a SQLite IN predicate.
func sqliteInClause(values []string) (string, []any) {
	placeholders := make([]string, len(values))
	args := make([]any, len(values))
	for i, value := range values {
		placeholders[i] = "?"
		args[i] = value
	}
	return strings.Join(placeholders, ","), args
}

// postgresInClause builds the "$1,$2,..." placeholder list and the matching
// argument slice for a PostgreSQL IN predicate starting at parameter number
// start.
func postgresInClause(values []string, start int) (string, []any) {
	placeholders := make([]string, len(values))
	args := make([]any, len(values))
	for i, value := range values {
		placeholders[i] = fmt.Sprintf("$%d", start+i)
		args[i] = value
	}
	return strings.Join(placeholders, ","), args
}

func normalizeStrategyTargetType(t string) string {
	switch strings.ToLower(strings.TrimSpace(t)) {
	case StrategyTargetPeer, "peers", "device", "devices":
		return StrategyTargetPeer
	case StrategyTargetUser, "users":
		return StrategyTargetUser
	case StrategyTargetDeviceGroup, "group", "groups", "device_groups":
		return StrategyTargetDeviceGroup
	default:
		return ""
	}
}

func isUUIDLike(s string) bool {
	s = strings.TrimSpace(s)
	return len(s) == 36 && strings.Count(s, "-") == 4
}
