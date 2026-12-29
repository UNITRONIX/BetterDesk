package db

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"

	"github.com/jackc/pgx/v5"
	"github.com/unitronix/betterdesk-server/auth"
)

const NextAccountsMigration = "next_accounts_v2"

func legacyRolePermissionAllowed(role, permission string, overrides map[string]map[string]bool) bool {
	if roleOverrides, ok := overrides[role]; ok {
		if granted, present := roleOverrides[permission]; present {
			return granted
		}
	}
	return auth.RoleHasPermission(role, permission)
}

func legacyRolePanelLevels(role string, overrides map[string]map[string]bool) map[string]int {
	allowed := make(map[string]bool, len(auth.AllPermissions))
	for _, permission := range auth.AllPermissions {
		allowed[permission] = legacyRolePermissionAllowed(role, permission, overrides)
	}
	return auth.PanelLevelsForPermissions(allowed, role == auth.RoleViewer)
}

type PanelAccessPolicy struct {
	ResourceKey string `json:"resource_key"`
	AccessLevel string `json:"access_level"`
}

type AccountMigrationMapping struct {
	OldRole string `json:"old_role"`
	NewRole string `json:"new_role"`
	Count   int    `json:"count"`
}

type AccountMigrationSummary struct {
	Version              string                    `json:"version"`
	Mappings             []AccountMigrationMapping `json:"mappings"`
	NeedsAcknowledgement bool                      `json:"needs_acknowledgement"`
}

type PanelAccessStore interface {
	GetPanelAccessPolicies(subjectType, subjectID string) ([]PanelAccessPolicy, error)
	SetPanelAccessPolicies(subjectType, subjectID string, policies []PanelAccessPolicy) error
	GetAccountMigrationSummary() (*AccountMigrationSummary, error)
	AccountMigrationNoticePending(userID int64, version string) (bool, error)
	AcknowledgeAccountMigration(version string, userID int64) error
	ListUserGroupGUIDsForUser(userID int64) ([]string, error)
}

const nextPanelAccessSchema = `CREATE TABLE IF NOT EXISTS panel_access_policies (
	subject_type TEXT NOT NULL,
	subject_id TEXT NOT NULL,
	resource_key TEXT NOT NULL,
	access_level TEXT NOT NULL DEFAULT 'none',
	updated_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
	PRIMARY KEY (subject_type, subject_id, resource_key)
)`

const nextMigrationNoticeSchema = `CREATE TABLE IF NOT EXISTS migration_notice_acknowledgements (
	version TEXT NOT NULL,
	user_id INTEGER NOT NULL,
	acknowledged_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
	PRIMARY KEY (version, user_id)
)`

func nextAccountStatements(overrides map[string]map[string]bool) []string {
	statements := []string{nextPanelAccessSchema, nextMigrationNoticeSchema}
	levelNames := []string{"none", "read", "write"}
	for _, role := range []string{
		auth.RoleServerAdmin, auth.RoleGlobalAdmin, auth.RoleOperator,
		auth.RoleViewer, auth.RoleGuestIssuer,
	} {
		levels := legacyRolePanelLevels(role, overrides)
		for _, area := range auth.PanelSections {
			level := levels[area.Key]
			if level < 1 {
				continue
			}
			statements = append(statements, fmt.Sprintf(`
				INSERT INTO panel_access_policies (subject_type, subject_id, resource_key, access_level, updated_at)
				SELECT 'user', CAST(u.id AS TEXT), '%s', '%s', CURRENT_TIMESTAMP
				FROM users u
				WHERE u.role = '%s'
				AND NOT EXISTS (
					SELECT 1 FROM panel_access_policies p
					WHERE p.subject_type = 'user' AND p.subject_id = CAST(u.id AS TEXT)
					AND p.resource_key IN ('%s', 'group:%s')
				)
				ON CONFLICT (subject_type, subject_id, resource_key) DO NOTHING`,
				area.Key, levelNames[level], role, area.Key, area.Group))
		}
	}
	statements = append(statements, `UPDATE users SET role = CASE
		WHEN role = 'super_admin' THEN 'admin'
		WHEN role IN ('server_admin', 'global_admin', 'operator', 'viewer', 'guest_issuer') THEN 'user'
		ELSE role END
		WHERE role IN ('super_admin', 'server_admin', 'global_admin', 'operator', 'viewer', 'guest_issuer')`)
	statements = append(statements, `DELETE FROM role_permissions
		WHERE role IN ('super_admin', 'server_admin', 'global_admin', 'operator', 'viewer', 'guest_issuer')`)
	return statements
}

func appendAccountMapping(summary *AccountMigrationSummary, role string, count int) {
	switch role {
	case auth.RoleSuperAdmin, auth.RoleAdmin, auth.RoleServerAdmin, auth.RoleGlobalAdmin,
		auth.RoleOperator, auth.RoleViewer, auth.RoleGuestIssuer, auth.RolePro:
		next := auth.NextAccountRole(role)
		if next == role {
			return
		}
		summary.Mappings = append(summary.Mappings, AccountMigrationMapping{role, next, count})
	}
}

func (s *SQLiteDB) migrateNextAccounts() error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var complete int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM betterdesk_migrations WHERE name = ? AND status = 'complete'`, NextAccountsMigration).Scan(&complete); err != nil {
		return err
	}
	if complete > 0 {
		if _, err := tx.Exec(nextPanelAccessSchema); err != nil {
			return err
		}
		if _, err := tx.Exec(nextMigrationNoticeSchema); err != nil {
			return err
		}
		return tx.Commit()
	}
	summary := AccountMigrationSummary{Version: NextAccountsMigration, Mappings: []AccountMigrationMapping{}}
	rows, err := tx.Query(`SELECT role, COUNT(*) FROM users GROUP BY role ORDER BY role`)
	if err != nil {
		return err
	}
	for rows.Next() {
		var role string
		var count int
		if err := rows.Scan(&role, &count); err != nil {
			rows.Close()
			return err
		}
		appendAccountMapping(&summary, role, count)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	overrides := map[string]map[string]bool{}
	overrideRows, err := tx.Query(`SELECT role, permission, granted FROM role_permissions`)
	if err != nil {
		return err
	}
	for overrideRows.Next() {
		var role, permission string
		var granted bool
		if err := overrideRows.Scan(&role, &permission, &granted); err != nil {
			overrideRows.Close()
			return err
		}
		if overrides[role] == nil {
			overrides[role] = map[string]bool{}
		}
		overrides[role][permission] = granted
	}
	err = overrideRows.Err()
	overrideRows.Close()
	if err != nil {
		return err
	}
	for _, statement := range nextAccountStatements(overrides) {
		if _, err := tx.Exec(statement); err != nil {
			return fmt.Errorf("db: Next account migration: %w", err)
		}
	}
	details, err := json.Marshal(summary)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT INTO betterdesk_migrations (name, status, details) VALUES (?, 'complete', ?)
		ON CONFLICT(name) DO UPDATE SET status = 'complete', details = excluded.details, completed_at = CURRENT_TIMESTAMP`, NextAccountsMigration, string(details)); err != nil {
		return err
	}
	return tx.Commit()
}

func (pg *PostgresDB) migrateNextAccounts() error {
	ctx, cancel := pg.opCtx()
	defer cancel()
	tx, err := pg.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext($1))`, NextAccountsMigration); err != nil {
		return err
	}
	var complete int
	if err := tx.QueryRow(ctx, `SELECT COUNT(*) FROM betterdesk_migrations WHERE name = $1 AND status = 'complete'`, NextAccountsMigration).Scan(&complete); err != nil {
		return err
	}
	if complete > 0 {
		if _, err := tx.Exec(ctx, nextPanelAccessSchema); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, nextMigrationNoticeSchema); err != nil {
			return err
		}
		return tx.Commit(ctx)
	}
	summary := AccountMigrationSummary{Version: NextAccountsMigration, Mappings: []AccountMigrationMapping{}}
	rows, err := tx.Query(ctx, `SELECT role, COUNT(*) FROM users GROUP BY role ORDER BY role`)
	if err != nil {
		return err
	}
	for rows.Next() {
		var role string
		var count int
		if err := rows.Scan(&role, &count); err != nil {
			rows.Close()
			return err
		}
		appendAccountMapping(&summary, role, count)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	overrides := map[string]map[string]bool{}
	overrideRows, err := tx.Query(ctx, `SELECT role, permission, granted FROM role_permissions`)
	if err != nil {
		return err
	}
	for overrideRows.Next() {
		var role, permission string
		var granted bool
		if err := overrideRows.Scan(&role, &permission, &granted); err != nil {
			overrideRows.Close()
			return err
		}
		if overrides[role] == nil {
			overrides[role] = map[string]bool{}
		}
		overrides[role][permission] = granted
	}
	err = overrideRows.Err()
	overrideRows.Close()
	if err != nil {
		return err
	}
	for _, statement := range nextAccountStatements(overrides) {
		if _, err := tx.Exec(ctx, statement); err != nil {
			return fmt.Errorf("db: Next account migration: %w", err)
		}
	}
	details, err := json.Marshal(summary)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO betterdesk_migrations (name, status, details) VALUES ($1, 'complete', $2)
		ON CONFLICT(name) DO UPDATE SET status = 'complete', details = excluded.details, completed_at = CURRENT_TIMESTAMP`, NextAccountsMigration, string(details)); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s *SQLiteDB) GetPanelAccessPolicies(subjectType, subjectID string) ([]PanelAccessPolicy, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rows, err := s.db.Query(`SELECT resource_key, access_level FROM panel_access_policies WHERE subject_type = ? AND subject_id = ? ORDER BY resource_key`, subjectType, subjectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []PanelAccessPolicy{}
	for rows.Next() {
		var policy PanelAccessPolicy
		if err := rows.Scan(&policy.ResourceKey, &policy.AccessLevel); err != nil {
			return nil, err
		}
		out = append(out, policy)
	}
	return out, rows.Err()
}

func (pg *PostgresDB) GetPanelAccessPolicies(subjectType, subjectID string) ([]PanelAccessPolicy, error) {
	ctx, cancel := pg.opCtx()
	defer cancel()
	rows, err := pg.pool.Query(ctx, `SELECT resource_key, access_level FROM panel_access_policies WHERE subject_type = $1 AND subject_id = $2 ORDER BY resource_key`, subjectType, subjectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []PanelAccessPolicy{}
	for rows.Next() {
		var policy PanelAccessPolicy
		if err := rows.Scan(&policy.ResourceKey, &policy.AccessLevel); err != nil {
			return nil, err
		}
		out = append(out, policy)
	}
	return out, rows.Err()
}

func (s *SQLiteDB) SetPanelAccessPolicies(subjectType, subjectID string, policies []PanelAccessPolicy) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM panel_access_policies WHERE subject_type = ? AND subject_id = ?`, subjectType, subjectID); err != nil {
		return err
	}
	for _, policy := range policies {
		if _, err := tx.Exec(`INSERT INTO panel_access_policies (subject_type, subject_id, resource_key, access_level) VALUES (?, ?, ?, ?)`, subjectType, subjectID, policy.ResourceKey, policy.AccessLevel); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (pg *PostgresDB) SetPanelAccessPolicies(subjectType, subjectID string, policies []PanelAccessPolicy) error {
	ctx, cancel := pg.opCtx()
	defer cancel()
	tx, err := pg.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `DELETE FROM panel_access_policies WHERE subject_type = $1 AND subject_id = $2`, subjectType, subjectID); err != nil {
		return err
	}
	for _, policy := range policies {
		if _, err := tx.Exec(ctx, `INSERT INTO panel_access_policies (subject_type, subject_id, resource_key, access_level) VALUES ($1, $2, $3, $4)`, subjectType, subjectID, policy.ResourceKey, policy.AccessLevel); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

func (s *SQLiteDB) GetAccountMigrationSummary() (*AccountMigrationSummary, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var details string
	if err := s.db.QueryRow(`SELECT details FROM betterdesk_migrations WHERE name = ? AND status = 'complete'`, NextAccountsMigration).Scan(&details); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	var summary AccountMigrationSummary
	if err := json.Unmarshal([]byte(details), &summary); err != nil {
		return nil, err
	}
	return &summary, nil
}

func (pg *PostgresDB) GetAccountMigrationSummary() (*AccountMigrationSummary, error) {
	ctx, cancel := pg.opCtx()
	defer cancel()
	var details string
	if err := pg.pool.QueryRow(ctx, `SELECT details FROM betterdesk_migrations WHERE name = $1 AND status = 'complete'`, NextAccountsMigration).Scan(&details); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	var summary AccountMigrationSummary
	if err := json.Unmarshal([]byte(details), &summary); err != nil {
		return nil, err
	}
	return &summary, nil
}

func (s *SQLiteDB) ListUserGroupGUIDsForUser(userID int64) ([]string, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rows, err := s.db.Query(`
		SELECT ug.guid FROM user_groups ug
		INNER JOIN user_group_members ugm ON ug.id = ugm.user_group_id
		WHERE ugm.user_id = ?
		ORDER BY ug.name ASC`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var guids []string
	for rows.Next() {
		var guid string
		if err := rows.Scan(&guid); err != nil {
			return nil, err
		}
		if guid != "" {
			guids = append(guids, guid)
		}
	}
	return guids, rows.Err()
}

func (s *SQLiteDB) AccountMigrationNoticePending(userID int64, version string) (bool, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var pending int
	err := s.db.QueryRow(`
		SELECT COUNT(*) FROM users u
		INNER JOIN betterdesk_migrations m ON m.name = ? AND m.status = 'complete'
		WHERE u.id = ?
		AND u.created_at <= m.completed_at
		AND NOT EXISTS (
			SELECT 1 FROM migration_notice_acknowledgements a
			WHERE a.version = m.name AND a.user_id = u.id
		)`, version, userID).Scan(&pending)
	return pending > 0, err
}

func (s *SQLiteDB) AcknowledgeAccountMigration(version string, userID int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`INSERT INTO migration_notice_acknowledgements (version, user_id)
		VALUES (?, ?) ON CONFLICT(version, user_id) DO NOTHING`, version, userID)
	return err
}

func (pg *PostgresDB) AccountMigrationNoticePending(userID int64, version string) (bool, error) {
	ctx, cancel := pg.opCtx()
	defer cancel()
	var pending int
	err := pg.pool.QueryRow(ctx, `
		SELECT COUNT(*) FROM users u
		INNER JOIN betterdesk_migrations m ON m.name = $1 AND m.status = 'complete'
		WHERE u.id = $2
		AND u.created_at <= m.completed_at
		AND NOT EXISTS (
			SELECT 1 FROM migration_notice_acknowledgements a
			WHERE a.version = m.name AND a.user_id = u.id
		)`, version, userID).Scan(&pending)
	return pending > 0, err
}

func (pg *PostgresDB) AcknowledgeAccountMigration(version string, userID int64) error {
	ctx, cancel := pg.opCtx()
	defer cancel()
	_, err := pg.pool.Exec(ctx, `INSERT INTO migration_notice_acknowledgements (version, user_id)
		VALUES ($1, $2) ON CONFLICT(version, user_id) DO NOTHING`, version, userID)
	return err
}

func UserSectionLevels(user *User, policies []PanelAccessPolicy) map[string]int {
	levels := make(map[string]int, len(auth.PanelSections))
	for _, area := range auth.PanelSections {
		if auth.IsSuperAdminRole(user.Role) {
			levels[area.Key] = 2
		}
	}
	if user.Role != auth.RoleUser {
		return levels
	}
	direct := map[string]int{}
	for _, policy := range policies {
		direct[policy.ResourceKey] = auth.AccessRank(policy.AccessLevel)
	}
	for _, area := range auth.PanelSections {
		if level, ok := direct[area.Key]; ok {
			levels[area.Key] = level
		} else {
			levels[area.Key] = direct["group:"+area.Group]
		}
	}
	return levels
}

func UserPolicyID(user *User) string { return strconv.FormatInt(user.ID, 10) }
