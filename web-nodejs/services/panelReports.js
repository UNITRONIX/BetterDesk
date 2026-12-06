'use strict';

const proxy = require('./panelOpsProxy');

function owner() {
    return proxy.ownerFor('reports');
}

function useGo() {
    return owner() === proxy.OWNER_GO;
}

async function call(methodName, method, path, req, ...args) {
    const result = await proxy.callGo(
        methodName,
        ...args,
        proxy.panelConfig(method, path, req),
    );
    return proxy.unwrap(result);
}

async function listFromGo(req) {
    const data = await call('listPanelSavedReports', 'GET', '/panel/reports/saved', req);
    if (data === null) return null;
    if (!Array.isArray(data)) {
        const error = new Error('Go reports service returned an invalid saved report list');
        error.status = 502;
        error.fromGo = true;
        throw error;
    }
    return data;
}

function getFromGo(id, req) {
    return call(
        'getPanelSavedReport', 'GET', `/panel/reports/saved/${encodeURIComponent(id)}`, req, id,
    );
}

function createInGo(payload, req) {
    return call('createPanelSavedReport', 'POST', '/panel/reports/saved', req, payload);
}

function updateInGo(id, payload, req) {
    return call(
        'updatePanelSavedReport', 'PATCH', `/panel/reports/saved/${encodeURIComponent(id)}`, req, id, payload,
    );
}

function deleteInGo(id, req) {
    return call(
        'deletePanelSavedReport', 'DELETE', `/panel/reports/saved/${encodeURIComponent(id)}`, req, id,
    );
}

module.exports = { owner, useGo, listFromGo, getFromGo, createInGo, updateInGo, deleteInGo };
