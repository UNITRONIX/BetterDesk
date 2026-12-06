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
 * the restricted SQLite database backup operation.
 */
const BROKER_PROTOCOL_VERSION = 5;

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

module.exports = {
    PRIVILEGED_UPDATE_HELPER_PATH,
    ALLOWED_SERVICES,
    BROKER_PROTOCOL_VERSION,
    canUsePrivilegedUpdate,
    daemonReload,
    deployServerBinaryViaBroker,
    getBrokerVersion,
    inspectServerBinaryDeployViaBroker,
    invokePrivilegedUpdate,
    isRoot,
    restartService,
    stopService,
};
