'use strict';

/**
 * Quick Support package assembly, built once and served many times.
 *
 * The rule this module exists to enforce: assembling an agent package happens
 * once per (agent, profile revision, client version, target), and never on a
 * download. A download only reads a finished artifact.
 *
 * Assembly builds a self-contained installer from the verified generic Support
 * installer plus the signed `custom.txt` and attested `instance-key.json`. The
 * profile and key are embedded in the installer; they are never left as loose
 * sidecar files next to a download.
 */

const fs = require('fs');
const fsp = fs.promises;
const path = require('path');
const crypto = require('crypto');

const config = require('../config/config');
const db = require('./database');
const releases = require('./genericAgentReleaseService');
const installerBuilder = require('./quickSupportInstallerBuilder');

/** Installer formats only: a user should not have to unpack an archive. */
const INSTALLER_FORMATS = Object.freeze(['exe', 'msi', 'deb', 'rpm', 'pkg.tar.zst', 'dmg']);

/** In-flight assemblies, so concurrent requests share one build. */
const inFlight = new Map();

function root() {
    return path.join(config.dataDir || path.join(__dirname, '..', 'data'), 'quick-support');
}

function agentDir(agentId) {
    return path.join(root(), agentId);
}

/**
 * Cache key for one package.
 *
 * @param {{ profileFingerprint: string, clientVersion: string, platform: string,
 *           arch: string, format: string }} parts
 * @returns {string} short, filesystem-safe key
 */
function cacheKey({ profileFingerprint, clientVersion, platform, arch, format }) {
    return crypto
        .createHash('sha256')
        .update(`${profileFingerprint}|${clientVersion}|${platform}|${arch}|${format}`)
        .digest('hex')
        .slice(0, 32);
}

function artifactPath(agentId, key, format) {
    return path.join(agentDir(agentId), `${key}.${format}`);
}

function sha256File(file) {
    return new Promise((resolve, reject) => {
        const hash = crypto.createHash('sha256');
        const stream = fs.createReadStream(file);
        stream.on('error', reject);
        stream.on('data', (chunk) => hash.update(chunk));
        stream.on('end', () => resolve(hash.digest('hex')));
    });
}

function profileIdentity(agent) {
    return {
        profileFingerprint: agent.profile_fingerprint,
        clientVersion: agent.client_version,
    };
}

function instanceKeyComplete(instanceKey) {
    if (!instanceKey || typeof instanceKey !== 'object') return false;
    return ['instance_host', 'profile_public_key', 'profile_attestation', 'rendezvous_public_key']
        .every((field) => typeof instanceKey[field] === 'string' && instanceKey[field].trim() !== '');
}

async function upsertReadyBuild(agentId, target, file) {
    const stat = await fsp.stat(file);
    const existing = await db.getQuickSupportBuild({
        agentId,
        platform: target.platform,
        arch: target.arch,
        format: target.format,
    }).catch(() => null);
    if (existing && existing.status === 'ready' && existing.artifact_path === file) return;
    const digest = await sha256File(file);
    await db.upsertQuickSupportBuild({
        agentId,
        platform: target.platform,
        arch: target.arch,
        format: target.format,
        status: 'ready',
        artifactPath: file,
        artifactSize: stat.size,
        artifactSha256: digest,
        errorMessage: '',
    });
}

async function upsertFailedBuild(agentId, target, message) {
    await db.upsertQuickSupportBuild({
        agentId,
        platform: target.platform,
        arch: target.arch,
        format: target.format,
        status: 'failed',
        artifactPath: null,
        artifactSize: 0,
        artifactSha256: null,
        errorMessage: String(message || 'assembly_failed').slice(0, 2000),
    }).catch(() => {});
}

async function upsertBuildingBuild(agentId, target) {
    await db.upsertQuickSupportBuild({
        agentId,
        platform: target.platform,
        arch: target.arch,
        format: target.format,
        status: 'building',
        artifactPath: null,
        artifactSize: 0,
        artifactSha256: null,
        errorMessage: '',
    }).catch(() => {});
}

/**
 * True when every requested target is already assembled for this exact key.
 *
 * @param {string} agentId
 * @param {Array<{platform: string, arch: string, format: string}>} targets
 * @param {{ profileFingerprint: string, clientVersion: string }} identity
 * @returns {Promise<boolean>}
 */
async function isAssembled(agentId, targets, identity) {
    if (!targets.length) return false;
    for (const target of targets) {
        if (!INSTALLER_FORMATS.includes(target.format)) continue;
        const key = cacheKey({ ...identity, ...target });
        const file = artifactPath(agentId, key, target.format);
        const stat = await fsp.stat(file).catch(() => null);
        if (!stat || !stat.isFile() || stat.size === 0) return false;
    }
    return true;
}

/**
 * Serve a finished package. Never assembles.
 *
 * @param {string} agentId
 * @param {{ platform: string, arch: string, format: string }} target
 * @param {{ profileFingerprint: string, clientVersion: string }} identity
 * @returns {Promise<{ path: string, size: number }|null>}
 */
async function read(agentId, target, identity) {
    if (!INSTALLER_FORMATS.includes(target.format)) return null;
    const key = cacheKey({ ...identity, ...target });
    const file = artifactPath(agentId, key, target.format);
    const stat = await fsp.stat(file).catch(() => null);
    if (!stat || !stat.isFile() || stat.size === 0) return null;
    return { path: file, size: stat.size };
}

/**
 * Assemble whatever is missing, once.
 *
 * @param {object} agent database row (with parsed `instance_key`)
 * @param {Array<{platform: string, arch: string, format: string}>} targets
 * @returns {Promise<{ assembled: number, skipped: number, failed: Array }>}
 */
async function ensure(agent, targets) {
    const agentId = agent.agent_id;
    const identity = profileIdentity(agent);

    const pending = [];
    const skipped = [];
    for (const target of targets) {
        if (!INSTALLER_FORMATS.includes(target.format)) continue;
        if (!installerBuilder.supportsTarget(target)) {
            pending.push({ target, unsupported: true });
            continue;
        }
        const key = cacheKey({ ...identity, ...target });
        const file = artifactPath(agentId, key, target.format);
        const stat = await fsp.stat(file).catch(() => null);
        if (stat && stat.isFile() && stat.size > 0) {
            skipped.push({ target, file });
            continue;
        }
        pending.push({ target, file });
    }

    if (!pending.length) {
        for (const item of skipped) {
            await upsertReadyBuild(agentId, item.target, item.file);
        }
        return { assembled: 0, skipped: skipped.length, failed: [] };
    }

    // One assembly pass per agent, shared by concurrent callers.
    const existing = inFlight.get(agentId);
    if (existing) {
        await existing.catch(() => {});
        return ensure(agent, targets);
    }

    const task = (async () => {
        await fsp.mkdir(agentDir(agentId), { recursive: true, mode: 0o750 });

        let manifestSupported = false;
        let manifestError = '';
        try {
            const manifest = await releases.resolveManifest(agent.client_tag);
            manifestSupported = Boolean(
                manifest
                && manifest.quick_support
                && manifest.quick_support.config_bootstrap === true
            );
            if (!manifest) manifestError = 'release_quick_support_unsupported';
        } catch (err) {
            manifestError = 'release_quick_support_unsupported';
        }
        const keyComplete = instanceKeyComplete(agent.instance_key);

        const results = [];
        for (const item of pending) {
            const { target } = item;
            if (item.unsupported) {
                const message = `format_not_supported:${target.platform}/${target.format}`;
                await upsertFailedBuild(agentId, target, message);
                results.push({ target, error: message });
                continue;
            }
            if (!manifestSupported) {
                const message = manifestError || 'release_quick_support_unsupported';
                await upsertFailedBuild(agentId, target, message);
                results.push({ target, error: message });
                continue;
            }
            if (!keyComplete) {
                const message = 'instance_key_incomplete';
                await upsertFailedBuild(agentId, target, message);
                results.push({ target, error: message });
                continue;
            }
            await upsertBuildingBuild(agentId, target);
            try {
                const released = await releases.resolveAsset(
                    agent.client_tag,
                    assetNameFor(target)
                );
                if (!released) {
                    await upsertFailedBuild(agentId, target, 'release_asset_missing');
                    results.push({ target, error: 'release_asset_missing' });
                    continue;
                }
                await installerBuilder.buildPackage({
                    target,
                    sourcePath: released,
                    destPath: item.file,
                    customTxt: String(agent.profile_signed || ''),
                    instanceKeyJson: agent.instance_key,
                    clientVersion: agent.client_version,
                });
                await upsertReadyBuild(agentId, target, item.file);
                results.push({ target, ok: true });
            } catch (err) {
                const message = err.message || String(err);
                await fsp.rm(item.file, { force: true }).catch(() => {});
                await upsertFailedBuild(agentId, target, message);
                results.push({ target, error: message });
            }
        }

        // Drop artifacts (and legacy sidecar directories) for previous profile
        // identities so stale packages cannot accumulate in the cache.
        const keep = new Set();
        for (const item of pending) keep.add(path.basename(item.file || ''));
        for (const item of skipped) keep.add(path.basename(item.file));
        try {
            for (const entry of await fsp.readdir(agentDir(agentId))) {
                if (keep.has(entry) || entry.includes('.tmp-')) continue;
                await fsp.rm(path.join(agentDir(agentId), entry), { recursive: true, force: true });
            }
        } catch (_) { /* pruning is best-effort */ }
        for (const item of skipped) {
            await upsertReadyBuild(agentId, item.target, item.file);
        }
        return results;
    })();

    inFlight.set(agentId, task);
    try {
        const results = await task;
        const failed = results.filter((item) => item.error);
        return {
            assembled: results.filter((item) => item.ok).length,
            skipped: skipped.length,
            failed,
        };
    } finally {
        inFlight.delete(agentId);
    }
}

/**
 * Asset name inside the release for one target.
 *
 * Kept small and explicit so an unexpected target cannot reach the filesystem as
 * an arbitrary name.
 */
function assetNameFor(target) {
    const arch = target.arch === 'arm64' ? 'aarch64' : 'x86_64';
    switch (target.format) {
        case 'exe':
            return `betterdesk-support-generic-windows-${arch}.exe`;
        case 'msi':
            return `betterdesk-support-generic-windows-${arch}.msi`;
        case 'deb':
            return `betterdesk-support-generic-linux-${arch}.deb`;
        case 'rpm':
            return `betterdesk-support-generic-linux-${arch}.rpm`;
        case 'pkg.tar.zst':
            return `betterdesk-support-generic-linux-${arch}.pkg.tar.zst`;
        case 'dmg':
            return `betterdesk-support-generic-macos-${arch}.dmg`;
        default:
            return '';
    }
}

/**
 * Remove cached artifacts for an agent. Used when an agent is deleted.
 *
 * @param {string} agentId
 */
async function purge(agentId) {
    const active = inFlight.get(agentId);
    if (active) await active.catch(() => {});
    await fsp.rm(agentDir(agentId), { recursive: true, force: true }).catch(() => {});
}

module.exports = {
    INSTALLER_FORMATS,
    root,
    agentDir,
    cacheKey,
    artifactPath,
    isAssembled,
    read,
    ensure,
    assetNameFor,
    purge,
};
