'use strict';

/**
 * Fresh Windows installs seeded by betterdesk.ps1 Run-Migrations used to create
 * legacy Flask-console tables (audit_log with timestamp, peer with guid PK).
 * ensureAuthTables then failed on CREATE INDEX ... (created_at) (#586).
 */

const fs = require('fs');
const os = require('os');
const path = require('path');
const Database = require('better-sqlite3');

function seedLegacyInstallerSchema(dbPath) {
    const db = new Database(dbPath);
    db.exec(`
        CREATE TABLE peer (
            guid BLOB PRIMARY KEY NOT NULL,
            id VARCHAR(100) NOT NULL,
            uuid BLOB NOT NULL,
            pk BLOB NOT NULL,
            created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
            user BLOB,
            status INTEGER DEFAULT 0,
            note VARCHAR(300),
            info TEXT NOT NULL,
            last_online TEXT,
            is_deleted INTEGER DEFAULT 0,
            deleted_at TEXT,
            updated_at TEXT,
            previous_ids TEXT,
            id_changed_at TEXT,
            is_banned INTEGER DEFAULT 0
        );
        CREATE UNIQUE INDEX index_peer_id ON peer (id);
        CREATE TABLE users (
            id INTEGER PRIMARY KEY AUTOINCREMENT,
            username VARCHAR(50) UNIQUE NOT NULL,
            password_hash TEXT NOT NULL,
            role VARCHAR(20) NOT NULL DEFAULT 'viewer',
            created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
            last_login DATETIME,
            is_active INTEGER NOT NULL DEFAULT 1
        );
        CREATE TABLE sessions (
            token VARCHAR(64) PRIMARY KEY,
            user_id INTEGER NOT NULL,
            created_at DATETIME NOT NULL,
            expires_at DATETIME NOT NULL,
            last_activity DATETIME NOT NULL
        );
        CREATE TABLE audit_log (
            id INTEGER PRIMARY KEY AUTOINCREMENT,
            user_id INTEGER,
            action VARCHAR(50) NOT NULL,
            device_id VARCHAR(100),
            details TEXT,
            ip_address VARCHAR(50),
            timestamp DATETIME NOT NULL
        );
        CREATE INDEX idx_audit_timestamp ON audit_log(timestamp);
        INSERT INTO audit_log (id, user_id, action, device_id, details, ip_address, timestamp)
        VALUES (1, 1, 'legacy_action', 'dev-1', 'legacy details', '10.0.0.5', '2026-01-02 03:04:05');
        INSERT INTO peer (guid, id, uuid, pk, info)
        VALUES (X'01', '100', X'AA', X'BB', '{}');
    `);
    db.close();
}

describe('dbAdapter legacy installer schema migration (#586)', () => {
    let tempDir;
    let dbPath;

    beforeEach(() => {
        tempDir = fs.mkdtempSync(path.join(os.tmpdir(), 'betterdesk-legacy-installer-'));
        dbPath = path.join(tempDir, 'db_v2.sqlite3');
        seedLegacyInstallerSchema(dbPath);
        process.env.DATA_DIR = path.join(tempDir, 'panel-data');
        process.env.DB_PATH = dbPath;
        process.env.DB_TYPE = 'sqlite';
        jest.resetModules();
    });

    afterEach(() => {
        delete process.env.DATA_DIR;
        delete process.env.DB_PATH;
        delete process.env.DB_TYPE;
        fs.rmSync(tempDir, { recursive: true, force: true });
    });

    it('rebuilds legacy audit_log and peer tables so init succeeds', async () => {
        const { getAdapter } = require('../services/dbAdapter');
        const adapter = getAdapter();
        await adapter.init();

        const main = adapter.getSqliteMainDb();

        const auditCols = main.prepare('PRAGMA table_info(audit_log)').all();
        const auditColNames = auditCols.map((c) => c.name);
        expect(auditColNames).toEqual(expect.arrayContaining(['created_at', 'action', 'details', 'ip_address', 'user_id']));
        expect(auditColNames).not.toContain('timestamp');

        const migrated = main.prepare('SELECT * FROM audit_log WHERE id = 1').get();
        expect(migrated.action).toBe('legacy_action');
        expect(migrated.details).toBe('legacy details');
        expect(migrated.created_at).toBe('2026-01-02 03:04:05');

        const auditIndexes = main.prepare(`
            SELECT name FROM sqlite_master WHERE type = 'index' AND tbl_name = 'audit_log'
        `).all().map((r) => r.name);
        expect(auditIndexes).toEqual(expect.arrayContaining(['idx_audit_log_created', 'idx_audit_log_action']));

        await adapter.logAction(1, 'login', 'fresh insert', '127.0.0.1');
        const logs = await adapter.getAuditLogs(10, 0);
        expect(logs.length).toBe(2);

        const peerCols = main.prepare('PRAGMA table_info(peer)').all();
        expect(peerCols.some((c) => c.name === 'guid')).toBe(false);
        expect(peerCols.find((c) => c.name === 'id').pk).toBe(1);

        const peers = await adapter.getAllPeers();
        expect(peers.map((p) => p.id)).toEqual(['100']);

        main.prepare(`
            INSERT INTO peer (id, uuid, pk, info, ip, "user", status_online, last_online, created_at,
                              is_deleted, is_banned, banned_at, banned_reason, tags)
            VALUES ('200', '', NULL, '{}', '', '', 1, NULL, datetime('now'), 0, 0, NULL, '', '')
            ON CONFLICT(id) DO UPDATE SET status_online = excluded.status_online
        `).run();
        expect((await adapter.getAllPeers()).map((p) => p.id).sort()).toEqual(['100', '200']);

        await adapter.close();
    });

    it('is idempotent across restarts', async () => {
        const { getAdapter } = require('../services/dbAdapter');
        const adapter = getAdapter();
        await adapter.init();
        await adapter.close();
        await adapter.init();

        const main = adapter.getSqliteMainDb();
        expect(main.prepare('SELECT COUNT(*) AS c FROM audit_log').get().c).toBe(1);
        await adapter.close();
    });
});
