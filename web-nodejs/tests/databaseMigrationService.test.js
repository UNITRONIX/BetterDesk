'use strict';

const fs = require('fs');
const os = require('os');
const path = require('path');
const config = require('../config/config');
const {
    assertMigrationTargetEmpty,
    assertSqliteDataMigratable,
    buildPostgresDsn,
    createWorkingSnapshot,
    preflightPostgres,
} = require('../services/databaseMigrationService');

describe('database migration preflight', () => {
    it('builds a PostgreSQL DSN and keeps the password out of the migrator argument', () => {
        const dsn = buildPostgresDsn({
            host: '2001:db8::1',
            port: 5433,
            user: 'operator@example',
            password: 'p@ss:/%word',
            database: 'betterdesk',
            sslmode: 'verify-full',
        });
        const parsed = new URL(dsn.connectionString);
        const migration = new URL(dsn.migrationString);

        expect(parsed.protocol).toBe('postgresql:');
        expect(parsed.hostname).toBe('[2001:db8::1]');
        expect(decodeURIComponent(parsed.username)).toBe('operator@example');
        expect(decodeURIComponent(parsed.password)).toBe('p@ss:/%word');
        expect(migration.password).toBe('');
        expect(dsn.password).toBe('p@ss:/%word');
        expect(parsed.searchParams.get('sslmode')).toBe('verify-full');
    });

    it('rejects non-PostgreSQL and extra DSN options', () => {
        expect(() => buildPostgresDsn({ databaseUrl: 'https://db.example/betterdesk' }))
            .toThrow(expect.objectContaining({ code: 'database_migration_invalid_connection' }));
        expect(() => buildPostgresDsn({
            databaseUrl: 'postgres://operator:secret@db.example/betterdesk?options=-c%20role=superuser',
        })).toThrow(expect.objectContaining({ code: 'database_migration_invalid_connection' }));
    });

    it('checks PostgreSQL connectivity and refuses populated BetterDesk tables', async () => {
        const pool = {
            query: jest.fn(async (sql, params) => {
                if (sql.includes('to_regclass')) {
                    return { rows: [{ table_name: params[0] === 'public.peers' ? 'peers' : null }] };
                }
                if (sql.includes('EXISTS')) return { rows: [{ has_rows: true }] };
                return { rows: [{ '?column?': 1 }] };
            }),
            end: jest.fn().mockResolvedValue(undefined),
        };
        class FakePool {
            constructor() {
                return pool;
            }
        }

        await expect(preflightPostgres({
            host: 'db.example',
            port: 5432,
            user: 'operator',
            password: 'secret',
            database: 'betterdesk',
        }, FakePool)).rejects.toMatchObject({ code: 'database_migration_target_not_empty' });
        expect(pool.query).toHaveBeenCalledWith('SELECT 1');
        expect(pool.end).toHaveBeenCalled();
    });

    it('blocks populated SQLite tables the Go migrator does not copy', () => {
        const previousMode = process.env.SQLITE_AUTH_DB_MODE;
        process.env.SQLITE_AUTH_DB_MODE = 'consolidated';
        const source = {
            prepare: (sql) => {
                if (sql.startsWith('SELECT name FROM sqlite_master')) {
                    return { all: () => [{ name: 'peers' }, { name: 'console_preferences' }] };
                }
                if (sql.startsWith('PRAGMA table_info("peers")')) {
                    return { all: () => [{ name: 'id', dflt_value: null }] };
                }
                return { get: () => sql.includes('"console_preferences"') ? { exists: 1 } : undefined };
            },
            close: jest.fn(),
        };
        class FakeDatabase {
            constructor() {
                return source;
            }
        }

        try {
            expect(() => assertSqliteDataMigratable('sqlite.db', FakeDatabase))
                .toThrow(expect.objectContaining({ code: 'database_migration_unsupported_sqlite_data' }));
            expect(source.close).toHaveBeenCalled();
        } finally {
            if (previousMode === undefined) delete process.env.SQLITE_AUTH_DB_MODE;
            else process.env.SQLITE_AUTH_DB_MODE = previousMode;
        }
    });

    it('blocks non-default values in SQLite columns the Go migrator does not copy', () => {
        const previousMode = process.env.SQLITE_AUTH_DB_MODE;
        process.env.SQLITE_AUTH_DB_MODE = 'consolidated';
        const source = {
            prepare: (sql) => {
                if (sql.startsWith('SELECT name FROM sqlite_master')) {
                    return { all: () => [{ name: 'users' }] };
                }
                if (sql.startsWith('PRAGMA table_info("users")')) {
                    return {
                        all: () => [
                            { name: 'username', dflt_value: null },
                            { name: 'auth_provider', dflt_value: "'local'" },
                        ],
                    };
                }
                return { get: () => sql.includes('"auth_provider"') ? { exists: 1 } : undefined };
            },
            close: jest.fn(),
        };
        class FakeDatabase {
            constructor() {
                return source;
            }
        }

        try {
            expect(() => assertSqliteDataMigratable('sqlite.db', FakeDatabase))
                .toThrow(expect.objectContaining({ code: 'database_migration_unsupported_sqlite_data' }));
        } finally {
            if (previousMode === undefined) delete process.env.SQLITE_AUTH_DB_MODE;
            else process.env.SQLITE_AUTH_DB_MODE = previousMode;
        }
    });

    it('copies a working SQLite snapshot including WAL sidecars into console data', () => {
        const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'bd-db-migration-'));
        const source = path.join(dir, 'db_v2.sqlite3');
        let snapshot;
        try {
            fs.writeFileSync(source, 'sqlite-main');
            fs.writeFileSync(`${source}-wal`, 'sqlite-wal');

            snapshot = createWorkingSnapshot(source);

            const relativeSnapshotPath = path.relative(
                path.resolve(config.dataDir),
                path.resolve(snapshot.path),
            );
            expect(relativeSnapshotPath.startsWith('..')).toBe(false);
            expect(fs.readFileSync(snapshot.path, 'utf8')).toBe('sqlite-main');
            expect(fs.readFileSync(`${snapshot.path}-wal`, 'utf8')).toBe('sqlite-wal');
            snapshot.cleanup();
            expect(fs.existsSync(snapshot.path)).toBe(false);
        } finally {
            if (snapshot) snapshot.cleanup();
            fs.rmSync(dir, { recursive: true, force: true });
        }
    });

    it('rejects an already populated migration target when checked directly', async () => {
        const pool = {
            query: jest.fn(async (sql) => sql.includes('EXISTS')
                ? { rows: [{ has_rows: true }] }
                : { rows: [{ table_name: 'peers' }] }),
        };
        await expect(assertMigrationTargetEmpty(pool))
            .rejects.toMatchObject({ code: 'database_migration_target_not_empty' });
    });
});
