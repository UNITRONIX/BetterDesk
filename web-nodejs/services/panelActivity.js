'use strict';

const proxy = require('./panelOpsProxy');

function owner() {
    return proxy.ownerFor('activity');
}

function useGo() {
    return owner() === proxy.OWNER_GO;
}

async function listFromGo(filters, req) {
    const result = await proxy.callGo(
        'listPanelActivity',
        filters || {},
        proxy.panelConfig('GET', '/panel/activity', req),
    );
    const data = proxy.unwrap(result);
    if (data === null) return null;
    if (!data || !Array.isArray(data.summaries)) {
        const error = new Error('Go activity service returned an invalid summary list');
        error.status = 502;
        error.fromGo = true;
        throw error;
    }
    return data;
}

async function deviceFromGo(id, filters, req) {
    const result = await proxy.callGo(
        'getPanelActivityDevice',
        id,
        filters || {},
        proxy.panelConfig('GET', `/panel/activity/${encodeURIComponent(id)}`, req),
    );
    const data = proxy.unwrap(result);
    if (data === null) return null;
    if (!data || !Array.isArray(data.sessions) || !Array.isArray(data.summaries)) {
        const error = new Error('Go activity service returned an invalid device response');
        error.status = 502;
        error.fromGo = true;
        throw error;
    }
    return data;
}

async function topFromGo(id, filters, req) {
    const result = await proxy.callGo(
        'getPanelActivityTop',
        id,
        filters || {},
        proxy.panelConfig('GET', `/panel/activity/${encodeURIComponent(id)}/top`, req),
    );
    const data = proxy.unwrap(result);
    if (data === null) return null;
    if (!data || !Array.isArray(data.top_apps)) {
        const error = new Error('Go activity service returned an invalid top-app list');
        error.status = 502;
        error.fromGo = true;
        throw error;
    }
    return data;
}

module.exports = { owner, useGo, listFromGo, deviceFromGo, topFromGo };
