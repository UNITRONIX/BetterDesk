package db

// PanelTicket is the ticket row exposed by the console's helpdesk API.
type PanelTicket struct {
	ID          int64   `json:"id"`
	Title       string  `json:"title"`
	Description string  `json:"description"`
	Status      string  `json:"status"`
	Priority    string  `json:"priority"`
	Category    string  `json:"category"`
	DeviceID    *string `json:"device_id"`
	CreatedBy   string  `json:"created_by"`
	AssignedTo  *string `json:"assigned_to"`
	SLADueAt    *string `json:"sla_due_at"`
	ResolvedAt  *string `json:"resolved_at"`
	ClosedAt    *string `json:"closed_at"`
	CreatedAt   string  `json:"created_at"`
	UpdatedAt   string  `json:"updated_at"`
}

// PanelTicketComment is a comment attached to a ticket.
type PanelTicketComment struct {
	ID         int64  `json:"id"`
	TicketID   int64  `json:"ticket_id"`
	Author     string `json:"author"`
	Body       string `json:"body"`
	IsInternal bool   `json:"is_internal"`
	CreatedAt  string `json:"created_at"`
}

// PanelTicketAttachment stores file metadata. The file itself remains in the
// console's data directory and StoragePath is never returned by the API.
type PanelTicketAttachment struct {
	ID          int64  `json:"id"`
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
	Status     string
	Priority   string
	Category   string
	AssignedTo string
	DeviceID   string
	Search     string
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
	CreatePanelTicketAttachment(*PanelTicketAttachment) error
}
