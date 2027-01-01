package db

// Safe, one-way consolidation of the legacy Node.js auth.db into the selected
// SQLite database. The legacy file is never changed or deleted by this code.

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

const sqliteAuthConsolidationName = "sqlite_auth_consolidation_v1"

var sqliteIdentifier = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// userMergeOptions carries the non-secret knobs the users merge needs.
//
// It is a value type so the merge helpers stay testable without a database
// handle: Warnf routes warnings into the report the operator reads.
type userMergeOptions struct {
	PreferTargetCredentials bool
	Warnf                   func(format string, args ...any)
}

func (o userMergeOptions) warnf(format string, args ...any) {
	if o.Warnf != nil {
		o.Warnf(format, args...)
	}
}

// SQLiteAuthConsolidationOptions controls a safe auth.db migration. Services
// using either database must be stopped before a non-dry-run migration.
type SQLiteAuthConsolidationOptions struct {
	DBPath     string
	AuthDBPath string
	BackupDir  string
	DryRun     bool
	Now        func() time.Time
	// PreferTargetCredentials keeps the target (Go server) password hash and
	// role/MFA state when the same account exists on both sides with different
	// credential material (bcrypt in the console, pbkdf2 in the server).
	//
	// This is opt-in on purpose: two different hashes or roles can mean two
	// different accounts sharing a username, and silently picking one would
	// hand access to whoever holds it. Without this flag the migration keeps
	// failing loudly, names the fields that differ, and asks an operator to
	// resolve the account by hand.
	PreferTargetCredentials bool
}

// SQLiteAuthConsolidationReport is safe to display in an updater or CLI. It
// deliberately includes no user credentials, tokens, or other secret values.
type SQLiteAuthConsolidationReport struct {
	SourcePath       string   `json:"source_path"`
	TargetPath       string   `json:"target_path"`
	DryRun           bool     `json:"dry_run"`
	AlreadyComplete  bool     `json:"already_complete"`
	SourceSHA256     string   `json:"source_sha256,omitempty"`
	TargetBackupPath string   `json:"target_backup_path,omitempty"`
	SourceBackupPath string   `json:"source_backup_path,omitempty"`
	CandidatePath    string   `json:"candidate_path,omitempty"`
	TablesCopied     []string `json:"tables_copied,omitempty"`
	Warnings         []string `json:"warnings,omitempty"`
}

type sqliteColumn struct {
	Name string
	Type string
	PK   int
}

// ConsolidateSQLiteAuth moves the legacy auth.db content into a candidate copy
// of DBPath, validates it, then atomically replaces DBPath. If anything fails
// before the final rename the active database is untouched. Any conflicting
// data aborts the migration rather than silently picking a winner.
func ConsolidateSQLiteAuth(opts SQLiteAuthConsolidationOptions) (*SQLiteAuthConsolidationReport, error) {
	if strings.TrimSpace(opts.DBPath) == "" || strings.TrimSpace(opts.AuthDBPath) == "" {
		return nil, errors.New("sqlite auth consolidation requires both DBPath and AuthDBPath")
	}
	if isPostgresDSN(opts.DBPath) {
		return nil, errors.New("sqlite auth consolidation is not applicable to PostgreSQL")
	}

	targetPath, err := filepath.Abs(opts.DBPath)
	if err != nil {
		return nil, fmt.Errorf("resolve target database path: %w", err)
	}
	sourcePath, err := filepath.Abs(opts.AuthDBPath)
	if err != nil {
		return nil, fmt.Errorf("resolve legacy auth database path: %w", err)
	}
	if samePath(targetPath, sourcePath) {
		return nil, errors.New("legacy auth database and target database must be different files")
	}
	if _, err := os.Stat(targetPath); err != nil {
		return nil, fmt.Errorf("target database unavailable: %w", err)
	}
	if _, err := os.Stat(sourcePath); err != nil {
		return nil, fmt.Errorf("legacy auth database unavailable: %w", err)
	}

	report := &SQLiteAuthConsolidationReport{
		SourcePath: sourcePath,
		TargetPath: targetPath,
		DryRun:     opts.DryRun,
	}
	if complete, err := SQLiteAuthConsolidated(targetPath); err != nil {
		return nil, err
	} else if complete {
		report.AlreadyComplete = true
		return report, nil
	}

	if err := validateSQLiteFile(sourcePath); err != nil {
		return nil, fmt.Errorf("legacy auth database validation failed: %w", err)
	}
	if err := validateSQLiteFile(targetPath); err != nil {
		return nil, fmt.Errorf("target database validation failed: %w", err)
	}
	sourceHash, err := fileSHA256(sourcePath)
	if err != nil {
		return nil, fmt.Errorf("hash legacy auth database: %w", err)
	}
	report.SourceSHA256 = sourceHash

	mergeOpts := userMergeOptions{
		PreferTargetCredentials: opts.PreferTargetCredentials,
		Warnf: func(format string, args ...any) {
			report.Warnings = append(report.Warnings, fmt.Sprintf(format, args...))
		},
	}

	if opts.DryRun {
		// The dry run used to only list users and tables, so it reported
		// success for migrations that could never succeed (hash format
		// conflicts, foreign key ordering, profile column conflicts). Run the
		// real consolidation against throwaway snapshots instead.
		return dryRunConsolidation(targetPath, sourcePath, sourceHash, report, mergeOpts)
	}

	now := time.Now
	if opts.Now != nil {
		now = opts.Now
	}
	stamp := now().UTC().Format("20060102T150405Z")
	backupDir := opts.BackupDir
	if strings.TrimSpace(backupDir) == "" {
		backupDir = filepath.Join(filepath.Dir(targetPath), "backups")
	}
	if err := os.MkdirAll(backupDir, 0700); err != nil {
		return nil, fmt.Errorf("create consolidation backup directory: %w", err)
	}

	targetBackup := filepath.Join(backupDir, filepath.Base(targetPath)+".pre-auth-consolidation-"+stamp)
	sourceBackup := filepath.Join(backupDir, filepath.Base(sourcePath)+".legacy-auth-"+stamp)
	candidatePath := targetPath + ".auth-consolidation-" + stamp + ".candidate"
	if err := sqliteSnapshot(targetPath, targetBackup); err != nil {
		return nil, fmt.Errorf("backup target database: %w", err)
	}
	if err := sqliteSnapshot(sourcePath, sourceBackup); err != nil {
		return nil, fmt.Errorf("backup legacy auth database: %w", err)
	}
	if err := sqliteSnapshot(targetPath, candidatePath); err != nil {
		return nil, fmt.Errorf("create candidate database: %w", err)
	}
	report.TargetBackupPath = targetBackup
	report.SourceBackupPath = sourceBackup
	report.CandidatePath = candidatePath

	candidate, err := openSQLiteReadWrite(candidatePath)
	if err != nil {
		return nil, err
	}
	defer candidate.Close()
	defer os.Remove(candidatePath)

	if err := migrateLegacyAuthIntoCandidate(candidate, sourcePath, sourceHash, &report.TablesCopied, mergeOpts); err != nil {
		return nil, fmt.Errorf("migrate legacy auth into candidate: %w", err)
	}
	if err := validateSQLiteDB(candidate); err != nil {
		return nil, fmt.Errorf("candidate database validation failed: %w", err)
	}
	if err := candidate.Close(); err != nil {
		return nil, fmt.Errorf("close candidate database: %w", err)
	}

	// Keep the existing DB as a second rollback path. os.Rename is atomic on a
	// single volume; the candidate is always created alongside the target.
	rollbackPath := targetPath + ".pre-auth-consolidation-" + stamp
	if err := os.Rename(targetPath, rollbackPath); err != nil {
		return nil, fmt.Errorf("stage original target database for rollback: %w", err)
	}
	if err := os.Rename(candidatePath, targetPath); err != nil {
		_ = os.Rename(rollbackPath, targetPath)
		return nil, fmt.Errorf("activate consolidated candidate: %w", err)
	}
	// Prevent the deferred cleanup from removing the activated file.
	report.CandidatePath = ""
	return report, nil
}

// dryRunConsolidation exercises the real migration against throwaway copies of
// both databases and then discards them.
//
// The old dry run only compared ids/usernames and listed tables, so it passed
// for migrations that failed minutes later on a real install. Running the real
// code path means the dry run fails exactly where the real run would, without
// touching either database.
func dryRunConsolidation(targetPath, sourcePath, sourceHash string, report *SQLiteAuthConsolidationReport, mergeOpts userMergeOptions) (*SQLiteAuthConsolidationReport, error) {
	tempDir, err := os.MkdirTemp("", "betterdesk-auth-dry-run-")
	if err != nil {
		return nil, fmt.Errorf("create dry run directory: %w", err)
	}
	defer os.RemoveAll(tempDir)

	candidateTarget := filepath.Join(tempDir, "target.sqlite3")
	candidateSource := filepath.Join(tempDir, "auth.sqlite3")
	if err := sqliteSnapshot(targetPath, candidateTarget); err != nil {
		return nil, fmt.Errorf("dry run: snapshot target database: %w", err)
	}
	if err := sqliteSnapshot(sourcePath, candidateSource); err != nil {
		return nil, fmt.Errorf("dry run: snapshot legacy auth database: %w", err)
	}

	if err := validateUserCollisions(candidateTarget, candidateSource); err != nil {
		return nil, err
	}

	candidate, err := openSQLiteReadWrite(candidateTarget)
	if err != nil {
		return nil, fmt.Errorf("dry run: open candidate: %w", err)
	}
	defer candidate.Close()

	var copied []string
	if err := migrateLegacyAuthIntoCandidate(candidate, candidateSource, sourceHash, &copied, mergeOpts); err != nil {
		return nil, fmt.Errorf("dry run: migrate legacy auth into candidate: %w", err)
	}
	if err := validateSQLiteDB(candidate); err != nil {
		return nil, fmt.Errorf("dry run: candidate database validation failed: %w", err)
	}
	report.TablesCopied = copied
	return report, nil
}

// RollbackSQLiteAuth replaces DBPath with a known-good snapshot generated by
// ConsolidateSQLiteAuth. It never deletes the failed active DB.
func RollbackSQLiteAuth(dbPath, backupPath string) error {
	if isPostgresDSN(dbPath) {
		return errors.New("sqlite auth rollback is not applicable to PostgreSQL")
	}
	targetPath, err := filepath.Abs(dbPath)
	if err != nil {
		return err
	}
	sourcePath, err := filepath.Abs(backupPath)
	if err != nil {
		return err
	}
	if err := validateSQLiteFile(sourcePath); err != nil {
		return fmt.Errorf("rollback snapshot validation failed: %w", err)
	}
	stamp := time.Now().UTC().Format("20060102T150405Z")
	failedPath := targetPath + ".failed-auth-consolidation-" + stamp
	if err := os.Rename(targetPath, failedPath); err != nil {
		return fmt.Errorf("stage failed target database: %w", err)
	}
	if err := sqliteSnapshot(sourcePath, targetPath); err != nil {
		_ = os.Rename(failedPath, targetPath)
		return fmt.Errorf("restore snapshot: %w", err)
	}
	return nil
}

// SQLiteAuthConsolidated reports whether the selected SQLite database already
// contains the successful, versioned consolidation marker.
func SQLiteAuthConsolidated(dbPath string) (bool, error) {
	if isPostgresDSN(dbPath) {
		return true, nil
	}
	if _, err := os.Stat(dbPath); err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, err
	}
	db, err := openSQLiteReadOnly(dbPath)
	if err != nil {
		return false, err
	}
	defer db.Close()
	var count int
	err = db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='betterdesk_migrations'`).Scan(&count)
	if err != nil || count == 0 {
		return false, nil
	}
	var marker int
	err = db.QueryRow(`SELECT COUNT(*) FROM betterdesk_migrations WHERE name = ? AND status = 'complete'`, sqliteAuthConsolidationName).Scan(&marker)
	if err != nil {
		return false, nil
	}
	return marker > 0, nil
}

func migrateLegacyAuthIntoCandidate(candidate *sql.DB, sourcePath, sourceHash string, copied *[]string, opts userMergeOptions) error {
	// Snapshot existing violations before touching anything, so the merge is
	// only blamed for foreign key problems it actually introduces.
	baseline, err := foreignKeyBaseline(candidate)
	if err != nil {
		return err
	}
	if _, err := candidate.Exec(`ATTACH DATABASE ? AS legacy_auth`, sourcePath); err != nil {
		return fmt.Errorf("attach legacy auth database: %w", err)
	}
	defer candidate.Exec(`DETACH DATABASE legacy_auth`)

	// The candidate is a disposable snapshot, so a failed merge can simply be
	// discarded. Avoid a long explicit transaction across an attached database:
	// it can self-deadlock with SQLite driver connection pooling.
	if _, err := candidate.Exec(`
		CREATE TABLE IF NOT EXISTS betterdesk_migrations (
			name TEXT PRIMARY KEY,
			status TEXT NOT NULL,
			source_sha256 TEXT NOT NULL DEFAULT '',
			completed_at TEXT NOT NULL DEFAULT (datetime('now')),
			details TEXT NOT NULL DEFAULT ''
		)`); err != nil {
		return err
	}
	if _, err := candidate.Exec(`
		INSERT INTO betterdesk_migrations (name, status, source_sha256, details)
		VALUES (?, 'running', ?, 'auth.db to db_v2.sqlite3 consolidation')
		ON CONFLICT(name) DO UPDATE SET status='running', source_sha256=excluded.source_sha256,
			completed_at=datetime('now')`, sqliteAuthConsolidationName, sourceHash); err != nil {
		return err
	}

	sourceTables, err := sqliteTablesAttached(candidate, "legacy_auth")
	if err != nil {
		return err
	}
	targetTables, err := sqliteTables(candidate)
	if err != nil {
		return err
	}
	if _, ok := sourceTables["users"]; !ok {
		return errors.New("legacy auth database has no users table")
	}
	if _, ok := targetTables["users"]; !ok {
		return errors.New("target database has no users table")
	}
	if err := ensureUserColumns(candidate); err != nil {
		return err
	}
	if err := ensureUsersCompatible(candidate, opts); err != nil {
		return err
	}

	// Pass 1: create every missing legacy table before any row is inserted.
	// Creating and filling one table at a time in alphabetical order breaks on
	// foreign keys (alert_history references alert_rules, user_group_members
	// references user_groups, ...) because the candidate runs with
	// _foreign_keys=ON and the parent may sort later than the child.
	tableNames := sortedKeys(sourceTables)
	for _, table := range tableNames {
		if table == "sqlite_sequence" || table == "address_books" || table == "users" {
			continue
		}
		if !sqliteIdentifier.MatchString(table) {
			return fmt.Errorf("unsafe legacy table name %q", table)
		}
		if _, exists := targetTables[table]; exists {
			continue
		}
		if err := createLegacyTable(candidate, sourceTables[table]); err != nil {
			return fmt.Errorf("create legacy table %s: %w", table, err)
		}
		targetTables[table] = sourceTables[table]
	}

	// Pass 2: copy rows now that every parent table exists. Row order is still
	// alphabetical, so a child may be filled before its parent; foreign keys
	// are disabled for the copy and re-checked explicitly below. This is safe
	// because the candidate is a disposable snapshot and the check must pass
	// before it can replace the live database.
	// PRAGMA foreign_keys is a no-op inside a transaction; this runs outside one.
	if _, err := candidate.Exec(`PRAGMA foreign_keys=OFF`); err != nil {
		return err
	}
	// Panel state tables are merged below instead of copied: both consoles used
	// independent autoincrement ids and natural keys (guid, name, target) that
	// can collide without being a real conflict.
	specialTables := map[string]bool{
		"address_books":                     true,
		"audit_log":                         true,
		"betterdesk_migrations":             true,
		"device_folder_assignments":         true,
		"device_group_members":              true,
		"device_group_user_access":          true,
		"device_group_user_group_access":    true,
		"device_groups":                     true,
		"folders":                           true,
		"migration_notice_acknowledgements": true,
		"panel_access_policies":             true,
		"role_permissions":                  true,
		"settings":                          true,
		"strategies":                        true,
		"strategy_assignments":              true,
		"user_group_members":                true,
		"user_groups":                       true,
		"user_peer_grants":                  true,
		"users":                             true,
	}
	for _, table := range tableNames {
		if table == "sqlite_sequence" || specialTables[table] {
			continue
		}
		if err := copyCompatibleTable(candidate, table); err != nil {
			return fmt.Errorf("copy legacy table %s: %w", table, err)
		}
		*copied = append(*copied, table)
	}

	// users is deliberately not part of the generic copy. ensureUserColumns has
	// just added console profile columns, so a byte-for-byte row comparison
	// reports a conflict for any account with a non-empty profile field. It
	// also has to insert accounts that only exist in the console, which the
	// generic copy never did.
	mergedUsers, err := mergeUsers(candidate, opts)
	if err != nil {
		return fmt.Errorf("merge users: %w", err)
	}
	if mergedUsers > 0 {
		*copied = append(*copied, "users")
	}

	// audit_log is append-only and both databases number its rows from 1, so a
	// shared primary key is two different events, not a conflict.
	if _, hasAuditLog := sourceTables["audit_log"]; hasAuditLog {
		mergedAudit, err := mergeAuditLog(candidate)
		if err != nil {
			return fmt.Errorf("merge legacy table audit_log: %w", err)
		}
		if mergedAudit > 0 {
			*copied = append(*copied, "audit_log")
		}
	}

	// Panel groups, folder, strategy and role state were written independently
	// by the Node console (auth.db) and the Go console (db_v2). Both number rows
	// from 1, so a shared primary key does not mean the same record. They are
	// merged by their natural key; the target (Go server) row wins on a match
	// and legacy-only rows are appended, remapping child rows to the target id.
	userGroupMap, hasUserGroups, err := mergePanelUserGroups(candidate, sourceTables, copied)
	if err != nil {
		return err
	}
	if err := mergePanelDeviceGroups(candidate, sourceTables, userGroupMap, hasUserGroups, copied); err != nil {
		return err
	}
	folderMap, err := mergePanelFolders(candidate, sourceTables, copied)
	if err != nil {
		return err
	}

	// device_folder_assignments maps device_id to folder_id. The same device
	// can exist in both databases with a different folder after the operator
	// moved it in the panel. The target (Go server) folder assignment is
	// authoritative; only console-only devices are appended.
	if _, hasDFA := sourceTables["device_folder_assignments"]; hasDFA {
		mergedDFA, err := mergeDeviceFolderAssignments(candidate, folderMap)
		if err != nil {
			return fmt.Errorf("merge legacy table device_folder_assignments: %w", err)
		}
		if mergedDFA > 0 {
			*copied = append(*copied, "device_folder_assignments")
		}
	}

	if err := mergePanelStrategies(candidate, sourceTables, copied); err != nil {
		return err
	}
	if err := mergePanelAccessState(candidate, sourceTables, copied); err != nil {
		return err
	}

	// settings is a key/value store keyed by setting name. Both consoles write
	// it once consolidation flipped SQLITE_AUTH_DB_MODE=consolidated (the Node
	// console created its legacy table inside db_v2), so a shared key with a
	// different value is normal panel drift, not a conflict. The target (Go
	// server) value is authoritative; console-only keys are appended.
	if _, hasSettings := sourceTables["settings"]; hasSettings {
		if _, exists := targetTables["settings"]; !exists {
			if err := createLegacyTable(candidate, sourceTables["settings"]); err != nil {
				return fmt.Errorf("create legacy table settings: %w", err)
			}
			targetTables["settings"] = sourceTables["settings"]
		}
		mergedSettings, err := mergeIgnoreDuplicateRows(candidate, "settings")
		if err != nil {
			return fmt.Errorf("merge legacy table settings: %w", err)
		}
		if mergedSettings > 0 {
			*copied = append(*copied, "settings")
		}
	}

	// betterdesk_migrations is a bookkeeping ledger keyed by migration name.
	// Both databases record their own migrations, so the same name can exist
	// on both sides with different timestamps or details. The target (Go
	// server) row is authoritative; console-only entries are appended.
	if _, hasMigrations := sourceTables["betterdesk_migrations"]; hasMigrations {
		mergedMigrations, err := mergeBetterdeskMigrations(candidate)
		if err != nil {
			return fmt.Errorf("merge legacy table betterdesk_migrations: %w", err)
		}
		if mergedMigrations > 0 {
			*copied = append(*copied, "betterdesk_migrations")
		}
	}

	if _, hasAddressBooks := sourceTables["address_books"]; hasAddressBooks {
		if err := copyAddressBooks(candidate); err != nil {
			return err
		}
		*copied = append(*copied, "address_books")
	}
	if err := mergeMissingUserProfileFields(candidate); err != nil {
		return err
	}
	// Re-enable enforcement. The pre-existing database may already contain
	// foreign key violations (a long-running install accumulates orphaned
	// audit_log rows for deleted users), so the migration must not require a
	// pristine database: it records the baseline before copying and fails only
	// if the merge introduced NEW violations.
	if _, err := candidate.Exec(`PRAGMA foreign_keys=ON`); err != nil {
		return err
	}
	if err := checkForeignKeys(candidate, baseline); err != nil {
		return err
	}
	if _, err := candidate.Exec(`
		UPDATE betterdesk_migrations
		SET status='complete', completed_at=datetime('now')
		WHERE name = ?`, sqliteAuthConsolidationName); err != nil {
		return err
	}
	return nil
}

func ensureUserColumns(candidate *sql.DB) error {
	legacyCols, err := sqliteColumns(candidate, "legacy_auth", "users")
	if err != nil {
		return err
	}
	targetCols, err := sqliteColumns(candidate, "main", "users")
	if err != nil {
		return err
	}
	existing := make(map[string]bool, len(targetCols))
	for _, col := range targetCols {
		existing[col.Name] = true
	}
	for _, col := range legacyCols {
		if existing[col.Name] || col.Name == "id" {
			continue
		}
		// Profile metadata is safe to add as nullable text. Authentication
		// columns already exist in the Go schema and are handled separately.
		if !sqliteIdentifier.MatchString(col.Name) {
			return fmt.Errorf("unsafe users column name %q", col.Name)
		}
		if _, err := candidate.Exec(`ALTER TABLE users ADD COLUMN "` + col.Name + `" TEXT DEFAULT ''`); err != nil {
			return fmt.Errorf("add users.%s: %w", col.Name, err)
		}
	}
	return nil
}

func ensureUsersCompatible(candidate *sql.DB, opts userMergeOptions) error {
	rows, err := candidate.Query(`
		SELECT id, username, COALESCE(password_hash,''), COALESCE(role,''), COALESCE(totp_secret,''), COALESCE(totp_enabled,0)
		FROM legacy_auth.users ORDER BY id`)
	if err != nil {
		return err
	}
	type legacyUser struct {
		id          int64
		username    string
		password    string
		role        string
		totpSecret  string
		totpEnabled int
	}
	var users []legacyUser
	for rows.Next() {
		var user legacyUser
		if err := rows.Scan(&user.id, &user.username, &user.password, &user.role, &user.totpSecret, &user.totpEnabled); err != nil {
			rows.Close()
			return err
		}
		users = append(users, user)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	for _, user := range users {
		var targetID int64
		var targetHash, targetRole, targetSecret string
		var targetEnabled int
		err = candidate.QueryRow(`
			SELECT id, COALESCE(password_hash,''), COALESCE(role,''), COALESCE(totp_secret,''), COALESCE(totp_enabled,0)
			FROM users WHERE username = ?`, user.username).Scan(&targetID, &targetHash, &targetRole, &targetSecret, &targetEnabled)
		if errors.Is(err, sql.ErrNoRows) {
			var otherUsername string
			err = candidate.QueryRow(`SELECT username FROM users WHERE id = ?`, user.id).Scan(&otherUsername)
			if err == nil {
				return fmt.Errorf("user id collision: legacy %q uses id %d already owned by %q", user.username, user.id, otherUsername)
			}
			if !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			continue
		}
		if err != nil {
			return err
		}
		if targetID != user.id {
			return fmt.Errorf("user identity conflict for %q: legacy id %d, target id %d", user.username, user.id, targetID)
		}
		if targetRole == user.role && targetSecret == user.totpSecret && targetEnabled == user.totpEnabled {
			if targetHash == user.password {
				continue
			}
			// Same identity and MFA state, different hash text. That is usually
			// just two encodings of one password (bcrypt in the console,
			// pbkdf2 in the Go server), but it can also be two different
			// passwords, so it only proceeds with explicit consent.
			if !opts.PreferTargetCredentials {
				return fmt.Errorf("credential or role conflict for user %q: password hashes differ (%s vs %s); resolve manually before consolidation or rerun with -migrate-sqlite-auth-prefer-target-credentials to keep the target hash", user.username, hashFormatLabel(targetHash), hashFormatLabel(user.password))
			}
			opts.warnf("user %q exists in both databases with a different password hash format (%s in target, %s in legacy auth); keeping the target hash", user.username, hashFormatLabel(targetHash), hashFormatLabel(user.password))
			continue
		}
		// Identity and MFA state diverge as well (or the hash differs on top of
		// them). List every differing field so the operator knows what to align
		// before retrying.
		var diffs []string
		if targetRole != user.role {
			diffs = append(diffs, fmt.Sprintf("role (target %q vs legacy %q)", targetRole, user.role))
		}
		if targetSecret != user.totpSecret {
			diffs = append(diffs, "TOTP secret (set in one database only)")
		}
		if targetEnabled != user.totpEnabled {
			diffs = append(diffs, fmt.Sprintf("TOTP enabled (target %d vs legacy %d)", targetEnabled, user.totpEnabled))
		}
		if targetHash != user.password {
			diffs = append(diffs, fmt.Sprintf("password hash (%s vs %s)", hashFormatLabel(targetHash), hashFormatLabel(user.password)))
		}
		if !opts.PreferTargetCredentials {
			return fmt.Errorf("credential or role conflict for user %q: %s; resolve manually before consolidation or rerun with -migrate-sqlite-auth-prefer-target-credentials to keep the target values", user.username, strings.Join(diffs, "; "))
		}
		opts.warnf("user %q exists in both databases with different credentials (%s); keeping the target values", user.username, strings.Join(diffs, "; "))
	}
	return nil
}

// hashFormatLabel names a password hash scheme without revealing the hash.
// Reports and error messages end up in logs and pasted issue comments.
func hashFormatLabel(hash string) string {
	switch {
	case hash == "":
		return "empty"
	case strings.HasPrefix(hash, "$2a$"), strings.HasPrefix(hash, "$2b$"), strings.HasPrefix(hash, "$2y$"):
		return "bcrypt"
	case strings.HasPrefix(hash, "pbkdf2-sha256$"), strings.HasPrefix(hash, "pbkdf2$"):
		return "pbkdf2-sha256"
	case strings.HasPrefix(hash, "$argon2"):
		return "argon2"
	case strings.HasPrefix(hash, "scrypt$"):
		return "scrypt"
	default:
		return "unknown-format"
	}
}

// mergeUsers copies console-only accounts into the consolidated database and
// leaves shared accounts alone.
//
// The generic copyCompatibleTable cannot do this: ensureUserColumns adds the
// console's profile columns to the target users table right before the copy,
// so any shared account with a non-empty preferred_language/email/phone and so
// on looks like a "conflicting row". This function therefore compares only the
// authentication columns and inserts the accounts that are genuinely missing
// instead of dropping them.
//
// Accounts present in both databases have already been reconciled by
// ensureUsersCompatible, which aborts on a real credential or role conflict
// unless PreferTargetCredentials keeps the target values.
func mergeUsers(candidate *sql.DB, opts userMergeOptions) (int, error) {
	legacyCols, err := sqliteColumns(candidate, "legacy_auth", "users")
	if err != nil {
		return 0, err
	}
	targetCols, err := sqliteColumns(candidate, "main", "users")
	if err != nil {
		return 0, err
	}
	targetSet := make(map[string]bool, len(targetCols))
	for _, col := range targetCols {
		targetSet[col.Name] = true
	}

	// Only copy columns that exist on both sides; the target may have grown
	// profile columns that the console never wrote.
	var cols []string
	for _, col := range legacyCols {
		if targetSet[col.Name] && sqliteIdentifier.MatchString(col.Name) {
			cols = append(cols, col.Name)
		}
	}
	if len(cols) == 0 {
		return 0, errors.New("users tables share no columns")
	}

	// Insert only rows whose username is absent from the target. Username is
	// the identity the rest of the migration joins on (address_books,
	// org_users, strategy_assignments), so username - not id - decides.
	inserted, err := candidate.Exec(`
		INSERT INTO users (` + quoteIdentifiers(cols) + `)
		SELECT ` + quoteIdentifiersPrefixed(cols, "legacy") + `
		FROM legacy_auth.users AS legacy
		WHERE NOT EXISTS (SELECT 1 FROM main.users AS target WHERE target.username = legacy.username)`)
	if err != nil {
		return 0, err
	}
	affected, err := inserted.RowsAffected()
	if err != nil {
		return 0, nil
	}
	if affected > 0 {
		opts.warnf("added %d account(s) that existed only in the console auth database", affected)
	}
	return int(affected), nil
}

func quoteIdentifiersPrefixed(names []string, prefix string) string {
	quoted := make([]string, len(names))
	for i, name := range names {
		quoted[i] = `"` + prefix + `"."` + name + `"`
	}
	return strings.Join(quoted, ", ")
}

// checkForeignKeys compares foreign key violations against a baseline taken
// before the copy and reports only the new ones.
//
// A long-running install can legitimately carry violations: audit_log rows for
// deleted users are a common example, and the reporter's install had dozens.
// Requiring a pristine database would block a migration that is otherwise
// correct, so the merge is judged by what it changes rather than by the
// absolute count.
func checkForeignKeys(candidate *sql.DB, baseline map[string]bool) error {
	current, err := collectForeignKeyViolations(candidate)
	if err != nil {
		return err
	}
	var introduced []string
	for _, violation := range current {
		if !baseline[violation] {
			introduced = append(introduced, violation)
			if len(introduced) >= 10 {
				break
			}
		}
	}
	if len(introduced) > 0 {
		return fmt.Errorf("consolidation introduced foreign key violations: %s; the legacy auth database references rows that do not exist in the target", strings.Join(introduced, ", "))
	}
	return nil
}

// collectForeignKeyViolations lists violated foreign keys as stable strings so
// two runs can be compared.
func collectForeignKeyViolations(candidate *sql.DB) ([]string, error) {
	rows, err := candidate.Query(`PRAGMA foreign_key_check`)
	if err != nil {
		return nil, fmt.Errorf("foreign key check: %w", err)
	}
	defer rows.Close()
	var violations []string
	for rows.Next() {
		var table string
		var rowid sql.NullInt64
		var parent string
		var fkid sql.NullInt64
		if err := rows.Scan(&table, &rowid, &parent, &fkid); err != nil {
			return nil, fmt.Errorf("foreign key check: %w", err)
		}
		violations = append(violations, fmt.Sprintf("%s#%d->%s", table, rowid.Int64, parent))
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("foreign key check: %w", err)
	}
	return violations, nil
}

// foreignKeyBaseline snapshots the violations that already exist, so the copy
// is only blamed for the ones it causes.
func foreignKeyBaseline(db *sql.DB) (map[string]bool, error) {
	violations, err := collectForeignKeyViolations(db)
	if err != nil {
		return nil, err
	}
	baseline := make(map[string]bool, len(violations))
	for _, violation := range violations {
		baseline[violation] = true
	}
	return baseline, nil
}

func mergeMissingUserProfileFields(candidate *sql.DB) error {
	cols, err := sqliteColumns(candidate, "main", "users")
	if err != nil {
		return err
	}
	legacyCols, err := sqliteColumns(candidate, "legacy_auth", "users")
	if err != nil {
		return err
	}
	legacySet := map[string]bool{}
	for _, col := range legacyCols {
		legacySet[col.Name] = true
	}
	for _, col := range cols {
		if !legacySet[col.Name] || col.Name == "id" || col.Name == "username" ||
			col.Name == "password_hash" || col.Name == "role" || col.Name == "totp_secret" ||
			col.Name == "totp_enabled" || col.Name == "totp_recovery_codes" {
			continue
		}
		if !sqliteIdentifier.MatchString(col.Name) {
			continue
		}
		q := `UPDATE users AS target SET "` + col.Name + `" = (
			SELECT legacy."` + col.Name + `" FROM legacy_auth.users AS legacy
			WHERE legacy.username = target.username
		) WHERE (target."` + col.Name + `" IS NULL OR target."` + col.Name + `" = '')
			AND EXISTS (SELECT 1 FROM legacy_auth.users AS legacy WHERE legacy.username = target.username
				AND legacy."` + col.Name + `" IS NOT NULL AND legacy."` + col.Name + `" != '')`
		if _, err := candidate.Exec(q); err != nil {
			return err
		}
	}
	return nil
}

func copyAddressBooks(candidate *sql.DB) error {
	targetCols, err := sqliteColumns(candidate, "main", "address_books")
	if err != nil {
		if strings.Contains(err.Error(), "no such table") {
			if err := createLegacyTable(candidate, `CREATE TABLE address_books (
				username TEXT NOT NULL, ab_type TEXT NOT NULL DEFAULT 'legacy', data TEXT DEFAULT '{}',
				updated_at TEXT DEFAULT (datetime('now')), PRIMARY KEY (username, ab_type))`); err != nil {
				return err
			}
			return copyAddressBooks(candidate)
		}
		return err
	}
	targetHasUsername := false
	for _, col := range targetCols {
		if col.Name == "username" {
			targetHasUsername = true
			break
		}
	}
	if !targetHasUsername {
		return copyCompatibleTable(candidate, "address_books")
	}
	rows, err := candidate.Query(`
		SELECT u.username, ab.ab_type, ab.data, COALESCE(ab.updated_at,'')
		FROM legacy_auth.address_books ab
		INNER JOIN legacy_auth.users u ON u.id = ab.user_id
		ORDER BY u.username, ab.ab_type`)
	if err != nil {
		return err
	}
	type legacyAddressBook struct {
		username  string
		abType    string
		data      string
		updatedAt string
	}
	var addressBooks []legacyAddressBook
	for rows.Next() {
		var addressBook legacyAddressBook
		if err := rows.Scan(&addressBook.username, &addressBook.abType, &addressBook.data, &addressBook.updatedAt); err != nil {
			rows.Close()
			return err
		}
		addressBooks = append(addressBooks, addressBook)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	for _, addressBook := range addressBooks {
		var existing string
		err = candidate.QueryRow(`SELECT data FROM address_books WHERE username = ? AND ab_type = ?`, addressBook.username, addressBook.abType).Scan(&existing)
		if err == nil {
			if existing != addressBook.data {
				return fmt.Errorf("address book conflict for user %q type %q", addressBook.username, addressBook.abType)
			}
			continue
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if _, err := candidate.Exec(`
			INSERT INTO address_books (username, ab_type, data, updated_at) VALUES (?, ?, ?, ?)`,
			addressBook.username, addressBook.abType, addressBook.data, addressBook.updatedAt); err != nil {
			return err
		}
	}
	return nil
}

func copyCompatibleTable(candidate *sql.DB, table string) error {
	sourceCols, err := sqliteColumns(candidate, "legacy_auth", table)
	if err != nil {
		return err
	}
	targetCols, err := sqliteColumns(candidate, "main", table)
	if err != nil {
		return err
	}
	targetSet := make(map[string]bool, len(targetCols))
	for _, col := range targetCols {
		targetSet[col.Name] = true
	}
	var cols []string
	var primary []string
	for _, col := range sourceCols {
		if targetSet[col.Name] {
			cols = append(cols, col.Name)
			if col.PK > 0 {
				primary = append(primary, col.Name)
			}
		}
	}
	if len(cols) == 0 {
		return fmt.Errorf("no common columns")
	}
	for _, col := range cols {
		if !sqliteIdentifier.MatchString(col) {
			return fmt.Errorf("unsafe column name %q", col)
		}
	}
	columnsSQL := quoteIdentifiers(cols)
	if len(primary) == 0 {
		_, err := candidate.Exec(`INSERT INTO "` + table + `" (` + columnsSQL + `)
			SELECT ` + columnsSQL + ` FROM legacy_auth."` + table + `"`)
		return err
	}
	predicates := make([]string, 0, len(primary))
	for _, col := range primary {
		predicates = append(predicates, `target."`+col+`" IS source."`+col+`"`)
	}
	different := make([]string, 0, len(cols))
	for _, col := range cols {
		different = append(different, `NOT (target."`+col+`" IS source."`+col+`")`)
	}
	columnList := make([]string, 0, len(primary))
	for _, col := range primary {
		columnList = append(columnList, `source."`+col+`"`)
	}
	pkSelection := strings.Join(columnList, ", ")
	if len(primary) > 1 {
		pkSelection = "concat_ws('|', " + pkSelection + ")"
	}
	conflictSQL := `SELECT ` + pkSelection + ` FROM legacy_auth."` + table + `" source
		INNER JOIN main."` + table + `" target ON ` + strings.Join(predicates, " AND ") +
		` WHERE ` + strings.Join(different, " OR ") + ` LIMIT 1`
	var conflict any
	err = candidate.QueryRow(conflictSQL).Scan(&conflict)
	if err == nil {
		// Name the exact colliding key: operators resolving issue #569 by hand
		// cannot tell which row the generic message referred to.
		return fmt.Errorf("conflicting row with the same primary key (%s=%s)", strings.Join(primary, ", "), formatPKValue(conflict))
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	_, err = candidate.Exec(`INSERT INTO "` + table + `" (` + columnsSQL + `)
		SELECT ` + columnsSQL + ` FROM legacy_auth."` + table + `" source
		WHERE NOT EXISTS (SELECT 1 FROM main."` + table + `" target WHERE ` + strings.Join(predicates, " AND ") + `)`)
	return err
}

// formatPKValue renders the colliding primary key value for an error message.
// Keys are identifiers (usernames, setting names, ids), never secrets, so the
// operator can locate the exact row without a sqlite client.
func formatPKValue(value any) string {
	switch v := value.(type) {
	case nil:
		return "NULL"
	case []byte:
		return string(v)
	case string:
		return v
	default:
		return fmt.Sprint(v)
	}
}

// mergeAuditLog appends legacy audit_log rows to the consolidated database.
// Rows keep their id where it is free, a row colliding with a different event
// is appended under a new id, and a row whose content is already present is
// skipped so a repeated attempt stays idempotent. Audit rows are never dropped
// or compared as conflicts: the two databases simply count independently.
func mergeAuditLog(candidate *sql.DB) (int64, error) {
	sourceCols, err := sqliteColumns(candidate, "legacy_auth", "audit_log")
	if err != nil {
		return 0, err
	}
	targetCols, err := sqliteColumns(candidate, "main", "audit_log")
	if err != nil {
		return 0, err
	}
	targetSet := make(map[string]bool, len(targetCols))
	for _, col := range targetCols {
		targetSet[col.Name] = true
	}
	var primary []string
	var cols []string
	for _, col := range sourceCols {
		if !targetSet[col.Name] {
			continue
		}
		if !sqliteIdentifier.MatchString(col.Name) {
			return 0, fmt.Errorf("unsafe column name %q", col.Name)
		}
		if col.PK > 0 {
			primary = append(primary, col.Name)
			continue
		}
		cols = append(cols, col.Name)
	}
	if len(primary) != 1 || len(cols) == 0 {
		// Unexpected shape (no surrogate key or nothing comparable): keep the
		// strict copy so a real divergence still surfaces.
		return 0, copyCompatibleTable(candidate, "audit_log")
	}

	pk := `"` + primary[0] + `"`
	sourceValues := make([]string, len(cols))
	contentMatch := make([]string, len(cols))
	for i, col := range cols {
		quoted := `"` + col + `"`
		sourceValues[i] = "s." + quoted
		contentMatch[i] = "t." + quoted + " IS s." + quoted
	}
	contentSQL := strings.Join(contentMatch, " AND ")
	columnsSQL := quoteIdentifiers(cols)

	// Free id and unseen content: keep the original id.
	keepID := `INSERT INTO main."audit_log" (` + pk + `, ` + columnsSQL + `)
		SELECT s.` + pk + `, ` + strings.Join(sourceValues, ", ") + `
		FROM legacy_auth."audit_log" s
		WHERE NOT EXISTS (SELECT 1 FROM main."audit_log" t WHERE t.` + pk + ` = s.` + pk + `)
		  AND NOT EXISTS (SELECT 1 FROM main."audit_log" t WHERE ` + contentSQL + `)`
	kept, err := candidate.Exec(keepID)
	if err != nil {
		return 0, err
	}
	keptRows, _ := kept.RowsAffected()

	// Taken id and unseen content: append under the next free id.
	newID := `INSERT INTO main."audit_log" (` + columnsSQL + `)
		SELECT ` + strings.Join(sourceValues, ", ") + `
		FROM legacy_auth."audit_log" s
		WHERE EXISTS (SELECT 1 FROM main."audit_log" t WHERE t.` + pk + ` = s.` + pk + `)
		  AND NOT EXISTS (SELECT 1 FROM main."audit_log" t WHERE ` + contentSQL + `)`
	appended, err := candidate.Exec(newID)
	if err != nil {
		return 0, err
	}
	appendedRows, _ := appended.RowsAffected()
	return keptRows + appendedRows, nil
}

// mergeDeviceFolderAssignments inserts legacy device folder assignments that
// do not already exist in the target. The target (Go server) folder_id wins
// when the same device exists in both databases, because the operator may
// have moved the device after the console snapshot was taken. When folder
// rows were merged under new ids, folderMap translates the legacy folder_id.
func mergeDeviceFolderAssignments(candidate *sql.DB, folderMap map[int64]int64) (int64, error) {
	rows, err := candidate.Query(`
		SELECT device_id, folder_id, COALESCE(assigned_at, '')
		FROM legacy_auth.device_folder_assignments ORDER BY rowid`)
	if err != nil {
		return 0, err
	}
	type assignment struct {
		deviceID   string
		folderID   int64
		assignedAt string
	}
	var assignments []assignment
	for rows.Next() {
		var a assignment
		if err := rows.Scan(&a.deviceID, &a.folderID, &a.assignedAt); err != nil {
			rows.Close()
			return 0, err
		}
		assignments = append(assignments, a)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return 0, err
	}

	var inserted int64
	for _, a := range assignments {
		folderID := a.folderID
		if folderMap != nil {
			mapped, ok := folderMap[a.folderID]
			if !ok {
				// The legacy folder row was not migrated (orphan assignment).
				// Keep the raw id only when it names a folder in the target.
				var exists int
				if err := candidate.QueryRow(`SELECT 1 FROM main.folders WHERE id = ?`, a.folderID).Scan(&exists); err != nil {
					continue
				}
			} else {
				folderID = mapped
			}
		}
		res, err := candidate.Exec(`
			INSERT OR IGNORE INTO main.device_folder_assignments (device_id, folder_id, assigned_at)
			VALUES (?, ?, ?)`, a.deviceID, folderID, a.assignedAt)
		if err != nil {
			return 0, err
		}
		if affected, err := res.RowsAffected(); err == nil {
			inserted += affected
		}
	}
	return inserted, nil
}

// mergePanelUserGroups merges user_groups by guid and user_group_members
// through the resulting id map. It returns the legacy id to target id mapping
// and whether the legacy database had a user_groups table at all.
func mergePanelUserGroups(candidate *sql.DB, sourceTables map[string]string, copied *[]string) (map[int64]int64, bool, error) {
	if _, has := sourceTables["user_groups"]; !has {
		return nil, false, nil
	}
	groupMap, inserted, err := mergeKeyedTable(candidate, "user_groups", []string{"guid"}, "id")
	if err != nil {
		return nil, false, fmt.Errorf("merge legacy table user_groups: %w", err)
	}
	if inserted > 0 {
		*copied = append(*copied, "user_groups")
	}
	if _, has := sourceTables["user_group_members"]; has {
		merged, err := mergeRemappedRows(candidate, "user_group_members", map[string]map[int64]int64{
			"user_group_id": groupMap,
		})
		if err != nil {
			return nil, false, fmt.Errorf("merge legacy table user_group_members: %w", err)
		}
		if merged > 0 {
			*copied = append(*copied, "user_group_members")
		}
	}
	return groupMap, true, nil
}

// mergePanelDeviceGroups merges device_groups by guid and the membership/ACL
// tables through the device group and user group id maps.
func mergePanelDeviceGroups(candidate *sql.DB, sourceTables map[string]string, userGroupMap map[int64]int64, hasUserGroups bool, copied *[]string) error {
	if _, has := sourceTables["device_groups"]; !has {
		return nil
	}
	groupMap, inserted, err := mergeKeyedTable(candidate, "device_groups", []string{"guid"}, "id")
	if err != nil {
		return fmt.Errorf("merge legacy table device_groups: %w", err)
	}
	if inserted > 0 {
		*copied = append(*copied, "device_groups")
	}
	children := []struct {
		table  string
		remaps map[string]map[int64]int64
	}{
		{"device_group_members", map[string]map[int64]int64{"device_group_id": groupMap}},
		{"device_group_user_access", map[string]map[int64]int64{"device_group_id": groupMap}},
		{"device_group_user_group_access", map[string]map[int64]int64{"device_group_id": groupMap}},
	}
	if hasUserGroups {
		children[2].remaps["user_group_id"] = userGroupMap
	}
	for _, child := range children {
		if _, has := sourceTables[child.table]; !has {
			continue
		}
		merged, err := mergeRemappedRows(candidate, child.table, child.remaps)
		if err != nil {
			return fmt.Errorf("merge legacy table %s: %w", child.table, err)
		}
		if merged > 0 {
			*copied = append(*copied, child.table)
		}
	}
	return nil
}

// mergePanelFolders merges folders by name. Both consoles have their own
// default folders, so a shared autoincrement id does not identify the same
// folder. The returned map is nil when the legacy database has no folders
// table, in which case legacy assignments keep their folder ids as-is.
func mergePanelFolders(candidate *sql.DB, sourceTables map[string]string, copied *[]string) (map[int64]int64, error) {
	if _, has := sourceTables["folders"]; !has {
		return nil, nil
	}
	folderMap, inserted, err := mergeKeyedTable(candidate, "folders", []string{"name"}, "id")
	if err != nil {
		return nil, fmt.Errorf("merge legacy table folders: %w", err)
	}
	if inserted > 0 {
		*copied = append(*copied, "folders")
	}
	return folderMap, nil
}

// mergePanelStrategies merges strategies by guid and strategy assignments by
// their (target_type, target_key) uniqueness key; the target row wins.
func mergePanelStrategies(candidate *sql.DB, sourceTables map[string]string, copied *[]string) error {
	if _, has := sourceTables["strategies"]; has {
		_, inserted, err := mergeKeyedTable(candidate, "strategies", []string{"guid"}, "id")
		if err != nil {
			return fmt.Errorf("merge legacy table strategies: %w", err)
		}
		if inserted > 0 {
			*copied = append(*copied, "strategies")
		}
	}
	if _, has := sourceTables["strategy_assignments"]; has {
		_, inserted, err := mergeKeyedTable(candidate, "strategy_assignments", []string{"target_type", "target_key"}, "id")
		if err != nil {
			return fmt.Errorf("merge legacy table strategy_assignments: %w", err)
		}
		if inserted > 0 {
			*copied = append(*copied, "strategy_assignments")
		}
	}
	return nil
}

// mergePanelAccessState merges the Next accounts access state and per-user
// grants. The target row wins on a shared identity; legacy-only rows are
// appended.
func mergePanelAccessState(candidate *sql.DB, sourceTables map[string]string, copied *[]string) error {
	for _, table := range []string{"panel_access_policies", "migration_notice_acknowledgements", "user_peer_grants"} {
		if _, has := sourceTables[table]; !has {
			continue
		}
		merged, err := mergeIgnoreDuplicateRows(candidate, table)
		if err != nil {
			return fmt.Errorf("merge legacy table %s: %w", table, err)
		}
		if merged > 0 {
			*copied = append(*copied, table)
		}
	}
	if _, has := sourceTables["role_permissions"]; has {
		_, inserted, err := mergeKeyedTable(candidate, "role_permissions", []string{"role", "permission"}, "id")
		if err != nil {
			return fmt.Errorf("merge legacy table role_permissions: %w", err)
		}
		if inserted > 0 {
			*copied = append(*copied, "role_permissions")
		}
	}
	return nil
}

// mergeKeyedTable merges legacy rows into main.<table> by a natural key (for
// example guid or a unique pair of columns). A target row with the same key
// wins and the legacy row is skipped; a legacy-only row is inserted with its
// original integer id when that id is free, or under a new id when it
// collides with an unrelated target row. The returned map translates every
// legacy id to the target id so child tables can be remapped.
func mergeKeyedTable(candidate *sql.DB, table string, keyCols []string, pkCol string) (map[int64]int64, int64, error) {
	sourceCols, err := sqliteColumns(candidate, "legacy_auth", table)
	if err != nil {
		return nil, 0, err
	}
	targetCols, err := sqliteColumns(candidate, "main", table)
	if err != nil {
		return nil, 0, err
	}
	targetSet := make(map[string]bool, len(targetCols))
	for _, col := range targetCols {
		targetSet[col.Name] = true
	}
	var cols []string
	common := make(map[string]bool)
	for _, col := range sourceCols {
		if !targetSet[col.Name] {
			continue
		}
		if !sqliteIdentifier.MatchString(col.Name) {
			return nil, 0, fmt.Errorf("unsafe column name %q", col.Name)
		}
		cols = append(cols, col.Name)
		common[col.Name] = true
	}
	if !common[pkCol] {
		return nil, 0, fmt.Errorf("primary key column %q missing", pkCol)
	}
	for _, key := range keyCols {
		if !common[key] {
			return nil, 0, fmt.Errorf("key column %q missing", key)
		}
	}

	rows, err := candidate.Query(`SELECT ` + quoteIdentifiers(cols) + ` FROM legacy_auth."` + table + `" ORDER BY rowid`)
	if err != nil {
		return nil, 0, err
	}
	index := make(map[string]int, len(cols))
	for i, col := range cols {
		index[col] = i
	}
	var legacyRows [][]any
	for rows.Next() {
		values := make([]any, len(cols))
		pointers := make([]any, len(cols))
		for i := range values {
			pointers[i] = &values[i]
		}
		if err := rows.Scan(pointers...); err != nil {
			rows.Close()
			return nil, 0, err
		}
		for i, value := range values {
			if raw, ok := value.([]byte); ok {
				values[i] = append([]byte(nil), raw...)
			}
		}
		legacyRows = append(legacyRows, values)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, 0, err
	}

	keyLookup := make([]string, len(keyCols))
	for i, key := range keyCols {
		keyLookup[i] = `"` + key + `" = ?`
	}
	whereKey := strings.Join(keyLookup, " AND ")
	idMap := make(map[int64]int64, len(legacyRows))
	var inserted int64
	for _, values := range legacyRows {
		legacyID, ok := toInt64(values[index[pkCol]])
		if !ok {
			return nil, 0, fmt.Errorf("table %s has a non-integer %s", table, pkCol)
		}
		keyArgs := make([]any, len(keyCols))
		for i, key := range keyCols {
			keyArgs[i] = values[index[key]]
		}
		var targetID int64
		err := candidate.QueryRow(`SELECT "`+pkCol+`" FROM main."`+table+`" WHERE `+whereKey+` LIMIT 1`, keyArgs...).Scan(&targetID)
		if err == nil {
			idMap[legacyID] = targetID
			continue
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return nil, 0, err
		}

		var taken int
		err = candidate.QueryRow(`SELECT 1 FROM main."`+table+`" WHERE "`+pkCol+`" = ?`, legacyID).Scan(&taken)
		useLegacyID := errors.Is(err, sql.ErrNoRows)
		if err != nil && !useLegacyID {
			return nil, 0, err
		}
		insertCols := cols
		insertValues := values
		if !useLegacyID {
			insertCols = make([]string, 0, len(cols)-1)
			insertValues = make([]any, 0, len(cols)-1)
			for i, col := range cols {
				if col == pkCol {
					continue
				}
				insertCols = append(insertCols, col)
				insertValues = append(insertValues, values[i])
			}
		}
		placeholders := make([]string, len(insertCols))
		for i := range placeholders {
			placeholders[i] = "?"
		}
		res, err := candidate.Exec(`INSERT INTO main."`+table+`" (`+quoteIdentifiers(insertCols)+`) VALUES (`+strings.Join(placeholders, ", ")+`)`, insertValues...)
		if err != nil {
			return nil, 0, err
		}
		newID := legacyID
		if !useLegacyID {
			assigned, err := res.LastInsertId()
			if err != nil {
				return nil, 0, err
			}
			newID = assigned
		}
		idMap[legacyID] = newID
		inserted++
	}
	return idMap, inserted, nil
}

// mergeRemappedRows copies legacy rows of a child table into the target,
// translating the listed id columns through the given maps and keeping the
// target row when the primary key already exists. Rows whose parent id has no
// mapping are skipped instead of introducing a foreign key violation.
func mergeRemappedRows(candidate *sql.DB, table string, remaps map[string]map[int64]int64) (int64, error) {
	sourceCols, err := sqliteColumns(candidate, "legacy_auth", table)
	if err != nil {
		return 0, err
	}
	targetCols, err := sqliteColumns(candidate, "main", table)
	if err != nil {
		return 0, err
	}
	targetSet := make(map[string]bool, len(targetCols))
	for _, col := range targetCols {
		targetSet[col.Name] = true
	}
	var cols []string
	index := make(map[string]int)
	for _, col := range sourceCols {
		if !targetSet[col.Name] {
			continue
		}
		if !sqliteIdentifier.MatchString(col.Name) {
			return 0, fmt.Errorf("unsafe column name %q", col.Name)
		}
		index[col.Name] = len(cols)
		cols = append(cols, col.Name)
	}
	for col := range remaps {
		if _, ok := index[col]; !ok {
			return 0, fmt.Errorf("remap column %q missing", col)
		}
	}

	rows, err := candidate.Query(`SELECT ` + quoteIdentifiers(cols) + ` FROM legacy_auth."` + table + `" ORDER BY rowid`)
	if err != nil {
		return 0, err
	}
	var legacyRows [][]any
	for rows.Next() {
		values := make([]any, len(cols))
		pointers := make([]any, len(cols))
		for i := range values {
			pointers[i] = &values[i]
		}
		if err := rows.Scan(pointers...); err != nil {
			rows.Close()
			return 0, err
		}
		for i, value := range values {
			if raw, ok := value.([]byte); ok {
				values[i] = append([]byte(nil), raw...)
			}
		}
		legacyRows = append(legacyRows, values)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return 0, err
	}

	placeholders := make([]string, len(cols))
	for i := range placeholders {
		placeholders[i] = "?"
	}
	var merged int64
	for _, values := range legacyRows {
		skip := false
		for col, mapping := range remaps {
			value, ok := toInt64(values[index[col]])
			if !ok {
				skip = true
				break
			}
			mapped, ok := mapping[value]
			if !ok {
				skip = true
				break
			}
			values[index[col]] = mapped
		}
		if skip {
			continue
		}
		res, err := candidate.Exec(`INSERT OR IGNORE INTO main."`+table+`" (`+quoteIdentifiers(cols)+`) VALUES (`+strings.Join(placeholders, ", ")+`)`, values...)
		if err != nil {
			return 0, err
		}
		if affected, err := res.RowsAffected(); err == nil {
			merged += affected
		}
	}
	return merged, nil
}

// mergeIgnoreDuplicateRows appends legacy rows whose primary key is not
// present in the target. It suits tables whose primary key is the full
// natural identity (panel access policies, migration acknowledgements and
// per-user grants): a shared row with a different timestamp is not a
// conflict, and the target row is authoritative.
func mergeIgnoreDuplicateRows(candidate *sql.DB, table string) (int64, error) {
	sourceCols, err := sqliteColumns(candidate, "legacy_auth", table)
	if err != nil {
		return 0, err
	}
	targetCols, err := sqliteColumns(candidate, "main", table)
	if err != nil {
		return 0, err
	}
	targetSet := make(map[string]bool, len(targetCols))
	for _, col := range targetCols {
		targetSet[col.Name] = true
	}
	var cols []string
	for _, col := range sourceCols {
		if !targetSet[col.Name] {
			continue
		}
		if !sqliteIdentifier.MatchString(col.Name) {
			return 0, fmt.Errorf("unsafe column name %q", col.Name)
		}
		cols = append(cols, col.Name)
	}
	if len(cols) == 0 {
		return 0, errors.New("no common columns")
	}
	res, err := candidate.Exec(`INSERT OR IGNORE INTO main."` + table + `" (` + quoteIdentifiers(cols) + `)
		SELECT ` + quoteIdentifiers(cols) + ` FROM legacy_auth."` + table + `"`)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func toInt64(value any) (int64, bool) {
	switch v := value.(type) {
	case int64:
		return v, true
	case int:
		return int64(v), true
	case int32:
		return int64(v), true
	case float64:
		return int64(v), true
	case []byte:
		var n int64
		if _, err := fmt.Sscan(string(v), &n); err == nil {
			return n, true
		}
	case string:
		var n int64
		if _, err := fmt.Sscan(v, &n); err == nil {
			return n, true
		}
	}
	return 0, false
}

// mergeBetterdeskMigrations appends legacy ledger entries that do not exist in
// the target. When the same migration name exists in both databases, the
// target (Go server) row wins because the server is authoritative after
// consolidation; the ledger is bookkeeping, not user data, so a differing
// status or timestamp must not abort the migration.
func mergeBetterdeskMigrations(candidate *sql.DB) (int64, error) {
	res, err := candidate.Exec(`
		INSERT INTO main.betterdesk_migrations (name, status, source_sha256, completed_at, details)
		SELECT legacy.name, legacy.status, legacy.source_sha256, legacy.completed_at, legacy.details
		FROM legacy_auth.betterdesk_migrations legacy
		WHERE NOT EXISTS (
			SELECT 1 FROM main.betterdesk_migrations target
			WHERE target.name = legacy.name
		)`)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func createLegacyTable(candidate *sql.DB, ddl string) error {
	if !strings.HasPrefix(strings.ToUpper(strings.TrimSpace(ddl)), "CREATE TABLE") {
		return errors.New("legacy schema is not a CREATE TABLE statement")
	}
	_, err := candidate.Exec(ddl)
	return err
}

func validateUserCollisions(targetPath, sourcePath string) error {
	target, err := openSQLiteReadOnly(targetPath)
	if err != nil {
		return err
	}
	defer target.Close()
	source, err := openSQLiteReadOnly(sourcePath)
	if err != nil {
		return err
	}
	defer source.Close()
	var sourceCount int
	if err := source.QueryRow(`SELECT COUNT(*) FROM users`).Scan(&sourceCount); err != nil {
		return fmt.Errorf("legacy auth users table: %w", err)
	}
	if sourceCount == 0 {
		return nil
	}
	// A dry run is deliberately conservative. The full candidate migration
	// repeats these checks transactionally before it can switch files.
	rows, err := source.Query(`SELECT id, username FROM users ORDER BY id`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var username string
		if err := rows.Scan(&id, &username); err != nil {
			return err
		}
		var targetUsername string
		err = target.QueryRow(`SELECT username FROM users WHERE id = ?`, id).Scan(&targetUsername)
		if err == nil && targetUsername != username {
			return fmt.Errorf("dry-run user id collision: legacy %q id %d conflicts with %q", username, id, targetUsername)
		}
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
	}
	return rows.Err()
}

func sqliteTables(db *sql.DB) (map[string]string, error) {
	rows, err := db.Query(`SELECT name, sql FROM sqlite_master
		WHERE type='table' AND name NOT LIKE 'sqlite_%' ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var name, ddl sql.NullString
		if err := rows.Scan(&name, &ddl); err != nil {
			return nil, err
		}
		if name.Valid && ddl.Valid {
			out[name.String] = ddl.String
		}
	}
	return out, rows.Err()
}

func sqliteTablesAttached(db *sql.DB, schema string) (map[string]string, error) {
	if !sqliteIdentifier.MatchString(schema) {
		return nil, errors.New("unsafe SQLite schema name")
	}
	rows, err := db.Query(`SELECT name, sql FROM ` + schema + `.sqlite_master
		WHERE type='table' AND name NOT LIKE 'sqlite_%' ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var name, ddl sql.NullString
		if err := rows.Scan(&name, &ddl); err != nil {
			return nil, err
		}
		if name.Valid && ddl.Valid {
			out[name.String] = ddl.String
		}
	}
	return out, rows.Err()
}

func sqliteColumns(db *sql.DB, schema, table string) ([]sqliteColumn, error) {
	if !sqliteIdentifier.MatchString(schema) || !sqliteIdentifier.MatchString(table) {
		return nil, errors.New("unsafe SQLite schema or table name")
	}
	rows, err := db.Query(`PRAGMA ` + schema + `.table_info("` + table + `")`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []sqliteColumn
	for rows.Next() {
		var cid int
		var col sqliteColumn
		var notNull int
		var defaultValue any
		if err := rows.Scan(&cid, &col.Name, &col.Type, &notNull, &defaultValue, &col.PK); err != nil {
			return nil, err
		}
		out = append(out, col)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("no such table %s.%s", schema, table)
	}
	return out, nil
}

func validateSQLiteFile(path string) error {
	db, err := openSQLiteReadOnly(path)
	if err != nil {
		return err
	}
	defer db.Close()
	return validateSQLiteDB(db)
}

func validateSQLiteDB(db *sql.DB) error {
	var integrity string
	if err := db.QueryRow(`PRAGMA integrity_check`).Scan(&integrity); err != nil {
		return err
	}
	if integrity != "ok" {
		return fmt.Errorf("integrity_check: %s", integrity)
	}
	// Foreign keys are deliberately not required to be violation-free here:
	// this validator also runs against the operator's existing database, and a
	// long-lived install can carry orphaned rows (an audit trail whose user was
	// deleted, for example). migrateLegacyAuthIntoCandidate compares against a
	// baseline instead and fails only on violations the merge introduces.
	return nil
}

func sqliteSnapshot(sourcePath, destinationPath string) error {
	if err := os.RemoveAll(destinationPath); err != nil {
		return err
	}
	db, err := openSQLiteReadWrite(sourcePath)
	if err != nil {
		return err
	}
	defer db.Close()
	if _, err := db.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`); err != nil {
		return err
	}
	if _, err := db.Exec(`VACUUM INTO ?`, destinationPath); err != nil {
		return err
	}
	if err := validateSQLiteFile(destinationPath); err != nil {
		return err
	}
	return nil
}

func openSQLiteReadOnly(path string) (*sql.DB, error) {
	db, err := sql.Open("sqlite", fmt.Sprintf("file:%s?mode=ro&_busy_timeout=5000&_foreign_keys=ON", path))
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	return db, nil
}

func openSQLiteReadWrite(path string) (*sql.DB, error) {
	db, err := sql.Open("sqlite", fmt.Sprintf("file:%s?_journal_mode=WAL&_busy_timeout=5000&_foreign_keys=ON", path))
	if err != nil {
		return nil, err
	}
	// The candidate is modified only by the migration process.
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	return db, nil
}

func quoteIdentifiers(names []string) string {
	quoted := make([]string, 0, len(names))
	for _, name := range names {
		quoted = append(quoted, `"`+name+`"`)
	}
	return strings.Join(quoted, ", ")
}

func sortedKeys(values map[string]string) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func fileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func samePath(a, b string) bool {
	return strings.EqualFold(filepath.Clean(a), filepath.Clean(b))
}

func isPostgresDSN(value string) bool {
	value = strings.ToLower(strings.TrimSpace(value))
	return strings.HasPrefix(value, "postgres://") || strings.HasPrefix(value, "postgresql://")
}
