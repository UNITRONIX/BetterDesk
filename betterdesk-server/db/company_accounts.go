package db

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

const NextCompanyAccountsMigration = "next_company_accounts_v1"

var (
	ErrAccountSeatLimit       = errors.New("account seat limit exceeded")
	ErrCompanyAccountNotFound = errors.New("company account not found")
)

type CompanyAccount struct {
	UserID      int64  `json:"user_id"`
	CompanyGUID string `json:"company_guid"`
	Username    string `json:"username"`
	FirstName   string `json:"first_name"`
	LastName    string `json:"last_name"`
	Email       string `json:"email"`
	CompanyRole string `json:"company_role"`
	OverLimit   bool   `json:"over_limit"`
	CreatedBy   string `json:"created_by"`
}

type CompanyAccountInput struct {
	CompanyAccount
	AccountSeatLimit    int
	AccountCount        int
	ExistingCompanyGUID string
	PasswordHash        string
	MustChangePassword  bool
	AllowOverLimit      bool
}

type CompanyAccountStore interface {
	ListCompanyAccounts(companyGUID string) ([]*CompanyAccount, error)
	GetCompanyAccount(userID int64) (*CompanyAccount, error)
	CreateCompanyAccount(*CompanyAccountInput) error
	UpdateCompanyAccount(*CompanyAccountInput) error
	ResetCompanyAccountPassword(userID int64, companyGUID, passwordHash string, mustChange bool) error
	DisableCompanyAccount(userID int64, companyGUID string) error
	GetUserMustChangePassword(userID int64) (bool, error)
}

var (
	_ CompanyAccountStore = (*SQLiteDB)(nil)
	_ CompanyAccountStore = (*PostgresDB)(nil)
)

const companyAccountsSchema = `CREATE TABLE IF NOT EXISTS company_accounts (
	company_guid TEXT NOT NULL REFERENCES company_groups(guid) ON DELETE CASCADE,
	user_id BIGINT PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
	username TEXT NOT NULL,
	company_role TEXT NOT NULL DEFAULT 'user' CHECK(company_role IN ('user', 'manager')),
	over_limit INTEGER NOT NULL DEFAULT 0,
	created_by TEXT NOT NULL DEFAULT '',
	created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
	updated_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP
)`

var companyAccountColumns = []struct{ table, name, definition string }{
	{"company_groups", "account_seat_limit", "INTEGER NOT NULL DEFAULT 0"},
	{"users", "must_change_password", "INTEGER NOT NULL DEFAULT 0"},
	{"helpdesk_client_sessions", "requires_password_change", "INTEGER NOT NULL DEFAULT 0"},
	{"tickets", "company_guid", "TEXT NOT NULL DEFAULT ''"},
	{"tickets", "preferred_from", "TEXT NOT NULL DEFAULT ''"},
	{"tickets", "preferred_to", "TEXT NOT NULL DEFAULT ''"},
	{"ticket_comments", "public_id", "TEXT NOT NULL DEFAULT ''"},
	{"ticket_comments", "author_kind", "TEXT NOT NULL DEFAULT 'customer'"},
	{"ticket_comments", "company_guid", "TEXT NOT NULL DEFAULT ''"},
	{"ticket_attachments", "public_id", "TEXT NOT NULL DEFAULT ''"},
	{"ticket_attachments", "company_guid", "TEXT NOT NULL DEFAULT ''"},
	{"ticket_attachments", "message_id", "BIGINT"},
	{"ticket_attachments", "checksum", "TEXT NOT NULL DEFAULT ''"},
}

var companyAccountIndexes = []string{
	`CREATE INDEX IF NOT EXISTS idx_company_accounts_company ON company_accounts(company_guid, company_role)`,
	`CREATE UNIQUE INDEX IF NOT EXISTS idx_ticket_comments_public_id ON ticket_comments(public_id) WHERE public_id <> ''`,
	`CREATE UNIQUE INDEX IF NOT EXISTS idx_ticket_attachments_public_id ON ticket_attachments(public_id) WHERE public_id <> ''`,
	`CREATE INDEX IF NOT EXISTS idx_tickets_company ON tickets(company_guid, created_by)`,
}

func legacyHelpdeskCompany() string {
	slug := strings.ToLower(strings.TrimSpace(os.Getenv("HELPDESK_CLIENT_COMPANY")))
	if slug == "" {
		if tenants := strings.TrimSpace(os.Getenv("HELPDESK_CLIENT_TENANTS")); tenants != "" {
			entry := strings.SplitN(tenants, ",", 2)[0]
			slug = strings.ToLower(strings.TrimSpace(strings.SplitN(strings.SplitN(entry, ":", 2)[0], "=", 2)[0]))
		}
		if slug == "" {
			slug = "default"
		}
	}
	return slug
}

func (s *SQLiteDB) migrateNextCompanyAccounts() error {
	if _, err := s.db.Exec(helpdeskClientSessionsSQLiteDDL); err != nil {
		return err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, col := range companyAccountColumns {
		rows, err := tx.Query("PRAGMA table_info(" + col.table + ")")
		if err != nil {
			return err
		}
		found := false
		for rows.Next() {
			var cid, notnull, pk int
			var name, typ string
			var def any
			if err := rows.Scan(&cid, &name, &typ, &notnull, &def, &pk); err != nil {
				rows.Close()
				return err
			}
			found = found || name == col.name
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return err
		}
		if !found {
			if _, err := tx.Exec("ALTER TABLE " + col.table + " ADD COLUMN " + col.name + " " + col.definition); err != nil {
				return err
			}
		}
	}
	if _, err := tx.Exec(companyAccountsSchema); err != nil {
		return err
	}
	var complete int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM betterdesk_migrations WHERE name = ? AND status = 'complete'`, NextCompanyAccountsMigration).Scan(&complete); err != nil {
		return err
	}
	if complete == 0 {
		var legacyCount int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM users WHERE role = 'helpdesk'`).Scan(&legacyCount); err != nil {
			return err
		}
		if legacyCount > 0 {
			var guid string
			err := tx.QueryRow(`SELECT guid FROM company_groups WHERE slug = ?`, legacyHelpdeskCompany()).Scan(&guid)
			if errors.Is(err, sql.ErrNoRows) {
				guid = uuid.New().String()
				if _, err := tx.Exec(`INSERT INTO device_groups (guid,name,source_type) VALUES (?,?,'company')`, guid, legacyHelpdeskCompany()); err != nil {
					return err
				}
				if _, err := tx.Exec(`INSERT INTO company_groups (guid,slug,name) VALUES (?,?,?)`, guid, legacyHelpdeskCompany(), legacyHelpdeskCompany()); err != nil {
					return err
				}
			} else if err != nil {
				return err
			}
		}
		if _, err := tx.Exec(`INSERT INTO company_accounts (company_guid, user_id, username)
			SELECT cg.guid, u.id, u.username FROM users u JOIN company_groups cg ON cg.slug = ?
			WHERE u.role = 'helpdesk' ON CONFLICT(user_id) DO NOTHING`, legacyHelpdeskCompany()); err != nil {
			return err
		}
		if _, err := tx.Exec(`UPDATE tickets SET company_guid = COALESCE((SELECT company_guid FROM company_accounts ca WHERE ca.username = tickets.created_by), '') WHERE company_guid = ''`); err != nil {
			return err
		}
		for _, table := range []string{"ticket_comments", "ticket_attachments"} {
			rows, err := tx.Query("SELECT id FROM " + table + " WHERE public_id = ''")
			if err != nil {
				return err
			}
			var ids []int64
			for rows.Next() {
				var id int64
				if err := rows.Scan(&id); err != nil {
					rows.Close()
					return err
				}
				ids = append(ids, id)
			}
			err = rows.Err()
			rows.Close()
			if err != nil {
				return err
			}
			for _, id := range ids {
				if _, err := tx.Exec("UPDATE "+table+" SET public_id = ? WHERE id = ?", uuid.New().String(), id); err != nil {
					return err
				}
			}
		}
		if _, err := tx.Exec(`INSERT INTO betterdesk_migrations (name, status, details) VALUES (?, 'complete', ?)`, NextCompanyAccountsMigration, companyAccountMigrationDetails()); err != nil {
			return err
		}
	}
	for _, stmt := range companyAccountIndexes {
		if _, err := tx.Exec(stmt); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func companyAccountMigrationDetails() string {
	data, _ := json.Marshal(map[string]string{"version": NextCompanyAccountsMigration, "legacy_company": legacyHelpdeskCompany()})
	return string(data)
}

func (pg *PostgresDB) migrateNextCompanyAccounts() error {
	if err := pg.EnsureHelpdeskClientSessionsSchema(); err != nil {
		return err
	}
	ctx, cancel := pg.opCtx()
	defer cancel()
	tx, err := pg.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext($1))`, NextCompanyAccountsMigration); err != nil {
		return err
	}
	for _, col := range companyAccountColumns {
		if _, err := tx.Exec(ctx, "ALTER TABLE "+col.table+" ADD COLUMN IF NOT EXISTS "+col.name+" "+col.definition); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(ctx, companyAccountsSchema); err != nil {
		return err
	}
	var complete int
	if err := tx.QueryRow(ctx, `SELECT COUNT(*) FROM betterdesk_migrations WHERE name = $1 AND status = 'complete'`, NextCompanyAccountsMigration).Scan(&complete); err != nil {
		return err
	}
	if complete == 0 {
		var legacyCount int
		if err := tx.QueryRow(ctx, `SELECT COUNT(*) FROM users WHERE role = 'helpdesk'`).Scan(&legacyCount); err != nil {
			return err
		}
		if legacyCount > 0 {
			var guid string
			err := tx.QueryRow(ctx, `SELECT guid FROM company_groups WHERE slug = $1`, legacyHelpdeskCompany()).Scan(&guid)
			if errors.Is(err, pgx.ErrNoRows) {
				guid = uuid.New().String()
				if _, err := tx.Exec(ctx, `INSERT INTO device_groups (guid,name,source_type) VALUES ($1,$2,'company')`, guid, legacyHelpdeskCompany()); err != nil {
					return err
				}
				if _, err := tx.Exec(ctx, `INSERT INTO company_groups (guid,slug,name) VALUES ($1,$2,$3)`, guid, legacyHelpdeskCompany(), legacyHelpdeskCompany()); err != nil {
					return err
				}
			} else if err != nil {
				return err
			}
		}
		if _, err := tx.Exec(ctx, `INSERT INTO company_accounts (company_guid, user_id, username)
			SELECT cg.guid, u.id, u.username FROM users u JOIN company_groups cg ON cg.slug = $1
			WHERE u.role = 'helpdesk' ON CONFLICT(user_id) DO NOTHING`, legacyHelpdeskCompany()); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE tickets SET company_guid = COALESCE((SELECT company_guid FROM company_accounts ca WHERE ca.username = tickets.created_by), '') WHERE company_guid = ''`); err != nil {
			return err
		}
		for _, table := range []string{"ticket_comments", "ticket_attachments"} {
			rows, err := tx.Query(ctx, "SELECT id FROM "+table+" WHERE public_id = ''")
			if err != nil {
				return err
			}
			var ids []int64
			for rows.Next() {
				var id int64
				if err := rows.Scan(&id); err != nil {
					rows.Close()
					return err
				}
				ids = append(ids, id)
			}
			err = rows.Err()
			rows.Close()
			if err != nil {
				return err
			}
			for _, id := range ids {
				if _, err := tx.Exec(ctx, "UPDATE "+table+" SET public_id = $1 WHERE id = $2", uuid.New().String(), id); err != nil {
					return err
				}
			}
		}
		if _, err := tx.Exec(ctx, `INSERT INTO betterdesk_migrations (name, status, details) VALUES ($1, 'complete', $2)`, NextCompanyAccountsMigration, companyAccountMigrationDetails()); err != nil {
			return err
		}
	}
	for _, stmt := range companyAccountIndexes {
		if _, err := tx.Exec(ctx, stmt); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

const companyAccountSelect = `SELECT ca.user_id, ca.company_guid, ca.username, COALESCE(u.first_name, ''), COALESCE(u.last_name, ''), COALESCE(u.email, ''), ca.company_role, ca.over_limit, ca.created_by FROM company_accounts ca JOIN users u ON u.id = ca.user_id`

func scanCompanyAccount(row interface{ Scan(...any) error }) (*CompanyAccount, error) {
	a := &CompanyAccount{}
	var over int
	err := row.Scan(&a.UserID, &a.CompanyGUID, &a.Username, &a.FirstName, &a.LastName, &a.Email, &a.CompanyRole, &over, &a.CreatedBy)
	if errors.Is(err, sql.ErrNoRows) || errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	a.OverLimit = over != 0
	return a, err
}

func (s *SQLiteDB) ListCompanyAccounts(guid string) ([]*CompanyAccount, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rows, err := s.db.Query(companyAccountSelect+` WHERE ca.company_guid = ? ORDER BY ca.username`, guid)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*CompanyAccount{}
	for rows.Next() {
		a, err := scanCompanyAccount(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}
func (pg *PostgresDB) ListCompanyAccounts(guid string) ([]*CompanyAccount, error) {
	ctx, cancel := pg.opCtx()
	defer cancel()
	rows, err := pg.pool.Query(ctx, companyAccountSelect+` WHERE ca.company_guid = $1 ORDER BY ca.username`, guid)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*CompanyAccount{}
	for rows.Next() {
		a, err := scanCompanyAccount(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}
func (s *SQLiteDB) GetCompanyAccount(id int64) (*CompanyAccount, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return scanCompanyAccount(s.db.QueryRow(companyAccountSelect+` WHERE ca.user_id = ?`, id))
}
func (pg *PostgresDB) GetCompanyAccount(id int64) (*CompanyAccount, error) {
	ctx, cancel := pg.opCtx()
	defer cancel()
	return scanCompanyAccount(pg.pool.QueryRow(ctx, companyAccountSelect+` WHERE ca.user_id = $1`, id))
}

func flagInt(value bool) int {
	if value {
		return 1
	}
	return 0
}

func (s *SQLiteDB) CreateCompanyAccount(a *CompanyAccountInput) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var limit, count int
	// Take the SQLite write lock before counting seats, including across connections.
	if _, err := tx.Exec(`UPDATE company_groups SET account_seat_limit = account_seat_limit WHERE guid = ?`, a.CompanyGUID); err != nil {
		return err
	}
	if err := tx.QueryRow(`SELECT account_seat_limit, (SELECT COUNT(*) FROM company_accounts WHERE company_guid = ?) FROM company_groups WHERE guid = ?`, a.CompanyGUID, a.CompanyGUID).Scan(&limit, &count); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrCompanyGroupNotFound
		}
		return err
	}
	a.AccountSeatLimit, a.AccountCount = limit, count+1
	a.OverLimit = limit > 0 && count >= limit
	if a.OverLimit && !a.AllowOverLimit {
		return ErrAccountSeatLimit
	}
	res, err := tx.Exec(`INSERT INTO users (username, password_hash, role, auth_provider, first_name, last_name, email, must_change_password) VALUES (?, ?, 'helpdesk', 'local', ?, ?, ?, ?)`, a.Username, a.PasswordHash, a.FirstName, a.LastName, a.Email, flagInt(a.MustChangePassword))
	if err != nil {
		return err
	}
	a.UserID, err = res.LastInsertId()
	if err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT INTO company_accounts (company_guid, user_id, username, company_role, over_limit, created_by) VALUES (?, ?, ?, ?, ?, ?)`, a.CompanyGUID, a.UserID, a.Username, a.CompanyRole, flagInt(a.OverLimit), a.CreatedBy); err != nil {
		return err
	}
	return tx.Commit()
}
func (pg *PostgresDB) CreateCompanyAccount(a *CompanyAccountInput) error {
	ctx, cancel := pg.opCtx()
	defer cancel()
	tx, err := pg.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var limit, count int
	if err := tx.QueryRow(ctx, `SELECT account_seat_limit FROM company_groups WHERE guid = $1 FOR UPDATE`, a.CompanyGUID).Scan(&limit); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrCompanyGroupNotFound
		}
		return err
	}
	if err := tx.QueryRow(ctx, `SELECT COUNT(*) FROM company_accounts WHERE company_guid = $1`, a.CompanyGUID).Scan(&count); err != nil {
		return err
	}
	a.AccountSeatLimit, a.AccountCount = limit, count+1
	a.OverLimit = limit > 0 && count >= limit
	if a.OverLimit && !a.AllowOverLimit {
		return ErrAccountSeatLimit
	}
	if err := tx.QueryRow(ctx, `INSERT INTO users (username, password_hash, role, auth_provider, first_name, last_name, email, must_change_password) VALUES ($1, $2, 'helpdesk', 'local', $3, $4, $5, $6) RETURNING id`, a.Username, a.PasswordHash, a.FirstName, a.LastName, a.Email, flagInt(a.MustChangePassword)).Scan(&a.UserID); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO company_accounts (company_guid, user_id, username, company_role, over_limit, created_by) VALUES ($1, $2, $3, $4, $5, $6)`, a.CompanyGUID, a.UserID, a.Username, a.CompanyRole, flagInt(a.OverLimit), a.CreatedBy); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s *SQLiteDB) UpdateCompanyAccount(a *CompanyAccountInput) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`UPDATE company_groups SET account_seat_limit = account_seat_limit WHERE guid = ?`, a.CompanyGUID); err != nil {
		return err
	}
	var previous string
	if err := tx.QueryRow(`SELECT company_guid FROM company_accounts WHERE user_id = ?`, a.UserID).Scan(&previous); err != nil {
		return ErrCompanyAccountNotFound
	}
	var limit, count int
	if err := tx.QueryRow(`SELECT account_seat_limit, (SELECT COUNT(*) FROM company_accounts WHERE company_guid = ? AND user_id <> ?) FROM company_groups WHERE guid = ?`, a.CompanyGUID, a.UserID, a.CompanyGUID).Scan(&limit, &count); err != nil {
		return err
	}
	a.AccountSeatLimit, a.AccountCount = limit, count+1
	a.OverLimit = limit > 0 && count >= limit
	if a.ExistingCompanyGUID != "" && previous != a.ExistingCompanyGUID {
		return ErrCompanyAccountNotFound
	}
	if previous != a.CompanyGUID && a.OverLimit && !a.AllowOverLimit {
		return ErrAccountSeatLimit
	}
	if _, err := tx.Exec(`UPDATE users SET first_name = ?, last_name = ?, email = ? WHERE id = ?`, a.FirstName, a.LastName, a.Email, a.UserID); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE company_accounts SET company_guid = ?, company_role = ?, over_limit = ?, updated_at = CURRENT_TIMESTAMP WHERE user_id = ?`, a.CompanyGUID, a.CompanyRole, flagInt(a.OverLimit), a.UserID); err != nil {
		return err
	}
	if previous != a.CompanyGUID {
		if _, err := tx.Exec(`DELETE FROM helpdesk_client_sessions WHERE username = (SELECT username FROM users WHERE id = ?)`, a.UserID); err != nil {
			return err
		}
	}
	return tx.Commit()
}
func (pg *PostgresDB) UpdateCompanyAccount(a *CompanyAccountInput) error {
	ctx, cancel := pg.opCtx()
	defer cancel()
	tx, err := pg.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var limit, count int
	if err := tx.QueryRow(ctx, `SELECT account_seat_limit FROM company_groups WHERE guid = $1 FOR UPDATE`, a.CompanyGUID).Scan(&limit); err != nil {
		return err
	}
	var previous string
	if err := tx.QueryRow(ctx, `SELECT company_guid FROM company_accounts WHERE user_id = $1 FOR UPDATE`, a.UserID).Scan(&previous); err != nil {
		return ErrCompanyAccountNotFound
	}
	if err := tx.QueryRow(ctx, `SELECT COUNT(*) FROM company_accounts WHERE company_guid = $1 AND user_id <> $2`, a.CompanyGUID, a.UserID).Scan(&count); err != nil {
		return err
	}
	a.AccountSeatLimit, a.AccountCount = limit, count+1
	a.OverLimit = limit > 0 && count >= limit
	if a.ExistingCompanyGUID != "" && previous != a.ExistingCompanyGUID {
		return ErrCompanyAccountNotFound
	}
	if previous != a.CompanyGUID && a.OverLimit && !a.AllowOverLimit {
		return ErrAccountSeatLimit
	}
	if _, err := tx.Exec(ctx, `UPDATE users SET first_name = $1, last_name = $2, email = $3 WHERE id = $4`, a.FirstName, a.LastName, a.Email, a.UserID); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE company_accounts SET company_guid = $1, company_role = $2, over_limit = $3, updated_at = CURRENT_TIMESTAMP WHERE user_id = $4`, a.CompanyGUID, a.CompanyRole, flagInt(a.OverLimit), a.UserID); err != nil {
		return err
	}
	if previous != a.CompanyGUID {
		if _, err := tx.Exec(ctx, `DELETE FROM helpdesk_client_sessions WHERE username = (SELECT username FROM users WHERE id = $1)`, a.UserID); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

func (s *SQLiteDB) ResetCompanyAccountPassword(id int64, companyGUID, hash string, must bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.Exec(`UPDATE users SET password_hash = ?, must_change_password = ? WHERE id = ? AND role = 'helpdesk' AND EXISTS (SELECT 1 FROM company_accounts WHERE user_id = users.id AND company_guid = ?)`, hash, flagInt(must), id, companyGUID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrCompanyAccountNotFound
	}
	if _, err := tx.Exec(`DELETE FROM helpdesk_client_sessions WHERE username = (SELECT username FROM users WHERE id = ?)`, id); err != nil {
		return err
	}
	return tx.Commit()
}
func (pg *PostgresDB) ResetCompanyAccountPassword(id int64, companyGUID, hash string, must bool) error {
	ctx, cancel := pg.opCtx()
	defer cancel()
	tx, err := pg.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	res, err := tx.Exec(ctx, `UPDATE users SET password_hash = $1, must_change_password = $2 WHERE id = $3 AND role = 'helpdesk' AND EXISTS (SELECT 1 FROM company_accounts WHERE user_id = users.id AND company_guid = $4)`, hash, flagInt(must), id, companyGUID)
	if err != nil {
		return err
	}
	if res.RowsAffected() == 0 {
		return ErrCompanyAccountNotFound
	}
	if _, err := tx.Exec(ctx, `DELETE FROM helpdesk_client_sessions WHERE username = (SELECT username FROM users WHERE id = $1)`, id); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
func (s *SQLiteDB) DisableCompanyAccount(id int64, companyGUID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM helpdesk_client_sessions WHERE username = (SELECT username FROM company_accounts WHERE user_id = ?)`, id); err != nil {
		return err
	}
	res, err := tx.Exec(`DELETE FROM company_accounts WHERE user_id = ? AND company_guid = ?`, id, companyGUID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrCompanyAccountNotFound
	}
	return tx.Commit()
}
func (pg *PostgresDB) DisableCompanyAccount(id int64, companyGUID string) error {
	ctx, cancel := pg.opCtx()
	defer cancel()
	tx, err := pg.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `DELETE FROM helpdesk_client_sessions WHERE username = (SELECT username FROM company_accounts WHERE user_id = $1)`, id); err != nil {
		return err
	}
	res, err := tx.Exec(ctx, `DELETE FROM company_accounts WHERE user_id = $1 AND company_guid = $2`, id, companyGUID)
	if err != nil {
		return err
	}
	if res.RowsAffected() == 0 {
		return ErrCompanyAccountNotFound
	}
	return tx.Commit(ctx)
}
func (s *SQLiteDB) GetUserMustChangePassword(id int64) (bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var flag int
	err := s.db.QueryRow(`SELECT must_change_password FROM users WHERE id = ?`, id).Scan(&flag)
	return flag != 0, err
}
func (pg *PostgresDB) GetUserMustChangePassword(id int64) (bool, error) {
	ctx, cancel := pg.opCtx()
	defer cancel()
	var flag int
	err := pg.pool.QueryRow(ctx, `SELECT must_change_password FROM users WHERE id = $1`, id).Scan(&flag)
	return flag != 0, err
}

func ValidateCompanyAccountInput(a *CompanyAccountInput) error {
	if a.CompanyGUID == "" || (a.CompanyRole != "user" && a.CompanyRole != "manager") {
		return fmt.Errorf("invalid company account")
	}
	return nil
}
