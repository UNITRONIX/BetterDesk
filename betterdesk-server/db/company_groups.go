package db

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// Company groups are the Next 4.0 tenant groups: a device group carrying a
// company slug, an optional organization link, a seat limit and one active
// hashed download token. The plaintext token only ever exists in the admin
// response that created or rotated it; the database stores its SHA-256 hash.
const NextCompanyGroupsMigration = "next_company_groups_v1"

var (
	ErrCompanyGroupNotFound = errors.New("company group not found")
	ErrCompanyGroupConflict = errors.New("company group conflict")
)

type CompanyGroup struct {
	GUID             string `json:"guid"`
	OrganizationID   string `json:"organization_id,omitempty"`
	Slug             string `json:"slug"`
	Name             string `json:"name"`
	Note             string `json:"note,omitempty"`
	SeatLimit        int    `json:"seat_limit"`
	AccountSeatLimit int    `json:"account_seat_limit"`
	AccountCount     int    `json:"account_count"`
	DeviceCount      int    `json:"device_count"`
	TokenActive      bool   `json:"token_active"`
	TokenUpdatedAt   string `json:"token_updated_at,omitempty"`
	CreatedAt        string `json:"created_at,omitempty"`
	UpdatedAt        string `json:"updated_at,omitempty"`
	TokenHash        string `json:"-"`
}

type CompanyGroupMigrationSummary struct {
	Version       string `json:"version"`
	CompanyGroups int    `json:"company_groups"`
	Devices       int    `json:"devices"`
}

type CompanyGroupStore interface {
	ListCompanyGroups() ([]*CompanyGroup, error)
	GetCompanyGroup(guid string) (*CompanyGroup, error)
	GetCompanyGroupBySlug(slug string) (*CompanyGroup, error)
	GetCompanyGroupByOrganization(orgID string) (*CompanyGroup, error)
	GetCompanyGroupByTokenHash(hash string) (*CompanyGroup, error)
	GetCompanyGroupForDevice(deviceID string) (*CompanyGroup, error)
	CreateCompanyGroup(g *CompanyGroup, tokenHash string) error
	UpdateCompanyGroup(g *CompanyGroup) error
	DeleteCompanyGroup(guid string) error
	SetCompanyGroupToken(guid, tokenHash string) error
	ReserveCompanyGroupDevice(guid, deviceID string) (added bool, overLimit bool, err error)
	AddCompanyGroupDevice(guid, deviceID string) error
	RemoveCompanyGroupDevice(guid, deviceID string) error
	ListCompanyGroupDevices(guid string) ([]string, error)
	CountCompanyGroupDevices(guid string) (int, error)
}

var (
	_ CompanyGroupStore = (*SQLiteDB)(nil)
	_ CompanyGroupStore = (*PostgresDB)(nil)
)

// HashCompanyGroupToken returns the hex SHA-256 hash stored for a download token.
func HashCompanyGroupToken(token string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(token)))
	return hex.EncodeToString(sum[:])
}

const companyGroupSQLiteSchema = `CREATE TABLE IF NOT EXISTS company_groups (
	guid TEXT PRIMARY KEY,
	organization_id TEXT NOT NULL DEFAULT '',
	slug TEXT UNIQUE NOT NULL,
	name TEXT NOT NULL,
	note TEXT NOT NULL DEFAULT '',
	seat_limit INTEGER NOT NULL DEFAULT 0,
	token_hash TEXT NOT NULL DEFAULT '',
	token_updated_at TEXT DEFAULT NULL,
	created_at TEXT DEFAULT (datetime('now')),
	updated_at TEXT DEFAULT (datetime('now'))
)`

var companyGroupSQLiteStatements = []string{
	companyGroupSQLiteSchema,
	`CREATE INDEX IF NOT EXISTS idx_company_groups_token_hash ON company_groups(token_hash) WHERE token_hash <> ''`,
	`CREATE INDEX IF NOT EXISTS idx_company_groups_org ON company_groups(organization_id) WHERE organization_id <> ''`,
}

const companyGroupPostgresSchema = `CREATE TABLE IF NOT EXISTS company_groups (
	guid TEXT PRIMARY KEY,
	organization_id TEXT NOT NULL DEFAULT '',
	slug TEXT UNIQUE NOT NULL,
	name TEXT NOT NULL,
	note TEXT NOT NULL DEFAULT '',
	seat_limit INTEGER NOT NULL DEFAULT 0,
	token_hash TEXT NOT NULL DEFAULT '',
	token_updated_at TIMESTAMPTZ DEFAULT NULL,
	created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
	updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
)`

var companyGroupPostgresStatements = []string{
	companyGroupPostgresSchema,
	`CREATE INDEX IF NOT EXISTS idx_company_groups_token_hash ON company_groups(token_hash) WHERE token_hash <> ''`,
	`CREATE INDEX IF NOT EXISTS idx_company_groups_org ON company_groups(organization_id) WHERE organization_id <> ''`,
}

type companyGroupScanner interface {
	Scan(dest ...any) error
}

func scanCompanyGroup(scanner companyGroupScanner) (*CompanyGroup, error) {
	g := &CompanyGroup{}
	if err := scanner.Scan(
		&g.GUID, &g.OrganizationID, &g.Slug, &g.Name, &g.Note, &g.SeatLimit,
		&g.TokenHash, &g.TokenUpdatedAt, &g.CreatedAt, &g.UpdatedAt, &g.DeviceCount, &g.AccountSeatLimit, &g.AccountCount,
	); err != nil {
		return nil, err
	}
	g.TokenActive = g.TokenHash != ""
	g.TokenUpdatedAt = strings.TrimSpace(g.TokenUpdatedAt)
	return g, nil
}

const companyGroupSelectBaseSQL = `SELECT cg.guid, cg.organization_id, cg.slug, cg.name, cg.note, cg.seat_limit,
	cg.token_hash, COALESCE(cg.token_updated_at, ''), COALESCE(cg.created_at, ''), COALESCE(cg.updated_at, ''),
	(SELECT COUNT(*) FROM device_group_members m
		INNER JOIN device_groups dg ON dg.id = m.device_group_id
		WHERE dg.guid = cg.guid), cg.account_seat_limit,
	(SELECT COUNT(*) FROM company_accounts ca WHERE ca.company_guid = cg.guid)
	FROM company_groups cg`

const companyGroupSelectSQL = companyGroupSelectBaseSQL

const companyGroupSelectPostgresSQL = `SELECT cg.guid, cg.organization_id, cg.slug, cg.name, cg.note, cg.seat_limit,
	cg.token_hash, COALESCE(cg.token_updated_at::text, ''), COALESCE(cg.created_at::text, ''), COALESCE(cg.updated_at::text, ''),
	(SELECT COUNT(*) FROM device_group_members m
		INNER JOIN device_groups dg ON dg.id = m.device_group_id
		WHERE dg.guid = cg.guid), cg.account_seat_limit,
	(SELECT COUNT(*) FROM company_accounts ca WHERE ca.company_guid = cg.guid)
	FROM company_groups cg`

func isCompanyGroupUniqueViolation(err error) bool {
	return isUniqueViolation(err)
}

func normalizeCompanyGroupSlug(raw string) string {
	raw = strings.ToLower(strings.TrimSpace(raw))
	var b strings.Builder
	for _, r := range raw {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '.' || r == '_' || r == '-' {
			b.WriteRune(r)
		} else if unicode.IsSpace(r) || r == '/' || r == '\\' {
			b.WriteByte('-')
		}
	}
	slug := strings.TrimLeft(b.String(), "._-")
	for strings.Contains(slug, "--") {
		slug = strings.ReplaceAll(slug, "--", "-")
	}
	if len(slug) > 64 {
		slug = slug[:64]
	}
	slug = strings.TrimRight(slug, "._-")
	if slug == "" {
		slug = "company"
	}
	return slug
}

func companySeatLimitFromSettings(settings string) int {
	if strings.TrimSpace(settings) == "" {
		return 0
	}
	var parsed map[string]any
	if json.Unmarshal([]byte(settings), &parsed) != nil {
		return 0
	}
	for _, key := range []string{"seat_limit", "seats", "max_devices"} {
		value, ok := parsed[key]
		if !ok {
			continue
		}
		switch typed := value.(type) {
		case float64:
			if typed > 0 {
				return int(typed)
			}
		case string:
			var n int
			if _, err := fmt.Sscanf(strings.TrimSpace(typed), "%d", &n); err == nil && n > 0 {
				return n
			}
		}
	}
	return 0
}

// ── SQLite ────────────────────────────────────────────────────────────

func (s *SQLiteDB) ListCompanyGroups() ([]*CompanyGroup, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rows, err := s.db.Query(companyGroupSelectSQL + ` ORDER BY cg.name ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*CompanyGroup
	for rows.Next() {
		g, err := scanCompanyGroup(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

func (s *SQLiteDB) GetCompanyGroup(guid string) (*CompanyGroup, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	g, err := scanCompanyGroup(s.db.QueryRow(companyGroupSelectSQL+` WHERE cg.guid = ?`, strings.TrimSpace(guid)))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return g, err
}

func (s *SQLiteDB) GetCompanyGroupBySlug(slug string) (*CompanyGroup, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	g, err := scanCompanyGroup(s.db.QueryRow(companyGroupSelectSQL+` WHERE cg.slug = ?`, strings.ToLower(strings.TrimSpace(slug))))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return g, err
}

func (s *SQLiteDB) GetCompanyGroupByOrganization(orgID string) (*CompanyGroup, error) {
	if strings.TrimSpace(orgID) == "" {
		return nil, nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	g, err := scanCompanyGroup(s.db.QueryRow(companyGroupSelectSQL+` WHERE cg.organization_id = ? ORDER BY cg.created_at ASC LIMIT 1`, strings.TrimSpace(orgID)))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return g, err
}

func (s *SQLiteDB) GetCompanyGroupByTokenHash(hash string) (*CompanyGroup, error) {
	hash = strings.TrimSpace(hash)
	if hash == "" {
		return nil, nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	g, err := scanCompanyGroup(s.db.QueryRow(companyGroupSelectSQL+` WHERE cg.token_hash = ? AND cg.token_hash <> ''`, hash))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return g, err
}

func (s *SQLiteDB) GetCompanyGroupForDevice(deviceID string) (*CompanyGroup, error) {
	deviceID = strings.TrimSpace(deviceID)
	if deviceID == "" {
		return nil, nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	g, err := scanCompanyGroup(s.db.QueryRow(companyGroupSelectSQL+`
		WHERE EXISTS (
			SELECT 1 FROM device_group_members m
			INNER JOIN device_groups dg ON dg.id = m.device_group_id
			WHERE dg.guid = cg.guid AND m.peer_id = ?
		)
		ORDER BY cg.created_at ASC LIMIT 1`, deviceID))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return g, err
}

func (s *SQLiteDB) CreateCompanyGroup(g *CompanyGroup, tokenHash string) error {
	if g == nil {
		return errors.New("company group is required")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if strings.TrimSpace(g.GUID) == "" {
		g.GUID = uuid.New().String()
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	var existingID int64
	err = tx.QueryRow(`SELECT id FROM device_groups WHERE guid = ?`, g.GUID).Scan(&existingID)
	switch {
	case err == sql.ErrNoRows:
		if _, err := tx.Exec(
			`INSERT INTO device_groups (guid, name, note, team_id, source_type, tag_filter) VALUES (?, ?, ?, ?, 'company', '')`,
			g.GUID, g.Name, g.Note, g.OrganizationID); err != nil {
			return err
		}
	case err != nil:
		return err
	default:
		if _, err := tx.Exec(
			`UPDATE device_groups SET name = ?, note = ?, team_id = ?, source_type = 'company', tag_filter = '' WHERE guid = ?`,
			g.Name, g.Note, g.OrganizationID, g.GUID); err != nil {
			return err
		}
	}
	var rotated any
	if strings.TrimSpace(tokenHash) != "" {
		rotated = timeNowUTC()
	}
	_, err = tx.Exec(
		`INSERT INTO company_groups (guid, organization_id, slug, name, note, seat_limit, token_hash, token_updated_at, account_seat_limit)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		g.GUID, g.OrganizationID, g.Slug, g.Name, g.Note, g.SeatLimit, strings.TrimSpace(tokenHash), rotated, g.AccountSeatLimit)
	if err != nil {
		if isCompanyGroupUniqueViolation(err) {
			return ErrCompanyGroupConflict
		}
		return err
	}
	return tx.Commit()
}

func timeNowUTC() string {
	return time.Now().UTC().Format(time.RFC3339)
}

func (s *SQLiteDB) UpdateCompanyGroup(g *CompanyGroup) error {
	if g == nil {
		return errors.New("company group is required")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	res, err := tx.Exec(
		`UPDATE company_groups SET organization_id = ?, slug = ?, name = ?, note = ?, seat_limit = ?, account_seat_limit = ?, updated_at = datetime('now') WHERE guid = ?`,
		g.OrganizationID, g.Slug, g.Name, g.Note, g.SeatLimit, g.AccountSeatLimit, g.GUID)
	if err != nil {
		if isCompanyGroupUniqueViolation(err) {
			return ErrCompanyGroupConflict
		}
		return err
	}
	if affected, _ := res.RowsAffected(); affected == 0 {
		return ErrCompanyGroupNotFound
	}
	if _, err := tx.Exec(
		`UPDATE device_groups SET name = ?, note = ?, team_id = ?, source_type = 'company', tag_filter = '' WHERE guid = ?`,
		g.Name, g.Note, g.OrganizationID, g.GUID); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *SQLiteDB) DeleteCompanyGroup(guid string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	var affected int64
	if res, err := tx.Exec(`DELETE FROM company_groups WHERE guid = ?`, guid); err != nil {
		return err
	} else {
		affected, _ = res.RowsAffected()
	}
	if affected == 0 {
		return ErrCompanyGroupNotFound
	}
	if _, err := tx.Exec(`DELETE FROM device_group_members WHERE device_group_id IN (SELECT id FROM device_groups WHERE guid = ?)`, guid); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM device_group_user_access WHERE device_group_id IN (SELECT id FROM device_groups WHERE guid = ?)`, guid); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM device_group_user_group_access WHERE device_group_id IN (SELECT id FROM device_groups WHERE guid = ?)`, guid); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM device_groups WHERE guid = ?`, guid); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *SQLiteDB) SetCompanyGroupToken(guid, tokenHash string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tokenHash = strings.TrimSpace(tokenHash)
	var rotated any
	if tokenHash != "" {
		rotated = timeNowUTC()
	}
	res, err := s.db.Exec(
		`UPDATE company_groups SET token_hash = ?, token_updated_at = ?, updated_at = datetime('now') WHERE guid = ?`,
		tokenHash, rotated, guid)
	if err != nil {
		return err
	}
	if affected, _ := res.RowsAffected(); affected == 0 {
		return ErrCompanyGroupNotFound
	}
	return nil
}

func (s *SQLiteDB) ReserveCompanyGroupDevice(guid, deviceID string) (bool, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return false, false, err
	}
	defer func() { _ = tx.Rollback() }()
	var seatLimit int
	err = tx.QueryRow(`SELECT seat_limit FROM company_groups WHERE guid = ?`, guid).Scan(&seatLimit)
	if err == sql.ErrNoRows {
		return false, false, ErrCompanyGroupNotFound
	}
	if err != nil {
		return false, false, err
	}
	var deviceGroupID int64
	if err := tx.QueryRow(`SELECT id FROM device_groups WHERE guid = ?`, guid).Scan(&deviceGroupID); err != nil {
		if err == sql.ErrNoRows {
			return false, false, ErrCompanyGroupNotFound
		}
		return false, false, err
	}
	var member int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM device_group_members WHERE device_group_id = ? AND peer_id = ?`, deviceGroupID, deviceID).Scan(&member); err != nil {
		return false, false, err
	}
	if member > 0 {
		return false, false, tx.Commit()
	}
	var count int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM device_group_members WHERE device_group_id = ?`, deviceGroupID).Scan(&count); err != nil {
		return false, false, err
	}
	if seatLimit > 0 && count >= seatLimit {
		return false, true, nil
	}
	if _, err := tx.Exec(`INSERT INTO device_group_members (device_group_id, peer_id) VALUES (?, ?)`, deviceGroupID, deviceID); err != nil {
		return false, false, err
	}
	if err := tx.Commit(); err != nil {
		return false, false, err
	}
	return true, false, nil
}

func (s *SQLiteDB) AddCompanyGroupDevice(guid, deviceID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	var deviceGroupID int64
	err := s.db.QueryRow(`
		SELECT dg.id FROM device_groups dg
		INNER JOIN company_groups cg ON cg.guid = dg.guid
		WHERE dg.guid = ?`, guid).Scan(&deviceGroupID)
	if err == sql.ErrNoRows {
		return ErrCompanyGroupNotFound
	}
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`INSERT OR IGNORE INTO device_group_members (device_group_id, peer_id) VALUES (?, ?)`, deviceGroupID, deviceID)
	return err
}

func (s *SQLiteDB) RemoveCompanyGroupDevice(guid, deviceID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	var deviceGroupID int64
	err := s.db.QueryRow(`SELECT id FROM device_groups WHERE guid = ?`, guid).Scan(&deviceGroupID)
	if err == sql.ErrNoRows {
		return nil
	}
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`DELETE FROM device_group_members WHERE device_group_id = ? AND peer_id = ?`, deviceGroupID, deviceID)
	return err
}

func (s *SQLiteDB) ListCompanyGroupDevices(guid string) ([]string, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	rows, err := s.db.Query(`
		SELECT m.peer_id FROM device_group_members m
		INNER JOIN device_groups dg ON dg.id = m.device_group_id
		WHERE dg.guid = ? ORDER BY m.peer_id ASC`, guid)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		if id = strings.TrimSpace(id); id != "" {
			out = append(out, id)
		}
	}
	return out, rows.Err()
}

func (s *SQLiteDB) CountCompanyGroupDevices(guid string) (int, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var count int
	err := s.db.QueryRow(`
		SELECT COUNT(*) FROM device_group_members m
		INNER JOIN device_groups dg ON dg.id = m.device_group_id
		WHERE dg.guid = ?`, guid).Scan(&count)
	return count, err
}

// ── PostgreSQL ────────────────────────────────────────────────────────

func (pg *PostgresDB) ListCompanyGroups() ([]*CompanyGroup, error) {
	ctx, cancel := pg.opCtx()
	defer cancel()
	rows, err := pg.pool.Query(ctx, companyGroupSelectPostgresSQL+` ORDER BY cg.name ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*CompanyGroup
	for rows.Next() {
		g, err := scanCompanyGroup(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

func (pg *PostgresDB) GetCompanyGroup(guid string) (*CompanyGroup, error) {
	ctx, cancel := pg.opCtx()
	defer cancel()
	g, err := scanCompanyGroup(pg.pool.QueryRow(ctx, companyGroupSelectPostgresSQL+` WHERE cg.guid = $1`, strings.TrimSpace(guid)))
	if err == pgx.ErrNoRows {
		return nil, nil
	}
	return g, err
}

func (pg *PostgresDB) GetCompanyGroupBySlug(slug string) (*CompanyGroup, error) {
	ctx, cancel := pg.opCtx()
	defer cancel()
	g, err := scanCompanyGroup(pg.pool.QueryRow(ctx, companyGroupSelectPostgresSQL+` WHERE cg.slug = $1`, strings.ToLower(strings.TrimSpace(slug))))
	if err == pgx.ErrNoRows {
		return nil, nil
	}
	return g, err
}

func (pg *PostgresDB) GetCompanyGroupByOrganization(orgID string) (*CompanyGroup, error) {
	if strings.TrimSpace(orgID) == "" {
		return nil, nil
	}
	ctx, cancel := pg.opCtx()
	defer cancel()
	g, err := scanCompanyGroup(pg.pool.QueryRow(ctx, companyGroupSelectPostgresSQL+` WHERE cg.organization_id = $1 ORDER BY cg.created_at ASC LIMIT 1`, strings.TrimSpace(orgID)))
	if err == pgx.ErrNoRows {
		return nil, nil
	}
	return g, err
}

func (pg *PostgresDB) GetCompanyGroupByTokenHash(hash string) (*CompanyGroup, error) {
	hash = strings.TrimSpace(hash)
	if hash == "" {
		return nil, nil
	}
	ctx, cancel := pg.opCtx()
	defer cancel()
	g, err := scanCompanyGroup(pg.pool.QueryRow(ctx, companyGroupSelectPostgresSQL+` WHERE cg.token_hash = $1 AND cg.token_hash <> ''`, hash))
	if err == pgx.ErrNoRows {
		return nil, nil
	}
	return g, err
}

func (pg *PostgresDB) GetCompanyGroupForDevice(deviceID string) (*CompanyGroup, error) {
	deviceID = strings.TrimSpace(deviceID)
	if deviceID == "" {
		return nil, nil
	}
	ctx, cancel := pg.opCtx()
	defer cancel()
	g, err := scanCompanyGroup(pg.pool.QueryRow(ctx, companyGroupSelectPostgresSQL+`
		WHERE EXISTS (
			SELECT 1 FROM device_group_members m
			INNER JOIN device_groups dg ON dg.id = m.device_group_id
			WHERE dg.guid = cg.guid AND m.peer_id = $1
		)
		ORDER BY cg.created_at ASC LIMIT 1`, deviceID))
	if err == pgx.ErrNoRows {
		return nil, nil
	}
	return g, err
}

func (pg *PostgresDB) CreateCompanyGroup(g *CompanyGroup, tokenHash string) error {
	if g == nil {
		return errors.New("company group is required")
	}
	ctx, cancel := pg.opCtx()
	defer cancel()
	if strings.TrimSpace(g.GUID) == "" {
		g.GUID = uuid.New().String()
	}
	tx, err := pg.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var existingID int64
	err = tx.QueryRow(ctx, `SELECT id FROM device_groups WHERE guid = $1`, g.GUID).Scan(&existingID)
	switch {
	case err == pgx.ErrNoRows:
		if _, err := tx.Exec(ctx,
			`INSERT INTO device_groups (guid, name, note, team_id, source_type, tag_filter) VALUES ($1, $2, $3, $4, 'company', '')`,
			g.GUID, g.Name, g.Note, g.OrganizationID); err != nil {
			return err
		}
	case err != nil:
		return err
	default:
		if _, err := tx.Exec(ctx,
			`UPDATE device_groups SET name = $1, note = $2, team_id = $3, source_type = 'company', tag_filter = '' WHERE guid = $4`,
			g.Name, g.Note, g.OrganizationID, g.GUID); err != nil {
			return err
		}
	}
	var rotated any
	if strings.TrimSpace(tokenHash) != "" {
		rotated = time.Now().UTC()
	}
	_, err = tx.Exec(ctx,
		`INSERT INTO company_groups (guid, organization_id, slug, name, note, seat_limit, token_hash, token_updated_at, account_seat_limit)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)`,
		g.GUID, g.OrganizationID, g.Slug, g.Name, g.Note, g.SeatLimit, strings.TrimSpace(tokenHash), rotated, g.AccountSeatLimit)
	if err != nil {
		if isCompanyGroupUniqueViolation(err) {
			return ErrCompanyGroupConflict
		}
		return err
	}
	return tx.Commit(ctx)
}

func (pg *PostgresDB) UpdateCompanyGroup(g *CompanyGroup) error {
	if g == nil {
		return errors.New("company group is required")
	}
	ctx, cancel := pg.opCtx()
	defer cancel()
	tx, err := pg.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	res, err := tx.Exec(ctx,
		`UPDATE company_groups SET organization_id = $1, slug = $2, name = $3, note = $4, seat_limit = $5, account_seat_limit = $6, updated_at = NOW() WHERE guid = $7`,
		g.OrganizationID, g.Slug, g.Name, g.Note, g.SeatLimit, g.AccountSeatLimit, g.GUID)
	if err != nil {
		if isCompanyGroupUniqueViolation(err) {
			return ErrCompanyGroupConflict
		}
		return err
	}
	if res.RowsAffected() == 0 {
		return ErrCompanyGroupNotFound
	}
	if _, err := tx.Exec(ctx,
		`UPDATE device_groups SET name = $1, note = $2, team_id = $3, source_type = 'company', tag_filter = '' WHERE guid = $4`,
		g.Name, g.Note, g.OrganizationID, g.GUID); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (pg *PostgresDB) DeleteCompanyGroup(guid string) error {
	ctx, cancel := pg.opCtx()
	defer cancel()
	tx, err := pg.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	res, err := tx.Exec(ctx, `DELETE FROM company_groups WHERE guid = $1`, guid)
	if err != nil {
		return err
	}
	if res.RowsAffected() == 0 {
		return ErrCompanyGroupNotFound
	}
	if _, err := tx.Exec(ctx, `DELETE FROM device_groups WHERE guid = $1`, guid); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (pg *PostgresDB) SetCompanyGroupToken(guid, tokenHash string) error {
	ctx, cancel := pg.opCtx()
	defer cancel()
	tokenHash = strings.TrimSpace(tokenHash)
	var rotated any
	if tokenHash != "" {
		rotated = time.Now().UTC()
	}
	res, err := pg.pool.Exec(ctx,
		`UPDATE company_groups SET token_hash = $1, token_updated_at = $2, updated_at = NOW() WHERE guid = $3`,
		tokenHash, rotated, guid)
	if err != nil {
		return err
	}
	if res.RowsAffected() == 0 {
		return ErrCompanyGroupNotFound
	}
	return nil
}

func (pg *PostgresDB) ReserveCompanyGroupDevice(guid, deviceID string) (bool, bool, error) {
	ctx, cancel := pg.opCtx()
	defer cancel()
	tx, err := pg.pool.Begin(ctx)
	if err != nil {
		return false, false, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var seatLimit int
	err = tx.QueryRow(ctx, `SELECT seat_limit FROM company_groups WHERE guid = $1 FOR UPDATE`, guid).Scan(&seatLimit)
	if err == pgx.ErrNoRows {
		return false, false, ErrCompanyGroupNotFound
	}
	if err != nil {
		return false, false, err
	}
	var deviceGroupID int64
	if err := tx.QueryRow(ctx, `SELECT id FROM device_groups WHERE guid = $1`, guid).Scan(&deviceGroupID); err != nil {
		if err == pgx.ErrNoRows {
			return false, false, ErrCompanyGroupNotFound
		}
		return false, false, err
	}
	var member int
	if err := tx.QueryRow(ctx, `SELECT COUNT(*) FROM device_group_members WHERE device_group_id = $1 AND peer_id = $2`, deviceGroupID, deviceID).Scan(&member); err != nil {
		return false, false, err
	}
	if member > 0 {
		return false, false, tx.Commit(ctx)
	}
	var count int
	if err := tx.QueryRow(ctx, `SELECT COUNT(*) FROM device_group_members WHERE device_group_id = $1`, deviceGroupID).Scan(&count); err != nil {
		return false, false, err
	}
	if seatLimit > 0 && count >= seatLimit {
		return false, true, nil
	}
	if _, err := tx.Exec(ctx, `INSERT INTO device_group_members (device_group_id, peer_id) VALUES ($1, $2) ON CONFLICT DO NOTHING`, deviceGroupID, deviceID); err != nil {
		return false, false, err
	}
	if err := tx.Commit(ctx); err != nil {
		return false, false, err
	}
	return true, false, nil
}

func (pg *PostgresDB) AddCompanyGroupDevice(guid, deviceID string) error {
	ctx, cancel := pg.opCtx()
	defer cancel()
	var deviceGroupID int64
	err := pg.pool.QueryRow(ctx, `
		SELECT dg.id FROM device_groups dg
		INNER JOIN company_groups cg ON cg.guid = dg.guid
		WHERE dg.guid = $1`, guid).Scan(&deviceGroupID)
	if err == pgx.ErrNoRows {
		return ErrCompanyGroupNotFound
	}
	if err != nil {
		return err
	}
	_, err = pg.pool.Exec(ctx, `INSERT INTO device_group_members (device_group_id, peer_id) VALUES ($1, $2) ON CONFLICT DO NOTHING`, deviceGroupID, deviceID)
	return err
}

func (pg *PostgresDB) RemoveCompanyGroupDevice(guid, deviceID string) error {
	ctx, cancel := pg.opCtx()
	defer cancel()
	var deviceGroupID int64
	err := pg.pool.QueryRow(ctx, `SELECT id FROM device_groups WHERE guid = $1`, guid).Scan(&deviceGroupID)
	if err == pgx.ErrNoRows {
		return nil
	}
	if err != nil {
		return err
	}
	_, err = pg.pool.Exec(ctx, `DELETE FROM device_group_members WHERE device_group_id = $1 AND peer_id = $2`, deviceGroupID, deviceID)
	return err
}

func (pg *PostgresDB) ListCompanyGroupDevices(guid string) ([]string, error) {
	ctx, cancel := pg.opCtx()
	defer cancel()
	rows, err := pg.pool.Query(ctx, `
		SELECT m.peer_id FROM device_group_members m
		INNER JOIN device_groups dg ON dg.id = m.device_group_id
		WHERE dg.guid = $1 ORDER BY m.peer_id ASC`, guid)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		if id = strings.TrimSpace(id); id != "" {
			out = append(out, id)
		}
	}
	return out, rows.Err()
}

func (pg *PostgresDB) CountCompanyGroupDevices(guid string) (int, error) {
	ctx, cancel := pg.opCtx()
	defer cancel()
	var count int
	err := pg.pool.QueryRow(ctx, `
		SELECT COUNT(*) FROM device_group_members m
		INNER JOIN device_groups dg ON dg.id = m.device_group_id
		WHERE dg.guid = $1`, guid).Scan(&count)
	return count, err
}

// ── Migrations ────────────────────────────────────────────────────────

type companyGroupOrgRow struct {
	ID       string
	Name     string
	Slug     string
	Settings string
}

func companyMigrationSlug(base, orgID string, exists func(string) (bool, error)) (string, error) {
	slug := normalizeCompanyGroupSlug(base)
	if slug == "" {
		slug = "company"
	}
	taken, err := exists(slug)
	if err != nil {
		return "", err
	}
	if !taken {
		return slug, nil
	}
	suffix := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(orgID), "-", ""))
	if len(suffix) > 8 {
		suffix = suffix[:8]
	}
	if suffix == "" {
		suffix = "org"
	}
	candidateBase := slug
	if len(candidateBase) > 64-len(suffix)-1 {
		candidateBase = candidateBase[:64-len(suffix)-1]
	}
	candidate := candidateBase + "-" + suffix
	for i := 2; ; i++ {
		taken, err := exists(candidate)
		if err != nil {
			return "", err
		}
		if !taken {
			return candidate, nil
		}
		tailed := fmt.Sprintf("%s-%d", candidateBase, i)
		if len(tailed) > 64 {
			tailed = tailed[:64]
		}
		candidate = tailed
	}
}

func (s *SQLiteDB) migrateNextCompanyGroups() error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	var complete int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM betterdesk_migrations WHERE name = ? AND status = 'complete'`, NextCompanyGroupsMigration).Scan(&complete); err != nil {
		return err
	}
	for _, stmt := range companyGroupSQLiteStatements {
		if _, err := tx.Exec(stmt); err != nil {
			return fmt.Errorf("db: company group schema: %w", err)
		}
	}
	if complete > 0 {
		return tx.Commit()
	}
	rows, err := tx.Query(`SELECT id, name, slug, COALESCE(settings, '{}') FROM organizations ORDER BY created_at ASC, id ASC`)
	if err != nil {
		return err
	}
	var orgs []companyGroupOrgRow
	for rows.Next() {
		var org companyGroupOrgRow
		if err := rows.Scan(&org.ID, &org.Name, &org.Slug, &org.Settings); err != nil {
			rows.Close()
			return err
		}
		orgs = append(orgs, org)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()

	summary := CompanyGroupMigrationSummary{Version: NextCompanyGroupsMigration}
	for _, org := range orgs {
		var linked string
		err := tx.QueryRow(`SELECT guid FROM company_groups WHERE organization_id = ? LIMIT 1`, org.ID).Scan(&linked)
		if err == nil {
			continue
		}
		if err != sql.ErrNoRows {
			return err
		}
		guid := uuid.New().String()
		var existingGUID string
		err = tx.QueryRow(`SELECT guid FROM device_groups WHERE team_id = ? ORDER BY id ASC LIMIT 1`, org.ID).Scan(&existingGUID)
		switch {
		case err == sql.ErrNoRows:
			if _, err := tx.Exec(
				`INSERT INTO device_groups (guid, name, note, team_id, source_type, tag_filter) VALUES (?, ?, ?, ?, 'company', '')`,
				guid, org.Name, "Company group for organization", org.ID); err != nil {
				return err
			}
		case err != nil:
			return err
		default:
			guid = existingGUID
			if _, err := tx.Exec(
				`UPDATE device_groups SET name = ?, note = CASE WHEN note IS NULL OR note = '' THEN ? ELSE note END, source_type = 'company', tag_filter = '' WHERE guid = ?`,
				org.Name, "Company group for organization", guid); err != nil {
				return err
			}
		}
		slug, err := companyMigrationSlug(org.Slug, org.ID, func(candidate string) (bool, error) {
			var n int
			if err := tx.QueryRow(`SELECT COUNT(*) FROM company_groups WHERE slug = ?`, candidate).Scan(&n); err != nil {
				return false, err
			}
			return n > 0, nil
		})
		if err != nil {
			return err
		}
		if _, err := tx.Exec(
			`INSERT INTO company_groups (guid, organization_id, slug, name, note, seat_limit) VALUES (?, ?, ?, ?, ?, ?)`,
			guid, org.ID, slug, org.Name, "Company group for organization", companySeatLimitFromSettings(org.Settings)); err != nil {
			return err
		}
		res, err := tx.Exec(`
			INSERT OR IGNORE INTO device_group_members (device_group_id, peer_id)
			SELECT dg.id, TRIM(od.device_id)
			FROM device_groups dg
			INNER JOIN org_devices od ON od.org_id = ?
			WHERE dg.guid = ? AND TRIM(COALESCE(od.device_id, '')) <> ''`, org.ID, guid)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err == nil {
			summary.Devices += int(n)
		}
		summary.CompanyGroups++
	}
	details, err := json.Marshal(summary)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT INTO betterdesk_migrations (name, status, details) VALUES (?, 'complete', ?)
		ON CONFLICT(name) DO UPDATE SET status = 'complete', details = excluded.details, completed_at = CURRENT_TIMESTAMP`,
		NextCompanyGroupsMigration, string(details)); err != nil {
		return err
	}
	return tx.Commit()
}

func (pg *PostgresDB) migrateNextCompanyGroups() error {
	ctx, cancel := pg.opCtx()
	defer cancel()
	tx, err := pg.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext($1))`, NextCompanyGroupsMigration); err != nil {
		return err
	}
	var complete int
	if err := tx.QueryRow(ctx, `SELECT COUNT(*) FROM betterdesk_migrations WHERE name = $1 AND status = 'complete'`, NextCompanyGroupsMigration).Scan(&complete); err != nil {
		return err
	}
	for _, stmt := range companyGroupPostgresStatements {
		if _, err := tx.Exec(ctx, stmt); err != nil {
			return fmt.Errorf("db: company group schema: %w", err)
		}
	}
	if complete > 0 {
		return tx.Commit(ctx)
	}
	rows, err := tx.Query(ctx, `SELECT id, name, slug, COALESCE(settings, '{}') FROM organizations ORDER BY created_at ASC, id ASC`)
	if err != nil {
		return err
	}
	var orgs []companyGroupOrgRow
	for rows.Next() {
		var org companyGroupOrgRow
		if err := rows.Scan(&org.ID, &org.Name, &org.Slug, &org.Settings); err != nil {
			rows.Close()
			return err
		}
		orgs = append(orgs, org)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()

	summary := CompanyGroupMigrationSummary{Version: NextCompanyGroupsMigration}
	for _, org := range orgs {
		var linked string
		err := tx.QueryRow(ctx, `SELECT guid FROM company_groups WHERE organization_id = $1 LIMIT 1`, org.ID).Scan(&linked)
		if err == nil {
			continue
		}
		if err != pgx.ErrNoRows {
			return err
		}
		guid := uuid.New().String()
		var existingGUID string
		err = tx.QueryRow(ctx, `SELECT guid FROM device_groups WHERE team_id = $1 ORDER BY id ASC LIMIT 1`, org.ID).Scan(&existingGUID)
		switch {
		case err == pgx.ErrNoRows:
			if _, err := tx.Exec(ctx,
				`INSERT INTO device_groups (guid, name, note, team_id, source_type, tag_filter) VALUES ($1, $2, $3, $4, 'company', '')`,
				guid, org.Name, "Company group for organization", org.ID); err != nil {
				return err
			}
		case err != nil:
			return err
		default:
			guid = existingGUID
			if _, err := tx.Exec(ctx,
				`UPDATE device_groups SET name = $1, note = CASE WHEN note IS NULL OR note = '' THEN $2 ELSE note END, source_type = 'company', tag_filter = '' WHERE guid = $3`,
				org.Name, "Company group for organization", guid); err != nil {
				return err
			}
		}
		slug, err := companyMigrationSlug(org.Slug, org.ID, func(candidate string) (bool, error) {
			var n int
			if err := tx.QueryRow(ctx, `SELECT COUNT(*) FROM company_groups WHERE slug = $1`, candidate).Scan(&n); err != nil {
				return false, err
			}
			return n > 0, nil
		})
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx,
			`INSERT INTO company_groups (guid, organization_id, slug, name, note, seat_limit) VALUES ($1, $2, $3, $4, $5, $6)`,
			guid, org.ID, slug, org.Name, "Company group for organization", companySeatLimitFromSettings(org.Settings)); err != nil {
			return err
		}
		res, err := tx.Exec(ctx, `
			INSERT INTO device_group_members (device_group_id, peer_id)
			SELECT dg.id, BTRIM(od.device_id)
			FROM device_groups dg
			INNER JOIN org_devices od ON od.org_id = $1
			WHERE dg.guid = $2 AND BTRIM(COALESCE(od.device_id, '')) <> ''
			ON CONFLICT DO NOTHING`, org.ID, guid)
		if err != nil {
			return err
		}
		summary.Devices += int(res.RowsAffected())
		summary.CompanyGroups++
	}
	details, err := json.Marshal(summary)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO betterdesk_migrations (name, status, details) VALUES ($1, 'complete', $2)
		ON CONFLICT(name) DO UPDATE SET status = 'complete', details = excluded.details, completed_at = CURRENT_TIMESTAMP`,
		NextCompanyGroupsMigration, string(details)); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
