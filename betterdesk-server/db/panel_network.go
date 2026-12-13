package db

// Panel network checks and DataGuard policies. The Go server owns these tables
// when BACKEND_PANEL_NETWORK / BACKEND_PANEL_DATAGUARD are "go". The Node
// monitor still performs the probes; it records results through this store.

// PanelNetworkTarget is one monitored host or URL.
type PanelNetworkTarget struct {
	ID          int64    `json:"id"`
	Name        string   `json:"name"`
	Host        string   `json:"host"`
	Port        *int     `json:"port"`
	URL         *string  `json:"url"`
	CheckType   string   `json:"check_type"`
	TimeoutMs   int      `json:"timeout_ms"`
	IntervalMs  int      `json:"interval_ms"`
	Enabled     bool     `json:"enabled"`
	LastStatus  *string  `json:"last_status"`
	LastCheckAt *string  `json:"last_check_at"`
	LastRttMs   *float64 `json:"last_rtt_ms"`
	CreatedAt   string   `json:"created_at"`
	UpdatedAt   string   `json:"updated_at"`
}

// PanelNetworkCheck is one probe result.
type PanelNetworkCheck struct {
	ID         int64    `json:"id"`
	TargetID   int64    `json:"target_id"`
	Status     string   `json:"status"`
	RttMs      *float64 `json:"rtt_ms"`
	StatusCode *int     `json:"status_code"`
	ErrorMsg   *string  `json:"error_msg"`
	CheckedAt  string   `json:"checked_at"`
}

// PanelNetworkTargetFilter narrows the target list.
type PanelNetworkTargetFilter struct {
	Enabled   *bool
	CheckType string
}

// PanelNetworkStore is the console owner for monitoring targets and history.
type PanelNetworkStore interface {
	ListPanelNetworkTargets(PanelNetworkTargetFilter) ([]*PanelNetworkTarget, error)
	GetPanelNetworkTarget(id int64) (*PanelNetworkTarget, error)
	CreatePanelNetworkTarget(*PanelNetworkTarget) error
	UpdatePanelNetworkTarget(*PanelNetworkTarget) error
	DeletePanelNetworkTarget(id int64) (bool, error)
	ListPanelNetworkChecks(targetID int64, from, to string, limit int) ([]*PanelNetworkCheck, error)
	RecordPanelNetworkCheck(targetID int64, check *PanelNetworkCheck, checkedAt string) error
}

// PanelDlpPolicy is a DataGuard policy.
type PanelDlpPolicy struct {
	ID          int64  `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	PolicyType  string `json:"policy_type"`
	Action      string `json:"action"`
	Scope       string `json:"scope"`
	Enabled     bool   `json:"enabled"`
	Rules       string `json:"rules"`
	CreatedAt   string `json:"created_at"`
	UpdatedAt   string `json:"updated_at"`
}

// PanelDlpEvent is one agent-reported DataGuard event.
type PanelDlpEvent struct {
	ID          int64  `json:"id"`
	DeviceID    string `json:"device_id"`
	EventSource string `json:"event_source"`
	EventType   string `json:"event_type"`
	PolicyID    *int64 `json:"policy_id"`
	PolicyName  string `json:"policy_name"`
	Action      string `json:"action"`
	Details     string `json:"details"`
	CreatedAt   string `json:"created_at"`
}

// PanelDlpEventFilter narrows event history.
type PanelDlpEventFilter struct {
	DeviceID    string
	EventSource string
	EventType   string
	From        string
	To          string
	Limit       int
}

// PanelDlpStats is the aggregate shown on the DataGuard page.
type PanelDlpStats struct {
	Total      int64 `json:"total"`
	Blocked    int64 `json:"blocked"`
	Logged     int64 `json:"logged"`
	USBEvents  int64 `json:"usb_events"`
	FileEvents int64 `json:"file_events"`
}

var (
	_ PanelNetworkStore   = (*SQLiteDB)(nil)
	_ PanelDataGuardStore = (*SQLiteDB)(nil)
	_ PanelNetworkStore   = (*PostgresDB)(nil)
	_ PanelDataGuardStore = (*PostgresDB)(nil)
)

// PanelDataGuardStore is the console owner for DLP policies and events.
type PanelDataGuardStore interface {
	ListPanelDlpPolicies() ([]*PanelDlpPolicy, error)
	GetPanelDlpPolicy(id int64) (*PanelDlpPolicy, error)
	CreatePanelDlpPolicy(*PanelDlpPolicy) error
	UpdatePanelDlpPolicy(*PanelDlpPolicy) error
	DeletePanelDlpPolicy(id int64) (bool, error)
	InsertPanelDlpEvent(*PanelDlpEvent) error
	ListPanelDlpEvents(PanelDlpEventFilter) ([]*PanelDlpEvent, error)
	PanelDlpEventStats() (*PanelDlpStats, error)
}
