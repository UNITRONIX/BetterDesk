package db

import (
	"errors"
	"time"
)

// TicketActivity is one cross-ticket feed row (Webhooks stage / helpdesk
// overview deferred card): a workflow change from ticket_history or a public
// comment from ticket_comments.
type TicketActivity struct {
	Kind        string `json:"kind"` // change | comment
	ID          string `json:"id"`
	TicketID    int64  `json:"ticket_id"`
	TicketTitle string `json:"ticket_title"`
	CompanyGUID string `json:"company_guid"`
	Actor       string `json:"actor"`
	Field       string `json:"field,omitempty"`
	OldValue    string `json:"old_value,omitempty"`
	NewValue    string `json:"new_value,omitempty"`
	Body        string `json:"body,omitempty"`
	CreatedAt   string `json:"created_at"`
}

// TicketActivityStore feeds GET /api/panel/tickets/activity. since is an
// RFC3339 instant (callers default it); companyGUID empty means all companies.
// Internal comments never appear.
type TicketActivityStore interface {
	ListTicketActivity(since time.Time, companyGUID string, limit int) ([]*TicketActivity, error)
}

const activitySQLiteQuery = `
SELECT kind, id, ticket_id, ticket_title, company_guid, actor, field, old_value, new_value, body, created_at FROM (
	SELECT 'change' AS kind, h.public_id AS id, h.ticket_id, t.title AS ticket_title, t.company_guid,
		h.actor, h.field, h.old_value, h.new_value, '' AS body, h.created_at
	FROM ticket_history h JOIN tickets t ON t.id = h.ticket_id
	WHERE datetime(replace(h.created_at,'T',' ')) >= datetime(?) AND (? = '' OR t.company_guid = ?)
	UNION ALL
	SELECT 'comment', c.public_id, c.ticket_id, t.title, COALESCE(c.company_guid,''),
		c.author, '', '', '', c.body, c.created_at
	FROM ticket_comments c JOIN tickets t ON t.id = c.ticket_id
	WHERE COALESCE(c.is_internal,0) = 0 AND datetime(c.created_at) >= datetime(?) AND (? = '' OR COALESCE(c.company_guid,'') = ?)
) ORDER BY datetime(replace(created_at,'T',' ')) DESC LIMIT ?`

func (s *sqlitePanelTicketStore) ListTicketActivity(since time.Time, companyGUID string, limit int) ([]*TicketActivity, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	sinceText := since.UTC().Format(time.RFC3339)
	s.mu.RLock()
	defer s.mu.RUnlock()
	rows, err := s.db.Query(activitySQLiteQuery, sinceText, companyGUID, companyGUID, sinceText, companyGUID, companyGUID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*TicketActivity{}
	for rows.Next() {
		item := &TicketActivity{}
		if err := rows.Scan(&item.Kind, &item.ID, &item.TicketID, &item.TicketTitle, &item.CompanyGUID,
			&item.Actor, &item.Field, &item.OldValue, &item.NewValue, &item.Body, &item.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

const activityPostgresQuery = `
SELECT kind, id, ticket_id, ticket_title, company_guid, actor, field, old_value, new_value, body, created_at FROM (
	SELECT 'change' AS kind, h.public_id AS id, h.ticket_id, t.title AS ticket_title, t.company_guid,
		h.actor, h.field, h.old_value, h.new_value, '' AS body, h.created_at::text AS created_at,
		h.created_at::timestamptz AS sort_at
	FROM ticket_history h JOIN tickets t ON t.id = h.ticket_id
	WHERE h.created_at::timestamptz >= $1 AND ($2 = '' OR t.company_guid = $2)
	UNION ALL
	SELECT 'comment', c.public_id, c.ticket_id, t.title, COALESCE(c.company_guid,''),
		c.author, '', '', '', c.body, c.created_at::text, c.created_at
	FROM ticket_comments c JOIN tickets t ON t.id = c.ticket_id
	WHERE NOT COALESCE(c.is_internal, FALSE) AND c.created_at >= $1 AND ($2 = '' OR COALESCE(c.company_guid,'') = $2)
) a ORDER BY sort_at DESC LIMIT $3`

func (pg *PostgresDB) ListTicketActivity(since time.Time, companyGUID string, limit int) ([]*TicketActivity, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	ctx, cancel := pg.opCtx()
	defer cancel()
	rows, err := pg.pool.Query(ctx, activityPostgresQuery, since.UTC(), companyGUID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*TicketActivity{}
	for rows.Next() {
		item := &TicketActivity{}
		var ticketID int64
		if err := rows.Scan(&item.Kind, &item.ID, &ticketID, &item.TicketTitle, &item.CompanyGUID,
			&item.Actor, &item.Field, &item.OldValue, &item.NewValue, &item.Body, &item.CreatedAt); err != nil {
			return nil, err
		}
		item.TicketID = ticketID
		out = append(out, item)
	}
	return out, rows.Err()
}

func (s *SQLiteDB) ListTicketActivity(since time.Time, companyGUID string, limit int) ([]*TicketActivity, error) {
	return (&sqlitePanelTicketStore{db: s.db, mu: &s.mu}).ListTicketActivity(since, companyGUID, limit)
}

func (c *ConsoleTicketDB) ListTicketActivity(since time.Time, companyGUID string, limit int) ([]*TicketActivity, error) {
	return c.store.ListTicketActivity(since, companyGUID, limit)
}

var (
	_ TicketActivityStore = (*SQLiteDB)(nil)
	_ TicketActivityStore = (*PostgresDB)(nil)
	_ WebhookStore        = (*SQLiteDB)(nil)
	_ WebhookStore        = (*PostgresDB)(nil)
)

// ErrNoActivityStore reports an engine without ticket activity support.
var ErrNoActivityStore = errors.New("the selected database does not support ticket activity")
