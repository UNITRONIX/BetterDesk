package db

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
)

type sqlitePanelTicketStore struct {
	db *sql.DB
	mu *sync.RWMutex
}

func migrateSQLitePanelTickets(database *sql.DB) error {
	statements := []string{
		`CREATE TABLE IF NOT EXISTS tickets (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			title TEXT NOT NULL,
			description TEXT DEFAULT '',
			status TEXT DEFAULT 'open',
			priority TEXT DEFAULT 'medium',
			category TEXT DEFAULT 'general',
			device_id TEXT DEFAULT NULL,
			created_by TEXT NOT NULL,
			assigned_to TEXT DEFAULT NULL,
			sla_due_at TEXT DEFAULT NULL,
			resolved_at TEXT DEFAULT NULL,
			closed_at TEXT DEFAULT NULL,
			created_at TEXT DEFAULT (datetime('now')),
			updated_at TEXT DEFAULT (datetime('now'))
		)`,
		`CREATE TABLE IF NOT EXISTS ticket_comments (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			ticket_id INTEGER NOT NULL,
			author TEXT NOT NULL,
			body TEXT NOT NULL,
			is_internal INTEGER DEFAULT 0,
			created_at TEXT DEFAULT (datetime('now')),
			FOREIGN KEY (ticket_id) REFERENCES tickets(id) ON DELETE CASCADE
		)`,
		`CREATE TABLE IF NOT EXISTS ticket_attachments (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			ticket_id INTEGER NOT NULL,
			filename TEXT NOT NULL,
			mimetype TEXT DEFAULT 'application/octet-stream',
			size_bytes INTEGER DEFAULT 0,
			storage_path TEXT NOT NULL,
			uploaded_by TEXT NOT NULL,
			created_at TEXT DEFAULT (datetime('now')),
			FOREIGN KEY (ticket_id) REFERENCES tickets(id) ON DELETE CASCADE
		)`,
		`CREATE INDEX IF NOT EXISTS idx_tickets_created_at ON tickets(created_at)`,
		`CREATE INDEX IF NOT EXISTS idx_ticket_comments_ticket ON ticket_comments(ticket_id, created_at)`,
		`CREATE INDEX IF NOT EXISTS idx_ticket_attachments_ticket ON ticket_attachments(ticket_id, created_at)`,
	}
	for _, statement := range statements {
		if _, err := database.Exec(statement); err != nil {
			return fmt.Errorf("db: SQLite ticket migration failed: %w\nStatement: %s", err, statement)
		}
	}
	return nil
}

type panelTicketScanner interface {
	Scan(dest ...any) error
}

func scanSQLitePanelTicket(scanner panelTicketScanner) (*PanelTicket, error) {
	var ticket PanelTicket
	var deviceID, assignedTo, slaDueAt, resolvedAt, closedAt sql.NullString
	err := scanner.Scan(
		&ticket.ID, &ticket.Title, &ticket.Description, &ticket.Status,
		&ticket.Priority, &ticket.Category, &deviceID, &ticket.CreatedBy,
		&assignedTo, &slaDueAt, &resolvedAt, &closedAt,
		&ticket.CreatedAt, &ticket.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	ticket.DeviceID = nullableTicketString(deviceID)
	ticket.AssignedTo = nullableTicketString(assignedTo)
	ticket.SLADueAt = nullableTicketString(slaDueAt)
	ticket.ResolvedAt = nullableTicketString(resolvedAt)
	ticket.ClosedAt = nullableTicketString(closedAt)
	return &ticket, nil
}

func nullableTicketString(value sql.NullString) *string {
	if !value.Valid {
		return nil
	}
	result := value.String
	return &result
}

const sqlitePanelTicketColumns = `id, title, description, status, priority, category,
	device_id, created_by, assigned_to, sla_due_at, resolved_at, closed_at,
	created_at, updated_at`

func (s *sqlitePanelTicketStore) ListPanelTickets(filter PanelTicketFilter) ([]*PanelTicket, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	clauses := []string{"1=1"}
	args := make([]any, 0, 7)
	for _, field := range []struct {
		column string
		value  string
	}{
		{"status", filter.Status},
		{"priority", filter.Priority},
		{"category", filter.Category},
		{"assigned_to", filter.AssignedTo},
		{"device_id", filter.DeviceID},
	} {
		if field.value != "" {
			clauses = append(clauses, field.column+" = ?")
			args = append(args, field.value)
		}
	}
	if filter.Search != "" {
		escaped := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(filter.Search)
		clauses = append(clauses, `(title LIKE ? ESCAPE '\' OR description LIKE ? ESCAPE '\')`)
		args = append(args, "%"+escaped+"%", "%"+escaped+"%")
	}
	rows, err := s.db.Query(
		`SELECT `+sqlitePanelTicketColumns+` FROM tickets WHERE `+strings.Join(clauses, " AND ")+` ORDER BY created_at DESC, id DESC`,
		args...,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]*PanelTicket, 0)
	for rows.Next() {
		ticket, err := scanSQLitePanelTicket(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, ticket)
	}
	return out, rows.Err()
}

func (s *sqlitePanelTicketStore) GetPanelTicket(id int64) (*PanelTicket, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	ticket, err := scanSQLitePanelTicket(s.db.QueryRow(
		`SELECT `+sqlitePanelTicketColumns+` FROM tickets WHERE id = ?`, id,
	))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return ticket, err
}

func (s *sqlitePanelTicketStore) CreatePanelTicket(ticket *PanelTicket) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	result, err := s.db.Exec(`
		INSERT INTO tickets
			(title, description, status, priority, category, device_id, created_by, assigned_to, sla_due_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		ticket.Title, ticket.Description, ticket.Status, ticket.Priority,
		ticket.Category, ticket.DeviceID, ticket.CreatedBy, ticket.AssignedTo, ticket.SLADueAt,
	)
	if err != nil {
		return err
	}
	ticket.ID, err = result.LastInsertId()
	return err
}

func (s *sqlitePanelTicketStore) UpdatePanelTicket(id int64, fields map[string]*string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	sets := make([]string, 0, len(fields)+3)
	args := make([]any, 0, len(fields)+1)
	for _, column := range []string{"title", "description", "status", "priority", "category", "assigned_to", "sla_due_at"} {
		value, ok := fields[column]
		if !ok {
			continue
		}
		sets = append(sets, column+" = ?")
		if value == nil {
			args = append(args, nil)
		} else {
			args = append(args, *value)
		}
		if column == "status" && value != nil {
			switch *value {
			case "resolved":
				sets = append(sets, "resolved_at = datetime('now')")
			case "closed":
				sets = append(sets, "closed_at = datetime('now')")
			}
		}
	}
	sets = append(sets, "updated_at = datetime('now')")
	args = append(args, id)
	_, err := s.db.Exec(`UPDATE tickets SET `+strings.Join(sets, ", ")+` WHERE id = ?`, args...)
	return err
}

func (s *sqlitePanelTicketStore) DeletePanelTicket(id int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	// Explicit child deletion keeps legacy auth.db connections safe even when
	// they were opened without foreign-key enforcement.
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(`DELETE FROM ticket_comments WHERE ticket_id = ?`, id); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM ticket_attachments WHERE ticket_id = ?`, id); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM tickets WHERE id = ?`, id); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *sqlitePanelTicketStore) GetPanelTicketStats() (map[string]int64, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var total, open, inProgress, resolved, closed int64
	err := s.db.QueryRow(`
		SELECT COUNT(*),
			COALESCE(SUM(CASE WHEN status = 'open' THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN status = 'in_progress' THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN status = 'resolved' THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN status = 'closed' THEN 1 ELSE 0 END), 0)
		FROM tickets`).Scan(&total, &open, &inProgress, &resolved, &closed)
	if err != nil {
		return nil, err
	}
	return map[string]int64{
		"total": total, "open": open, "in_progress": inProgress,
		"resolved": resolved, "closed": closed,
	}, nil
}

func (s *sqlitePanelTicketStore) ListPanelTicketComments(ticketID int64) ([]*PanelTicketComment, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rows, err := s.db.Query(`
		SELECT id, ticket_id, author, body, is_internal, created_at
		FROM ticket_comments WHERE ticket_id = ? ORDER BY created_at ASC, id ASC`, ticketID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]*PanelTicketComment, 0)
	for rows.Next() {
		var comment PanelTicketComment
		if err := rows.Scan(&comment.ID, &comment.TicketID, &comment.Author, &comment.Body, &comment.IsInternal, &comment.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, &comment)
	}
	return out, rows.Err()
}

func (s *sqlitePanelTicketStore) CreatePanelTicketComment(comment *PanelTicketComment) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	result, err := tx.Exec(
		`INSERT INTO ticket_comments (ticket_id, author, body, is_internal) VALUES (?, ?, ?, ?)`,
		comment.TicketID, comment.Author, comment.Body, comment.IsInternal,
	)
	if err != nil {
		return err
	}
	comment.ID, err = result.LastInsertId()
	if err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE tickets SET updated_at = datetime('now') WHERE id = ?`, comment.TicketID); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *sqlitePanelTicketStore) ListPanelTicketAttachments(ticketID int64) ([]*PanelTicketAttachment, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rows, err := s.db.Query(`
		SELECT id, ticket_id, filename, mimetype, size_bytes, storage_path, uploaded_by, created_at
		FROM ticket_attachments WHERE ticket_id = ? ORDER BY created_at ASC, id ASC`, ticketID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]*PanelTicketAttachment, 0)
	for rows.Next() {
		var attachment PanelTicketAttachment
		if err := rows.Scan(
			&attachment.ID, &attachment.TicketID, &attachment.Filename, &attachment.Mimetype,
			&attachment.SizeBytes, &attachment.StoragePath, &attachment.UploadedBy, &attachment.CreatedAt,
		); err != nil {
			return nil, err
		}
		out = append(out, &attachment)
	}
	return out, rows.Err()
}

func (s *sqlitePanelTicketStore) GetPanelTicketAttachment(id int64) (*PanelTicketAttachment, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var attachment PanelTicketAttachment
	err := s.db.QueryRow(`
		SELECT id, ticket_id, filename, mimetype, size_bytes, storage_path, uploaded_by, created_at
		FROM ticket_attachments WHERE id = ?`, id).Scan(
		&attachment.ID, &attachment.TicketID, &attachment.Filename, &attachment.Mimetype,
		&attachment.SizeBytes, &attachment.StoragePath, &attachment.UploadedBy, &attachment.CreatedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return &attachment, err
}

func (s *sqlitePanelTicketStore) CreatePanelTicketAttachment(attachment *PanelTicketAttachment) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	result, err := s.db.Exec(`
		INSERT INTO ticket_attachments (ticket_id, filename, mimetype, size_bytes, storage_path, uploaded_by)
		VALUES (?, ?, ?, ?, ?, ?)`,
		attachment.TicketID, attachment.Filename, attachment.Mimetype,
		attachment.SizeBytes, attachment.StoragePath, attachment.UploadedBy,
	)
	if err != nil {
		return err
	}
	attachment.ID, err = result.LastInsertId()
	return err
}

func (s *SQLiteDB) ListPanelTickets(filter PanelTicketFilter) ([]*PanelTicket, error) {
	return (&sqlitePanelTicketStore{db: s.db, mu: &s.mu}).ListPanelTickets(filter)
}

func (s *SQLiteDB) GetPanelTicket(id int64) (*PanelTicket, error) {
	return (&sqlitePanelTicketStore{db: s.db, mu: &s.mu}).GetPanelTicket(id)
}

func (s *SQLiteDB) CreatePanelTicket(ticket *PanelTicket) error {
	return (&sqlitePanelTicketStore{db: s.db, mu: &s.mu}).CreatePanelTicket(ticket)
}

func (s *SQLiteDB) UpdatePanelTicket(id int64, fields map[string]*string) error {
	return (&sqlitePanelTicketStore{db: s.db, mu: &s.mu}).UpdatePanelTicket(id, fields)
}

func (s *SQLiteDB) DeletePanelTicket(id int64) error {
	return (&sqlitePanelTicketStore{db: s.db, mu: &s.mu}).DeletePanelTicket(id)
}

func (s *SQLiteDB) GetPanelTicketStats() (map[string]int64, error) {
	return (&sqlitePanelTicketStore{db: s.db, mu: &s.mu}).GetPanelTicketStats()
}

func (s *SQLiteDB) ListPanelTicketComments(ticketID int64) ([]*PanelTicketComment, error) {
	return (&sqlitePanelTicketStore{db: s.db, mu: &s.mu}).ListPanelTicketComments(ticketID)
}

func (s *SQLiteDB) CreatePanelTicketComment(comment *PanelTicketComment) error {
	return (&sqlitePanelTicketStore{db: s.db, mu: &s.mu}).CreatePanelTicketComment(comment)
}

func (s *SQLiteDB) ListPanelTicketAttachments(ticketID int64) ([]*PanelTicketAttachment, error) {
	return (&sqlitePanelTicketStore{db: s.db, mu: &s.mu}).ListPanelTicketAttachments(ticketID)
}

func (s *SQLiteDB) GetPanelTicketAttachment(id int64) (*PanelTicketAttachment, error) {
	return (&sqlitePanelTicketStore{db: s.db, mu: &s.mu}).GetPanelTicketAttachment(id)
}

func (s *SQLiteDB) CreatePanelTicketAttachment(attachment *PanelTicketAttachment) error {
	return (&sqlitePanelTicketStore{db: s.db, mu: &s.mu}).CreatePanelTicketAttachment(attachment)
}

// ConsoleTicketDB writes the existing auth.db ticket tables during the SQLite
// consolidation window. It opens only an existing file and owns no non-ticket
// schema, so Go and the panel continue to use the same records during rollout.
type ConsoleTicketDB struct {
	db    *sql.DB
	store *sqlitePanelTicketStore
}

func OpenConsoleTickets(path string) (*ConsoleTicketDB, error) {
	if strings.TrimSpace(path) == "" {
		return nil, fmt.Errorf("console ticket database path is empty")
	}
	if _, err := os.Stat(path); err != nil {
		return nil, fmt.Errorf("console ticket database must already exist: %w", err)
	}
	dsn := fmt.Sprintf("file:%s?mode=rw&_journal_mode=WAL&_busy_timeout=5000&_foreign_keys=ON", path)
	database, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open console ticket database: %w", err)
	}
	database.SetMaxOpenConns(1)
	database.SetMaxIdleConns(1)
	if err := database.Ping(); err != nil {
		_ = database.Close()
		return nil, fmt.Errorf("ping console ticket database: %w", err)
	}
	if err := migrateSQLitePanelTickets(database); err != nil {
		_ = database.Close()
		return nil, err
	}
	if err := migrateSQLitePanelAutomation(database); err != nil {
		_ = database.Close()
		return nil, err
	}
	mutex := &sync.RWMutex{}
	return &ConsoleTicketDB{
		db: database, store: &sqlitePanelTicketStore{db: database, mu: mutex},
	}, nil
}

func (c *ConsoleTicketDB) Close() error {
	if c == nil || c.db == nil {
		return nil
	}
	return c.db.Close()
}

func (c *ConsoleTicketDB) ListPanelTickets(filter PanelTicketFilter) ([]*PanelTicket, error) {
	return c.store.ListPanelTickets(filter)
}
func (c *ConsoleTicketDB) GetPanelTicket(id int64) (*PanelTicket, error) {
	return c.store.GetPanelTicket(id)
}
func (c *ConsoleTicketDB) CreatePanelTicket(ticket *PanelTicket) error {
	return c.store.CreatePanelTicket(ticket)
}
func (c *ConsoleTicketDB) UpdatePanelTicket(id int64, fields map[string]*string) error {
	return c.store.UpdatePanelTicket(id, fields)
}
func (c *ConsoleTicketDB) DeletePanelTicket(id int64) error {
	return c.store.DeletePanelTicket(id)
}
func (c *ConsoleTicketDB) GetPanelTicketStats() (map[string]int64, error) {
	return c.store.GetPanelTicketStats()
}
func (c *ConsoleTicketDB) ListPanelTicketComments(ticketID int64) ([]*PanelTicketComment, error) {
	return c.store.ListPanelTicketComments(ticketID)
}
func (c *ConsoleTicketDB) CreatePanelTicketComment(comment *PanelTicketComment) error {
	return c.store.CreatePanelTicketComment(comment)
}
func (c *ConsoleTicketDB) ListPanelTicketAttachments(ticketID int64) ([]*PanelTicketAttachment, error) {
	return c.store.ListPanelTicketAttachments(ticketID)
}
func (c *ConsoleTicketDB) GetPanelTicketAttachment(id int64) (*PanelTicketAttachment, error) {
	return c.store.GetPanelTicketAttachment(id)
}
func (c *ConsoleTicketDB) CreatePanelTicketAttachment(attachment *PanelTicketAttachment) error {
	return c.store.CreatePanelTicketAttachment(attachment)
}

func (c *ConsoleTicketDB) ListPanelAlertRules(filter PanelAlertRuleFilter) ([]*PanelAlertRule, error) {
	return (&sqlitePanelOpsStore{db: c.db, mu: c.store.mu}).ListPanelAlertRules(filter)
}
func (c *ConsoleTicketDB) GetPanelAlertRule(id int64) (*PanelAlertRule, error) {
	return (&sqlitePanelOpsStore{db: c.db, mu: c.store.mu}).GetPanelAlertRule(id)
}
func (c *ConsoleTicketDB) CreatePanelAlertRule(item *PanelAlertRule) error {
	return (&sqlitePanelOpsStore{db: c.db, mu: c.store.mu}).CreatePanelAlertRule(item)
}
func (c *ConsoleTicketDB) UpdatePanelAlertRule(id int64, patch PanelAlertRulePatch) error {
	return (&sqlitePanelOpsStore{db: c.db, mu: c.store.mu}).UpdatePanelAlertRule(id, patch)
}
func (c *ConsoleTicketDB) DeletePanelAlertRule(id int64) error {
	return (&sqlitePanelOpsStore{db: c.db, mu: c.store.mu}).DeletePanelAlertRule(id)
}
func (c *ConsoleTicketDB) ListPanelAlertHistory(filter PanelAlertFilter) ([]*PanelAlertHistory, error) {
	return (&sqlitePanelOpsStore{db: c.db, mu: c.store.mu}).ListPanelAlertHistory(filter)
}
func (c *ConsoleTicketDB) AcknowledgePanelAlert(id int64, username string) (bool, error) {
	return (&sqlitePanelOpsStore{db: c.db, mu: c.store.mu}).AcknowledgePanelAlert(id, username)
}
func (c *ConsoleTicketDB) ListPanelRemoteCommands(filter PanelRemoteCommandFilter) ([]*PanelRemoteCommand, error) {
	return (&sqlitePanelOpsStore{db: c.db, mu: c.store.mu}).ListPanelRemoteCommands(filter)
}
func (c *ConsoleTicketDB) GetPanelRemoteCommand(id int64) (*PanelRemoteCommand, error) {
	return (&sqlitePanelOpsStore{db: c.db, mu: c.store.mu}).GetPanelRemoteCommand(id)
}

var (
	_ PanelTicketStore     = (*SQLiteDB)(nil)
	_ PanelTicketStore     = (*ConsoleTicketDB)(nil)
	_ PanelAutomationStore = (*ConsoleTicketDB)(nil)
)
