package db

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
)

func migratePostgresPanelTickets(pg *PostgresDB) error {
	statements := []string{
		`CREATE TABLE IF NOT EXISTS tickets (
			id SERIAL PRIMARY KEY,
			title TEXT NOT NULL,
			description TEXT DEFAULT '',
			status TEXT DEFAULT 'open',
			priority TEXT DEFAULT 'medium',
			category TEXT DEFAULT 'general',
			device_id TEXT DEFAULT NULL,
			created_by TEXT NOT NULL,
			assigned_to TEXT DEFAULT NULL,
			sla_due_at TIMESTAMPTZ DEFAULT NULL,
			resolved_at TIMESTAMPTZ DEFAULT NULL,
			closed_at TIMESTAMPTZ DEFAULT NULL,
			created_at TIMESTAMPTZ DEFAULT NOW(),
			updated_at TIMESTAMPTZ DEFAULT NOW()
		)`,
		`CREATE TABLE IF NOT EXISTS ticket_comments (
			id SERIAL PRIMARY KEY,
			ticket_id INTEGER NOT NULL REFERENCES tickets(id) ON DELETE CASCADE,
			author TEXT NOT NULL,
			body TEXT NOT NULL,
			is_internal BOOLEAN DEFAULT FALSE,
			created_at TIMESTAMPTZ DEFAULT NOW()
		)`,
		`CREATE TABLE IF NOT EXISTS ticket_attachments (
			id SERIAL PRIMARY KEY,
			ticket_id INTEGER NOT NULL REFERENCES tickets(id) ON DELETE CASCADE,
			filename TEXT NOT NULL,
			mimetype TEXT DEFAULT 'application/octet-stream',
			size_bytes BIGINT DEFAULT 0,
			storage_path TEXT NOT NULL,
			uploaded_by TEXT NOT NULL,
			created_at TIMESTAMPTZ DEFAULT NOW()
		)`,
		`CREATE INDEX IF NOT EXISTS idx_tickets_created_at ON tickets(created_at)`,
		`CREATE INDEX IF NOT EXISTS idx_ticket_comments_ticket ON ticket_comments(ticket_id, created_at)`,
		`CREATE INDEX IF NOT EXISTS idx_ticket_attachments_ticket ON ticket_attachments(ticket_id, created_at)`,
	}
	for _, statement := range statements {
		if _, err := pg.pool.Exec(pg.ctx, statement); err != nil {
			return fmt.Errorf("db: PostgreSQL ticket migration failed: %w\nStatement: %s", err, statement)
		}
	}
	return nil
}

func scanPostgresPanelTicket(scanner panelTicketScanner) (*PanelTicket, error) {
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

const postgresPanelTicketColumns = `id, title, description, status, priority, category,
	device_id, created_by, assigned_to, sla_due_at::text, resolved_at::text, closed_at::text,
	created_at::text, updated_at::text`

func (pg *PostgresDB) ListPanelTickets(filter PanelTicketFilter) ([]*PanelTicket, error) {
	ctx, cancel := pg.opCtx()
	defer cancel()
	clauses := []string{"TRUE"}
	args := make([]any, 0, 7)
	addFilter := func(column, value string) {
		if value == "" {
			return
		}
		args = append(args, value)
		clauses = append(clauses, fmt.Sprintf("%s = $%d", column, len(args)))
	}
	addFilter("status", filter.Status)
	addFilter("priority", filter.Priority)
	addFilter("category", filter.Category)
	addFilter("assigned_to", filter.AssignedTo)
	addFilter("device_id", filter.DeviceID)
	if filter.Search != "" {
		escaped := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(filter.Search)
		args = append(args, "%"+escaped+"%")
		index := len(args)
		clauses = append(clauses, fmt.Sprintf(`(title ILIKE $%d ESCAPE E'\\' OR description ILIKE $%d ESCAPE E'\\')`, index, index))
	}
	rows, err := pg.pool.Query(ctx,
		`SELECT `+postgresPanelTicketColumns+` FROM tickets WHERE `+strings.Join(clauses, " AND ")+` ORDER BY created_at DESC, id DESC`,
		args...,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]*PanelTicket, 0)
	for rows.Next() {
		ticket, err := scanPostgresPanelTicket(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, ticket)
	}
	return out, rows.Err()
}

func (pg *PostgresDB) GetPanelTicket(id int64) (*PanelTicket, error) {
	ctx, cancel := pg.opCtx()
	defer cancel()
	ticket, err := scanPostgresPanelTicket(pg.pool.QueryRow(ctx,
		`SELECT `+postgresPanelTicketColumns+` FROM tickets WHERE id = $1`, id,
	))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return ticket, err
}

func (pg *PostgresDB) CreatePanelTicket(ticket *PanelTicket) error {
	ctx, cancel := pg.opCtx()
	defer cancel()
	return pg.pool.QueryRow(ctx, `
		INSERT INTO tickets
			(title, description, status, priority, category, device_id, created_by, assigned_to, sla_due_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9) RETURNING id`,
		ticket.Title, ticket.Description, ticket.Status, ticket.Priority,
		ticket.Category, ticket.DeviceID, ticket.CreatedBy, ticket.AssignedTo, ticket.SLADueAt,
	).Scan(&ticket.ID)
}

func (pg *PostgresDB) UpdatePanelTicket(id int64, fields map[string]*string) error {
	ctx, cancel := pg.opCtx()
	defer cancel()
	sets := make([]string, 0, len(fields)+3)
	args := make([]any, 0, len(fields)+1)
	for _, column := range []string{"title", "description", "status", "priority", "category", "assigned_to", "sla_due_at"} {
		value, ok := fields[column]
		if !ok {
			continue
		}
		args = append(args, value)
		sets = append(sets, fmt.Sprintf("%s = $%d", column, len(args)))
		if column == "status" && value != nil {
			switch *value {
			case "resolved":
				sets = append(sets, "resolved_at = NOW()")
			case "closed":
				sets = append(sets, "closed_at = NOW()")
			}
		}
	}
	sets = append(sets, "updated_at = NOW()")
	args = append(args, id)
	_, err := pg.pool.Exec(ctx, `UPDATE tickets SET `+strings.Join(sets, ", ")+fmt.Sprintf(" WHERE id = $%d", len(args)), args...)
	return err
}

func (pg *PostgresDB) DeletePanelTicket(id int64) error {
	ctx, cancel := pg.opCtx()
	defer cancel()
	tx, err := pg.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `DELETE FROM ticket_comments WHERE ticket_id = $1`, id); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM ticket_attachments WHERE ticket_id = $1`, id); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `DELETE FROM tickets WHERE id = $1`, id); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (pg *PostgresDB) GetPanelTicketStats() (map[string]int64, error) {
	ctx, cancel := pg.opCtx()
	defer cancel()
	var total, open, inProgress, resolved, closed int64
	err := pg.pool.QueryRow(ctx, `
		SELECT COUNT(*),
			COUNT(*) FILTER (WHERE status = 'open'),
			COUNT(*) FILTER (WHERE status = 'in_progress'),
			COUNT(*) FILTER (WHERE status = 'resolved'),
			COUNT(*) FILTER (WHERE status = 'closed')
		FROM tickets`).Scan(&total, &open, &inProgress, &resolved, &closed)
	if err != nil {
		return nil, err
	}
	return map[string]int64{
		"total": total, "open": open, "in_progress": inProgress,
		"resolved": resolved, "closed": closed,
	}, nil
}

func (pg *PostgresDB) ListPanelTicketComments(ticketID int64) ([]*PanelTicketComment, error) {
	ctx, cancel := pg.opCtx()
	defer cancel()
	rows, err := pg.pool.Query(ctx, `
		SELECT id, ticket_id, author, body, is_internal, created_at::text
		FROM ticket_comments WHERE ticket_id = $1 ORDER BY created_at ASC, id ASC`, ticketID)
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

func (pg *PostgresDB) CreatePanelTicketComment(comment *PanelTicketComment) error {
	ctx, cancel := pg.opCtx()
	defer cancel()
	tx, err := pg.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := tx.QueryRow(ctx, `
		INSERT INTO ticket_comments (ticket_id, author, body, is_internal)
		VALUES ($1, $2, $3, $4) RETURNING id`,
		comment.TicketID, comment.Author, comment.Body, comment.IsInternal,
	).Scan(&comment.ID); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE tickets SET updated_at = NOW() WHERE id = $1`, comment.TicketID); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (pg *PostgresDB) ListPanelTicketAttachments(ticketID int64) ([]*PanelTicketAttachment, error) {
	ctx, cancel := pg.opCtx()
	defer cancel()
	rows, err := pg.pool.Query(ctx, `
		SELECT id, ticket_id, filename, mimetype, size_bytes, storage_path, uploaded_by, created_at::text
		FROM ticket_attachments WHERE ticket_id = $1 ORDER BY created_at ASC, id ASC`, ticketID)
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

func (pg *PostgresDB) GetPanelTicketAttachment(id int64) (*PanelTicketAttachment, error) {
	ctx, cancel := pg.opCtx()
	defer cancel()
	var attachment PanelTicketAttachment
	err := pg.pool.QueryRow(ctx, `
		SELECT id, ticket_id, filename, mimetype, size_bytes, storage_path, uploaded_by, created_at::text
		FROM ticket_attachments WHERE id = $1`, id).Scan(
		&attachment.ID, &attachment.TicketID, &attachment.Filename, &attachment.Mimetype,
		&attachment.SizeBytes, &attachment.StoragePath, &attachment.UploadedBy, &attachment.CreatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return &attachment, err
}

func (pg *PostgresDB) CreatePanelTicketAttachment(attachment *PanelTicketAttachment) error {
	ctx, cancel := pg.opCtx()
	defer cancel()
	return pg.pool.QueryRow(ctx, `
		INSERT INTO ticket_attachments (ticket_id, filename, mimetype, size_bytes, storage_path, uploaded_by)
		VALUES ($1, $2, $3, $4, $5, $6) RETURNING id`,
		attachment.TicketID, attachment.Filename, attachment.Mimetype,
		attachment.SizeBytes, attachment.StoragePath, attachment.UploadedBy,
	).Scan(&attachment.ID)
}

var _ PanelTicketStore = (*PostgresDB)(nil)
