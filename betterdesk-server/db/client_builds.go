package db

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// Hybrid client builds (Next 4.0 package 5).
//
// A BetterDesk server never compiles client binaries. It imports base
// binaries from the signed upstream release feed, assembles per-server
// installers that embed the server connection config, and publishes update
// manifests from its own cache. The client_builds table is the registry for
// both stages; client_build_state carries the server-wide token epoch that a
// peer ban or an explicit operator refresh bumps so previously issued client
// enrollment tokens stop validating.
const NextClientBuildsMigration = "next_client_builds_v1"

var (
	ErrClientBuildNotFound = errors.New("client build not found")
	ErrClientBuildConflict = errors.New("client build conflict")
)

const (
	ClientBuildKindBase    = "base"
	ClientBuildKindPackage = "package"

	ClientBuildStatusCached    = "cached"
	ClientBuildStatusPublished = "published"
	ClientBuildStatusRevoked   = "revoked"
)

// ClientBuild is one imported base binary or one assembled installer package.
type ClientBuild struct {
	GUID        string `json:"guid"`
	Kind        string `json:"kind"` // base | package
	Version     string `json:"version"`
	Tag         string `json:"tag,omitempty"`
	OS          string `json:"os"`
	Arch        string `json:"arch"`
	Format      string `json:"format"`
	Path        string `json:"path"`
	SHA256      string `json:"sha256"`
	SizeBytes   int64  `json:"size_bytes"`
	Status      string `json:"status"` // cached | published | revoked
	CreatedAt   string `json:"created_at,omitempty"`
	PublishedAt string `json:"published_at,omitempty"`
}

type ClientBuildFilter struct {
	Kind    string
	Status  string
	Version string
	Tag     string
	OS      string
	Arch    string
	Format  string
}

type ClientTokenEpochInfo struct {
	Epoch         int64  `json:"epoch"`
	RefreshedAt   string `json:"refreshed_at,omitempty"`
	RefreshedBy   string `json:"refreshed_by,omitempty"`
	RefreshReason string `json:"refresh_reason,omitempty"`
}

type ClientBuildStore interface {
	GetClientTokenEpoch() (int64, error)
	GetClientTokenEpochInfo() (*ClientTokenEpochInfo, error)
	// BumpClientTokenEpoch revokes active system-issued device tokens stamped
	// with an older epoch, increments the counter and records the reason.
	BumpClientTokenEpoch(bumpedBy, reason string) (int64, error)
	ListClientBuilds(f ClientBuildFilter) ([]*ClientBuild, error)
	GetClientBuild(guid string) (*ClientBuild, error)
	GetClientBuildByTarget(kind, tag, version, os, arch, format string) (*ClientBuild, error)
	CreateClientBuild(b *ClientBuild) error
	SetClientBuildStatus(guid, status string) error
}

var (
	_ ClientBuildStore = (*SQLiteDB)(nil)
	_ ClientBuildStore = (*PostgresDB)(nil)
)

const clientBuildSQLiteSchema = `CREATE TABLE IF NOT EXISTS client_build_state (
	id INTEGER PRIMARY KEY CHECK (id = 1),
	client_token_epoch INTEGER NOT NULL DEFAULT 0,
	token_refreshed_at TEXT DEFAULT NULL,
	token_refreshed_by TEXT NOT NULL DEFAULT '',
	token_refresh_reason TEXT NOT NULL DEFAULT '',
	updated_at TEXT DEFAULT (datetime('now'))
)`

const clientBuildsSQLiteSchema = `CREATE TABLE IF NOT EXISTS client_builds (
	guid TEXT PRIMARY KEY,
	kind TEXT NOT NULL DEFAULT 'base',
	version TEXT NOT NULL DEFAULT '',
	tag TEXT NOT NULL DEFAULT '',
	os TEXT NOT NULL DEFAULT '',
	arch TEXT NOT NULL DEFAULT '',
	format TEXT NOT NULL DEFAULT '',
	path TEXT NOT NULL DEFAULT '',
	sha256 TEXT NOT NULL DEFAULT '',
	size_bytes INTEGER NOT NULL DEFAULT 0,
	status TEXT NOT NULL DEFAULT 'cached',
	created_at TEXT DEFAULT (datetime('now')),
	published_at TEXT DEFAULT NULL
)`

var clientBuildSQLiteStatements = []string{
	clientBuildSQLiteSchema,
	clientBuildsSQLiteSchema,
	`CREATE INDEX IF NOT EXISTS idx_client_builds_kind_status ON client_builds(kind, status)`,
	`CREATE INDEX IF NOT EXISTS idx_client_builds_target ON client_builds(kind, version, os, arch, format)`,
}

const clientBuildPostgresSchema = `CREATE TABLE IF NOT EXISTS client_build_state (
	id INTEGER PRIMARY KEY CHECK (id = 1),
	client_token_epoch INTEGER NOT NULL DEFAULT 0,
	token_refreshed_at TIMESTAMPTZ DEFAULT NULL,
	token_refreshed_by TEXT NOT NULL DEFAULT '',
	token_refresh_reason TEXT NOT NULL DEFAULT '',
	updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
)`

const clientBuildsPostgresSchema = `CREATE TABLE IF NOT EXISTS client_builds (
	guid TEXT PRIMARY KEY,
	kind TEXT NOT NULL DEFAULT 'base',
	version TEXT NOT NULL DEFAULT '',
	tag TEXT NOT NULL DEFAULT '',
	os TEXT NOT NULL DEFAULT '',
	arch TEXT NOT NULL DEFAULT '',
	format TEXT NOT NULL DEFAULT '',
	path TEXT NOT NULL DEFAULT '',
	sha256 TEXT NOT NULL DEFAULT '',
	size_bytes BIGINT NOT NULL DEFAULT 0,
	status TEXT NOT NULL DEFAULT 'cached',
	created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
	published_at TIMESTAMPTZ DEFAULT NULL
)`

var clientBuildPostgresStatements = []string{
	clientBuildPostgresSchema,
	clientBuildsPostgresSchema,
	`CREATE INDEX IF NOT EXISTS idx_client_builds_kind_status ON client_builds(kind, status)`,
	`CREATE INDEX IF NOT EXISTS idx_client_builds_target ON client_builds(kind, version, os, arch, format)`,
}

func scanClientBuild(scanner interface{ Scan(dest ...any) error }) (*ClientBuild, error) {
	b := &ClientBuild{}
	if err := scanner.Scan(
		&b.GUID, &b.Kind, &b.Version, &b.Tag, &b.OS, &b.Arch, &b.Format,
		&b.Path, &b.SHA256, &b.SizeBytes, &b.Status, &b.CreatedAt, &b.PublishedAt,
	); err != nil {
		return nil, err
	}
	return b, nil
}

const clientBuildSelectColumns = `guid, kind, version, COALESCE(tag, ''), os, arch, format, path, sha256,
	size_bytes, status, COALESCE(created_at, ''), COALESCE(published_at, '')`

const clientBuildPostgresSelectColumns = `guid, kind, version, COALESCE(tag, ''), os, arch, format, path, sha256,
	size_bytes, status, COALESCE(created_at::text, ''), COALESCE(published_at::text, '')`

func clientBuildWhere(f ClientBuildFilter) (string, []any) {
	var clauses []string
	var args []any
	add := func(col, val string) {
		if val = strings.TrimSpace(val); val != "" {
			clauses = append(clauses, col+" = ?")
			args = append(args, val)
		}
	}
	add("kind", f.Kind)
	add("status", f.Status)
	add("version", f.Version)
	add("tag", f.Tag)
	add("os", f.OS)
	add("arch", f.Arch)
	add("format", f.Format)
	if len(clauses) == 0 {
		return "", nil
	}
	return " WHERE " + strings.Join(clauses, " AND "), args
}

func clientBuildPostgresWhere(f ClientBuildFilter) (string, []any) {
	var clauses []string
	var args []any
	add := func(col, val string) {
		if val = strings.TrimSpace(val); val != "" {
			clauses = append(clauses, fmt.Sprintf("%s = $%d", col, len(args)+1))
			args = append(args, val)
		}
	}
	add("kind", f.Kind)
	add("status", f.Status)
	add("version", f.Version)
	add("tag", f.Tag)
	add("os", f.OS)
	add("arch", f.Arch)
	add("format", f.Format)
	if len(clauses) == 0 {
		return "", nil
	}
	return " WHERE " + strings.Join(clauses, " AND "), args
}

// ── Token epoch cache ─────────────────────────────────────────────────
//
// The epoch is read on every device-token validation (hot path). The cached
// value is loaded once during migration and refreshed by BumpClientTokenEpoch;
// an uninitialized cache reads as 0, which never rejects a token.

func (s *SQLiteDB) epochNow() int64 {
	s.epochMu.Lock()
	defer s.epochMu.Unlock()
	return s.epochVal
}

func (s *SQLiteDB) setEpochCache(v int64) {
	s.epochMu.Lock()
	s.epochVal = v
	s.epochMu.Unlock()
}

func (pg *PostgresDB) epochNow() int64 {
	pg.epochMu.Lock()
	defer pg.epochMu.Unlock()
	return pg.epochVal
}

func (pg *PostgresDB) setEpochCache(v int64) {
	pg.epochMu.Lock()
	pg.epochVal = v
	pg.epochMu.Unlock()
}

// ── SQLite ────────────────────────────────────────────────────────────

// loadClientTokenEpoch reads the epoch directly from the database. It must not
// take s.mu: Migrate() holds s.mu.Lock for the whole chain and calls this at
// the end of migrateNextClientBuilds.
func (s *SQLiteDB) loadClientTokenEpoch() (int64, error) {
	var epoch int64
	err := s.db.QueryRow(`SELECT client_token_epoch FROM client_build_state WHERE id = 1`).Scan(&epoch)
	if err == sql.ErrNoRows {
		return 0, nil
	}
	return epoch, err
}

func (s *SQLiteDB) GetClientTokenEpoch() (int64, error) {
	epoch, err := s.loadClientTokenEpoch()
	if err != nil {
		return 0, err
	}
	s.setEpochCache(epoch)
	return epoch, nil
}

func (s *SQLiteDB) GetClientTokenEpochInfo() (*ClientTokenEpochInfo, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	info := &ClientTokenEpochInfo{}
	err := s.db.QueryRow(`
		SELECT client_token_epoch, COALESCE(token_refreshed_at, ''), COALESCE(token_refreshed_by, ''), COALESCE(token_refresh_reason, '')
		FROM client_build_state WHERE id = 1`).Scan(
		&info.Epoch, &info.RefreshedAt, &info.RefreshedBy, &info.RefreshReason)
	if err == sql.ErrNoRows {
		info.Epoch = s.epochNow()
		return info, nil
	}
	if err != nil {
		return nil, err
	}
	s.setEpochCache(info.Epoch)
	return info, nil
}

func (s *SQLiteDB) BumpClientTokenEpoch(bumpedBy, reason string) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(`INSERT OR IGNORE INTO client_build_state (id, client_token_epoch) VALUES (1, 0)`); err != nil {
		return 0, err
	}
	var current int64
	if err := tx.QueryRow(`SELECT client_token_epoch FROM client_build_state WHERE id = 1`).Scan(&current); err != nil {
		return 0, err
	}
	next := current + 1
	if _, err := tx.Exec(`
		UPDATE device_tokens SET status = 'revoked', revoked_at = datetime('now')
		WHERE status = 'active' AND created_by = 'system' AND epoch < ?`, next); err != nil {
		return 0, err
	}
	if _, err := tx.Exec(`
		UPDATE client_build_state
		SET client_token_epoch = ?, token_refreshed_at = datetime('now'),
			token_refreshed_by = ?, token_refresh_reason = ?, updated_at = datetime('now')
		WHERE id = 1`, next, strings.TrimSpace(bumpedBy), strings.TrimSpace(reason)); err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	s.setEpochCache(next)
	s.publishClusterEvent("token_epoch", fmt.Sprintf("%d", next))
	return next, nil
}

func (s *SQLiteDB) ListClientBuilds(f ClientBuildFilter) ([]*ClientBuild, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	where, args := clientBuildWhere(f)
	rows, err := s.db.Query(
		`SELECT `+clientBuildSelectColumns+` FROM client_builds`+where+` ORDER BY created_at DESC, guid ASC`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*ClientBuild
	for rows.Next() {
		b, err := scanClientBuild(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

func (s *SQLiteDB) GetClientBuild(guid string) (*ClientBuild, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	b, err := scanClientBuild(s.db.QueryRow(
		`SELECT `+clientBuildSelectColumns+` FROM client_builds WHERE guid = ?`, strings.TrimSpace(guid)))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return b, err
}

func (s *SQLiteDB) GetClientBuildByTarget(kind, tag, version, os, arch, format string) (*ClientBuild, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	b, err := scanClientBuild(s.db.QueryRow(`
		SELECT `+clientBuildSelectColumns+` FROM client_builds
		WHERE kind = ? AND tag = ? AND version = ? AND os = ? AND arch = ? AND format = ?
		ORDER BY created_at ASC, guid ASC LIMIT 1`,
		strings.TrimSpace(kind), strings.TrimSpace(tag), strings.TrimSpace(version),
		strings.TrimSpace(os), strings.TrimSpace(arch), strings.TrimSpace(format)))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return b, err
}

func (s *SQLiteDB) CreateClientBuild(b *ClientBuild) error {
	if b == nil {
		return errors.New("client build is required")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if strings.TrimSpace(b.GUID) == "" {
		b.GUID = uuid.New().String()
	}
	if strings.TrimSpace(b.Status) == "" {
		b.Status = ClientBuildStatusCached
	}
	var published any
	if b.Status == ClientBuildStatusPublished {
		published = timeNowUTC()
	}
	_, err := s.db.Exec(`
		INSERT INTO client_builds (guid, kind, version, tag, os, arch, format, path, sha256, size_bytes, status, published_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		b.GUID, b.Kind, b.Version, b.Tag, b.OS, b.Arch, b.Format, b.Path, b.SHA256, b.SizeBytes, b.Status, published)
	if err != nil {
		if isUniqueViolation(err) {
			return ErrClientBuildConflict
		}
		return err
	}
	return nil
}

func (s *SQLiteDB) SetClientBuildStatus(guid, status string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	status = strings.TrimSpace(status)
	var published any
	if status == ClientBuildStatusPublished {
		published = timeNowUTC()
	}
	res, err := s.db.Exec(
		`UPDATE client_builds SET status = ?, published_at = COALESCE(?, published_at) WHERE guid = ?`,
		status, published, strings.TrimSpace(guid))
	if err != nil {
		return err
	}
	if affected, _ := res.RowsAffected(); affected == 0 {
		return ErrClientBuildNotFound
	}
	return nil
}

// ── PostgreSQL ────────────────────────────────────────────────────────

func (pg *PostgresDB) loadClientTokenEpoch() (int64, error) {
	ctx, cancel := pg.opCtx()
	defer cancel()
	var epoch int64
	err := pg.pool.QueryRow(ctx, `SELECT client_token_epoch FROM client_build_state WHERE id = 1`).Scan(&epoch)
	if err == pgx.ErrNoRows {
		return 0, nil
	}
	return epoch, err
}

func (pg *PostgresDB) GetClientTokenEpoch() (int64, error) {
	epoch, err := pg.loadClientTokenEpoch()
	if err != nil {
		return 0, err
	}
	pg.setEpochCache(epoch)
	return epoch, nil
}

func (pg *PostgresDB) GetClientTokenEpochInfo() (*ClientTokenEpochInfo, error) {
	ctx, cancel := pg.opCtx()
	defer cancel()
	info := &ClientTokenEpochInfo{}
	err := pg.pool.QueryRow(ctx, `
		SELECT client_token_epoch, COALESCE(token_refreshed_at::text, ''), COALESCE(token_refreshed_by, ''), COALESCE(token_refresh_reason, '')
		FROM client_build_state WHERE id = 1`).Scan(
		&info.Epoch, &info.RefreshedAt, &info.RefreshedBy, &info.RefreshReason)
	if err == pgx.ErrNoRows {
		info.Epoch = pg.epochNow()
		return info, nil
	}
	if err != nil {
		return nil, err
	}
	pg.setEpochCache(info.Epoch)
	return info, nil
}

func (pg *PostgresDB) BumpClientTokenEpoch(bumpedBy, reason string) (int64, error) {
	ctx, cancel := pg.opCtx()
	defer cancel()
	tx, err := pg.pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext($1))`, "client_build_state_epoch"); err != nil {
		return 0, err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO client_build_state (id, client_token_epoch) VALUES (1, 0) ON CONFLICT (id) DO NOTHING`); err != nil {
		return 0, err
	}
	var current int64
	if err := tx.QueryRow(ctx, `SELECT client_token_epoch FROM client_build_state WHERE id = 1`).Scan(&current); err != nil {
		return 0, err
	}
	next := current + 1
	if _, err := tx.Exec(ctx, `
		UPDATE device_tokens SET status = 'revoked', revoked_at = NOW()
		WHERE status = 'active' AND created_by = 'system' AND epoch < $1`, next); err != nil {
		return 0, err
	}
	if _, err := tx.Exec(ctx, `
		UPDATE client_build_state
		SET client_token_epoch = $1, token_refreshed_at = NOW(),
			token_refreshed_by = $2, token_refresh_reason = $3, updated_at = NOW()
		WHERE id = 1`, next, strings.TrimSpace(bumpedBy), strings.TrimSpace(reason)); err != nil {
		return 0, err
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, err
	}
	pg.setEpochCache(next)
	pg.publishClusterEvent("token_epoch", fmt.Sprintf("%d", next))
	return next, nil
}

func (pg *PostgresDB) ListClientBuilds(f ClientBuildFilter) ([]*ClientBuild, error) {
	ctx, cancel := pg.opCtx()
	defer cancel()
	where, args := clientBuildPostgresWhere(f)
	rows, err := pg.pool.Query(ctx,
		`SELECT `+clientBuildPostgresSelectColumns+` FROM client_builds`+where+` ORDER BY created_at DESC, guid ASC`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*ClientBuild
	for rows.Next() {
		b, err := scanClientBuild(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

func (pg *PostgresDB) GetClientBuild(guid string) (*ClientBuild, error) {
	ctx, cancel := pg.opCtx()
	defer cancel()
	b, err := scanClientBuild(pg.pool.QueryRow(ctx,
		`SELECT `+clientBuildPostgresSelectColumns+` FROM client_builds WHERE guid = $1`, strings.TrimSpace(guid)))
	if err == pgx.ErrNoRows {
		return nil, nil
	}
	return b, err
}

func (pg *PostgresDB) GetClientBuildByTarget(kind, tag, version, os, arch, format string) (*ClientBuild, error) {
	ctx, cancel := pg.opCtx()
	defer cancel()
	b, err := scanClientBuild(pg.pool.QueryRow(ctx, `
		SELECT `+clientBuildPostgresSelectColumns+` FROM client_builds
		WHERE kind = $1 AND tag = $2 AND version = $3 AND os = $4 AND arch = $5 AND format = $6
		ORDER BY created_at ASC LIMIT 1`,
		strings.TrimSpace(kind), strings.TrimSpace(tag), strings.TrimSpace(version),
		strings.TrimSpace(os), strings.TrimSpace(arch), strings.TrimSpace(format)))
	if err == pgx.ErrNoRows {
		return nil, nil
	}
	return b, err
}

func (pg *PostgresDB) CreateClientBuild(b *ClientBuild) error {
	if b == nil {
		return errors.New("client build is required")
	}
	ctx, cancel := pg.opCtx()
	defer cancel()
	if strings.TrimSpace(b.GUID) == "" {
		b.GUID = uuid.New().String()
	}
	if strings.TrimSpace(b.Status) == "" {
		b.Status = ClientBuildStatusCached
	}
	var published *time.Time
	if b.Status == ClientBuildStatusPublished {
		now := time.Now().UTC()
		published = &now
	}
	_, err := pg.pool.Exec(ctx, `
		INSERT INTO client_builds (guid, kind, version, tag, os, arch, format, path, sha256, size_bytes, status, published_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)`,
		b.GUID, b.Kind, b.Version, b.Tag, b.OS, b.Arch, b.Format, b.Path, b.SHA256, b.SizeBytes, b.Status, published)
	if err != nil {
		if isUniqueViolation(err) {
			return ErrClientBuildConflict
		}
		return err
	}
	return nil
}

func (pg *PostgresDB) SetClientBuildStatus(guid, status string) error {
	ctx, cancel := pg.opCtx()
	defer cancel()
	status = strings.TrimSpace(status)
	var published *time.Time
	if status == ClientBuildStatusPublished {
		now := time.Now().UTC()
		published = &now
	}
	tag, err := pg.pool.Exec(ctx,
		`UPDATE client_builds SET status = $1, published_at = COALESCE($2, published_at) WHERE guid = $3`,
		status, published, strings.TrimSpace(guid))
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrClientBuildNotFound
	}
	return nil
}

// ── Migrations ────────────────────────────────────────────────────────

type clientBuildsMigrationSummary struct {
	Version string `json:"version"`
}

func (s *SQLiteDB) migrateNextClientBuilds() error {
	// The guarded ALTER must run outside the transaction: the SQLite pool has a
	// single connection (SetMaxOpenConns(1)) and hasColumn() opens its own query,
	// so calling it while a tx is open deadlocks. Same pattern as columnMigrations.
	if !s.hasColumn("device_tokens", "epoch") {
		if _, err := s.db.Exec(`ALTER TABLE device_tokens ADD COLUMN epoch INTEGER NOT NULL DEFAULT 0`); err != nil &&
			!strings.Contains(err.Error(), "duplicate column") {
			return fmt.Errorf("db: client build device_tokens.epoch: %w", err)
		}
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	var complete int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM betterdesk_migrations WHERE name = ? AND status = 'complete'`, NextClientBuildsMigration).Scan(&complete); err != nil {
		return err
	}
	for _, stmt := range clientBuildSQLiteStatements {
		if _, err := tx.Exec(stmt); err != nil {
			return fmt.Errorf("db: client build schema: %w", err)
		}
	}
	if _, err := tx.Exec(`INSERT OR IGNORE INTO client_build_state (id, client_token_epoch) VALUES (1, 0)`); err != nil {
		return err
	}
	if complete > 0 {
		if err := tx.Commit(); err != nil {
			return err
		}
		if epoch, err := s.loadClientTokenEpoch(); err == nil {
			s.setEpochCache(epoch)
		}
		return nil
	}
	details, err := json.Marshal(clientBuildsMigrationSummary{Version: NextClientBuildsMigration})
	if err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT INTO betterdesk_migrations (name, status, details) VALUES (?, 'complete', ?)
		ON CONFLICT(name) DO UPDATE SET status = 'complete', details = excluded.details, completed_at = CURRENT_TIMESTAMP`,
		NextClientBuildsMigration, string(details)); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if epoch, err := s.loadClientTokenEpoch(); err == nil {
		s.setEpochCache(epoch)
	}
	return nil
}

func (pg *PostgresDB) migrateNextClientBuilds() error {
	ctx, cancel := pg.opCtx()
	defer cancel()
	tx, err := pg.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext($1))`, NextClientBuildsMigration); err != nil {
		return err
	}
	var complete int
	if err := tx.QueryRow(ctx, `SELECT COUNT(*) FROM betterdesk_migrations WHERE name = $1 AND status = 'complete'`, NextClientBuildsMigration).Scan(&complete); err != nil {
		return err
	}
	for _, stmt := range clientBuildPostgresStatements {
		if _, err := tx.Exec(ctx, stmt); err != nil {
			return fmt.Errorf("db: client build schema: %w", err)
		}
	}
	if _, err := tx.Exec(ctx, `ALTER TABLE device_tokens ADD COLUMN IF NOT EXISTS epoch INTEGER NOT NULL DEFAULT 0`); err != nil {
		return fmt.Errorf("db: client build device_tokens.epoch: %w", err)
	}
	if _, err := tx.Exec(ctx, `INSERT INTO client_build_state (id, client_token_epoch) VALUES (1, 0) ON CONFLICT (id) DO NOTHING`); err != nil {
		return err
	}
	if complete > 0 {
		if err := tx.Commit(ctx); err != nil {
			return err
		}
		if epoch, err := pg.loadClientTokenEpoch(); err == nil {
			pg.setEpochCache(epoch)
		}
		return nil
	}
	details, err := json.Marshal(clientBuildsMigrationSummary{Version: NextClientBuildsMigration})
	if err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO betterdesk_migrations (name, status, details) VALUES ($1, 'complete', $2)
		ON CONFLICT(name) DO UPDATE SET status = 'complete', details = excluded.details, completed_at = CURRENT_TIMESTAMP`,
		NextClientBuildsMigration, string(details)); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	if epoch, err := pg.loadClientTokenEpoch(); err == nil {
		pg.setEpochCache(epoch)
	}
	return nil
}
