'use strict';

const proxy = require('./panelOpsProxy');

function owner() {
    return proxy.ownerFor('network');
}

function useGo() {
    return owner() === proxy.OWNER_GO;
}

async function listFromGo(filters, req) {
    const result = await proxy.callGo(
        'listPanelNetworkTargets',
        filters || {},
        proxy.panelConfig('GET', '/panel/network/targets', req),
    );
    const data = proxy.unwrap(result);
    if (data === null) return null;
    if (!Array.isArray(data)) {
        const error = new Error('Go network service returned an invalid target list');
        error.status = 502;
        error.fromGo = true;
        throw error;
    }
    return data;
}

async function getFromGo(id, req) {
    const result = await proxy.callGo(
        'getPanelNetworkTarget',
        id,
        proxy.panelConfig('GET', `/panel/network/targets/${encodeURIComponent(id)}`, req),
    );
    const data = proxy.unwrap(result);
    if (data === null) return null;
    if (!data || data.id == null) {
        const error = new Error('Go network service returned an invalid target');
        error.status = 502;
        error.fromGo = true;
        throw error;
    }
    return data;
}

async function createFromGo(payload, req) {
    const result = await proxy.callGo(
        'createPanelNetworkTarget',
        payload,
        proxy.panelConfig('POST', '/panel/network/targets', req),
    );
    return proxy.unwrap(result);
}

async function updateFromGo(id, payload, req) {
    const result = await proxy.callGo(
        'updatePanelNetworkTarget',
        id,
        payload,
        proxy.panelConfig('PATCH', `/panel/network/targets/${encodeURIComponent(id)}`, req),
    );
    return proxy.unwrap(result);
}

async function deleteFromGo(id, req) {
    const result = await proxy.callGo(
        'deletePanelNetworkTarget',
        id,
        proxy.panelConfig('DELETE', `/panel/network/targets/${encodeURIComponent(id)}`, req),
    );
    return proxy.unwrap(result);
}

async function historyFromGo(id, filters, req) {
    const result = await proxy.callGo(
        'listPanelNetworkHistory',
        id,
        filters || {},
        proxy.panelConfig('GET', `/panel/network/targets/${encodeURIComponent(id)}/history`, req),
    );
    const data = proxy.unwrap(result);
    if (data === null) return null;
    if (!Array.isArray(data)) {
        const error = new Error('Go network service returned an invalid history');
        error.status = 502;
        error.fromGo = true;
        throw error;
    }
    return data;
}

async function statsFromGo(req) {
    const result = await proxy.callGo(
        'getPanelNetworkStats',
        proxy.panelConfig('GET', '/panel/network/stats', req),
    );
    return proxy.unwrap(result);
}

async function recordCheck(id, payload) {
    const result = await proxy.callGo('recordPanelNetworkCheck', id, payload);
    return proxy.unwrap(result);
}

module.exports = {
    owner,
    useGo,
    listFromGo,
    getFromGo,
    createFromGo,
    updateFromGo,
    deleteFromGo,
    historyFromGo,
    statsFromGo,
    recordCheck,
};
