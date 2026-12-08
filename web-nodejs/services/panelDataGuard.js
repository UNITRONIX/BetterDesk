'use strict';

const proxy = require('./panelOpsProxy');

function owner() {
    return proxy.ownerFor('dataguard');
}

function useGo() {
    return owner() === proxy.OWNER_GO;
}

async function listPoliciesFromGo(req) {
    const result = await proxy.callGo(
        'listPanelDlpPolicies',
        proxy.panelConfig('GET', '/panel/dataguard/policies', req),
    );
    const data = proxy.unwrap(result);
    if (data === null) return null;
    if (!Array.isArray(data)) {
        const error = new Error('Go dataguard service returned an invalid policy list');
        error.status = 502;
        error.fromGo = true;
        throw error;
    }
    return data;
}

async function getPolicyFromGo(id, req) {
    const result = await proxy.callGo(
        'getPanelDlpPolicy',
        id,
        proxy.panelConfig('GET', `/panel/dataguard/policies/${encodeURIComponent(id)}`, req),
    );
    return proxy.unwrap(result);
}

async function createPolicyFromGo(payload, req) {
    const result = await proxy.callGo(
        'createPanelDlpPolicy',
        payload,
        proxy.panelConfig('POST', '/panel/dataguard/policies', req),
    );
    return proxy.unwrap(result);
}

async function updatePolicyFromGo(id, payload, req) {
    const result = await proxy.callGo(
        'updatePanelDlpPolicy',
        id,
        payload,
        proxy.panelConfig('PATCH', `/panel/dataguard/policies/${encodeURIComponent(id)}`, req),
    );
    return proxy.unwrap(result);
}

async function deletePolicyFromGo(id, req) {
    const result = await proxy.callGo(
        'deletePanelDlpPolicy',
        id,
        proxy.panelConfig('DELETE', `/panel/dataguard/policies/${encodeURIComponent(id)}`, req),
    );
    return proxy.unwrap(result);
}

async function listEventsFromGo(filters, req) {
    const result = await proxy.callGo(
        'listPanelDlpEvents',
        filters || {},
        proxy.panelConfig('GET', '/panel/dataguard/events', req),
    );
    const data = proxy.unwrap(result);
    if (data === null) return null;
    if (!Array.isArray(data)) {
        const error = new Error('Go dataguard service returned an invalid event list');
        error.status = 502;
        error.fromGo = true;
        throw error;
    }
    return data;
}

async function createEventFromGo(payload) {
    const result = await proxy.callGo('createPanelDlpEvent', payload);
    return proxy.unwrap(result);
}

async function statsFromGo(req) {
    const result = await proxy.callGo(
        'getPanelDlpStats',
        proxy.panelConfig('GET', '/panel/dataguard/stats', req),
    );
    return proxy.unwrap(result);
}

module.exports = {
    owner,
    useGo,
    listPoliciesFromGo,
    getPolicyFromGo,
    createPolicyFromGo,
    updatePolicyFromGo,
    deletePolicyFromGo,
    listEventsFromGo,
    createEventFromGo,
    statsFromGo,
};
