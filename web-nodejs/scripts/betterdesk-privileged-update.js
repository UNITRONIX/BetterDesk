#!/usr/bin/env node
'use strict';

/**
 * Root-owned Linux update broker.
 *
 * This file is copied to /usr/local/libexec/betterdesk by the root installer.
 * The panel must never execute a JavaScript file from its writable application
 * directory as root. Only the fixed, argument-validated service operations
 * below are exposed through sudo.
 */

const fs = require('fs');
const path = require('path');
const crypto = require('crypto');
const { execFileSync } = require('child_process');

const ALLOWED_SERVICES = new Set(['betterdesk-console', 'betterdesk-server']);
const STOPPABLE_SERVICES = new Set(['betterdesk-server']);
const SYSTEMCTL_PATHS = ['/usr/bin/systemctl', '/bin/systemctl'];
const MAX_PAYLOAD_BYTES = 16 * 1024;

/**
 * Go server binary deploy (gated).
 *
 * The panel never executes repository code as root, so the only way it can
 * replace a binary in a root-owned directory is through this fixed broker.
 * That would normally be a privilege boundary: on the default layout the Go
 * server runs as root, so letting a panel session rewrite its executable means
 * rewriting root's next command line.
 *
 * The deploy action is therefore allowed only when the Go server unit does NOT
 * run as root and runs as the same account that invoked the broker. In that
 * layout the service account can already execute arbitrary code (it is the
 * Node.js console account), so replacing the server binary adds no privilege.
 * Every other layout fails closed and keeps the documented manual root step.
 */
const SERVER_SERVICE_UNIT = 'betterdesk-server';
const SERVER_BINARY_NAME = 'betterdesk-server';
const MIN_SERVER_BINARY_BYTES = 512 * 1024;

/** Connection-mode drop-in written by write_connection_env (panel Settings). */
const CONNECTION_DROPIN_DIR = '/etc/systemd/system/betterdesk-server.service.d';
const CONNECTION_DROPIN_PATH = path.join(CONNECTION_DROPIN_DIR, '50-betterdesk-connection.conf');

/**
 * Fixed private environment for the Go server's panel-trust bridge.
 * The secret never goes into a world-readable systemd unit or drop-in; the
 * drop-in only references this 0640 root:<service-group> file.
 */
const PANEL_TRUST_ENV_DIR = '/etc/betterdesk';
const PANEL_TRUST_ENV_PATH = path.join(PANEL_TRUST_ENV_DIR, 'panel-trust.env');
const PANEL_TRUST_DROPIN_DIR = CONNECTION_DROPIN_DIR;
const PANEL_TRUST_DROPIN_PATH = path.join(PANEL_TRUST_DROPIN_DIR, '60-betterdesk-panel-trust.conf');

const CONNECTION_ENV_KEYS = new Set([
    'P2P_FIRST',
    'ALWAYS_USE_RELAY',
    'P2P_FALLBACK_MS',
    'SAME_NAT_RELAY',
    'ALLOW_SHARED_NAT_INITIATOR',
    'LOGGED_IN_ONLY_INITIATOR',
    'OPERATOR_ONLY_OUTBOUND',
]);
const MANAGEMENT_MANIFEST_PATH = path.join(__dirname, 'management-capabilities.json');
const ENV_KEY_RE = /^[A-Z][A-Z0-9_]*$/;
const SECRET_KEY_RE = /(PASSWORD|PASS|SECRET|TOKEN|API_KEY|PRIVATE_KEY|DATABASE_URL|DB_URL)/i;
const BOOLEAN_VALUES = new Set(['true', 'false', '1', '0', 'yes', 'no', 'on', 'off', 'y', 'n']);
const PORT_KEYS = new Set(['PORT', 'HTTPS_PORT', 'SMTP_PORT', 'API_PORT', 'GO_API_PORT', 'CLIENT_API_PORT', 'CHAT_PORT']);
const PATH_KEYS = new Set([
    'RUSTDESK_DIR', 'KEYS_PATH', 'PUB_KEY_PATH', 'API_KEY_PATH', 'DB_PATH',
    'DATA_DIR', 'SSL_CERT_PATH', 'SSL_KEY_PATH', 'SSL_CA_PATH',
]);
const MANAGED_ENV_PATHS = new Set([
    '/opt/BetterDeskConsole/.env',
    '/opt/betterdesk/.env',
    '/var/lib/betterdesk/.env',
]);
const DEFAULT_SQLITE_DATABASE_PATHS = [
    '/opt/betterdesk/db_v2.sqlite3',
    '/opt/rustdesk/db_v2.sqlite3',
    '/var/lib/betterdesk/db_v2.sqlite3',
];

function isRoot() {
    return typeof process.getuid === 'function' && process.getuid() === 0;
}

function systemctlPath() {
    return SYSTEMCTL_PATHS.find((candidate) => fs.existsSync(candidate)) || '/usr/bin/systemctl';
}

function runSystemctl(args) {
    return execFileSync(systemctlPath(), args, {
        encoding: 'utf8',
        stdio: ['ignore', 'pipe', 'pipe'],
        timeout: 30_000,
        env: {
            PATH: '/usr/sbin:/usr/bin:/sbin:/bin',
            LANG: 'C',
        },
    });
}

function readPayload() {
    const data = fs.readFileSync(0);
    if (data.length > MAX_PAYLOAD_BYTES) {
        throw new Error('Privileged update payload is too large');
    }
    const parsed = JSON.parse(data.toString('utf8'));
    if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) {
        throw new Error('Invalid privileged update payload');
    }
    return parsed;
}

function validateConnectionEnvValue(key, value) {
    const raw = String(value == null ? '' : value).trim();
    if (!CONNECTION_ENV_KEYS.has(key)) {
        throw new Error(`Connection env key is not allowlisted: ${key}`);
    }
    if (key === 'P2P_FALLBACK_MS') {
        if (!/^\d{1,8}$/.test(raw)) {
            throw new Error('P2P_FALLBACK_MS must be an integer');
        }
        return raw;
    }
    const upper = raw.toUpperCase();
    if (upper !== 'Y' && upper !== 'N') {
        throw new Error(`${key} must be Y or N`);
    }
    return upper;
}

/**
 * Persist panel connection-mode flags as a systemd drop-in (does not rewrite
 * the main unit file, which is root-owned and may contain secrets in ExecStart).
 */
function writeConnectionEnv(vars) {
    if (!vars || typeof vars !== 'object' || Array.isArray(vars)) {
        throw new Error('write_connection_env requires a vars object');
    }
    const lines = ['[Service]'];
    for (const key of CONNECTION_ENV_KEYS) {
        if (vars[key] === undefined || vars[key] === null || vars[key] === '') continue;
        const safe = validateConnectionEnvValue(key, vars[key]);
        lines.push(`Environment=${key}=${safe}`);
    }
    if (lines.length === 1) {
        throw new Error('write_connection_env requires at least one managed var');
    }
    lines.push('');
    fs.mkdirSync(CONNECTION_DROPIN_DIR, { recursive: true, mode: 0o755 });
    const body = lines.join('\n');
    const tmp = `${CONNECTION_DROPIN_PATH}.${process.pid}.${Date.now()}.tmp`;
    fs.writeFileSync(tmp, body, { encoding: 'utf8', mode: 0o644 });
    fs.renameSync(tmp, CONNECTION_DROPIN_PATH);
    return { path: CONNECTION_DROPIN_PATH, keys: lines.length - 2 };
}

function readManagementManifest() {
    try {
        const parsed = JSON.parse(fs.readFileSync(MANAGEMENT_MANIFEST_PATH, 'utf8'));
        return parsed && Array.isArray(parsed.environmentKeys)
            ? new Set(parsed.environmentKeys)
            : new Set();
    } catch (_) {
        return new Set();
    }
}

function validateManagedEnvPath(filePath) {
    const normalized = path.resolve(String(filePath || ''));
    if (!MANAGED_ENV_PATHS.has(normalized)) {
        throw new Error('Environment path is not allowlisted');
    }
    return normalized;
}

function validateManagedEnvValue(key, value) {
    if (!ENV_KEY_RE.test(key) || !readManagementManifest().has(key)) {
        throw new Error(`Environment key is not allowlisted: ${key}`);
    }
    const raw = String(value == null ? '' : value);
    if (/[\0\r\n]/.test(raw)) throw new Error(`Invalid control character in ${key}`);
    if (PATH_KEYS.has(key)) {
        const normalized = path.resolve(raw);
        const allowedRoots = ['/opt/BetterDeskConsole', '/opt/betterdesk', '/var/lib/betterdesk', '/etc/letsencrypt'];
        if (!path.isAbsolute(raw) || !allowedRoots.some((root) =>
            normalized === root || normalized.startsWith(`${root}${path.sep}`))) {
            throw new Error(`Path is outside BetterDesk roots for ${key}`);
        }
    }
    if (PORT_KEYS.has(key)
        && (!/^\d{1,5}$/.test(raw) || Number(raw) < 1 || Number(raw) > 65535)) {
        throw new Error(`Invalid port for ${key}`);
    }
    if (key === 'DB_TYPE' && !new Set(['sqlite', 'postgres', 'postgresql']).has(raw)) {
        throw new Error(`Invalid value for ${key}`);
    }
    if (key === 'UPDATE_GITHUB_BRANCH' && !new Set(['main', 'dev']).has(raw)) {
        throw new Error(`Invalid value for ${key}`);
    }
    if (['HTTPS_ENABLED', 'HTTP_REDIRECT_HTTPS', 'TRUST_PROXY', 'API_ENABLED'].includes(key)
        && !BOOLEAN_VALUES.has(raw.toLowerCase())) {
        throw new Error(`Invalid boolean for ${key}`);
    }
    return raw;
}

function writeManagedEnv(payload) {
    const envPath = validateManagedEnvPath(payload.path);
    if (!payload.vars || typeof payload.vars !== 'object' || Array.isArray(payload.vars)) {
        throw new Error('write_env requires a vars object');
    }
    const vars = {};
    for (const [key, value] of Object.entries(payload.vars)) {
        vars[key] = validateManagedEnvValue(key, value);
    }
    if (!Object.keys(vars).length) throw new Error('write_env requires at least one key');
    const original = fs.existsSync(envPath) ? fs.readFileSync(envPath, 'utf8') : '';
    const lines = original ? original.split(/\r?\n/) : [];
    const seen = new Set();
    const output = lines.map((line) => {
        const match = line.match(/^\s*([A-Z][A-Z0-9_]*)=(.*)$/);
        if (!match || !Object.prototype.hasOwnProperty.call(vars, match[1])) return line;
        seen.add(match[1]);
        return `${match[1]}=${vars[match[1]]}`;
    });
    for (const [key, value] of Object.entries(vars)) {
        if (!seen.has(key)) output.push(`${key}=${value}`);
    }
    const backupPath = `${envPath}.bak.${Date.now()}`;
    fs.writeFileSync(backupPath, original, { mode: 0o600 });
    const tmp = `${envPath}.betterdesk.${process.pid}.tmp`;
    fs.writeFileSync(tmp, `${output.join('\n').replace(/\n+$/, '')}\n`, { mode: 0o600 });
    fs.renameSync(tmp, envPath);
    try { fs.chmodSync(envPath, 0o600); } catch (_) { /* root-owned file */ }
    return {
        path: envPath,
        backupPath,
        keys: Object.keys(vars),
        values: Object.fromEntries(Object.keys(vars).map((key) => [
            key,
            SECRET_KEY_RE.test(key) ? '********' : vars[key],
        ])),
    };
}

function validateMigrationDsn(value) {
    const raw = String(value || '');
    if (!raw || raw.length > 2048 || /[\0\r\n]/.test(raw)) {
        throw new Error('Invalid PostgreSQL connection string');
    }

    let url;
    try {
        url = new URL(raw);
    } catch (_) {
        throw new Error('Invalid PostgreSQL connection string');
    }
    if (!['postgres:', 'postgresql:'].includes(url.protocol)
        || !url.hostname
        || !url.username
        || !url.pathname
        || url.pathname === '/'
        || url.hash) {
        throw new Error('Invalid PostgreSQL connection string');
    }
    try {
        const username = decodeURIComponent(url.username);
        const password = decodeURIComponent(url.password);
        const database = decodeURIComponent(url.pathname.slice(1));
        if (/[\0\r\n]/.test(username + password + database)) {
            throw new Error('Invalid PostgreSQL connection string');
        }
    } catch (_) {
        throw new Error('Invalid PostgreSQL connection string');
    }

    const sslModes = new Set(['disable', 'allow', 'prefer', 'require', 'verify-ca', 'verify-full']);
    const queryKeys = [...new Set([...url.searchParams.keys()])];
    if (queryKeys.some((key) => key !== 'sslmode')
        || url.searchParams.getAll('sslmode').length > 1
        || (url.searchParams.has('sslmode') && !sslModes.has(url.searchParams.get('sslmode')))) {
        throw new Error('Invalid PostgreSQL connection string');
    }
    return raw;
}

function readManagedEnvValue(envPath, key) {
    if (!fs.existsSync(envPath)) return '';
    const stat = fs.lstatSync(envPath);
    if (stat.isSymbolicLink() || !stat.isFile()) {
        throw new Error('Environment file is not a regular file');
    }
    for (const line of fs.readFileSync(envPath, 'utf8').split(/\r?\n/)) {
        const match = line.match(/^\s*([A-Z][A-Z0-9_]*)=(.*)$/);
        if (match && match[1] === key) return match[2].trim();
    }
    return '';
}

function validateMigrationSourcePath(payload) {
    const envPath = validateManagedEnvPath(payload.envPath);
    const sourcePath = path.resolve(String(payload.source || ''));
    if (!path.isAbsolute(String(payload.source || ''))) {
        throw new Error('SQLite migration source must be an absolute path');
    }

    const configuredDbPath = readManagedEnvValue(envPath, 'DB_PATH');
    const dataDir = readManagedEnvValue(envPath, 'RUSTDESK_DIR')
        || readManagedEnvValue(envPath, 'KEYS_PATH')
        || readManagedEnvValue(envPath, 'RUSTDESK_PATH');
    const candidates = configuredDbPath
        ? [configuredDbPath]
        : [
            ...(dataDir ? [path.join(dataDir, 'db_v2.sqlite3')] : []),
            ...DEFAULT_SQLITE_DATABASE_PATHS,
        ];
    let sourceRealPath;
    try {
        sourceRealPath = fs.realpathSync(sourcePath);
        const stat = fs.lstatSync(sourceRealPath);
        if (!stat.isFile() || stat.isSymbolicLink()) {
            throw new Error('SQLite migration source is not a regular file');
        }
    } catch (_) {
        throw new Error('SQLite migration source is unavailable');
    }

    const isConfiguredSource = candidates.some((candidate) => {
        try {
            return fs.realpathSync(path.resolve(candidate)) === sourceRealPath;
        } catch (_) {
            return false;
        }
    });
    if (!isConfiguredSource) {
        throw new Error('SQLite migration source does not match the configured database path');
    }
    return sourceRealPath;
}

function backupSqliteDatabase(payload) {
    const sourcePath = validateMigrationSourcePath(payload);
    const serverState = readSystemctlProperty(SERVER_SERVICE_UNIT, 'ActiveState');
    if (!['inactive', 'failed'].includes(serverState)) {
        throw new Error('Stop betterdesk-server before backing up its SQLite database');
    }
    const timestamp = new Date().toISOString().replace(/[:.]/g, '-');
    const backupPath = `${sourcePath}.before-postgres-${timestamp}`;
    const copied = [];
    try {
        for (const suffix of ['', '-wal', '-shm', '-journal']) {
            const source = `${sourcePath}${suffix}`;
            if (!fs.existsSync(source)) continue;
            const stat = fs.lstatSync(source);
            if (stat.isSymbolicLink() || !stat.isFile()) {
                throw new Error('SQLite backup source is not a regular file');
            }
            const destination = `${backupPath}${suffix}`;
            fs.copyFileSync(source, destination, fs.constants.COPYFILE_EXCL);
            fs.chmodSync(destination, 0o600);
            copied.push(destination);
        }
        if (!copied.length) throw new Error('SQLite source is missing');
        return { backupPath, sourcePath };
    } catch (_) {
        for (const file of copied) {
            try { fs.unlinkSync(file); } catch (_cleanupError) { /* best effort */ }
        }
        throw new Error('SQLite database backup failed');
    }
}

/**
 * This is the only panel operation allowed to write the database credentials.
 * It always selects PostgreSQL and changes only the three Go/console DSN keys;
 * the general managed-key manifest remains secret-free.
 */
function migrateDatabaseToPostgres(payload) {
    const envPath = validateManagedEnvPath(payload.path);
    const databaseUrl = validateMigrationDsn(payload.databaseUrl);
    const sourcePath = validateMigrationSourcePath({ envPath, source: payload.source });
    const databaseBackupPath = path.resolve(String(payload.databaseBackupPath || ''));
    if (!databaseBackupPath.startsWith(`${sourcePath}.before-postgres-`)) {
        throw new Error('SQLite migration backup is not valid');
    }
    try {
        const backupStat = fs.lstatSync(databaseBackupPath);
        if (backupStat.isSymbolicLink() || !backupStat.isFile()) {
            throw new Error('SQLite migration backup is not a regular file');
        }
    } catch (_) {
        throw new Error('SQLite migration backup is unavailable');
    }
    const issuedAt = Number(payload.issuedAt);
    const signature = String(payload.signature || '');
    const trustSecret = readManagedEnvValue(envPath, 'PANEL_TRUST_SECRET');
    if (!Number.isSafeInteger(issuedAt)
        || Math.abs(Date.now() - issuedAt) > 60_000
        || !/^[a-f0-9]{64}$/i.test(signature)
        || trustSecret.length < 32) {
        throw new Error('Database migration request signature is invalid');
    }
    const signed = [
        envPath,
        sourcePath,
        databaseBackupPath,
        databaseUrl,
        String(issuedAt),
    ].join('\n');
    const expected = crypto.createHmac('sha256', trustSecret).update(signed).digest();
    const received = Buffer.from(signature, 'hex');
    if (received.length !== expected.length || !crypto.timingSafeEqual(received, expected)) {
        throw new Error('Database migration request signature is invalid');
    }
    const serverState = readSystemctlProperty(SERVER_SERVICE_UNIT, 'ActiveState');
    if (!['inactive', 'failed'].includes(serverState)) {
        throw new Error('Stop betterdesk-server before committing the database migration');
    }
    let originalStat = null;
    try {
        originalStat = fs.lstatSync(envPath);
        if (originalStat.isSymbolicLink() || !originalStat.isFile()) {
            throw new Error('Environment file is not a regular file');
        }
    } catch (err) {
        if (err && err.code !== 'ENOENT') throw err;
    }
    const vars = {
        DB_TYPE: 'postgres',
        DATABASE_URL: databaseUrl,
        DB_URL: databaseUrl,
    };
    const original = originalStat ? fs.readFileSync(envPath, 'utf8') : '';
    const lines = original ? original.split(/\r?\n/) : [];
    const seen = new Set();
    const output = lines.map((line) => {
        const match = line.match(/^\s*([A-Z][A-Z0-9_]*)=(.*)$/);
        if (!match || !Object.prototype.hasOwnProperty.call(vars, match[1])) return line;
        seen.add(match[1]);
        return `${match[1]}=${vars[match[1]]}`;
    });
    for (const [key, value] of Object.entries(vars)) {
        if (!seen.has(key)) output.push(`${key}=${value}`);
    }

    const backupPath = `${envPath}.bak.database-migration.${Date.now()}.${process.pid}`;
    fs.writeFileSync(backupPath, original, { encoding: 'utf8', mode: 0o600, flag: 'wx' });
    const tmp = `${envPath}.betterdesk-migration.${process.pid}.tmp`;
    fs.writeFileSync(tmp, `${output.join('\n').replace(/\n+$/, '')}\n`, {
        encoding: 'utf8',
        mode: 0o600,
    });
    if (originalStat && typeof process.getuid === 'function' && process.getuid() === 0) {
        fs.chownSync(tmp, originalStat.uid, originalStat.gid);
    }
    fs.renameSync(tmp, envPath);
    try { fs.chmodSync(envPath, 0o600); } catch (_) { /* root-owned file */ }
    return { path: envPath, backupPath, keys: Object.keys(vars) };
}

function restoreManagedEnv(payload) {
    const envPath = validateManagedEnvPath(payload.path);
    const backupPath = path.resolve(String(payload.backupPath || ''));
    if (!backupPath.startsWith(`${envPath}.bak.`) || !fs.existsSync(backupPath)) {
        throw new Error('Environment backup path is not allowlisted');
    }
    let originalStat = null;
    try {
        originalStat = fs.lstatSync(envPath);
        if (originalStat.isSymbolicLink() || !originalStat.isFile()) {
            throw new Error('Environment file is not a regular file');
        }
    } catch (err) {
        if (err && err.code !== 'ENOENT') throw err;
    }
    const tmp = `${envPath}.betterdesk-rollback.${process.pid}.tmp`;
    fs.copyFileSync(backupPath, tmp);
    if (originalStat && typeof process.getuid === 'function' && process.getuid() === 0) {
        fs.chownSync(tmp, originalStat.uid, originalStat.gid);
    }
    fs.renameSync(tmp, envPath);
    try { fs.chmodSync(envPath, 0o600); } catch (_) { /* root-owned file */ }
    return { path: envPath, restoredFrom: backupPath };
}

function readSystemctlProperty(unit, property) {
    const raw = runSystemctl(['show', unit, `--property=${property}`, '--value']);
    return String(raw || '').trim();
}

function resolveAccountIds(name) {
    if (!name) return null;
    const raw = String(name).trim();
    if (!raw) return null;
    if (/^\d+$/.test(raw)) return { uid: Number(raw), gid: Number(raw) };
    let uid;
    try {
        uid = String(execFileSync('id', ['-u', raw], {
            encoding: 'utf8',
            stdio: ['ignore', 'pipe', 'pipe'],
            timeout: 5000,
            env: { PATH: '/usr/sbin:/usr/bin:/sbin:/bin', LANG: 'C' },
        })).trim();
    } catch (_) {
        return null;
    }
    if (!/^\d+$/.test(uid)) return null;
    let gid = null;
    try {
        const out = String(execFileSync('id', ['-g', raw], {
            encoding: 'utf8',
            stdio: ['ignore', 'pipe', 'pipe'],
            timeout: 5000,
            env: { PATH: '/usr/sbin:/usr/bin:/sbin:/bin', LANG: 'C' },
        })).trim();
        if (/^\d+$/.test(out)) gid = Number(out);
    } catch (_) { /* deploy checks only need the uid */ }
    return { uid: Number(uid), gid };
}

function validatePanelTrustEnvValue(key, value) {
    const raw = String(value == null ? '' : value).trim();
    if (!raw || raw.length > 4096 || /[\0-\x1f\x7f"'\\]/.test(raw)) {
        throw new Error(`${key} in the console environment is missing or invalid`);
    }
    return raw;
}

function buildPanelTrustEnvContent(secret, allowedHosts = '') {
    const lines = [`PANEL_TRUST_SECRET=${validatePanelTrustEnvValue('PANEL_TRUST_SECRET', secret)}`];
    if (String(allowedHosts || '').trim()) {
        lines.push(`PANEL_TRUST_ALLOWED_HOSTS=${validatePanelTrustEnvValue('PANEL_TRUST_ALLOWED_HOSTS', allowedHosts)}`);
    }
    return `${lines.join('\n')}\n`;
}

function buildPanelTrustDropinContent(envPath = PANEL_TRUST_ENV_PATH) {
    return `[Service]\nEnvironmentFile=-${envPath}\n`;
}

function writeFileIfChanged(filePath, content, mode, uid, gid) {
    let existing = null;
    try {
        const stat = fs.lstatSync(filePath);
        if (stat.isSymbolicLink() || !stat.isFile()) {
            throw new Error(`Refusing to replace non-regular file: ${filePath}`);
        }
        existing = fs.readFileSync(filePath, 'utf8');
    } catch (err) {
        if (!err || err.code !== 'ENOENT') throw err;
    }
    let changed = false;
    if (existing !== content) {
        const tmp = `${filePath}.${process.pid}.${Date.now()}.tmp`;
        fs.writeFileSync(tmp, content, { encoding: 'utf8', mode });
        try { fs.chmodSync(tmp, mode); } catch (_) { /* best effort */ }
        if (typeof process.getuid === 'function' && process.getuid() === 0) {
            try { fs.chownSync(tmp, uid, gid); } catch (_) { /* non-fatal on non-Unix */ }
        }
        fs.renameSync(tmp, filePath);
        changed = true;
    } else if (typeof process.getuid === 'function' && process.getuid() === 0) {
        try {
            const stat = fs.statSync(filePath);
            if (stat.uid !== uid || stat.gid !== gid || (stat.mode & 0o777) !== mode) {
                fs.chownSync(filePath, uid, gid);
                fs.chmodSync(filePath, mode);
            }
        } catch (_) { /* best effort */ }
    }
    return changed;
}

function resolvePanelTrustOwner(serviceUser) {
    const user = String(serviceUser || '').trim();
    if (!user || user === 'root' || user === '0') {
        return { uid: 0, gid: 0, mode: 0o600 };
    }
    const ids = resolveAccountIds(user);
    if (!ids) throw new Error(`Go server service account cannot be resolved: ${user}`);
    return { uid: 0, gid: ids.gid === null ? ids.uid : ids.gid, mode: 0o640 };
}

/**
 * Copy PANEL_TRUST_* from the allowlisted console .env into a private env file
 * loaded by a fixed betterdesk-server drop-in. The caller cannot supply secret
 * content: the broker reads it as root from the console environment file.
 */
function syncPanelTrustEnv(payload, overrides = {}) {
    const sourcePath = validateManagedEnvPath(payload && payload.path);
    const secret = readManagedEnvValue(sourcePath, 'PANEL_TRUST_SECRET');
    if (!secret) {
        throw new Error('PANEL_TRUST_SECRET is missing from the console environment');
    }
    const allowedHosts = readManagedEnvValue(sourcePath, 'PANEL_TRUST_ALLOWED_HOSTS');
    const content = buildPanelTrustEnvContent(secret, allowedHosts);

    const envDir = overrides.envDir || PANEL_TRUST_ENV_DIR;
    const envPath = overrides.envPath || PANEL_TRUST_ENV_PATH;
    const dropinDir = overrides.dropinDir || PANEL_TRUST_DROPIN_DIR;
    const dropinPath = overrides.dropinPath || PANEL_TRUST_DROPIN_PATH;
    const serviceUser = Object.prototype.hasOwnProperty.call(overrides, 'serviceUser')
        ? overrides.serviceUser
        : readSystemctlProperty(SERVER_SERVICE_UNIT, 'User');
    const owner = resolvePanelTrustOwner(serviceUser);

    fs.mkdirSync(envDir, { recursive: true, mode: 0o755 });
    const envChanged = writeFileIfChanged(envPath, content, owner.mode, owner.uid, owner.gid);

    fs.mkdirSync(dropinDir, { recursive: true, mode: 0o755 });
    const dropinContent = buildPanelTrustDropinContent(envPath);
    const dropinChanged = writeFileIfChanged(dropinPath, dropinContent, 0o644, 0, 0);
    if (dropinChanged) {
        runSystemctl(['daemon-reload']);
    }
    return {
        changed: envChanged || dropinChanged,
        needsRestart: envChanged || dropinChanged,
        path: envPath,
        dropinPath,
        keys: Object.keys(parseEnvKeys(content)),
    };
}

function parseEnvKeys(content) {
    const out = {};
    for (const line of String(content || '').split(/\r?\n/)) {
        const match = line.match(/^\s*([A-Z][A-Z0-9_]*)=/);
        if (match) out[match[1]] = true;
    }
    return out;
}

/**
 * Confirm the running Go server does not hold more privilege than the caller.
 *
 * Returns the validated deploy context or throws. Anything other than
 * "same non-root account as the broker caller" fails closed.
 */
function assertDeployPreconditions() {
    if (!isRoot()) {
        throw new Error('Privileged update broker must run as root');
    }
    const requestedUser = String(process.env.SUDO_UID || '').trim();
    if (!/^\d+$/.test(requestedUser)) {
        throw new Error('Server binary deploy requires a sudo invocation from the console account');
    }
    const callerUid = Number(requestedUser);
    if (callerUid === 0) {
        throw new Error('Server binary deploy must be requested by the console service account');
    }

    const serviceUser = readSystemctlProperty(SERVER_SERVICE_UNIT, 'User');
    if (!serviceUser) {
        throw new Error(
            'Go server unit has no User= directive — it runs as root, so the panel must not deploy its binary. '
            + 'Run the release deploy helper once as root instead.',
        );
    }
    const serviceIds = resolveAccountIds(serviceUser);
    if (!serviceIds) {
        throw new Error(`Go server service account cannot be resolved: ${serviceUser}`);
    }
    if (serviceIds.uid === 0) {
        throw new Error(
            'Go server runs as root, so the panel must not deploy its binary. '
            + 'Run the release deploy helper once as root instead.',
        );
    }
    if (serviceIds.uid !== callerUid) {
        throw new Error(
            'Go server runs as a different account than the console; '
            + 'the panel must not deploy its binary. Run the release deploy helper once as root instead.',
        );
    }

    const execStart = readSystemctlProperty(SERVER_SERVICE_UNIT, 'ExecStart');
    const match = /\bpath=([^ ;]+)/.exec(execStart);
    const targetPath = match ? path.resolve(match[1]) : null;
    if (!targetPath) {
        throw new Error('Go server ExecStart path could not be resolved');
    }
    if (path.basename(targetPath) !== SERVER_BINARY_NAME) {
        throw new Error(`Go server ExecStart does not point at ${SERVER_BINARY_NAME}`);
    }
    if (!path.isAbsolute(targetPath)) {
        throw new Error('Go server binary path must be absolute');
    }
    // A symlinked ExecStart would let the deploy write outside the service path.
    // The rename below replaces the link itself, not its destination, so refuse
    // anything that is already a link (or a directory) instead of guessing.
    try {
        const targetStat = fs.lstatSync(targetPath);
        if (targetStat.isSymbolicLink()) {
            throw new Error(
                `Go server binary path is a symbolic link (${fs.readlinkSync(targetPath)}); `
                + 'replace it with a regular root-owned file before using the panel deploy.',
            );
        }
        if (!targetStat.isFile()) {
            throw new Error('Go server binary path is not a regular file');
        }
    } catch (err) {
        if (err && err.code !== 'ENOENT') throw err;
    }
    return { targetPath, uid: callerUid, serviceUser };
}

/**
 * Report whether the gated deploy is available without touching the binary.
 * @returns {{ allowed: boolean, reason?: string, targetPath?: string }}
 */
function inspectDeployCapability() {
    try {
        const context = assertDeployPreconditions();
        return { allowed: true, targetPath: context.targetPath };
    } catch (err) {
        return { allowed: false, reason: err.message || String(err) };
    }
}

function deployServerBinary(payload) {
    const { targetPath } = assertDeployPreconditions();

    const sourcePath = path.resolve(String(payload.source || ''));
    if (!path.isAbsolute(String(payload.source || ''))) {
        throw new Error('Server binary source must be an absolute path');
    }
    if (!fs.existsSync(sourcePath)) {
        throw new Error('Compiled server binary not found');
    }
    const sourceReal = fs.realpathSync(sourcePath);
    if (!fs.statSync(sourceReal).isFile()) {
        throw new Error('Compiled server binary is not a regular file');
    }
    if (fs.statSync(sourceReal).size < MIN_SERVER_BINARY_BYTES) {
        throw new Error('Compiled server binary is unexpectedly small');
    }
    if (path.basename(sourceReal) !== SERVER_BINARY_NAME) {
        throw new Error(`Compiled source must be named ${SERVER_BINARY_NAME}`);
    }

    const targetDir = path.dirname(targetPath);
    const stamp = Date.now();
    let backupPath = null;
    if (fs.existsSync(targetPath)) {
        backupPath = `${targetPath}.bak.${stamp}`;
        try {
            fs.copyFileSync(targetPath, backupPath);
        } catch (err) {
            throw new Error(`Backup failed: ${err.message}`);
        }
    }

    const stagingPath = path.join(targetDir, `.${SERVER_BINARY_NAME}.new.${process.pid}.${stamp}`);
    try {
        fs.copyFileSync(sourceReal, stagingPath);
        fs.chmodSync(stagingPath, 0o755);
        // The service binary stays root-owned (audit C3): the service only needs
        // read+execute, and a console-owned executable would run as root if the
        // unit is ever switched back to User=root.
        try { fs.chownSync(stagingPath, 0, 0); } catch (_) { /* non-fatal */ }
        fs.renameSync(stagingPath, targetPath);
        fs.chmodSync(targetPath, 0o755);
        try { fs.chownSync(targetPath, 0, 0); } catch (_) { /* non-fatal */ }
    } catch (err) {
        try { if (fs.existsSync(stagingPath)) fs.unlinkSync(stagingPath); } catch (_) { /* ok */ }
        throw new Error(`Deploy failed: ${err.message}`);
    }

    return { targetPath, backupPath, sourceReal };
}

/**
 * Broker protocol version.
 *
 * The panel compares this against `BROKER_PROTOCOL_VERSION` in
 * `web-nodejs/lib/privilegedUpdateHelper.js`. Bumping it makes a stale broker
 * (for example one still installed from an older release, before secrets were
 * removed from the managed-key manifest) fail closed instead of silently
 * accepting actions the panel no longer trusts.
 *
 * 3 — adds the gated `deploy_server_binary` action.
 * 4 — adds the one-purpose database migration and allowlisted stop actions.
 * 5 — adds a validated root-owned SQLite backup operation.
 * 6 — adds panel-trust bridge synchronization for the Go service environment.
 */
const BROKER_VERSION = 6;

function handle(payload) {
    if (!isRoot()) {
        throw new Error('Privileged update broker must run as root');
    }

    switch (payload.action) {
        case 'check':
            return { success: true, action: 'check', version: BROKER_VERSION };
        case 'daemon_reload':
            runSystemctl(['daemon-reload']);
            return { success: true, action: payload.action, version: BROKER_VERSION };
        case 'restart':
            if (!ALLOWED_SERVICES.has(payload.service)) {
                throw new Error('Service is not allowlisted');
            }
            runSystemctl(['restart', payload.service]);
            return { success: true, action: payload.action, service: payload.service, version: BROKER_VERSION };
        case 'stop':
            if (!STOPPABLE_SERVICES.has(payload.service)) {
                throw new Error('Service is not allowlisted for stop');
            }
            runSystemctl(['stop', payload.service]);
            return { success: true, action: payload.action, service: payload.service, version: BROKER_VERSION };
        case 'write_connection_env': {
            const written = writeConnectionEnv(payload.vars);
            return { success: true, action: payload.action, version: BROKER_VERSION, ...written };
        }
        case 'migrate-database-to-postgres': {
            const written = migrateDatabaseToPostgres(payload);
            return { success: true, action: payload.action, version: BROKER_VERSION, ...written };
        }
        case 'backup-sqlite-database': {
            const backup = backupSqliteDatabase(payload);
            return { success: true, action: payload.action, version: BROKER_VERSION, ...backup };
        }
        case 'sync_panel_trust_env': {
            const synced = syncPanelTrustEnv(payload);
            return { success: true, action: payload.action, version: BROKER_VERSION, ...synced };
        }
        case 'write_env': {
            const written = writeManagedEnv(payload);
            return { success: true, action: payload.action, version: BROKER_VERSION, ...written };
        }
        case 'restore_env': {
            const restored = restoreManagedEnv(payload);
            return { success: true, action: payload.action, version: BROKER_VERSION, ...restored };
        }
        case 'deploy_server_binary': {
            const deployed = deployServerBinary(payload);
            return { success: true, action: payload.action, version: BROKER_VERSION, ...deployed };
        }
        case 'deploy_server_binary_check':
            return { success: true, action: payload.action, version: BROKER_VERSION, ...inspectDeployCapability() };
        default:
            throw new Error('Privileged update action is not allowlisted');
    }
}

if (require.main === module || process.env.BD_BROKER_RUN_WHEN_REQUIRED === '1') {
    try {
        if (process.argv.includes('--check')) {
            process.stdout.write(JSON.stringify(handle({ action: 'check' })));
        } else {
            process.stdout.write(JSON.stringify(handle(readPayload())));
        }
    } catch (err) {
        process.stdout.write(JSON.stringify({
            success: false,
            error: err.message || String(err),
        }));
        process.exitCode = 1;
    }
}

module.exports = {
    BROKER_VERSION,
    PANEL_TRUST_ENV_PATH,
    PANEL_TRUST_DROPIN_PATH,
    buildPanelTrustDropinContent,
    buildPanelTrustEnvContent,
    handle,
    syncPanelTrustEnv,
    validatePanelTrustEnvValue,
};
