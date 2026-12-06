'use strict';

const config = require('../config/config');
const betterdeskApi = require('./betterdeskApi');
const panelTrust = require('./panelTrust');

const OWNER_GO = 'go';
const OWNER_NODE = 'node';

function ownerFor(domain, defaultOwner = OWNER_GO) {
    const key = `backendPanel${domain[0].toUpperCase()}${domain.slice(1)}`;
    const envKey = `BACKEND_PANEL_${domain.replace(/[A-Z]/g, (letter) => `_${letter}`).toUpperCase()}`;
    const raw = String(process.env[envKey] || config[key] || defaultOwner).trim().toLowerCase();
    return raw === OWNER_NODE ? OWNER_NODE : OWNER_GO;
}

function isUnavailable(result) {
    return !!result && [404, 501, 503].includes(Number(result.status));
}

function panelConfig(method, path, req) {
    if (!req || !panelTrust.panelTrustEnabled()) return undefined;
    const identity = panelTrust.identityFromRequest(req);
    if (!identity) return undefined;
    const headers = panelTrust.panelTrustHeaders(identity, method, `/api${path}`);
    return Object.keys(headers).length ? { headers } : undefined;
}

async function callGo(name, ...args) {
    const fn = betterdeskApi[name];
    if (typeof fn !== 'function') return null;
    try {
        return await fn(...args);
    } catch (err) {
        return { success: false, error: err.message, status: err.response?.status };
    }
}

function unwrap(result, fallbackData) {
    if (!result || isUnavailable(result)) return null;
    if (result.success) return result.data === undefined ? fallbackData : result.data;
    const error = new Error(result.error || 'Go panel service request failed');
    error.status = result.status || 502;
    error.fromGo = true;
    throw error;
}

module.exports = {
    OWNER_GO,
    OWNER_NODE,
    ownerFor,
    isUnavailable,
    panelConfig,
    callGo,
    unwrap,
};
