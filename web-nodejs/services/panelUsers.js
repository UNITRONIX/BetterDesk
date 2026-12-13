'use strict';

/**
 * Panel user writer switch (strangler stage P3).
 *
 * Node keeps the browser session/authentication path. When Go owns user
 * management, writes go to Go first; the route maintains a local auth row only
 * where the panel uses a separate SQLite store. BACKEND_PANEL_USERS=node
 * restores the previous Node writer during rollback.
 */

const config = require('../config/config');
const betterdeskApi = require('./betterdeskApi');
const panelTrust = require('./panelTrust');

const OWNER_GO = 'go';
const OWNER_NODE = 'node';

function panelUsersOwner() {
    const raw = String(process.env.BACKEND_PANEL_USERS || config.backendPanelUsers || OWNER_GO)
        .trim()
        .toLowerCase();
    return raw === OWNER_NODE ? OWNER_NODE : OWNER_GO;
}

function writesGoToGo() {
    return panelUsersOwner() === OWNER_GO;
}

function isUnavailable(result) {
    const status = result && result.status;
    if (status === 404 || status === 501 || status === 503) return true;
    return /ECONNREFUSED|ENOTFOUND|timeout|socket hang up/i.test(String(result && result.error || ''));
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
        return { success: false, error: err.message };
    }
}

function throwGoError(result, fallbackMessage) {
    const error = new Error(result.error || fallbackMessage);
    error.status = result.status || 502;
    error.fromGo = true;
    throw error;
}

async function listUsersFromGo(req) {
    const result = await callGo('listPanelUsers', panelConfig('GET', '/users', req));
    if (!result) return null;
    if (result.success) {
        const users = Array.isArray(result.data) ? result.data : result.data?.users;
        return Array.isArray(users) ? users : [];
    }
    if (isUnavailable(result)) return null;
    throwGoError(result, 'Could not list users');
}

async function resolveGoUser(username, req) {
    const users = await listUsersFromGo(req);
    if (!users) return null;
    const wanted = String(username || '').trim().toLowerCase();
    return users.find((user) => String(user.username || '').trim().toLowerCase() === wanted) || null;
}

async function resolveGoUserId(username, req) {
    const user = await resolveGoUser(username, req);
    return user ? user.id : null;
}

async function createUserInGo(payload, req) {
    const result = await callGo('createPanelUser', payload, panelConfig('POST', '/users', req));
    if (!result) return null;
    if (result.success) return result.data || {};
    if (isUnavailable(result)) return null;
    throwGoError(result, 'Could not create the user');
}

async function updateUserInGo(username, payload, req) {
    const goUser = await resolveGoUser(username, req);
    if (!goUser) return null;
    const id = encodeURIComponent(String(goUser.id));
    const result = await callGo(
        'updatePanelUser',
        goUser.id,
        payload,
        panelConfig('PUT', `/users/${id}`, req)
    );
    if (!result) return null;
    if (result.success) return result.data || {};
    if (isUnavailable(result)) return null;
    throwGoError(result, 'Could not update the user');
}

async function deleteUserInGo(username, req) {
    const goUser = await resolveGoUser(username, req);
    if (!goUser) return null;
    const id = encodeURIComponent(String(goUser.id));
    const result = await callGo(
        'deletePanelUser',
        goUser.id,
        panelConfig('DELETE', `/users/${id}`, req)
    );
    if (!result) return null;
    if (result.success) return true;
    if (isUnavailable(result)) return null;
    throwGoError(result, 'Could not delete the user');
}

module.exports = {
    OWNER_GO,
    OWNER_NODE,
    panelUsersOwner,
    writesGoToGo,
    isUnavailable,
    listUsersFromGo,
    resolveGoUserId,
    createUserInGo,
    updateUserInGo,
    deleteUserInGo,
};
