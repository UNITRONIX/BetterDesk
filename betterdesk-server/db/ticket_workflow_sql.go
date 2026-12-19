package db

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
)

func (s *sqlitePanelTicketStore) MutatePanelTicket(id int64, m TicketMutation) (*PanelTicket, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	// Acquire the database write lock before reading, including across processes.
	if _, err := tx.Exec(`UPDATE tickets SET id=id WHERE id=?`, id); err != nil {
		return nil, err
	}
	ticket, err := scanSQLitePanelTicket(tx.QueryRow(`SELECT `+sqlitePanelTicketColumns+` FROM tickets WHERE id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrTicketNotFound
	}
	if err != nil {
		return nil, err
	}
	operations := ticketTransaction{
		row:  func(query string, args ...any) panelTicketScanner { return tx.QueryRow(query, args...) },
		exec: func(query string, args ...any) error { _, err := tx.Exec(query, args...); return err },
	}
	ticket, err = mutateTicket(operations, ticket, m)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return ticket, nil
}

func ticketPostgresQuery(query string) string {
	index := 0
	var out strings.Builder
	for _, r := range query {
		if r == '?' {
			index++
			fmt.Fprintf(&out, "$%d", index)
		} else {
			out.WriteRune(r)
		}
	}
	return out.String()
}

func (pg *PostgresDB) MutatePanelTicket(id int64, m TicketMutation) (*PanelTicket, error) {
	ctx, cancel := pg.opCtx()
	defer cancel()
	tx, err := pg.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	ticket, err := scanPostgresPanelTicket(tx.QueryRow(ctx, `SELECT `+postgresPanelTicketColumns+` FROM tickets WHERE id=$1 FOR UPDATE`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrTicketNotFound
	}
	if err != nil {
		return nil, err
	}
	operations := ticketTransaction{
		row: func(query string, args ...any) panelTicketScanner {
			return tx.QueryRow(ctx, ticketPostgresQuery(query), args...)
		},
		exec: func(query string, args ...any) error {
			_, err := tx.Exec(ctx, ticketPostgresQuery(query), args...)
			return err
		},
	}
	ticket, err = mutateTicket(operations, ticket, m)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return ticket, nil
}

const ticketHistoryQuery = `SELECT public_id,ticket_id,actor,field,old_value,new_value,created_at FROM ticket_history WHERE ticket_id=? ORDER BY created_at,public_id`

func (s *sqlitePanelTicketStore) ListTicketHistory(id int64) ([]*TicketHistory, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rows, err := s.db.Query(ticketHistoryQuery, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*TicketHistory{}
	for rows.Next() {
		item := &TicketHistory{}
		if err := rows.Scan(&item.PublicID, &item.TicketID, &item.Actor, &item.Field, &item.OldValue, &item.NewValue, &item.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}
func (pg *PostgresDB) ListTicketHistory(id int64) ([]*TicketHistory, error) {
	ctx, cancel := pg.opCtx()
	defer cancel()
	rows, err := pg.pool.Query(ctx, ticketPostgresQuery(ticketHistoryQuery), id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*TicketHistory{}
	for rows.Next() {
		item := &TicketHistory{}
		if err := rows.Scan(&item.PublicID, &item.TicketID, &item.Actor, &item.Field, &item.OldValue, &item.NewValue, &item.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}
func (s *SQLiteDB) MutatePanelTicket(id int64, m TicketMutation) (*PanelTicket, error) {
	return (&sqlitePanelTicketStore{db: s.db, mu: &s.mu}).MutatePanelTicket(id, m)
}
func (s *SQLiteDB) ListTicketHistory(id int64) ([]*TicketHistory, error) {
	return (&sqlitePanelTicketStore{db: s.db, mu: &s.mu}).ListTicketHistory(id)
}
func (c *ConsoleTicketDB) MutatePanelTicket(id int64, m TicketMutation) (*PanelTicket, error) {
	return c.store.MutatePanelTicket(id, m)
}
func (c *ConsoleTicketDB) ListTicketHistory(id int64) ([]*TicketHistory, error) {
	return c.store.ListTicketHistory(id)
}

var (
	_ TicketWorkflowStore = (*SQLiteDB)(nil)
	_ TicketWorkflowStore = (*PostgresDB)(nil)
	_ TicketWorkflowStore = (*ConsoleTicketDB)(nil)
)
