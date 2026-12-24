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

const PRIVATE_ONLY_SUFFIXES = new Set([
    'local', 'localhost', 'internal', 'intranet', 'lan', 'home', 'corp',
    'test', 'invalid', 'localdomain', 'private', 'infra', 'onion', 'home.arpa',
]);

function clip(value, max) {
    return typeof value === 'string' ? value.trim().slice(0, max) : '';
}

function consoleApiUrl() {
    return String(config.hbbsApiUrl || config.betterdeskApiUrl || '').trim();
}

function parseUrl(raw) {
    if (!raw) return null;
    try {
        return new URL(String(raw).includes('://') ? String(raw) : `http://${raw}`);
    } catch (_) {
        return null;
    }
}

/**
 * Public endpoints configured by the operator (env, durable file, Settings UI).
 * Read lazily so loading this module cannot create a require cycle.
 */
function publicEndpointEnv() {
    try {
        const service = require('../services/rustDeskPublicEndpointsService');
        return {
            env: service.readPublicEndpointEnvRaw() || {},
            panelHost: service.readPanelPublicHostRaw() || '',
        };
    } catch (_) {
        return { env: {}, panelHost: '' };
    }
}

function hostnameOnly(raw) {
    const value = String(raw || '').trim().replace(/^https?:\/\//i, '').split('/')[0];
    if (!value) return '';
    if (value.startsWith('[')) {
        const end = value.indexOf(']');
        return end > 0 ? value.slice(1, end) : value;
    }
    return value.split(':')[0];
}

function publicDefaults() {
    const { env, panelHost } = publicEndpointEnv();
    const apiUrl = parseUrl(env.public_api_url);
    const host = hostnameOnly(env.public_server_id)
        || (apiUrl ? apiUrl.hostname : '')
        || hostnameOnly(panelHost);
    return {
        host,
        apiUrl,
        relay: String(env.public_relay_server || '').trim(),
    };
}

/** API port the console talks to the Go server on. */
function defaultApiPort() {
    const { apiUrl } = publicDefaults();
    if (apiUrl) {
        if (apiUrl.port) return apiUrl.port;
        return apiUrl.protocol === 'https:' ? '443' : '80';
    }
    const url = parseUrl(consoleApiUrl());
    if (url) {
        if (url.port) return url.port;
        return url.protocol === 'https:' ? '443' : '80';
    }
    return '21114';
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
    const { host } = publicDefaults();
    if (host) return host;
    const url = parseUrl(consoleApiUrl());
    return url ? (url.hostname || '') : '';
}

function defaultUseHttps() {
    const { apiUrl } = publicDefaults();
    if (apiUrl) return apiUrl.protocol === 'https:';
    const url = parseUrl(consoleApiUrl());
    if (url) return url.protocol === 'https:';
    return true;
}

function defaultRelayHost() {
    return publicDefaults().relay;
}

function firstHeaderValue(raw) {
    return String(raw || '').split(',')[0].trim();
}

function hostnameFromHost(raw) {
    const value = firstHeaderValue(raw).replace(/^https?:\/\//i, '').split('/')[0];
    if (!value) return '';
    if (value.startsWith('[')) {
        const end = value.indexOf(']');
        return end > 0 ? value.slice(1, end) : value;
    }
    return value.split(':')[0];
}

function hostPortFromHost(raw) {
    const value = firstHeaderValue(raw);
    if (!value) return '';
    const match = value.match(/:(\d{1,5})$/);
    return match ? match[1] : '';
}

function isLoopbackOrInternalHost(host) {
    const lower = String(host || '').trim().toLowerCase().replace(/^\[|\]$/g, '');
    if (!lower) return true;
    if (lower === 'localhost' || lower.endsWith('.localhost')) return true;
    if (lower === 'betterdesk-server' || lower === 'betterdesk' || lower === 'host.docker.internal') return true;
    if (/^127\./.test(lower) || lower === '::1' || lower === '0.0.0.0') return true;
    return isPrivateOnlyName(lower);
}

/**
 * Names that only resolve inside the network that publishes them: RFC 6761 and
 * RFC 8375 special-use suffixes, the usual LAN conventions, and single-label
 * container or NetBIOS names. An agent outside that network cannot resolve any
 * of them, so they must never be baked into a connection profile by accident.
 *
 * LAN-routable addresses (192.168.x.x) are deliberately not included — offline
 * and intranet-only deployments advertise those on purpose.
 *
 * @param {string} raw
 * @returns {boolean}
 */
function isPrivateOnlyName(raw) {
    const lower = String(raw || '').trim().toLowerCase().replace(/^\[|\]$/g, '');
    if (!lower || lower.includes(':') || IP_V4_RE.test(lower)) return false;
    const labels = lower.split('.');
    if (labels.length === 1) return true;
    const last = labels[labels.length - 1];
    if (PRIVATE_ONLY_SUFFIXES.has(last)) return true;
    return PRIVATE_ONLY_SUFFIXES.has(labels.slice(-2).join('.'));
}

/**
 * Defaults for the Quick Support form.
 *
 * Configured public endpoints win. Without them, a reverse-proxy request
 * supplies the externally reachable host and scheme while direct installs keep
 * the historical :21114 API port.
 */
function requestConnectionDefaults(req = {}) {
    const defaults = {
        server_host: defaultServerHost(),
        api_port: defaultApiPort(),
        use_https: defaultUseHttps(),
    };
    const { env, panelHost } = publicEndpointEnv();
    if (String(env.public_api_url || '').trim()) return defaults;

    const headers = req.headers || {};
    const forwardedProto = firstHeaderValue(headers['x-forwarded-proto']).toLowerCase();
    const forwardedHost = firstHeaderValue(headers['x-forwarded-host']);
    const hostHeader = forwardedHost || headers.host || '';
    const requestHost = hostnameFromHost(hostHeader);
    if (!requestHost || isLoopbackOrInternalHost(requestHost)) return defaults;
    // Split DNS: the console may be opened on an internal admin hostname while
    // clients and agents use a public one. Only the request host that matches
    // the declared public host may contribute scheme and port.
    const declared = hostnameOnly(env.public_server_id) || hostnameOnly(panelHost);
    if (declared && requestHost !== declared) return defaults;

    const https = forwardedProto === 'https'
        || req.secure === true
        || req.protocol === 'https';
    defaults.server_host = requestHost;
    defaults.use_https = https;
    if (https) {
        const port = hostPortFromHost(hostHeader);
        defaults.api_port = port || '443';
    }
    return defaults;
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

    const relaySource = input.relay_host || input.relayHost || defaultRelayHost() || hostResult.host;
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
    defaultRelayHost,
    requestConnectionDefaults,
    isLoopbackOrInternalHost,
    isPrivateOnlyName,
    normalizeServerHost,
    relayEndpointForHost,
    buildApiUrl,
    normalizeConnection,
};
