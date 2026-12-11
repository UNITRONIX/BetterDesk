'use strict';

/**
 * Connection profile helpers for Quick Support agents.
 *
 * Self-contained on purpose: the Quick Support path must not depend on the
 * retired generator stack (`agentBundleConnection` and friends). Everything
 * here is a pure function over operator input plus console config defaults.
 */

const config = require('../config/config');

const HOST_RE = /^(?=.{1,253}$)(?:[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\.)*[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$/i;
const IP_V4_RE = /^(?:\d{1,3}\.){3}\d{1,3}$/;

function clip(value, max) {
    return typeof value === 'string' ? value.trim().slice(0, max) : '';
}

function consoleApiUrl() {
    return String(config.hbbsApiUrl || config.betterdeskApiUrl || '').trim();
}

/** API port the console talks to the Go server on. */
function defaultApiPort() {
    try {
        const raw = consoleApiUrl();
        const url = new URL(raw.includes('://') ? raw : `http://${raw}`);
        if (url.port) return url.port;
        return url.protocol === 'https:' ? '443' : '80';
    } catch (_) {
        return '21114';
    }
}

/**
 * Relay port.
 *
 * A client given a bare relay host falls back to the API port and every
 * session dies with a relay pair timeout, so the relay endpoint always carries
 * an explicit port.
 */
function defaultRelayPort() {
    const fromEnv = parseInt(
        process.env.RELAY_PORT || process.env.WS_HBBR_PORT || process.env.HBBR_PORT,
        10
    );
    if (Number.isFinite(fromEnv) && fromEnv > 0) return String(fromEnv);
    return '21117';
}

/** Host the console itself was reached on, suitable as a prefill. */
function defaultServerHost() {
    try {
        const raw = consoleApiUrl();
        const url = new URL(raw.includes('://') ? raw : `http://${raw}`);
        return url.hostname || '';
    } catch (_) {
        return '';
    }
}

function defaultUseHttps() {
    try {
        const raw = consoleApiUrl();
        const url = new URL(raw.includes('://') ? raw : `http://${raw}`);
        return url.protocol === 'https:';
    } catch (_) {
        return true;
    }
}

/**
 * Normalize operator input: strip scheme, path and port so the result is a
 * bare hostname or IPv4 address.
 *
 * @param {string} input
 * @returns {{ valid: boolean, host: string, error?: string }}
 */
function normalizeServerHost(input) {
    let host = clip(input, 253);
    if (!host) return { valid: false, host: '', error: 'server_host_required' };

    host = host.replace(/^https?:\/\//i, '');
    host = host.split('/')[0];
    host = host.split(':')[0];
    host = host.replace(/^\[|\]$/g, '');

    if (!HOST_RE.test(host) && !IP_V4_RE.test(host)) {
        return { valid: false, host: '', error: 'server_host_invalid' };
    }
    if (IP_V4_RE.test(host) && host.split('.').some((part) => Number(part) > 255)) {
        return { valid: false, host: '', error: 'server_host_invalid' };
    }
    return { valid: true, host };
}

/**
 * Build the relay endpoint. Accepts `host`, `host:port` or a full URL.
 *
 * @param {string} hostPort
 * @param {string|number} [port]
 * @returns {string} `host:port`, or `host:defaultRelayPort`
 */
function relayEndpointForHost(hostPort, port) {
    const raw = clip(hostPort, 300);
    if (!raw) return '';
    const relayPort = String(port || defaultRelayPort());

    let host = raw;
    let parsed = '';
    try {
        const url = new URL(raw.includes('://') ? raw : `http://${raw}`);
        host = url.hostname || raw;
        parsed = url.port;
    } catch (_) {
        const lastColon = raw.lastIndexOf(':');
        if (lastColon > 0 && !raw.includes(']') && raw.indexOf(':') === lastColon) {
            host = raw.slice(0, lastColon);
            parsed = raw.slice(lastColon + 1);
        }
    }
    // An already-qualified endpoint keeps its own port; doubling it breaks relay.
    const finalPort = parsed && /^\d+$/.test(parsed) ? parsed : relayPort;
    return `${host}:${finalPort}`;
}

/**
 * Build the API base URL used inside a profile.
 *
 * @param {string} host bare hostname
 * @param {boolean} useHttps
 * @param {string|number} apiPort
 * @returns {string} e.g. `https://desk.example.com` or `http://desk.example.com:21114`
 */
function buildApiUrl(host, useHttps, apiPort) {
    const scheme = useHttps ? 'https' : 'http';
    const port = String(apiPort || defaultApiPort());
    const omitPort = (scheme === 'https' && port === '443') || (scheme === 'http' && port === '80');
    const hostPart = host.includes(':') ? `[${host}]` : host;
    return omitPort ? `${scheme}://${hostPart}` : `${scheme}://${hostPart}:${port}`;
}

/**
 * Normalize a complete connection section from the panel form.
 *
 * @param {object} input
 * @returns {{ valid: boolean, errors: string[], connection: object }}
 */
function normalizeConnection(input = {}) {
    const errors = [];

    // An explicit empty value is an operator mistake and must be reported; only
    // an absent field falls back to the host this console was reached on.
    const rawHost = input.server_host !== undefined
        ? input.server_host
        : (input.serverHost !== undefined ? input.serverHost : defaultServerHost());
    const hostResult = normalizeServerHost(rawHost);
    if (!hostResult.valid) errors.push(hostResult.error);

    const useHttps = input.use_https === undefined ? defaultUseHttps() : !!input.use_https;
    const apiPort = String(input.api_port || input.apiPort || defaultApiPort());
    if (!/^\d{1,5}$/.test(apiPort) || Number(apiPort) < 1 || Number(apiPort) > 65535) {
        errors.push('api_port_invalid');
    }

    const relaySource = input.relay_host || input.relayHost || hostResult.host;
    const relayEndpoint = relayEndpointForHost(relaySource);
    if (!relayEndpoint) errors.push('relay_host_required');

    const publicKey = clip(input.public_key || input.publicKey, 512);
    if (!publicKey) errors.push('public_key_required');

    return {
        valid: errors.length === 0,
        errors,
        connection: {
            server_host: hostResult.host,
            relay_host: relayEndpoint,
            api_server: buildApiUrl(hostResult.host, useHttps, apiPort),
            api_port: apiPort,
            use_https: useHttps,
            public_key: publicKey,
        },
    };
}

module.exports = {
    defaultApiPort,
    defaultRelayPort,
    defaultServerHost,
    defaultUseHttps,
    normalizeServerHost,
    relayEndpointForHost,
    buildApiUrl,
    normalizeConnection,
};
