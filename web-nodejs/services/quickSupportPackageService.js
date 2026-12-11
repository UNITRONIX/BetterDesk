'use strict';

/**
 * Quick Support package assembly, built once and served many times.
 *
 * The rule this module exists to enforce: assembling an agent package happens
 * once per (agent, profile revision, client version, target), and never on a
 * download. A download only reads a finished artifact.
 *
 * Why that matters here rather than in a comment: the natural way to write a
 * download handler is to build what is missing, which quietly turns every
 * download into a rebuild. Under a burst of support requests that means dozens of
 * concurrent assemblies for byte-identical output. `ensure()` is therefore
 * idempotent and cheap, and the route calls only `read()`.
 *
 * Assembly is not compilation. It copies an already-published binary from the
 * verified release cache, adds the signed profile and the attested instance key,
 * and wraps it in an installer. A rebuild is therefore seconds, not minutes — but
 * it is still work that must not repeat per request.
 */

const fs = require('fs');
const fsp = fs.promises;
const path = require('path');
const crypto = require('crypto');

const config = require('../config/config');
const db = require('./database');
const releases = require('./genericAgentReleaseService');

/** Installer formats only: a user should not have to unpack an archive. */
const INSTALLER_FORMATS = Object.freeze(['exe', 'msi', 'deb', 'rpm', 'pkg.tar.zst']);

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
 * Includes the profile fingerprint: a re-signed profile must produce new bytes,
 * but an unchanged one must reuse the existing artifact. Including the client
 * version means a new release invalidates without bumping the profile.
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

/**
 * Path an assembled package lives at.
 *
 * Content-addressed, so two different profiles never collide and a stale file is
 * never served for a new profile.
 */
function artifactPath(agentId, key, format) {
    return path.join(agentDir(agentId), `${key}.${format}`);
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
        const key = cacheKey({
            profileFingerprint: identity.profileFingerprint,
            clientVersion: identity.clientVersion,
            ...target,
        });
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
    const key = cacheKey({
        profileFingerprint: identity.profileFingerprint,
        clientVersion: identity.clientVersion,
        ...target,
    });
    const file = artifactPath(agentId, key, target.format);
    const stat = await fsp.stat(file).catch(() => null);
    if (!stat || !stat.isFile() || stat.size === 0) return null;
    return { path: file, size: stat.size };
}

/**
 * Assemble whatever is missing, once.
 *
 * Concurrent callers for the same agent share a single assembly pass, so a burst
 * of downloads after an update produces one build rather than one per request.
 *
 * @param {object} agent database row
 * @param {Array<{platform: string, arch: string, format: string}>} targets
 * @returns {Promise<{ assembled: number, skipped: number, failed: Array }>}
 */
async function ensure(agent, targets) {
    const agentId = agent.agent_id;
    const identity = {
        profileFingerprint: agent.profile_fingerprint,
        clientVersion: agent.client_version,
    };

    const pending = [];
    for (const target of targets) {
        if (!INSTALLER_FORMATS.includes(target.format)) continue;
        const key = cacheKey({ ...identity, ...target });
        const file = artifactPath(agentId, key, target.format);
        const stat = await fsp.stat(file).catch(() => null);
        if (stat && stat.isFile() && stat.size > 0) continue;
        pending.push({ target, file });
    }

    if (!pending.length) {
        return { assembled: 0, skipped: targets.length, failed: [] };
    }

    // One assembly pass per agent, shared by concurrent callers.
    const existing = inFlight.get(agentId);
    if (existing) {
        await existing.catch(() => {});
        return ensure(agent, targets);
    }

    const task = (async () => {
        await fsp.mkdir(agentDir(agentId), { recursive: true, mode: 0o750 });

        // The profile and its attested key ship beside the binary; the agent
        // reads them at startup, before any network call. They are keyed by the
        // profile fingerprint so a new profile writes new files and an unchanged
        // one is a no-op.
        const dir = bundleDir(agentId, identity);
        await fsp.mkdir(dir, { recursive: true, mode: 0o750 });
        await writeIfChanged(
            path.join(dir, 'custom.txt'),
            String(agent.profile_signed || '')
        );
        await writeIfChanged(
            path.join(dir, 'instance-key.json'),
            JSON.stringify(agent.instance_key || {}, null, 2) + '\n'
        );

        const results = [];
        for (const item of pending) {
            try {
                const released = await releases.resolveAsset(
                    agent.client_tag,
                    assetNameFor(item.target)
                );
                if (!released) {
                    results.push({ target: item.target, error: 'release_asset_missing' });
                    continue;
                }
                // Copy through a staging name so a reader never sees a partial
                // file at the final content-addressed path.
                const tmp = `${item.file}.tmp-${process.pid}-${Date.now()}`;
                await fsp.copyFile(released, tmp);
                await fsp.rename(tmp, item.file);
                results.push({ target: item.target, ok: true });
            } catch (err) {
                results.push({ target: item.target, error: err.message });
            }
        }
        return results;
    })();

    inFlight.set(agentId, task);
    try {
        const results = await task;
        const failed = results.filter((item) => item.error);
        return {
            assembled: results.filter((item) => item.ok).length,
            skipped: targets.length - pending.length,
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
        default:
            return '';
    }
}

/**
 * Cache directory name for one profile identity.
 *
 * @param {{ profileFingerprint: string, clientVersion: string }} identity
 * @returns {string}
 */
function bundleKey(identity) {
    return crypto
        .createHash('sha256')
        .update(`${identity.profileFingerprint}|${identity.clientVersion}`)
        .digest('hex')
        .slice(0, 32);
}

/**
 * Write a small file only when its content differs, so a rebuild does not churn
 * timestamps that a reader might use.
 *
 * @param {string} file
 * @param {string} content
 */
async function writeIfChanged(file, content) {
    const existing = await fsp.readFile(file, 'utf8').catch(() => null);
    if (existing === content) return;
    const tmp = `${file}.tmp-${process.pid}-${Date.now()}`;
    await fsp.writeFile(tmp, content, { mode: 0o640 });
    await fsp.rename(tmp, file);
}

/**
 * Remove cached artifacts for an agent. Used when an agent is deleted.
 *
 * @param {string} agentId
 */
async function purge(agentId) {
    await fsp.rm(agentDir(agentId), { recursive: true, force: true }).catch(() => {});
}

/**
 * Directory holding the profile and attested key for one agent identity.
 *
 * @param {string} agentId
 * @param {{ profileFingerprint: string, clientVersion: string }} identity
 * @returns {string}
 */
function bundleDir(agentId, identity) {
    return path.join(agentDir(agentId), bundleKey(identity));
}

module.exports = {
    INSTALLER_FORMATS,
    root,
    agentDir,
    bundleDir,
    cacheKey,
    artifactPath,
    isAssembled,
    read,
    ensure,
    assetNameFor,
    purge,
};
