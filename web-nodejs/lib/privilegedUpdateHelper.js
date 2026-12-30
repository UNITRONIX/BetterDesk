'use strict';

const { execFileSync } = require('child_process');

const PRIVILEGED_UPDATE_HELPER_PATH = '/usr/local/libexec/betterdesk/betterdesk-privileged-update.js';
const ALLOWED_SERVICES = new Set(['betterdesk-console', 'betterdesk-server']);

/**
 * Broker protocol version this panel expects (audit H10, 2026-11-13).
 *
 * The deployed broker is root-owned and updated independently of the panel, so
 * the panel must detect a stale copy instead of assuming it supports the same
 * actions. The panel reads `version` from a stdin `{ action: 'check' }` call
 * (the sudoers rule does not allow extra argv). Version 2 is the first one
 * that reports its version and whose managed-key manifest no longer contains
 * database/session/update secrets. Version 3 adds the gated
 * `deploy_server_binary` action. Version 4 adds the database migration
 * environment commit and allowlisted service stop operation. Version 5 adds
 * the restricted SQLite database backup operation. Version 6 adds the
 * panel-trust environment sync for the Go service.
 */
const BROKER_PROTOCOL_VERSION = 6;

function isRoot() {
    return typeof process.getuid === 'function' && process.getuid() === 0;
}

function invokePrivilegedUpdate(payload) {
    if (!payload || typeof payload !== 'object' || Array.isArray(payload)) {
        throw new Error('Invalid privileged update request');
    }

    const command = isRoot() ? process.execPath : 'sudo';
    const args = isRoot()
        ? [PRIVILEGED_UPDATE_HELPER_PATH]
        : ['-n', process.execPath, PRIVILEGED_UPDATE_HELPER_PATH];

    // The command is fixed; the helper validates the JSON action and service.
    let output;
    try {
        output = execFileSync(command, args, {
            input: JSON.stringify(payload),
            encoding: 'utf8',
            timeout: 35_000,
            stdio: ['pipe', 'pipe', 'pipe'],
        });
    } catch (err) {
        // The broker reports refusals as JSON on stdout with exit code 1, so the
        // action-specific reason would otherwise be lost behind "Command failed".
        const reported = String(err && err.stdout ? err.stdout : '').trim();
        if (reported) {
            let parsed = null;
            try {
                parsed = JSON.parse(reported);
            } catch (_parseErr) {
                parsed = null;
            }
            if (parsed && parsed.error) {
                throw new Error(parsed.error);
            }
        }
        throw err;
    }
    const result = JSON.parse(String(output || '').trim() || '{}');
    if (!result.success) {
        throw new Error(result.error || 'Privileged update failed');
    }
    return result;
}

function canUsePrivilegedUpdate() {
    try {
        if (isRoot()) return true;
        const output = execFileSync(
            'sudo',
            ['-n', process.execPath, PRIVILEGED_UPDATE_HELPER_PATH],
            {
                input: JSON.stringify({ action: 'check' }),
                encoding: 'utf8',
                timeout: 5000,
                stdio: ['pipe', 'pipe', 'pipe'],
            },
        );
        return JSON.parse(String(output || '{}')).success === true;
    } catch (_) {
        return false;
    }
}

/**
 * Read the installed broker's protocol version.
 *
 * @returns {{ available: boolean, version: number|null, stale: boolean }}
 *   `stale` is true when the broker answers but predates
 *   BROKER_PROTOCOL_VERSION (it may still expose actions we no longer trust).
 */
function getBrokerVersion() {
    try {
        // Same argv as every other broker call. Sudoers matches the command
        // exactly, so an extra `--check` argument is rejected and looks like
        // "broker not installed" even when the helper and sudoers are present.
        const command = isRoot() ? process.execPath : 'sudo';
        const args = isRoot()
            ? [PRIVILEGED_UPDATE_HELPER_PATH]
            : ['-n', process.execPath, PRIVILEGED_UPDATE_HELPER_PATH];
        const output = execFileSync(command, args, {
            input: JSON.stringify({ action: 'check' }),
            encoding: 'utf8',
            timeout: 5000,
            stdio: ['pipe', 'pipe', 'pipe'],
        });
        const parsed = JSON.parse(String(output || '{}').trim() || '{}');
        if (!parsed || parsed.success !== true) {
            return { available: false, version: null, stale: false };
        }
        const version = Number.isInteger(parsed.version) ? parsed.version : null;
        return {
            available: true,
            version,
            stale: version === null || version < BROKER_PROTOCOL_VERSION,
        };
    } catch (_) {
        return { available: false, version: null, stale: false };
    }
}

function restartService(service) {
    if (!ALLOWED_SERVICES.has(service)) {
        throw new Error('Service is not allowlisted');
    }
    return invokePrivilegedUpdate({ action: 'restart', service });
}

function stopService(service) {
    if (!ALLOWED_SERVICES.has(service)) {
        throw new Error('Service is not allowlisted');
    }
    return invokePrivilegedUpdate({ action: 'stop', service });
}

function daemonReload() {
    return invokePrivilegedUpdate({ action: 'daemon_reload' });
}

/**
 * Ask the root broker to copy PANEL_TRUST_* from an allowlisted console .env
 * into the Go server's private environment file and systemd drop-in.
 *
 * @param {{ path: string }} payload
 * @returns {{ changed: boolean, needsRestart?: boolean, path?: string, dropinPath?: string }}
 */
function syncPanelTrustEnvViaBroker(payload) {
    if (!payload || typeof payload.path !== 'string' || !payload.path) {
        throw new Error('Panel trust environment sync requires a console environment path');
    }
    return invokePrivilegedUpdate({ action: 'sync_panel_trust_env', path: payload.path });
}

/**
 * Ask the fixed root broker to replace the Go server binary.
 *
 * The broker fails closed unless the Go server runs as the same non-root
 * account as the console, so this is only a real deploy path on layouts where
 * the service account already executes arbitrary code. Callers must still
 * treat a rejection as "manual root step required".
 *
 * @param {{ source: string }} payload
 * @returns {{ success: boolean, targetPath?: string, backupPath?: string|null }}
 */
function deployServerBinaryViaBroker(payload) {
    if (!payload || typeof payload.source !== 'string' || !payload.source) {
        throw new Error('Server binary deploy requires a source path');
    }
    return invokePrivilegedUpdate({ action: 'deploy_server_binary', source: payload.source });
}

/**
 * Ask the broker whether the gated deploy would be permitted, without writing
 * anything. Used by preflight so the panel reports the real outcome.
 *
 * @returns {{ allowed: boolean, reason?: string, targetPath?: string }}
 */
function inspectServerBinaryDeployViaBroker() {
    try {
        const result = invokePrivilegedUpdate({ action: 'deploy_server_binary_check' });
        return {
            allowed: result.allowed === true,
            reason: result.reason || undefined,
            targetPath: result.targetPath || undefined,
        };
    } catch (err) {
        return { allowed: false, reason: err && err.message ? err.message : String(err) };
    }
}

/**
 * Absolute one-time root command that refreshes the fixed update broker.
 * Prefer the installed console path so operators can paste it without guessing.
 *
 * @param {string} [consoleRoot]
 * @returns {string}
 */
function buildEnsureConsoleUserCommand(consoleRoot) {
    const path = require('path');
    const root = String(consoleRoot || '').trim() || process.cwd();
    return `sudo node ${path.join(path.resolve(root), 'scripts', 'linux-ensure-console-user.js')}`;
}

/**
 * Report whether a Linux host needs a one-time root broker refresh before the
 * panel can safely finish updates (service restart / Go binary deploy).
 *
 * The broker file is root-owned and is never updated by the writable console
 * tree, so a protocol bump leaves existing hosts on a stale copy until an
 * operator runs linux-ensure-console-user.js as root.
 *
 * @param {{ consoleRoot?: string, docker?: boolean }} [options]
 * @returns {{
 *   applicable: boolean,
 *   required: boolean,
 *   reason: null|'missing'|'stale',
 *   version: number|null,
 *   expectedVersion: number,
 *   command: string|null,
 *   helperPath: string
 * }}
 */
function getRootBrokerMaintenanceStatus(options = {}) {
    const expectedVersion = BROKER_PROTOCOL_VERSION;
    const helperPath = PRIVILEGED_UPDATE_HELPER_PATH;
    const command = buildEnsureConsoleUserCommand(options.consoleRoot);

    if (process.platform !== 'linux' || options.docker === true || isRoot()) {
        return {
            applicable: false,
            required: false,
            reason: null,
            version: null,
            expectedVersion,
            command: null,
            helperPath,
        };
    }

    const broker = getBrokerVersion();
    if (!broker.available) {
        return {
            applicable: true,
            required: true,
            reason: 'missing',
            version: null,
            expectedVersion,
            command,
            helperPath,
        };
    }
    if (broker.stale) {
        return {
            applicable: true,
            required: true,
            reason: 'stale',
            version: broker.version,
            expectedVersion,
            command,
            helperPath,
        };
    }
    return {
        applicable: true,
        required: false,
        reason: null,
        version: broker.version,
        expectedVersion,
        command,
        helperPath,
    };
}

module.exports = {
    PRIVILEGED_UPDATE_HELPER_PATH,
    ALLOWED_SERVICES,
    BROKER_PROTOCOL_VERSION,
    buildEnsureConsoleUserCommand,
    canUsePrivilegedUpdate,
    daemonReload,
    deployServerBinaryViaBroker,
    getBrokerVersion,
    getRootBrokerMaintenanceStatus,
    inspectServerBinaryDeployViaBroker,
    invokePrivilegedUpdate,
    isRoot,
    restartService,
    stopService,
    syncPanelTrustEnvViaBroker,
};
