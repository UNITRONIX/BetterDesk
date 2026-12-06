package db

// PanelActivitySummary is the aggregate record shown on the activity screen.
type PanelActivitySummary struct {
	ID              int64  `json:"id,omitempty"`
	DeviceID        string `json:"device_id"`
	IdleSeconds     int64  `json:"idle_seconds"`
	SessionCount    int64  `json:"session_count"`
	TotalActiveSecs int64  `json:"total_active_secs"`
	DetailCount     int64  `json:"detail_count,omitempty"`
	ReportedAt      string `json:"reported_at"`
	ReceivedAt      string `json:"received_at"`
}

// PanelActivitySession is one captured application-usage interval.
type PanelActivitySession struct {
	ID           int64  `json:"id"`
	DeviceID     string `json:"device_id"`
	AppName      string `json:"app_name"`
	WindowTitle  string `json:"window_title"`
	Category     string `json:"category"`
	StartedAt    string `json:"started_at"`
	EndedAt      string `json:"ended_at"`
	DurationSecs int64  `json:"duration_secs"`
	CreatedAt    string `json:"created_at"`
}

// PanelActivityTopApp aggregates session duration for one application.
type PanelActivityTopApp struct {
	AppName      string `json:"app_name"`
	Category     string `json:"category"`
	TotalSecs    int64  `json:"total_secs"`
	SessionCount int64  `json:"session_count"`
}

// PanelActivityStore is the Go read surface for activity data uploaded by agents.
type PanelActivityStore interface {
	ListPanelActivitySummaries(from, to string) ([]*PanelActivitySummary, error)
	ListPanelActivitySessions(deviceID, from, to string, limit int) ([]*PanelActivitySession, error)
	ListPanelActivityDeviceSummaries(deviceID, from, to string) ([]*PanelActivitySummary, error)
	ListPanelActivityTopApps(deviceID, from, to string, limit int) ([]*PanelActivityTopApp, error)
}

// PanelAlertRule is an alert rule configured in the console.
type PanelAlertRule struct {
	ID             int64   `json:"id"`
	Name           string  `json:"name"`
	Description    string  `json:"description"`
	Enabled        bool    `json:"enabled"`
	ConditionType  string  `json:"condition_type"`
	ConditionOp    string  `json:"condition_op"`
	ConditionValue float64 `json:"condition_value"`
	Severity       string  `json:"severity"`
	ScopeDeviceID  *string `json:"scope_device_id"`
	CooldownSecs   int64   `json:"cooldown_secs"`
	NotifyEmails   string  `json:"notify_emails"`
	CreatedBy      *string `json:"created_by"`
	CreatedAt      string  `json:"created_at"`
	UpdatedAt      string  `json:"updated_at"`
}

// PanelAlertHistory is one rule evaluation event.
type PanelAlertHistory struct {
	ID             int64   `json:"id"`
	RuleID         int64   `json:"rule_id"`
	RuleName       string  `json:"rule_name"`
	DeviceID       *string `json:"device_id"`
	Severity       string  `json:"severity"`
	Message        string  `json:"message"`
	TriggeredAt    string  `json:"triggered_at"`
	Acknowledged   bool    `json:"acknowledged"`
	AcknowledgedBy *string `json:"acknowledged_by"`
	AcknowledgedAt *string `json:"acknowledged_at"`
	CreatedAt      string  `json:"created_at"`
}

// PanelAlertFilter narrows alert history requests.
type PanelAlertFilter struct {
	DeviceID     string
	Severity     string
	Acknowledged *bool
	Limit        int
}

// PanelAlertRuleFilter narrows rule lists.
type PanelAlertRuleFilter struct {
	Enabled       *bool
	ConditionType string
}

// PanelRemoteCommand is a queued device command. The Go panel API exposes
// existing records only; command creation and agent delivery remain in Node.
type PanelRemoteCommand struct {
	ID          int64   `json:"id"`
	DeviceID    string  `json:"device_id"`
	CommandType string  `json:"command_type"`
	Payload     string  `json:"payload"`
	Status      string  `json:"status"`
	Result      *string `json:"result"`
	CreatedBy   string  `json:"created_by"`
	CreatedAt   string  `json:"created_at"`
	ExecutedAt  *string `json:"executed_at"`
	CompletedAt *string `json:"completed_at"`
}

// PanelRemoteCommandFilter narrows the command list.
type PanelRemoteCommandFilter struct {
	DeviceID string
	Status   string
	Limit    int
}

// PanelAlertRulePatch contains only fields that the console permits to change.
type PanelAlertRulePatch struct {
	Fields map[string]any
}

// PanelAutomationStore covers alert rules and the read/acknowledge history UI.
// Device command delivery/execution remains on its existing Node route.
type PanelAutomationStore interface {
	ListPanelAlertRules(PanelAlertRuleFilter) ([]*PanelAlertRule, error)
	GetPanelAlertRule(id int64) (*PanelAlertRule, error)
	CreatePanelAlertRule(*PanelAlertRule) error
	UpdatePanelAlertRule(id int64, patch PanelAlertRulePatch) error
	DeletePanelAlertRule(id int64) error
	ListPanelAlertHistory(PanelAlertFilter) ([]*PanelAlertHistory, error)
	AcknowledgePanelAlert(id int64, username string) (bool, error)
	ListPanelRemoteCommands(PanelRemoteCommandFilter) ([]*PanelRemoteCommand, error)
	GetPanelRemoteCommand(id int64) (*PanelRemoteCommand, error)
}

// PanelSavedReport stores a generated report snapshot.
type PanelSavedReport struct {
	ID         int64  `json:"id"`
	Title      string `json:"title"`
	ReportType string `json:"report_type"`
	Filters    string `json:"filters"`
	Payload    string `json:"payload"`
	CreatedBy  string `json:"created_by"`
	CreatedAt  string `json:"created_at"`
}

// PanelSavedReportPatch contains the editable fields of a saved report.
type PanelSavedReportPatch struct {
	Title      *string
	ReportType *string
	Filters    *string
	Payload    *string
}

// PanelReportsStore is the Go persistence surface for saved report snapshots.
type PanelReportsStore interface {
	ListPanelSavedReports() ([]*PanelSavedReport, error)
	GetPanelSavedReport(id int64) (*PanelSavedReport, error)
	CreatePanelSavedReport(*PanelSavedReport) error
	UpdatePanelSavedReport(id int64, patch PanelSavedReportPatch) error
	DeletePanelSavedReport(id int64) (bool, error)
}
