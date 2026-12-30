'use strict';

const fs = require('fs');
const path = require('path');

const NON_CRITICAL_UPDATE_FAILURES = new Set([
    'betterdesk-server',
    'betterdesk-server-deploy',
    'betterdesk-server.service',
    'panel-trust-env',
    'server-source',
    'npm install',
    'support-agent-source-sync',
    'support-agent-rebuild-defer',
    // Installer / Docker root files — optional beside the console; EACCES/EPERM
    // on these must not block SHA save (Windows drive-root bug #272, Linux root-owned /opt).
    'betterdesk.sh',
    'betterdesk.ps1',
    'betterdesk-docker.sh',
    'install.sh',
    'docker/docker-entrypoint.sh',
    'docker/entrypoint.sh',
    'docker-compose.yml',
    'docker-compose.single.yml',
    'docker/compose/docker-compose.quick.yml',
    'docker/compose/docker-compose.quick.single.yml',
    'docker/compose/docker-compose.quick.macvlan.yml',
    'docker/compose/docker-compose.quick.single.macvlan.yml',
    'docker/Dockerfile',
    'docker/Dockerfile.server',
    'docker/Dockerfile.console',
    'VERSION',
]);

const ROOT_OWNED_UPDATE_ARTIFACTS = new Set([
    'betterdesk.sh',
    'betterdesk.ps1',
    'betterdesk-docker.sh',
    'install.sh',
    'docker/docker-entrypoint.sh',
    'docker/entrypoint.sh',
    'docker-compose.yml',
    'docker-compose.single.yml',
    'docker/compose/docker-compose.quick.yml',
    'docker/compose/docker-compose.quick.single.yml',
    'docker/compose/docker-compose.quick.macvlan.yml',
    'docker/compose/docker-compose.quick.single.macvlan.yml',
    'docker/Dockerfile',
    'docker/Dockerfile.server',
    'docker/Dockerfile.console',
    'VERSION',
]);

function isRootOwnedUpdateArtifact(fileKey) {
    const file = String(fileKey || '').replace(/\\/g, '/');
    if (!file) return false;
    if (ROOT_OWNED_UPDATE_ARTIFACTS.has(file)) return true;
    const base = file.slice(file.lastIndexOf('/') + 1);
    for (const name of ROOT_OWNED_UPDATE_ARTIFACTS) {
        if (!name.includes('/') && name === base) return true;
    }
    return false;
}

function isNonCriticalUpdateFailure(fileKey) {
    return NON_CRITICAL_UPDATE_FAILURES.has(fileKey);
}

function localPathFromFailureFile(fileKey) {
    if (!fileKey || typeof fileKey !== 'string') return '';
    return fileKey.startsWith('web-nodejs/') ? fileKey.slice('web-nodejs/'.length) : fileKey;
}

const EXPLICIT_ASSET_THEN_JS = /\.(?:json|ya?ml|css|html?|txt|svg|xml|toml|ini)\.js$/i;

function posixLocalPath(fileKey) {
    return localPathFromFailureFile(fileKey).replace(/\\/g, '/');
}

/** Repair step asked for a path Node never loads (routes.js, duplicated scripts/, *.json.js). */
function isPhantomRepairFailure(fileKey, rootDir) {
    const localPath = posixLocalPath(fileKey);
    if (!localPath || !rootDir) return false;
    if (localPath === 'routes.js') {
        return fs.existsSync(path.join(rootDir, 'routes', 'index.js'));
    }
    if (/^scripts\/scripts\//.test(localPath)) return true;
    // Old resolver appended .js to require('…/theme-palettes.json') → theme-palettes.json.js (#540).
    if (EXPLICIT_ASSET_THEN_JS.test(localPath)) {
        const sibling = localPath.slice(0, -3);
        return fs.existsSync(path.join(rootDir, sibling));
    }
    if (localPath.endsWith('.js')) {
        const indexPath = path.join(rootDir, `${localPath.slice(0, -3)}`, 'index.js');
        if (fs.existsSync(indexPath)) return true;
    }
    return false;
}

function isFailureNonCritical(entry, rootDir) {
    if (!entry) return false;
    if (entry.nonCritical) return true;
    if (isNonCriticalUpdateFailure(entry.file)) return true;
    if (entry.file === 'npm install' && entry.nodeModulesOk) return true;
    if (isPhantomRepairFailure(entry.file, rootDir)) return true;
    return false;
}

function splitUpdateFailures(failed, rootDir) {
    const critical = [];
    const nonCritical = [];
    for (const entry of failed || []) {
        if (isFailureNonCritical(entry, rootDir)) nonCritical.push(entry);
        else critical.push(entry);
    }
    return { critical, nonCritical };
}

/**
 * UI buckets for an update result. Prefer the arrays already split by
 * splitUpdateFailures; otherwise classify result.failed the same way.
 * Root-owned installer EACCES lands in skipped, not critical.
 */
function presentUpdateFailures(result) {
    if (!result || typeof result !== 'object') {
        return { critical: [], skipped: [], rootSkips: [] };
    }
    let critical;
    let skipped;
    if (Array.isArray(result.criticalFailures) || Array.isArray(result.nonCriticalFailures)) {
        critical = Array.isArray(result.criticalFailures) ? result.criticalFailures : [];
        skipped = Array.isArray(result.nonCriticalFailures) ? result.nonCriticalFailures : [];
    } else {
        const split = splitUpdateFailures(result.failed || [], null);
        critical = split.critical;
        skipped = split.nonCritical;
    }
    return {
        critical,
        skipped,
        rootSkips: skipped.filter((entry) => isRootOwnedUpdateArtifact(entry && entry.file)),
    };
}

function canScheduleConsoleRestart(result, dataDir) {
    if (!result?.needsConsoleRestart) {
        return { allowed: false };
    }
    const critical = Array.isArray(result.criticalFailures)
        ? result.criticalFailures
        : splitUpdateFailures(result.failed || [], null).critical;
    if (critical.length > 0) {
        return {
            allowed: false,
            blockedReason: 'Critical update steps failed; console restart skipped to keep the current process running',
        };
    }
    const patch = result.servicePatch || {};
    if (patch.consolePermissionsOk !== false) {
        return { allowed: true };
    }
    try {
        fs.accessSync(dataDir, fs.constants.W_OK);
        return {
            allowed: true,
            note: 'Console data directory is writable — restart allowed despite permission-sync warning',
        };
    } catch (_) {
        return {
            allowed: false,
            blockedReason: patch.consoleUserError
                || `Console data directory is not writable: ${dataDir}`,
        };
    }
}

module.exports = {
    NON_CRITICAL_UPDATE_FAILURES,
    ROOT_OWNED_UPDATE_ARTIFACTS,
    isNonCriticalUpdateFailure,
    isRootOwnedUpdateArtifact,
    isPhantomRepairFailure,
    isFailureNonCritical,
    splitUpdateFailures,
    presentUpdateFailures,
    canScheduleConsoleRestart,
    localPathFromFailureFile,
};
