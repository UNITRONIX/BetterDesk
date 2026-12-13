'use strict';

/**
 * Quick Support agents.
 *
 * One agent = one signed connection profile plus the packages assembled from it.
 * The console never compiles a client here: it signs a profile that turns a
 * released BetterDesk client into an incoming-only support agent, and packages
 * that profile with an already-published binary.
 *
 * Version rule: `client_version` always comes from the BetterDesk-Client release
 * tag (`support-v1.5.2` -> `1.5.2`), never from the console version. See
 * `lib/agentVersion.js`.
 */

const crypto = require('crypto');
const db = require('./database');
const keyService = require('./keyService');
const signing = require('../lib/agentSigning');
const profileLib = require('./../lib/agentProfile');
const version = require('../lib/agentVersion');
const connectionLib = require('../lib/agentConnection');
const brandingService = require('./brandingService');
const packages = require('./quickSupportPackageService');

/**
 * Packaging targets.
 *
 * Only real installers: an end user should double-click (or run one package
 * manager command) and be done. Portable archives are deliberately absent — they
 * require extracting, keeping files together, and often a manual autostart, which
 * is exactly the friction Quick Support is meant to remove.
 *
 * A target is only offered when a build for it exists.
 */
const PLATFORMS = Object.freeze([
    { platform: 'windows', arch: 'x64', format: 'exe', label: 'Windows x64' },
    { platform: 'windows', arch: 'arm64', format: 'exe', label: 'Windows ARM64' },
    { platform: 'windows', arch: 'x64', format: 'msi', label: 'Windows x64 (MSI)' },
    { platform: 'windows', arch: 'arm64', format: 'msi', label: 'Windows ARM64 (MSI)' },
    { platform: 'linux', arch: 'x64', format: 'deb', label: 'Debian / Ubuntu x64' },
    { platform: 'linux', arch: 'arm64', format: 'deb', label: 'Debian / Ubuntu ARM64' },
    { platform: 'linux', arch: 'x64', format: 'rpm', label: 'Fedora / RHEL / openSUSE x64' },
    { platform: 'linux', arch: 'arm64', format: 'rpm', label: 'Fedora / RHEL / openSUSE ARM64' },
    { platform: 'linux', arch: 'x64', format: 'pkg.tar.zst', label: 'Arch Linux x64' },
    { platform: 'linux', arch: 'arm64', format: 'pkg.tar.zst', label: 'Arch Linux ARM64' },
]);

const AGENT_ID_RE = /^[a-z0-9][a-z0-9-]{2,63}$/;

function agentIdFromName(name) {
    const base = String(name || '')
        .toLowerCase()
        .normalize('NFKD')
        .replace(/[\u0300-\u036f]/g, '')
        .replace(/[^a-z0-9]+/g, '-')
        .replace(/^-+|-+$/g, '')
        .slice(0, 48);
    const suffix = crypto.randomBytes(3).toString('hex');
    return AGENT_ID_RE.test(base) ? `${base}-${suffix}` : `quick-support-${suffix}`;
}

function parseJson(value, fallback) {
    if (value === null || value === undefined) return fallback;
    if (typeof value === 'object') return value;
    try {
        return JSON.parse(value);
    } catch (_) {
        return fallback;
    }
}

/**
 * Resolve the client version for a new agent.
 *
 * @param {string} tag release tag such as `support-v1.5.2`
 * @returns {{ valid: boolean, error?: string, tag?: string, version?: string }}
 */
function resolveClientVersion(tag) {
    const raw = String(tag || '').trim();
    if (!raw) return { valid: false, error: 'client_tag_required' };
    if (!version.isSupportReleaseTag(raw)) {
        // Rejecting anything else keeps a console version (3.6.x) or an
        // arbitrary string from becoming an agent version.
        return { valid: false, error: 'client_tag_invalid' };
    }
    const parsed = version.parseReleaseTag(raw);
    if (!parsed) return { valid: false, error: 'client_tag_invalid' };
    return { valid: true, tag: raw, version: parsed.version };
}

/**
 * Serialize a row for the panel. Never leaks the seed or the private profile.
 *
 * @param {object} row
 * @param {Array} [builds]
 * @returns {object|null}
 */
function serializeAgent(row, builds = []) {
    if (!row) return null;
    const branded = parseJson(row.branding_json, {});
    return {
        agent_id: row.agent_id,
        name: row.name,
        client_version: row.client_version,
        agent_version: row.agent_version,
        client_tag: row.client_tag,
        profile_revision: Number(row.profile_revision || 0),
        profile_fingerprint: row.profile_fingerprint,
        connection: parseJson(row.connection_json, {}),
        session: parseJson(row.session_json, {}),
        branding: branded,
        revoked: Boolean(row.revoked),
        download_count: Number(row.download_count || 0),
        created_at: row.created_at,
        updated_at: row.updated_at,
        builds: builds.map((build) => ({
            platform: build.platform,
            arch: build.arch,
            format: build.format,
            status: build.status,
            size: Number(build.artifact_size || 0),
            sha256: build.artifact_sha256 || null,
            error: build.error_message || '',
        })),
        download_url: `/qs/${row.agent_id}/download`,
    };
}

/**
 * Resolve the connection section, filling the server key from the console when
 * the operator did not pin one.
 *
 * @param {object} input
 * @returns {Promise<{ valid: boolean, errors: string[], connection: object }>}
 */
async function resolveConnection(input = {}) {
    const provided = { ...input };
    if (!provided.public_key && !provided.publicKey) {
        const key = await keyService.resolvePublicKey();
        if (key) provided.public_key = key;
    }
    return connectionLib.normalizeConnection(provided);
}

/**
 * Build and sign a profile, returning the signed payload plus what the panel
 * needs to display.
 *
 * @param {{ connection: object, name: string, session?: object, branding?: object }} input
 * @returns {Promise<{ signed: string, payload: object, fingerprint: string }>}
 */
/**
 * Build a profile and have the instance server sign it.
 *
 * The console never holds the private key: the server signs with its own pair
 * and returns the blob plus the public key and attestation. The returned blob is
 * verified here against that public key, so a server bug or a truncated response
 * surfaces as an error instead of a profile every agent would reject.
 *
 * @param {{ connection: object, name: string, session?: object, branding?: object }} input
 * @returns {Promise<{ signed: string, payload: object, fingerprint: string,
 *                     publicKey: string, attestation: string, instanceHost: string }>}
 */
async function signAgentProfile(input) {
    const payload = profileLib.buildProfile({
        connection: input.connection,
        appName: input.name,
        session: input.session,
        enrollment: true,
    });

    const signed = await signing.signProfile(payload);

    // Prove the profile the server just produced is one a client would accept.
    const check = profileLib.verifyProfile(signed.signed, signed.publicKey);
    if (!check.valid) {
        const err = new Error('profile_signature_not_verified');
        err.code = 'profile_signature_not_verified';
        throw err;
    }
    return {
        signed: signed.signed,
        payload,
        fingerprint: signed.fingerprint || profileLib.profileFingerprint(payload),
        publicKey: signed.publicKey,
        attestation: signed.attestation,
        instanceHost: signed.instanceHost,
    };
}

/**
 * Bootstrap data the agent reads beside `custom.txt` on first start.
 *
 * The agent must pin the instance key before it can verify the profile, and it
 * has no network yet at that point. Shipping the key with the server's
 * attestation and the rendezvous key lets it verify offline, against the same
 * secret that protects the connection.
 *
 * @param {{ publicKey: string, attestation: string, instanceHost: string }} signed
 * @returns {object}
 */
function buildInstanceKeyBootstrap(signed) {
    return {
        instance_host: signed.instanceHost || '',
        profile_public_key: signed.publicKey || '',
        profile_attestation: signed.attestation || '',
        // The trust anchor: the agent already knows this key from its
        // connection profile, so it can verify the attestation offline.
        rendezvous_public_key: signed.rendezvousPublicKey || '',
    };
}

/**
 * Assemble every requested target for one agent, once.
 *
 * Called after create and after a profile change — never from a download handler.
 * Failure is reported, not thrown: an agent whose release asset is missing is
 * still a valid record, and the download page shows "no package" rather than the
 * creation failing.
 *
 * @param {string} agentId
 * @returns {Promise<{ assembled: number, skipped: number, failed: Array }>}
 */
async function assembleNow(agentId) {
    const row = await getAgentRow(agentId);
    if (!row) return { assembled: 0, skipped: 0, failed: [] };
    const platforms = parseSafe(row.platforms_json, []);
    if (!Array.isArray(platforms) || !platforms.length) {
        return { assembled: 0, skipped: 0, failed: [] };
    }
    try {
        return await packages.ensure(row, platforms);
    } catch (err) {
        console.error(`[quick-support] assembly failed for ${agentId}: ${err.message}`);
        return { assembled: 0, skipped: 0, failed: [{ error: err.message }] };
    }
}

function parseSafe(value, fallback) {
    if (!value) return fallback;
    try {
        return JSON.parse(value);
    } catch (_) {
        return fallback;
    }
}

/**
 * Create a Quick Support agent.
 *
 * @param {object} input
 * @returns {Promise<{ ok: boolean, error?: string, errors?: string[], agent?: object }>}
 */
async function createAgent(input = {}) {
    const name = String(input.name || '').trim().slice(0, 100);
    if (!name) return { ok: false, error: 'name_required' };

    const versionInfo = resolveClientVersion(input.client_tag || input.clientTag);
    if (!versionInfo.valid) return { ok: false, error: versionInfo.error };

    const connection = await resolveConnection(input.connection || input);
    if (!connection.valid) {
        return { ok: false, error: 'connection_invalid', errors: connection.errors };
    }

    let signed;
    try {
        signed = await signAgentProfile({
            connection: connection.connection,
            name,
            session: input.session,
        });
    } catch (err) {
        return { ok: false, error: err.code || 'signing_failed' };
    }

    const agentId = String(input.agent_id || input.agentId || '').trim() || agentIdFromName(name);
    if (!AGENT_ID_RE.test(agentId)) return { ok: false, error: 'agent_id_invalid' };

    const agentVersion = version.formatAgentVersion(versionInfo.version, 1);

    const branding = input.branding && typeof input.branding === 'object' ? input.branding : {};
    const platforms = Array.isArray(input.platforms) && input.platforms.length
        ? input.platforms.filter((p) => PLATFORMS.some((known) => (
            known.platform === p.platform && known.arch === p.arch && known.format === p.format
        )))
        : PLATFORMS.slice();

    try {
        const row = await db.createQuickSupportAgent({
            agentId,
            name,
            profileJson: JSON.stringify(signed.payload),
            profileSigned: signed.signed,
            profileFingerprint: signed.fingerprint,
            profileRevision: 1,
            clientVersion: versionInfo.version,
            agentVersion,
            clientTag: versionInfo.tag,
            connectionJson: JSON.stringify(connection.connection),
            sessionJson: JSON.stringify(input.session || {}),
            brandingJson: JSON.stringify(branding),
            platformsJson: JSON.stringify(platforms),
            // What the agent needs to pin its instance key before the profile:
            // the key, the server's attestation of it, and the rendezvous key
            // that makes the attestation verifiable offline.
            instanceKeyJson: JSON.stringify(buildInstanceKeyBootstrap(signed)),
            createdBy: input.createdBy || null,
        });

        // Assemble once, here, before returning. Downloads afterwards only read
        // the cache, so a support request never waits for a build and a burst of
        // downloads does not multiply the work. Assembly is a copy of an already
        // published binary, so this is seconds rather than a compile.
        const assembly = await assembleNow(agentId);

        return { ok: true, agent: serializeAgent(row, []), assembly };
    } catch (err) {
        if (/UNIQUE|duplicate/i.test(String(err.message || ''))) {
            return { ok: false, error: 'agent_id_taken' };
        }
        throw err;
    }
}

/**
 * Update an agent. A changed connection or session re-signs the profile and
 * bumps the revision so agents can pick the change up without a new client.
 *
 * @param {string} agentId
 * @param {object} input
 * @returns {Promise<{ ok: boolean, error?: string, errors?: string[], agent?: object }>}
 */
async function updateAgent(agentId, input = {}) {
    const existing = await db.getQuickSupportAgent(agentId);
    if (!existing) return { ok: false, error: 'not_found' };

    const fields = {};
    if (input.name !== undefined) {
        const name = String(input.name).trim().slice(0, 100);
        if (!name) return { ok: false, error: 'name_required' };
        fields.name = name;
    }

    const wantsResign = input.connection !== undefined || input.session !== undefined;
    if (wantsResign) {
        const connection = await resolveConnection(
            input.connection !== undefined
                ? input.connection
                : parseJson(existing.connection_json, {})
        );
        if (!connection.valid) {
            return { ok: false, error: 'connection_invalid', errors: connection.errors };
        }
        const session = input.session !== undefined
            ? input.session
            : parseJson(existing.session_json, {});
        const previousFingerprint = existing.profile_fingerprint;

        let signed;
        try {
            signed = await signAgentProfile({
                connection: connection.connection,
                name: fields.name || existing.name,
                session,
            });
        } catch (err) {
            return { ok: false, error: err.code || 'signing_failed' };
        }

        fields.connection_json = JSON.stringify(connection.connection);
        fields.session_json = JSON.stringify(session || {});
        fields.profile_json = JSON.stringify(signed.payload);
        fields.profile_signed = signed.signed;
        fields.profile_fingerprint = signed.fingerprint;
        // Revision moves only when the signed payload actually changes.
        if (signed.fingerprint !== previousFingerprint) {
            const revision = Number(existing.profile_revision || 0) + 1;
            fields.profile_revision = revision;
            fields.agent_version = version.formatAgentVersion(existing.client_version, revision);
        }
    }

    if (input.branding !== undefined) {
        fields.branding_json = JSON.stringify(
            input.branding && typeof input.branding === 'object' ? input.branding : {}
        );
    }
    if (input.platforms !== undefined) {
        const platforms = Array.isArray(input.platforms)
            ? input.platforms.filter((p) => PLATFORMS.some((known) => (
                known.platform === p.platform && known.arch === p.arch && known.format === p.format
            )))
            : [];
        fields.platforms_json = JSON.stringify(platforms);
    }
    if (input.revoked !== undefined) fields.revoked = Boolean(input.revoked);

    if (!Object.keys(fields).length) {
        return { ok: true, agent: serializeAgent(existing, []) };
    }

    const row = await db.updateQuickSupportAgent(agentId, fields);

    // A changed profile or target list needs new packages; a rename does not.
    // Rebuilding here, once, keeps every later download a pure read.
    const profileChanged = fields.profile_fingerprint !== undefined
        && fields.profile_fingerprint !== existing.profile_fingerprint;
    const platformsChanged = fields.platforms_json !== undefined;
    let assembly = null;
    if (profileChanged || platformsChanged) {
        assembly = await assembleNow(agentId);
    }

    const builds = await db.listQuickSupportBuilds(agentId);
    return { ok: true, agent: serializeAgent(row, builds), assembly };
}

async function getAgent(agentId) {
    const row = await db.getQuickSupportAgent(agentId);
    if (!row) return null;
    const builds = await db.listQuickSupportBuilds(agentId);
    return serializeAgent(row, builds);
}

/**
 * Raw row for internal callers (package assembly needs the signed profile and the
 * attested key, which are not part of the public view).
 *
 * @param {string} agentId
 * @returns {Promise<object|null>}
 */
async function getAgentRow(agentId) {
    const row = await db.getQuickSupportAgent(agentId);
    if (!row) return null;
    const parse = (value, fallback) => {
        if (!value) return fallback;
        try {
            return JSON.parse(value);
        } catch (_) {
            return fallback;
        }
    };
    return {
        ...row,
        instance_key: parse(row.instance_key_json, {}),
    };
}

async function listAgents({ includeRevoked = false } = {}) {
    const rows = await db.listQuickSupportAgents({ includeRevoked });
    const out = [];
    for (const row of rows || []) {
        out.push(serializeAgent(row, await db.listQuickSupportBuilds(row.agent_id)));
    }
    return out;
}

async function deleteAgent(agentId) {
    const existing = await db.getQuickSupportAgent(agentId);
    if (!existing) return { ok: false, error: 'not_found' };
    const removed = await db.deleteQuickSupportAgent(agentId);
    return { ok: removed, error: removed ? undefined : 'not_found' };
}

/**
 * The signed profile a client downloads. Served only for active agents.
 *
 * @param {string} agentId
 * @returns {Promise<{ ok: boolean, error?: string, content?: string }>}
 */
async function readSignedProfile(agentId) {
    const row = await db.getQuickSupportAgent(agentId);
    if (!row) return { ok: false, error: 'not_found' };
    if (row.revoked) return { ok: false, error: 'revoked' };
    if (!row.profile_signed) return { ok: false, error: 'profile_missing' };
    return { ok: true, content: row.profile_signed };
}

/**
 * Update manifest consumed by agents and the update channel.
 *
 * Only a Support release tag may drive it, and only when strictly newer than
 * the agent's installed client version.
 *
 * @param {string} agentId
 * @param {{ latestTag: string, platforms?: object }} input
 * @returns {Promise<object|null>}
 */
async function buildUpdateManifest(agentId, input = {}) {
    const row = await db.getQuickSupportAgent(agentId);
    if (!row || row.revoked) return null;
    const latest = resolveClientVersion(input.latestTag);
    if (!latest.valid) return null;
    if (!version.isNewer(latest.tag, row.client_version)) return null;

    return {
        schema_version: 1,
        agent_id: row.agent_id,
        current_version: row.client_version,
        latest_version: latest.version,
        tag: latest.tag,
        profile_revision: Number(row.profile_revision || 0),
        platforms: input.platforms || PLATFORMS,
    };
}

/**
 * Branding the download page renders, merged with console defaults so a
 * half-filled agent still looks coherent.
 *
 * The page is deliberately minimal: logo + one line of status. Contact
 * details, package lists and "powered by" are not shown, so only what the page
 * actually renders is returned here.
 *
 * @param {string} agentId
 * @returns {Promise<object|null>}
 */
async function buildDownloadBranding(agentId) {
    const row = await db.getQuickSupportAgent(agentId);
    if (!row) return null;
    const agentBranding = parseJson(row.branding_json, {});
    let global = {};
    try {
        const gb = brandingService.getBranding();
        global = {
            appName: gb.appName || 'BetterDesk',
            logoType: gb.logoType || 'icon',
            logoIcon: gb.logoIcon || 'dns',
            logoSvg: gb.logoSvg || '',
            logoUrl: gb.logoType === 'image' ? gb.logoUrl : '',
            logoText: gb.logoType === 'text' ? gb.logoText : '',
            logoTextAccent: gb.logoType === 'text' ? gb.logoTextAccent : '',
            background: brandingService.buildBackgroundValue(
                gb.agentBgType,
                gb.agentBgColor,
                gb.agentBgGradient,
                gb.agentBgImageUrl
            ),
        };
    } catch (_) {
        global = {};
    }

    // An agent may override the logo with its own image; otherwise the console
    // logo (in whatever form it takes) is used.
    const agentLogo = agentBranding.logo_url || agentBranding.logo_data_url || '';
    const logoType = agentLogo ? 'image' : (global.logoType || 'icon');

    return {
        agent_id: row.agent_id,
        name: row.name,
        company_name: agentBranding.company_name || global.appName || 'BetterDesk',
        logo_type: logoType,
        logo_url: agentLogo || global.logoUrl || '',
        logo_svg: logoType === 'svg' ? (global.logoSvg || '') : '',
        logo_icon: global.logoIcon || 'dns',
        logo_text: logoType === 'text' ? (global.logoText || '') : '',
        logo_text_accent: logoType === 'text' ? (global.logoTextAccent || '') : '',
        primary_color: agentBranding.primary_color || '#2563eb',
        background: agentBranding.background || global.background || '',
        client_version: row.client_version,
    };
}

module.exports = {
    PLATFORMS,
    AGENT_ID_RE,
    agentIdFromName,
    resolveClientVersion,
    resolveConnection,
    signAgentProfile,
    createAgent,
    updateAgent,
    getAgent,
    getAgentRow,
    listAgents,
    deleteAgent,
    readSignedProfile,
    buildUpdateManifest,
    buildDownloadBranding,
    serializeAgent,
};
