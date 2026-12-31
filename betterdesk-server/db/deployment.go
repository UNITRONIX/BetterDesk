package db

import "time"

// Deployment Center persistence: per-instance wizard completion, per-account
// drafts, hidden sidebar pages and one-time notice acknowledgements.
//
// Draft payloads are already schema-filtered by the API layer before they reach
// this store: no secret field is ever written here, and the store treats the
// payload as an opaque JSON document capped by the caller.

// DeploymentWizardCompletion records that a wizard was completed on this
// instance. Completion is per instance, not per account.
type DeploymentWizardCompletion struct {
	WizardID    string
	Version     string
	CompletedBy string
	CompletedAt time.Time
}

// DeploymentWizardDraft is the saved, secret-free draft of one wizard for one
// account.
type DeploymentWizardDraft struct {
	UserID    int64
	WizardID  string
	Payload   string
	UpdatedAt time.Time
}

// DeploymentStore is the persistence surface for the Deployment Center
// foundation (plan P1). Both SQLite and PostgreSQL implement it.
type DeploymentStore interface {
	GetDeploymentWizardCompletion(wizardID string) (*DeploymentWizardCompletion, error)
	ListDeploymentWizardCompletions() ([]*DeploymentWizardCompletion, error)
	CompleteDeploymentWizard(completion *DeploymentWizardCompletion) error

	GetDeploymentWizardDraft(userID int64, wizardID string) (*DeploymentWizardDraft, error)
	ListDeploymentWizardDrafts(userID int64) ([]*DeploymentWizardDraft, error)
	SaveDeploymentWizardDraft(draft *DeploymentWizardDraft) error
	DeleteDeploymentWizardDraft(userID int64, wizardID string) error

	ListPanelNavPrefs(userID int64) ([]string, error)
	SetPanelNavPrefs(userID int64, pages []string) error

	ListPanelNoticeAcks(userID int64) ([]string, error)
	AcknowledgePanelNotice(noticeKey string, userID int64, acknowledgedAt time.Time) error
}

var (
	_ DeploymentStore = (*SQLiteDB)(nil)
	_ DeploymentStore = (*PostgresDB)(nil)
)
