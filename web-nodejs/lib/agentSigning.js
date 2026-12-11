'use strict';

/**
 * Resolve the custom-client signing key and prove it matches the released client.
 *
 * The release client verifies every Quick Support profile against a public key
 * embedded at compile time. If the console signs with a seed that does not
 * derive that key, the client silently ignores the profile and stays a full
 * client — the agent never becomes incoming-only. That failure is invisible in
 * the panel, so the pairing is checked here before any profile is signed.
 */

const fs = require('fs');
const fsp = fs.promises;
const path = require('path');
const config = require('../config/config');
const { decodeSeed, publicKeyFromSeed } = require('./agentProfile');

const SEED_FILE_NAME = 'custom-client-signing.seed';
const SEED_ENV = 'BETTERDESK_CUSTOM_CLIENT_SIGNING_SEED';
const PUBLIC_KEY_ENV = 'BETTERDESK_CUSTOM_CLIENT_SIGNING_PUBLIC_KEY';

/**
 * Public half of the key embedded in released clients
 * (`BetterDesk-Client/res/betterdesk/custom-client-signing.pub`, pulled in by
 * `include_str!`). Public data, safe to ship. Kept overridable so a rotated key
 * does not require a console release.
 *
 * Rotated 2026-12-11: the previous pair was broken (the embedded `.pub` was a
 * two-byte corruption of the seed's key) and the seed in use was the publicly
 * committed example seed. Clients built before that date embed the old key and
 * will reject profiles signed with this one — rebuild them.
 */
const EMBEDDED_CLIENT_PUBLIC_KEY = 'rAoBFSUu22heIZaFUj2Qkf5x6hl/p0gqMcioEHvNyts=';

function dataDir() {
    return config.dataDir || path.join(__dirname, '..', 'data');
}

/** Where a production seed may live, in priority order. */
function seedCandidates() {
    return [
        path.join(dataDir(), 'modules', 'quick-support', SEED_FILE_NAME),
        path.join(dataDir(), SEED_FILE_NAME),
        path.join(__dirname, '..', SEED_FILE_NAME),
    ];
}

/**
 * Public key the released client embeds.
 *
 * @returns {string} base64 public key, or '' when not configured
 */
function expectedPublicKey() {
    return String(process.env[PUBLIC_KEY_ENV] || '').trim() || EMBEDDED_CLIENT_PUBLIC_KEY;
}

/**
 * Load the signing seed.
 *
 * @returns {Promise<{ seed: string, source: string }|{ seed: null, source: string, error: string }>}
 */
async function loadSeed() {
    const fromEnv = String(process.env[SEED_ENV] || '').replace(/\s+/g, '');
    if (fromEnv) {
        if (!decodeSeed(fromEnv)) {
            return { seed: null, source: 'environment', error: 'signing_seed_invalid' };
        }
        return { seed: fromEnv, source: 'environment' };
    }

    for (const candidate of seedCandidates()) {
        try {
            const raw = (await fsp.readFile(candidate, 'utf8')).replace(/\s+/g, '');
            if (!raw) continue;
            if (!decodeSeed(raw)) {
                return { seed: null, source: candidate, error: 'signing_seed_invalid' };
            }
            return { seed: raw, source: candidate };
        } catch (_) {
            // Missing candidate: try the next location.
        }
    }
    return { seed: null, source: 'none', error: 'signing_seed_missing' };
}

/**
 * Full status used by the panel: can this console sign a profile the released
 * client will accept?
 *
 * @returns {Promise<{ ready: boolean, seedSource: string, error: string|null,
 *                     publicKey: string, expectedPublicKey: string, matchesExpected: boolean|null }>}
 */
async function getSigningStatus() {
    const loaded = await loadSeed();
    if (!loaded.seed) {
        return {
            ready: false,
            seedSource: loaded.source,
            error: loaded.error,
            publicKey: '',
            expectedPublicKey: expectedPublicKey(),
            matchesExpected: null,
        };
    }

    const publicKey = publicKeyFromSeed(loaded.seed) || '';
    const expected = expectedPublicKey();
    const matchesExpected = Boolean(expected) && publicKey === expected;

    return {
        ready: matchesExpected,
        seedSource: loaded.source,
        error: matchesExpected
            ? null
            : (publicKey ? 'signing_seed_key_mismatch' : 'signing_seed_invalid'),
        publicKey,
        expectedPublicKey: expected,
        matchesExpected,
    };
}

/**
 * Persist a seed supplied by the operator (first-run setup).
 *
 * @param {string} seedBase64
 * @returns {Promise<{ ok: boolean, error?: string }>}
 */
async function storeSeed(seedBase64) {
    const seed = String(seedBase64 || '').replace(/\s+/g, '');
    if (!decodeSeed(seed)) return { ok: false, error: 'signing_seed_invalid' };
    const target = seedCandidates()[0];
    try {
        await fsp.mkdir(path.dirname(target), { recursive: true, mode: 0o750 });
        await fsp.writeFile(target, `${seed}\n`, { encoding: 'utf8', mode: 0o600 });
        return { ok: true };
    } catch (err) {
        return { ok: false, error: `signing_seed_write_failed:${err.message}` };
    }
}

module.exports = {
    SEED_ENV,
    PUBLIC_KEY_ENV,
    EMBEDDED_CLIENT_PUBLIC_KEY,
    getSigningStatus,
    loadSeed,
    storeSeed,
    expectedPublicKey,
    seedCandidates,
};
