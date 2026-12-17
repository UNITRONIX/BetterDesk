/**
 * Build and optionally sign BetterDesk Support `custom.txt` payloads.
 *
 * Production Support Agent bundles always use Phase B:
 * base64(NaCl-sign(JSON bytes)).
 */

'use strict';

const nacl = require('tweetnacl');
const conn = require('./agentBundleConnection');

/**
 * @param {{
 *   appName?: string,
 *   host: string,
 *   relay?: string,
 *   api: string,
 *   key: string,
 *   disableSettings?: boolean|string,
 *   quickSupport?: boolean,
 *   websocket?: boolean,
 *   instanceEnrollment?: boolean,
 * }} opts
 * @returns {object}
 */
function buildSupportCustomTxt({
    appName,
    host,
    relay,
    api,
    key,
    disableSettings = true,
    quickSupport = false,
    websocket = false,
    instanceEnrollment = false,
} = {}) {
    const rendezvous = String(host || '').trim();
    // RustDesk clients given a bare relay host fall back to the API port and
    // request relay there, so pairing never completes. Always emit host:port.
    const relayHost = conn.relayEndpointForHost(String(relay || host || '').trim());
    const apiServer = String(api || '').trim();
    const pubKey = String(key || '').trim();
    if (instanceEnrollment) {
        const apiUrl = URL.canParse(apiServer) ? new URL(apiServer) : null;
        if (apiUrl?.protocol !== 'https:' || apiUrl.username || apiUrl.password || apiUrl.search || apiUrl.hash) {
            throw new Error('support_generator_requires_https_api');
        }
        const decoded = Buffer.from(pubKey, 'base64');
        if (decoded.length !== 32 || decoded.toString('base64') !== pubKey) {
            throw new Error('support_generator_requires_server_public_key');
        }
    }
    const disable = disableSettings === true || disableSettings === 'Y' || disableSettings === 'y'
        ? 'Y'
        : 'N';

    return {
        'app-name': String(appName || 'BetterDesk Support Agent').trim() || 'BetterDesk Support Agent',
        ...(quickSupport ? { 'agent-name': String(appName || '').trim() } : {}),
        'conn-type': 'incoming',
        ...(instanceEnrollment ? { 'betterdesk-instance-enrollment': 'Y' } : {}),
        'disable-settings': disable,
        'override-settings': {
            'custom-rendezvous-server': rendezvous,
            'relay-server': relayHost,
            'api-server': apiServer,
            key: pubKey,
            'hide-server-settings': 'Y',
            'hide-help-cards': 'Y',
            ...(quickSupport ? {
                'approve-mode': 'both',
                'verification-method': 'use-both-passwords',
                'allow-quick-support-password': 'Y',
                'allow-logon-screen-password': 'N',
                ...(websocket ? { 'allow-websocket': 'Y' } : {}),
            } : {}),
        },
    };
}

/**
 * Stable JSON bytes for signing (sorted keys, compact).
 * @param {object} json
 * @returns {Buffer}
 */
function stableJsonBytes(json) {
    return Buffer.from(JSON.stringify(sortKeys(json)), 'utf8');
}

function sortKeys(value) {
    if (value === null || typeof value !== 'object') return value;
    if (Array.isArray(value)) return value.map(sortKeys);
    const out = {};
    for (const k of Object.keys(value).sort()) {
        out[k] = sortKeys(value[k]);
    }
    return out;
}

/**
 * Sign custom-client JSON with a 32-byte NaCl seed (base64).
 * Output matches BetterDesk-Client `sign_custom_client_config.py`:
 * base64(signature || message).
 *
 * @param {object} json
 * @param {string} seedBase64
 * @returns {{ content: string, signed: boolean }}
 */
function signCustomTxt(json, seedBase64) {
    const seedText = String(seedBase64 || '').trim();
    const message = Buffer.isBuffer(json) ? json : stableJsonBytes(json);

    if (!seedText) {
        return {
            content: message.toString('utf8'),
            signed: false,
        };
    }

    let seed;
    try {
        seed = Buffer.from(seedText, 'base64');
    } catch (_) {
        return { content: message.toString('utf8'), signed: false };
    }
    if (seed.length !== 32) {
        return { content: message.toString('utf8'), signed: false };
    }

    try {
        const keyPair = nacl.sign.keyPair.fromSeed(seed);
        const signed = nacl.sign(new Uint8Array(message), keyPair.secretKey);
        return {
            content: Buffer.from(signed).toString('base64'),
            signed: true,
        };
    } catch (_) {
        return { content: message.toString('utf8'), signed: false };
    }
}

function requireSigningSeed(seedBase64) {
    const seedText = String(seedBase64 || '').trim();
    if (!seedText) {
        const err = new Error('custom_client_signing_seed_required');
        err.code = 'custom_client_signing_seed_required';
        throw err;
    }
    let seed;
    try {
        seed = Buffer.from(seedText, 'base64');
    } catch (_) {
        seed = null;
    }
    if (!seed || seed.length !== 32) {
        const err = new Error('custom_client_signing_seed_invalid');
        err.code = 'custom_client_signing_seed_invalid';
        throw err;
    }
    return seedText;
}

/**
 * Build a signed Support Agent custom.txt file.
 * @returns {{ content: string, signed: boolean, json: object }}
 */
function buildAndSignSupportCustomTxt(opts, seedBase64) {
    const json = buildSupportCustomTxt(opts);
    const result = signCustomTxt(json, requireSigningSeed(seedBase64));
    if (!result.signed) {
        const err = new Error('custom_client_signing_failed');
        err.code = 'custom_client_signing_failed';
        throw err;
    }
    return { ...result, json };
}

module.exports = {
    buildSupportCustomTxt,
    signCustomTxt,
    requireSigningSeed,
    buildAndSignSupportCustomTxt,
    stableJsonBytes,
};
