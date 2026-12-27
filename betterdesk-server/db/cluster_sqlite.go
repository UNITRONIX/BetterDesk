package db

import (
	"database/sql"
	"fmt"
	"strings"
	"time"
)

func parseFlexibleTime(s string) time.Time {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}
	}
	layouts := []string{
		time.RFC3339Nano,
		time.RFC3339,
		"2006-01-02 15:04:05.999999999-07:00",
		"2006-01-02 15:04:05.999999999",
		"2006-01-02 15:04:05",
		"2006-01-02T15:04:05",
	}
	for _, layout := range layouts {
		if t, err := time.Parse(layout, s); err == nil {
			return t
		}
	}
	return time.Time{}
}

func parseFlexibleNullTime(ns sql.NullString) *time.Time {
	if !ns.Valid || strings.TrimSpace(ns.String) == "" {
		return nil
	}
	t := parseFlexibleTime(ns.String)
	if t.IsZero() {
		return nil
	}
	return &t
}

func sqliteTableExists(s *SQLiteDB, table string) bool {
	var name string
	err := s.db.QueryRow(`SELECT name FROM sqlite_master WHERE type='table' AND name=?`, table).Scan(&name)
	return err == nil && name == table
}

func migrateSQLiteCluster(s *SQLiteDB) error {
	statements := []string{
		`CREATE TABLE IF NOT EXISTS cluster_identity (
			id INTEGER PRIMARY KEY CHECK (id = 1),
			server_public_key TEXT NOT NULL DEFAULT '',
			profile_public_key TEXT NOT NULL DEFAULT '',
			update_public_key TEXT NOT NULL DEFAULT '',
			sealed_payload TEXT NOT NULL DEFAULT '',
			master_key_id TEXT NOT NULL DEFAULT '',
			updated_by_instance TEXT NOT NULL DEFAULT '',
			created_at TEXT NOT NULL DEFAULT (datetime('now')),
			updated_at TEXT NOT NULL DEFAULT (datetime('now'))
		)`,
		`CREATE TABLE IF NOT EXISTS server_instances (
			id TEXT PRIMARY KEY,
			name TEXT NOT NULL DEFAULT '',
			server_public_key TEXT NOT NULL DEFAULT '',
			op_public_key TEXT NOT NULL DEFAULT '',
			key_fingerprint TEXT NOT NULL DEFAULT '',
			hostname TEXT NOT NULL DEFAULT '',
			version TEXT NOT NULL DEFAULT '',
			mode TEXT NOT NULL DEFAULT '',
			internal_url TEXT NOT NULL DEFAULT '',
			public_url TEXT NOT NULL DEFAULT '',
			capabilities TEXT NOT NULL DEFAULT '[]',
			role TEXT NOT NULL DEFAULT 'member',
			status TEXT NOT NULL DEFAULT 'active',
			credential_epoch INTEGER NOT NULL DEFAULT 1,
			meta TEXT NOT NULL DEFAULT '{}',
			origin_ip TEXT NOT NULL DEFAULT '',
			started_at TEXT NOT NULL DEFAULT (datetime('now')),
			last_heartbeat_at TEXT NOT NULL DEFAULT (datetime('now')),
			stopped_at TEXT DEFAULT NULL,
			approved_by TEXT NOT NULL DEFAULT '',
			approved_at TEXT DEFAULT NULL,
			revoked_at TEXT DEFAULT NULL,
			revoked_by TEXT NOT NULL DEFAULT '',
			revoke_reason TEXT NOT NULL DEFAULT '',
			created_at TEXT NOT NULL DEFAULT (datetime('now')),
			updated_at TEXT NOT NULL DEFAULT (datetime('now'))
		)`,
		`CREATE INDEX IF NOT EXISTS idx_server_instances_status ON server_instances(status)`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_server_instances_op_key ON server_instances(op_public_key) WHERE op_public_key != ''`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_server_instances_primary ON server_instances(role) WHERE role = 'primary' AND status != 'revoked'`,
		`CREATE TABLE IF NOT EXISTS cluster_join_tokens (
			token_hash TEXT PRIMARY KEY,
			created_by TEXT NOT NULL DEFAULT '',
			instance_id TEXT NOT NULL DEFAULT '',
			expires_at TEXT NOT NULL,
			used_at TEXT DEFAULT NULL,
			created_at TEXT NOT NULL DEFAULT (datetime('now'))
		)`,
		`CREATE TABLE IF NOT EXISTS cluster_audit (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			occurred_at TEXT NOT NULL DEFAULT (datetime('now')),
			actor TEXT NOT NULL DEFAULT '',
			actor_instance_id TEXT NOT NULL DEFAULT '',
			target_instance_id TEXT NOT NULL DEFAULT '',
			action TEXT NOT NULL,
			outcome TEXT NOT NULL DEFAULT '',
			old_value TEXT NOT NULL DEFAULT '',
			new_value TEXT NOT NULL DEFAULT '',
			details TEXT NOT NULL DEFAULT ''
		)`,
		`CREATE INDEX IF NOT EXISTS idx_cluster_audit_time ON cluster_audit(occurred_at DESC)`,
		`CREATE TABLE IF NOT EXISTS config_revisions (
			key TEXT PRIMARY KEY,
			revision INTEGER NOT NULL DEFAULT 1,
			updated_by_instance TEXT NOT NULL DEFAULT '',
			updated_at TEXT NOT NULL DEFAULT (datetime('now'))
		)`,
		`CREATE TABLE IF NOT EXISTS cluster_leases (
			name TEXT PRIMARY KEY,
			owner_instance TEXT NOT NULL,
			term INTEGER NOT NULL DEFAULT 1,
			acquired_at TEXT NOT NULL DEFAULT (datetime('now')),
			renewed_at TEXT NOT NULL DEFAULT (datetime('now')),
			expires_at TEXT NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS cluster_events (
			seq INTEGER PRIMARY KEY AUTOINCREMENT,
			event_id TEXT NOT NULL UNIQUE,
			origin_instance TEXT NOT NULL DEFAULT '',
			topic TEXT NOT NULL,
			payload TEXT NOT NULL DEFAULT '{}',
			created_at TEXT NOT NULL DEFAULT (datetime('now'))
		)`,
		`CREATE INDEX IF NOT EXISTS idx_cluster_events_created ON cluster_events(created_at)`,
		`CREATE TABLE IF NOT EXISTS cluster_cursors (
			instance_id TEXT NOT NULL,
			consumer TEXT NOT NULL,
			last_seq INTEGER NOT NULL DEFAULT 0,
			updated_at TEXT NOT NULL DEFAULT (datetime('now')),
			PRIMARY KEY (instance_id, consumer)
		)`,
		`CREATE TABLE IF NOT EXISTS ws_tickets (
			ticket_hash TEXT PRIMARY KEY,
			username TEXT NOT NULL DEFAULT '',
			channel TEXT NOT NULL DEFAULT '',
			expires_at TEXT NOT NULL,
			consumed_at TEXT DEFAULT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS auth_handoffs (
			kind TEXT NOT NULL,
			token_hash TEXT NOT NULL,
			payload TEXT NOT NULL DEFAULT '{}',
			expires_at TEXT NOT NULL,
			PRIMARY KEY (kind, token_hash)
		)`,
		`CREATE INDEX IF NOT EXISTS idx_auth_handoffs_expires ON auth_handoffs(expires_at)`,
		`CREATE TABLE IF NOT EXISTS blocklist_state (
			id INTEGER PRIMARY KEY CHECK (id = 1),
			version INTEGER NOT NULL DEFAULT 1,
			updated_at TEXT NOT NULL DEFAULT (datetime('now'))
		)`,
		`CREATE TABLE IF NOT EXISTS blocklist_entries (
			entry TEXT PRIMARY KEY,
			entry_type TEXT NOT NULL DEFAULT '',
			reason TEXT NOT NULL DEFAULT '',
			created_by TEXT NOT NULL DEFAULT '',
			created_at TEXT NOT NULL DEFAULT (datetime('now'))
		)`,
		`CREATE TABLE IF NOT EXISTS scaling_relay_nodes (
			id TEXT PRIMARY KEY,
			name TEXT NOT NULL,
			address TEXT NOT NULL UNIQUE,
			location TEXT NOT NULL DEFAULT '',
			max_sessions INTEGER NOT NULL DEFAULT 50,
			max_bandwidth_mbps INTEGER NOT NULL DEFAULT 100,
			connected_devices INTEGER NOT NULL DEFAULT 0,
			active_sessions INTEGER NOT NULL DEFAULT 0,
			bandwidth_mbps REAL NOT NULL DEFAULT 0,
			cpu REAL NOT NULL DEFAULT 0,
			memory REAL NOT NULL DEFAULT 0,
			status TEXT NOT NULL DEFAULT 'unknown',
			created_at TEXT NOT NULL DEFAULT (datetime('now')),
			updated_at TEXT NOT NULL DEFAULT (datetime('now'))
		)`,
		`CREATE TABLE IF NOT EXISTS scaling_assignment_rules (
			id TEXT PRIMARY KEY,
			name TEXT NOT NULL,
			match_type TEXT NOT NULL,
			match_value TEXT NOT NULL,
			target_relay TEXT NOT NULL DEFAULT '',
			fallback TEXT NOT NULL DEFAULT 'master',
			priority INTEGER NOT NULL DEFAULT 10,
			enabled INTEGER NOT NULL DEFAULT 1,
			created_at TEXT NOT NULL DEFAULT (datetime('now')),
			updated_at TEXT NOT NULL DEFAULT (datetime('now'))
		)`,
	}
	for _, stmt := range statements {
		if _, err := s.db.Exec(stmt); err != nil {
			return fmt.Errorf("db: SQLite cluster migration failed: %w\nStatement: %s", err, stmt)
		}
	}
	if !s.hasColumn("peers", "owner_instance") {
		if _, err := s.db.Exec(`ALTER TABLE peers ADD COLUMN owner_instance TEXT NOT NULL DEFAULT ''`); err != nil {
			return fmt.Errorf("db: SQLite peers.owner_instance migration failed: %w", err)
		}
	}
	if !s.hasColumn("peers", "owner_heartbeat_at") {
		if _, err := s.db.Exec(`ALTER TABLE peers ADD COLUMN owner_heartbeat_at TEXT DEFAULT NULL`); err != nil {
			return fmt.Errorf("db: SQLite peers.owner_heartbeat_at migration failed: %w", err)
		}
	}
	if _, err := s.db.Exec(`CREATE INDEX IF NOT EXISTS idx_peers_owner_instance ON peers(owner_instance)`); err != nil {
		return fmt.Errorf("db: SQLite peers owner index failed: %w", err)
	}
	if !s.hasColumn("blocklist_entries", "entry_type") {
		if _, err := s.db.Exec(`ALTER TABLE blocklist_entries ADD COLUMN entry_type TEXT NOT NULL DEFAULT ''`); err != nil {
			return fmt.Errorf("db: SQLite blocklist entry_type migration failed: %w", err)
		}
	}
	if sqliteTableExists(s, "webhook_deliveries") {
		if !s.hasColumn("webhook_deliveries", "claimed_by") {
			if _, err := s.db.Exec(`ALTER TABLE webhook_deliveries ADD COLUMN claimed_by TEXT NOT NULL DEFAULT ''`); err != nil {
				return fmt.Errorf("db: SQLite webhook claimed_by migration failed: %w", err)
			}
		}
		if !s.hasColumn("webhook_deliveries", "claimed_at") {
			if _, err := s.db.Exec(`ALTER TABLE webhook_deliveries ADD COLUMN claimed_at TEXT DEFAULT NULL`); err != nil {
				return fmt.Errorf("db: SQLite webhook claimed_at migration failed: %w", err)
			}
		}
	}
	return nil
}

func (s *SQLiteDB) GetOrCreateConfig(key, candidate string) (string, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	stored, err := sealConfigValue(s.codec, ConfigStoreServerConfig, key, candidate)
	if err != nil {
		return "", false, err
	}
	res, err := s.db.Exec(`INSERT OR IGNORE INTO server_config (key, value) VALUES (?, ?)`, key, stored)
	if err != nil {
		return "", false, err
	}
	if n, _ := res.RowsAffected(); n == 1 {
		return candidate, true, nil
	}
	raw, err := s.getConfigRawLocked(key)
	if err != nil {
		return "", false, err
	}
	existing, err := openConfigValue(s.codec, ConfigStoreServerConfig, key, raw)
	if err != nil {
		return "", false, err
	}
	return existing, false, nil
}

func (s *SQLiteDB) CreateInitialAdminIfAbsent(u *User) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if u.AuthProvider == "" {
		u.AuthProvider = AuthProviderLocal
	}
	var n int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM users`).Scan(&n); err != nil {
		return false, err
	}
	if n > 0 {
		return false, nil
	}
	res, err := s.db.Exec(`INSERT INTO users (username, password_hash, role, auth_provider, oidc_issuer, oidc_subject, totp_secret, totp_enabled, last_login)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		u.Username, u.PasswordHash, u.Role, u.AuthProvider, u.OIDCIssuer, u.OIDCSubject, u.TOTPSecret, u.TOTPEnabled, "")
	if err != nil {
		return false, fmt.Errorf("db: CreateInitialAdminIfAbsent: %w", err)
	}
	u.ID, _ = res.LastInsertId()
	return true, nil
}

func (s *SQLiteDB) GetClusterIdentity() (*ClusterIdentity, error) {
	row := s.db.QueryRow(`SELECT server_public_key, profile_public_key, update_public_key, sealed_payload,
		master_key_id, updated_by_instance, created_at, updated_at FROM cluster_identity WHERE id = 1`)
	id := &ClusterIdentity{}
	var created, updated string
	err := row.Scan(&id.ServerPublicKey, &id.ProfilePublicKey, &id.UpdatePublicKey, &id.SealedPayload,
		&id.MasterKeyID, &id.UpdatedByInstance, &created, &updated)
	if err == sql.ErrNoRows {
		return nil, ErrClusterNoIdentity
	}
	if err != nil {
		return nil, err
	}
	id.CreatedAt = parseFlexibleTime(created)
	id.UpdatedAt = parseFlexibleTime(updated)
	return id, nil
}

func (s *SQLiteDB) InsertClusterIdentityIfAbsent(id *ClusterIdentity) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	res, err := s.db.Exec(`INSERT OR IGNORE INTO cluster_identity
		(id, server_public_key, profile_public_key, update_public_key, sealed_payload, master_key_id, updated_by_instance)
		VALUES (1, ?, ?, ?, ?, ?, ?)`,
		id.ServerPublicKey, id.ProfilePublicKey, id.UpdatePublicKey, id.SealedPayload, id.MasterKeyID, id.UpdatedByInstance)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n == 1, nil
}

func (s *SQLiteDB) UpdateClusterIdentity(id *ClusterIdentity) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	res, err := s.db.Exec(`UPDATE cluster_identity SET server_public_key = ?, profile_public_key = ?,
		update_public_key = ?, sealed_payload = ?, master_key_id = ?, updated_by_instance = ?,
		updated_at = datetime('now') WHERE id = 1`,
		id.ServerPublicKey, id.ProfilePublicKey, id.UpdatePublicKey, id.SealedPayload,
		id.MasterKeyID, id.UpdatedByInstance)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrClusterNoIdentity
	}
	return nil
}

const sqliteServerInstanceColumns = `id, name, server_public_key, op_public_key, key_fingerprint,
	hostname, version, mode, internal_url, public_url, capabilities, role, status,
	credential_epoch, meta, origin_ip, started_at, last_heartbeat_at, stopped_at,
	approved_by, approved_at, revoked_at, revoked_by, revoke_reason, created_at, updated_at`

type sqliteRowScanner interface {
	Scan(dest ...any) error
}

func scanSQLiteServerInstance(row sqliteRowScanner) (*ServerInstance, error) {
	inst := &ServerInstance{}
	var capsRaw, startedAt, lastHB, createdAt, updatedAt string
	var stoppedAt, approvedAt, revokedAt sql.NullString
	err := row.Scan(
		&inst.ID, &inst.Name, &inst.ServerPublicKey, &inst.OpPublicKey, &inst.KeyFingerprint,
		&inst.Hostname, &inst.Version, &inst.Mode, &inst.InternalURL, &inst.PublicURL,
		&capsRaw, &inst.Role, &inst.Status, &inst.CredentialEpoch, &inst.Meta, &inst.OriginIP,
		&startedAt, &lastHB, &stoppedAt,
		&inst.ApprovedBy, &approvedAt, &revokedAt, &inst.RevokedBy, &inst.RevokeReason,
		&createdAt, &updatedAt,
	)
	if err != nil {
		return nil, err
	}
	inst.Capabilities = decodeCapabilities(capsRaw)
	inst.StartedAt = parseFlexibleTime(startedAt)
	inst.LastHeartbeatAt = parseFlexibleTime(lastHB)
	inst.StoppedAt = parseFlexibleNullTime(stoppedAt)
	inst.ApprovedAt = parseFlexibleNullTime(approvedAt)
	inst.RevokedAt = parseFlexibleNullTime(revokedAt)
	inst.CreatedAt = parseFlexibleTime(createdAt)
	inst.UpdatedAt = parseFlexibleTime(updatedAt)
	return inst, nil
}

func (s *SQLiteDB) RegisterServerInstance(inst *ServerInstance) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if inst.Role == "" {
		inst.Role = InstanceRoleMember
	}
	if inst.Status == "" {
		inst.Status = InstanceStatusActive
	}
	if inst.Capabilities == nil {
		if inst.Role == InstanceRolePrimary {
			inst.Capabilities = append([]string{}, AllClusterCapabilities...)
		} else {
			inst.Capabilities = append([]string{}, DefaultMemberCapabilities...)
		}
	}
	if inst.CredentialEpoch == 0 {
		inst.CredentialEpoch = 1
	}
	if inst.Meta == "" {
		inst.Meta = "{}"
	}
	var approvedAt, revokedAt any
	if inst.ApprovedAt != nil {
		approvedAt = inst.ApprovedAt.UTC().Format(time.RFC3339)
	}
	if inst.RevokedAt != nil {
		revokedAt = inst.RevokedAt.UTC().Format(time.RFC3339)
	}
	res, err := s.db.Exec(`INSERT OR IGNORE INTO server_instances
		(id, name, server_public_key, op_public_key, key_fingerprint,
		 hostname, version, mode, internal_url, public_url, capabilities, role, status,
		 credential_epoch, meta, origin_ip, started_at, last_heartbeat_at, stopped_at,
		 approved_by, approved_at, revoked_at, revoked_by, revoke_reason)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, datetime('now'), datetime('now'), NULL, ?, ?, ?, ?, ?)`,
		inst.ID, inst.Name, inst.ServerPublicKey, inst.OpPublicKey, inst.KeyFingerprint,
		inst.Hostname, inst.Version, inst.Mode, inst.InternalURL, inst.PublicURL,
		encodeCapabilities(inst.Capabilities), inst.Role, inst.Status,
		inst.CredentialEpoch, inst.Meta, inst.OriginIP,
		inst.ApprovedBy, approvedAt, revokedAt, inst.RevokedBy, inst.RevokeReason,
	)
	if err != nil {
		return false, err
	}
	if n, _ := res.RowsAffected(); n == 1 {
		return true, nil
	}
	_, err = s.db.Exec(`UPDATE server_instances SET
		hostname = ?, version = ?, mode = ?, internal_url = ?, public_url = ?,
		server_public_key = CASE WHEN server_public_key = '' THEN ? ELSE server_public_key END,
		op_public_key = CASE WHEN op_public_key = '' THEN ? ELSE op_public_key END,
		key_fingerprint = CASE WHEN key_fingerprint = '' THEN ? ELSE key_fingerprint END,
		last_heartbeat_at = datetime('now'), stopped_at = NULL, updated_at = datetime('now')
		WHERE id = ? AND status = 'active'`,
		inst.Hostname, inst.Version, inst.Mode, inst.InternalURL, inst.PublicURL,
		inst.ServerPublicKey, inst.OpPublicKey, inst.KeyFingerprint, inst.ID)
	return false, err
}

func (s *SQLiteDB) HeartbeatServerInstance(id, version, hostname, mode, internalURL, publicURL string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	res, err := s.db.Exec(`UPDATE server_instances SET
		version = CASE WHEN ? != '' THEN ? ELSE version END,
		hostname = CASE WHEN ? != '' THEN ? ELSE hostname END,
		mode = CASE WHEN ? != '' THEN ? ELSE mode END,
		internal_url = CASE WHEN ? != '' THEN ? ELSE internal_url END,
		public_url = CASE WHEN ? != '' THEN ? ELSE public_url END,
		last_heartbeat_at = datetime('now'), stopped_at = NULL, updated_at = datetime('now')
		WHERE id = ? AND status = 'active'`,
		version, version, hostname, hostname, mode, mode, internalURL, internalURL, publicURL, publicURL, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrInstanceNotActive
	}
	return nil
}

func (s *SQLiteDB) MarkServerInstanceStopped(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`UPDATE server_instances SET stopped_at = datetime('now'), last_heartbeat_at = datetime('now'), updated_at = datetime('now') WHERE id = ? AND status = 'active'`, id)
	return err
}

func (s *SQLiteDB) GetServerInstance(id string) (*ServerInstance, error) {
	inst, err := scanSQLiteServerInstance(s.db.QueryRow(
		`SELECT `+sqliteServerInstanceColumns+` FROM server_instances WHERE id = ?`, id))
	if err == sql.ErrNoRows {
		return nil, ErrInstanceNotFound
	}
	return inst, err
}

func (s *SQLiteDB) ListServerInstances() ([]*ServerInstance, error) {
	rows, err := s.db.Query(
		`SELECT ` + sqliteServerInstanceColumns + ` FROM server_instances
		 ORDER BY CASE role WHEN 'primary' THEN 0 ELSE 1 END, name, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]*ServerInstance, 0)
	for rows.Next() {
		inst, err := scanSQLiteServerInstance(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, inst)
	}
	return out, rows.Err()
}

func (s *SQLiteDB) RenameServerInstance(id, name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	res, err := s.db.Exec(`UPDATE server_instances SET name = ?, updated_at = datetime('now') WHERE id = ?`, name, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrInstanceNotFound
	}
	return nil
}

func (s *SQLiteDB) DeleteServerInstance(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	res, err := s.db.Exec(`DELETE FROM server_instances WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrInstanceNotFound
	}
	return nil
}

func (s *SQLiteDB) ListBlocklistEntries() ([]*ClusterBlocklistEntry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rows, err := s.db.Query(`SELECT entry, entry_type, reason, created_by, created_at FROM blocklist_entries ORDER BY created_at, entry`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*ClusterBlocklistEntry{}
	for rows.Next() {
		e := &ClusterBlocklistEntry{}
		var created string
		if err := rows.Scan(&e.Value, &e.Type, &e.Reason, &e.CreatedBy, &created); err != nil {
			return nil, err
		}
		e.CreatedAt = parseFlexibleTime(created)
		if e.Type == "" {
			e.Type = inferBlocklistType(e.Value)
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func (s *SQLiteDB) UpsertBlocklistEntry(e *ClusterBlocklistEntry) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if e.CreatedAt.IsZero() {
		e.CreatedAt = time.Now().UTC()
	}
	if _, err := s.db.Exec(`INSERT INTO blocklist_entries (entry, entry_type, reason, created_by, created_at) VALUES (?,?,?,?,?)
		ON CONFLICT(entry) DO UPDATE SET entry_type = excluded.entry_type, reason = excluded.reason, created_by = excluded.created_by`,
		e.Value, e.Type, e.Reason, e.CreatedBy, e.CreatedAt.UTC().Format(time.RFC3339)); err != nil {
		return err
	}
	_, err := s.db.Exec(`INSERT INTO blocklist_state (id, version, updated_at) VALUES (1, 1, datetime('now'))
		ON CONFLICT(id) DO UPDATE SET version = version + 1, updated_at = datetime('now')`)
	return err
}

func (s *SQLiteDB) DeleteBlocklistEntry(entry string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	res, err := s.db.Exec(`DELETE FROM blocklist_entries WHERE entry = ?`, entry)
	if err != nil {
		return false, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return false, nil
	}
	_, err = s.db.Exec(`INSERT INTO blocklist_state (id, version, updated_at) VALUES (1, 1, datetime('now'))
		ON CONFLICT(id) DO UPDATE SET version = version + 1, updated_at = datetime('now')`)
	return true, err
}

func (s *SQLiteDB) SetPeerOwner(peerID, instanceID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(
		`UPDATE peers SET owner_instance = ?, owner_heartbeat_at = CASE WHEN ? != '' THEN datetime('now') ELSE NULL END WHERE id = ?`,
		instanceID, instanceID, peerID)
	return err
}

func (s *SQLiteDB) ResetPeersOwnedByInstance(instanceID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`UPDATE peers SET status = 'OFFLINE' WHERE owner_instance = ?`, instanceID)
	return err
}

func (s *SQLiteDB) ResetPeersOwnedByDeadInstances(ttl time.Duration) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	seconds := int(ttl.Seconds())
	if seconds < 1 {
		seconds = 1
	}
	_, err := s.db.Exec(`UPDATE peers SET status = 'OFFLINE'
		WHERE owner_instance != '' AND owner_instance IN (
			SELECT id FROM server_instances
			WHERE status = 'revoked' OR stopped_at IS NOT NULL
			   OR datetime(last_heartbeat_at) < datetime('now', '-' || ? || ' seconds')
		)`, seconds)
	return err
}

var _ ClusterStore = (*SQLiteDB)(nil)

func (s *SQLiteDB) CreateClusterJoinToken(tokenHash, createdBy string, expiresAt time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`INSERT OR IGNORE INTO cluster_join_tokens (token_hash, created_by, expires_at) VALUES (?, ?, ?)`,
		tokenHash, createdBy, expiresAt.UTC().Format(time.RFC3339))
	return err
}

func (s *SQLiteDB) ConsumeClusterJoinToken(tokenHash string, now time.Time) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	nowStr := now.UTC().Format(time.RFC3339)
	res, err := s.db.Exec(`UPDATE cluster_join_tokens SET used_at = ?
		WHERE token_hash = ? AND used_at IS NULL AND datetime(expires_at) > datetime(?)`,
		nowStr, tokenHash, nowStr)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n == 1, nil
}

func (s *SQLiteDB) ApproveServerInstance(id, approvedBy string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	res, err := s.db.Exec(`UPDATE server_instances SET status = 'active', approved_by = ?, approved_at = datetime('now'),
		stopped_at = NULL, credential_epoch = credential_epoch + 1, updated_at = datetime('now')
		WHERE id = ? AND status = 'pending'`, approvedBy, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrInstanceNotPending
	}
	return nil
}

func (s *SQLiteDB) RejectServerInstance(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	res, err := s.db.Exec(`DELETE FROM server_instances WHERE id = ? AND status = 'pending'`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrInstanceNotPending
	}
	return nil
}

func (s *SQLiteDB) SetServerInstanceRole(id, role string) error {
	if role != InstanceRolePrimary && role != InstanceRoleMember {
		return ErrInvalidInstanceRole
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if role == InstanceRolePrimary {
		if _, err := tx.Exec(`UPDATE server_instances SET role = 'member', capabilities = ?, updated_at = datetime('now')
			WHERE role = 'primary' AND id != ? AND status != 'revoked'`,
			encodeCapabilities(DefaultMemberCapabilities), id); err != nil {
			return err
		}
		res, err := tx.Exec(`UPDATE server_instances SET role = 'primary', capabilities = ?, updated_at = datetime('now')
			WHERE id = ? AND status = 'active'`, encodeCapabilities(AllClusterCapabilities), id)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ErrInstanceNotFound
		}
	} else {
		res, err := tx.Exec(`UPDATE server_instances SET role = 'member', capabilities = ?, updated_at = datetime('now')
			WHERE id = ?`, encodeCapabilities(DefaultMemberCapabilities), id)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ErrInstanceNotFound
		}
	}
	return tx.Commit()
}

func (s *SQLiteDB) SetServerInstanceCapabilities(id string, caps []string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	res, err := s.db.Exec(`UPDATE server_instances SET capabilities = ?, updated_at = datetime('now') WHERE id = ?`,
		encodeCapabilities(NormalizeCapabilities(caps)), id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrInstanceNotFound
	}
	return nil
}

func (s *SQLiteDB) RevokeServerInstance(id, revokedBy, reason string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.Exec(`UPDATE server_instances SET status = 'revoked', revoked_at = datetime('now'), revoked_by = ?,
		revoke_reason = ?, credential_epoch = credential_epoch + 1, op_public_key = '', capabilities = '[]', updated_at = datetime('now')
		WHERE id = ? AND status IN ('active', 'pending')`, revokedBy, reason, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrInstanceNotRevocable
	}
	for _, stmt := range []string{
		`DELETE FROM cluster_leases WHERE owner_instance = ?`,
		`UPDATE peers SET status = 'OFFLINE' WHERE owner_instance = ?`,
		`DELETE FROM cluster_join_tokens WHERE instance_id = ? AND used_at IS NULL`,
	} {
		if _, err := tx.Exec(stmt, id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *SQLiteDB) GetServerInstanceByOpKey(opPubKey string) (*ServerInstance, error) {
	if opPubKey == "" {
		return nil, ErrInstanceNotFound
	}
	inst, err := scanSQLiteServerInstance(s.db.QueryRow(
		`SELECT `+sqliteServerInstanceColumns+` FROM server_instances WHERE op_public_key = ?`, opPubKey))
	if err == sql.ErrNoRows {
		return nil, ErrInstanceNotFound
	}
	return inst, err
}

func (s *SQLiteDB) AddClusterAudit(entry *ClusterAuditEntry) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	res, err := s.db.Exec(`INSERT INTO cluster_audit (actor, actor_instance_id, target_instance_id, action, outcome, old_value, new_value, details)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		entry.Actor, entry.ActorInstanceID, entry.TargetInstance, entry.Action, entry.Outcome,
		entry.OldValue, entry.NewValue, entry.Details)
	if err != nil {
		return err
	}
	entry.ID, _ = res.LastInsertId()
	entry.OccurredAt = time.Now().UTC()
	return nil
}

func (s *SQLiteDB) ListClusterAudit(limit int) ([]*ClusterAuditEntry, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	rows, err := s.db.Query(`SELECT id, occurred_at, actor, actor_instance_id, target_instance_id, action, outcome,
		old_value, new_value, details FROM cluster_audit ORDER BY occurred_at DESC, id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]*ClusterAuditEntry, 0)
	for rows.Next() {
		e := &ClusterAuditEntry{}
		var occurred string
		if err := rows.Scan(&e.ID, &occurred, &e.Actor, &e.ActorInstanceID, &e.TargetInstance,
			&e.Action, &e.Outcome, &e.OldValue, &e.NewValue, &e.Details); err != nil {
			return nil, err
		}
		e.OccurredAt = parseFlexibleTime(occurred)
		out = append(out, e)
	}
	return out, rows.Err()
}

func (s *SQLiteDB) AcquireClusterLease(name, owner string, ttl time.Duration) (int64, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	seconds := int(ttl.Seconds())
	if seconds < 1 {
		seconds = 1
	}
	tx, err := s.db.Begin()
	if err != nil {
		return 0, false, err
	}
	defer tx.Rollback()
	var currentOwner string
	var term int64
	var expired int
	err = tx.QueryRow(`SELECT owner_instance, term, CASE WHEN datetime(expires_at) < datetime('now') THEN 1 ELSE 0 END
		FROM cluster_leases WHERE name = ?`, name).Scan(&currentOwner, &term, &expired)
	if err == sql.ErrNoRows {
		if _, err := tx.Exec(`INSERT INTO cluster_leases (name, owner_instance, term, acquired_at, renewed_at, expires_at)
			VALUES (?, ?, 1, datetime('now'), datetime('now'), datetime('now', '+' || ? || ' seconds'))`,
			name, owner, seconds); err != nil {
			return 0, false, err
		}
		if err := tx.Commit(); err != nil {
			return 0, false, err
		}
		return 1, true, nil
	}
	if err != nil {
		return 0, false, err
	}
	if currentOwner != owner && expired == 0 {
		return 0, false, tx.Commit()
	}
	nextTerm := term + 1
	if _, err := tx.Exec(`UPDATE cluster_leases SET owner_instance = ?, term = ?,
		acquired_at = CASE WHEN owner_instance = ? THEN acquired_at ELSE datetime('now') END,
		renewed_at = datetime('now'), expires_at = datetime('now', '+' || ? || ' seconds')
		WHERE name = ?`, owner, nextTerm, owner, seconds, name); err != nil {
		return 0, false, err
	}
	if err := tx.Commit(); err != nil {
		return 0, false, err
	}
	return nextTerm, true, nil
}

func (s *SQLiteDB) RenewClusterLease(name, owner string, ttl time.Duration) (int64, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	seconds := int(ttl.Seconds())
	if seconds < 1 {
		seconds = 1
	}
	res, err := s.db.Exec(`UPDATE cluster_leases SET renewed_at = datetime('now'),
		expires_at = datetime('now', '+' || ? || ' seconds')
		WHERE name = ? AND owner_instance = ? AND datetime(expires_at) >= datetime('now')`, seconds, name, owner)
	if err != nil {
		return 0, false, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return 0, false, nil
	}
	var term int64
	if err := s.db.QueryRow(`SELECT term FROM cluster_leases WHERE name = ? AND owner_instance = ?`, name, owner).Scan(&term); err != nil {
		return 0, false, err
	}
	return term, true, nil
}

func (s *SQLiteDB) ReleaseClusterLease(name, owner string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`DELETE FROM cluster_leases WHERE name = ? AND owner_instance = ?`, name, owner)
	return err
}

func (s *SQLiteDB) ListClusterLeases() ([]*ClusterLease, error) {
	rows, err := s.db.Query(`SELECT name, owner_instance, term, acquired_at, renewed_at, expires_at FROM cluster_leases ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]*ClusterLease, 0)
	for rows.Next() {
		l := &ClusterLease{}
		var ac, re, ex string
		if err := rows.Scan(&l.Name, &l.OwnerInstance, &l.Term, &ac, &re, &ex); err != nil {
			return nil, err
		}
		l.AcquiredAt = parseFlexibleTime(ac)
		l.RenewedAt = parseFlexibleTime(re)
		l.ExpiresAt = parseFlexibleTime(ex)
		out = append(out, l)
	}
	return out, rows.Err()
}

func (s *SQLiteDB) AppendClusterEvent(origin, topic, payload string) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	res, err := s.db.Exec(`INSERT INTO cluster_events (event_id, origin_instance, topic, payload) VALUES (?, ?, ?, ?)`,
		newClusterEventID(), origin, topic, payload)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

func (s *SQLiteDB) ReadClusterEvents(afterSeq int64, limit int) ([]*ClusterEvent, error) {
	if limit <= 0 || limit > 1000 {
		limit = 500
	}
	rows, err := s.db.Query(`SELECT seq, event_id, origin_instance, topic, payload, created_at
		FROM cluster_events WHERE seq > ? ORDER BY seq LIMIT ?`, afterSeq, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]*ClusterEvent, 0)
	for rows.Next() {
		e := &ClusterEvent{}
		var created string
		if err := rows.Scan(&e.Seq, &e.EventID, &e.OriginInstance, &e.Topic, &e.Payload, &created); err != nil {
			return nil, err
		}
		e.CreatedAt = parseFlexibleTime(created)
		out = append(out, e)
	}
	return out, rows.Err()
}

func (s *SQLiteDB) GetClusterCursor(instanceID, consumer string) (int64, error) {
	var seq int64
	err := s.db.QueryRow(`SELECT last_seq FROM cluster_cursors WHERE instance_id = ? AND consumer = ?`,
		instanceID, consumer).Scan(&seq)
	if err == sql.ErrNoRows {
		return 0, nil
	}
	return seq, err
}

func (s *SQLiteDB) SetClusterCursor(instanceID, consumer string, seq int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`INSERT INTO cluster_cursors (instance_id, consumer, last_seq) VALUES (?, ?, ?)
		ON CONFLICT(instance_id, consumer) DO UPDATE SET last_seq = excluded.last_seq, updated_at = datetime('now')`,
		instanceID, consumer, seq)
	return err
}

func (s *SQLiteDB) PruneClusterEvents(keepFrom time.Time, minSeq int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := s.db.Exec(`DELETE FROM cluster_events WHERE datetime(created_at) < datetime(?)`,
		keepFrom.UTC().Format(time.RFC3339)); err != nil {
		return err
	}
	if minSeq > 0 {
		_, err := s.db.Exec(`DELETE FROM cluster_events WHERE seq < ?`, minSeq)
		return err
	}
	return nil
}

func (s *SQLiteDB) StoreWSTicket(ticketHash, username, channel string, expiresAt time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`INSERT OR IGNORE INTO ws_tickets (ticket_hash, username, channel, expires_at) VALUES (?, ?, ?, ?)`,
		ticketHash, username, channel, expiresAt.UTC().Format(time.RFC3339))
	return err
}

func (s *SQLiteDB) ConsumeWSTicket(ticketHash, channel string, now time.Time) (string, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	nowStr := now.UTC().Format(time.RFC3339)
	var username string
	err := s.db.QueryRow(`SELECT username FROM ws_tickets WHERE ticket_hash = ? AND channel = ? AND consumed_at IS NULL AND datetime(expires_at) > datetime(?)`,
		ticketHash, channel, nowStr).Scan(&username)
	if err == sql.ErrNoRows {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	res, err := s.db.Exec(`UPDATE ws_tickets SET consumed_at = ? WHERE ticket_hash = ? AND consumed_at IS NULL`, nowStr, ticketHash)
	if err != nil {
		return "", false, err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return "", false, nil
	}
	return username, true, nil
}

func (s *SQLiteDB) PruneWSTickets(now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`DELETE FROM ws_tickets WHERE datetime(expires_at) <= datetime(?) OR consumed_at IS NOT NULL`,
		now.UTC().Format(time.RFC3339))
	return err
}

func (s *SQLiteDB) PutAuthHandoff(kind, tokenHash, payload string, expiresAt time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`INSERT OR REPLACE INTO auth_handoffs (kind, token_hash, payload, expires_at) VALUES (?, ?, ?, ?)`,
		kind, tokenHash, payload, expiresAt.UTC().Format(time.RFC3339))
	return err
}

func (s *SQLiteDB) TakeAuthHandoff(kind, tokenHash string, now time.Time) (string, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var payload string
	err := s.db.QueryRow(`SELECT payload FROM auth_handoffs WHERE kind = ? AND token_hash = ? AND datetime(expires_at) > datetime(?)`,
		kind, tokenHash, now.UTC().Format(time.RFC3339)).Scan(&payload)
	if err == sql.ErrNoRows {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	if _, err := s.db.Exec(`DELETE FROM auth_handoffs WHERE kind = ? AND token_hash = ?`, kind, tokenHash); err != nil {
		return "", false, err
	}
	return payload, true, nil
}

func (s *SQLiteDB) PeekAuthHandoff(kind, tokenHash string, now time.Time) (string, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var payload string
	err := s.db.QueryRow(`SELECT payload FROM auth_handoffs WHERE kind = ? AND token_hash = ? AND datetime(expires_at) > datetime(?)`,
		kind, tokenHash, now.UTC().Format(time.RFC3339)).Scan(&payload)
	if err == sql.ErrNoRows {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return payload, true, nil
}

func (s *SQLiteDB) DeleteAuthHandoff(kind, tokenHash string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`DELETE FROM auth_handoffs WHERE kind = ? AND token_hash = ?`, kind, tokenHash)
	return err
}

func (s *SQLiteDB) PruneAuthHandoffs(now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(`DELETE FROM auth_handoffs WHERE datetime(expires_at) <= datetime(?)`, now.UTC().Format(time.RFC3339))
	return err
}

func (s *SQLiteDB) MaxClusterEventSeq() (int64, error) {
	var seq int64
	err := s.db.QueryRow(`SELECT COALESCE(MAX(seq), 0) FROM cluster_events`).Scan(&seq)
	return seq, err
}
