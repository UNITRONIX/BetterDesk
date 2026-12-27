package db

import (
	"fmt"
	"net"
	"time"

	"github.com/jackc/pgx/v5"
)

const clusterIdentitySingletonID = 1

func migratePostgresCluster(pg *PostgresDB) error {
	statements := []string{
		`CREATE TABLE IF NOT EXISTS cluster_identity (
			id SMALLINT PRIMARY KEY CHECK (id = 1),
			server_public_key TEXT NOT NULL DEFAULT '',
			profile_public_key TEXT NOT NULL DEFAULT '',
			update_public_key TEXT NOT NULL DEFAULT '',
			sealed_payload TEXT NOT NULL DEFAULT '',
			master_key_id TEXT NOT NULL DEFAULT '',
			updated_by_instance TEXT NOT NULL DEFAULT '',
			created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
			updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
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
			credential_epoch BIGINT NOT NULL DEFAULT 1,
			meta TEXT NOT NULL DEFAULT '{}',
			origin_ip TEXT NOT NULL DEFAULT '',
			started_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
			last_heartbeat_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
			stopped_at TIMESTAMPTZ,
			approved_by TEXT NOT NULL DEFAULT '',
			approved_at TIMESTAMPTZ,
			revoked_at TIMESTAMPTZ,
			revoked_by TEXT NOT NULL DEFAULT '',
			revoke_reason TEXT NOT NULL DEFAULT '',
			created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
			updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
		)`,
		`CREATE INDEX IF NOT EXISTS idx_server_instances_status ON server_instances(status)`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_server_instances_op_key ON server_instances(op_public_key) WHERE op_public_key <> ''`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_server_instances_primary ON server_instances((role)) WHERE role = 'primary' AND status <> 'revoked'`,
		`CREATE TABLE IF NOT EXISTS cluster_join_tokens (
			token_hash TEXT PRIMARY KEY,
			created_by TEXT NOT NULL DEFAULT '',
			instance_id TEXT NOT NULL DEFAULT '',
			expires_at TIMESTAMPTZ NOT NULL,
			used_at TIMESTAMPTZ,
			created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
		)`,
		`CREATE TABLE IF NOT EXISTS cluster_audit (
			id BIGSERIAL PRIMARY KEY,
			occurred_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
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
			revision BIGINT NOT NULL DEFAULT 1,
			updated_by_instance TEXT NOT NULL DEFAULT '',
			updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
		)`,
		`CREATE TABLE IF NOT EXISTS cluster_leases (
			name TEXT PRIMARY KEY,
			owner_instance TEXT NOT NULL,
			term BIGINT NOT NULL DEFAULT 1,
			acquired_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
			renewed_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
			expires_at TIMESTAMPTZ NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS cluster_events (
			seq BIGSERIAL PRIMARY KEY,
			event_id TEXT NOT NULL UNIQUE,
			origin_instance TEXT NOT NULL DEFAULT '',
			topic TEXT NOT NULL,
			payload TEXT NOT NULL DEFAULT '{}',
			created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
		)`,
		`CREATE INDEX IF NOT EXISTS idx_cluster_events_created ON cluster_events(created_at)`,
		`CREATE TABLE IF NOT EXISTS cluster_cursors (
			instance_id TEXT NOT NULL,
			consumer TEXT NOT NULL,
			last_seq BIGINT NOT NULL DEFAULT 0,
			updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
			PRIMARY KEY (instance_id, consumer)
		)`,
		`CREATE TABLE IF NOT EXISTS ws_tickets (
			ticket_hash TEXT PRIMARY KEY,
			username TEXT NOT NULL DEFAULT '',
			channel TEXT NOT NULL DEFAULT '',
			expires_at TIMESTAMPTZ NOT NULL,
			consumed_at TIMESTAMPTZ
		)`,
		`CREATE TABLE IF NOT EXISTS auth_handoffs (
			kind TEXT NOT NULL,
			token_hash TEXT NOT NULL,
			payload TEXT NOT NULL DEFAULT '{}',
			expires_at TIMESTAMPTZ NOT NULL,
			PRIMARY KEY (kind, token_hash)
		)`,
		`CREATE INDEX IF NOT EXISTS idx_auth_handoffs_expires ON auth_handoffs(expires_at)`,
		`CREATE TABLE IF NOT EXISTS blocklist_state (
			id SMALLINT PRIMARY KEY CHECK (id = 1),
			version BIGINT NOT NULL DEFAULT 1,
			updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
		)`,
		`CREATE TABLE IF NOT EXISTS blocklist_entries (
			entry TEXT PRIMARY KEY,
			entry_type TEXT NOT NULL DEFAULT '',
			reason TEXT NOT NULL DEFAULT '',
			created_by TEXT NOT NULL DEFAULT '',
			created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
		)`,
		`ALTER TABLE blocklist_entries ADD COLUMN IF NOT EXISTS entry_type TEXT NOT NULL DEFAULT ''`,
		`CREATE TABLE IF NOT EXISTS scaling_relay_nodes (
			id TEXT PRIMARY KEY,
			name TEXT NOT NULL,
			address TEXT NOT NULL UNIQUE,
			location TEXT NOT NULL DEFAULT '',
			max_sessions INTEGER NOT NULL DEFAULT 50,
			max_bandwidth_mbps INTEGER NOT NULL DEFAULT 100,
			connected_devices INTEGER NOT NULL DEFAULT 0,
			active_sessions INTEGER NOT NULL DEFAULT 0,
			bandwidth_mbps DOUBLE PRECISION NOT NULL DEFAULT 0,
			cpu DOUBLE PRECISION NOT NULL DEFAULT 0,
			memory DOUBLE PRECISION NOT NULL DEFAULT 0,
			status TEXT NOT NULL DEFAULT 'unknown',
			created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
			updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
		)`,
		`CREATE TABLE IF NOT EXISTS scaling_assignment_rules (
			id TEXT PRIMARY KEY,
			name TEXT NOT NULL,
			match_type TEXT NOT NULL,
			match_value TEXT NOT NULL,
			target_relay TEXT NOT NULL DEFAULT '',
			fallback TEXT NOT NULL DEFAULT 'master',
			priority INTEGER NOT NULL DEFAULT 10,
			enabled BOOLEAN NOT NULL DEFAULT TRUE,
			created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
			updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
		)`,
		`ALTER TABLE peers ADD COLUMN IF NOT EXISTS owner_instance TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE peers ADD COLUMN IF NOT EXISTS owner_heartbeat_at TIMESTAMPTZ`,
		`CREATE INDEX IF NOT EXISTS idx_peers_owner_instance ON peers(owner_instance)`,
		`ALTER TABLE webhook_deliveries ADD COLUMN IF NOT EXISTS claimed_by TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE webhook_deliveries ADD COLUMN IF NOT EXISTS claimed_at TIMESTAMPTZ`,
	}
	for _, stmt := range statements {
		if _, err := pg.pool.Exec(pg.ctx, stmt); err != nil {
			return fmt.Errorf("db: PostgreSQL cluster migration failed: %w\nStatement: %s", err, stmt)
		}
	}
	return nil
}

func (pg *PostgresDB) GetOrCreateConfig(key, candidate string) (string, bool, error) {
	stored, err := sealConfigValue(pg.codec, ConfigStoreServerConfig, key, candidate)
	if err != nil {
		return "", false, err
	}
	tag, err := pg.pool.Exec(pg.ctx,
		`INSERT INTO server_config (key, value) VALUES ($1, $2) ON CONFLICT (key) DO NOTHING`, key, stored)
	if err != nil {
		return "", false, err
	}
	if tag.RowsAffected() == 1 {
		return candidate, true, nil
	}
	existing, err := pg.GetConfig(key)
	if err != nil {
		return "", false, err
	}
	return existing, false, nil
}

func (pg *PostgresDB) CreateInitialAdminIfAbsent(u *User) (bool, error) {
	if u.AuthProvider == "" {
		u.AuthProvider = AuthProviderLocal
	}
	ctx, cancel := pg.opCtx()
	defer cancel()
	tx, err := pg.pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('betterdesk_bootstrap_admin'))`); err != nil {
		return false, err
	}
	var n int
	if err := tx.QueryRow(ctx, `SELECT COUNT(*) FROM users`).Scan(&n); err != nil {
		return false, err
	}
	if n > 0 {
		return false, tx.Commit(ctx)
	}
	err = tx.QueryRow(ctx,
		`INSERT INTO users (username, password_hash, role, auth_provider, oidc_issuer, oidc_subject, totp_secret, totp_enabled)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8) RETURNING id`,
		u.Username, u.PasswordHash, u.Role, u.AuthProvider, u.OIDCIssuer, u.OIDCSubject, u.TOTPSecret, u.TOTPEnabled,
	).Scan(&u.ID)
	if err != nil {
		return false, fmt.Errorf("db: CreateInitialAdminIfAbsent: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return false, err
	}
	return true, nil
}

const clusterIdentityColumns = `server_public_key, profile_public_key, update_public_key, sealed_payload,
	master_key_id, updated_by_instance, created_at, updated_at`

func (pg *PostgresDB) GetClusterIdentity() (*ClusterIdentity, error) {
	id := &ClusterIdentity{}
	err := pg.pool.QueryRow(pg.ctx,
		`SELECT `+clusterIdentityColumns+` FROM cluster_identity WHERE id = $1`, clusterIdentitySingletonID,
	).Scan(&id.ServerPublicKey, &id.ProfilePublicKey, &id.UpdatePublicKey, &id.SealedPayload,
		&id.MasterKeyID, &id.UpdatedByInstance, &id.CreatedAt, &id.UpdatedAt)
	if err == pgx.ErrNoRows {
		return nil, ErrClusterNoIdentity
	}
	if err != nil {
		return nil, err
	}
	return id, nil
}

func (pg *PostgresDB) InsertClusterIdentityIfAbsent(id *ClusterIdentity) (bool, error) {
	tag, err := pg.pool.Exec(pg.ctx,
		`INSERT INTO cluster_identity (id, server_public_key, profile_public_key, update_public_key, sealed_payload, master_key_id, updated_by_instance)
		 VALUES ($1, $2, $3, $4, $5, $6, $7) ON CONFLICT (id) DO NOTHING`,
		clusterIdentitySingletonID, id.ServerPublicKey, id.ProfilePublicKey, id.UpdatePublicKey,
		id.SealedPayload, id.MasterKeyID, id.UpdatedByInstance)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

const serverInstanceColumns = `id, name, server_public_key, op_public_key, key_fingerprint,
	hostname, version, mode, internal_url, public_url, capabilities, role, status,
	credential_epoch, meta, origin_ip, started_at, last_heartbeat_at, stopped_at,
	approved_by, approved_at, revoked_at, revoked_by, revoke_reason, created_at, updated_at`

func scanPostgresServerInstance(row pgx.Row) (*ServerInstance, error) {
	inst := &ServerInstance{}
	var capsRaw string
	err := row.Scan(
		&inst.ID, &inst.Name, &inst.ServerPublicKey, &inst.OpPublicKey, &inst.KeyFingerprint,
		&inst.Hostname, &inst.Version, &inst.Mode, &inst.InternalURL, &inst.PublicURL,
		&capsRaw, &inst.Role, &inst.Status, &inst.CredentialEpoch, &inst.Meta, &inst.OriginIP,
		&inst.StartedAt, &inst.LastHeartbeatAt, &inst.StoppedAt,
		&inst.ApprovedBy, &inst.ApprovedAt, &inst.RevokedAt, &inst.RevokedBy, &inst.RevokeReason,
		&inst.CreatedAt, &inst.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	inst.Capabilities = decodeCapabilities(capsRaw)
	return inst, nil
}

func (pg *PostgresDB) UpdateClusterIdentity(id *ClusterIdentity) error {
	tag, err := pg.pool.Exec(pg.ctx,
		`UPDATE cluster_identity SET server_public_key = $1, profile_public_key = $2,
			update_public_key = $3, sealed_payload = $4, master_key_id = $5,
			updated_by_instance = $6, updated_at = NOW() WHERE id = 1`,
		id.ServerPublicKey, id.ProfilePublicKey, id.UpdatePublicKey, id.SealedPayload,
		id.MasterKeyID, id.UpdatedByInstance)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrClusterNoIdentity
	}
	return nil
}

func (pg *PostgresDB) RegisterServerInstance(inst *ServerInstance) (bool, error) {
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
	tag, err := pg.pool.Exec(pg.ctx,
		`INSERT INTO server_instances (id, name, server_public_key, op_public_key, key_fingerprint,
			hostname, version, mode, internal_url, public_url, capabilities, role, status,
			credential_epoch, meta, origin_ip, started_at, last_heartbeat_at, stopped_at,
			approved_by, approved_at, revoked_at, revoked_by, revoke_reason)
		 VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,NOW(),NOW(),NULL,$17,$18,$19,$20,$21)
		 ON CONFLICT (id) DO NOTHING`,
		inst.ID, inst.Name, inst.ServerPublicKey, inst.OpPublicKey, inst.KeyFingerprint,
		inst.Hostname, inst.Version, inst.Mode, inst.InternalURL, inst.PublicURL,
		encodeCapabilities(inst.Capabilities), inst.Role, inst.Status,
		inst.CredentialEpoch, inst.Meta, inst.OriginIP,
		inst.ApprovedBy, inst.ApprovedAt, inst.RevokedAt, inst.RevokedBy, inst.RevokeReason,
	)
	if err != nil {
		return false, err
	}
	if tag.RowsAffected() == 1 {
		return true, nil
	}
	// Existing instance: refresh runtime metadata, never overwrite operator
	// state (name, role, capabilities, status, revocation).
	_, err = pg.pool.Exec(pg.ctx,
		`UPDATE server_instances SET
			hostname = $2, version = $3, mode = $4, internal_url = $5, public_url = $6,
			server_public_key = CASE WHEN server_public_key = '' THEN $7 ELSE server_public_key END,
			op_public_key = CASE WHEN op_public_key = '' THEN $8 ELSE op_public_key END,
			key_fingerprint = CASE WHEN key_fingerprint = '' THEN $9 ELSE key_fingerprint END,
			last_heartbeat_at = NOW(), stopped_at = NULL, updated_at = NOW()
		 WHERE id = $1 AND status = 'active'`,
		inst.ID, inst.Hostname, inst.Version, inst.Mode, inst.InternalURL, inst.PublicURL,
		inst.ServerPublicKey, inst.OpPublicKey, inst.KeyFingerprint)
	return false, err
}

func (pg *PostgresDB) HeartbeatServerInstance(id, version, hostname, mode, internalURL, publicURL string) error {
	tag, err := pg.pool.Exec(pg.ctx,
		`UPDATE server_instances SET
			version = CASE WHEN $2 <> '' THEN $2 ELSE version END,
			hostname = CASE WHEN $3 <> '' THEN $3 ELSE hostname END,
			mode = CASE WHEN $4 <> '' THEN $4 ELSE mode END,
			internal_url = CASE WHEN $5 <> '' THEN $5 ELSE internal_url END,
			public_url = CASE WHEN $6 <> '' THEN $6 ELSE public_url END,
			last_heartbeat_at = NOW(), stopped_at = NULL, updated_at = NOW()
		 WHERE id = $1 AND status = 'active'`,
		id, version, hostname, mode, internalURL, publicURL)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrInstanceNotActive
	}
	return nil
}

func (pg *PostgresDB) MarkServerInstanceStopped(id string) error {
	_, err := pg.pool.Exec(pg.ctx,
		`UPDATE server_instances SET stopped_at = NOW(), last_heartbeat_at = NOW(), updated_at = NOW() WHERE id = $1 AND status = 'active'`, id)
	return err
}

func (pg *PostgresDB) GetServerInstance(id string) (*ServerInstance, error) {
	inst, err := scanPostgresServerInstance(pg.pool.QueryRow(pg.ctx,
		`SELECT `+serverInstanceColumns+` FROM server_instances WHERE id = $1`, id))
	if err == pgx.ErrNoRows {
		return nil, ErrInstanceNotFound
	}
	return inst, err
}

func (pg *PostgresDB) ListServerInstances() ([]*ServerInstance, error) {
	rows, err := pg.pool.Query(pg.ctx,
		`SELECT `+serverInstanceColumns+` FROM server_instances
		 ORDER BY CASE role WHEN 'primary' THEN 0 ELSE 1 END, name, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]*ServerInstance, 0)
	for rows.Next() {
		inst, err := scanPostgresServerInstance(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, inst)
	}
	return out, rows.Err()
}

func (pg *PostgresDB) RenameServerInstance(id, name string) error {
	tag, err := pg.pool.Exec(pg.ctx,
		`UPDATE server_instances SET name = $2, updated_at = NOW() WHERE id = $1`, id, name)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrInstanceNotFound
	}
	return nil
}

func (pg *PostgresDB) DeleteServerInstance(id string) error {
	tag, err := pg.pool.Exec(pg.ctx, `DELETE FROM server_instances WHERE id = $1`, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrInstanceNotFound
	}
	return nil
}

func (pg *PostgresDB) ListBlocklistEntries() ([]*ClusterBlocklistEntry, error) {
	rows, err := pg.pool.Query(pg.ctx, `SELECT entry, entry_type, reason, created_by, created_at FROM blocklist_entries ORDER BY created_at, entry`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*ClusterBlocklistEntry{}
	for rows.Next() {
		e := &ClusterBlocklistEntry{}
		if err := rows.Scan(&e.Value, &e.Type, &e.Reason, &e.CreatedBy, &e.CreatedAt); err != nil {
			return nil, err
		}
		if e.Type == "" {
			e.Type = inferBlocklistType(e.Value)
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func inferBlocklistType(value string) string {
	if _, _, err := net.ParseCIDR(value); err == nil {
		return "cidr"
	}
	if net.ParseIP(value) != nil {
		return "ip"
	}
	return "id"
}

func (pg *PostgresDB) UpsertBlocklistEntry(e *ClusterBlocklistEntry) error {
	if e.CreatedAt.IsZero() {
		e.CreatedAt = time.Now().UTC()
	}
	if _, err := pg.pool.Exec(pg.ctx,
		`INSERT INTO blocklist_entries (entry, entry_type, reason, created_by, created_at) VALUES ($1,$2,$3,$4,$5)
		 ON CONFLICT (entry) DO UPDATE SET entry_type = EXCLUDED.entry_type, reason = EXCLUDED.reason, created_by = EXCLUDED.created_by`,
		e.Value, e.Type, e.Reason, e.CreatedBy, e.CreatedAt); err != nil {
		return err
	}
	_, err := pg.pool.Exec(pg.ctx,
		`INSERT INTO blocklist_state (id, version, updated_at) VALUES (1, 1, NOW())
		 ON CONFLICT (id) DO UPDATE SET version = blocklist_state.version + 1, updated_at = NOW()`)
	return err
}

func (pg *PostgresDB) DeleteBlocklistEntry(entry string) (bool, error) {
	tag, err := pg.pool.Exec(pg.ctx, `DELETE FROM blocklist_entries WHERE entry = $1`, entry)
	if err != nil {
		return false, err
	}
	if tag.RowsAffected() == 0 {
		return false, nil
	}
	_, err = pg.pool.Exec(pg.ctx,
		`INSERT INTO blocklist_state (id, version, updated_at) VALUES (1, 1, NOW())
		 ON CONFLICT (id) DO UPDATE SET version = blocklist_state.version + 1, updated_at = NOW()`)
	return true, err
}

func (pg *PostgresDB) SetPeerOwner(peerID, instanceID string) error {
	_, err := pg.pool.Exec(pg.ctx,
		`UPDATE peers SET owner_instance = $2, owner_heartbeat_at = CASE WHEN $2 <> '' THEN NOW() ELSE NULL END WHERE id = $1`,
		peerID, instanceID)
	return err
}

func (pg *PostgresDB) ResetPeersOwnedByInstance(instanceID string) error {
	_, err := pg.pool.Exec(pg.ctx,
		`UPDATE peers SET status = 'OFFLINE' WHERE owner_instance = $1`, instanceID)
	return err
}

func (pg *PostgresDB) ResetPeersOwnedByDeadInstances(ttl time.Duration) error {
	seconds := ttl.Seconds()
	_, err := pg.pool.Exec(pg.ctx,
		`UPDATE peers SET status = 'OFFLINE'
		 WHERE owner_instance <> '' AND owner_instance IN (
			SELECT id FROM server_instances
			WHERE status = 'revoked' OR stopped_at IS NOT NULL
			   OR last_heartbeat_at < NOW() - ($1 * INTERVAL '1 second')
		 )`, seconds)
	return err
}

var _ ClusterStore = (*PostgresDB)(nil)

func (pg *PostgresDB) CreateClusterJoinToken(tokenHash, createdBy string, expiresAt time.Time) error {
	_, err := pg.pool.Exec(pg.ctx,
		`INSERT INTO cluster_join_tokens (token_hash, created_by, expires_at) VALUES ($1, $2, $3)
		 ON CONFLICT (token_hash) DO NOTHING`, tokenHash, createdBy, expiresAt)
	return err
}

func (pg *PostgresDB) ConsumeClusterJoinToken(tokenHash string, now time.Time) (bool, error) {
	tag, err := pg.pool.Exec(pg.ctx,
		`UPDATE cluster_join_tokens SET used_at = $2
		 WHERE token_hash = $1 AND used_at IS NULL AND expires_at > $2`, tokenHash, now)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

func (pg *PostgresDB) ApproveServerInstance(id, approvedBy string) error {
	tag, err := pg.pool.Exec(pg.ctx,
		`UPDATE server_instances SET status = 'active', approved_by = $2, approved_at = NOW(),
			stopped_at = NULL, credential_epoch = credential_epoch + 1, updated_at = NOW()
		 WHERE id = $1 AND status = 'pending'`, id, approvedBy)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrInstanceNotPending
	}
	return nil
}

func (pg *PostgresDB) RejectServerInstance(id string) error {
	tag, err := pg.pool.Exec(pg.ctx,
		`DELETE FROM server_instances WHERE id = $1 AND status = 'pending'`, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrInstanceNotPending
	}
	return nil
}

func (pg *PostgresDB) SetServerInstanceRole(id, role string) error {
	if role != InstanceRolePrimary && role != InstanceRoleMember {
		return ErrInvalidInstanceRole
	}
	ctx, cancel := pg.opCtx()
	defer cancel()
	tx, err := pg.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if role == InstanceRolePrimary {
		if _, err := tx.Exec(ctx,
			`UPDATE server_instances SET role = 'member', capabilities = $1, updated_at = NOW()
			 WHERE role = 'primary' AND id <> $2 AND status <> 'revoked'`,
			encodeCapabilities(DefaultMemberCapabilities), id); err != nil {
			return err
		}
		tag, err := tx.Exec(ctx,
			`UPDATE server_instances SET role = 'primary', capabilities = $2, updated_at = NOW()
			 WHERE id = $1 AND status = 'active'`, id, encodeCapabilities(AllClusterCapabilities))
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrInstanceNotFound
		}
	} else {
		tag, err := tx.Exec(ctx,
			`UPDATE server_instances SET role = 'member', capabilities = $2, updated_at = NOW() WHERE id = $1`,
			id, encodeCapabilities(DefaultMemberCapabilities))
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrInstanceNotFound
		}
	}
	return tx.Commit(ctx)
}

func (pg *PostgresDB) SetServerInstanceCapabilities(id string, caps []string) error {
	tag, err := pg.pool.Exec(pg.ctx,
		`UPDATE server_instances SET capabilities = $2, updated_at = NOW() WHERE id = $1`,
		id, encodeCapabilities(NormalizeCapabilities(caps)))
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrInstanceNotFound
	}
	return nil
}

func (pg *PostgresDB) RevokeServerInstance(id, revokedBy, reason string) error {
	ctx, cancel := pg.opCtx()
	defer cancel()
	tx, err := pg.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	tag, err := tx.Exec(ctx,
		`UPDATE server_instances SET status = 'revoked', revoked_at = NOW(), revoked_by = $2,
			revoke_reason = $3, credential_epoch = credential_epoch + 1, op_public_key = '',
			capabilities = '[]', updated_at = NOW()
		 WHERE id = $1 AND status IN ('active', 'pending')`, id, revokedBy, reason)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrInstanceNotRevocable
	}
	for _, stmt := range []string{
		`DELETE FROM cluster_leases WHERE owner_instance = $1`,
		`UPDATE peers SET status = 'OFFLINE' WHERE owner_instance = $1`,
		`DELETE FROM cluster_join_tokens WHERE instance_id = $1 AND used_at IS NULL`,
	} {
		if _, err := tx.Exec(ctx, stmt, id); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

func (pg *PostgresDB) GetServerInstanceByOpKey(opPubKey string) (*ServerInstance, error) {
	if opPubKey == "" {
		return nil, ErrInstanceNotFound
	}
	inst, err := scanPostgresServerInstance(pg.pool.QueryRow(pg.ctx,
		`SELECT `+serverInstanceColumns+` FROM server_instances WHERE op_public_key = $1`, opPubKey))
	if err == pgx.ErrNoRows {
		return nil, ErrInstanceNotFound
	}
	return inst, err
}

func (pg *PostgresDB) AddClusterAudit(entry *ClusterAuditEntry) error {
	return pg.pool.QueryRow(pg.ctx,
		`INSERT INTO cluster_audit (actor, actor_instance_id, target_instance_id, action, outcome, old_value, new_value, details)
		 VALUES ($1,$2,$3,$4,$5,$6,$7,$8) RETURNING id, occurred_at`,
		entry.Actor, entry.ActorInstanceID, entry.TargetInstance, entry.Action, entry.Outcome,
		entry.OldValue, entry.NewValue, entry.Details,
	).Scan(&entry.ID, &entry.OccurredAt)
}

func (pg *PostgresDB) ListClusterAudit(limit int) ([]*ClusterAuditEntry, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	rows, err := pg.pool.Query(pg.ctx,
		`SELECT id, occurred_at, actor, actor_instance_id, target_instance_id, action, outcome,
			old_value, new_value, details
		 FROM cluster_audit ORDER BY occurred_at DESC, id DESC LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]*ClusterAuditEntry, 0)
	for rows.Next() {
		e := &ClusterAuditEntry{}
		if err := rows.Scan(&e.ID, &e.OccurredAt, &e.Actor, &e.ActorInstanceID, &e.TargetInstance,
			&e.Action, &e.Outcome, &e.OldValue, &e.NewValue, &e.Details); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func (pg *PostgresDB) AcquireClusterLease(name, owner string, ttl time.Duration) (int64, bool, error) {
	var term int64
	err := pg.pool.QueryRow(pg.ctx,
		`INSERT INTO cluster_leases (name, owner_instance, term, acquired_at, renewed_at, expires_at)
		 VALUES ($1, $2, 1, NOW(), NOW(), NOW() + ($3 * INTERVAL '1 second'))
		 ON CONFLICT (name) DO UPDATE SET
			owner_instance = EXCLUDED.owner_instance,
			term = cluster_leases.term + 1,
			acquired_at = CASE WHEN cluster_leases.owner_instance = EXCLUDED.owner_instance THEN cluster_leases.acquired_at ELSE NOW() END,
			renewed_at = NOW(),
			expires_at = EXCLUDED.expires_at
		 WHERE cluster_leases.owner_instance = EXCLUDED.owner_instance OR cluster_leases.expires_at < NOW()
		 RETURNING term`, name, owner, ttl.Seconds()).Scan(&term)
	if err == pgx.ErrNoRows {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	return term, true, nil
}

func (pg *PostgresDB) RenewClusterLease(name, owner string, ttl time.Duration) (int64, bool, error) {
	var term int64
	err := pg.pool.QueryRow(pg.ctx,
		`UPDATE cluster_leases SET renewed_at = NOW(), expires_at = NOW() + ($3 * INTERVAL '1 second')
		 WHERE name = $1 AND owner_instance = $2 AND expires_at >= NOW() RETURNING term`,
		name, owner, ttl.Seconds()).Scan(&term)
	if err == pgx.ErrNoRows {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	return term, true, nil
}

func (pg *PostgresDB) ReleaseClusterLease(name, owner string) error {
	_, err := pg.pool.Exec(pg.ctx, `DELETE FROM cluster_leases WHERE name = $1 AND owner_instance = $2`, name, owner)
	return err
}

func (pg *PostgresDB) ListClusterLeases() ([]*ClusterLease, error) {
	rows, err := pg.pool.Query(pg.ctx,
		`SELECT name, owner_instance, term, acquired_at, renewed_at, expires_at FROM cluster_leases ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]*ClusterLease, 0)
	for rows.Next() {
		l := &ClusterLease{}
		if err := rows.Scan(&l.Name, &l.OwnerInstance, &l.Term, &l.AcquiredAt, &l.RenewedAt, &l.ExpiresAt); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

func (pg *PostgresDB) AppendClusterEvent(origin, topic, payload string) (int64, error) {
	ctx, cancel := pg.opCtx()
	defer cancel()
	tx, err := pg.pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback(ctx)
	var seq int64
	if err := tx.QueryRow(ctx,
		`INSERT INTO cluster_events (event_id, origin_instance, topic, payload) VALUES ($1, $2, $3, $4) RETURNING seq`,
		newClusterEventID(), origin, topic, payload).Scan(&seq); err != nil {
		return 0, err
	}
	if _, err := tx.Exec(ctx, `SELECT pg_notify('bd_cluster', $1)`, fmt.Sprintf("%d", seq)); err != nil {
		return 0, err
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, err
	}
	return seq, nil
}

func (pg *PostgresDB) ReadClusterEvents(afterSeq int64, limit int) ([]*ClusterEvent, error) {
	if limit <= 0 || limit > 1000 {
		limit = 500
	}
	rows, err := pg.pool.Query(pg.ctx,
		`SELECT seq, event_id, origin_instance, topic, payload, created_at
		 FROM cluster_events WHERE seq > $1 ORDER BY seq LIMIT $2`, afterSeq, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]*ClusterEvent, 0)
	for rows.Next() {
		e := &ClusterEvent{}
		if err := rows.Scan(&e.Seq, &e.EventID, &e.OriginInstance, &e.Topic, &e.Payload, &e.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func (pg *PostgresDB) GetClusterCursor(instanceID, consumer string) (int64, error) {
	var seq int64
	err := pg.pool.QueryRow(pg.ctx,
		`SELECT last_seq FROM cluster_cursors WHERE instance_id = $1 AND consumer = $2`,
		instanceID, consumer).Scan(&seq)
	if err == pgx.ErrNoRows {
		return 0, nil
	}
	return seq, err
}

func (pg *PostgresDB) SetClusterCursor(instanceID, consumer string, seq int64) error {
	_, err := pg.pool.Exec(pg.ctx,
		`INSERT INTO cluster_cursors (instance_id, consumer, last_seq) VALUES ($1, $2, $3)
		 ON CONFLICT (instance_id, consumer) DO UPDATE SET last_seq = EXCLUDED.last_seq, updated_at = NOW()`,
		instanceID, consumer, seq)
	return err
}

func (pg *PostgresDB) PruneClusterEvents(keepFrom time.Time, minSeq int64) error {
	ctx, cancel := pg.opCtx()
	defer cancel()
	if _, err := pg.pool.Exec(ctx, `DELETE FROM cluster_events WHERE created_at < $1`, keepFrom); err != nil {
		return err
	}
	if minSeq > 0 {
		_, err := pg.pool.Exec(ctx, `DELETE FROM cluster_events WHERE seq < $1`, minSeq)
		return err
	}
	return nil
}

func (pg *PostgresDB) StoreWSTicket(ticketHash, username, channel string, expiresAt time.Time) error {
	_, err := pg.pool.Exec(pg.ctx,
		`INSERT INTO ws_tickets (ticket_hash, username, channel, expires_at) VALUES ($1, $2, $3, $4)
		 ON CONFLICT (ticket_hash) DO NOTHING`, ticketHash, username, channel, expiresAt)
	return err
}

func (pg *PostgresDB) ConsumeWSTicket(ticketHash, channel string, now time.Time) (string, bool, error) {
	var username string
	err := pg.pool.QueryRow(pg.ctx,
		`UPDATE ws_tickets SET consumed_at = $3
		 WHERE ticket_hash = $1 AND channel = $2 AND consumed_at IS NULL AND expires_at > $3
		 RETURNING username`, ticketHash, channel, now).Scan(&username)
	if err == pgx.ErrNoRows {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return username, true, nil
}

func (pg *PostgresDB) PruneWSTickets(now time.Time) error {
	_, err := pg.pool.Exec(pg.ctx, `DELETE FROM ws_tickets WHERE expires_at <= $1 OR consumed_at IS NOT NULL`, now)
	return err
}

func (pg *PostgresDB) PutAuthHandoff(kind, tokenHash, payload string, expiresAt time.Time) error {
	_, err := pg.pool.Exec(pg.ctx,
		`INSERT INTO auth_handoffs (kind, token_hash, payload, expires_at) VALUES ($1, $2, $3, $4)
		 ON CONFLICT (kind, token_hash) DO UPDATE SET payload = EXCLUDED.payload, expires_at = EXCLUDED.expires_at`,
		kind, tokenHash, payload, expiresAt)
	return err
}

func (pg *PostgresDB) TakeAuthHandoff(kind, tokenHash string, now time.Time) (string, bool, error) {
	var payload string
	err := pg.pool.QueryRow(pg.ctx,
		`DELETE FROM auth_handoffs WHERE kind = $1 AND token_hash = $2 AND expires_at > $3 RETURNING payload`,
		kind, tokenHash, now).Scan(&payload)
	if err == pgx.ErrNoRows {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return payload, true, nil
}

func (pg *PostgresDB) PeekAuthHandoff(kind, tokenHash string, now time.Time) (string, bool, error) {
	var payload string
	err := pg.pool.QueryRow(pg.ctx,
		`SELECT payload FROM auth_handoffs WHERE kind = $1 AND token_hash = $2 AND expires_at > $3`,
		kind, tokenHash, now).Scan(&payload)
	if err == pgx.ErrNoRows {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return payload, true, nil
}

func (pg *PostgresDB) DeleteAuthHandoff(kind, tokenHash string) error {
	_, err := pg.pool.Exec(pg.ctx, `DELETE FROM auth_handoffs WHERE kind = $1 AND token_hash = $2`, kind, tokenHash)
	return err
}

func (pg *PostgresDB) PruneAuthHandoffs(now time.Time) error {
	_, err := pg.pool.Exec(pg.ctx, `DELETE FROM auth_handoffs WHERE expires_at <= $1`, now)
	return err
}

func (pg *PostgresDB) MaxClusterEventSeq() (int64, error) {
	var seq int64
	err := pg.pool.QueryRow(pg.ctx, `SELECT COALESCE(MAX(seq), 0) FROM cluster_events`).Scan(&seq)
	return seq, err
}
