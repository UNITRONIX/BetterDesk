'use strict';

/**
 * Quick Support signing, delegated to the BetterDesk server instance.
 *
 * Why nothing is stored or hard-coded here
 * ---------------------------------------
 * The key that signs an agent's profile belongs to one instance and must not
 * exist anywhere else: a copy in the console's environment, a file beside it, or
 * a constant in this repository would let anyone who reads that copy mint an
 * agent another instance accepts. Earlier revisions of this module embedded the
 * client's public key as a literal and read the seed from the panel's data
 * directory — both are gone.
 *
 * Today the server generates its own pair on first use, keeps the private half
 * beside its rendezvous key with 0600 permissions, and signs on request. The
 * console only ever sees the public key, the signed blob, and the attestation
 * that lets an agent verify the key came from this server.
 */

const betterdeskApi = require('../services/betterdeskApi');

/**
 * Readiness for the panel UI.
 *
 * `ready` is true only when the server can both sign and attest, because a
 * signed profile without a verifiable attestation cannot be pinned by the agent.
 *
 * @returns {Promise<{ ready: boolean, error: string|null, publicKey: string,
 *                     expectedPublicKey: string, matchesExpected: boolean|null,
 *                     instanceHost: string, rendezvousPublicKey: string,
 *                     source: string }>}
 */
async function getSigningStatus() {
    const result = await betterdeskApi.getQuickSupportInstanceKeys();
    if (!result || result.success !== true || !result.data) {
        return {
            ready: false,
            error: (result && result.error) || 'signing_unavailable',
            publicKey: '',
            expectedPublicKey: '',
            matchesExpected: null,
            instanceHost: '',
            rendezvousPublicKey: '',
            source: 'server',
        };
    }
    const data = result.data;
    // The server publishes its own key; "matches expected" is no longer a
    // question the console can get wrong, so it reports the server's view.
    return {
        ready: Boolean(data.profile_key && data.attestation_available),
        error: data.attestation_available ? null : 'signing_attestation_unavailable',
        publicKey: data.profile_key || '',
        expectedPublicKey: data.profile_key || '',
        matchesExpected: null,
        instanceHost: data.instance_host || '',
        rendezvousPublicKey: data.rendezvous_public_key || '',
        source: 'server',
    };
}

/**
 * Sign a profile payload on the instance server.
 *
 * @param {object} payload profile object (as built by lib/agentProfile)
 * @returns {Promise<{ signed: string, payload: object, publicKey: string,
 *                     attestation: string, instanceHost: string, fingerprint: string }>}
 * @throws when the server refuses or is not configured
 */
async function signProfile(payload) {
    const result = await betterdeskApi.signQuickSupportProfile(payload);
    if (!result || result.success !== true || !result.data) {
        const code = (result && result.error) || 'signing_failed';
        const err = new Error(code);
        err.code = code;
        throw err;
    }
    const data = result.data;
    if (!data.signed || !data.public_key) {
        const err = new Error('signing_response_invalid');
        err.code = 'signing_response_invalid';
        throw err;
    }
    return {
        signed: data.signed,
        payload,
        publicKey: data.public_key,
        attestation: data.attestation || '',
        instanceHost: data.instance_host || '',
        rendezvousPublicKey: data.rendezvous_public_key || '',
        fingerprint: require('./agentProfile').profileFingerprint(payload),
    };
}

/**
 * The console no longer stores a seed, so there is nothing to load or persist.
 * Kept as an explicit, failing stub so any leftover caller is forced to migrate
 * instead of silently falling back to a local key.
 */
async function loadSeed() {
    return {
        seed: null,
        source: 'server',
        error: 'signing_delegated_to_server',
    };
}

async function storeSeed() {
    return { ok: false, error: 'signing_delegated_to_server' };
}

module.exports = {
    getSigningStatus,
    signProfile,
    loadSeed,
    storeSeed,
};
