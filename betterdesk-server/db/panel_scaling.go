package db

import (
	"errors"
	"time"
)

var (
	ErrScalingRelayAddressExists = errors.New("db: a relay with this address already exists")
	ErrScalingRelayNotFound      = errors.New("db: relay not found")
	ErrScalingRuleNotFound       = errors.New("db: assignment rule not found")
)

// ScalingRelayNode is an operator-maintained relay inventory entry.
type ScalingRelayNode struct {
	ID               string    `json:"id"`
	Name             string    `json:"name"`
	Address          string    `json:"address"`
	Location         string    `json:"location"`
	MaxSessions      int       `json:"max_sessions"`
	MaxBandwidthMbps int       `json:"max_bandwidth_mbps"`
	ConnectedDevices int       `json:"connected_devices"`
	ActiveSessions   int       `json:"active_sessions"`
	BandwidthMbps    float64   `json:"bandwidth_mbps"`
	CPU              float64   `json:"cpu"`
	Memory           float64   `json:"memory"`
	Status           string    `json:"status"`
	CreatedAt        time.Time `json:"created_at"`
	UpdatedAt        time.Time `json:"updated_at"`
}

// ScalingAssignmentRule maps a device match to a relay target.
type ScalingAssignmentRule struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	MatchType   string    `json:"match_type"`
	MatchValue  string    `json:"match_value"`
	TargetRelay string    `json:"target_relay"`
	Fallback    string    `json:"fallback"`
	Priority    int       `json:"priority"`
	Enabled     bool      `json:"enabled"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// ScalingStore persists the Scaling console's relay inventory and rules.
type ScalingStore interface {
	ListScalingRelays() ([]*ScalingRelayNode, error)
	GetScalingRelay(id string) (*ScalingRelayNode, error)
	CreateScalingRelay(n *ScalingRelayNode) error
	UpdateScalingRelay(n *ScalingRelayNode) error
	DeleteScalingRelay(id string) (bool, error)
	CountScalingRelays() (int, error)

	ListScalingRules() ([]*ScalingAssignmentRule, error)
	GetScalingRule(id string) (*ScalingAssignmentRule, error)
	CreateScalingRule(r *ScalingAssignmentRule) error
	UpdateScalingRule(r *ScalingAssignmentRule) error
	DeleteScalingRule(id string) (bool, error)
	CountScalingRules() (int, error)
}
