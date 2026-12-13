'use strict';

const fs = require('fs');
const path = require('path');
const crypto = require('crypto');
const { execFile } = require('child_process');
const { promisify } = require('util');
const config = require('../config/config');
const { invokePrivilegedUpdate, getBrokerVersion, canUsePrivilegedUpdate } = require('../lib/privilegedUpdateHelper');

const execFileAsync = promisify(execFile);
const MIGRATION_TIMEOUT_MS = 15 * 60 * 1000;
const SQLITE_MIGRATED_COLUMNS = {
    peers: [
        'id', 'uuid', 'pk', 'ip', 'user', 'hostname', 'os', 'version', 'status',
        'nat_type', 'last_online', 'created_at', 'disabled', 'banned', 'ban_reason',
        'banned_at', 'soft_deleted', 'deleted_at', 'note', 'tags', 'heartbeat_seq',
    ],
    server_config: ['key', 'value'],
    id_change_history: ['id', 'old_id', 'new_id', 'changed_at', 'reason'],
    users: [
        'id', 'username', 'password_hash', 'role', 'totp_secret', 'totp_enabled',
        'created_at', 'last_login',
    ],
    api_keys: ['id', 'key_hash', 'key_prefix', 'name', 'role', 'created_at', 'expires_at', 'last_used'],
};
const SQLITE_TABLES = Object.keys(SQLITE_MIGRATED_COLUMNS);
const EPHEMERAL_SQLITE_TABLES = new Set(['panel_sessions']);
const SSL_MODES = new Set(['disable', 'allow', 'prefer', 'require', 'verify-ca', 'verify-full']);
const MIGRATION_LOCK_PATH = path.join(config.dataDir, '.database-migration.lock');
let migrationInProgress = false;

function migrationError(code, statusCode = 400) {
    const err = new Error(code);
    err.code = code;
    err.statusCode = statusCode;
    return err;
}

function decodeUrlPart(value) {
    try {
        return decodeURIComponent(value || '');
    } catch (_) {
        throw migrationError('database_migration_invalid_connection');
    }
}

function validatePostgresUrl(url, requestedSslMode) {
    const username = decodeUrlPart(url.username);
    const password = decodeUrlPart(url.password);
    const database = decodeUrlPart(url.pathname.slice(1));
    if (!['postgres:', 'postgresql:'].includes(url.protocol)
        || !url.hostname
        || !username
        || !url.pathname
        || url.pathname === '/'
        || !database
        || /[\0\r\n]/.test(username + password + database)
        || url.hash) {
        throw migrationError('database_migration_invalid_connection');
    }

    const queryKeys = [...new Set([...url.searchParams.keys()])];
    if (queryKeys.some((key) => key !== 'sslmode')
        || url.searchParams.getAll('sslmode').length > 1) {
        throw migrationError('database_migration_invalid_connection');
    }

    const sslMode = String(requestedSslMode || url.searchParams.get('sslmode') || 'require').toLowerCase();
    if (!SSL_MODES.has(sslMode)) {
        throw migrationError('database_migration_invalid_connection');
    }
    url.searchParams.set('sslmode', sslMode);

    const migrationUrl = new URL(url.toString());
    migrationUrl.password = '';

    return {
        connectionString: url.toString(),
        migrationString: migrationUrl.toString(),
        password,
    };
}

/**
 * Validate and normalize a PostgreSQL DSN or the individual wizard fields.
 * The password is kept separately so it never needs to appear in the
 * migration process command line.
 */
function buildPostgresDsn(input = {}) {
    if (!input || typeof input !== 'object' || Array.isArray(input)) {
        throw migrationError('database_migration_invalid_connection');
    }

    if (typeof input.databaseUrl === 'string' && input.databaseUrl.trim()) {
        const raw = input.databaseUrl.trim();
        if (raw.length > 2048 || /[\0\r\n]/.test(raw)) {
            throw migrationError('database_migration_invalid_connection');
        }
        let url;
        try {
            url = new URL(raw);
        } catch (_) {
            throw migrationError('database_migration_invalid_connection');
        }
        return validatePostgresUrl(url, input.sslmode);
    }

    const host = String(input.host || '').trim();
    const user = String(input.user || '').trim();
    const database = String(input.database || '').trim();
    const password = String(input.password == null ? '' : input.password);
    const portText = String(input.port == null || input.port === '' ? '5432' : input.port).trim();
    const port = Number(portText);
    const sslmode = String(input.sslmode || 'require').toLowerCase();
    if (!host || !user || !database
        || /[\0\r\n/]/.test(host)
        || /[\0\r\n]/.test(user + database + password)
        || !/^\d{1,5}$/.test(portText)
        || !Number.isInteger(port) || port < 1 || port > 65535
        || !SSL_MODES.has(sslmode)) {
        throw migrationError('database_migration_invalid_connection');
    }

    try {
        const url = new URL('postgresql://localhost');
        url.username = encodeURIComponent(user);
        url.password = encodeURIComponent(password);
        url.hostname = host.includes(':') && !host.startsWith('[') ? `[${host}]` : host;
        url.port = String(port);
        url.pathname = `/${encodeURIComponent(database)}`;
        url.searchParams.set('sslmode', sslmode);
        return validatePostgresUrl(url, sslmode);
    } catch (err) {
        if (err && err.code === 'database_migration_invalid_connection') throw err;
        throw migrationError('database_migration_invalid_connection');
    }
}

async function assertMigrationTargetEmpty(pool) {
    for (const table of SQLITE_TABLES) {
        const { rows } = await pool.query('SELECT to_regclass($1) AS table_name', [`public.${table}`]);
        if (!rows[0]?.table_name) continue;

        const rowResult = await pool.query(
            `SELECT EXISTS(SELECT 1 FROM public."${table}" LIMIT 1) AS has_rows`,
        );
        if (rowResult.rows[0]?.has_rows === true) {
            throw migrationError('database_migration_target_not_empty', 409);
        }
    }
}

async function preflightPostgres(input, PoolClass) {
    const dsn = buildPostgresDsn(input);
    let Pool = PoolClass;
    if (!Pool) {
        try {
            Pool = require('pg').Pool;
        } catch (_) {
            throw migrationError('database_migration_unavailable', 503);
        }
    }

    let pool;
    try {
        pool = new Pool({
            connectionString: dsn.connectionString,
            connectionTimeoutMillis: 10_000,
            idleTimeoutMillis: 1_000,
            max: 1,
        });
    } catch (_) {
        throw migrationError('database_migration_preflight_failed', 400);
    }
    try {
        await pool.query('SELECT 1');
        await assertMigrationTargetEmpty(pool);
    } catch (err) {
        if (err && err.code === 'database_migration_target_not_empty') throw err;
        throw migrationError('database_migration_preflight_failed', 400);
    } finally {
        try { await pool.end(); } catch (_) { /* preflight is already complete */ }
    }
    return dsn;
}

function resolveSourceDatabase() {
    const configuredPath = String(config.dbPath || '').trim();
    if (!configuredPath) throw migrationError('database_migration_unavailable', 503);

    let sourcePath;
    try {
        sourcePath = fs.realpathSync(configuredPath);
        if (!fs.statSync(sourcePath).isFile()) throw new Error('not a file');
    } catch (_) {
        throw migrationError('database_migration_unavailable', 503);
    }
    return sourcePath;
}

function parseSqliteDefault(value) {
    if (value == null) return { known: true, value: null };
    let raw = String(value).trim();
    while (raw.startsWith('(') && raw.endsWith(')')) raw = raw.slice(1, -1).trim();
    if (/^null$/i.test(raw)) return { known: true, value: null };
    if (/^true$/i.test(raw)) return { known: true, value: '1' };
    if (/^false$/i.test(raw)) return { known: true, value: '0' };
    if (/^'(?:[^']|'')*'$/.test(raw)) {
        return { known: true, value: raw.slice(1, -1).replace(/''/g, "'") };
    }
    if (/^"(?:[^"]|"")*"$/.test(raw)) {
        return { known: true, value: raw.slice(1, -1).replace(/""/g, '"') };
    }
    if (/^[+-]?\d+(?:\.\d+)?$/.test(raw)) return { known: true, value: raw };
    return { known: false, value: null };
}

function assertSupportedTableColumns(source, table) {
    const allowed = new Set(SQLITE_MIGRATED_COLUMNS[table] || []);
    const safeTable = String(table).replace(/"/g, '""');
    const columns = source.prepare(`PRAGMA table_info("${safeTable}")`).all();
    for (const column of columns) {
        if (allowed.has(column.name)) continue;
        const safeColumn = String(column.name).replace(/"/g, '""');
        const defaultValue = parseSqliteDefault(column.dflt_value);
        const condition = !defaultValue.known || defaultValue.value === null
            ? `"${safeColumn}" IS NOT NULL`
            : `"${safeColumn}" IS NOT NULL AND CAST("${safeColumn}" AS TEXT) <> ?`;
        const params = defaultValue.known && defaultValue.value !== null
            ? [defaultValue.value]
            : [];
        if (source.prepare(`SELECT 1 FROM "${safeTable}" WHERE ${condition} LIMIT 1`).get(...params)) {
            throw migrationError('database_migration_unsupported_sqlite_data', 409);
        }
    }
}

function assertSqliteDataMigratable(sourcePath, DatabaseClass) {
    let Database = DatabaseClass;
    if (!Database) {
        try {
            Database = require('better-sqlite3');
        } catch (_) {
            throw migrationError('database_migration_unavailable', 503);
        }
    }

    let source;
    let legacyAuth;
    try {
        source = new Database(sourcePath, { readonly: true, fileMustExist: true });
        const authMode = String(process.env.SQLITE_AUTH_DB_MODE || '').toLowerCase();
        let authConsolidated = authMode === 'consolidated';
        if (authMode !== 'legacy' && !authConsolidated) {
            const markerTable = source.prepare(
                "SELECT 1 FROM sqlite_master WHERE type = 'table' AND name = 'betterdesk_migrations'",
            ).get();
            if (markerTable) {
                authConsolidated = !!source.prepare(
                    "SELECT 1 FROM betterdesk_migrations WHERE name = ? AND status = 'complete'",
                ).get('sqlite_auth_consolidation_v1');
            }
        }

        const tables = source.prepare(
            "SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%'",
        ).all();
        for (const { name } of tables) {
            if (SQLITE_TABLES.includes(name)) {
                assertSupportedTableColumns(source, name);
                continue;
            }
            if (EPHEMERAL_SQLITE_TABLES.has(name)) continue;
            if (name === 'betterdesk_migrations' && authConsolidated) continue;
            const safeName = String(name).replace(/"/g, '""');
            if (source.prepare(`SELECT 1 FROM "${safeName}" LIMIT 1`).get()) {
                throw migrationError('database_migration_unsupported_sqlite_data', 409);
            }
        }

        const legacyAuthPath = String(config.authDbPath || '').trim();
        if (!authConsolidated && legacyAuthPath && fs.existsSync(legacyAuthPath)) {
            const resolvedAuthPath = fs.realpathSync(legacyAuthPath);
            if (resolvedAuthPath !== sourcePath) {
                legacyAuth = new Database(resolvedAuthPath, { readonly: true, fileMustExist: true });
                const authTables = legacyAuth.prepare(
                    "SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%'",
                ).all();
                for (const { name } of authTables) {
                    if (EPHEMERAL_SQLITE_TABLES.has(name)) continue;
                    const safeName = String(name).replace(/"/g, '""');
                    if (legacyAuth.prepare(`SELECT 1 FROM "${safeName}" LIMIT 1`).get()) {
                        throw migrationError('database_migration_unsupported_sqlite_data', 409);
                    }
                }
            }
        }
    } catch (err) {
        if (err && err.code === 'database_migration_unsupported_sqlite_data') throw err;
        throw migrationError('database_migration_failed', 500);
    } finally {
        try { source?.close(); } catch (_) { /* preflight is complete */ }
        try { legacyAuth?.close(); } catch (_) { /* preflight is complete */ }
    }
}

function resolveMigrationCommand() {
    const repoRoot = path.resolve(__dirname, '..', '..');
    const serverRoots = [
        path.join(repoRoot, 'betterdesk-server'),
        path.join(config.rustdeskDir || '', 'betterdesk-server'),
        config.rustdeskDir || '',
    ].filter(Boolean);
    const platform = process.platform === 'win32' ? 'windows' : process.platform;
    const arch = process.arch === 'x64' ? 'amd64' : process.arch;
    const binaryNames = process.platform === 'win32'
        ? [`migrate-${platform}-${arch}.exe`, 'migrate.exe']
        : [`migrate-${platform}-${arch}`, 'migrate'];
    const binaryCandidates = [
        ...serverRoots.flatMap((root) => binaryNames.map((name) => path.join(root, 'tools', 'migrate', name))),
        ...binaryNames.map((name) => path.join(repoRoot, 'tools', 'migrate', name)),
        ...(config.rustdeskDir
            ? binaryNames.map((name) => path.join(config.rustdeskDir, name))
            : []),
        '/usr/local/bin/betterdesk-migrate',
    ];

    for (const candidate of binaryCandidates) {
        try {
            if (!fs.statSync(candidate).isFile()) continue;
            if (process.platform !== 'win32') fs.accessSync(candidate, fs.constants.X_OK);
            return { command: candidate, argsPrefix: [], cwd: path.dirname(candidate) };
        } catch (_) { /* continue to the next supported location */ }
    }

    const sourceRoot = serverRoots.find((root) =>
        fs.existsSync(path.join(root, 'tools', 'migrate', 'main.go'))
        && fs.existsSync(path.join(root, 'go.mod')));
    if (sourceRoot) {
        try {
            const go = process.platform === 'win32' ? 'go.exe' : 'go';
            const probe = require('child_process').spawnSync(go, ['version'], {
                encoding: 'utf8',
                stdio: 'ignore',
                timeout: 5000,
                windowsHide: true,
            });
            if (probe.status === 0) {
                return { command: go, argsPrefix: ['run', './tools/migrate'], cwd: sourceRoot };
            }
        } catch (_) { /* Go is optional; report an unavailable migration tool below. */ }
    }

    throw migrationError('database_migration_unavailable', 503);
}

async function runMigration(commandInfo, sourcePath, dsn) {
    const args = [
        ...commandInfo.argsPrefix,
        '-mode', 'sqlite2pg',
        '-src', sourcePath,
        '-dst', dsn.migrationString,
    ];
    const env = { ...process.env, PGPASSWORD: dsn.password };
    try {
        await execFileAsync(commandInfo.command, args, {
            cwd: commandInfo.cwd,
            env,
            timeout: MIGRATION_TIMEOUT_MS,
            maxBuffer: 2 * 1024 * 1024,
            windowsHide: true,
        });
    } catch (_) {
        // Never return captured process output: a driver or tool could echo
        // connection details into stderr.
        console.warn('[Database migration] Migration failed; the target database may contain partial data.');
        throw migrationError('database_migration_failed', 500);
    } finally {
        delete env.PGPASSWORD;
    }
}

function createWorkingSnapshot(sourcePath) {
    let workingDir;
    try {
        fs.mkdirSync(config.dataDir, { recursive: true });
        workingDir = fs.mkdtempSync(path.join(config.dataDir, '.sqlite2pg-'));
        const workingPath = path.join(workingDir, path.basename(sourcePath));
        for (const suffix of ['', '-wal', '-shm', '-journal']) {
            const source = `${sourcePath}${suffix}`;
            if (!fs.existsSync(source)) continue;
            const destination = `${workingPath}${suffix}`;
            fs.copyFileSync(source, destination, fs.constants.COPYFILE_EXCL);
            try { fs.chmodSync(destination, 0o600); } catch (_) { /* best effort on Windows */ }
        }
        return {
            path: workingPath,
            cleanup: () => fs.rmSync(workingDir, { recursive: true, force: true }),
        };
    } catch (_) {
        if (workingDir) {
            try { fs.rmSync(workingDir, { recursive: true, force: true }); } catch (_cleanupError) { /* best effort */ }
        }
        throw migrationError('database_migration_backup_failed', 500);
    }
}

function createMigrationBackup(sourcePath) {
    const envPath = path.resolve(__dirname, '..', '.env');
    try {
        return invokePrivilegedUpdate({
            action: 'backup-sqlite-database',
            envPath,
            source: sourcePath,
        });
    } catch (_) {
        throw migrationError('database_migration_backup_failed', 500);
    }
}

function acquireMigrationLock() {
    try {
        fs.mkdirSync(config.dataDir, { recursive: true });
        const fd = fs.openSync(MIGRATION_LOCK_PATH, 'wx', 0o600);
        fs.writeFileSync(fd, `${new Date().toISOString()}\n`);
        return () => {
            try { fs.closeSync(fd); } catch (_) { /* already closed */ }
            try { fs.unlinkSync(MIGRATION_LOCK_PATH); } catch (_) { /* best effort */ }
        };
    } catch (err) {
        if (err && err.code === 'EEXIST') {
            throw migrationError('database_migration_in_progress', 409);
        }
        throw migrationError('database_migration_unavailable', 503);
    }
}

function assertMigrationSupported() {
    if (process.platform !== 'linux'
        || fs.existsSync('/.dockerenv')
        || process.env.DOCKER === 'true') {
        throw migrationError('database_migration_unavailable', 503);
    }
    const broker = getBrokerVersion();
    if (!broker.available || broker.stale || !canUsePrivilegedUpdate()) {
        throw migrationError('database_migration_broker_update_required', 503);
    }
}

function writeMigrationEnv(databaseUrl, { sourcePath, databaseBackupPath }) {
    const envPath = path.resolve(__dirname, '..', '.env');
    try {
        const envContent = fs.readFileSync(envPath, 'utf8');
        const envMap = require('../lib/envMerge').parseEnvLines(envContent).map;
        const trustSecret = String(envMap.get('PANEL_TRUST_SECRET') || '').trim();
        if (trustSecret.length < 32) throw new Error('Migration signing key is unavailable');
        const issuedAt = Date.now();
        const signed = [
            envPath,
            sourcePath,
            databaseBackupPath,
            databaseUrl,
            String(issuedAt),
        ].join('\n');
        const signature = crypto.createHmac('sha256', trustSecret).update(signed).digest('hex');
        const result = invokePrivilegedUpdate({
            action: 'migrate-database-to-postgres',
            path: envPath,
            source: sourcePath,
            databaseBackupPath,
            databaseUrl,
            issuedAt,
            signature,
        });
        return { path: envPath, backupPath: result.backupPath };
    } catch (_) {
        throw migrationError('database_migration_env_write_failed', 500);
    }
}

function restoreMigrationEnv(envChange) {
    invokePrivilegedUpdate({
        action: 'restore_env',
        path: envChange.path,
        backupPath: envChange.backupPath,
    });
}

function serviceName(base) {
    return base;
}

async function startDatabaseMigration(payload, { getDatabaseStatus } = {}) {
    if (migrationInProgress) throw migrationError('database_migration_in_progress', 409);
    migrationInProgress = true;
    let releaseLock = null;
    let serverStopped = false;
    let serverStopAttempted = false;
    let holdMigrationFlagForConsoleRestart = false;
    let envChange = null;
    const updateService = require('./updateService');

    try {
        releaseLock = acquireMigrationLock();
        assertMigrationSupported();

        if (typeof getDatabaseStatus !== 'function') {
            throw migrationError('database_migration_unavailable', 503);
        }
        const statusResult = await getDatabaseStatus();
        const status = statusResult && statusResult.data;
        if (!statusResult?.success || status?.engine !== 'sqlite' || status?.migrationAvailable !== true) {
            throw migrationError('database_migration_unavailable', 409);
        }

        const dsn = await preflightPostgres(payload);
        const sourcePath = resolveSourceDatabase();
        const commandInfo = resolveMigrationCommand();

        serverStopAttempted = true;
        const stopped = updateService.stopService(serviceName('betterdesk-server'));
        if (!stopped || stopped.success !== true) {
            throw migrationError('database_migration_unavailable', 503);
        }
        serverStopped = true;

        assertSqliteDataMigratable(sourcePath);
        const databaseBackup = createMigrationBackup(sourcePath);
        const workingSnapshot = createWorkingSnapshot(sourcePath);
        try {
            await runMigration(commandInfo, workingSnapshot.path, dsn);
        } finally {
            workingSnapshot.cleanup();
        }
        envChange = writeMigrationEnv(
            dsn.connectionString,
            {
                sourcePath,
                databaseBackupPath: typeof databaseBackup === 'string'
                    ? databaseBackup
                    : databaseBackup.backupPath,
            },
        );

        const restarted = updateService.restartService(serviceName('betterdesk-server'));
        if (!restarted || restarted.success !== true) {
            throw migrationError('database_migration_failed', 500);
        }
        serverStopped = false;

        const consoleRestartTimer = setTimeout(() => {
            const result = updateService.restartService(serviceName('betterdesk-console'));
            if (!result || result.success !== true) {
                // This message deliberately excludes connection details.
                try {
                    restoreMigrationEnv(envChange);
                    const rolledBack = updateService.restartService(serviceName('betterdesk-server'));
                    if (rolledBack && rolledBack.success === true) {
                        console.error('[Database migration] Console restart failed; the database switch was rolled back.');
                    } else {
                        console.error('[Database migration] Console restart failed; manual database service recovery is required.');
                    }
                } catch (_) {
                    console.error('[Database migration] Console restart failed; manual database service recovery is required.');
                }
                migrationInProgress = false;
            }
        }, 1500);
        consoleRestartTimer.unref?.();
        holdMigrationFlagForConsoleRestart = true;

        return { backupCreated: true, consoleRestartScheduled: true };
    } catch (err) {
        if (envChange) {
            try {
                restoreMigrationEnv(envChange);
            } catch (_) {
                throw migrationError('database_migration_rollback_failed', 500);
            }
        }
        if (serverStopped || serverStopAttempted || envChange) {
            const restarted = updateService.restartService(serviceName('betterdesk-server'));
            if (!restarted || restarted.success !== true) {
                throw migrationError('database_migration_restart_failed', 500);
            }
        }
        if (err && err.code && err.code.startsWith('database_migration_')) throw err;
        throw migrationError('database_migration_failed', 500);
    } finally {
        if (releaseLock) releaseLock();
        if (!holdMigrationFlagForConsoleRestart) migrationInProgress = false;
    }
}

function isMigrationInProgress() {
    return migrationInProgress;
}

module.exports = {
    assertMigrationTargetEmpty,
    assertSqliteDataMigratable,
    buildPostgresDsn,
    createWorkingSnapshot,
    isMigrationInProgress,
    preflightPostgres,
    resolveMigrationCommand,
    startDatabaseMigration,
};
