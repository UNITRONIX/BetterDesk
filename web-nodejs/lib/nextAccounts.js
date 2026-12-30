'use strict';

const { PANEL_ACCESS_CATALOG } = require('./panelAccessCatalog');

const MIGRATION = 'next_accounts_v2';
const LEGACY_ROLES = new Set(['super_admin', 'admin', 'global_admin', 'server_admin', 'operator', 'viewer', 'guest_issuer', 'pro']);
const COLLAPSED_ROLES = ['super_admin', 'server_admin', 'global_admin', 'operator', 'viewer', 'guest_issuer'];
const VALID_ACCOUNT_ROLES = new Set(['admin', 'user', 'pro', 'helpdesk']);

const LEGACY_PERMISSIONS = {
    server_admin: new Set([
        'server.config', 'server.keys', 'server.attestation', 'cluster.manage', 'blocklist.edit',
        'user.view', 'device.view', 'remote_target.view', 'audit.view', 'metrics.view', 'enrollment.manage',
    ]),
    global_admin: new Set([
        'user.view', 'user.create', 'user.edit', 'user.delete',
        'org.create', 'org.edit', 'org.delete', 'org.manage_users', 'org.manage_devices',
        'device.view', 'device.connect', 'device.edit', 'device.delete', 'guest.create',
        'device.ban', 'device.change_id', 'device.connection_mode',
        'remote_target.view', 'remote_target.connect', 'remote_target.edit',
        'remote_target.delete', 'remote_target.test',
        'audit.view', 'metrics.view', 'cdap.view', 'cdap.command', 'cdap.terminal', 'cdap.files',
        'mesh.terminal', 'mesh.files', 'mesh.power', 'chat.access',
        'enrollment.manage', 'enrollment.approve', 'branding.edit',
        'billing.view', 'billing.manage', 'billing.reports', 'billing.export', 'report.manage',
    ]),
    operator: new Set([
        'device.view', 'device.connect', 'device.edit', 'device.connection_mode',
        'remote_target.view', 'remote_target.connect', 'remote_target.test', 'guest.create',
        'user.view', 'audit.view', 'metrics.view', 'cdap.view', 'cdap.command', 'mesh.power',
        'chat.access', 'helpdesk.read', 'helpdesk.write', 'org.manage_devices',
        'billing.view', 'billing.reports',
    ]),
    viewer: new Set([
        'device.view', 'remote_target.view', 'audit.view', 'metrics.view', 'cdap.view',
        'chat.access', 'helpdesk.read',
    ]),
    guest_issuer: new Set(['device.view', 'guest.create']),
};

function nextAccountRole(role) {
    if (['super_admin', 'admin'].includes(role)) return 'admin';
    if (['global_admin', 'server_admin', 'operator', 'viewer', 'guest_issuer'].includes(role)) return 'user';
    return role;
}

const POLICY_SCHEMA = `CREATE TABLE IF NOT EXISTS panel_access_policies (
    subject_type TEXT NOT NULL,
    subject_id TEXT NOT NULL,
    resource_key TEXT NOT NULL,
    access_level TEXT NOT NULL DEFAULT 'none',
    updated_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
    PRIMARY KEY (subject_type, subject_id, resource_key)
)`;

const NOTICE_SCHEMA = `CREATE TABLE IF NOT EXISTS migration_notice_acknowledgements (
    version TEXT NOT NULL,
    user_id INTEGER NOT NULL,
    acknowledged_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
    PRIMARY KEY (version, user_id)
)`;

const ROLE_PERMISSIONS_SCHEMA = `CREATE TABLE IF NOT EXISTS role_permissions (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    role TEXT NOT NULL,
    permission TEXT NOT NULL,
    granted INTEGER NOT NULL DEFAULT 1,
    UNIQUE(role, permission)
)`;

const POSTGRES_ROLE_PERMISSIONS_SCHEMA = `CREATE TABLE IF NOT EXISTS role_permissions (
    id BIGSERIAL PRIMARY KEY,
    role TEXT NOT NULL,
    permission TEXT NOT NULL,
    granted BOOLEAN NOT NULL DEFAULT TRUE,
    UNIQUE(role, permission)
)`;

function legacyRoleLevels(role, overridesByRole = {}) {
    const defaults = LEGACY_PERMISSIONS[role] || new Set();
    const overrides = overridesByRole[role] || {};
    const allows = (permission) => (Object.prototype.hasOwnProperty.call(overrides, permission)
        ? !!overrides[permission]
        : defaults.has(permission));
    const levels = {};
    for (const area of PANEL_ACCESS_CATALOG) {
        if (!allows(area.readPermission)) continue;
        let level = 1;
        if (allows(area.writePermission) && (role !== 'viewer' || area.writePermission !== area.readPermission)) {
            level = 2;
        }
        levels[area.key] = level;
    }
    return levels;
}

function migrationStatements(overridesByRole = {}) {
    const statements = [POLICY_SCHEMA, NOTICE_SCHEMA];
    const levelNames = ['none', 'read', 'write'];
    for (const role of ['server_admin', 'global_admin', 'operator', 'viewer', 'guest_issuer']) {
        const levels = legacyRoleLevels(role, overridesByRole);
        for (const area of PANEL_ACCESS_CATALOG) {
            const level = levels[area.key] || 0;
            if (level < 1) continue;
            statements.push(`INSERT INTO panel_access_policies (subject_type, subject_id, resource_key, access_level, updated_at)
                SELECT 'user', CAST(u.id AS TEXT), '${area.key}', '${levelNames[level]}', CURRENT_TIMESTAMP
                FROM users u
                WHERE u.role = '${role}'
                AND NOT EXISTS (
                    SELECT 1 FROM panel_access_policies p
                    WHERE p.subject_type = 'user' AND p.subject_id = CAST(u.id AS TEXT)
                    AND p.resource_key IN ('${area.key}', 'group:${area.group}')
                )
                ON CONFLICT (subject_type, subject_id, resource_key) DO NOTHING`);
        }
    }
    statements.push(`UPDATE users SET role = CASE
        WHEN role = 'super_admin' THEN 'admin'
        WHEN role IN ('server_admin', 'global_admin', 'operator', 'viewer', 'guest_issuer') THEN 'user'
        ELSE role END
        WHERE role IN ('super_admin', 'server_admin', 'global_admin', 'operator', 'viewer', 'guest_issuer')`);
    statements.push(`DELETE FROM role_permissions
        WHERE role IN ('super_admin', 'server_admin', 'global_admin', 'operator', 'viewer', 'guest_issuer')`);
    return statements;
}

function summaryFor(rows) {
    return {
        version: MIGRATION,
        mappings: rows.filter(row => LEGACY_ROLES.has(row.role) && nextAccountRole(row.role) !== row.role).map(row => ({
            old_role: row.role, new_role: nextAccountRole(row.role), count: Number(row.count),
        })),
    };
}

function migrateSqliteAccounts(db) {
    db.transaction(() => {
        db.exec(`CREATE TABLE IF NOT EXISTS betterdesk_migrations (
            name TEXT PRIMARY KEY, status TEXT NOT NULL, source_sha256 TEXT NOT NULL DEFAULT '',
            completed_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP, details TEXT NOT NULL DEFAULT ''
        )`);
        db.exec(POLICY_SCHEMA);
        db.exec(NOTICE_SCHEMA);
        db.exec(ROLE_PERMISSIONS_SCHEMA);
        if (db.prepare("SELECT 1 FROM betterdesk_migrations WHERE name = ? AND status = 'complete'").get(MIGRATION)) return;
        const summary = summaryFor(db.prepare('SELECT role, COUNT(*) AS count FROM users GROUP BY role ORDER BY role').all());
        const overrides = {};
        for (const row of db.prepare('SELECT role, permission, granted FROM role_permissions').all()) {
            if (!overrides[row.role]) overrides[row.role] = {};
            overrides[row.role][row.permission] = !!row.granted;
        }
        for (const sql of migrationStatements(overrides)) db.exec(sql);
        db.prepare(`INSERT INTO betterdesk_migrations (name, status, details) VALUES (?, 'complete', ?)
            ON CONFLICT(name) DO UPDATE SET status = 'complete', details = excluded.details,
            completed_at = CURRENT_TIMESTAMP`).run(MIGRATION, JSON.stringify(summary));
    })();
}

async function migratePostgresAccounts(pool) {
    const client = await pool.connect();
    try {
        await client.query('BEGIN');
        await client.query('SELECT pg_advisory_xact_lock(hashtext($1))', [MIGRATION]);
        await client.query(`CREATE TABLE IF NOT EXISTS betterdesk_migrations (
            name TEXT PRIMARY KEY, status TEXT NOT NULL, source_sha256 TEXT NOT NULL DEFAULT '',
            completed_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP, details TEXT NOT NULL DEFAULT ''
        )`);
        await client.query(POLICY_SCHEMA);
        await client.query(NOTICE_SCHEMA);
        await client.query(POSTGRES_ROLE_PERMISSIONS_SCHEMA);
        const marker = await client.query("SELECT 1 FROM betterdesk_migrations WHERE name = $1 AND status = 'complete'", [MIGRATION]);
        if (!marker.rows.length) {
            const rows = await client.query('SELECT role, COUNT(*) AS count FROM users GROUP BY role ORDER BY role');
            const summary = summaryFor(rows.rows);
            const overrides = {};
            const overrideRows = await client.query('SELECT role, permission, granted FROM role_permissions');
            for (const row of overrideRows.rows) {
                if (!overrides[row.role]) overrides[row.role] = {};
                overrides[row.role][row.permission] = !!row.granted;
            }
            for (const sql of migrationStatements(overrides)) await client.query(sql);
            await client.query(`INSERT INTO betterdesk_migrations (name, status, details) VALUES ($1, 'complete', $2)
                ON CONFLICT(name) DO UPDATE SET status = 'complete', details = excluded.details,
                completed_at = CURRENT_TIMESTAMP`, [MIGRATION, JSON.stringify(summary)]);
        }
        await client.query('COMMIT');
    } catch (error) {
        await client.query('ROLLBACK');
        throw error;
    } finally {
        client.release();
    }
}

function allowsSectionPermission(section, permission, level, writeRequest) {
    if (level < 1) return false;
    const area = PANEL_ACCESS_CATALOG.find(item => item.key === section);
    if (!area) return false;
    const prefixes = {
        devices: ['device.'], remote: ['remote_target.'], users: ['user.'], organizations: ['org.'],
        folders: ['device.'], strategies: ['device.'], tickets: ['helpdesk.'], 'help-requests': ['helpdesk.'],
        cdap: ['cdap.', 'mesh.'], registrations: ['enrollment.'], commercialization: ['billing.'], reports: ['report.'],
    };
    const belongs = permission === area.readPermission || permission === area.writePermission
        || (prefixes[section] || []).some(prefix => permission.startsWith(prefix));
    return belongs && level >= (writeRequest || permission !== area.readPermission ? 2 : 1);
}

module.exports = { MIGRATION, VALID_ACCOUNT_ROLES, nextAccountRole, migrateSqliteAccounts, migratePostgresAccounts, allowsSectionPermission };
