package db

import (
	"encoding/json"
	"time"
)

// PanelTicket is the ticket row exposed by the console's helpdesk API.
type PanelTicket struct {
	ID            int64    `json:"id"`
	CompanyGUID   string   `json:"company_guid"`
	PreferredFrom string   `json:"preferred_from"`
	PreferredTo   string   `json:"preferred_to"`
	Title         string   `json:"title"`
	Description   string   `json:"description"`
	Status        string   `json:"status"`
	Priority      string   `json:"priority"`
	Category      string   `json:"category"`
	DeviceID      *string  `json:"device_id"`
	CreatedBy     string   `json:"created_by"`
	AssignedTo    *string  `json:"assigned_to"`
	SLADueAt      *string  `json:"sla_due_at"`
	ResolvedAt    *string  `json:"resolved_at"`
	ClosedAt      *string  `json:"closed_at"`
	CreatedAt     string   `json:"created_at"`
	UpdatedAt     string   `json:"updated_at"`
	Lead          string   `json:"lead"`
	StartedAt     string   `json:"started_at"`
	WorkStartedAt string   `json:"work_started_at"`
	HandlingMS    int64    `json:"handling_ms"`
	Verification  string   `json:"verification"`
	VerifiedBy    string   `json:"verified_by"`
	VerifiedAt    string   `json:"verified_at"`
	Helpers       []string `json:"helpers"`
	CompanyName   string   `json:"company_name,omitempty"`
	ReporterName  string   `json:"reporter_name,omitempty"`
}

func (t *PanelTicket) IsParticipant(username string) bool {
	if username == "" {
		return false
	}
	if t.Lead == username {
		return true
	}
	for _, helper := range t.Helpers {
		if helper == username {
			return true
		}
	}
	return false
}

func (t *PanelTicket) ElapsedMS(now time.Time) int64 {
	elapsed := t.HandlingMS
	if t.WorkStartedAt != "" {
		start, err := time.Parse(time.RFC3339Nano, t.WorkStartedAt)
		if err == nil && now.After(start) {
			elapsed += now.Sub(start).Milliseconds()
		}
	}
	return elapsed
}

func decodeTicketHelpers(t *PanelTicket, raw string) error {
	t.Helpers = []string{}
	return json.Unmarshal([]byte(raw), &t.Helpers)
}

// PanelTicketComment is a comment attached to a ticket.
type PanelTicketComment struct {
	ID          int64  `json:"id"`
	PublicID    string `json:"public_id"`
	AuthorKind  string `json:"author_kind"`
	CompanyGUID string `json:"company_guid"`
	TicketID    int64  `json:"ticket_id"`
	Author      string `json:"author"`
	Body        string `json:"body"`
	IsInternal  bool   `json:"is_internal"`
	CreatedAt   string `json:"created_at"`
}

// PanelTicketAttachment stores file metadata. The file itself remains in the
// console's data directory and StoragePath is never returned by the API.
type PanelTicketAttachment struct {
	ID          int64  `json:"id"`
	PublicID    string `json:"public_id"`
	CompanyGUID string `json:"company_guid"`
	MessageID   *int64 `json:"message_id,omitempty"`
	Checksum    string `json:"checksum"`
	TicketID    int64  `json:"ticket_id"`
	Filename    string `json:"filename"`
	Mimetype    string `json:"mimetype"`
	SizeBytes   int64  `json:"size_bytes"`
	StoragePath string `json:"-"`
	UploadedBy  string `json:"uploaded_by"`
	CreatedAt   string `json:"created_at"`
}

// PanelTicketFilter narrows list requests. Empty values are ignored.
type PanelTicketFilter struct {
	CompanyGUID string
	Status      string
	Priority    string
	Category    string
	AssignedTo  string
	DeviceID    string
	CreatedBy   string
	Search      string
}

// PanelTicketSLAHours maps a ticket priority to its default SLA window.
var PanelTicketSLAHours = map[string]int{
	"critical": 4,
	"high":     8,
	"medium":   24,
	"low":      72,
}

// DefaultPanelTicketSLA returns the RFC3339 SLA deadline for a new ticket.
func DefaultPanelTicketSLA(priority string, now time.Time) string {
	hours, ok := PanelTicketSLAHours[priority]
	if !ok {
		hours = PanelTicketSLAHours["medium"]
	}
	return now.Add(time.Duration(hours) * time.Hour).UTC().Format(time.RFC3339)
}

// PanelTicketStore is the Go-owned persistence surface for console tickets.
// It is separate from Database so integrations that only need the ticket
// domain do not have to implement unrelated server storage methods.
type PanelTicketStore interface {
	ListPanelTickets(PanelTicketFilter) ([]*PanelTicket, error)
	GetPanelTicket(id int64) (*PanelTicket, error)
	CreatePanelTicket(*PanelTicket) error
	UpdatePanelTicket(id int64, fields map[string]*string) error
	DeletePanelTicket(id int64) error
	GetPanelTicketStats() (map[string]int64, error)
	ListPanelTicketComments(ticketID int64) ([]*PanelTicketComment, error)
	CreatePanelTicketComment(*PanelTicketComment) error
	ListPanelTicketAttachments(ticketID int64) ([]*PanelTicketAttachment, error)
	GetPanelTicketAttachment(id int64) (*PanelTicketAttachment, error)
	GetPanelTicketAttachmentByPublicID(publicID string) (*PanelTicketAttachment, error)
	CreatePanelTicketAttachment(*PanelTicketAttachment) error
}
