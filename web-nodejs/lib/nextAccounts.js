'use strict';

const { PANEL_ACCESS_CATALOG } = require('./panelAccessCatalog');

const MIGRATION = 'next_accounts_v1';
const LEGACY_ROLES = new Set(['super_admin', 'admin', 'global_admin', 'server_admin', 'operator', 'viewer', 'guest_issuer', 'pro']);
const VIEWER_PERMISSIONS = new Set(['device.view', 'remote_target.view', 'audit.view', 'metrics.view', 'cdap.view', 'chat.access']);
const VALID_ACCOUNT_ROLES = new Set(['admin', 'user', 'pro', 'helpdesk']);

function nextAccountRole(role) {
    if (['super_admin', 'global_admin', 'server_admin'].includes(role)) return 'admin';
    if (['operator', 'viewer', 'guest_issuer'].includes(role)) return 'user';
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

function migrationStatements() {
    const statements = [POLICY_SCHEMA];
    for (const area of PANEL_ACCESS_CATALOG) {
        const readPermission = ['tickets', 'help-requests'].includes(area.key) ? 'device.view' : area.readPermission;
        const viewer = VIEWER_PERMISSIONS.has(readPermission) ? 'read' : 'none';
        const guest = area.key === 'guests' ? 'write' : readPermission === 'device.view' ? 'read' : 'none';
        statements.push(`INSERT INTO panel_access_policies (subject_type, subject_id, resource_key, access_level)
            SELECT 'user', CAST(id AS TEXT), '${area.key}', CASE role
                WHEN 'viewer' THEN '${viewer}' WHEN 'guest_issuer' THEN '${guest}' ELSE 'none' END
            FROM users WHERE role IN ('operator', 'viewer', 'guest_issuer')
            ON CONFLICT (subject_type, subject_id, resource_key) DO UPDATE SET
            access_level = CASE WHEN panel_access_policies.access_level = 'none'
                AND (SELECT role FROM users WHERE CAST(id AS TEXT) = EXCLUDED.subject_id) = 'viewer'
                THEN 'none' ELSE EXCLUDED.access_level END,
            updated_at = CURRENT_TIMESTAMP`);
    }
    statements.push(`UPDATE users SET role = CASE
        WHEN role IN ('super_admin', 'global_admin', 'server_admin') THEN 'admin'
        WHEN role IN ('operator', 'viewer', 'guest_issuer') THEN 'user'
        ELSE role END
        WHERE role IN ('super_admin', 'global_admin', 'server_admin', 'operator', 'viewer', 'guest_issuer')`);
    return statements;
}

function summaryFor(rows) {
    return {
        version: MIGRATION,
        mappings: rows.filter(row => LEGACY_ROLES.has(row.role)).map(row => ({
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
        if (db.prepare("SELECT 1 FROM betterdesk_migrations WHERE name = ? AND status = 'complete'").get(MIGRATION)) return;
        const summary = summaryFor(db.prepare('SELECT role, COUNT(*) AS count FROM users GROUP BY role ORDER BY role').all());
        for (const sql of migrationStatements()) db.exec(sql);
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
        const marker = await client.query("SELECT 1 FROM betterdesk_migrations WHERE name = $1 AND status = 'complete'", [MIGRATION]);
        if (!marker.rows.length) {
            const rows = await client.query('SELECT role, COUNT(*) AS count FROM users GROUP BY role ORDER BY role');
            const summary = summaryFor(rows.rows);
            for (const sql of migrationStatements()) await client.query(sql);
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
