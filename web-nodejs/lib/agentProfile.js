'use strict';

/**
 * Quick Support profile: build, sign and verify the `custom.txt` a client reads.
 *
 * The release client verifies this payload against `custom-client-signing.pub`
 * embedded at compile time (`read_custom_client` in the client). A profile that
 * does not verify is ignored — the binary silently stays a full client. That is
 * why signing lives here, in one place, and why `verify` exists next to `sign`.
 */

const crypto = require('crypto');
const nacl = require('tweetnacl');

const SEED_BYTES = 32;

/** Deterministic JSON for signing (sorted keys, compact), matching the client helpers. */
function sortKeys(value) {
    if (value === null || typeof value !== 'object') return value;
    if (Array.isArray(value)) return value.map(sortKeys);
    const out = {};
    for (const key of Object.keys(value).sort()) out[key] = sortKeys(value[key]);
    return out;
}

function stableJsonBytes(json) {
    return Buffer.from(JSON.stringify(sortKeys(json)), 'utf8');
}

/**
 * Decode a base64 Ed25519 seed.
 *
 * @param {string} seedBase64
 * @returns {Buffer|null} 32 bytes, or null when unusable
 */
function decodeSeed(seedBase64) {
    const text = String(seedBase64 || '').replace(/\s+/g, '');
    if (!text) return null;
    let seed;
    try {
        seed = Buffer.from(text, 'base64');
    } catch (_) {
        return null;
    }
    return seed.length === SEED_BYTES ? seed : null;
}

/**
 * Public key derived from a seed, base64. Used to prove the console's seed
 * matches the key embedded in the client before a fleet trusts its profiles.
 *
 * @param {string} seedBase64
 * @returns {string|null}
 */
function publicKeyFromSeed(seedBase64) {
    const seed = decodeSeed(seedBase64);
    if (!seed) return null;
    const pair = nacl.sign.keyPair.fromSeed(new Uint8Array(seed));
    return Buffer.from(pair.publicKey).toString('base64');
}

/**
 * Sign a profile: base64(signature || message).
 *
 * @param {object|Buffer} json
 * @param {string} seedBase64
 * @returns {{ content: string, signed: true }}
 * @throws when the seed is missing or unusable
 */
function signProfile(json, seedBase64) {
    const seed = decodeSeed(seedBase64);
    if (!seed) {
        const err = new Error('custom_client_signing_seed_invalid');
        err.code = 'custom_client_signing_seed_invalid';
        throw err;
    }
    const message = Buffer.isBuffer(json) ? json : stableJsonBytes(json);
    const pair = nacl.sign.keyPair.fromSeed(new Uint8Array(seed));
    const signed = nacl.sign(new Uint8Array(message), pair.secretKey);
    return { content: Buffer.from(signed).toString('base64'), signed: true };
}

/**
 * Verify a signed profile the way the release client does.
 *
 * @param {string} content base64(signature || message)
 * @param {string} publicKeyBase64
 * @returns {{ valid: boolean, payload: object|null }}
 */
function verifyProfile(content, publicKeyBase64) {
    let publicKey;
    let signed;
    try {
        publicKey = Buffer.from(String(publicKeyBase64 || '').trim(), 'base64');
        signed = Buffer.from(String(content || '').trim(), 'base64');
    } catch (_) {
        return { valid: false, payload: null };
    }
    if (publicKey.length !== SEED_BYTES || signed.length <= nacl.sign.signatureLength) {
        return { valid: false, payload: null };
    }
    const signature = signed.subarray(0, nacl.sign.signatureLength);
    const message = signed.subarray(nacl.sign.signatureLength);
    const ok = nacl.sign.detached.verify(
        new Uint8Array(message),
        new Uint8Array(signature),
        new Uint8Array(publicKey)
    );
    if (!ok) return { valid: false, payload: null };
    try {
        return { valid: true, payload: JSON.parse(message.toString('utf8')) };
    } catch (_) {
        return { valid: false, payload: null };
    }
}

/**
 * Build the profile object for a Quick Support agent.
 *
 * Shape follows `examples/betterdesk-support-agent.example.json` in the client
 * repo. Top-level keys land in HARD_SETTINGS; `override-settings` locks the
 * connection so the end user cannot repoint the agent at another server.
 *
 * @param {{ connection: object, appName?: string, agentName?: string,
 *           enrollment?: boolean, session?: object, branding?: object }} input
 * @returns {object}
 */
function buildProfile(input = {}) {
    const connection = input.connection || {};
    const appName = String(input.appName || input.app_name || 'BetterDesk Quick Support').trim()
        || 'BetterDesk Quick Support';

    const override = {
        'custom-rendezvous-server': String(connection.server_host || '').trim(),
        'relay-server': String(connection.relay_host || '').trim(),
        'api-server': String(connection.api_server || '').trim(),
        key: String(connection.public_key || '').trim(),
        'hide-server-settings': 'Y',
    };

    const session = input.session || {};
    if (session.approve_mode) override['approve-mode'] = String(session.approve_mode);
    if (session.verification_method) {
        override['verification-method'] = String(session.verification_method);
    }
    if (session.allow_quick_support_password !== undefined) {
        override['allow-quick-support-password'] =
            session.allow_quick_support_password ? 'Y' : 'N';
    }
    if (session.allow_logon_screen_password !== undefined) {
        override['allow-logon-screen-password'] =
            session.allow_logon_screen_password ? 'Y' : 'N';
    }

    const profile = {
        'app-name': appName,
        'conn-type': 'incoming',
        'disable-settings': 'Y',
        'override-settings': override,
    };

    const agentName = String(input.agentName || input.agent_name || '').trim();
    if (agentName) profile['agent-name'] = agentName;

    // Auto-enrollment: the agent registers itself on first start so the device
    // appears in the panel without any user interaction.
    if (input.enrollment !== false) profile['betterdesk-instance-enrollment'] = 'Y';

    return profile;
}

/**
 * Fingerprint a profile so a revision only changes when the payload does.
 *
 * @param {object} profile
 * @returns {string} hex
 */
function profileFingerprint(profile) {
    return crypto.createHash('sha256').update(stableJsonBytes(profile)).digest('hex');
}

module.exports = {
    SEED_BYTES,
    stableJsonBytes,
    sortKeys,
    decodeSeed,
    publicKeyFromSeed,
    signProfile,
    verifyProfile,
    buildProfile,
    profileFingerprint,
};
